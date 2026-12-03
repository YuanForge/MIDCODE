BEGIN;
SET LOCAL lock_timeout='2s';
CREATE TABLE IF NOT EXISTS admin_billing_delta (
    day date NOT NULL, kind text NOT NULL, shard smallint NOT NULL,
    n bigint NOT NULL, revenue numeric NOT NULL, cost numeric NOT NULL,
    PRIMARY KEY(day,kind,shard)
);
CREATE TABLE IF NOT EXISTS admin_billing_base (LIKE admin_billing_delta INCLUDING ALL);
CREATE TABLE IF NOT EXISTS admin_billing_ready (ready boolean PRIMARY KEY CHECK(ready));
CREATE OR REPLACE FUNCTION admin_billing_apply(r billing_transactions, direction integer) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    sign integer := CASE WHEN r.type IN ('hold','settle','charge') THEN direction
                         WHEN r.type='refund' THEN -direction ELSE 0 END;
BEGIN
    INSERT INTO admin_billing_delta AS d VALUES
        (coalesce(r.created_at::date,'-infinity'),r.type,r.id%64,direction,sign*r.credits::numeric,sign*r.cost::numeric)
    ON CONFLICT(day,kind,shard) DO UPDATE SET
        n=d.n+excluded.n,revenue=d.revenue+excluded.revenue,cost=d.cost+excluded.cost;
END $$;
CREATE OR REPLACE FUNCTION admin_billing_track() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP<>'INSERT' THEN PERFORM admin_billing_apply(OLD,-1); END IF;
    IF TG_OP<>'DELETE' THEN PERFORM admin_billing_apply(NEW,1); END IF;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS admin_billing_row ON billing_transactions;
CREATE TRIGGER admin_billing_row AFTER INSERT OR DELETE OR UPDATE OF type,credits,cost,created_at,id
ON billing_transactions FOR EACH ROW EXECUTE FUNCTION admin_billing_track();
CREATE OR REPLACE VIEW admin_billing_daily AS
    SELECT * FROM admin_billing_base UNION ALL SELECT * FROM admin_billing_delta;
COMMIT;

-- Concurrent writes are tracked before the snapshot. Subtract visible changes
-- from the baseline so the union counts every committed transaction once.
BEGIN ISOLATION LEVEL REPEATABLE READ;
INSERT INTO admin_billing_base
SELECT day,kind,0,sum(n),sum(revenue),sum(cost) FROM (
    SELECT coalesce(created_at::date,'-infinity') AS day,type AS kind,count(*) AS n,
        sum(CASE WHEN type IN ('charge','hold','settle') THEN credits WHEN type='refund' THEN -credits ELSE 0 END) AS revenue,
        sum(CASE WHEN type IN ('charge','hold','settle') THEN cost WHEN type='refund' THEN -cost ELSE 0 END) AS cost
    FROM billing_transactions WHERE NOT EXISTS(SELECT 1 FROM admin_billing_ready) GROUP BY 1,2
    UNION ALL SELECT day,kind,-n,-revenue,-cost FROM admin_billing_delta
    WHERE NOT EXISTS(SELECT 1 FROM admin_billing_ready)
) s GROUP BY day,kind;
INSERT INTO admin_billing_ready VALUES(true) ON CONFLICT DO NOTHING;
COMMIT;
