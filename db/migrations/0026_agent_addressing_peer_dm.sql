-- 0026_agent_addressing_peer_dm.sql  CR-018 / CAP-BOT-ROOMS; expand-only, idempotent.
-- Account kind (D-089), bot handles / peer cards / owners (D-084), named tasks, the per-bot inbound peer mode
-- (default approve_requests) with held peer requests and standing grants (D-086), and direct_message
-- conversation participants (D-085).
-- +goose Up
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'personal';
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'accounts_kind_check') THEN
    ALTER TABLE accounts ADD CONSTRAINT accounts_kind_check CHECK (kind IN ('personal', 'org'));
  END IF;
END
$$;
-- +goose StatementEnd
UPDATE accounts SET kind = 'org'
 WHERE kind = 'personal' AND (SELECT count(*) FROM memberships m WHERE m.account_id = accounts.id) > 1;

ALTER TABLE bots ADD COLUMN IF NOT EXISTS handle text;
ALTER TABLE bots ADD COLUMN IF NOT EXISTS peer_card text;
ALTER TABLE bots ADD COLUMN IF NOT EXISTS owner_user_id char(26);
ALTER TABLE bots ADD COLUMN IF NOT EXISTS peer_inbound_mode text NOT NULL DEFAULT 'approve_requests';
ALTER TABLE bots ADD COLUMN IF NOT EXISTS peer_max_inbound_per_hour integer NOT NULL DEFAULT 30;
ALTER TABLE bots ADD COLUMN IF NOT EXISTS peer_policy_version bigint NOT NULL DEFAULT 1;
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'bots_peer_inbound_mode_check') THEN
    ALTER TABLE bots ADD CONSTRAINT bots_peer_inbound_mode_check
      CHECK (peer_inbound_mode IN ('allow_all', 'approve_requests', 'deny_all'));
  END IF;
END
$$;
-- +goose StatementEnd
CREATE UNIQUE INDEX IF NOT EXISTS uq_bots_account_handle ON bots (account_id, lower(handle))
  WHERE handle IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_bots_owner ON bots (account_id, owner_user_id);

ALTER TABLE runs ADD COLUMN IF NOT EXISTS task_name text;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS task_slug text;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS peer_hop integer NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_runs_bot_task_slug ON runs (bot_id, task_slug) WHERE task_slug IS NOT NULL;
ALTER TABLE assignments ADD COLUMN IF NOT EXISTS task_slug text;
ALTER TABLE assignments ADD COLUMN IF NOT EXISTS task_title text;

CREATE TABLE IF NOT EXISTS conversation_participants (
  conversation_id char(26) NOT NULL REFERENCES conversations,
  account_id char(26) NOT NULL,
  participant_kind text NOT NULL CHECK (participant_kind IN ('bot', 'task', 'user')),
  participant_id text NOT NULL,
  participant_bot_id char(26),
  participant_account_id char(26) NOT NULL,
  role text NOT NULL CHECK (role IN ('initiator', 'recipient')),
  pair_key text NOT NULL,
  hop integer NOT NULL DEFAULT 0,
  status text NOT NULL DEFAULT 'open' CHECK (status IN ('pending', 'open', 'paused', 'closed', 'refused')),
  created_at timestamptz NOT NULL,
  PRIMARY KEY (conversation_id, participant_kind, participant_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_conversation_participants_pair
  ON conversation_participants (pair_key, role);
CREATE INDEX IF NOT EXISTS idx_conversation_participants_account ON conversation_participants (account_id);
CREATE INDEX IF NOT EXISTS idx_conversation_participants_bot ON conversation_participants (participant_bot_id);
ALTER TABLE conversation_participants ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS peer_requests (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  dm_id char(26),
  message_id char(26),
  board_post_id char(26),
  assignment_id char(26),
  from_address text NOT NULL,
  from_bot_id char(26) NOT NULL,
  from_task_slug text,
  from_account_id char(26) NOT NULL,
  to_address text NOT NULL,
  to_bot_id char(26) NOT NULL REFERENCES bots,
  channel text NOT NULL CHECK (channel IN ('direct_message', 'board_mention', 'delegate', 'message_bot', 'board_join')),
  intent text,
  preview text NOT NULL,
  status text NOT NULL CHECK (status IN ('pending', 'approved', 'denied', 'blocked', 'expired')),
  decision text CHECK (decision IN ('allow_once', 'always_allow', 'deny', 'block')),
  request_version integer NOT NULL DEFAULT 1,
  approval_id char(26),
  decided_by char(26),
  decided_at timestamptz,
  created_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_peer_requests_pending
  ON peer_requests (to_bot_id, from_bot_id, COALESCE(from_task_slug, '')) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS idx_peer_requests_account ON peer_requests (account_id, status);
ALTER TABLE peer_requests ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS peer_grants (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  target_bot_id char(26) NOT NULL REFERENCES bots,
  peer_kind text NOT NULL CHECK (peer_kind IN ('bot', 'task')),
  peer_id text NOT NULL,
  peer_address text NOT NULL,
  peer_account_id char(26) NOT NULL,
  status text NOT NULL CHECK (status IN ('approved', 'blocked', 'revoked')),
  scope text NOT NULL CHECK (scope IN ('always', 'conversation')),
  dm_id char(26),
  decided_by char(26) NOT NULL,
  decided_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_peer_grants_live
  ON peer_grants (target_bot_id, peer_kind, peer_id, COALESCE(dm_id, '')) WHERE status <> 'revoked';
CREATE INDEX IF NOT EXISTS idx_peer_grants_account ON peer_grants (account_id);
ALTER TABLE peer_grants ENABLE ROW LEVEL SECURITY;
-- +goose Down
DROP TABLE IF EXISTS peer_grants;
DROP TABLE IF EXISTS peer_requests;
DROP TABLE IF EXISTS conversation_participants;
ALTER TABLE assignments DROP COLUMN IF EXISTS task_title;
ALTER TABLE assignments DROP COLUMN IF EXISTS task_slug;
DROP INDEX IF EXISTS idx_runs_bot_task_slug;
ALTER TABLE runs DROP COLUMN IF EXISTS peer_hop;
ALTER TABLE runs DROP COLUMN IF EXISTS task_slug;
ALTER TABLE runs DROP COLUMN IF EXISTS task_name;
DROP INDEX IF EXISTS idx_bots_owner;
DROP INDEX IF EXISTS uq_bots_account_handle;
ALTER TABLE bots DROP CONSTRAINT IF EXISTS bots_peer_inbound_mode_check;
ALTER TABLE bots DROP COLUMN IF EXISTS peer_policy_version;
ALTER TABLE bots DROP COLUMN IF EXISTS peer_max_inbound_per_hour;
ALTER TABLE bots DROP COLUMN IF EXISTS peer_inbound_mode;
ALTER TABLE bots DROP COLUMN IF EXISTS owner_user_id;
ALTER TABLE bots DROP COLUMN IF EXISTS peer_card;
ALTER TABLE bots DROP COLUMN IF EXISTS handle;
ALTER TABLE accounts DROP CONSTRAINT IF EXISTS accounts_kind_check;
ALTER TABLE accounts DROP COLUMN IF EXISTS kind;
