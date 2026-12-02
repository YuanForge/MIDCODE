BEGIN;
SET LOCAL lock_timeout='2s';
CREATE TABLE IF NOT EXISTS llm_user_count_delta(user_id bigint NOT NULL, shard smallint NOT NULL, n bigint NOT NULL,PRIMARY KEY(user_id,shard));
CREATE TABLE IF NOT EXISTS llm_user_count_base(user_id bigint PRIMARY KEY,n bigint NOT NULL);
CREATE TABLE IF NOT EXISTS llm_user_count_ready(singleton boolean PRIMARY KEY CHECK(singleton));
CREATE OR REPLACE FUNCTION llm_user_count_track() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='UPDATE' AND OLD.user_id IS NOT DISTINCT FROM NEW.user_id AND OLD.id=NEW.id THEN RETURN NULL; END IF;
 IF TG_OP<>'INSERT' AND OLD.user_id IS NOT NULL THEN
  INSERT INTO llm_user_count_delta AS d VALUES(OLD.user_id,OLD.id%32,-1)
  ON CONFLICT(user_id,shard) DO UPDATE SET n=d.n-1;
 END IF;
 IF TG_OP<>'DELETE' AND NEW.user_id IS NOT NULL THEN
  INSERT INTO llm_user_count_delta AS d VALUES(NEW.user_id,NEW.id%32,1)
  ON CONFLICT(user_id,shard) DO UPDATE SET n=d.n+1;
 END IF;
 RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS llm_user_count_rows ON llm_logs;
CREATE TRIGGER llm_user_count_rows AFTER INSERT OR DELETE OR UPDATE OF user_id,id ON llm_logs FOR EACH ROW EXECUTE FUNCTION llm_user_count_track();
COMMIT;
BEGIN ISOLATION LEVEL REPEATABLE READ;
INSERT INTO llm_user_count_base SELECT user_id,sum(n) FROM (
 SELECT user_id,count(*) AS n FROM llm_logs WHERE user_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM llm_user_count_ready) GROUP BY user_id
 UNION ALL SELECT user_id,-n FROM llm_user_count_delta WHERE NOT EXISTS(SELECT 1 FROM llm_user_count_ready)
) t GROUP BY user_id;
INSERT INTO llm_user_count_ready VALUES(true) ON CONFLICT DO NOTHING;
COMMIT;
