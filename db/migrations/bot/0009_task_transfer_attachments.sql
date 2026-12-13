-- 0009_task_transfer_attachments.sql  Bot SQLite mirror for CR-018 / CAP-TASK-TRANSFER-ATTACH (cloud 0024).
-- Holds the device side of run transfers (export/import state) and task attachments offline (D-080, D-081).
-- Foreign keys referencing cloud-only accounts are omitted per D-033.
-- +goose Up
CREATE TABLE IF NOT EXISTS run_transfers (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT NOT NULL REFERENCES bots(id),
  run_id TEXT NOT NULL,
  batch_id TEXT,
  source_device_id TEXT NOT NULL,
  target_device_id TEXT NOT NULL,
  mode TEXT NOT NULL,
  status TEXT NOT NULL,
  from_fence INTEGER NOT NULL,
  to_fence INTEGER,
  snapshot_sha256 TEXT,
  manifest_sha256 TEXT,
  prompt_pack_sha TEXT,
  kv_snapshot_version INTEGER,
  attachment_count INTEGER NOT NULL DEFAULT 0,
  bytes_total INTEGER NOT NULL DEFAULT 0,
  bytes_moved INTEGER NOT NULL DEFAULT 0,
  failure_code TEXT,
  reason TEXT,
  requested_by_kind TEXT NOT NULL,
  requested_by_id TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  completed_at DATETIME,
  PRIMARY KEY (id)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_run_transfers_in_flight
  ON run_transfers (run_id) WHERE status IN ('requested', 'parked', 'granted');
CREATE INDEX IF NOT EXISTS idx_run_transfers_run ON run_transfers (run_id, status);

CREATE TABLE IF NOT EXISTS task_attachments (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT,
  run_id TEXT,
  conversation_id TEXT,
  message_id TEXT,
  assignment_id TEXT,
  routine_id TEXT,
  routine_fire_id TEXT,
  board_post_id TEXT,
  dm_message_id TEXT,
  transfer_id TEXT,
  direction TEXT NOT NULL,
  role TEXT NOT NULL,
  source TEXT NOT NULL,
  blob_sha256 TEXT NOT NULL,
  filename TEXT NOT NULL,
  mime_type TEXT NOT NULL,
  size_bytes INTEGER NOT NULL,
  label TEXT,
  standing BOOLEAN NOT NULL DEFAULT 0,
  tainted BOOLEAN NOT NULL DEFAULT 1,
  created_by_kind TEXT NOT NULL,
  created_by_id TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  deleted_at DATETIME,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_task_attachments_run ON task_attachments (run_id);
CREATE INDEX IF NOT EXISTS idx_task_attachments_routine ON task_attachments (routine_id, standing);

ALTER TABLE routine_runs ADD COLUMN reply_sentinel TEXT NOT NULL DEFAULT 'none';
ALTER TABLE routine_runs ADD COLUMN output_message_id TEXT;
ALTER TABLE routine_runs ADD COLUMN output_summary TEXT;
ALTER TABLE routine_runs ADD COLUMN delivered_to TEXT NOT NULL DEFAULT '[]';
ALTER TABLE routine_runs ADD COLUMN completed_at DATETIME;
-- +goose Down
ALTER TABLE routine_runs DROP COLUMN completed_at;
ALTER TABLE routine_runs DROP COLUMN delivered_to;
ALTER TABLE routine_runs DROP COLUMN output_summary;
ALTER TABLE routine_runs DROP COLUMN output_message_id;
ALTER TABLE routine_runs DROP COLUMN reply_sentinel;
DROP TABLE IF EXISTS task_attachments;
DROP INDEX IF EXISTS uq_run_transfers_in_flight;
DROP TABLE IF EXISTS run_transfers;
