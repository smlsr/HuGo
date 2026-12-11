-- 0013_core_users.sql — HUMANIFYOS-CORE: people, user accounts, teams, roles, SSO groups, auth, credentials, sessions.
-- Laws: one core_person per natural person; one core_user per (person, enterprise, client) context with its own permissions;
--       core_user_passwd holds argon2id hashes only (never a reversible key); sessions are revocable; users are never deleted (status).
-- Roles are granted at a scope level (T-1): scope_type tenant (Client) | program | lob, plus platform / enterprise / team for the
-- roles that live above or below the spine. core_session carries the three claim columns (tid, pid, sid; '*' = level absent)
-- and the T-1 policy pair on its own columns (0012 header).
-- Proven by /HOSPACK/HOS/CORE/tools/db_check.sh: USR-person-link, USR-multi-team, USR-passwd-shape, USR-session-revoke, USR-session-scope.
-- DB tests run as loom_app_login (member of loom_app). Ends with its schema_migrations row.

CREATE TABLE IF NOT EXISTS core_person (
  person_id     TEXT PRIMARY KEY,
  primary_email TEXT,                             -- lowercased; may be null for SSO-only identities
  display_name  TEXT,
  link_key      TEXT,                             -- deterministic link hint (e.g. HR global id); nullable
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (primary_email)
);

-- One account per company context. The same person working for two clients has two rows here (different permissions).
CREATE TABLE IF NOT EXISTS core_user (
  user_id       TEXT PRIMARY KEY,
  person_id     TEXT NOT NULL REFERENCES core_person(person_id),
  enterprise_id TEXT NOT NULL REFERENCES core_enterprise(enterprise_id),
  client_id     TEXT REFERENCES core_client(client_id),    -- null = enterprise-level account (TTEC staff without a client)
  domain        TEXT,                                       -- quick-select key at login ('acme-retail'); null → selection page
  first_name    TEXT NOT NULL,
  last_name     TEXT NOT NULL,
  email         TEXT NOT NULL,                              -- lowercased; unique within enterprise
  sso_login     TEXT,                                       -- IdP principal (UPN)
  employee_id   TEXT,
  supervisor_user_id TEXT REFERENCES core_user(user_id),
  job_title     TEXT,
  job_code      TEXT,
  program_code  TEXT,                                       -- denormalised from HR feed; validated against core_program.code when client_id set
  team_code     TEXT,                                       -- denormalised from HR feed; validated against core_team.code
  start_date    DATE,
  end_date      DATE,
  is_admin      BOOLEAN NOT NULL DEFAULT false,             -- "User can be Admin (optional)" — grants client_admin scope on client_id
  status        TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('invited','active','inactive','locked')),
  attributes    JSONB NOT NULL DEFAULT '{}',                -- HR extras, never secrets
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (enterprise_id, email),
  UNIQUE (enterprise_id, sso_login),
  UNIQUE (enterprise_id, client_id, employee_id)
);
CREATE INDEX IF NOT EXISTS core_user_person ON core_user (person_id);
CREATE INDEX IF NOT EXISTS core_user_client ON core_user (client_id);

DO $$ BEGIN
  ALTER TABLE core_team ADD CONSTRAINT core_team_supervisor_fk FOREIGN KEY (supervisor_user_id) REFERENCES core_user(user_id);
EXCEPTION WHEN duplicate_object THEN NULL; END $$;

-- A user can be on many teams (job role per membership).
CREATE TABLE IF NOT EXISTS core_user_team (
  user_id       TEXT NOT NULL REFERENCES core_user(user_id),
  team_id       TEXT NOT NULL REFERENCES core_team(team_id),
  role          TEXT NOT NULL CHECK (role IN ('agent','team_lead','supervisor','manager')),
  is_primary    BOOLEAN NOT NULL DEFAULT false,
  effective_from DATE NOT NULL DEFAULT CURRENT_DATE,
  effective_to  DATE,
  PRIMARY KEY (user_id, team_id, effective_from)
);
CREATE INDEX IF NOT EXISTS core_user_team_team ON core_user_team (team_id);

-- Permission roles, scoped. scope_id references the entity named by scope_type (checked in core-api, not by FK — polymorphic):
-- platform '*' | enterprise enterprise_id | tenant tenant_id (Client) | program program_id (technical) | lob lob_id | team team_id.
-- A program grant is resolved as (core_user.client_id → tenant_id, scope_id) because program ids are per client (v1.3 Q-17):
-- a user without a client_id cannot hold a program grant (422 validation_failed pointer /scope_type, core-api).
CREATE TABLE IF NOT EXISTS core_user_role (
  grant_id      TEXT PRIMARY KEY,
  user_id       TEXT NOT NULL REFERENCES core_user(user_id),
  role          TEXT NOT NULL CHECK (role IN ('platform_admin','enterprise_admin','client_admin','program_manager','lob_manager','team_lead','agent','svc_engine')),
  scope_type    TEXT NOT NULL CHECK (scope_type IN ('platform','enterprise','tenant','program','lob','team')),
  scope_id      TEXT NOT NULL,                              -- '*' for platform; tenant_id for tenant; program_id for program (keyed with the user's client tenant, Q-17)
  granted_by    TEXT,
  granted_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (user_id, role, scope_type, scope_id)
);

CREATE TABLE IF NOT EXISTS core_user_sso_group (
  user_id       TEXT NOT NULL REFERENCES core_user(user_id),
  idp           TEXT NOT NULL,                              -- 'okta', 'entra'
  group_name    TEXT NOT NULL,
  synced_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, idp, group_name)
);

-- Group → role mapping so SSO groups grant roles on sync (enterprise-level config).
CREATE TABLE IF NOT EXISTS core_sso_group_role (
  enterprise_id TEXT NOT NULL REFERENCES core_enterprise(enterprise_id),
  idp           TEXT NOT NULL,
  group_name    TEXT NOT NULL,
  role          TEXT NOT NULL,
  scope_type    TEXT NOT NULL,
  scope_id      TEXT NOT NULL,
  PRIMARY KEY (enterprise_id, idp, group_name, role, scope_type, scope_id)
);

-- USERS_AUTH: how this account authenticates.
CREATE TABLE IF NOT EXISTS core_user_auth (
  user_id       TEXT PRIMARY KEY REFERENCES core_user(user_id),
  auth_type     TEXT NOT NULL CHECK (auth_type IN ('sso','standard')),
  idp           TEXT,                                       -- required when sso
  idp_subject   TEXT,                                       -- IdP 'sub'
  mfa_required  BOOLEAN NOT NULL DEFAULT false,
  failed_attempts INT NOT NULL DEFAULT 0,
  locked_until  TIMESTAMPTZ,
  last_login_at TIMESTAMPTZ,
  CHECK (auth_type <> 'sso' OR (idp IS NOT NULL AND idp_subject IS NOT NULL))
);

-- USERS_PASSWD: hash of the auth key. argon2id only. History for reuse checks.
CREATE TABLE IF NOT EXISTS core_user_passwd (
  user_id       TEXT NOT NULL REFERENCES core_user(user_id),
  algo          TEXT NOT NULL DEFAULT 'argon2id' CHECK (algo = 'argon2id'),
  params        TEXT NOT NULL,                              -- 'm=65536,t=3,p=4'
  salt          BYTEA NOT NULL,
  hash          BYTEA NOT NULL,
  set_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  must_change   BOOLEAN NOT NULL DEFAULT false,
  is_current    BOOLEAN NOT NULL DEFAULT true,
  PRIMARY KEY (user_id, set_at)
);
CREATE UNIQUE INDEX IF NOT EXISTS core_user_passwd_current ON core_user_passwd (user_id) WHERE is_current;

-- Sessions/tokens issued by core-api (the module behind UnpackToken). Token body is never stored; only its id and revocation.
-- Three session levels (T-1): tenant-admin (tid; pid '*', sid '*'), program (tid+pid; sid '*'), LOB (tid+pid+sid).
-- Revocation itself lives in the Dapr state store hos-revocations (Q-10, pkg/lib/revocation); this row is the audit/session list.
CREATE TABLE IF NOT EXISTS core_session (
  session_id    TEXT PRIMARY KEY,                           -- = token jti
  user_id       TEXT NOT NULL REFERENCES core_user(user_id),
  tenant_id     TEXT NOT NULL,                              -- tid in the token
  program_id    TEXT NOT NULL DEFAULT '*',                  -- pid in the token ('*' = claim absent)
  subtenant_id  TEXT NOT NULL DEFAULT '*',                  -- sid in the token ('*' = claim absent; sid requires pid)
  client_ref    TEXT,                                       -- oauth client id when service token; 'act' for an impersonation token (v3.1 Q-395); 'login_ticket' for the 5-minute select step
  act_eid       TEXT REFERENCES core_user(user_id),         -- v3.1 Q-395: the ADMIN acting as user_id on an impersonation token (claim act.sub); NULL otherwise
  issued_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  expires_at    TIMESTAMPTZ NOT NULL,
  revoked_at    TIMESTAMPTZ,
  ip            INET,
  user_agent    TEXT,
  FOREIGN KEY (tenant_id, program_id, subtenant_id) REFERENCES subtenants(tenant_id, program_id, subtenant_id),
  CHECK (subtenant_id = '*' OR program_id <> '*')
);
CREATE INDEX IF NOT EXISTS core_session_user ON core_session (user_id, expires_at);

-- T-1 policy pair on core_session's own scope columns (0012 header): a tenant-admin session lists every session of its Client,
-- a program session its program's and program-wide sessions, a LOB session its own.
ALTER TABLE core_session ENABLE ROW LEVEL SECURITY;
ALTER TABLE core_session FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS core_session_iso ON core_session;
CREATE POLICY core_session_iso ON core_session
  -- read: my tenant; my program or program-wide; my LOB or LOB-wide
  USING (tenant_id = current_setting('app.tenant_id', true)
     AND (coalesce(current_setting('app.program_id', true), '') = '' OR program_id = current_setting('app.program_id', true) OR program_id = '*')
     AND (coalesce(current_setting('app.subtenant_id', true), '') = '' OR subtenant_id = current_setting('app.subtenant_id', true) OR subtenant_id = '*'))
  -- write: a level may write only its own scope; writing '*' at a level requires that level's setting to be empty (i.e. a session above it)
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true)
     AND (coalesce(current_setting('app.program_id', true), '') = '' OR program_id = current_setting('app.program_id', true))
     AND (coalesce(current_setting('app.subtenant_id', true), '') = '' OR subtenant_id = current_setting('app.subtenant_id', true)));

-- Service accounts (engines, orchestrator) are users with role svc_engine and auth_type standard (client-credentials).

-- Audit txn anchor for core.user.*.v1 / core.auth.session.revoked.v1 (EVENTS.md §rules): txn.kind = 'core_user',
-- tenant = the user's client tenant_id or '_platform', program '*', subtenant '*'.
ALTER TABLE core_user ADD COLUMN IF NOT EXISTS audit_txn_id TEXT REFERENCES txn(txn_id);
-- >>> scope write guard (C-01)

-- A LOB or program session reads the tenant-admin and program-wide sessions through USING; without this guard it could
-- revoke or delete them (0001's scope_write_guard(), as on core_lob).
DROP TRIGGER IF EXISTS core_session_scope_write_guard ON core_session;
CREATE TRIGGER core_session_scope_write_guard BEFORE UPDATE OR DELETE ON core_session
  FOR EACH ROW EXECUTE FUNCTION scope_write_guard();
-- <<< scope write guard (C-01)

INSERT INTO schema_migrations (version, filename) VALUES (13, '0013_core_users.sql')
  ON CONFLICT (version) DO NOTHING;
