-- 0022_universal_notifications.sql  CR-017 / CAP-NOTIFY-UNIVERSAL; expand-only, idempotent, out-of-order safe.
-- +goose Up

-- 1. Extend devices with endpoint_kind (human endpoints + companion) and notifications_enabled.
ALTER TABLE devices
  ADD COLUMN IF NOT EXISTS endpoint_kind text
  CHECK (endpoint_kind IS NULL OR endpoint_kind IN ('ios', 'macos', 'windows', 'android', 'web', 'companion'));
ALTER TABLE devices
  ADD COLUMN IF NOT EXISTS notifications_enabled boolean NOT NULL DEFAULT true;

-- 2. Extend push_tokens with device link (SET NULL on device delete), nullable human-only
--    endpoint_kind (no default so platform-based fallback classifies legacy/untyped tokens
--    accurately; CHECK excludes companion), notifications_enabled, device_label,
--    last_seen_at, and disabled_at.
ALTER TABLE push_tokens
  ADD COLUMN IF NOT EXISTS device_id char(26) REFERENCES devices ON DELETE SET NULL;
ALTER TABLE push_tokens
  ADD COLUMN IF NOT EXISTS endpoint_kind text
  CHECK (endpoint_kind IS NULL OR endpoint_kind IN ('ios', 'macos', 'windows', 'android', 'web'));
ALTER TABLE push_tokens
  ADD COLUMN IF NOT EXISTS notifications_enabled boolean NOT NULL DEFAULT true;
ALTER TABLE push_tokens
  ADD COLUMN IF NOT EXISTS device_label text;
ALTER TABLE push_tokens
  ADD COLUMN IF NOT EXISTS last_seen_at timestamptz;
ALTER TABLE push_tokens
  ADD COLUMN IF NOT EXISTS disabled_at timestamptz;

CREATE INDEX IF NOT EXISTS idx_push_tokens_account_device ON push_tokens (account_id, device_id);
CREATE INDEX IF NOT EXISTS idx_push_tokens_account_user ON push_tokens (account_id, user_id);

-- 3. Tenant-scoped universal notifications table (F33).
CREATE TABLE IF NOT EXISTS notifications (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  scope text NOT NULL CHECK (scope IN ('account', 'device')),
  target_user_id char(26) REFERENCES users,
  target_device_id char(26) REFERENCES devices ON DELETE SET NULL,
  sender_actor text NOT NULL DEFAULT '',
  title text NOT NULL,
  body text NOT NULL,
  icon_url text,
  image_url text,
  action_url text,
  metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
  priority text NOT NULL DEFAULT 'normal' CHECK (priority IN ('low', 'normal', 'high', 'urgent')),
  category text,
  idempotency_key text,
  delivered_count integer NOT NULL DEFAULT 0,
  failed_count integer NOT NULL DEFAULT 0,
  skipped_companion_count integer NOT NULL DEFAULT 0,
  read_at timestamptz,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);

CREATE INDEX IF NOT EXISTS idx_notifications_account_created
  ON notifications (account_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_notifications_account_user
  ON notifications (account_id, target_user_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_notifications_account_idempotency
  ON notifications (account_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;
ALTER TABLE notifications ENABLE ROW LEVEL SECURITY;

-- 4. Per-endpoint notification delivery receipts (records delivered, failed, and skipped_companion).
--    user_id, platform, and push_token_id are nullable for skipped_companion audit rows because
--    account-wide notifications (scope = 'account', target_user_id IS NULL) fan out across
--    account-scoped companion devices that have no user_id.
--    push_token_id and device_id use ON DELETE SET NULL so token rotation/device removal never
--    blocks on delivery history; user_id stays NO ACTION because nulling user_id on a human
--    row would violate the CHECK constraint below.
CREATE TABLE IF NOT EXISTS notification_deliveries (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  notification_id char(26) NOT NULL REFERENCES notifications ON DELETE CASCADE,
  push_token_id char(26) REFERENCES push_tokens ON DELETE SET NULL,
  device_id char(26) REFERENCES devices ON DELETE SET NULL,
  user_id char(26) REFERENCES users,
  endpoint_kind text NOT NULL CHECK (endpoint_kind IN ('ios', 'macos', 'windows', 'android', 'web', 'companion')),
  platform text CHECK (platform IS NULL OR platform IN ('apns', 'fcm', 'web', 'desktop')),
  status text NOT NULL CHECK (status IN ('queued', 'delivered', 'failed', 'skipped_companion', 'read')),
  provider_receipt_id text,
  error_code text,
  delivered_at timestamptz,
  read_at timestamptz,
  attempted_at timestamptz NOT NULL,
  PRIMARY KEY (id),
  CHECK (
    (endpoint_kind = 'companion' AND status = 'skipped_companion' AND push_token_id IS NULL)
    OR
    (endpoint_kind <> 'companion' AND user_id IS NOT NULL AND platform IS NOT NULL)
  )
);

CREATE INDEX IF NOT EXISTS idx_notification_deliveries_account_notif
  ON notification_deliveries (account_id, notification_id);
CREATE INDEX IF NOT EXISTS idx_notification_deliveries_account_device
  ON notification_deliveries (account_id, device_id);
ALTER TABLE notification_deliveries ENABLE ROW LEVEL SECURITY;

-- +goose Down
DROP TABLE IF EXISTS notification_deliveries;
DROP TABLE IF EXISTS notifications;
DROP INDEX IF EXISTS idx_push_tokens_account_user;
DROP INDEX IF EXISTS idx_push_tokens_account_device;
ALTER TABLE push_tokens DROP COLUMN IF EXISTS disabled_at;
ALTER TABLE push_tokens DROP COLUMN IF EXISTS last_seen_at;
ALTER TABLE push_tokens DROP COLUMN IF EXISTS device_label;
ALTER TABLE push_tokens DROP COLUMN IF EXISTS notifications_enabled;
ALTER TABLE push_tokens DROP COLUMN IF EXISTS endpoint_kind;
ALTER TABLE push_tokens DROP COLUMN IF EXISTS device_id;
ALTER TABLE devices DROP COLUMN IF EXISTS notifications_enabled;
ALTER TABLE devices DROP COLUMN IF EXISTS endpoint_kind;
