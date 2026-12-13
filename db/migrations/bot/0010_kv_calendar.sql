-- 0010_kv_calendar.sql  Bot SQLite mirror for CR-018 / CAP-MEM-KV-CALENDAR (cloud 0025). The local hugod owns
-- bot and task KV namespaces and calendar wakes offline and syncs them through SYNC-OUTBOX (D-079, D-082).
-- Foreign keys referencing cloud-only accounts are omitted per D-033.
-- +goose Up
CREATE TABLE IF NOT EXISTS kv_entries (
  account_id TEXT NOT NULL,
  namespace TEXT NOT NULL,
  bot_id TEXT NOT NULL DEFAULT '',
  task_slug TEXT NOT NULL DEFAULT '',
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  value_type TEXT NOT NULL,
  version INTEGER NOT NULL,
  pinned BOOLEAN NOT NULL DEFAULT 0,
  provenance TEXT NOT NULL DEFAULT 'bot',
  tainted BOOLEAN NOT NULL DEFAULT 0,
  tags TEXT NOT NULL DEFAULT '[]',
  size_bytes INTEGER NOT NULL CHECK (size_bytes <= 65536),
  ttl_seconds INTEGER,
  expires_at DATETIME,
  updated_by_kind TEXT NOT NULL,
  updated_by_id TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (account_id, namespace, bot_id, task_slug, key)
);
CREATE INDEX IF NOT EXISTS idx_kv_entries_pinned ON kv_entries (bot_id, pinned);

CREATE TABLE IF NOT EXISTS calendar_events (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT,
  routine_id TEXT,
  kind TEXT NOT NULL,
  title TEXT NOT NULL,
  notes TEXT,
  starts_at DATETIME NOT NULL,
  ends_at DATETIME,
  all_day BOOLEAN NOT NULL DEFAULT 0,
  timezone TEXT NOT NULL,
  rrule TEXT,
  wake BOOLEAN NOT NULL DEFAULT 0,
  wake_trigger_id TEXT,
  remind_before_minutes TEXT NOT NULL DEFAULT '[]',
  attendees TEXT NOT NULL DEFAULT '[]',
  status TEXT NOT NULL,
  source TEXT NOT NULL DEFAULT 'native',
  external_ref TEXT,
  linked_conversation_id TEXT,
  linked_assignment_id TEXT,
  created_by_kind TEXT NOT NULL,
  created_by_id TEXT NOT NULL,
  version INTEGER NOT NULL,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_calendar_events_window ON calendar_events (bot_id, starts_at);

CREATE TABLE IF NOT EXISTS calendar_reminders (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  event_id TEXT NOT NULL REFERENCES calendar_events(id),
  occurrence_at DATETIME NOT NULL,
  due_at DATETIME NOT NULL,
  status TEXT NOT NULL,
  fired_at DATETIME,
  next_attempt_at DATETIME,
  PRIMARY KEY (id),
  UNIQUE (event_id, occurrence_at, due_at)
);
CREATE INDEX IF NOT EXISTS idx_calendar_reminders_due ON calendar_reminders (status, due_at);

ALTER TABLE bots ADD COLUMN timezone TEXT;
-- +goose Down
ALTER TABLE bots DROP COLUMN timezone;
DROP TABLE IF EXISTS calendar_reminders;
DROP TABLE IF EXISTS calendar_events;
DROP TABLE IF EXISTS kv_entries;
