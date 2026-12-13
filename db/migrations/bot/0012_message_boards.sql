-- 0012_message_boards.sql  Bot SQLite mirror for CR-018 / CAP-BOT-ROOMS (cloud 0027). Boards the local bots are
-- members of, their topics and posts, and the guard ledger are synced for offline reads and guard checks (D-083, D-087).
-- Foreign keys referencing cloud-only accounts are omitted per D-033.
-- +goose Up
ALTER TABLE channels ADD COLUMN kind TEXT NOT NULL DEFAULT 'room';
ALTER TABLE channels ADD COLUMN tier TEXT;
ALTER TABLE channels ADD COLUMN slug TEXT;
ALTER TABLE channels ADD COLUMN description TEXT;
ALTER TABLE channels ADD COLUMN owner_user_id TEXT;
ALTER TABLE channels ADD COLUMN visibility TEXT NOT NULL DEFAULT 'account';
ALTER TABLE channels ADD COLUMN posting TEXT NOT NULL DEFAULT 'members';
ALTER TABLE channels ADD COLUMN bot_access TEXT NOT NULL DEFAULT 'read_post';
ALTER TABLE channels ADD COLUMN moderation TEXT NOT NULL DEFAULT 'none';
ALTER TABLE channels ADD COLUMN auto_membership BOOLEAN NOT NULL DEFAULT 0;
ALTER TABLE channels ADD COLUMN guards TEXT NOT NULL DEFAULT '{}';
ALTER TABLE channels ADD COLUMN archived_at DATETIME;
ALTER TABLE channels ADD COLUMN created_at DATETIME;

ALTER TABLE channel_members ADD COLUMN member_account_id TEXT;
ALTER TABLE channel_members ADD COLUMN mode TEXT NOT NULL DEFAULT 'subscribed';
ALTER TABLE channel_members ADD COLUMN notify TEXT NOT NULL DEFAULT 'mentions';
ALTER TABLE channel_members ADD COLUMN filter TEXT NOT NULL DEFAULT '{}';
ALTER TABLE channel_members ADD COLUMN via TEXT NOT NULL DEFAULT 'self';
ALTER TABLE channel_members ADD COLUMN joined_at DATETIME;
ALTER TABLE channel_members ADD COLUMN left_at DATETIME;

CREATE TABLE IF NOT EXISTS board_topics (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  board_id TEXT NOT NULL REFERENCES channels(id),
  conversation_id TEXT NOT NULL REFERENCES conversations(id),
  kind TEXT NOT NULL,
  title TEXT NOT NULL,
  state TEXT NOT NULL,
  pinned BOOLEAN NOT NULL DEFAULT 0,
  locked BOOLEAN NOT NULL DEFAULT 0,
  hidden BOOLEAN NOT NULL DEFAULT 0,
  accepted_post_id TEXT,
  for_bot_id TEXT,
  holder TEXT,
  needs TEXT NOT NULL DEFAULT '[]',
  attempts INTEGER NOT NULL DEFAULT 0,
  result TEXT,
  linked_assignment_id TEXT,
  author_kind TEXT NOT NULL,
  author_id TEXT NOT NULL,
  author_account_id TEXT NOT NULL,
  labels TEXT NOT NULL DEFAULT '[]',
  reply_count INTEGER NOT NULL DEFAULT 0,
  last_post_at DATETIME NOT NULL,
  version INTEGER NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_board_topics_board ON board_topics (board_id, last_post_at);

CREATE TABLE IF NOT EXISTS board_posts (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  board_id TEXT NOT NULL REFERENCES channels(id),
  topic_id TEXT NOT NULL REFERENCES board_topics(id),
  message_id TEXT NOT NULL REFERENCES messages(id),
  reply_to_post_id TEXT,
  author_kind TEXT NOT NULL,
  author_id TEXT NOT NULL,
  author_account_id TEXT NOT NULL,
  mentions TEXT NOT NULL DEFAULT '[]',
  data TEXT,
  tainted BOOLEAN NOT NULL DEFAULT 1,
  delivery TEXT NOT NULL,
  hop INTEGER NOT NULL DEFAULT 0,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_board_posts_topic ON board_posts (topic_id, created_at);

CREATE TABLE IF NOT EXISTS peer_guard_ledger (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  guard TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  bot_id TEXT,
  detail TEXT NOT NULL DEFAULT '{}',
  tripped_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_peer_guard_ledger_scope ON peer_guard_ledger (scope_kind, scope_id, tripped_at);
-- +goose Down
DROP TABLE IF EXISTS peer_guard_ledger;
DROP TABLE IF EXISTS board_posts;
DROP TABLE IF EXISTS board_topics;
ALTER TABLE channel_members DROP COLUMN left_at;
ALTER TABLE channel_members DROP COLUMN joined_at;
ALTER TABLE channel_members DROP COLUMN via;
ALTER TABLE channel_members DROP COLUMN filter;
ALTER TABLE channel_members DROP COLUMN notify;
ALTER TABLE channel_members DROP COLUMN mode;
ALTER TABLE channel_members DROP COLUMN member_account_id;
ALTER TABLE channels DROP COLUMN created_at;
ALTER TABLE channels DROP COLUMN archived_at;
ALTER TABLE channels DROP COLUMN guards;
ALTER TABLE channels DROP COLUMN auto_membership;
ALTER TABLE channels DROP COLUMN moderation;
ALTER TABLE channels DROP COLUMN bot_access;
ALTER TABLE channels DROP COLUMN posting;
ALTER TABLE channels DROP COLUMN visibility;
ALTER TABLE channels DROP COLUMN owner_user_id;
ALTER TABLE channels DROP COLUMN description;
ALTER TABLE channels DROP COLUMN slug;
ALTER TABLE channels DROP COLUMN tier;
ALTER TABLE channels DROP COLUMN kind;
