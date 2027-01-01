CREATE TABLE IF NOT EXISTS user_input_texts (
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    corr_id uuid NOT NULL,
    part integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    input_text text NOT NULL CHECK (octet_length(input_text) BETWEEN 1 AND 65536),
    truncated boolean NOT NULL,
    PRIMARY KEY (corr_id, part)
);
CREATE INDEX IF NOT EXISTS user_input_texts_user_time ON user_input_texts(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS user_input_texts_expiry ON user_input_texts(created_at);
REVOKE ALL ON user_input_texts FROM PUBLIC;
CREATE OR REPLACE VIEW recent_user_inputs AS
SELECT user_id, corr_id, part, created_at, input_text, truncated
FROM user_input_texts WHERE created_at > statement_timestamp() - interval '24 hours';
REVOKE ALL ON recent_user_inputs FROM PUBLIC;

-- Reports only retain counts and rule codes. Individual results expire with the input.
CREATE TABLE IF NOT EXISTS input_review_runs (
    slot bigint PRIMARY KEY,
    checked_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    failed boolean NOT NULL DEFAULT false,
    scanned integer NOT NULL DEFAULT 0,
    flagged integer NOT NULL DEFAULT 0,
    flagged_users integer NOT NULL DEFAULT 0,
    categories jsonb NOT NULL DEFAULT '{}'
);
CREATE TABLE IF NOT EXISTS input_review_results (
    corr_id uuid NOT NULL,
    part integer NOT NULL,
    slot bigint NOT NULL,
    codes text[] NOT NULL,
    PRIMARY KEY(corr_id,part),
    FOREIGN KEY(corr_id,part) REFERENCES user_input_texts(corr_id,part) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS input_review_slot ON input_review_results(slot);
REVOKE ALL ON input_review_runs, input_review_results FROM PUBLIC;

-- Manual decisions use the existing input lifetime, including cascade deletion.
ALTER TABLE input_review_results
    ADD COLUMN IF NOT EXISTS decision text NOT NULL DEFAULT '' CHECK (decision IN ('','approved','violation')),
    ADD COLUMN IF NOT EXISTS note text NOT NULL DEFAULT '' CHECK (char_length(note)<=300),
    ADD COLUMN IF NOT EXISTS reviewer bigint,
    ADD COLUMN IF NOT EXISTS reviewed_at timestamptz,
    ADD COLUMN IF NOT EXISTS revision bigint NOT NULL DEFAULT 0;

-- Batched AI review shares the input's lifetime. Only labels and original offsets persist.
ALTER TABLE input_review_runs
 ADD COLUMN IF NOT EXISTS ai_planned boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS ai_calls integer NOT NULL DEFAULT 0;
ALTER TABLE input_review_results
 ADD COLUMN IF NOT EXISTS ai_state text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS ai_attempts integer NOT NULL DEFAULT 0,
 ADD COLUMN IF NOT EXISTS ai_at timestamptz,
 ADD COLUMN IF NOT EXISTS ai jsonb;
CREATE INDEX IF NOT EXISTS input_review_ai_queue ON input_review_results(slot) WHERE ai_state IN ('queued','running','retry');
