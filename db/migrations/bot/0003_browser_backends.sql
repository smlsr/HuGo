-- 0003_browser_backends.sql  Bot SQLite mirror of 0010_browser_backends.sql (CR-007 / CAP-BRW-SCHEMA;
-- 0002 reserved for CR-003). Foreign keys referencing cloud-only accounts are omitted per D-033 so
-- SQLite PRAGMA foreign_keys = ON succeeds locally while bot-to-bot foreign keys are preserved.
-- +goose Up
CREATE TABLE IF NOT EXISTS browser_backends (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,
  runs_on TEXT NOT NULL,
  enabled BOOLEAN NOT NULL,
  endpoint_url TEXT,
  config TEXT NOT NULL DEFAULT '{}',
  credential_source TEXT NOT NULL DEFAULT 'none',
  secret_ref TEXT,
  secret_enc BLOB,
  health TEXT NOT NULL DEFAULT 'unknown',
  last_probed_at DATETIME,
  version INTEGER NOT NULL DEFAULT 1,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_browser_backends_account ON browser_backends (account_id);
CREATE INDEX IF NOT EXISTS idx_browser_backends_account_kind ON browser_backends (account_id, kind);

CREATE TABLE IF NOT EXISTS browser_routing_policies (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT REFERENCES bots(id),
  mode TEXT NOT NULL,
  backend_order TEXT NOT NULL DEFAULT '[]',
  offline_fallback TEXT NOT NULL,
  snapshot_first BOOLEAN NOT NULL DEFAULT 1,
  screenshot_mode TEXT NOT NULL DEFAULT 'on_demand',
  version INTEGER NOT NULL DEFAULT 1,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (id),
  CONSTRAINT chk_browser_routing_policies_local_only_no_cloud_fallback
    CHECK (NOT (mode = 'local_only' AND offline_fallback = 'fallback_cloud_stealth'))
);
CREATE INDEX IF NOT EXISTS idx_browser_routing_policies_account ON browser_routing_policies (account_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_browser_routing_policies_org ON browser_routing_policies (account_id) WHERE bot_id IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_browser_routing_policies_bot ON browser_routing_policies (account_id, bot_id) WHERE bot_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS browser_routing_rules (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  policy_id TEXT NOT NULL REFERENCES browser_routing_policies(id) ON DELETE CASCADE,
  priority INTEGER NOT NULL,
  domain_pattern TEXT NOT NULL,
  mode TEXT NOT NULL,
  backend_order TEXT NOT NULL DEFAULT '[]',
  offline_fallback TEXT NOT NULL,
  sticky_proxy BOOLEAN NOT NULL DEFAULT 0,
  proxy_country TEXT,
  persistent_context BOOLEAN NOT NULL DEFAULT 0,
  locked BOOLEAN NOT NULL DEFAULT 0,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id),
  CONSTRAINT chk_browser_routing_rules_local_only_no_cloud_fallback
    CHECK (NOT (mode = 'local_only' AND offline_fallback = 'fallback_cloud_stealth'))
);
CREATE INDEX IF NOT EXISTS idx_browser_routing_rules_account ON browser_routing_rules (account_id);
CREATE INDEX IF NOT EXISTS idx_browser_routing_rules_policy ON browser_routing_rules (policy_id, priority, id);

CREATE TABLE IF NOT EXISTS browser_sessions (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT NOT NULL REFERENCES bots(id),
  run_id TEXT,
  backend_id TEXT NOT NULL REFERENCES browser_backends(id),
  backend_kind TEXT NOT NULL,
  tier TEXT NOT NULL,
  remote_session_id TEXT,
  remote_context_id TEXT,
  site_origin TEXT,
  state TEXT NOT NULL,
  started_at DATETIME NOT NULL,
  ended_at DATETIME,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_browser_sessions_account ON browser_sessions (account_id);
CREATE INDEX IF NOT EXISTS idx_browser_sessions_bot ON browser_sessions (bot_id);
CREATE INDEX IF NOT EXISTS idx_browser_sessions_account_bot_origin ON browser_sessions (account_id, bot_id, site_origin);

ALTER TABLE sign_in_requests ADD COLUMN handoff_mode TEXT NOT NULL DEFAULT 'box_screencast';
ALTER TABLE sign_in_requests ADD COLUMN backend_kind TEXT NOT NULL DEFAULT 'box-chromedp';
ALTER TABLE sign_in_requests ADD COLUMN live_view_url_enc BLOB;
ALTER TABLE sign_in_requests ADD COLUMN live_view_expires_at DATETIME;

-- +goose Down
ALTER TABLE sign_in_requests DROP COLUMN live_view_expires_at;
ALTER TABLE sign_in_requests DROP COLUMN live_view_url_enc;
ALTER TABLE sign_in_requests DROP COLUMN backend_kind;
ALTER TABLE sign_in_requests DROP COLUMN handoff_mode;
DROP TABLE IF EXISTS browser_sessions;
DROP TABLE IF EXISTS browser_routing_rules;
DROP TABLE IF EXISTS browser_routing_policies;
DROP TABLE IF EXISTS browser_backends;
