-- 0024_task_transfer_attachments.sql  CR-018 / CAP-TASK-TRANSFER-ATTACH; expand-only, idempotent.
-- Voluntary host <-> companion run transfer (D-080), task attachments over content-addressed blobs (D-081)
-- and settled routine fire outputs (reply sentinels, delivery targets).
-- +goose Up
CREATE TABLE IF NOT EXISTS run_transfers (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  bot_id char(26) NOT NULL REFERENCES bots,
  run_id char(26) NOT NULL REFERENCES runs,
  batch_id char(26),
  source_device_id char(26) NOT NULL,
  target_device_id char(26) NOT NULL,
  mode text NOT NULL CHECK (mode IN ('checkpoint', 'live')),
  status text NOT NULL CHECK (status IN ('requested', 'parked', 'granted', 'resumed', 'failed', 'cancelled')),
  from_fence bigint NOT NULL,
  to_fence bigint,
  snapshot_sha256 text,
  manifest_sha256 text,
  prompt_pack_sha text,
  kv_snapshot_version bigint,
  attachment_count integer NOT NULL DEFAULT 0,
  bytes_total bigint NOT NULL DEFAULT 0,
  bytes_moved bigint NOT NULL DEFAULT 0,
  failure_code text,
  reason text,
  requested_by_kind text NOT NULL CHECK (requested_by_kind IN ('user', 'bot', 'system')),
  requested_by_id text NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  completed_at timestamptz,
  PRIMARY KEY (id)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_run_transfers_in_flight
  ON run_transfers (run_id) WHERE status IN ('requested', 'parked', 'granted');
CREATE INDEX IF NOT EXISTS idx_run_transfers_account ON run_transfers (account_id);
CREATE INDEX IF NOT EXISTS idx_run_transfers_bot ON run_transfers (bot_id, created_at);
ALTER TABLE run_transfers ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS task_attachments (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  bot_id char(26),
  run_id char(26),
  conversation_id char(26),
  message_id char(26),
  assignment_id char(26),
  routine_id char(26),
  routine_fire_id text,
  board_post_id char(26),
  dm_message_id char(26),
  transfer_id char(26),
  direction text NOT NULL CHECK (direction IN ('input', 'output')),
  role text NOT NULL CHECK (role IN ('input', 'artifact', 'report', 'screenshot', 'tool_result', 'export', 'transfer_bundle')),
  source text NOT NULL CHECK (source IN ('user', 'tool', 'routine_context', 'routine_output', 'a2a', 'board', 'direct_message', 'transfer')),
  blob_sha256 text NOT NULL,
  filename text NOT NULL,
  mime_type text NOT NULL,
  size_bytes bigint NOT NULL,
  label text,
  standing boolean NOT NULL DEFAULT false,
  tainted boolean NOT NULL DEFAULT true,
  created_by_kind text NOT NULL CHECK (created_by_kind IN ('user', 'bot', 'system')),
  created_by_id text NOT NULL,
  created_at timestamptz NOT NULL,
  deleted_at timestamptz,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_task_attachments_account ON task_attachments (account_id, created_at);
CREATE INDEX IF NOT EXISTS idx_task_attachments_run ON task_attachments (run_id);
CREATE INDEX IF NOT EXISTS idx_task_attachments_routine ON task_attachments (routine_id, standing);
CREATE INDEX IF NOT EXISTS idx_task_attachments_blob ON task_attachments (account_id, blob_sha256);
ALTER TABLE task_attachments ENABLE ROW LEVEL SECURITY;

ALTER TABLE routine_runs ADD COLUMN IF NOT EXISTS reply_sentinel text NOT NULL DEFAULT 'none';
ALTER TABLE routine_runs ADD COLUMN IF NOT EXISTS output_message_id char(26);
ALTER TABLE routine_runs ADD COLUMN IF NOT EXISTS output_summary text;
ALTER TABLE routine_runs ADD COLUMN IF NOT EXISTS delivered_to jsonb NOT NULL DEFAULT '[]';
ALTER TABLE routine_runs ADD COLUMN IF NOT EXISTS completed_at timestamptz;
-- +goose Down
ALTER TABLE routine_runs DROP COLUMN IF EXISTS completed_at;
ALTER TABLE routine_runs DROP COLUMN IF EXISTS delivered_to;
ALTER TABLE routine_runs DROP COLUMN IF EXISTS output_summary;
ALTER TABLE routine_runs DROP COLUMN IF EXISTS output_message_id;
ALTER TABLE routine_runs DROP COLUMN IF EXISTS reply_sentinel;
DROP TABLE IF EXISTS task_attachments;
DROP TABLE IF EXISTS run_transfers;
