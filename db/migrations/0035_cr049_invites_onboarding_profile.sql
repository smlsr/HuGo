-- 0035_cr049_invites_onboarding_profile.sql  CR-049; expand-only, idempotent.
-- Adds:
--   1. Required minimum user profile columns on `users` (`first_name`, `last_name`, `age`, `phone_number`)
--   2. System-protected `blocked` (`Blocked / Deactivated`) plan in `plans`
--   3. Platform onboarding default plan settings (`platform_onboarding_settings`)
--   4. Email-tracked invited users (`user_invites`)
-- +goose Up
ALTER TABLE users ADD COLUMN IF NOT EXISTS first_name text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS last_name text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS age integer;
ALTER TABLE users ADD COLUMN IF NOT EXISTS phone_number text;

-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint WHERE conname = 'users_age_range_check'
  ) THEN
    ALTER TABLE users
      ADD CONSTRAINT users_age_range_check
      CHECK (age IS NULL OR (age >= 13 AND age <= 150));
  END IF;
END
$$;
-- +goose StatementEnd

INSERT INTO plans (id, name, entitlements)
VALUES (
  'blocked',
  'Blocked / Deactivated',
  '{"description":"System-protected blocked/deactivated plan with zero compute, bot, companion, and inference access.","tier":"blocked","kind":"personal","price_cents":0,"price_monthly_cents":0,"currency":"USD","billing_interval":"month","status":"active","is_default":false,"is_public":false,"system_protected":true,"max_bots":0,"max_seats":1,"max_companions":0,"max_always_on":0,"allowed_sizes":[],"allowed_providers":[],"computer_hours_per_mo":0,"max_routines_per_bot":0,"monthly_token_limit":0,"monthly_spend_limit_usd":0,"storage_gb":0,"hugo_inference_enabled":false,"inference_credit_usd":0,"cloud_inference_models":[],"per_member_limits":{"enabled":true,"max_bots_per_member":0,"max_companions_per_member":0,"monthly_tokens_limit":0,"monthly_runs_limit":0,"monthly_spend_cents_limit":0},"aggregate_team_limits":{"enabled":true,"max_bots":0,"max_seats":1,"max_companions":0,"monthly_tokens_limit":0,"monthly_spend_cents_limit":0,"max_concurrent_runs":0}}'::jsonb
)
ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS platform_onboarding_settings (
  id text PRIMARY KEY DEFAULT 'default',
  default_signup_plan_id text NOT NULL DEFAULT 'free',
  default_jit_plan_id text NOT NULL DEFAULT 'free',
  updated_by text NOT NULL DEFAULT 'seed',
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1)
);

INSERT INTO platform_onboarding_settings (id, default_signup_plan_id, default_jit_plan_id, updated_by, updated_at, version)
VALUES ('default', 'free', 'free', 'migration', CURRENT_TIMESTAMP, 1)
ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS user_invites (
  id char(26) PRIMARY KEY,
  user_id char(26) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  email text NOT NULL UNIQUE,
  display_name text,
  plan_id text NOT NULL,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'claimed', 'revoked')),
  note text NOT NULL DEFAULT '',
  invited_by text NOT NULL DEFAULT 'seed',
  invited_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  claimed_at timestamptz,
  revoked_at timestamptz
);

CREATE INDEX IF NOT EXISTS idx_user_invites_status_invited_at
  ON user_invites (status, invited_at DESC);
CREATE INDEX IF NOT EXISTS idx_user_invites_user_id
  ON user_invites (user_id);

-- +goose Down
DROP INDEX IF EXISTS idx_user_invites_user_id;
DROP INDEX IF EXISTS idx_user_invites_status_invited_at;
DROP TABLE IF EXISTS user_invites;
DROP TABLE IF EXISTS platform_onboarding_settings;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_age_range_check;
ALTER TABLE users DROP COLUMN IF EXISTS phone_number;
ALTER TABLE users DROP COLUMN IF EXISTS age;
ALTER TABLE users DROP COLUMN IF EXISTS last_name;
ALTER TABLE users DROP COLUMN IF EXISTS first_name;
