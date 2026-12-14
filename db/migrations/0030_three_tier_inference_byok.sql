-- 0030_three_tier_inference_byok.sql  CR-031; expand-only, idempotent.
-- Three-tier inference governance & vaulted BYOK credentials:
--   - Tier 2 (Org/Team): team_inference_policies, team_byok_keys
--   - Tier 3 (User Personal): user_byok_keys, user_byok_models
-- Strictly isolated from Tier 1 platform_secrets (platform_managed Cloud Bifrost plane).
-- +goose Up
CREATE TABLE IF NOT EXISTS team_inference_policies (
  account_id char(26) PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
  team_token_enabled boolean NOT NULL DEFAULT true,
  team_byok_enabled boolean NOT NULL DEFAULT true,
  monthly_budget_micros bigint NOT NULL DEFAULT 0 CHECK (monthly_budget_micros >= 0),
  enabled_models jsonb NOT NULL DEFAULT '[]'::jsonb,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  updated_by text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
ALTER TABLE team_inference_policies ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS team_byok_keys (
  id char(26) PRIMARY KEY,
  account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  provider text NOT NULL CHECK (provider IN ('openai', 'anthropic', 'google', 'xai', 'compat')),
  label text NOT NULL,
  base_url text NOT NULL DEFAULT '',
  fingerprint text NOT NULL,
  ciphertext bytea,
  dek_wrapped bytea,
  kms_key_version text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
  created_by text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  rotated_at timestamptz,
  revoked_at timestamptz,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1)
);
CREATE INDEX IF NOT EXISTS idx_team_byok_keys_account ON team_byok_keys (account_id, status);
ALTER TABLE team_byok_keys ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS user_byok_keys (
  id char(26) PRIMARY KEY,
  account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  user_id char(26) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  provider text NOT NULL CHECK (provider IN ('openai', 'anthropic', 'google', 'xai', 'compat')),
  label text NOT NULL,
  base_url text NOT NULL DEFAULT '',
  fingerprint text NOT NULL,
  ciphertext bytea,
  dek_wrapped bytea,
  kms_key_version text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  rotated_at timestamptz,
  revoked_at timestamptz,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1)
);
CREATE INDEX IF NOT EXISTS idx_user_byok_keys_owner ON user_byok_keys (account_id, user_id, status);
ALTER TABLE user_byok_keys ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS user_byok_models (
  id char(26) PRIMARY KEY,
  account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  user_id char(26) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  key_id char(26) NOT NULL REFERENCES user_byok_keys(id) ON DELETE CASCADE,
  provider text NOT NULL CHECK (provider IN ('openai', 'anthropic', 'google', 'xai', 'compat')),
  model_id text NOT NULL,
  display_name text NOT NULL,
  model_ref text NOT NULL,
  enabled boolean NOT NULL DEFAULT true,
  supports_tools boolean NOT NULL DEFAULT true,
  supports_vision boolean NOT NULL DEFAULT false,
  context_window integer NOT NULL DEFAULT 128000 CHECK (context_window >= 1024),
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (account_id, user_id, model_ref)
);
CREATE INDEX IF NOT EXISTS idx_user_byok_models_owner ON user_byok_models (account_id, user_id, enabled);
ALTER TABLE user_byok_models ENABLE ROW LEVEL SECURITY;

-- +goose Down
DROP INDEX IF EXISTS idx_user_byok_models_owner;
DROP TABLE IF EXISTS user_byok_models;
DROP INDEX IF EXISTS idx_user_byok_keys_owner;
DROP TABLE IF EXISTS user_byok_keys;
DROP INDEX IF EXISTS idx_team_byok_keys_account;
DROP TABLE IF EXISTS team_byok_keys;
DROP TABLE IF EXISTS team_inference_policies;
