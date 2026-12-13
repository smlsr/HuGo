-- 0008_prompt_registry.sql  Bot SQLite mirror for CR-018 / CAP-AGENT-PIPELINE (cloud 0023). The local hugod
-- resolves prompt slots from synced active overrides and records per-run renders offline (D-077).
-- Foreign keys referencing cloud-only accounts are omitted per D-033.
-- +goose Up
CREATE TABLE IF NOT EXISTS prompt_overrides (
  id TEXT NOT NULL,
  account_id TEXT,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL DEFAULT '',
  slot_id TEXT NOT NULL,
  mode TEXT NOT NULL,
  template TEXT NOT NULL,
  vars_default TEXT NOT NULL DEFAULT '{}',
  status TEXT NOT NULL,
  version INTEGER NOT NULL,
  checksum TEXT NOT NULL,
  note TEXT,
  created_by TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_prompt_overrides_slot ON prompt_overrides (slot_id, scope_kind, scope_id, status);

CREATE TABLE IF NOT EXISTS prompt_renders (
  run_id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  slot_id TEXT NOT NULL,
  placement TEXT NOT NULL,
  layers TEXT NOT NULL DEFAULT '[]',
  sha256 TEXT NOT NULL,
  bytes INTEGER NOT NULL,
  estimated_tokens INTEGER NOT NULL DEFAULT 0,
  truncated BOOLEAN NOT NULL DEFAULT 0,
  redactions INTEGER NOT NULL DEFAULT 0,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (run_id, slot_id)
);

ALTER TABLE runs ADD COLUMN prompt_pack_sha TEXT;
ALTER TABLE runs ADD COLUMN pipeline_trace TEXT;
-- +goose Down
ALTER TABLE runs DROP COLUMN pipeline_trace;
ALTER TABLE runs DROP COLUMN prompt_pack_sha;
DROP TABLE IF EXISTS prompt_renders;
DROP TABLE IF EXISTS prompt_overrides;
