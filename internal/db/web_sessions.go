package db

// EnsureWebSessions can also be run separately on hosts that skip startup migrations.
func EnsureWebSessions() error {
	tx := Engine.NewSession()
	defer tx.Close()
	if err := tx.Begin(); err != nil {
		return err
	}
	for _, q := range []string{
		"SET LOCAL lock_timeout = '3s'",
		"ALTER TABLE users ADD COLUMN IF NOT EXISTS session_version BIGINT NOT NULL DEFAULT 0",
		`CREATE TABLE IF NOT EXISTS web_sessions (
			sid text PRIMARY KEY, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			version bigint NOT NULL, refresh_hash text NOT NULL, previous_hash text NOT NULL DEFAULT '',
			persistent boolean NOT NULL, agent text NOT NULL, accepted boolean NOT NULL DEFAULT false,
			created_at timestamptz NOT NULL DEFAULT now(), last_used timestamptz NOT NULL DEFAULT now(),
			expires_at timestamptz NOT NULL)`,
		"CREATE INDEX IF NOT EXISTS web_sessions_expiry ON web_sessions(expires_at)",
		"CREATE INDEX IF NOT EXISTS web_sessions_user ON web_sessions(user_id)",
		`CREATE TABLE IF NOT EXISTS user_agreements (
			user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			version text NOT NULL, accepted_at timestamptz NOT NULL DEFAULT now(),
			PRIMARY KEY(user_id, version))`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return tx.Commit()
}
