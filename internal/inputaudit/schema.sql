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
