-- 0020_google_jit_oidc.sql  CR-017 / CAP-AUTH-GMAIL-JIT; expand-only, idempotent.
-- +goose Up
-- 1. Extend oidc_providers in place with provider_preset, JIT provisioning controls,
--    default personal plan, and optional verified email domain allowlist.
ALTER TABLE oidc_providers ADD COLUMN IF NOT EXISTS provider_preset text NOT NULL DEFAULT 'generic';
ALTER TABLE oidc_providers ADD COLUMN IF NOT EXISTS jit_provision boolean NOT NULL DEFAULT false;
ALTER TABLE oidc_providers ADD COLUMN IF NOT EXISTS jit_default_plan_id text NOT NULL DEFAULT 'free';
ALTER TABLE oidc_providers ADD COLUMN IF NOT EXISTS allowed_email_domains jsonb NOT NULL DEFAULT '[]'::jsonb;
CREATE INDEX IF NOT EXISTS idx_oidc_providers_enabled_preset ON oidc_providers (enabled, provider_preset, idp);

-- 2. Extend users in place with optional profile metadata backfilled from Google OIDC
--    verified claims without overwriting user-edited fields (IF NOT EXISTS for parallel 0021).
ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_url text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS locale text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS email_verified_at timestamptz;

-- 3. Global external OIDC identity bindings linking (issuer, subject) to canonical users.
CREATE TABLE IF NOT EXISTS identities (
  id char(26) PRIMARY KEY,
  user_id char(26) NOT NULL REFERENCES users ON DELETE CASCADE,
  idp text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  email text NOT NULL,
  email_verified boolean NOT NULL DEFAULT false,
  provider_preset text NOT NULL DEFAULT 'generic',
  linked_at timestamptz NOT NULL DEFAULT now(),
  last_used_at timestamptz,
  UNIQUE (issuer, subject),
  UNIQUE (user_id, issuer)
);
CREATE INDEX IF NOT EXISTS idx_identities_user_id ON identities (user_id);
CREATE INDEX IF NOT EXISTS idx_identities_email_lower ON identities (lower(email));

-- +goose Down
DROP INDEX IF EXISTS idx_identities_email_lower;
DROP INDEX IF EXISTS idx_identities_user_id;
DROP TABLE IF EXISTS identities;
ALTER TABLE users DROP COLUMN IF EXISTS email_verified_at;
ALTER TABLE users DROP COLUMN IF EXISTS locale;
ALTER TABLE users DROP COLUMN IF EXISTS avatar_url;
DROP INDEX IF EXISTS idx_oidc_providers_enabled_preset;
ALTER TABLE oidc_providers DROP COLUMN IF EXISTS allowed_email_domains;
ALTER TABLE oidc_providers DROP COLUMN IF EXISTS jit_default_plan_id;
ALTER TABLE oidc_providers DROP COLUMN IF EXISTS jit_provision;
ALTER TABLE oidc_providers DROP COLUMN IF EXISTS provider_preset;
