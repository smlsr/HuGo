-- 0013_device_attribution.sql  Bot SQLite mirror for CR-035 (cloud 0032).
-- Adds creator and runner user attribution columns on `devices`.
-- +goose Up
ALTER TABLE devices ADD COLUMN created_by_user_id TEXT;
ALTER TABLE devices ADD COLUMN run_by_user_id TEXT;
CREATE INDEX IF NOT EXISTS idx_devices_created_by ON devices (account_id, created_by_user_id);
CREATE INDEX IF NOT EXISTS idx_devices_run_by ON devices (account_id, run_by_user_id);

-- +goose Down
DROP INDEX IF EXISTS idx_devices_run_by;
DROP INDEX IF EXISTS idx_devices_created_by;
ALTER TABLE devices DROP COLUMN run_by_user_id;
ALTER TABLE devices DROP COLUMN created_by_user_id;
