-- 0010_browser_backends.sql  CR-007 / CAP-BRW-SCHEMA (0009 reserved for CR-003); expand-only, idempotent.
-- +goose Up
CREATE TABLE IF NOT EXISTS browser_backends (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  name text NOT NULL,
  kind text NOT NULL,
  runs_on text NOT NULL,
  enabled boolean NOT NULL,
  endpoint_url text,
  config jsonb NOT NULL DEFAULT '{}'::jsonb,
  credential_source text NOT NULL DEFAULT 'none',
  secret_ref text,
  secret_enc bytea,
  health text NOT NULL DEFAULT 'unknown',
  last_probed_at timestamptz,
  version bigint NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_browser_backends_account ON browser_backends (account_id);
CREATE INDEX IF NOT EXISTS idx_browser_backends_account_kind ON browser_backends (account_id, kind);
ALTER TABLE browser_backends ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS browser_routing_policies (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  bot_id char(26) REFERENCES bots,
  mode text NOT NULL,
  backend_order jsonb NOT NULL DEFAULT '[]'::jsonb,
  offline_fallback text NOT NULL,
  snapshot_first boolean NOT NULL DEFAULT true,
  screenshot_mode text NOT NULL DEFAULT 'on_demand',
  version bigint NOT NULL DEFAULT 1,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (id),
  CONSTRAINT chk_browser_routing_policies_local_only_no_cloud_fallback
    CHECK (NOT (mode = 'local_only' AND offline_fallback = 'fallback_cloud_stealth'))
);
CREATE INDEX IF NOT EXISTS idx_browser_routing_policies_account ON browser_routing_policies (account_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_browser_routing_policies_org ON browser_routing_policies (account_id) WHERE bot_id IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_browser_routing_policies_bot ON browser_routing_policies (account_id, bot_id) WHERE bot_id IS NOT NULL;
ALTER TABLE browser_routing_policies ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS browser_routing_rules (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  policy_id char(26) NOT NULL REFERENCES browser_routing_policies(id) ON DELETE CASCADE,
  priority integer NOT NULL,
  domain_pattern text NOT NULL,
  mode text NOT NULL,
  backend_order jsonb NOT NULL DEFAULT '[]'::jsonb,
  offline_fallback text NOT NULL,
  sticky_proxy boolean NOT NULL DEFAULT false,
  proxy_country text,
  persistent_context boolean NOT NULL DEFAULT false,
  locked boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id),
  CONSTRAINT chk_browser_routing_rules_local_only_no_cloud_fallback
    CHECK (NOT (mode = 'local_only' AND offline_fallback = 'fallback_cloud_stealth'))
);
CREATE INDEX IF NOT EXISTS idx_browser_routing_rules_account ON browser_routing_rules (account_id);
CREATE INDEX IF NOT EXISTS idx_browser_routing_rules_policy ON browser_routing_rules (policy_id, priority, id);
ALTER TABLE browser_routing_rules ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS browser_sessions (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  bot_id char(26) NOT NULL REFERENCES bots,
  run_id char(26),
  backend_id char(26) NOT NULL REFERENCES browser_backends,
  backend_kind text NOT NULL,
  tier text NOT NULL,
  remote_session_id text,
  remote_context_id text,
  site_origin text,
  state text NOT NULL,
  started_at timestamptz NOT NULL,
  ended_at timestamptz,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_browser_sessions_account ON browser_sessions (account_id);
CREATE INDEX IF NOT EXISTS idx_browser_sessions_bot ON browser_sessions (bot_id);
CREATE INDEX IF NOT EXISTS idx_browser_sessions_account_bot_origin ON browser_sessions (account_id, bot_id, site_origin);
ALTER TABLE browser_sessions ENABLE ROW LEVEL SECURITY;

ALTER TABLE sign_in_requests ADD COLUMN IF NOT EXISTS handoff_mode text NOT NULL DEFAULT 'box_screencast';
ALTER TABLE sign_in_requests ADD COLUMN IF NOT EXISTS backend_kind text NOT NULL DEFAULT 'box-chromedp';
ALTER TABLE sign_in_requests ADD COLUMN IF NOT EXISTS live_view_url_enc bytea;
ALTER TABLE sign_in_requests ADD COLUMN IF NOT EXISTS live_view_expires_at timestamptz;

-- +goose Down
ALTER TABLE sign_in_requests DROP COLUMN IF EXISTS live_view_expires_at;
ALTER TABLE sign_in_requests DROP COLUMN IF EXISTS live_view_url_enc;
ALTER TABLE sign_in_requests DROP COLUMN IF EXISTS backend_kind;
ALTER TABLE sign_in_requests DROP COLUMN IF EXISTS handoff_mode;
DROP TABLE IF EXISTS browser_sessions;
DROP TABLE IF EXISTS browser_routing_rules;
DROP TABLE IF EXISTS browser_routing_policies;
DROP TABLE IF EXISTS browser_backends;
