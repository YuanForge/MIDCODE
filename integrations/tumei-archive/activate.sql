BEGIN;
CREATE TABLE IF NOT EXISTS tumei_video_archives (
    task_id bigint PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    upstream_id text NOT NULL,
    next_attempt timestamptz NOT NULL DEFAULT now(),
    url text
);
CREATE OR REPLACE FUNCTION tumei_archive_result() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    playback text;
BEGIN
    IF NEW.type = 'video' AND NEW.status = 'done'
       AND NEW.channel_id IN (274,277,278,279,280)
       AND NEW.upstream_task_id ~ '^[A-Za-z0-9_-]+$'
       AND NEW.result->>'url' = '/v1/videos/' || NEW.upstream_task_id || '/content' THEN
        INSERT INTO tumei_video_archives(task_id, upstream_id) VALUES (NEW.id, NEW.upstream_task_id)
        ON CONFLICT (task_id) DO NOTHING;
        SELECT url INTO playback FROM tumei_video_archives WHERE task_id=NEW.id AND upstream_id=NEW.upstream_task_id;
        IF playback IS NULL THEN
            NEW.status := 'processing';
            NEW.progress := 99;
            NEW.result := NULL;
        ELSE
            NEW.result := jsonb_set(NEW.result, '{url}', to_jsonb(playback));
        END IF;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS archive_tumei_completion ON tasks;
CREATE TRIGGER archive_tumei_completion BEFORE UPDATE OF result ON tasks
FOR EACH ROW WHEN (NEW.status='done' AND NEW.type='video') EXECUTE FUNCTION tumei_archive_result();
COMMIT;
