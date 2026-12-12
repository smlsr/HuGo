-- 0018_auth_web_loopback.sql  CR-017 / CAP-AUTH-WEB-LOOPBACK; expand-only, idempotent.
-- +goose Up
CREATE TABLE IF NOT EXISTS app_auth_handoffs (
  id char(26),
  client_kind text NOT NULL CHECK (client_kind IN ('desktop', 'mobile_ios', 'mobile_android', 'cli', 'extension')),
  callback_mode text NOT NULL CHECK (callback_mode IN ('loopback_post', 'deep_link', 'manual_code')),
  callback_url text,
  loopback_port integer CHECK (loopback_port IS NULL OR (loopback_port >= 1 AND loopback_port <= 65535)),
  code_challenge text NOT NULL,
  code_challenge_method text NOT NULL DEFAULT 'S256' CHECK (code_challenge_method = 'S256'),
  state_key text NOT NULL,
  state_hash text NOT NULL,
  token_class text NOT NULL DEFAULT 'interactive_app',
  device_name text,
  endpoint_kind text,
  app_version text,
  exchange_code_hash text UNIQUE,
  manual_code_hash text UNIQUE,
  account_id char(26) REFERENCES accounts,
  user_id char(26) REFERENCES users,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'completed', 'consumed', 'expired')),
  expires_at timestamptz NOT NULL,
  completed_at timestamptz,
  consumed_at timestamptz,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_app_auth_handoffs_expires_at ON app_auth_handoffs (expires_at);
CREATE INDEX IF NOT EXISTS idx_app_auth_handoffs_status ON app_auth_handoffs (status);
CREATE INDEX IF NOT EXISTS idx_app_auth_handoffs_account_user ON app_auth_handoffs (account_id, user_id);
-- +goose Down
DROP TABLE IF EXISTS app_auth_handoffs;
