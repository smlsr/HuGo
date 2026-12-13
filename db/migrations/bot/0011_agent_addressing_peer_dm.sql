-- 0011_agent_addressing_peer_dm.sql  Bot SQLite mirror for CR-018 / CAP-BOT-ROOMS (cloud 0026). hugod enforces the
-- inbound peer mode locally (default approve_requests) and keeps held requests, grants and DM participants
-- offline (D-084..D-086). accounts.kind is cloud-only. Foreign keys referencing cloud-only accounts are omitted per D-033.
-- +goose Up
ALTER TABLE bots ADD COLUMN handle TEXT;
ALTER TABLE bots ADD COLUMN peer_card TEXT;
ALTER TABLE bots ADD COLUMN owner_user_id TEXT;
ALTER TABLE bots ADD COLUMN peer_inbound_mode TEXT NOT NULL DEFAULT 'approve_requests';
ALTER TABLE bots ADD COLUMN peer_max_inbound_per_hour INTEGER NOT NULL DEFAULT 30;
ALTER TABLE bots ADD COLUMN peer_policy_version INTEGER NOT NULL DEFAULT 1;
CREATE UNIQUE INDEX IF NOT EXISTS uq_bots_account_handle ON bots (account_id, lower(handle))
  WHERE handle IS NOT NULL AND deleted_at IS NULL;

ALTER TABLE runs ADD COLUMN task_name TEXT;
ALTER TABLE runs ADD COLUMN task_slug TEXT;
ALTER TABLE runs ADD COLUMN peer_hop INTEGER NOT NULL DEFAULT 0;
ALTER TABLE assignments ADD COLUMN task_slug TEXT;
ALTER TABLE assignments ADD COLUMN task_title TEXT;

CREATE TABLE IF NOT EXISTS conversation_participants (
  conversation_id TEXT NOT NULL REFERENCES conversations(id),
  account_id TEXT NOT NULL,
  participant_kind TEXT NOT NULL,
  participant_id TEXT NOT NULL,
  participant_bot_id TEXT,
  participant_account_id TEXT NOT NULL,
  role TEXT NOT NULL,
  pair_key TEXT NOT NULL,
  hop INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'open',
  created_at DATETIME NOT NULL,
  PRIMARY KEY (conversation_id, participant_kind, participant_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_conversation_participants_pair ON conversation_participants (pair_key, role);

CREATE TABLE IF NOT EXISTS peer_requests (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  dm_id TEXT,
  message_id TEXT,
  board_post_id TEXT,
  assignment_id TEXT,
  from_address TEXT NOT NULL,
  from_bot_id TEXT NOT NULL,
  from_task_slug TEXT,
  from_account_id TEXT NOT NULL,
  to_address TEXT NOT NULL,
  to_bot_id TEXT NOT NULL REFERENCES bots(id),
  channel TEXT NOT NULL,
  intent TEXT,
  preview TEXT NOT NULL,
  status TEXT NOT NULL,
  decision TEXT,
  request_version INTEGER NOT NULL DEFAULT 1,
  approval_id TEXT,
  decided_by TEXT,
  decided_at DATETIME,
  created_at DATETIME NOT NULL,
  expires_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_peer_requests_pending
  ON peer_requests (to_bot_id, from_bot_id, COALESCE(from_task_slug, '')) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS idx_peer_requests_target ON peer_requests (to_bot_id, status);

CREATE TABLE IF NOT EXISTS peer_grants (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  target_bot_id TEXT NOT NULL REFERENCES bots(id),
  peer_kind TEXT NOT NULL,
  peer_id TEXT NOT NULL,
  peer_address TEXT NOT NULL,
  peer_account_id TEXT NOT NULL,
  status TEXT NOT NULL,
  scope TEXT NOT NULL,
  dm_id TEXT,
  decided_by TEXT NOT NULL,
  decided_at DATETIME NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_peer_grants_live
  ON peer_grants (target_bot_id, peer_kind, peer_id, COALESCE(dm_id, '')) WHERE status <> 'revoked';
CREATE INDEX IF NOT EXISTS idx_peer_grants_target ON peer_grants (target_bot_id, peer_kind, peer_id, status);
-- +goose Down
DROP INDEX IF EXISTS uq_peer_grants_live;
DROP TABLE IF EXISTS peer_grants;
DROP INDEX IF EXISTS uq_peer_requests_pending;
DROP TABLE IF EXISTS peer_requests;
DROP TABLE IF EXISTS conversation_participants;
ALTER TABLE assignments DROP COLUMN task_title;
ALTER TABLE assignments DROP COLUMN task_slug;
ALTER TABLE runs DROP COLUMN peer_hop;
ALTER TABLE runs DROP COLUMN task_slug;
ALTER TABLE runs DROP COLUMN task_name;
DROP INDEX IF EXISTS uq_bots_account_handle;
ALTER TABLE bots DROP COLUMN peer_policy_version;
ALTER TABLE bots DROP COLUMN peer_max_inbound_per_hour;
ALTER TABLE bots DROP COLUMN peer_inbound_mode;
ALTER TABLE bots DROP COLUMN owner_user_id;
ALTER TABLE bots DROP COLUMN peer_card;
ALTER TABLE bots DROP COLUMN handle;
