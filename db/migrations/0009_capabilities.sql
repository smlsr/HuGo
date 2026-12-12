-- 0009_capabilities.sql  Expand-only CR-003 capabilities schema (D-041..D-044); idempotent.
-- +goose Up
CREATE TABLE IF NOT EXISTS skill_files (
  skill_id char(26) NOT NULL REFERENCES skills,
  revision integer NOT NULL,
  path text NOT NULL,
  account_id char(26) NOT NULL,
  blob_sha text NOT NULL,
  size bigint NOT NULL,
  content_type text NOT NULL,
  executable boolean NOT NULL,
  sha256 text NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (skill_id, revision, path)
);
CREATE INDEX IF NOT EXISTS idx_skill_files_account ON skill_files (account_id);
CREATE INDEX IF NOT EXISTS idx_skill_files_account_skill ON skill_files (account_id, skill_id, revision);
ALTER TABLE skill_files ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS skill_script_approvals (
  id char(26),
  account_id char(26) NOT NULL,
  skill_id char(26) NOT NULL REFERENCES skills,
  script_path text NOT NULL,
  script_sha256 text NOT NULL,
  runtime text NOT NULL,
  approved_by char(26) NOT NULL,
  approved_at timestamptz NOT NULL,
  revoked_at timestamptz,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_skill_script_approvals_account ON skill_script_approvals (account_id);
CREATE INDEX IF NOT EXISTS idx_skill_script_approvals_skill_id ON skill_script_approvals (skill_id);
CREATE INDEX IF NOT EXISTS idx_skill_script_approvals_lookup ON skill_script_approvals (account_id, skill_id, script_path, script_sha256);
ALTER TABLE skill_script_approvals ENABLE ROW LEVEL SECURITY;

ALTER TABLE assignments ADD COLUMN IF NOT EXISTS payload jsonb;
ALTER TABLE assignments ADD COLUMN IF NOT EXISTS artifact_refs jsonb;
ALTER TABLE assignments ADD COLUMN IF NOT EXISTS result_data jsonb;
ALTER TABLE assignments ADD COLUMN IF NOT EXISTS result_artifacts jsonb;
ALTER TABLE assignments ADD COLUMN IF NOT EXISTS delegated_by_user_id char(26);

CREATE TABLE IF NOT EXISTS knowledge_entries (
  id char(26),
  account_id char(26) NOT NULL,
  layer text NOT NULL,
  scope_id text NOT NULL,
  key text NOT NULL,
  title text NOT NULL,
  content text NOT NULL,
  status text NOT NULL,
  rev bigint NOT NULL,
  source_run_id char(26),
  source_bot_id char(26),
  updated_by text NOT NULL,
  approved_by char(26),
  updated_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id),
  UNIQUE (account_id, layer, scope_id, key)
);
CREATE INDEX IF NOT EXISTS idx_knowledge_entries_account ON knowledge_entries (account_id);
CREATE INDEX IF NOT EXISTS idx_knowledge_entries_layer ON knowledge_entries (account_id, layer, scope_id);
CREATE INDEX IF NOT EXISTS idx_knowledge_entries_status ON knowledge_entries (account_id, status);
ALTER TABLE knowledge_entries ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS knowledge_revisions (
  id char(26),
  account_id char(26) NOT NULL,
  entry_id char(26) NOT NULL REFERENCES knowledge_entries,
  layer text NOT NULL,
  scope_id text NOT NULL,
  key text NOT NULL,
  rev bigint NOT NULL,
  "before" text,
  "after" text NOT NULL,
  summary text NOT NULL,
  run_id char(26),
  actor text NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_knowledge_revisions_account ON knowledge_revisions (account_id);
CREATE INDEX IF NOT EXISTS idx_knowledge_revisions_entry_id ON knowledge_revisions (entry_id);
CREATE INDEX IF NOT EXISTS idx_knowledge_revisions_entry_rev ON knowledge_revisions (account_id, entry_id, rev);
ALTER TABLE knowledge_revisions ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS credentials (
  id char(26),
  account_id char(26) NOT NULL,
  scope text NOT NULL,
  owner_user_id char(26),
  name text NOT NULL,
  kind text NOT NULL,
  site_patterns jsonb NOT NULL,
  username_hint text,
  ciphertext bytea NOT NULL,
  dek_wrapped bytea NOT NULL,
  key_version text NOT NULL,
  allowed_tools jsonb NOT NULL,
  created_by char(26) NOT NULL,
  rotated_at timestamptz,
  last_used_at timestamptz,
  revoked_at timestamptz,
  version bigint NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_credentials_account ON credentials (account_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_credentials_account_name_active ON credentials (account_id, name) WHERE revoked_at IS NULL;
ALTER TABLE credentials ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS credential_grants (
  id char(26),
  account_id char(26) NOT NULL,
  credential_id char(26) NOT NULL REFERENCES credentials,
  bot_id char(26) NOT NULL REFERENCES bots,
  granted_by char(26) NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id),
  UNIQUE (credential_id, bot_id)
);
CREATE INDEX IF NOT EXISTS idx_credential_grants_account ON credential_grants (account_id);
CREATE INDEX IF NOT EXISTS idx_credential_grants_credential_id ON credential_grants (credential_id);
CREATE INDEX IF NOT EXISTS idx_credential_grants_bot_id ON credential_grants (bot_id);
ALTER TABLE credential_grants ENABLE ROW LEVEL SECURITY;

-- +goose Down
DROP TABLE IF EXISTS credential_grants;
DROP TABLE IF EXISTS credentials;
DROP TABLE IF EXISTS knowledge_revisions;
DROP TABLE IF EXISTS knowledge_entries;
ALTER TABLE assignments DROP COLUMN IF EXISTS delegated_by_user_id;
ALTER TABLE assignments DROP COLUMN IF EXISTS result_artifacts;
ALTER TABLE assignments DROP COLUMN IF EXISTS result_data;
ALTER TABLE assignments DROP COLUMN IF EXISTS artifact_refs;
ALTER TABLE assignments DROP COLUMN IF EXISTS payload;
DROP TABLE IF EXISTS skill_script_approvals;
DROP TABLE IF EXISTS skill_files;
