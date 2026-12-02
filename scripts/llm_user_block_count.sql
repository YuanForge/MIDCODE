BEGIN;
SET LOCAL lock_timeout='2s';
CREATE TABLE IF NOT EXISTS llm_user_block_delta(user_id bigint NOT NULL, block_id bigint NOT NULL, n bigint NOT NULL,PRIMARY KEY(user_id,block_id));
CREATE TABLE IF NOT EXISTS llm_user_block_base(user_id bigint NOT NULL,block_id bigint NOT NULL,n bigint NOT NULL,PRIMARY KEY(user_id,block_id));
CREATE TABLE IF NOT EXISTS llm_user_block_ready(singleton boolean PRIMARY KEY CHECK(singleton));
CREATE OR REPLACE FUNCTION llm_user_block_track() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='UPDATE' AND OLD.user_id IS NOT DISTINCT FROM NEW.user_id AND OLD.id=NEW.id THEN RETURN NULL; END IF;
 IF TG_OP<>'INSERT' AND OLD.user_id IS NOT NULL THEN
  INSERT INTO llm_user_block_delta AS d VALUES(OLD.user_id,OLD.id/4096,-1)
  ON CONFLICT(user_id,block_id) DO UPDATE SET n=d.n-1;
 END IF;
 IF TG_OP<>'DELETE' AND NEW.user_id IS NOT NULL THEN
  INSERT INTO llm_user_block_delta AS d VALUES(NEW.user_id,NEW.id/4096,1)
  ON CONFLICT(user_id,block_id) DO UPDATE SET n=d.n+1;
 END IF;
 RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS llm_user_block_rows ON llm_logs;
CREATE TRIGGER llm_user_block_rows AFTER INSERT OR DELETE OR UPDATE OF user_id,id ON llm_logs FOR EACH ROW EXECUTE FUNCTION llm_user_block_track();
COMMIT;
BEGIN ISOLATION LEVEL REPEATABLE READ;
INSERT INTO llm_user_block_base SELECT user_id,block_id,sum(n) FROM (
 SELECT user_id,id/4096 AS block_id,count(*) AS n FROM llm_logs WHERE user_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM llm_user_block_ready) GROUP BY user_id,id/4096
 UNION ALL SELECT user_id,block_id,-n FROM llm_user_block_delta WHERE NOT EXISTS(SELECT 1 FROM llm_user_block_ready)
) t GROUP BY user_id,block_id;
INSERT INTO llm_user_block_ready VALUES(true) ON CONFLICT DO NOTHING;
COMMIT;
