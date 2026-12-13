-- 0026_kv_calendar.sql  CR-018 / CAP-MEM-KV-CALENDAR; expand-only, idempotent.
-- Typed KV memory with namespaces bot | task | account, TTL, CAS versions, pinning and taint (D-082);
-- native calendar entries with wake triggers and the bot timezone link of the timezone chain (D-079).
-- +goose Up
CREATE TABLE IF NOT EXISTS kv_entries (
  account_id char(26) NOT NULL REFERENCES accounts,
  namespace text NOT NULL CHECK (namespace IN ('bot', 'task', 'account')),
  bot_id text NOT NULL DEFAULT '',
  task_slug text NOT NULL DEFAULT '',
  key text NOT NULL CHECK (key ~ '^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$'),
  value jsonb NOT NULL,
  value_type text NOT NULL CHECK (value_type IN ('string', 'number', 'boolean', 'json', 'datetime', 'list')),
  version bigint NOT NULL,
  pinned boolean NOT NULL DEFAULT false,
  provenance text NOT NULL DEFAULT 'bot' CHECK (provenance IN ('person', 'bot', 'import', 'routine', 'a2a')),
  tainted boolean NOT NULL DEFAULT false,
  tags jsonb NOT NULL DEFAULT '[]',
  size_bytes integer NOT NULL CHECK (size_bytes <= 65536),
  ttl_seconds integer,
  expires_at timestamptz,
  updated_by_kind text NOT NULL CHECK (updated_by_kind IN ('user', 'bot', 'system')),
  updated_by_id text NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (account_id, namespace, bot_id, task_slug, key),
  CHECK ((namespace = 'account') = (bot_id = '')),
  CHECK ((namespace = 'task') = (task_slug <> ''))
);
CREATE INDEX IF NOT EXISTS idx_kv_entries_pinned ON kv_entries (account_id, bot_id) WHERE pinned;
CREATE INDEX IF NOT EXISTS idx_kv_entries_expires ON kv_entries (expires_at) WHERE expires_at IS NOT NULL;
ALTER TABLE kv_entries ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS calendar_events (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  bot_id char(26),
  routine_id char(26),
  kind text NOT NULL CHECK (kind IN ('event', 'milestone', 'deadline', 'reminder', 'block')),
  title text NOT NULL,
  notes text,
  starts_at timestamptz NOT NULL,
  ends_at timestamptz,
  all_day boolean NOT NULL DEFAULT false,
  timezone text NOT NULL,
  rrule text,
  wake boolean NOT NULL DEFAULT false,
  wake_trigger_id char(26),
  remind_before_minutes jsonb NOT NULL DEFAULT '[]',
  attendees jsonb NOT NULL DEFAULT '[]',
  status text NOT NULL CHECK (status IN ('scheduled', 'done', 'cancelled')),
  source text NOT NULL DEFAULT 'native' CHECK (source IN ('native', 'mcp')),
  external_ref text,
  linked_conversation_id char(26),
  linked_assignment_id char(26),
  created_by_kind text NOT NULL CHECK (created_by_kind IN ('user', 'bot', 'system')),
  created_by_id text NOT NULL,
  version bigint NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_calendar_events_window ON calendar_events (account_id, bot_id, starts_at);
CREATE INDEX IF NOT EXISTS idx_calendar_events_account ON calendar_events (account_id);
ALTER TABLE calendar_events ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS calendar_reminders (
  id char(26),
  account_id char(26) NOT NULL,
  event_id char(26) NOT NULL REFERENCES calendar_events,
  occurrence_at timestamptz NOT NULL,
  due_at timestamptz NOT NULL,
  status text NOT NULL CHECK (status IN ('pending', 'fired', 'cancelled')),
  fired_at timestamptz,
  next_attempt_at timestamptz,
  PRIMARY KEY (id),
  UNIQUE (event_id, occurrence_at, due_at)
);
CREATE INDEX IF NOT EXISTS idx_calendar_reminders_due ON calendar_reminders (status, due_at);
CREATE INDEX IF NOT EXISTS idx_calendar_reminders_account ON calendar_reminders (account_id);
ALTER TABLE calendar_reminders ENABLE ROW LEVEL SECURITY;

ALTER TABLE bots ADD COLUMN IF NOT EXISTS timezone text;
-- +goose Down
ALTER TABLE bots DROP COLUMN IF EXISTS timezone;
DROP TABLE IF EXISTS calendar_reminders;
DROP TABLE IF EXISTS calendar_events;
DROP TABLE IF EXISTS kv_entries;
