-- Install tracking before taking the historical snapshot. Apply the two transactions in order.
BEGIN;
SET LOCAL lock_timeout = '2s';
CREATE TABLE IF NOT EXISTS key_spend_changes(user_id bigint NOT NULL, api_key_id bigint NOT NULL, day date NOT NULL, credits numeric NOT NULL, PRIMARY KEY(user_id,api_key_id,day));
CREATE TABLE IF NOT EXISTS key_spend_base (LIKE key_spend_changes INCLUDING ALL);
CREATE TABLE IF NOT EXISTS key_spend_ready (singleton boolean PRIMARY KEY CHECK(singleton));
CREATE OR REPLACE FUNCTION key_spend_apply(r billing_transactions, direction integer) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
 IF r.user_id IS NULL OR coalesce(r.api_key_id,0)<=0 OR r.type NOT IN ('charge','hold','settle','refund') OR coalesce(r.credits,0)=0 THEN RETURN; END IF;
 INSERT INTO key_spend_changes AS c VALUES(r.user_id,r.api_key_id,coalesce(r.created_at::date,'-infinity'::date),direction*(CASE WHEN r.type='refund' THEN -r.credits::numeric ELSE r.credits END))
 ON CONFLICT(user_id,api_key_id,day) DO UPDATE SET credits=c.credits+excluded.credits;
END $$;
CREATE OR REPLACE FUNCTION key_spend_track() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP<>'INSERT' THEN PERFORM key_spend_apply(OLD,-1); END IF;
 IF TG_OP<>'DELETE' THEN PERFORM key_spend_apply(NEW,1); END IF;
 RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS key_spend_track_row ON billing_transactions;
CREATE TRIGGER key_spend_track_row AFTER INSERT OR DELETE OR UPDATE OF user_id,api_key_id,type,credits,created_at ON billing_transactions FOR EACH ROW EXECUTE FUNCTION key_spend_track();
COMMIT;
BEGIN ISOLATION LEVEL REPEATABLE READ;
-- Subtract already tracked changes visible in this snapshot. Later commits
-- remain in the changes table, including refunds, updates and deletions.
INSERT INTO key_spend_base
SELECT user_id,api_key_id,day,sum(amount) FROM (
 SELECT user_id,api_key_id,coalesce(created_at::date,'-infinity'::date) AS day,sum(CASE WHEN type='refund' THEN -credits::numeric ELSE credits END) AS amount
 FROM billing_transactions WHERE api_key_id>0 AND user_id IS NOT NULL AND type IN ('charge','hold','settle','refund')
 AND NOT EXISTS(SELECT 1 FROM key_spend_ready) GROUP BY 1,2,3
 UNION ALL SELECT user_id,api_key_id,day,-credits FROM key_spend_changes WHERE NOT EXISTS(SELECT 1 FROM key_spend_ready)
) parts GROUP BY 1,2,3;
INSERT INTO key_spend_ready VALUES(true) ON CONFLICT DO NOTHING;
COMMIT;
