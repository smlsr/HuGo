-- 0023_prompt_registry.sql  CR-018 / CAP-AGENT-PIPELINE (0018..0022 reserved by open CR-016/CR-017 branches);
-- expand-only, idempotent. Prompt slot overrides resolved platform -> account -> bot -> channel|board -> routine -> task
-- (D-077), immutable revisions, sampled per-run renders and the run prompt fingerprint (G15).
-- +goose Up
CREATE TABLE IF NOT EXISTS prompt_overrides (
  id char(26),
  account_id char(26),
  scope_kind text NOT NULL CHECK (scope_kind IN ('platform', 'account', 'bot', 'channel', 'board', 'routine', 'task')),
  scope_id text NOT NULL DEFAULT '',
  slot_id text NOT NULL,
  mode text NOT NULL CHECK (mode IN ('replace', 'append', 'prepend', 'disable')),
  template text NOT NULL,
  vars_default jsonb NOT NULL DEFAULT '{}',
  status text NOT NULL CHECK (status IN ('draft', 'active', 'archived')),
  version bigint NOT NULL,
  checksum text NOT NULL,
  note text,
  created_by char(26) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (id),
  CHECK ((scope_kind = 'platform') = (account_id IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_prompt_overrides_active
  ON prompt_overrides (COALESCE(account_id, ''), scope_kind, scope_id, slot_id) WHERE status = 'active';
CREATE INDEX IF NOT EXISTS idx_prompt_overrides_account ON prompt_overrides (account_id);
CREATE INDEX IF NOT EXISTS idx_prompt_overrides_slot ON prompt_overrides (slot_id, scope_kind);
ALTER TABLE prompt_overrides ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS prompt_override_revisions (
  id char(26),
  account_id char(26),
  override_id char(26) NOT NULL REFERENCES prompt_overrides,
  version bigint NOT NULL,
  mode text NOT NULL,
  status text NOT NULL,
  template text NOT NULL,
  checksum text NOT NULL,
  actor char(26) NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id),
  UNIQUE (override_id, version)
);
CREATE INDEX IF NOT EXISTS idx_prompt_override_revisions_account ON prompt_override_revisions (account_id);
ALTER TABLE prompt_override_revisions ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS prompt_renders (
  run_id char(26) NOT NULL,
  account_id char(26) NOT NULL,
  slot_id text NOT NULL,
  placement text NOT NULL,
  layers jsonb NOT NULL DEFAULT '[]',
  sha256 text NOT NULL,
  bytes integer NOT NULL,
  estimated_tokens integer NOT NULL DEFAULT 0,
  truncated boolean NOT NULL DEFAULT false,
  redactions integer NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (run_id, slot_id)
);
CREATE INDEX IF NOT EXISTS idx_prompt_renders_account ON prompt_renders (account_id);
ALTER TABLE prompt_renders ENABLE ROW LEVEL SECURITY;

ALTER TABLE runs ADD COLUMN IF NOT EXISTS prompt_pack_sha text;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS pipeline_trace jsonb;
-- +goose Down
ALTER TABLE runs DROP COLUMN IF EXISTS pipeline_trace;
ALTER TABLE runs DROP COLUMN IF EXISTS prompt_pack_sha;
DROP TABLE IF EXISTS prompt_renders;
DROP TABLE IF EXISTS prompt_override_revisions;
DROP TABLE IF EXISTS prompt_overrides;
