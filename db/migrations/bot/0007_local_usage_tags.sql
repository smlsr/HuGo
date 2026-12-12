-- 0007_local_usage_tags.sql  Bot SQLite mirror for CR-012 / CAP-BIL-METER (0004..0006 reserved
-- for parallel waves). Stores local BYOK and local-engine usage events durably offline until
-- projected to cloud usage_ledger via SYNC-OUTBOX -> SYNC-INGEST with billed_cost_micros = 0.
-- Foreign keys referencing cloud-only accounts are omitted per D-033.
-- +goose Up
CREATE TABLE IF NOT EXISTS local_usage_events (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  idempotency_key TEXT,
  at DATETIME NOT NULL,
  kind TEXT NOT NULL,
  call_kind TEXT NOT NULL DEFAULT 'turn',
  hosted_by TEXT NOT NULL DEFAULT 'local',
  provider TEXT NOT NULL DEFAULT '',
  model TEXT,
  model_ref TEXT,
  sku TEXT,
  unit_kind TEXT NOT NULL DEFAULT 'token',
  quantity INTEGER NOT NULL DEFAULT 0,
  bot_id TEXT,
  user_id TEXT,
  conversation_id TEXT,
  run_id TEXT,
  root_run_id TEXT,
  step_index INTEGER,
  tool_call_id TEXT,
  selection_id TEXT,
  routine_run_id TEXT,
  computer_id TEXT,
  browser_session_id TEXT,
  upstream_id TEXT,
  input_tokens INTEGER,
  uncached_input_tokens INTEGER NOT NULL DEFAULT 0,
  cache_read_tokens INTEGER NOT NULL DEFAULT 0,
  cache_write_tokens INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER,
  reasoning_tokens INTEGER NOT NULL DEFAULT 0,
  total_tokens INTEGER NOT NULL DEFAULT 0,
  embedding_tokens INTEGER NOT NULL DEFAULT 0,
  audio_input_seconds INTEGER NOT NULL DEFAULT 0,
  audio_output_seconds INTEGER NOT NULL DEFAULT 0,
  image_count INTEGER NOT NULL DEFAULT 0,
  seconds INTEGER,
  bytes INTEGER NOT NULL DEFAULT 0,
  latency_ms INTEGER NOT NULL DEFAULT 0,
  outcome TEXT NOT NULL DEFAULT 'ok',
  provider_cost_micros INTEGER NOT NULL DEFAULT 0,
  markup_micros INTEGER NOT NULL DEFAULT 0,
  billed_cost_micros INTEGER NOT NULL DEFAULT 0,
  estimated_provider_cost_micros INTEGER NOT NULL DEFAULT 0,
  cost_micros INTEGER NOT NULL DEFAULT 0,
  rate_card_version TEXT NOT NULL DEFAULT 'v1',
  tags TEXT NOT NULL DEFAULT '{}',
  synced BOOLEAN NOT NULL DEFAULT 0,
  PRIMARY KEY (id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_local_usage_events_account_idempotency
  ON local_usage_events (account_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_local_usage_events_account_at_desc
  ON local_usage_events (account_id, at DESC);
CREATE INDEX IF NOT EXISTS idx_local_usage_events_account_synced_at
  ON local_usage_events (account_id, synced, at ASC);
CREATE INDEX IF NOT EXISTS idx_local_usage_events_account_bot_at
  ON local_usage_events (account_id, bot_id, at DESC);
CREATE INDEX IF NOT EXISTS idx_local_usage_events_account_run
  ON local_usage_events (account_id, run_id);
CREATE INDEX IF NOT EXISTS idx_local_usage_events_account_root_run
  ON local_usage_events (account_id, root_run_id);

-- +goose Down
DROP TABLE IF EXISTS local_usage_events;
