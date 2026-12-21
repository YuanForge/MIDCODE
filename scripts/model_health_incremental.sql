-- Install before switching the refresh job. Append IDs without blocking log
-- writers on unique keys held by the refresh transaction.
BEGIN;
SET LOCAL lock_timeout='750ms';
CREATE TABLE IF NOT EXISTS model_health_dirty (id bigint NOT NULL);
CREATE TABLE IF NOT EXISTS model_health_samples (
 id bigint PRIMARY KEY, model text, status text, created_at timestamp NOT NULL,
 latency bigint NOT NULL, ttft float8, tps float8
);
CREATE INDEX IF NOT EXISTS model_health_recent ON model_health_samples(model,created_at DESC,id DESC);
CREATE TABLE IF NOT EXISTS model_health_initialized (ready boolean PRIMARY KEY);
CREATE OR REPLACE VIEW model_health_source AS
 SELECT id,model,status,created_at,
 greatest(0,trunc(extract(epoch FROM updated_at-created_at)*1000)::bigint) AS latency,
 CASE WHEN status='ok' AND jsonb_typeof(usage->'performance_ttft_ms')='number'
      THEN (usage->>'performance_ttft_ms')::float8 END AS ttft,
 CASE WHEN status='ok' AND jsonb_typeof(usage->'performance_tps')='number'
      THEN (usage->>'performance_tps')::float8 END AS tps
 FROM llm_logs WHERE status<>'pending';

CREATE OR REPLACE FUNCTION model_health_enqueue() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='DELETE' THEN
   INSERT INTO model_health_dirty VALUES (OLD.id);
 ELSE
   INSERT INTO model_health_dirty VALUES (NEW.id);
   IF TG_OP='UPDATE' AND OLD.id<>NEW.id THEN
     INSERT INTO model_health_dirty VALUES (OLD.id);
   END IF;
 END IF;
 RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER model_health_changed
 AFTER INSERT OR DELETE OR UPDATE OF id,model,status,created_at,updated_at,usage ON llm_logs
 FOR EACH ROW EXECUTE FUNCTION model_health_enqueue();
COMMIT;
