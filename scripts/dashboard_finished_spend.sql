-- A hold can be committed before its request log. Track it from the ledger
-- until the log or asynchronous task reports completion.
CREATE TABLE IF NOT EXISTS dashboard_open_request (
 user_id bigint NOT NULL, corr_id text NOT NULL, PRIMARY KEY(user_id,corr_id)
);
CREATE OR REPLACE FUNCTION dashboard_request_finished(uid bigint, corr text)
RETURNS boolean LANGUAGE sql STABLE AS $$
 SELECT coalesce(
   (SELECT status IN ('done','failed') FROM tasks
    WHERE user_id=uid AND corr_id=corr AND corr_id<>'' ORDER BY id DESC LIMIT 1),
   (SELECT status IN ('ok','error','refunded') FROM llm_logs
    WHERE user_id=uid AND corr_id=corr AND corr_id<>'' ORDER BY id DESC LIMIT 1),
   false)
$$;
CREATE OR REPLACE FUNCTION dashboard_observe_request() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF nullif(NEW.corr_id,'') IS NULL THEN RETURN NULL; END IF;
 IF dashboard_request_finished(NEW.user_id,NEW.corr_id) THEN
   DELETE FROM dashboard_open_request WHERE user_id=NEW.user_id AND corr_id=NEW.corr_id;
 ELSE
   INSERT INTO dashboard_open_request VALUES(NEW.user_id,NEW.corr_id) ON CONFLICT DO NOTHING;
 END IF;
 RETURN NULL;
END $$;
BEGIN;
SET LOCAL lock_timeout='2s';
CREATE OR REPLACE TRIGGER dashboard_hold_open AFTER INSERT OR UPDATE OF corr_id,user_id,type ON billing_transactions
 FOR EACH ROW WHEN (NEW.type='hold') EXECUTE FUNCTION dashboard_observe_request();
CREATE OR REPLACE TRIGGER dashboard_log_state AFTER INSERT OR UPDATE OF status,corr_id,user_id ON llm_logs
 FOR EACH ROW EXECUTE FUNCTION dashboard_observe_request();
CREATE OR REPLACE TRIGGER dashboard_task_state AFTER INSERT OR UPDATE OF status,corr_id,user_id ON tasks
 FOR EACH ROW EXECUTE FUNCTION dashboard_observe_request();
COMMIT;

-- Seed existing pending requests and unmatched holds. A ledger settlement
-- or refund without surviving logs is historical evidence of finalization.
WITH logged AS (
 SELECT DISTINCT ON (user_id,corr_id) user_id,corr_id,status FROM llm_logs
 WHERE corr_id<>'' ORDER BY user_id,corr_id,id DESC
), held AS (
 SELECT user_id,corr_id,bool_or(type IN ('settle','refund','charge')) AS settled
 FROM billing_transactions WHERE corr_id<>'' AND type IN ('hold','settle','refund','charge')
 GROUP BY user_id,corr_id HAVING bool_or(type='hold')
)
INSERT INTO dashboard_open_request
SELECT h.user_id,h.corr_id FROM held h LEFT JOIN logged l USING(user_id,corr_id)
LEFT JOIN tasks t ON t.user_id=h.user_id AND t.corr_id=h.corr_id
WHERE NOT coalesce(t.status IN ('done','failed'),l.status IN ('ok','error','refunded'),h.settled)
ON CONFLICT DO NOTHING;

CREATE OR REPLACE VIEW dashboard_open_spend AS
 SELECT r.user_id,r.corr_id,b.day,b.credits,b.cost,b.entries
 FROM dashboard_open_request r CROSS JOIN LATERAL (
   SELECT coalesce(min(created_at) FILTER(WHERE type<>'refund'),min(created_at),'-infinity')::date AS day,
     sum(CASE WHEN type='refund' THEN -credits ELSE credits END) AS credits,
     sum(CASE WHEN type='refund' THEN -cost ELSE cost END) AS cost,count(*) AS entries
   FROM billing_transactions WHERE user_id=r.user_id AND corr_id=r.corr_id AND corr_id<>''
     AND type IN ('charge','hold','settle','refund')
 ) b WHERE b.entries>0 AND NOT dashboard_request_finished(r.user_id,r.corr_id);

BEGIN;
SET LOCAL lock_timeout='2s';
CREATE OR REPLACE VIEW dashboard_credit_daily AS
 SELECT user_id,day,sum(credits) AS credits,sum(cost) AS cost,sum(entries) AS entries FROM (
 SELECT * FROM dashboard_credit_base UNION ALL SELECT * FROM dashboard_credit_changes
 UNION ALL SELECT user_id,day,-credits,-cost,-entries FROM dashboard_open_spend
 ) parts GROUP BY user_id,day HAVING sum(entries)>0;
COMMIT;
