-- 0013_product_capabilities.sql  Expand-only CR-009 product capabilities schema (D-051..D-058); idempotent.
-- +goose Up
CREATE TABLE IF NOT EXISTS client_version_policies (
  platform text NOT NULL CHECK (platform IN ('macos', 'windows', 'linux', 'ios', 'android', 'web', 'hugod')),
  min_supported_version text NOT NULL,
  recommended_version text NOT NULL,
  force_update boolean NOT NULL DEFAULT false,
  update_url text NOT NULL,
  release_notes_url text,
  message text,
  updated_by text NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (platform)
);

ALTER TABLE routines ADD COLUMN IF NOT EXISTS workflow_mode text NOT NULL DEFAULT 'single' CHECK (workflow_mode IN ('single', 'dag'));
ALTER TABLE routines ADD COLUMN IF NOT EXISTS briefing_template text;

CREATE TABLE IF NOT EXISTS routine_steps (
  id char(26) NOT NULL,
  account_id char(26) NOT NULL,
  routine_id char(26) NOT NULL REFERENCES routines(id),
  step_key text NOT NULL,
  title text NOT NULL,
  step_order integer NOT NULL,
  depends_on jsonb NOT NULL DEFAULT '[]'::jsonb,
  condition_cel text,
  tool_or_prompt jsonb NOT NULL DEFAULT '{}'::jsonb,
  timeout_sec integer NOT NULL CHECK (timeout_sec > 0),
  retry_policy jsonb NOT NULL DEFAULT '{}'::jsonb,
  on_failure text NOT NULL CHECK (on_failure IN ('continue', 'abort', 'fallback')),
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id),
  UNIQUE (account_id, routine_id, step_key)
);
CREATE INDEX IF NOT EXISTS idx_routine_steps_account ON routine_steps (account_id);
CREATE INDEX IF NOT EXISTS idx_routine_steps_routine ON routine_steps (account_id, routine_id, step_order);
ALTER TABLE routine_steps ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS routine_step_runs (
  id char(26) NOT NULL,
  account_id char(26) NOT NULL,
  fire_id text NOT NULL,
  routine_id char(26) NOT NULL,
  step_id char(26) NOT NULL REFERENCES routine_steps(id),
  status text NOT NULL CHECK (status IN ('pending', 'running', 'waiting_approval', 'done', 'failed', 'skipped')),
  attempt integer NOT NULL CHECK (attempt > 0),
  output_blob_sha text,
  output_summary text,
  error_code text,
  started_at timestamptz,
  finished_at timestamptz,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_routine_step_runs_account ON routine_step_runs (account_id);
CREATE INDEX IF NOT EXISTS idx_routine_step_runs_fire ON routine_step_runs (account_id, fire_id);
CREATE INDEX IF NOT EXISTS idx_routine_step_runs_step ON routine_step_runs (account_id, step_id);
ALTER TABLE routine_step_runs ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS research_bundles (
  id char(26) NOT NULL,
  account_id char(26) NOT NULL,
  bot_id char(26) NOT NULL,
  conversation_id char(26),
  run_id char(26),
  title text NOT NULL,
  query text NOT NULL,
  status text NOT NULL CHECK (status IN ('decomposing', 'gathering', 'synthesizing', 'done', 'failed')),
  sub_questions jsonb NOT NULL DEFAULT '[]'::jsonb,
  contradictions jsonb NOT NULL DEFAULT '[]'::jsonb,
  artifact_blob_sha text,
  artifact_format text NOT NULL CHECK (artifact_format IN ('md', 'html', 'pdf')),
  storage_tier text NOT NULL CHECK (storage_tier IN ('cloud', 'host')),
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_research_bundles_account ON research_bundles (account_id);
CREATE INDEX IF NOT EXISTS idx_research_bundles_bot ON research_bundles (account_id, bot_id);
CREATE INDEX IF NOT EXISTS idx_research_bundles_status ON research_bundles (account_id, status);
ALTER TABLE research_bundles ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS gatherer_sources (
  id char(26) NOT NULL,
  account_id char(26) NOT NULL,
  bundle_id char(26) NOT NULL REFERENCES research_bundles(id),
  source_kind text NOT NULL CHECK (source_kind IN ('web', 'mcp', 'mail', 'doc', 'file')),
  uri text NOT NULL,
  title text,
  snapshot_blob_sha text,
  content_hash text,
  tainted boolean NOT NULL DEFAULT true,
  fetched_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_gatherer_sources_account ON gatherer_sources (account_id);
CREATE INDEX IF NOT EXISTS idx_gatherer_sources_bundle ON gatherer_sources (account_id, bundle_id);
ALTER TABLE gatherer_sources ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS gatherer_notes (
  id char(26) NOT NULL,
  account_id char(26) NOT NULL,
  bundle_id char(26) NOT NULL REFERENCES research_bundles(id),
  source_id char(26) REFERENCES gatherer_sources(id),
  sub_question_idx integer NOT NULL CHECK (sub_question_idx >= 0),
  claim text NOT NULL,
  excerpt text NOT NULL,
  confidence text NOT NULL CHECK (confidence IN ('high', 'medium', 'low')),
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_gatherer_notes_account ON gatherer_notes (account_id);
CREATE INDEX IF NOT EXISTS idx_gatherer_notes_bundle ON gatherer_notes (account_id, bundle_id);
CREATE INDEX IF NOT EXISTS idx_gatherer_notes_source ON gatherer_notes (account_id, source_id);
ALTER TABLE gatherer_notes ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS mfa_site_policies (
  id char(26) NOT NULL,
  account_id char(26) NOT NULL,
  bot_id char(26),
  domain text NOT NULL,
  prefer_local_host_profile boolean NOT NULL DEFAULT true,
  vault_totp_secret_id char(26),
  allow_mail_otp_match boolean NOT NULL DEFAULT false,
  allow_sms_otp_match boolean NOT NULL DEFAULT false,
  otp_sender_allowlist jsonb NOT NULL DEFAULT '[]'::jsonb,
  otp_window_sec integer NOT NULL DEFAULT 120 CHECK (otp_window_sec > 0),
  max_attempts integer NOT NULL DEFAULT 3 CHECK (max_attempts > 0),
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_mfa_site_policies_account ON mfa_site_policies (account_id);
CREATE INDEX IF NOT EXISTS idx_mfa_site_policies_domain ON mfa_site_policies (account_id, domain);
CREATE UNIQUE INDEX IF NOT EXISTS uq_mfa_site_policies_scope ON mfa_site_policies (account_id, COALESCE(bot_id, ''), domain);
ALTER TABLE mfa_site_policies ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS storage_policies (
  id char(26) NOT NULL,
  account_id char(26) NOT NULL,
  device_id char(26) NOT NULL,
  default_tier text NOT NULL CHECK (default_tier IN ('cloud', 'host')),
  cache_cap_bytes bigint NOT NULL CHECK (cache_cap_bytes > 0),
  eviction_policy text NOT NULL DEFAULT 'lru_unpinned',
  protect_auth_profiles boolean NOT NULL DEFAULT true,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (id),
  UNIQUE (account_id, device_id)
);
CREATE INDEX IF NOT EXISTS idx_storage_policies_account ON storage_policies (account_id);
ALTER TABLE storage_policies ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS storage_object_tiers (
  id char(26) NOT NULL,
  account_id char(26) NOT NULL,
  device_id char(26) NOT NULL,
  blob_sha text NOT NULL,
  category text NOT NULL CHECK (category IN ('artifacts', 'recordings', 'browser_cache', 'skill_venvs', 'offline_db', 'logs_temp')),
  tier text NOT NULL CHECK (tier IN ('cloud', 'host', 'local_cache')),
  size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
  pinned boolean NOT NULL DEFAULT false,
  cloud_synced boolean NOT NULL DEFAULT false,
  last_accessed_at timestamptz NOT NULL,
  PRIMARY KEY (id),
  UNIQUE (account_id, device_id, blob_sha, category)
);
CREATE INDEX IF NOT EXISTS idx_storage_object_tiers_account ON storage_object_tiers (account_id);
CREATE INDEX IF NOT EXISTS idx_storage_object_tiers_lru ON storage_object_tiers (account_id, device_id, tier, pinned, last_accessed_at);
ALTER TABLE storage_object_tiers ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS known_connector_directory (
  id text NOT NULL,
  domain_pattern text NOT NULL,
  vendor_name text NOT NULL,
  connector_kind text NOT NULL CHECK (connector_kind IN ('mcp', 'openapi', 'a2a', 'top20')),
  endpoint_url text NOT NULL,
  transport text NOT NULL CHECK (transport IN ('streamable_http', 'sse', 'stdio')),
  auth_method text NOT NULL CHECK (auth_method IN ('oauth21', 'api_key', 'oidc', 'none')),
  trust_tier text NOT NULL CHECK (trust_tier IN ('verified_first_party', 'verified_vendor', 'community')),
  capabilities jsonb NOT NULL DEFAULT '[]'::jsonb,
  signature text NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_known_connector_directory_domain ON known_connector_directory (domain_pattern);
CREATE INDEX IF NOT EXISTS idx_known_connector_directory_trust ON known_connector_directory (trust_tier);

CREATE TABLE IF NOT EXISTS integration_domain_policies (
  id char(26) NOT NULL,
  account_id char(26) NOT NULL,
  bot_id char(26),
  domain text NOT NULL,
  routing_mode text NOT NULL CHECK (routing_mode IN ('digital_preferred', 'ask_on_discover', 'force_browser', 'digital_only')),
  denied_connectors jsonb NOT NULL DEFAULT '[]'::jsonb,
  approved_connectors jsonb NOT NULL DEFAULT '[]'::jsonb,
  reason text,
  updated_by text NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_integration_domain_policies_account ON integration_domain_policies (account_id);
CREATE INDEX IF NOT EXISTS idx_integration_domain_policies_domain ON integration_domain_policies (account_id, domain);
CREATE UNIQUE INDEX IF NOT EXISTS uq_integration_domain_policies_scope ON integration_domain_policies (account_id, COALESCE(bot_id, ''), domain);
ALTER TABLE integration_domain_policies ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS discovered_integrations (
  id char(26) NOT NULL,
  account_id char(26) NOT NULL,
  domain text NOT NULL,
  protocol text NOT NULL CHECK (protocol IN ('cloud_directory', 'dns_txt', 'dns_srv', 'poppy', 'well_known_mcp', 'well_known_agent', 'well_known_openapi', 'http_link')),
  endpoint_url text NOT NULL,
  origin_verified boolean NOT NULL,
  dnssec_valid boolean,
  trust_tier text NOT NULL,
  status text NOT NULL CHECK (status IN ('discovered', 'approved', 'denied')),
  metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
  discovered_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_discovered_integrations_account ON discovered_integrations (account_id);
CREATE INDEX IF NOT EXISTS idx_discovered_integrations_domain ON discovered_integrations (account_id, domain, status);
CREATE INDEX IF NOT EXISTS idx_discovered_integrations_expires ON discovered_integrations (account_id, expires_at);
ALTER TABLE discovered_integrations ENABLE ROW LEVEL SECURITY;

-- +goose Down
DROP TABLE IF EXISTS discovered_integrations;
DROP TABLE IF EXISTS integration_domain_policies;
DROP TABLE IF EXISTS known_connector_directory;
DROP TABLE IF EXISTS storage_object_tiers;
DROP TABLE IF EXISTS storage_policies;
DROP TABLE IF EXISTS mfa_site_policies;
DROP TABLE IF EXISTS gatherer_notes;
DROP TABLE IF EXISTS gatherer_sources;
DROP TABLE IF EXISTS research_bundles;
DROP TABLE IF EXISTS routine_step_runs;
DROP TABLE IF EXISTS routine_steps;
ALTER TABLE routines DROP COLUMN IF EXISTS briefing_template;
ALTER TABLE routines DROP COLUMN IF EXISTS workflow_mode;
DROP TABLE IF EXISTS client_version_policies;
