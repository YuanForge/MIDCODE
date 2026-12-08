-- Install before backfill so concurrent writes are included exactly once.
BEGIN;
SET LOCAL lock_timeout='2s';
CREATE TABLE IF NOT EXISTS dashboard_credit_changes (
 user_id bigint NOT NULL, day date NOT NULL, credits numeric NOT NULL,
 cost numeric NOT NULL, entries bigint NOT NULL, PRIMARY KEY(user_id,day)
);
CREATE TABLE IF NOT EXISTS dashboard_credit_base (LIKE dashboard_credit_changes INCLUDING ALL);

-- Transition tables contain only rows actually written (also for ON CONFLICT).
-- Compare every affected request before and after the statement, once per request.
CREATE OR REPLACE FUNCTION dashboard_credit_track() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
 before_rows text := 'SELECT * FROM billing_transactions WHERE false';
 after_rows text := before_rows;
 changes_sql text;
 req record;
BEGIN
 IF TG_OP<>'INSERT' THEN before_rows := 'SELECT * FROM old_rows'; END IF;
 IF TG_OP<>'DELETE' THEN after_rows := 'SELECT * FROM new_rows'; END IF;
 changes_sql := format('WITH changed AS (%s UNION ALL %s)
 SELECT DISTINCT user_id,nullif(corr_id,'''') AS corr,
 CASE WHEN nullif(corr_id,'''') IS NULL THEN id END AS single_id FROM changed
 WHERE type IN (''charge'',''settle'',''hold'',''refund'') ORDER BY 1,2,3',before_rows,after_rows);
 FOR req IN EXECUTE changes_sql LOOP
   PERFORM pg_advisory_xact_lock(hashtextextended(req.user_id::text||':'||coalesce(req.corr,req.single_id::text),268));
   EXECUTE format($query$
   WITH new_set AS (%s), old_set AS (%s), siblings AS MATERIALIZED (
     SELECT b.* FROM billing_transactions b WHERE b.user_id=$1 AND b.corr_id=$2 AND b.corr_id<>''
       AND NOT EXISTS(SELECT FROM new_set n WHERE n.id=b.id)
   ), versions AS (
     SELECT sign,s.type,s.credits,s.cost,s.created_at FROM siblings s CROSS JOIN (VALUES(-1),(1)) v(sign)
     UNION ALL SELECT 1,type,credits,cost,created_at FROM new_set WHERE user_id=$1 AND ((id=$3 AND nullif(corr_id,'') IS NULL) OR corr_id=$2)
     UNION ALL SELECT -1,type,credits,cost,created_at FROM old_set WHERE user_id=$1 AND ((id=$3 AND nullif(corr_id,'') IS NULL) OR corr_id=$2)
   ), totals AS (
     SELECT sign,coalesce(min(created_at) FILTER(WHERE type<>'refund'),min(created_at),'-infinity')::date AS day,
       sum(CASE WHEN type='refund' THEN -credits ELSE credits END) AS credits,
       sum(CASE WHEN type='refund' THEN -cost ELSE cost END) AS cost,count(*) AS entries
     FROM versions WHERE type IN ('charge','settle','hold','refund') GROUP BY sign
   )
   INSERT INTO dashboard_credit_changes AS d
   SELECT $1,day,sum(sign*credits),sum(sign*cost),sum(sign*entries)
   FROM totals GROUP BY day ORDER BY day
   ON CONFLICT(user_id,day) DO UPDATE SET credits=d.credits+excluded.credits,
   cost=d.cost+excluded.cost,entries=d.entries+excluded.entries
   $query$,after_rows,before_rows) USING req.user_id,req.corr,req.single_id;
 END LOOP;
 RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS dashboard_credit_insert ON billing_transactions;
CREATE TRIGGER dashboard_credit_insert AFTER INSERT ON billing_transactions REFERENCING NEW TABLE AS new_rows
 FOR EACH STATEMENT EXECUTE FUNCTION dashboard_credit_track();
DROP TRIGGER IF EXISTS dashboard_credit_delete ON billing_transactions;
CREATE TRIGGER dashboard_credit_delete AFTER DELETE ON billing_transactions REFERENCING OLD TABLE AS old_rows
 FOR EACH STATEMENT EXECUTE FUNCTION dashboard_credit_track();
DROP TRIGGER IF EXISTS dashboard_credit_update ON billing_transactions;
CREATE TRIGGER dashboard_credit_update AFTER UPDATE ON billing_transactions REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows
 FOR EACH STATEMENT EXECUTE FUNCTION dashboard_credit_track();
COMMIT;

BEGIN ISOLATION LEVEL REPEATABLE READ;
CREATE TABLE IF NOT EXISTS dashboard_credit_initialized(ready boolean PRIMARY KEY);
WITH requests AS (
 SELECT user_id,coalesce(min(created_at) FILTER(WHERE type<>'refund'),min(created_at),'-infinity')::date AS day,
 sum(CASE WHEN type='refund' THEN -credits ELSE credits END) AS credits,
 sum(CASE WHEN type='refund' THEN -cost ELSE cost END) AS cost,count(*) AS entries
 FROM billing_transactions
 WHERE type IN ('hold','charge','settle','refund') AND NOT EXISTS(SELECT FROM dashboard_credit_initialized)
 GROUP BY user_id,nullif(corr_id,''),CASE WHEN nullif(corr_id,'') IS NULL THEN id END
), parts AS (
 SELECT * FROM requests UNION ALL SELECT user_id,day,-credits,-cost,-entries
 FROM dashboard_credit_changes WHERE NOT EXISTS(SELECT FROM dashboard_credit_initialized)
)
INSERT INTO dashboard_credit_base SELECT user_id,day,sum(credits),sum(cost),sum(entries)
FROM parts GROUP BY user_id,day;
INSERT INTO dashboard_credit_initialized VALUES(true) ON CONFLICT DO NOTHING;
COMMIT;

BEGIN;
SET LOCAL lock_timeout='2s';
DO $$ BEGIN
 IF EXISTS(SELECT FROM pg_class WHERE oid=to_regclass('dashboard_credit_daily') AND relkind='m') THEN
   ALTER MATERIALIZED VIEW dashboard_credit_daily RENAME TO dashboard_credit_daily_pre268;
 END IF;
END $$;
CREATE OR REPLACE VIEW dashboard_credit_daily AS
 SELECT user_id,day,sum(credits) AS credits,sum(cost) AS cost,sum(entries) AS entries FROM (
 SELECT * FROM dashboard_credit_base UNION ALL SELECT * FROM dashboard_credit_changes
 ) parts GROUP BY user_id,day HAVING sum(entries)>0;
COMMIT;
