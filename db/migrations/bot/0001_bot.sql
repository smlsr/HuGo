-- 0001_bot.sql  Bot SQLite schema mirroring all 27 "B" (tenant + bot) tables
-- from docs/spec/SCHEMA.md (same columns, JSONB as TEXT, idempotent).
-- Foreign keys referencing cloud-only tables (accounts) are omitted so SQLite
-- foreign-key enforcement succeeds locally; bot-to-bot foreign keys are kept.
-- +goose Up
CREATE TABLE IF NOT EXISTS devices (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,
  public_key BLOB NOT NULL,
  version TEXT,
  last_seen_at DATETIME,
  revoked_at DATETIME,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_devices_account ON devices (account_id);

CREATE TABLE IF NOT EXISTS commands (
  device_id TEXT NOT NULL REFERENCES devices(id),
  cseq INTEGER NOT NULL,
  account_id TEXT NOT NULL,
  type TEXT NOT NULL,
  payload TEXT NOT NULL,
  status TEXT NOT NULL,
  result TEXT,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (device_id, cseq)
);
CREATE INDEX IF NOT EXISTS idx_commands_account ON commands (account_id);

CREATE TABLE IF NOT EXISTS bots (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  name TEXT NOT NULL,
  avatar TEXT,
  instructions TEXT NOT NULL,
  models TEXT NOT NULL,
  computer_id TEXT,
  placement TEXT NOT NULL,
  approval_mode TEXT NOT NULL,
  memory_on BOOLEAN NOT NULL,
  version INTEGER NOT NULL,
  deleted_at DATETIME,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_bots_account ON bots (account_id);

CREATE TABLE IF NOT EXISTS bot_grants (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT NOT NULL REFERENCES bots(id),
  kind TEXT NOT NULL,
  ref TEXT NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_bot_grants_account ON bot_grants (account_id);

CREATE TABLE IF NOT EXISTS channels (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  name TEXT NOT NULL,
  instructions TEXT,
  lead_bot_id TEXT,
  routing TEXT NOT NULL,
  version INTEGER NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_channels_account ON channels (account_id);

CREATE TABLE IF NOT EXISTS channel_members (
  channel_id TEXT NOT NULL REFERENCES channels(id),
  member_kind TEXT NOT NULL,
  member_id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  PRIMARY KEY (channel_id, member_kind, member_id)
);
CREATE INDEX IF NOT EXISTS idx_channel_members_account ON channel_members (account_id);

CREATE TABLE IF NOT EXISTS conversations (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT REFERENCES bots(id),
  channel_id TEXT REFERENCES channels(id),
  kind TEXT NOT NULL,
  title TEXT,
  parent_id TEXT,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_conversations_created_at ON conversations (created_at);
CREATE INDEX IF NOT EXISTS idx_conversations_account ON conversations (account_id);

CREATE TABLE IF NOT EXISTS messages (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  conversation_id TEXT NOT NULL REFERENCES conversations(id),
  role TEXT NOT NULL,
  blocks TEXT NOT NULL,
  run_id TEXT,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_messages_conversation_id ON messages (conversation_id);
CREATE INDEX IF NOT EXISTS idx_messages_account ON messages (account_id);

CREATE TABLE IF NOT EXISTS runs (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT NOT NULL REFERENCES bots(id),
  conversation_id TEXT NOT NULL,
  origin TEXT NOT NULL,
  parent_run TEXT,
  status TEXT NOT NULL,
  fence INTEGER NOT NULL,
  usage TEXT,
  started_at DATETIME NOT NULL,
  ended_at DATETIME,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_runs_status ON runs (status);
CREATE INDEX IF NOT EXISTS idx_runs_account ON runs (account_id);

CREATE TABLE IF NOT EXISTS tool_calls (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  run_id TEXT NOT NULL REFERENCES runs(id),
  tool TEXT NOT NULL,
  kind TEXT NOT NULL,
  args TEXT NOT NULL,
  result_ref TEXT,
  decision TEXT NOT NULL,
  duration_ms INTEGER,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_tool_calls_run_id ON tool_calls (run_id);
CREATE INDEX IF NOT EXISTS idx_tool_calls_account ON tool_calls (account_id);

CREATE TABLE IF NOT EXISTS assignments (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  root_id TEXT NOT NULL,
  parent_id TEXT,
  depth INTEGER NOT NULL,
  origin TEXT NOT NULL,
  requester TEXT NOT NULL,
  assignee TEXT NOT NULL,
  brief TEXT NOT NULL,
  mode TEXT NOT NULL,
  status TEXT NOT NULL,
  result TEXT,
  deadline DATETIME,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_assignments_root_id ON assignments (root_id);
CREATE INDEX IF NOT EXISTS idx_assignments_account ON assignments (account_id);

CREATE TABLE IF NOT EXISTS memory_files (
  bot_id TEXT NOT NULL,
  path TEXT NOT NULL,
  account_id TEXT NOT NULL,
  content TEXT NOT NULL,
  rev INTEGER NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (bot_id, path)
);
CREATE INDEX IF NOT EXISTS idx_memory_files_account ON memory_files (account_id);

CREATE TABLE IF NOT EXISTS memory_journal (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT NOT NULL,
  path TEXT NOT NULL,
  "before" TEXT,
  "after" TEXT,
  run_id TEXT,
  actor TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_memory_journal_bot_id ON memory_journal (bot_id);
CREATE INDEX IF NOT EXISTS idx_memory_journal_account ON memory_journal (account_id);

CREATE TABLE IF NOT EXISTS approvals (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  run_id TEXT NOT NULL REFERENCES runs(id),
  tool_call_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  summary TEXT NOT NULL,
  detail TEXT NOT NULL,
  status TEXT NOT NULL,
  answer TEXT,
  answered_by TEXT,
  answered_at DATETIME,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_approvals_status ON approvals (status);
CREATE INDEX IF NOT EXISTS idx_approvals_account ON approvals (account_id);

CREATE TABLE IF NOT EXISTS policy_rules (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  scope TEXT NOT NULL,
  rule_id TEXT NOT NULL,
  when_cel TEXT NOT NULL,
  "then" TEXT NOT NULL,
  reason TEXT,
  granted_on_kind_card BOOLEAN NOT NULL,
  version INTEGER NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_policy_rules_account ON policy_rules (account_id);

CREATE TABLE IF NOT EXISTS audit_events (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  at DATETIME NOT NULL,
  actor TEXT NOT NULL,
  bot_id TEXT,
  run_id TEXT,
  action TEXT NOT NULL,
  kind TEXT,
  target TEXT,
  rule_id TEXT,
  outcome TEXT NOT NULL,
  hash_prev TEXT NOT NULL,
  hash TEXT NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_audit_events_account ON audit_events (account_id);
CREATE INDEX IF NOT EXISTS idx_audit_events_at ON audit_events (at);

CREATE TABLE IF NOT EXISTS routines (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT NOT NULL REFERENCES bots(id),
  name TEXT NOT NULL,
  instruction TEXT NOT NULL,
  model TEXT,
  enabled BOOLEAN NOT NULL,
  remember_items BOOLEAN NOT NULL,
  retry TEXT NOT NULL,
  version INTEGER NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_routines_bot_id ON routines (bot_id);
CREATE INDEX IF NOT EXISTS idx_routines_account ON routines (account_id);

CREATE TABLE IF NOT EXISTS routine_triggers (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  routine_id TEXT NOT NULL REFERENCES routines(id),
  kind TEXT NOT NULL,
  spec TEXT NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_routine_triggers_routine_id ON routine_triggers (routine_id);
CREATE INDEX IF NOT EXISTS idx_routine_triggers_account ON routine_triggers (account_id);

CREATE TABLE IF NOT EXISTS routine_runs (
  fire_id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  routine_id TEXT NOT NULL REFERENCES routines(id),
  trigger_id TEXT NOT NULL,
  scheduled_at DATETIME NOT NULL,
  status TEXT NOT NULL,
  run_id TEXT,
  device_id TEXT,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (fire_id)
);
CREATE INDEX IF NOT EXISTS idx_routine_runs_routine_id ON routine_runs (routine_id);
CREATE INDEX IF NOT EXISTS idx_routine_runs_account ON routine_runs (account_id);

CREATE TABLE IF NOT EXISTS routine_items (
  routine_id TEXT NOT NULL,
  item_key TEXT NOT NULL,
  account_id TEXT NOT NULL,
  seen_at DATETIME NOT NULL,
  PRIMARY KEY (routine_id, item_key)
);
CREATE INDEX IF NOT EXISTS idx_routine_items_account ON routine_items (account_id);

CREATE TABLE IF NOT EXISTS mcp_servers (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  name TEXT NOT NULL,
  transport TEXT NOT NULL,
  command TEXT,
  args TEXT,
  url TEXT,
  runs_on TEXT NOT NULL,
  scope TEXT NOT NULL,
  source TEXT NOT NULL,
  enabled BOOLEAN NOT NULL,
  sampling BOOLEAN NOT NULL,
  tools TEXT,
  health TEXT,
  version INTEGER NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_mcp_servers_account ON mcp_servers (account_id);

CREATE TABLE IF NOT EXISTS skills (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  source TEXT NOT NULL,
  revision INTEGER NOT NULL,
  digest TEXT NOT NULL,
  content_ref TEXT NOT NULL,
  enabled BOOLEAN NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_skills_account ON skills (account_id);

CREATE TABLE IF NOT EXISTS skill_revisions (
  skill_id TEXT NOT NULL REFERENCES skills(id),
  revision INTEGER NOT NULL,
  account_id TEXT NOT NULL,
  digest TEXT NOT NULL,
  content_ref TEXT NOT NULL,
  author TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (skill_id, revision)
);
CREATE INDEX IF NOT EXISTS idx_skill_revisions_account ON skill_revisions (account_id);

CREATE TABLE IF NOT EXISTS teach_recordings (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT NOT NULL,
  goal TEXT NOT NULL,
  status TEXT NOT NULL,
  events_ref TEXT,
  skill_id TEXT,
  started_at DATETIME NOT NULL,
  stopped_at DATETIME,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_teach_recordings_account ON teach_recordings (account_id);

CREATE TABLE IF NOT EXISTS plugins_installed (
  name TEXT NOT NULL,
  account_id TEXT NOT NULL,
  version TEXT NOT NULL,
  digest TEXT NOT NULL,
  publisher TEXT,
  signature_ok BOOLEAN NOT NULL,
  consent TEXT NOT NULL,
  installed_at DATETIME NOT NULL,
  PRIMARY KEY (name, account_id)
);
CREATE INDEX IF NOT EXISTS idx_plugins_installed_account ON plugins_installed (account_id);

CREATE TABLE IF NOT EXISTS computers (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  name TEXT NOT NULL,
  provider TEXT NOT NULL,
  provider_ref TEXT,
  size TEXT NOT NULL,
  region TEXT,
  state TEXT NOT NULL,
  role TEXT NOT NULL,
  always_on BOOLEAN NOT NULL,
  device_id TEXT,
  last_active_at DATETIME,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_computers_account ON computers (account_id);

CREATE TABLE IF NOT EXISTS sign_in_requests (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT NOT NULL,
  computer_id TEXT NOT NULL,
  site TEXT NOT NULL,
  reason TEXT,
  status TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_sign_in_requests_account ON sign_in_requests (account_id);

-- +goose Down
DROP TABLE IF EXISTS sign_in_requests;
DROP TABLE IF EXISTS computers;
DROP TABLE IF EXISTS plugins_installed;
DROP TABLE IF EXISTS teach_recordings;
DROP TABLE IF EXISTS skill_revisions;
DROP TABLE IF EXISTS skills;
DROP TABLE IF EXISTS mcp_servers;
DROP TABLE IF EXISTS routine_items;
DROP TABLE IF EXISTS routine_runs;
DROP TABLE IF EXISTS routine_triggers;
DROP TABLE IF EXISTS routines;
DROP TABLE IF EXISTS audit_events;
DROP TABLE IF EXISTS policy_rules;
DROP TABLE IF EXISTS approvals;
DROP TABLE IF EXISTS memory_journal;
DROP TABLE IF EXISTS memory_files;
DROP TABLE IF EXISTS assignments;
DROP TABLE IF EXISTS tool_calls;
DROP TABLE IF EXISTS runs;
DROP TABLE IF EXISTS messages;
DROP TABLE IF EXISTS conversations;
DROP TABLE IF EXISTS channel_members;
DROP TABLE IF EXISTS channels;
DROP TABLE IF EXISTS bot_grants;
DROP TABLE IF EXISTS bots;
DROP TABLE IF EXISTS commands;
DROP TABLE IF EXISTS devices;
