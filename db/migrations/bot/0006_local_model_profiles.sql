-- 0006_local_model_profiles.sql  Bot SQLite migration mirroring the tenant + bot
-- model selection tables and additive columns on bots, conversations, and runs
-- from db/migrations/0016_model_profiles_and_selection_policy.sql (omitting
-- cloud-only accounts/users FKs per D-033; JSONB as TEXT, timestamps as DATETIME).
-- +goose Up
CREATE TABLE IF NOT EXISTS model_profiles (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  scope TEXT NOT NULL CHECK (scope IN ('user', 'bot', 'account')),
  owner_user_id TEXT NOT NULL,
  bot_id TEXT REFERENCES bots(id),
  name TEXT NOT NULL,
  slug TEXT NOT NULL,
  description TEXT,
  instructions TEXT NOT NULL CHECK (length(instructions) BETWEEN 1 AND 4000),
  fallback_model_ref TEXT NOT NULL,
  default_reasoning_effort TEXT NOT NULL CHECK (default_reasoning_effort IN ('auto', 'none', 'low', 'medium', 'high', 'max')),
  is_default BOOLEAN NOT NULL DEFAULT 0,
  locked_by_org BOOLEAN NOT NULL DEFAULT 0,
  version INTEGER NOT NULL DEFAULT 1,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  deleted_at DATETIME,
  PRIMARY KEY (id),
  CHECK ((scope = 'bot' AND bot_id IS NOT NULL) OR (scope IN ('user', 'account') AND bot_id IS NULL))
);
CREATE INDEX IF NOT EXISTS idx_model_profiles_account ON model_profiles (account_id);
CREATE INDEX IF NOT EXISTS idx_model_profiles_account_scope ON model_profiles (account_id, scope);
CREATE INDEX IF NOT EXISTS idx_model_profiles_bot_id ON model_profiles (bot_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_model_profiles_active_slug
  ON model_profiles (
    account_id,
    scope,
    COALESCE(bot_id, ''),
    CASE WHEN scope = 'user' THEN owner_user_id ELSE '' END,
    slug
  )
  WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS account_model_policies (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT REFERENCES bots(id),
  role_name TEXT,
  lock_mode TEXT NOT NULL CHECK (lock_mode IN ('unrestricted', 'curated', 'profile_locked', 'cloud_auto_only')),
  locked_profile_id TEXT REFERENCES model_profiles(id),
  default_cloud_model TEXT,
  allowed_modes TEXT NOT NULL DEFAULT '["cloud","profile","manual"]',
  allow_custom_profile_text BOOLEAN NOT NULL DEFAULT 1,
  allow_local_byok BOOLEAN NOT NULL DEFAULT 1,
  allowed_cloud_models TEXT NOT NULL DEFAULT '[]',
  allowed_local_providers TEXT NOT NULL DEFAULT '[]',
  max_reasoning_effort TEXT NOT NULL CHECK (max_reasoning_effort IN ('auto', 'none', 'low', 'medium', 'high', 'max')),
  max_cost_tier TEXT NOT NULL CHECK (max_cost_tier IN ('economy', 'standard', 'flagship', 'unlimited')),
  version INTEGER NOT NULL DEFAULT 1,
  updated_by TEXT,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (id),
  CHECK (lock_mode <> 'profile_locked' OR locked_profile_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS idx_account_model_policies_account ON account_model_policies (account_id);
CREATE INDEX IF NOT EXISTS idx_account_model_policies_locked_profile
  ON account_model_policies (account_id, locked_profile_id)
  WHERE locked_profile_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_account_model_policies_scope
  ON account_model_policies (account_id, COALESCE(bot_id, ''), COALESCE(role_name, ''));

CREATE TABLE IF NOT EXISTS model_selection_receipts (
  selection_id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT NOT NULL,
  conversation_id TEXT NOT NULL,
  run_id TEXT,
  actor_user_id TEXT NOT NULL,
  mode_requested TEXT NOT NULL CHECK (mode_requested IN ('cloud', 'profile', 'manual')),
  profile_id TEXT,
  resolved_target TEXT NOT NULL,
  provider_scope TEXT NOT NULL CHECK (provider_scope IN ('cloud', 'local')),
  reasoning_effort TEXT NOT NULL CHECK (reasoning_effort IN ('auto', 'none', 'low', 'medium', 'high', 'max')),
  complexity TEXT NOT NULL DEFAULT '' CHECK (complexity IN ('', 'easy', 'medium', 'large', 'expert')),
  decision_source TEXT NOT NULL CHECK (decision_source IN ('direct', 'router_fast', 'fallback_heuristic')),
  rationale_short TEXT,
  router_latency_ms INTEGER NOT NULL DEFAULT 0 CHECK (router_latency_ms >= 0),
  created_at DATETIME NOT NULL,
  PRIMARY KEY (selection_id)
);
CREATE INDEX IF NOT EXISTS idx_model_selection_receipts_account ON model_selection_receipts (account_id);
CREATE INDEX IF NOT EXISTS idx_model_selection_receipts_bot_id ON model_selection_receipts (bot_id);
CREATE INDEX IF NOT EXISTS idx_model_selection_receipts_conversation_id ON model_selection_receipts (conversation_id);
CREATE INDEX IF NOT EXISTS idx_model_selection_receipts_created_at ON model_selection_receipts (created_at);

ALTER TABLE bots ADD COLUMN default_selection TEXT;

ALTER TABLE conversations ADD COLUMN active_selection TEXT;

ALTER TABLE runs ADD COLUMN selection_id TEXT;
ALTER TABLE runs ADD COLUMN selection_mode TEXT;
ALTER TABLE runs ADD COLUMN profile_id TEXT;
ALTER TABLE runs ADD COLUMN resolved_model TEXT;
ALTER TABLE runs ADD COLUMN reasoning_effort TEXT;

-- +goose Down
ALTER TABLE runs DROP COLUMN reasoning_effort;
ALTER TABLE runs DROP COLUMN resolved_model;
ALTER TABLE runs DROP COLUMN profile_id;
ALTER TABLE runs DROP COLUMN selection_mode;
ALTER TABLE runs DROP COLUMN selection_id;
ALTER TABLE conversations DROP COLUMN active_selection;
ALTER TABLE bots DROP COLUMN default_selection;
DROP TABLE IF EXISTS model_selection_receipts;
DROP TABLE IF EXISTS account_model_policies;
DROP TABLE IF EXISTS model_profiles;
