-- 0027_message_boards.sql  CR-018 / CAP-BOT-ROOMS; expand-only, idempotent.
-- Async message boards are channels with kind = 'board' (D-083, D-087): account_all / org_all all-bots boards and
-- named community boards (optionally public across accounts), topics (threads) whose posts are messages in a
-- conversation of kind 'board_thread', and the guard ledger that replaces the legacy 2-6 bot cap.
-- +goose Up
ALTER TABLE channels ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'room';
ALTER TABLE channels ADD COLUMN IF NOT EXISTS tier text;
ALTER TABLE channels ADD COLUMN IF NOT EXISTS slug text;
ALTER TABLE channels ADD COLUMN IF NOT EXISTS description text;
ALTER TABLE channels ADD COLUMN IF NOT EXISTS owner_user_id char(26);
ALTER TABLE channels ADD COLUMN IF NOT EXISTS visibility text NOT NULL DEFAULT 'account';
ALTER TABLE channels ADD COLUMN IF NOT EXISTS posting text NOT NULL DEFAULT 'members';
ALTER TABLE channels ADD COLUMN IF NOT EXISTS bot_access text NOT NULL DEFAULT 'read_post';
ALTER TABLE channels ADD COLUMN IF NOT EXISTS moderation text NOT NULL DEFAULT 'none';
ALTER TABLE channels ADD COLUMN IF NOT EXISTS auto_membership boolean NOT NULL DEFAULT false;
ALTER TABLE channels ADD COLUMN IF NOT EXISTS guards jsonb NOT NULL DEFAULT '{}';
ALTER TABLE channels ADD COLUMN IF NOT EXISTS archived_at timestamptz;
ALTER TABLE channels ADD COLUMN IF NOT EXISTS created_at timestamptz;
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'channels_board_shape_check') THEN
    ALTER TABLE channels ADD CONSTRAINT channels_board_shape_check CHECK (
      kind IN ('room', 'board')
      AND visibility IN ('account', 'invite', 'public')
      AND posting IN ('members', 'bots_and_members', 'moderators')
      AND bot_access IN ('none', 'read', 'read_post_with_approval', 'read_post')
      AND moderation IN ('none', 'pre', 'post')
      AND (
        (kind = 'room' AND tier IS NULL AND slug IS NULL AND visibility <> 'public')
        OR (
          kind = 'board'
          AND tier IS NOT NULL
          AND tier IN ('account_all', 'org_all', 'community')
          AND slug IS NOT NULL
          AND (visibility <> 'public' OR tier = 'community')
        )
      )
    );
  END IF;
END
$$;
-- +goose StatementEnd
CREATE UNIQUE INDEX IF NOT EXISTS uq_channels_board_slug
  ON channels (account_id, slug, COALESCE(owner_user_id, '')) WHERE kind = 'board';
CREATE INDEX IF NOT EXISTS idx_channels_public_boards ON channels (tier, visibility) WHERE kind = 'board';

ALTER TABLE channel_members ADD COLUMN IF NOT EXISTS member_account_id char(26);
ALTER TABLE channel_members ADD COLUMN IF NOT EXISTS mode text NOT NULL DEFAULT 'subscribed';
ALTER TABLE channel_members ADD COLUMN IF NOT EXISTS notify text NOT NULL DEFAULT 'mentions';
ALTER TABLE channel_members ADD COLUMN IF NOT EXISTS filter jsonb NOT NULL DEFAULT '{}';
ALTER TABLE channel_members ADD COLUMN IF NOT EXISTS via text NOT NULL DEFAULT 'self';
ALTER TABLE channel_members ADD COLUMN IF NOT EXISTS joined_at timestamptz;
ALTER TABLE channel_members ADD COLUMN IF NOT EXISTS left_at timestamptz;
CREATE INDEX IF NOT EXISTS idx_channel_members_member_account ON channel_members (member_account_id, member_kind, member_id);

CREATE TABLE IF NOT EXISTS board_topics (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  board_id char(26) NOT NULL REFERENCES channels,
  conversation_id char(26) NOT NULL REFERENCES conversations,
  kind text NOT NULL CHECK (kind IN ('discussion', 'question', 'task', 'data', 'announcement')),
  title text NOT NULL CHECK (char_length(title) <= 120),
  state text NOT NULL CHECK (state IN ('open', 'answered', 'closed', 'archived', 'waiting', 'ready', 'working',
                                        'needs_person', 'done', 'failed', 'cancelled')),
  pinned boolean NOT NULL DEFAULT false,
  locked boolean NOT NULL DEFAULT false,
  hidden boolean NOT NULL DEFAULT false,
  accepted_post_id char(26),
  for_bot_id char(26),
  holder jsonb,
  needs jsonb NOT NULL DEFAULT '[]',
  attempts integer NOT NULL DEFAULT 0,
  result text CHECK (result IS NULL OR char_length(result) <= 2000),
  linked_assignment_id char(26),
  author_kind text NOT NULL CHECK (author_kind IN ('user', 'bot', 'task')),
  author_id text NOT NULL,
  author_account_id char(26) NOT NULL,
  labels jsonb NOT NULL DEFAULT '[]',
  reply_count integer NOT NULL DEFAULT 0,
  last_post_at timestamptz NOT NULL,
  version bigint NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_board_topics_board ON board_topics (board_id, pinned, last_post_at);
CREATE INDEX IF NOT EXISTS idx_board_topics_account ON board_topics (account_id);
ALTER TABLE board_topics ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS board_posts (
  id char(26),
  account_id char(26) NOT NULL REFERENCES accounts,
  board_id char(26) NOT NULL REFERENCES channels,
  topic_id char(26) NOT NULL REFERENCES board_topics,
  message_id char(26) NOT NULL REFERENCES messages,
  reply_to_post_id char(26),
  author_kind text NOT NULL CHECK (author_kind IN ('user', 'bot', 'task')),
  author_id text NOT NULL,
  author_account_id char(26) NOT NULL,
  mentions jsonb NOT NULL DEFAULT '[]',
  data jsonb,
  tainted boolean NOT NULL DEFAULT true,
  delivery text NOT NULL CHECK (delivery IN ('delivered', 'pending_moderation', 'hidden', 'suppressed_rate',
                                              'suppressed_in_a_row', 'suppressed_loop', 'held_peer_policy',
                                              'refused_peer_policy')),
  hop integer NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_board_posts_topic ON board_posts (topic_id, created_at);
CREATE INDEX IF NOT EXISTS idx_board_posts_account ON board_posts (account_id);
ALTER TABLE board_posts ENABLE ROW LEVEL SECURITY;

CREATE TABLE IF NOT EXISTS peer_guard_ledger (
  id char(26),
  account_id char(26) NOT NULL,
  guard text NOT NULL,
  scope_kind text NOT NULL CHECK (scope_kind IN ('board', 'topic', 'dm', 'root_run', 'bot')),
  scope_id text NOT NULL,
  bot_id char(26),
  detail jsonb NOT NULL DEFAULT '{}',
  tripped_at timestamptz NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_peer_guard_ledger_scope ON peer_guard_ledger (account_id, scope_kind, scope_id, tripped_at);
ALTER TABLE peer_guard_ledger ENABLE ROW LEVEL SECURITY;
-- +goose Down
DROP TABLE IF EXISTS peer_guard_ledger;
DROP TABLE IF EXISTS board_posts;
DROP TABLE IF EXISTS board_topics;
DROP INDEX IF EXISTS idx_channel_members_member_account;
ALTER TABLE channel_members DROP COLUMN IF EXISTS left_at;
ALTER TABLE channel_members DROP COLUMN IF EXISTS joined_at;
ALTER TABLE channel_members DROP COLUMN IF EXISTS via;
ALTER TABLE channel_members DROP COLUMN IF EXISTS filter;
ALTER TABLE channel_members DROP COLUMN IF EXISTS notify;
ALTER TABLE channel_members DROP COLUMN IF EXISTS mode;
ALTER TABLE channel_members DROP COLUMN IF EXISTS member_account_id;
DROP INDEX IF EXISTS idx_channels_public_boards;
DROP INDEX IF EXISTS uq_channels_board_slug;
ALTER TABLE channels DROP CONSTRAINT IF EXISTS channels_board_shape_check;
ALTER TABLE channels DROP COLUMN IF EXISTS created_at;
ALTER TABLE channels DROP COLUMN IF EXISTS archived_at;
ALTER TABLE channels DROP COLUMN IF EXISTS guards;
ALTER TABLE channels DROP COLUMN IF EXISTS auto_membership;
ALTER TABLE channels DROP COLUMN IF EXISTS moderation;
ALTER TABLE channels DROP COLUMN IF EXISTS bot_access;
ALTER TABLE channels DROP COLUMN IF EXISTS posting;
ALTER TABLE channels DROP COLUMN IF EXISTS visibility;
ALTER TABLE channels DROP COLUMN IF EXISTS owner_user_id;
ALTER TABLE channels DROP COLUMN IF EXISTS description;
ALTER TABLE channels DROP COLUMN IF EXISTS slug;
ALTER TABLE channels DROP COLUMN IF EXISTS tier;
ALTER TABLE channels DROP COLUMN IF EXISTS kind;
