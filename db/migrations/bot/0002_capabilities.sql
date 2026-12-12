-- 0002_capabilities.sql  Bot SQLite migration mirroring the tenant + bot tables
-- and expand-only assignments columns from db/migrations/0009_capabilities.sql
-- (JSONB as TEXT, timestamps as DATETIME, booleans as BOOLEAN).
-- +goose Up
CREATE TABLE IF NOT EXISTS skill_files (
  skill_id TEXT NOT NULL REFERENCES skills(id),
  revision INTEGER NOT NULL,
  path TEXT NOT NULL,
  account_id TEXT NOT NULL,
  blob_sha TEXT NOT NULL,
  size INTEGER NOT NULL,
  content_type TEXT NOT NULL,
  executable BOOLEAN NOT NULL,
  sha256 TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (skill_id, revision, path)
);
CREATE INDEX IF NOT EXISTS idx_skill_files_account ON skill_files (account_id);
CREATE INDEX IF NOT EXISTS idx_skill_files_account_skill ON skill_files (account_id, skill_id, revision);

CREATE TABLE IF NOT EXISTS skill_script_approvals (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  skill_id TEXT NOT NULL REFERENCES skills(id),
  script_path TEXT NOT NULL,
  script_sha256 TEXT NOT NULL,
  runtime TEXT NOT NULL,
  approved_by TEXT NOT NULL,
  approved_at DATETIME NOT NULL,
  revoked_at DATETIME,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_skill_script_approvals_account ON skill_script_approvals (account_id);
CREATE INDEX IF NOT EXISTS idx_skill_script_approvals_skill_id ON skill_script_approvals (skill_id);
CREATE INDEX IF NOT EXISTS idx_skill_script_approvals_lookup ON skill_script_approvals (account_id, skill_id, script_path, script_sha256);

ALTER TABLE assignments ADD COLUMN payload TEXT;
ALTER TABLE assignments ADD COLUMN artifact_refs TEXT;
ALTER TABLE assignments ADD COLUMN result_data TEXT;
ALTER TABLE assignments ADD COLUMN result_artifacts TEXT;
ALTER TABLE assignments ADD COLUMN delegated_by_user_id TEXT;

CREATE TABLE IF NOT EXISTS knowledge_entries (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  layer TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  key TEXT NOT NULL,
  title TEXT NOT NULL,
  content TEXT NOT NULL,
  status TEXT NOT NULL,
  rev INTEGER NOT NULL,
  source_run_id TEXT,
  source_bot_id TEXT,
  updated_by TEXT NOT NULL,
  approved_by TEXT,
  updated_at DATETIME NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id),
  UNIQUE (account_id, layer, scope_id, key)
);
CREATE INDEX IF NOT EXISTS idx_knowledge_entries_account ON knowledge_entries (account_id);
CREATE INDEX IF NOT EXISTS idx_knowledge_entries_layer ON knowledge_entries (account_id, layer, scope_id);
CREATE INDEX IF NOT EXISTS idx_knowledge_entries_status ON knowledge_entries (account_id, status);

CREATE TABLE IF NOT EXISTS knowledge_revisions (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  entry_id TEXT NOT NULL REFERENCES knowledge_entries(id),
  layer TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  key TEXT NOT NULL,
  rev INTEGER NOT NULL,
  "before" TEXT,
  "after" TEXT NOT NULL,
  summary TEXT NOT NULL,
  run_id TEXT,
  actor TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_knowledge_revisions_account ON knowledge_revisions (account_id);
CREATE INDEX IF NOT EXISTS idx_knowledge_revisions_entry_id ON knowledge_revisions (entry_id);
CREATE INDEX IF NOT EXISTS idx_knowledge_revisions_entry_rev ON knowledge_revisions (account_id, entry_id, rev);

-- +goose Down
DROP TABLE IF EXISTS knowledge_revisions;
DROP TABLE IF EXISTS knowledge_entries;
DROP TABLE IF EXISTS skill_script_approvals;
DROP TABLE IF EXISTS skill_files;
