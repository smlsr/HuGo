-- 0040_core_oidc_provider.sql — AD-67: OIDC provider records (CORE, after the reserved blocks).
-- One row is an identity provider for an enterprise, optionally narrowed to one CORE client.
-- audience is the OIDC client id, checked as the id_token audience. There is no client-secret
-- column: secret_ref is a Secret Manager reference and secret_set is true only when that
-- reference is stored. Login still accepts an idp that exists only in CORE_OIDC_ISSUERS.
-- Numbers 0033–0039 stay unused. Idempotent: a second apply changes nothing.
-- Control plane, no RLS (scope is enforced in core-api). Ends with schema_migrations version 40.

CREATE TABLE IF NOT EXISTS core_oidc_provider (
  id             TEXT PRIMARY KEY,
  enterprise_id  TEXT NOT NULL REFERENCES core_enterprise(enterprise_id),
  client_id      TEXT NULL REFERENCES core_client(client_id),
  idp            TEXT NOT NULL,
  issuer         TEXT NOT NULL,
  audience       TEXT NOT NULL,
  scopes         TEXT[] NOT NULL DEFAULT ARRAY['openid','email','profile']::text[],
  groups_claim   TEXT NOT NULL DEFAULT 'groups',
  redirect_uris  TEXT[] NOT NULL DEFAULT ARRAY[]::text[],
  secret_ref     TEXT NULL,
  secret_set     BOOLEAN NOT NULL DEFAULT false,
  enabled        BOOLEAN NOT NULL DEFAULT false,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT core_oidc_provider_secret_set_chk CHECK (
    secret_set = (secret_ref IS NOT NULL AND btrim(secret_ref) <> ''))
);

CREATE UNIQUE INDEX IF NOT EXISTS core_oidc_provider_scope_idp_uq
  ON core_oidc_provider (enterprise_id, COALESCE(client_id, ''), idp);

CREATE UNIQUE INDEX IF NOT EXISTS core_oidc_provider_enabled_idp_uq
  ON core_oidc_provider (idp) WHERE enabled;

GRANT SELECT, INSERT, UPDATE, DELETE ON core_oidc_provider TO loom_app;

INSERT INTO schema_migrations (version, filename) VALUES (40, '0040_core_oidc_provider.sql')
  ON CONFLICT (version) DO NOTHING;
