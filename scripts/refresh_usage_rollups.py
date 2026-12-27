"""Maintain usage rollups with the same aggregation as the API.

Run with a FanAPI config file and the matching usage_stats.go source. One
transaction per user/day, with a session lock across workers. Never removes
raw logs or ledger records. --seed enqueues existing days before normal work.
"""
import argparse
from datetime import datetime, timedelta
import os
import pathlib
import re
import time

import psycopg2
import yaml

parser = argparse.ArgumentParser()
parser.add_argument("config")
parser.add_argument("source")
parser.add_argument("--seed", action="store_true")
parser.add_argument("--limit", type=int, default=200)
args = parser.parse_args()
config = yaml.safe_load(pathlib.Path(args.config).read_text())["db"]
db = psycopg2.connect(host=os.getenv("USAGE_DB_HOST", config["host"]),
                      port=int(os.getenv("USAGE_DB_PORT", config["port"])), user=config["user"],
                      password=config["password"], dbname=config.get("dbname") or config["db_name"],
                      application_name="usage-rollup", connect_timeout=8)
q = db.cursor()
q.execute("SELECT pg_try_advisory_lock(624827014)")
if not q.fetchone()[0]:
    raise SystemExit(0)
q.execute("SET statement_timeout='120s'")
q.execute("SET TIME ZONE 'Asia/Shanghai'")
q.execute("SET jit=off")
q.execute("SET work_mem='32MB'")
if args.seed:
    q.execute("""INSERT INTO usage_rollup_state(user_id,day)
                 SELECT DISTINCT user_id,created_at::date FROM llm_logs
                 WHERE user_id IS NOT NULL AND created_at IS NOT NULL ON CONFLICT DO NOTHING""")
db.commit()

raw = pathlib.Path(args.source).read_text().split("const usageStatsQuery = `")[1].split("`")[0]
raw = re.sub(r"\$(\d+)", lambda m: "%(p"+m[1]+")s", raw)
columns = "requests,success,failed,credits,input,cache_read,cache_write,output"
sums = ",".join("sum("+col+")" for col in columns.split(","))

# Rank within each key exactly as the filtered endpoint does. A correlation
# shared by different keys can have a different winner in the account report.
key_raw = raw.replace("SELECT ll.id,", "SELECT ll.api_key_id, ll.id,").replace(
    "PARTITION BY NULLIF", "PARTITION BY ll.api_key_id, NULLIF").replace(
    "WHERE ll.user_id =", "WHERE ll.api_key_id > 0 AND ll.user_id =").replace(
    "model, COUNT(*) AS requests", "model, api_key_id, COUNT(*) AS requests").replace(
    "GROUP BY period, bucket, model", "GROUP BY period, bucket, model, api_key_id")

def write_key_metrics(params):
    q.execute("WITH totals AS (SELECT b AT TIME ZONE 'Asia/Shanghai' AS bucket,"
              "coalesce(m,'') AS model, api_key_id," +
              ",".join("sum("+col+") AS "+col for col in columns.split(",")) +
              " FROM ("+key_raw+") agg(period,b,m,api_key_id,"+columns+") "
              "GROUP BY b,coalesce(m,''),api_key_id), packed AS "
              "(SELECT bucket,model,jsonb_object_agg(api_key_id,to_jsonb(t)-'bucket'-'model'-'api_key_id') AS metrics "
              "FROM totals t GROUP BY bucket,model) UPDATE usage_hourly "
              "u SET key_metrics=p.metrics FROM packed p WHERE u.user_id=%(p1)s AND "
              "u.bucket=p.bucket AND u.model=p.model", params)


def publish_daily(uid, start, end):
    # Both account and per-key totals come from the same refreshed hour rows.
    q.execute("INSERT INTO usage_daily SELECT user_id,date_trunc('day',bucket),model,"
              +sums+" FROM usage_hourly WHERE user_id=%s AND bucket>=%s AND bucket<%s "
              "GROUP BY user_id,date_trunc('day',bucket),model", (uid, start, end))
    key_sums = ",".join(f"sum((kv.value->>'{col}')::bigint) AS {col}" for col in columns.split(","))
    q.execute(f"""WITH totals AS (
        SELECT model,kv.key,{key_sums} FROM usage_hourly u
        CROSS JOIN LATERAL jsonb_each(u.key_metrics) kv
        WHERE user_id=%s AND bucket>=%s AND bucket<%s GROUP BY model,kv.key
    ), packed AS (
        SELECT model,jsonb_object_agg(key,to_jsonb(t)-'model'-'key') AS metrics
        FROM totals t GROUP BY model
    ) UPDATE usage_daily d SET key_metrics=p.metrics FROM packed p
      WHERE d.user_id=%s AND d.bucket=%s AND d.model=p.model""", (uid, start, end, uid, start))


batch_size = 2000
mark_days = """, days AS (
        SELECT user_id,at_time::date AS day,array_agg(DISTINCT date_trunc('hour',at_time) ORDER BY date_trunc('hour',at_time)) AS hours
        FROM affected WHERE user_id IS NOT NULL AND at_time IS NOT NULL GROUP BY 1,2
    ), marked AS (
    INSERT INTO usage_rollup_state AS s(user_id,day,dirty_hours)
    SELECT user_id,day,hours FROM days
    ON CONFLICT(user_id,day) DO UPDATE SET dirty=true,
        dirty_hours=CASE WHEN s.dirty AND s.dirty_hours IS NULL THEN NULL
          ELSE ARRAY(SELECT DISTINCT h FROM unnest(s.dirty_hours || excluded.dirty_hours) h
                     WHERE h<s.covered_until) END
    WHERE excluded.dirty_hours[1]<s.covered_until
    )"""


def consume_changes():
    # Commit log and ledger invalidations independently of channel history.
    q.execute("""WITH changed AS (
        DELETE FROM usage_rollup_changes WHERE id IN
        (SELECT id FROM usage_rollup_changes WHERE channel IS NULL ORDER BY id LIMIT %s)
        RETURNING user_id,at_time,corr
    ), affected AS (
        SELECT user_id,at_time FROM changed WHERE at_time IS NOT NULL
        UNION ALL SELECT l.user_id,l.created_at FROM
        (SELECT DISTINCT user_id,corr FROM changed WHERE corr<>'') c
        JOIN llm_logs l ON l.user_id=c.user_id AND l.corr_id=c.corr AND l.corr_id<>''
    )""" + mark_days + " SELECT count(*) FROM changed", (batch_size,))
    count = q.fetchone()[0]
    db.commit()
    return count


def consume_channels():
    # Snapshot exact event IDs. A later protocol change must survive this pass,
    # including inserts that commit out of sequence. The session lock spans commits.
    q.execute("""SELECT channel,array_agg(id) FROM usage_rollup_changes
                 WHERE channel IS NOT NULL GROUP BY channel ORDER BY min(id)""")
    channels = q.fetchall()
    db.commit()
    for channel, ids in channels:
        cursor = None
        pages = 0
        while True:
            # Follow idx_llm_logs_channel_created even when many timestamps tie.
            # If interrupted, the event remains queued and marking hours is idempotent.
            before = " AND (created_at,id)<(%s,%s)" if cursor else ""
            q.execute("""WITH affected AS MATERIALIZED (
                SELECT user_id,created_at AS at_time,id FROM llm_logs
                WHERE channel_id=%s AND created_at IS NOT NULL""" + before + """
                ORDER BY created_at DESC,id DESC LIMIT %s
            )""" + mark_days + """
                SELECT at_time,id FROM affected ORDER BY at_time DESC,id DESC OFFSET %s
            """, (channel, *(cursor or ()), batch_size, batch_size - 1))
            cursor = q.fetchone()
            if not cursor:
                q.execute("DELETE FROM usage_rollup_changes WHERE id=ANY(%s)", (ids,))
            db.commit()
            if not cursor:
                break
            pages += 1
            if pages % 10 == 0:
                consume_changes()
            time.sleep(.05)


def changed_ranges(start, end, covered, unsafe, ready, dirty, hours):
    if not ready or unsafe or not covered or (dirty and not hours):
        return [(start, end)]
    ranges = []
    for hour in sorted(hours or []):
        if start <= hour < covered:
            if ranges and ranges[-1][1] == hour:
                ranges[-1] = (ranges[-1][0], hour + timedelta(hours=1))
            else:
                ranges.append((hour, hour + timedelta(hours=1)))
    if covered < end:
        ranges.append((covered, end))
    return ranges


def rebuild(uid, day, end, covered, unsafe, ready, dirty, hours):
    start = datetime.combine(day, datetime.min.time())
    ranges = changed_ranges(start, end, covered, unsafe, ready, dirty, hours)
    q.execute("DELETE FROM usage_daily WHERE user_id=%s AND bucket=%s", (uid, start))
    # Changes invalidate all matching corr_id hours, including the other side
    # of a cross-hour pair. Recheck the whole day before leaving raw fallback.
    for lo, hi in ranges:
        q.execute("""SELECT EXISTS(SELECT 1 FROM llm_logs l WHERE l.user_id=%s AND
          l.created_at >= %s AND l.created_at < %s AND l.corr_id<>'' AND EXISTS
          (SELECT 1 FROM llm_logs o WHERE o.user_id=l.user_id AND o.corr_id=l.corr_id AND o.corr_id<>''
          AND (o.created_at<date_trunc('hour',l.created_at) OR
               o.created_at>=date_trunc('hour',l.created_at)+interval '1 hour')))""",
                  (uid, lo, hi))
        unsafe = q.fetchone()[0]
        if unsafe:
            q.execute("DELETE FROM usage_hourly WHERE user_id=%s AND bucket>=%s AND bucket<%s",
                      (uid, start, end))
            break
        q.execute("DELETE FROM usage_hourly WHERE user_id=%s AND bucket>=%s AND bucket<%s",
                  (uid, lo, hi))
        params = dict(p1=uid, p2=lo, p3=hi, p4=lo, p5="hour")
        q.execute("INSERT INTO usage_hourly SELECT %(p1)s,b AT TIME ZONE 'Asia/Shanghai',"
                  "coalesce(m,''),"+sums+" FROM ("+raw+") agg(period,b,m,"+columns+") "
                  "GROUP BY b,coalesce(m,'')", params)
        write_key_metrics(params)
    if not unsafe:
        publish_daily(uid, start, end)
    q.execute("""UPDATE usage_rollup_state SET keys_ready=true,dirty=false,dirty_hours=NULL,covered_until=%s,unsafe=%s
                 WHERE user_id=%s AND day=%s""", (end, unsafe, uid, day))


completed = 0
for i in range(args.limit):
    if i % 10 == 0:
        for _ in range(10):
            if consume_changes() < batch_size:
                break
        if i == 0:
            consume_channels()
    q.execute("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ")
    q.execute("""SELECT user_id,day,least(day+interval '1 day',date_trunc('hour',localtimestamp)),
                        covered_until,unsafe,keys_ready,dirty,dirty_hours
                 FROM usage_rollup_state WHERE day < date_trunc('hour',localtimestamp)
                 AND (NOT keys_ready OR dirty OR covered_until IS NULL OR covered_until < least(day+interval '1 day',date_trunc('hour',localtimestamp)))
                 ORDER BY day DESC,user_id LIMIT 1""")
    row = q.fetchone()
    if not row:
        break
    rebuild(*row)
    db.commit()
    completed += 1
    time.sleep(.02)
print("usage rollups published:", completed, flush=True)
