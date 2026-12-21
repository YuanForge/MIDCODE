"""Refresh the shared seven-day model health snapshot using the API database configuration."""
import argparse
import os
from datetime import datetime, timedelta
from pathlib import Path

import psycopg2
import yaml

parser = argparse.ArgumentParser()
parser.add_argument("config", type=Path)
parser.add_argument("query", type=Path)
args = parser.parse_args()
db = yaml.safe_load(args.config.read_text())["db"]
params = {k: db[k] for k in ("host", "port", "dbname", "user", "password")}
if os.environ.get("MODEL_HEALTH_DB_PORT"):
    params["port"] = int(os.environ["MODEL_HEALTH_DB_PORT"])
connection = psycopg2.connect(**params, connect_timeout=8)
connection.set_session(isolation_level="REPEATABLE READ")
with connection, connection.cursor() as cursor:
    cursor.execute("SET LOCAL statement_timeout='30s'")
    cursor.execute("SET LOCAL lock_timeout='2s'")
    cursor.execute("SELECT pg_try_advisory_xact_lock(19757175)")
    if not cursor.fetchone()[0]:
        raise SystemExit(0)
    since = datetime.now() - timedelta(days=7)
    # Queue, samples and published snapshot share a single MVCC snapshot.
    # Concurrent commits remain queued. Any failure rolls back the entire drain.
    cursor.execute("SELECT EXISTS (SELECT FROM model_health_initialized WHERE ready)")
    if not cursor.fetchone()[0]:
        cursor.execute("SET LOCAL statement_timeout='5min'")
        cursor.execute("DELETE FROM model_health_dirty")
        cursor.execute("INSERT INTO model_health_samples SELECT * FROM model_health_source WHERE created_at >= %s", (since,))
        loaded = cursor.rowcount
        cursor.execute("INSERT INTO model_health_initialized VALUES (true)")
        cursor.execute("SET LOCAL statement_timeout='30s'")
    else:
        cursor.execute("""CREATE TEMP TABLE changed_health_ids ON COMMIT DROP AS
            WITH drained AS (DELETE FROM model_health_dirty RETURNING id)
            SELECT DISTINCT id FROM drained""")
        cursor.execute("ANALYZE changed_health_ids")
        cursor.execute("""DELETE FROM model_health_samples
            WHERE created_at < %s OR id IN (SELECT id FROM changed_health_ids)""", (since,))
        # Bound source lookups to the changed primary keys.
        cursor.execute("""INSERT INTO model_health_samples
            SELECT s.* FROM changed_health_ids d CROSS JOIN LATERAL (
                SELECT * FROM model_health_source WHERE id=d.id AND created_at >= %s LIMIT 1
            ) s""", (since,))
        loaded = cursor.rowcount
    print("model health samples loaded:", loaded)
    cursor.execute("""CREATE TABLE IF NOT EXISTS model_health_snapshot (
        model text PRIMARY KEY, total bigint, success bigint, latency bigint,
        ttft float8, tps float8, nt bigint, ns bigint, recent json, computed_at timestamptz NOT NULL
    )""")
    models = """SELECT DISTINCT gm.routing_model FROM model_group_models gm
        JOIN model_groups g ON g.id=gm.group_id AND g.is_active
        JOIN channels c ON c.id=gm.channel_id AND c.is_active
        JOIN model_providers p ON p.id=c.model_provider_id AND p.is_active"""
    query = args.query.read_text().replace("/*models*/", models).replace("$1", "%(since)s")
    cursor.execute("DELETE FROM model_health_snapshot")
    cursor.execute("INSERT INTO model_health_snapshot SELECT v.*,now() FROM (" + query + ") v",
                   {"since": since})
    print("model health models published:", cursor.rowcount)
