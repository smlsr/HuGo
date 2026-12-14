-- 0034_jev_routing_profiles_dip_billing.sql  CR-037; expand-only, idempotent.
-- Three-level JEV Auto & Custom Model Routing Profiles + mandatory JEV Dip Billing:
--   - Level 1 (Platform Cloud): platform_jev_settings + platform-scope jev_routing_profiles
--   - Level 2 (Team / Org): team_jev_policies + team-scope jev_routing_profiles
--   - Level 3 (Individual / User): individual-scope jev_routing_profiles
-- +goose Up
CREATE TABLE IF NOT EXISTS platform_jev_settings (
  id text PRIMARY KEY DEFAULT 'default',
  enabled boolean NOT NULL DEFAULT true,
  classifier_model text NOT NULL DEFAULT 'gemini-2.5-flash',
  dip_fee_micros bigint NOT NULL DEFAULT 500 CHECK (dip_fee_micros >= 0),
  dip_sku text NOT NULL DEFAULT 'jev-decision-dip',
  include_classifier_tokens boolean NOT NULL DEFAULT true,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  updated_by text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS jev_routing_profiles (
  id char(26) PRIMARY KEY,
  scope text NOT NULL CHECK (scope IN ('platform', 'team', 'individual')),
  account_id char(26) REFERENCES accounts(id) ON DELETE CASCADE,
  owner_user_id char(26) REFERENCES users(id) ON DELETE CASCADE,
  slug text NOT NULL,
  display_name text NOT NULL,
  description text NOT NULL DEFAULT '',
  is_system boolean NOT NULL DEFAULT false,
  enabled boolean NOT NULL DEFAULT true,
  cost_weight integer NOT NULL DEFAULT 34 CHECK (cost_weight BETWEEN 0 AND 100),
  quality_weight integer NOT NULL DEFAULT 33 CHECK (quality_weight BETWEEN 0 AND 100),
  latency_weight integer NOT NULL DEFAULT 33 CHECK (latency_weight BETWEEN 0 AND 100),
  simple_max_chars integer NOT NULL DEFAULT 320 CHECK (simple_max_chars >= 0),
  complex_min_chars integer NOT NULL DEFAULT 1800 CHECK (complex_min_chars >= 0),
  max_cost_tier text NOT NULL DEFAULT 'flagship' CHECK (max_cost_tier IN ('economy', 'standard', 'flagship')),
  candidate_models jsonb NOT NULL DEFAULT '[]'::jsonb,
  routing_rules jsonb NOT NULL DEFAULT '{}'::jsonb,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_by text NOT NULL DEFAULT '',
  updated_by text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  CHECK (
    (scope = 'platform' AND account_id IS NULL AND owner_user_id IS NULL)
    OR (scope = 'team' AND account_id IS NOT NULL AND owner_user_id IS NULL)
    OR (scope = 'individual' AND account_id IS NOT NULL AND owner_user_id IS NOT NULL)
  )
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_jev_routing_profiles_scope_slug
  ON jev_routing_profiles (scope, COALESCE(account_id, ''), COALESCE(owner_user_id, ''), LOWER(slug));
CREATE INDEX IF NOT EXISTS idx_jev_routing_profiles_scope_account
  ON jev_routing_profiles (scope, account_id, enabled);
CREATE INDEX IF NOT EXISTS idx_jev_routing_profiles_owner
  ON jev_routing_profiles (account_id, owner_user_id, enabled);
ALTER TABLE jev_routing_profiles ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS jev_routing_profiles_tenant_isolation ON jev_routing_profiles;
CREATE POLICY jev_routing_profiles_tenant_isolation
  ON jev_routing_profiles
  USING (
    scope = 'platform'
    OR account_id = NULLIF(current_setting('app.account_id', true), '')
  )
  WITH CHECK (
    scope = 'platform'
    OR account_id = NULLIF(current_setting('app.account_id', true), '')
  );

CREATE TABLE IF NOT EXISTS team_jev_policies (
  account_id char(26) PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
  allow_personal_routing_profiles boolean NOT NULL DEFAULT true,
  platform_profiles_configured boolean NOT NULL DEFAULT false,
  enabled_platform_profile_ids jsonb NOT NULL DEFAULT '[]'::jsonb,
  default_profile_id char(26),
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  updated_by text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
ALTER TABLE team_jev_policies ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS team_jev_policies_tenant_isolation ON team_jev_policies;
CREATE POLICY team_jev_policies_tenant_isolation
  ON team_jev_policies
  USING (account_id = NULLIF(current_setting('app.account_id', true), ''))
  WITH CHECK (account_id = NULLIF(current_setting('app.account_id', true), ''));

-- +goose Down
DROP POLICY IF EXISTS team_jev_policies_tenant_isolation ON team_jev_policies;
DROP TABLE IF EXISTS team_jev_policies;
DROP POLICY IF EXISTS jev_routing_profiles_tenant_isolation ON jev_routing_profiles;
DROP INDEX IF EXISTS idx_jev_routing_profiles_owner;
DROP INDEX IF EXISTS idx_jev_routing_profiles_scope_account;
DROP INDEX IF EXISTS uq_jev_routing_profiles_scope_slug;
DROP TABLE IF EXISTS jev_routing_profiles;
DROP TABLE IF EXISTS platform_jev_settings;
