-- 0017_usage_metering_tags.sql  CR-012 / CAP-BIL-METER (0011..0016 reserved for parallel waves); expand-only, idempotent.
-- +goose Up
-- 1. Extend price_list in place with per-bucket token/multimodal rates, non-LLM SKU fields,
--    markup basis points, and effective pricing windows (zero breaking changes to 0008_billing).
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS sku_kind text NOT NULL DEFAULT 'llm';
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS provider text NOT NULL DEFAULT '';
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS unit_kind text NOT NULL DEFAULT 'token';
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS unit_price_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS cache_read_per_mtok_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS cache_write_per_mtok_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS reasoning_per_mtok_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS embedding_per_mtok_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS audio_in_per_min_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS audio_out_per_min_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS image_per_unit_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS markup_bps integer NOT NULL DEFAULT 0;
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS rate_card_version text NOT NULL DEFAULT 'v1';
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS effective_from timestamptz NOT NULL DEFAULT now();
ALTER TABLE price_list ADD COLUMN IF NOT EXISTS effective_to timestamptz;
CREATE INDEX IF NOT EXISTS idx_price_list_sku_kind ON price_list (sku_kind, provider);

-- 2. Extend usage_ledger in place with execution tags, attribution IDs, granular token/unit
--    counters, per-bucket costs, idempotency key, and low-cardinality tags JSONB.
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS idempotency_key text;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS hosted_by text NOT NULL DEFAULT 'hugo_cloud';
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS call_kind text NOT NULL DEFAULT 'turn';
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS provider text NOT NULL DEFAULT '';
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS model_ref text;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS sku text;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS unit_kind text NOT NULL DEFAULT 'token';
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS quantity bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS bot_id char(26);
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS user_id char(26);
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS conversation_id char(26);
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS root_run_id char(26);
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS step_index integer;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS tool_call_id text;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS selection_id char(26);
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS routine_run_id text;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS computer_id char(26);
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS browser_session_id char(26);
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS uncached_input_tokens bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS cache_read_tokens bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS cache_write_tokens bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS reasoning_tokens bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS total_tokens bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS embedding_tokens bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS audio_input_seconds bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS audio_output_seconds bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS image_count integer NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS bytes bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS latency_ms integer NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS outcome text NOT NULL DEFAULT 'ok';
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS provider_cost_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS markup_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS billed_cost_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS estimated_provider_cost_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS rate_card_version text NOT NULL DEFAULT 'v1';
ALTER TABLE usage_ledger ADD COLUMN IF NOT EXISTS tags jsonb NOT NULL DEFAULT '{}'::jsonb;

CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_ledger_account_idempotency
  ON usage_ledger (account_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_usage_ledger_account_at_desc
  ON usage_ledger (account_id, at DESC);
CREATE INDEX IF NOT EXISTS idx_usage_ledger_account_hosted_kind_call_at
  ON usage_ledger (account_id, hosted_by, kind, call_kind, at DESC);
CREATE INDEX IF NOT EXISTS idx_usage_ledger_account_bot_at
  ON usage_ledger (account_id, bot_id, at DESC);
CREATE INDEX IF NOT EXISTS idx_usage_ledger_account_run
  ON usage_ledger (account_id, run_id);
CREATE INDEX IF NOT EXISTS idx_usage_ledger_account_root_run
  ON usage_ledger (account_id, root_run_id);

-- 3. Tenant-scoped monthly cloud spend budgets with optional per-bot overrides and RLS.
CREATE TABLE IF NOT EXISTS usage_budgets (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  bot_id char(26) REFERENCES bots,
  monthly_limit_micros bigint NOT NULL CHECK (monthly_limit_micros >= 0),
  alert_threshold_pct integer NOT NULL DEFAULT 80 CHECK (alert_threshold_pct BETWEEN 1 AND 100),
  hard_stop_enabled boolean NOT NULL DEFAULT false,
  last_alert_period text,
  version bigint NOT NULL DEFAULT 1,
  updated_by char(26),
  updated_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_usage_budgets_account ON usage_budgets (account_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_usage_budgets_account_bot
  ON usage_budgets (account_id, COALESCE(bot_id, ''));
ALTER TABLE usage_budgets ENABLE ROW LEVEL SECURITY;

-- +goose Down
DROP TABLE IF EXISTS usage_budgets;
DROP INDEX IF EXISTS idx_usage_ledger_account_root_run;
DROP INDEX IF EXISTS idx_usage_ledger_account_run;
DROP INDEX IF EXISTS idx_usage_ledger_account_bot_at;
DROP INDEX IF EXISTS idx_usage_ledger_account_hosted_kind_call_at;
DROP INDEX IF EXISTS idx_usage_ledger_account_at_desc;
DROP INDEX IF EXISTS idx_usage_ledger_account_idempotency;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS tags;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS rate_card_version;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS estimated_provider_cost_micros;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS billed_cost_micros;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS markup_micros;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS provider_cost_micros;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS outcome;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS latency_ms;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS bytes;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS image_count;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS audio_output_seconds;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS audio_input_seconds;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS embedding_tokens;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS total_tokens;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS reasoning_tokens;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS cache_write_tokens;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS cache_read_tokens;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS uncached_input_tokens;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS browser_session_id;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS computer_id;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS routine_run_id;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS selection_id;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS tool_call_id;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS step_index;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS root_run_id;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS conversation_id;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS user_id;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS bot_id;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS quantity;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS unit_kind;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS sku;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS model_ref;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS provider;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS call_kind;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS hosted_by;
ALTER TABLE usage_ledger DROP COLUMN IF EXISTS idempotency_key;
DROP INDEX IF EXISTS idx_price_list_sku_kind;
ALTER TABLE price_list DROP COLUMN IF EXISTS effective_to;
ALTER TABLE price_list DROP COLUMN IF EXISTS effective_from;
ALTER TABLE price_list DROP COLUMN IF EXISTS rate_card_version;
ALTER TABLE price_list DROP COLUMN IF EXISTS markup_bps;
ALTER TABLE price_list DROP COLUMN IF EXISTS image_per_unit_micros;
ALTER TABLE price_list DROP COLUMN IF EXISTS audio_out_per_min_micros;
ALTER TABLE price_list DROP COLUMN IF EXISTS audio_in_per_min_micros;
ALTER TABLE price_list DROP COLUMN IF EXISTS embedding_per_mtok_micros;
ALTER TABLE price_list DROP COLUMN IF EXISTS reasoning_per_mtok_micros;
ALTER TABLE price_list DROP COLUMN IF EXISTS cache_write_per_mtok_micros;
ALTER TABLE price_list DROP COLUMN IF EXISTS cache_read_per_mtok_micros;
ALTER TABLE price_list DROP COLUMN IF EXISTS unit_price_micros;
ALTER TABLE price_list DROP COLUMN IF EXISTS unit_kind;
ALTER TABLE price_list DROP COLUMN IF EXISTS provider;
ALTER TABLE price_list DROP COLUMN IF EXISTS sku_kind;
