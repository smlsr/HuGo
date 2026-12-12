-- 0005_product_capabilities.sql  Bot SQLite migration mirroring the tenant + bot tables
-- and expand-only routines columns from db/migrations/0013_product_capabilities.sql
-- (JSONB as TEXT, timestamps as DATETIME, booleans as BOOLEAN).
-- +goose Up
ALTER TABLE routines ADD COLUMN workflow_mode TEXT NOT NULL DEFAULT 'single';
ALTER TABLE routines ADD COLUMN briefing_template TEXT;

CREATE TABLE IF NOT EXISTS routine_steps (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  routine_id TEXT NOT NULL REFERENCES routines(id),
  step_key TEXT NOT NULL,
  title TEXT NOT NULL,
  step_order INTEGER NOT NULL,
  depends_on TEXT NOT NULL DEFAULT '[]',
  condition_cel TEXT,
  tool_or_prompt TEXT NOT NULL DEFAULT '{}',
  timeout_sec INTEGER NOT NULL CHECK (timeout_sec > 0),
  retry_policy TEXT NOT NULL DEFAULT '{}',
  on_failure TEXT NOT NULL CHECK (on_failure IN ('continue', 'abort', 'fallback')),
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id),
  UNIQUE (account_id, routine_id, step_key)
);
CREATE INDEX IF NOT EXISTS idx_routine_steps_account ON routine_steps (account_id);
CREATE INDEX IF NOT EXISTS idx_routine_steps_routine ON routine_steps (account_id, routine_id, step_order);

CREATE TABLE IF NOT EXISTS routine_step_runs (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  fire_id TEXT NOT NULL,
  routine_id TEXT NOT NULL,
  step_id TEXT NOT NULL REFERENCES routine_steps(id),
  status TEXT NOT NULL CHECK (status IN ('pending', 'running', 'waiting_approval', 'done', 'failed', 'skipped')),
  attempt INTEGER NOT NULL CHECK (attempt > 0),
  output_blob_sha TEXT,
  output_summary TEXT,
  error_code TEXT,
  started_at DATETIME,
  finished_at DATETIME,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_routine_step_runs_account ON routine_step_runs (account_id);
CREATE INDEX IF NOT EXISTS idx_routine_step_runs_fire ON routine_step_runs (account_id, fire_id);
CREATE INDEX IF NOT EXISTS idx_routine_step_runs_step ON routine_step_runs (account_id, step_id);

CREATE TABLE IF NOT EXISTS research_bundles (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT NOT NULL,
  conversation_id TEXT,
  run_id TEXT,
  title TEXT NOT NULL,
  query TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('decomposing', 'gathering', 'synthesizing', 'done', 'failed')),
  sub_questions TEXT NOT NULL DEFAULT '[]',
  contradictions TEXT NOT NULL DEFAULT '[]',
  artifact_blob_sha TEXT,
  artifact_format TEXT NOT NULL CHECK (artifact_format IN ('md', 'html', 'pdf')),
  storage_tier TEXT NOT NULL CHECK (storage_tier IN ('cloud', 'host')),
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_research_bundles_account ON research_bundles (account_id);
CREATE INDEX IF NOT EXISTS idx_research_bundles_bot ON research_bundles (account_id, bot_id);
CREATE INDEX IF NOT EXISTS idx_research_bundles_status ON research_bundles (account_id, status);

CREATE TABLE IF NOT EXISTS gatherer_sources (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bundle_id TEXT NOT NULL REFERENCES research_bundles(id),
  source_kind TEXT NOT NULL CHECK (source_kind IN ('web', 'mcp', 'mail', 'doc', 'file')),
  uri TEXT NOT NULL,
  title TEXT,
  snapshot_blob_sha TEXT,
  content_hash TEXT,
  tainted BOOLEAN NOT NULL DEFAULT 1,
  fetched_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_gatherer_sources_account ON gatherer_sources (account_id);
CREATE INDEX IF NOT EXISTS idx_gatherer_sources_bundle ON gatherer_sources (account_id, bundle_id);

CREATE TABLE IF NOT EXISTS gatherer_notes (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bundle_id TEXT NOT NULL REFERENCES research_bundles(id),
  source_id TEXT REFERENCES gatherer_sources(id),
  sub_question_idx INTEGER NOT NULL CHECK (sub_question_idx >= 0),
  claim TEXT NOT NULL,
  excerpt TEXT NOT NULL,
  confidence TEXT NOT NULL CHECK (confidence IN ('high', 'medium', 'low')),
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_gatherer_notes_account ON gatherer_notes (account_id);
CREATE INDEX IF NOT EXISTS idx_gatherer_notes_bundle ON gatherer_notes (account_id, bundle_id);
CREATE INDEX IF NOT EXISTS idx_gatherer_notes_source ON gatherer_notes (account_id, source_id);

CREATE TABLE IF NOT EXISTS mfa_site_policies (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT,
  domain TEXT NOT NULL,
  prefer_local_host_profile BOOLEAN NOT NULL DEFAULT 1,
  vault_totp_secret_id TEXT,
  allow_mail_otp_match BOOLEAN NOT NULL DEFAULT 0,
  allow_sms_otp_match BOOLEAN NOT NULL DEFAULT 0,
  otp_sender_allowlist TEXT NOT NULL DEFAULT '[]',
  otp_window_sec INTEGER NOT NULL DEFAULT 120 CHECK (otp_window_sec > 0),
  max_attempts INTEGER NOT NULL DEFAULT 3 CHECK (max_attempts > 0),
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_mfa_site_policies_account ON mfa_site_policies (account_id);
CREATE INDEX IF NOT EXISTS idx_mfa_site_policies_domain ON mfa_site_policies (account_id, domain);
CREATE UNIQUE INDEX IF NOT EXISTS uq_mfa_site_policies_scope ON mfa_site_policies (account_id, COALESCE(bot_id, ''), domain);

CREATE TABLE IF NOT EXISTS storage_policies (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  device_id TEXT NOT NULL,
  default_tier TEXT NOT NULL CHECK (default_tier IN ('cloud', 'host')),
  cache_cap_bytes INTEGER NOT NULL CHECK (cache_cap_bytes > 0),
  eviction_policy TEXT NOT NULL DEFAULT 'lru_unpinned',
  protect_auth_profiles BOOLEAN NOT NULL DEFAULT 1,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (id),
  UNIQUE (account_id, device_id)
);
CREATE INDEX IF NOT EXISTS idx_storage_policies_account ON storage_policies (account_id);

CREATE TABLE IF NOT EXISTS storage_object_tiers (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  device_id TEXT NOT NULL,
  blob_sha TEXT NOT NULL,
  category TEXT NOT NULL CHECK (category IN ('artifacts', 'recordings', 'browser_cache', 'skill_venvs', 'offline_db', 'logs_temp')),
  tier TEXT NOT NULL CHECK (tier IN ('cloud', 'host', 'local_cache')),
  size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
  pinned BOOLEAN NOT NULL DEFAULT 0,
  cloud_synced BOOLEAN NOT NULL DEFAULT 0,
  last_accessed_at DATETIME NOT NULL,
  PRIMARY KEY (id),
  UNIQUE (account_id, device_id, blob_sha, category)
);
CREATE INDEX IF NOT EXISTS idx_storage_object_tiers_account ON storage_object_tiers (account_id);
CREATE INDEX IF NOT EXISTS idx_storage_object_tiers_lru ON storage_object_tiers (account_id, device_id, tier, pinned, last_accessed_at);

CREATE TABLE IF NOT EXISTS integration_domain_policies (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT,
  domain TEXT NOT NULL,
  routing_mode TEXT NOT NULL CHECK (routing_mode IN ('digital_preferred', 'ask_on_discover', 'force_browser', 'digital_only')),
  denied_connectors TEXT NOT NULL DEFAULT '[]',
  approved_connectors TEXT NOT NULL DEFAULT '[]',
  reason TEXT,
  updated_by TEXT NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_integration_domain_policies_account ON integration_domain_policies (account_id);
CREATE INDEX IF NOT EXISTS idx_integration_domain_policies_domain ON integration_domain_policies (account_id, domain);
CREATE UNIQUE INDEX IF NOT EXISTS uq_integration_domain_policies_scope ON integration_domain_policies (account_id, COALESCE(bot_id, ''), domain);

CREATE TABLE IF NOT EXISTS discovered_integrations (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  domain TEXT NOT NULL,
  protocol TEXT NOT NULL CHECK (protocol IN ('cloud_directory', 'dns_txt', 'dns_srv', 'poppy', 'well_known_mcp', 'well_known_agent', 'well_known_openapi', 'http_link')),
  endpoint_url TEXT NOT NULL,
  origin_verified BOOLEAN NOT NULL,
  dnssec_valid BOOLEAN,
  trust_tier TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('discovered', 'approved', 'denied')),
  metadata TEXT NOT NULL DEFAULT '{}',
  discovered_at DATETIME NOT NULL,
  expires_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_discovered_integrations_account ON discovered_integrations (account_id);
CREATE INDEX IF NOT EXISTS idx_discovered_integrations_domain ON discovered_integrations (account_id, domain, status);
CREATE INDEX IF NOT EXISTS idx_discovered_integrations_expires ON discovered_integrations (account_id, expires_at);

-- +goose Down
DROP TABLE IF EXISTS discovered_integrations;
DROP TABLE IF EXISTS integration_domain_policies;
DROP TABLE IF EXISTS storage_object_tiers;
DROP TABLE IF EXISTS storage_policies;
DROP TABLE IF EXISTS mfa_site_policies;
DROP TABLE IF EXISTS gatherer_notes;
DROP TABLE IF EXISTS gatherer_sources;
DROP TABLE IF EXISTS research_bundles;
DROP TABLE IF EXISTS routine_step_runs;
DROP TABLE IF EXISTS routine_steps;
ALTER TABLE routines DROP COLUMN briefing_template;
ALTER TABLE routines DROP COLUMN workflow_mode;
