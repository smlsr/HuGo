-- ssokit reference schema (PostgreSQL 13+). Generalised from HumanifyOS migrations
-- 0013_core_users.sql (core_user_auth, core_user_role, core_user_sso_group, core_sso_group_role),
-- 0016_core_shared.sql (core_change_log) and 0040_core_oidc_provider.sql (core_oidc_provider).
--
-- The kit never runs this file. A host either adopts these tables or maps link.Directory,
-- provider.Store and oidc.StateStore onto tables it already has (docs/DATABASE.md). Names below
-- are suggestions; "org" is the host's top-level owner (enterprise, customer, workspace).
-- Idempotent.

-- The SSO columns of the host's account table. A host with a users table adds these columns
-- instead of creating sso_account.
CREATE TABLE IF NOT EXISTS sso_account (
  account_id     TEXT PRIMARY KEY,
  org_id         TEXT NOT NULL,                 -- link.Account.Org
  tenant_id      TEXT,                          -- link.Account.Tenant (optional)
  email          TEXT NOT NULL,                 -- matched case-insensitively
  sso_login      TEXT,                          -- IdP principal (UPN), also matched
  status         TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('invited','active','inactive','locked')),
  auth_type      TEXT NOT NULL CHECK (auth_type IN ('sso','standard')),   -- link.Account.SSO
  idp            TEXT,                          -- '' / NULL until the first SSO login binds it
  idp_subject    TEXT,                          -- the OIDC sub; set once by BindSubject
  last_login_at  TIMESTAMPTZ,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (org_id, email),
  UNIQUE (org_id, sso_login)
);
CREATE UNIQUE INDEX IF NOT EXISTS sso_account_subject_uq
  ON sso_account (org_id, idp, idp_subject) WHERE idp_subject IS NOT NULL AND idp_subject <> '';
CREATE INDEX IF NOT EXISTS sso_account_login_email ON sso_account (lower(email)) WHERE auth_type = 'sso';
CREATE INDEX IF NOT EXISTS sso_account_login_upn ON sso_account (lower(sso_login)) WHERE auth_type = 'sso';

-- Role grants. granted_by = 'sso:<idp>' marks the rows the group sync owns; any other value
-- (a user id, 'scim', 'seed') is never touched by the sync.
CREATE TABLE IF NOT EXISTS account_grant (
  grant_id     TEXT PRIMARY KEY,                -- link.Config.NewID (ULID in HumanifyOS)
  account_id   TEXT NOT NULL REFERENCES sso_account(account_id) ON DELETE CASCADE,
  role         TEXT NOT NULL,                   -- host vocabulary
  scope_type   TEXT NOT NULL,                   -- host vocabulary
  scope_id     TEXT NOT NULL,
  granted_by   TEXT,
  granted_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (account_id, role, scope_type, scope_id)
);

-- The groups the IdP sent on the last login, per idp. Replaced by every ApplySync.
CREATE TABLE IF NOT EXISTS sso_user_group (
  account_id   TEXT NOT NULL REFERENCES sso_account(account_id) ON DELETE CASCADE,
  idp          TEXT NOT NULL,
  group_name   TEXT NOT NULL,
  synced_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (account_id, idp, group_name)
);

-- IdP group -> grant mappings, per org and idp (link.GroupRole). Admin-managed.
CREATE TABLE IF NOT EXISTS sso_group_role (
  org_id       TEXT NOT NULL,
  idp          TEXT NOT NULL,
  group_name   TEXT NOT NULL,
  role         TEXT NOT NULL,
  scope_type   TEXT NOT NULL,
  scope_id     TEXT NOT NULL,
  PRIMARY KEY (org_id, idp, group_name, role, scope_type, scope_id)
);

-- Audit (link.Event). org_id may be '*' and account_id 'unknown' for sso_unknown_user, so neither
-- has a foreign key.
CREATE TABLE IF NOT EXISTS audit_event (
  event_id     TEXT PRIMARY KEY,
  org_id       TEXT NOT NULL,
  tenant_id    TEXT,
  account_id   TEXT NOT NULL,
  action       TEXT NOT NULL,                   -- sso_bound | sso_unknown_user | role_granted | role_revoked
  actor        TEXT NOT NULL,
  before       JSONB,
  after        JSONB,
  at           TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS audit_event_account ON audit_event (account_id, at DESC);

-- OIDC provider records (provider.Provider). No secret column: secret_ref names the secret in the
-- host's secret store; secret_set is derived for UIs.
CREATE TABLE IF NOT EXISTS oidc_provider (
  id             TEXT PRIMARY KEY,
  org_id         TEXT NOT NULL,
  scope_id       TEXT,                          -- provider.Provider.Scope: narrows to one part of org
  idp            TEXT NOT NULL CHECK (idp ~ '^[a-z][a-z0-9-]{0,31}$'),
  issuer         TEXT NOT NULL,
  audience       TEXT NOT NULL,                 -- provider.Provider.ClientID
  scopes         TEXT[] NOT NULL DEFAULT ARRAY['openid','email','profile']::text[],
  groups_claim   TEXT NOT NULL DEFAULT 'groups',
  redirect_uris  TEXT[] NOT NULL DEFAULT ARRAY[]::text[],
  secret_ref     TEXT,
  secret_set     BOOLEAN GENERATED ALWAYS AS (secret_ref IS NOT NULL AND btrim(secret_ref) <> '') STORED,
  enabled        BOOLEAN NOT NULL DEFAULT false,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS oidc_provider_scope_idp_uq ON oidc_provider (org_id, COALESCE(scope_id, ''), idp);
-- provider.Store: at most one enabled record per idp; EnabledByIDP reads through this index.
CREATE UNIQUE INDEX IF NOT EXISTS oidc_provider_enabled_idp_uq ON oidc_provider (idp) WHERE enabled;

-- Optional shared oidc.StateStore for more than one replica. Take is
--   DELETE FROM sso_login_state WHERE state = $1 AND expires_at > now() RETURNING pending;
-- pending holds the PKCE verifier and maybe the client secret: encrypt it (pgcrypto or the
-- application) and purge expired rows periodically.
CREATE TABLE IF NOT EXISTS sso_login_state (
  state        TEXT PRIMARY KEY,
  pending      BYTEA NOT NULL,                  -- encrypted JSON of oidc.Pending
  expires_at   TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS sso_login_state_expiry ON sso_login_state (expires_at);
