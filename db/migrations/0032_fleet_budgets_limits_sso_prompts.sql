-- 0032_fleet_budgets_limits_sso_prompts.sql  CR-035; expand-only, idempotent.
-- Adds:
--   1. Device creator/runner attribution columns on `devices`
--   2. Org global per-user monthly budget (`org_per_user_budgets`) + atomic once-per-period soft alert dedup (`per_user_budget_alerts`)
--   3. Single-active-IdP-per-organization partial unique index on `oidc_providers`
--   4. Immutable monotonically versioned Platform Pipeline & Prompts releases (`platform_pipeline_prompt_releases`)
-- +goose Up

ALTER TABLE devices ADD COLUMN IF NOT EXISTS created_by_user_id char(26);
ALTER TABLE devices ADD COLUMN IF NOT EXISTS run_by_user_id char(26);
CREATE INDEX IF NOT EXISTS idx_devices_created_by ON devices (account_id, created_by_user_id);
CREATE INDEX IF NOT EXISTS idx_devices_run_by ON devices (account_id, run_by_user_id);

CREATE TABLE IF NOT EXISTS org_per_user_budgets (
  account_id char(26) PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
  enabled boolean NOT NULL DEFAULT false,
  soft_budget_cents bigint NOT NULL DEFAULT 0 CHECK (soft_budget_cents >= 0),
  hard_budget_cents bigint NOT NULL DEFAULT 0 CHECK (hard_budget_cents >= 0),
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  updated_by text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
ALTER TABLE org_per_user_budgets ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS org_per_user_budgets_tenant_isolation ON org_per_user_budgets;
CREATE POLICY org_per_user_budgets_tenant_isolation
  ON org_per_user_budgets
  USING (account_id = NULLIF(current_setting('app.account_id', true), ''))
  WITH CHECK (account_id = NULLIF(current_setting('app.account_id', true), ''));

CREATE TABLE IF NOT EXISTS per_user_budget_alerts (
  account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  user_id char(26) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  period text NOT NULL,
  spend_cents bigint NOT NULL DEFAULT 0 CHECK (spend_cents >= 0),
  soft_budget_cents bigint NOT NULL DEFAULT 0 CHECK (soft_budget_cents >= 0),
  recipient_email text NOT NULL DEFAULT '',
  sent_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (account_id, user_id, period)
);
CREATE INDEX IF NOT EXISTS idx_per_user_budget_alerts_period ON per_user_budget_alerts (account_id, period);
ALTER TABLE per_user_budget_alerts ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS per_user_budget_alerts_tenant_isolation ON per_user_budget_alerts;
CREATE POLICY per_user_budget_alerts_tenant_isolation
  ON per_user_budget_alerts
  USING (account_id = NULLIF(current_setting('app.account_id', true), ''))
  WITH CHECK (account_id = NULLIF(current_setting('app.account_id', true), ''));

-- Normalize any pre-existing duplicate enabled OIDC providers per org (keep earliest id active)
-- before enforcing the CR-035 single-active-IdP-per-organization invariant.
UPDATE oidc_providers
SET enabled = false
WHERE enabled = true
  AND id NOT IN (
    SELECT MIN(id)
    FROM oidc_providers
    WHERE enabled = true
    GROUP BY account_id
  );
CREATE UNIQUE INDEX IF NOT EXISTS uq_oidc_providers_one_active_per_account
  ON oidc_providers (account_id)
  WHERE enabled = true;

CREATE TABLE IF NOT EXISTS platform_pipeline_prompt_releases (
  version bigint PRIMARY KEY CHECK (version >= 1),
  sha256 text NOT NULL,
  pipeline_config jsonb NOT NULL DEFAULT '{}'::jsonb,
  stages jsonb NOT NULL DEFAULT '[]'::jsonb,
  release_notes text NOT NULL DEFAULT '',
  published_by text NOT NULL DEFAULT '',
  published_by_email text NOT NULL DEFAULT '',
  published_by_name text NOT NULL DEFAULT '',
  restored_from_version bigint,
  published_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_platform_pipeline_prompt_releases_published_at
  ON platform_pipeline_prompt_releases (published_at DESC);

-- +goose Down
DROP INDEX IF EXISTS idx_platform_pipeline_prompt_releases_published_at;
DROP TABLE IF EXISTS platform_pipeline_prompt_releases;
DROP INDEX IF EXISTS uq_oidc_providers_one_active_per_account;
DROP POLICY IF EXISTS per_user_budget_alerts_tenant_isolation ON per_user_budget_alerts;
DROP INDEX IF EXISTS idx_per_user_budget_alerts_period;
DROP TABLE IF EXISTS per_user_budget_alerts;
DROP POLICY IF EXISTS org_per_user_budgets_tenant_isolation ON org_per_user_budgets;
DROP TABLE IF EXISTS org_per_user_budgets;
DROP INDEX IF EXISTS idx_devices_run_by;
DROP INDEX IF EXISTS idx_devices_created_by;
ALTER TABLE devices DROP COLUMN IF EXISTS run_by_user_id;
ALTER TABLE devices DROP COLUMN IF EXISTS created_by_user_id;
