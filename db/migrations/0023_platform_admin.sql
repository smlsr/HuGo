-- 0023_platform_admin.sql  CR-014 Platform Admin persistence, KMS secrets, maintenance, config revisions, and immutable audit (CAP-PLAT-ADMIN-STORE-API); expand-only and idempotent.
-- +goose Up

CREATE TABLE IF NOT EXISTS platform_admins (
  id text PRIMARY KEY,
  user_id text NOT NULL DEFAULT '',
  email text NOT NULL UNIQUE,
  canonical_role text NOT NULL DEFAULT 'operator' CHECK (canonical_role = 'operator'),
  role_label text NOT NULL DEFAULT 'Platform Admin',
  alias_of text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
  note text NOT NULL DEFAULT '',
  last_active_at timestamptz,
  created_by text NOT NULL DEFAULT 'seed',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_by text NOT NULL DEFAULT 'seed',
  updated_at timestamptz NOT NULL DEFAULT now(),
  revoked_at timestamptz,
  revoked_by text
);
CREATE INDEX IF NOT EXISTS idx_platform_admins_status ON platform_admins (status);
CREATE INDEX IF NOT EXISTS idx_platform_admins_user_id ON platform_admins (user_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_platform_admins_active_user_id
  ON platform_admins (user_id)
  WHERE status = 'active' AND user_id <> '';

CREATE TABLE IF NOT EXISTS platform_maintenance (
  id text PRIMARY KEY DEFAULT 'default',
  maintenance_mode boolean NOT NULL DEFAULT false,
  drain_state text NOT NULL DEFAULT 'idle' CHECK (drain_state IN ('idle', 'draining', 'drained')),
  cache_state text NOT NULL DEFAULT 'warm' CHECK (cache_state IN ('warm', 'reconciling', 'cold')),
  fleet_version text NOT NULL DEFAULT '0.1.0.0.dev',
  fleet_health text NOT NULL DEFAULT 'ok' CHECK (fleet_health IN ('ok', 'degraded', 'maintenance')),
  reason text NOT NULL DEFAULT '',
  updated_by text NOT NULL DEFAULT 'seed',
  updated_at timestamptz NOT NULL DEFAULT now(),
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1)
);

CREATE TABLE IF NOT EXISTS platform_secrets (
  id text PRIMARY KEY,
  name text NOT NULL UNIQUE,
  plane text NOT NULL DEFAULT 'platform_managed' CHECK (plane = 'platform_managed'),
  provider text NOT NULL,
  service text NOT NULL DEFAULT 'bifrost',
  secret_ref text NOT NULL DEFAULT '',
  fingerprint text NOT NULL,
  active_version bigint NOT NULL DEFAULT 1 CHECK (active_version >= 1),
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
  health text NOT NULL DEFAULT 'ok' CHECK (health IN ('ok', 'pending_ref', 'revoked')),
  ciphertext bytea,
  dek_wrapped bytea,
  kms_key_version text NOT NULL DEFAULT '',
  rotated_at timestamptz,
  revoked_at timestamptz,
  created_by text NOT NULL DEFAULT 'seed',
  updated_by text NOT NULL DEFAULT 'seed',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_platform_secrets_provider ON platform_secrets (provider);
CREATE INDEX IF NOT EXISTS idx_platform_secrets_service ON platform_secrets (service);
CREATE INDEX IF NOT EXISTS idx_platform_secrets_status ON platform_secrets (status);

CREATE TABLE IF NOT EXISTS platform_secret_versions (
  id text PRIMARY KEY,
  secret_id text NOT NULL REFERENCES platform_secrets (id) ON DELETE CASCADE,
  version_num bigint NOT NULL CHECK (version_num >= 1),
  secret_ref text NOT NULL DEFAULT '',
  fingerprint text NOT NULL,
  ciphertext bytea,
  dek_wrapped bytea,
  kms_key_version text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'superseded', 'revoked')),
  created_by text NOT NULL DEFAULT 'seed',
  created_at timestamptz NOT NULL DEFAULT now(),
  revoked_at timestamptz,
  revoked_by text,
  UNIQUE (secret_id, version_num)
);
CREATE INDEX IF NOT EXISTS idx_platform_secret_versions_secret ON platform_secret_versions (secret_id, version_num DESC);

CREATE TABLE IF NOT EXISTS platform_config_revisions (
  id text PRIMARY KEY,
  component text NOT NULL CHECK (component IN ('maintenance', 'otel', 'bifrost')),
  revision bigint NOT NULL CHECK (revision >= 1),
  digest text NOT NULL,
  storage_ref text NOT NULL DEFAULT '',
  summary text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('draft', 'validated', 'active', 'rolled_back', 'failed')),
  metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_by text NOT NULL DEFAULT 'seed',
  created_at timestamptz NOT NULL DEFAULT now(),
  applied_at timestamptz,
  UNIQUE (component, revision)
);
CREATE INDEX IF NOT EXISTS idx_platform_config_revisions_component ON platform_config_revisions (component, revision DESC);

CREATE TABLE IF NOT EXISTS platform_admin_audit (
  id text PRIMARY KEY,
  at timestamptz NOT NULL,
  actor text NOT NULL,
  action text NOT NULL,
  resource_type text NOT NULL,
  resource_id text NOT NULL,
  outcome text NOT NULL CHECK (outcome IN ('allow', 'deny', 'error')),
  reason text NOT NULL DEFAULT '',
  metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
  hash_prev text NOT NULL,
  hash text NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_platform_admin_audit_at ON platform_admin_audit (at DESC);
CREATE INDEX IF NOT EXISTS idx_platform_admin_audit_resource ON platform_admin_audit (resource_type, resource_id, id DESC);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION hugo_platform_admin_audit_immutable()
RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'platform_admin_audit rows are immutable';
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS trg_platform_admin_audit_immutable ON platform_admin_audit;
CREATE TRIGGER trg_platform_admin_audit_immutable
  BEFORE UPDATE ON platform_admin_audit
  FOR EACH ROW EXECUTE FUNCTION hugo_platform_admin_audit_immutable();

-- +goose Down
DROP TRIGGER IF EXISTS trg_platform_admin_audit_immutable ON platform_admin_audit;
DROP FUNCTION IF EXISTS hugo_platform_admin_audit_immutable();
DROP TABLE IF EXISTS platform_admin_audit;
DROP TABLE IF EXISTS platform_config_revisions;
DROP TABLE IF EXISTS platform_secret_versions;
DROP TABLE IF EXISTS platform_secrets;
DROP TABLE IF EXISTS platform_maintenance;
DROP TABLE IF EXISTS platform_admins;
