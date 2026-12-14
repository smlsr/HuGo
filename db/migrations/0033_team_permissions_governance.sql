-- 0033_team_permissions_governance.sql  CR-036; expand-only, idempotent.
-- Team / Org Permissions governance and per-member Team MCP auth:
--   - team_permissions_policies: Org-level toggles for Personal MCP + MCP Allow List,
--     Personal Integrations/Skills/Plugins/BYOK, Cloud Inference, and Allowed Models.
--   - team_mcp_servers: Team-Enabled MCP Server definitions shared across Org members
--     with database-enforced CHECK (per_member_auth = true).
--   - team_mcp_member_auth: Per-member vault-sealed credentials keyed by (account_id, server_id, user_id).
--   - team_shared_integrations: Team-Enabled Integrations shared with Org members.
--   - team_shared_skills: Team Skills shared with Org members.
--   - team_shared_plugins: Team Plugins shared with Org members.
-- +goose Up
CREATE TABLE IF NOT EXISTS team_permissions_policies (
  account_id char(26) PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
  allow_personal_mcp boolean NOT NULL DEFAULT true,
  mcp_allowlist jsonb NOT NULL DEFAULT '[]'::jsonb,
  allow_personal_integrations boolean NOT NULL DEFAULT true,
  allow_personal_skills boolean NOT NULL DEFAULT true,
  allow_personal_plugins boolean NOT NULL DEFAULT true,
  allow_personal_byok boolean NOT NULL DEFAULT true,
  cloud_inference_enabled boolean NOT NULL DEFAULT true,
  allowed_models jsonb NOT NULL DEFAULT '[]'::jsonb,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  updated_by text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
ALTER TABLE team_permissions_policies ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS team_permissions_policies_tenant_isolation ON team_permissions_policies;
CREATE POLICY team_permissions_policies_tenant_isolation
  ON team_permissions_policies
  USING (account_id = NULLIF(current_setting('app.account_id', true), ''))
  WITH CHECK (account_id = NULLIF(current_setting('app.account_id', true), ''));

CREATE TABLE IF NOT EXISTS team_mcp_servers (
  id char(26) PRIMARY KEY,
  account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  name text NOT NULL,
  display_name text NOT NULL,
  description text NOT NULL DEFAULT '',
  server_url text NOT NULL,
  transport text NOT NULL DEFAULT 'streamable_http' CHECK (transport IN ('streamable_http', 'sse', 'stdio')),
  auth_type text NOT NULL DEFAULT 'oauth' CHECK (auth_type IN ('oauth', 'bearer', 'header')),
  required_scopes jsonb NOT NULL DEFAULT '[]'::jsonb,
  per_member_auth boolean NOT NULL DEFAULT true CHECK (per_member_auth = true),
  enabled boolean NOT NULL DEFAULT true,
  created_by text NOT NULL DEFAULT '',
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (account_id, name)
);
CREATE INDEX IF NOT EXISTS idx_team_mcp_servers_account ON team_mcp_servers (account_id, enabled);
ALTER TABLE team_mcp_servers ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS team_mcp_servers_tenant_isolation ON team_mcp_servers;
CREATE POLICY team_mcp_servers_tenant_isolation
  ON team_mcp_servers
  USING (account_id = NULLIF(current_setting('app.account_id', true), ''))
  WITH CHECK (account_id = NULLIF(current_setting('app.account_id', true), ''));

CREATE TABLE IF NOT EXISTS team_mcp_member_auth (
  id char(26) PRIMARY KEY,
  account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  server_id char(26) NOT NULL REFERENCES team_mcp_servers(id) ON DELETE CASCADE,
  user_id char(26) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  status text NOT NULL DEFAULT 'disconnected' CHECK (status IN ('connected', 'disconnected', 'expired')),
  account_hint text NOT NULL DEFAULT '',
  granted_scopes jsonb NOT NULL DEFAULT '[]'::jsonb,
  fingerprint text NOT NULL DEFAULT '',
  ciphertext bytea,
  dek_wrapped bytea,
  kms_key_version text NOT NULL DEFAULT '',
  connected_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (account_id, server_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_team_mcp_member_auth_user ON team_mcp_member_auth (account_id, user_id, status);
ALTER TABLE team_mcp_member_auth ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS team_mcp_member_auth_tenant_isolation ON team_mcp_member_auth;
CREATE POLICY team_mcp_member_auth_tenant_isolation
  ON team_mcp_member_auth
  USING (account_id = NULLIF(current_setting('app.account_id', true), ''))
  WITH CHECK (account_id = NULLIF(current_setting('app.account_id', true), ''));

CREATE TABLE IF NOT EXISTS team_shared_integrations (
  id char(26) PRIMARY KEY,
  account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  integration_key text NOT NULL,
  display_name text NOT NULL,
  category text NOT NULL DEFAULT 'general',
  description text NOT NULL DEFAULT '',
  auth_mode text NOT NULL DEFAULT 'per_member_oauth' CHECK (auth_mode IN ('per_member_oauth', 'org_app', 'webhook')),
  enabled boolean NOT NULL DEFAULT true,
  updated_by text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (account_id, integration_key)
);
CREATE INDEX IF NOT EXISTS idx_team_shared_integrations_account ON team_shared_integrations (account_id, enabled);
ALTER TABLE team_shared_integrations ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS team_shared_integrations_tenant_isolation ON team_shared_integrations;
CREATE POLICY team_shared_integrations_tenant_isolation
  ON team_shared_integrations
  USING (account_id = NULLIF(current_setting('app.account_id', true), ''))
  WITH CHECK (account_id = NULLIF(current_setting('app.account_id', true), ''));

CREATE TABLE IF NOT EXISTS team_shared_skills (
  id char(26) PRIMARY KEY,
  account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  skill_key text NOT NULL,
  display_name text NOT NULL,
  description text NOT NULL DEFAULT '',
  enabled boolean NOT NULL DEFAULT true,
  updated_by text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (account_id, skill_key)
);
CREATE INDEX IF NOT EXISTS idx_team_shared_skills_account ON team_shared_skills (account_id, enabled);
ALTER TABLE team_shared_skills ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS team_shared_skills_tenant_isolation ON team_shared_skills;
CREATE POLICY team_shared_skills_tenant_isolation
  ON team_shared_skills
  USING (account_id = NULLIF(current_setting('app.account_id', true), ''))
  WITH CHECK (account_id = NULLIF(current_setting('app.account_id', true), ''));

CREATE TABLE IF NOT EXISTS team_shared_plugins (
  id char(26) PRIMARY KEY,
  account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  plugin_name text NOT NULL,
  display_name text NOT NULL,
  description text NOT NULL DEFAULT '',
  pinned_version text NOT NULL DEFAULT '',
  enabled boolean NOT NULL DEFAULT true,
  updated_by text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (account_id, plugin_name)
);
CREATE INDEX IF NOT EXISTS idx_team_shared_plugins_account ON team_shared_plugins (account_id, enabled);
ALTER TABLE team_shared_plugins ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS team_shared_plugins_tenant_isolation ON team_shared_plugins;
CREATE POLICY team_shared_plugins_tenant_isolation
  ON team_shared_plugins
  USING (account_id = NULLIF(current_setting('app.account_id', true), ''))
  WITH CHECK (account_id = NULLIF(current_setting('app.account_id', true), ''));

-- +goose Down
DROP POLICY IF EXISTS team_shared_plugins_tenant_isolation ON team_shared_plugins;
DROP INDEX IF EXISTS idx_team_shared_plugins_account;
DROP TABLE IF EXISTS team_shared_plugins;
DROP POLICY IF EXISTS team_shared_skills_tenant_isolation ON team_shared_skills;
DROP INDEX IF EXISTS idx_team_shared_skills_account;
DROP TABLE IF EXISTS team_shared_skills;
DROP POLICY IF EXISTS team_shared_integrations_tenant_isolation ON team_shared_integrations;
DROP INDEX IF EXISTS idx_team_shared_integrations_account;
DROP TABLE IF EXISTS team_shared_integrations;
DROP POLICY IF EXISTS team_mcp_member_auth_tenant_isolation ON team_mcp_member_auth;
DROP INDEX IF EXISTS idx_team_mcp_member_auth_user;
DROP TABLE IF EXISTS team_mcp_member_auth;
DROP POLICY IF EXISTS team_mcp_servers_tenant_isolation ON team_mcp_servers;
DROP INDEX IF EXISTS idx_team_mcp_servers_account;
DROP TABLE IF EXISTS team_mcp_servers;
DROP POLICY IF EXISTS team_permissions_policies_tenant_isolation ON team_permissions_policies;
DROP TABLE IF EXISTS team_permissions_policies;
