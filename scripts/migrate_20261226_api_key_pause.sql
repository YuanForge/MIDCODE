-- Apply before rolling out API servers with FANAPI_SKIP_MIGRATIONS=1.
-- Existing inactive keys remain revoked and cannot be restored by an owner.
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS paused_by_user BOOLEAN NOT NULL DEFAULT FALSE;
