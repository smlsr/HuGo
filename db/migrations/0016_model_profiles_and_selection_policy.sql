-- 0016_model_profiles_and_selection_policy.sql  Expand-only CR-010 model
-- profiles, account model governance policies, non-content selection receipts,
-- and additive selection/catalog columns (CAP-MDL-SCHEMA, D-065..D-069); idempotent.
-- +goose Up
CREATE TABLE IF NOT EXISTS model_profiles (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  scope text NOT NULL CHECK (scope IN ('user', 'bot', 'account')),
  owner_user_id char(26) NOT NULL REFERENCES users,
  bot_id char(26) REFERENCES bots,
  name text NOT NULL,
  slug text NOT NULL,
  description text,
  instructions text NOT NULL CHECK (char_length(instructions) BETWEEN 1 AND 4000),
  fallback_model_ref text NOT NULL,
  default_reasoning_effort text NOT NULL CHECK (default_reasoning_effort IN ('auto', 'none', 'low', 'medium', 'high', 'max')),
  is_default boolean NOT NULL DEFAULT false,
  locked_by_org boolean NOT NULL DEFAULT false,
  version bigint NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  deleted_at timestamptz,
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
    (COALESCE(bot_id, '')),
    (CASE WHEN scope = 'user' THEN owner_user_id ELSE '' END),
    slug
  )
  WHERE deleted_at IS NULL;
ALTER TABLE model_profiles ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS account_model_policies (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  bot_id char(26) REFERENCES bots,
  role_name text,
  lock_mode text NOT NULL CHECK (lock_mode IN ('unrestricted', 'curated', 'profile_locked', 'cloud_auto_only')),
  locked_profile_id char(26) REFERENCES model_profiles,
  default_cloud_model text,
  allowed_modes jsonb NOT NULL DEFAULT '["cloud","profile","manual"]'::jsonb,
  allow_custom_profile_text boolean NOT NULL DEFAULT true,
  allow_local_byok boolean NOT NULL DEFAULT true,
  allowed_cloud_models jsonb NOT NULL DEFAULT '[]'::jsonb,
  allowed_local_providers jsonb NOT NULL DEFAULT '[]'::jsonb,
  max_reasoning_effort text NOT NULL CHECK (max_reasoning_effort IN ('auto', 'none', 'low', 'medium', 'high', 'max')),
  max_cost_tier text NOT NULL CHECK (max_cost_tier IN ('economy', 'standard', 'flagship', 'unlimited')),
  version bigint NOT NULL DEFAULT 1,
  updated_by char(26),
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (id),
  CHECK (lock_mode <> 'profile_locked' OR locked_profile_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS idx_account_model_policies_account ON account_model_policies (account_id);
CREATE INDEX IF NOT EXISTS idx_account_model_policies_locked_profile
  ON account_model_policies (account_id, locked_profile_id)
  WHERE locked_profile_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_account_model_policies_scope
  ON account_model_policies (account_id, COALESCE(bot_id, ''), COALESCE(role_name, ''));
ALTER TABLE account_model_policies ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS model_selection_receipts (
  selection_id char(26),
  account_id char(26) NOT NULL,
  bot_id char(26) NOT NULL,
  conversation_id char(26) NOT NULL,
  run_id char(26),
  actor_user_id char(26) NOT NULL,
  mode_requested text NOT NULL CHECK (mode_requested IN ('cloud', 'profile', 'manual')),
  profile_id char(26),
  resolved_target text NOT NULL,
  provider_scope text NOT NULL CHECK (provider_scope IN ('cloud', 'local')),
  reasoning_effort text NOT NULL CHECK (reasoning_effort IN ('auto', 'none', 'low', 'medium', 'high', 'max')),
  complexity text NOT NULL DEFAULT '' CHECK (complexity IN ('', 'easy', 'medium', 'large', 'expert')),
  decision_source text NOT NULL CHECK (decision_source IN ('direct', 'router_fast', 'fallback_heuristic')),
  rationale_short text,
  router_latency_ms integer NOT NULL DEFAULT 0 CHECK (router_latency_ms >= 0),
  created_at timestamptz NOT NULL,
  PRIMARY KEY (selection_id)
);
CREATE INDEX IF NOT EXISTS idx_model_selection_receipts_account ON model_selection_receipts (account_id);
CREATE INDEX IF NOT EXISTS idx_model_selection_receipts_bot_id ON model_selection_receipts (bot_id);
CREATE INDEX IF NOT EXISTS idx_model_selection_receipts_conversation_id ON model_selection_receipts (conversation_id);
CREATE INDEX IF NOT EXISTS idx_model_selection_receipts_created_at ON model_selection_receipts (created_at);
ALTER TABLE model_selection_receipts ENABLE ROW LEVEL SECURITY;

ALTER TABLE bots ADD COLUMN IF NOT EXISTS default_selection jsonb;

ALTER TABLE conversations ADD COLUMN IF NOT EXISTS active_selection jsonb;

ALTER TABLE runs ADD COLUMN IF NOT EXISTS selection_id char(26);
ALTER TABLE runs ADD COLUMN IF NOT EXISTS selection_mode text;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS profile_id char(26);
ALTER TABLE runs ADD COLUMN IF NOT EXISTS resolved_model text;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS reasoning_effort text;

ALTER TABLE price_list ADD COLUMN IF NOT EXISTS aliases jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS cost_tier text NOT NULL DEFAULT 'standard';
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS supports_reasoning_effort boolean NOT NULL DEFAULT false;
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS router_eligible boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE price_list DROP COLUMN IF EXISTS router_eligible;
ALTER TABLE price_list DROP COLUMN IF EXISTS supports_reasoning_effort;
ALTER TABLE price_list DROP COLUMN IF EXISTS cost_tier;
ALTER TABLE price_list DROP COLUMN IF EXISTS aliases;
ALTER TABLE runs DROP COLUMN IF EXISTS reasoning_effort;
ALTER TABLE runs DROP COLUMN IF EXISTS resolved_model;
ALTER TABLE runs DROP COLUMN IF EXISTS profile_id;
ALTER TABLE runs DROP COLUMN IF EXISTS selection_mode;
ALTER TABLE runs DROP COLUMN IF EXISTS selection_id;
ALTER TABLE conversations DROP COLUMN IF EXISTS active_selection;
ALTER TABLE bots DROP COLUMN IF EXISTS default_selection;
DROP TABLE IF EXISTS model_selection_receipts;
DROP TABLE IF EXISTS account_model_policies;
DROP TABLE IF EXISTS model_profiles;
