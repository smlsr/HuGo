// Package boards implements dual-dialect (PostgreSQL + SQLite) storage for
// CAP-BOT-ROOMS-04 and CAP-BOT-ROOMS-05 async message boards (`channels.kind = 'board'`),
// members/subscriptions (`channel_members`), topics (`board_topics`), and posts (`board_posts` + `messages`).
package boards

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	peerstore "github.com/hugo-ai/hugo/internal/store/peer"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect identifies the target SQL backend.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

var (
	// ErrSlugTaken indicates another board in the account already uses the slug.
	ErrSlugTaken = fmt.Errorf("%w: board slug already exists in account", ports.ErrConflict)

	// ErrVersionConflict indicates an optimistic concurrency expected_version mismatch.
	ErrVersionConflict = fmt.Errorf("%w: version mismatch", ports.ErrConflict)

	// ErrBoardArchived indicates an archived board rejects mutations (409 Conflict).
	ErrBoardArchived = fmt.Errorf("%w: board is archived", ports.ErrConflict)

	// ErrForbidden indicates a caller lacks permission to modify a board, topic, or membership (403 Forbidden).
	ErrForbidden = errors.New("boards: forbidden")
)

// ListBoardsFilter holds SQL push-down filters for ListBoards.
type ListBoardsFilter struct {
	Tier           string
	Visibility     string
	Query          string
	BotID          string
	SubscribedOnly bool
	Discover       bool
}

// GuardsConfig represents the JSONB `channels.guards` configuration.
type GuardsConfig struct {
	BotWake                   string  `json:"bot_wake,omitempty"`
	MaxBotPostsInARow         int     `json:"max_bot_posts_in_a_row,omitempty"`
	MaxPostsPerBotPerHour     int     `json:"max_posts_per_bot_per_hour,omitempty"`
	MinSecondsBetweenBotPosts int     `json:"min_seconds_between_bot_posts,omitempty"`
	LoopSimilarityThreshold   float32 `json:"loop_similarity_threshold,omitempty"`
	MaxOpenTaskTopics         int     `json:"max_open_task_topics,omitempty"`
}

// DefaultGuards returns the default D-087/D-090 board activity guards (no 2..6 bot cap).
func DefaultGuards() GuardsConfig {
	return GuardsConfig{
		BotWake:                   "mentions_only",
		MaxBotPostsInARow:         10,
		MaxPostsPerBotPerHour:     30,
		MinSecondsBetweenBotPosts: 5,
		LoopSimilarityThreshold:   0.92,
		MaxOpenTaskTopics:         200,
	}
}

// BoardRow mirrors a `channels` row with `kind = 'board'`.
type BoardRow struct {
	ID             string
	AccountID      string
	Name           string
	Slug           string
	Description    string
	Tier           string // "account_all" | "org_all" | "community"
	OwnerUserID    string
	Visibility     string // "account" | "invite" | "public"
	Posting        string // "members" | "bots_and_members" | "moderators"
	BotAccess      string // "none" | "read" | "read_post_with_approval" | "read_post"
	Moderation     string // "none" | "pre" | "post"
	AutoMembership bool
	Guards         GuardsConfig
	MemberCount    int
	BotMemberCount int
	TopicCount     int
	Version        int64
	CreatedAt      time.Time
	ArchivedAt     *time.Time
}

// MemberFilter stores subscription topic_kind and label filters in `channel_members.filter`.
type MemberFilter struct {
	TopicKinds []string `json:"topic_kinds,omitempty"`
	Labels     []string `json:"labels,omitempty"`
}

// MemberRow mirrors `channel_members` for a board.
type MemberRow struct {
	BoardID         string
	AccountID       string
	MemberKind      string // "user" | "bot"
	MemberID        string
	MemberAccountID string
	Address         string
	Mode            string // "subscribed" | "muted"
	Notify          string // "all" | "mentions" | "none"
	Filter          MemberFilter
	Via             string // "auto" | "self" | "invite"
	JoinedAt        time.Time
	LeftAt          *time.Time
}

// TopicHolder identifies who currently holds a working task topic.
type TopicHolder struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Address   string `json:"address,omitempty"`
	ClaimedAt string `json:"claimed_at,omitempty"`
}

// TopicRow mirrors `board_topics`.
type TopicRow struct {
	ID                 string
	AccountID          string
	BoardID            string
	ConversationID     string
	Kind               string // "discussion" | "question" | "task" | "data" | "announcement"
	Title              string
	State              string
	Pinned             bool
	Locked             bool
	Hidden             bool
	AcceptedPostID     string
	ForBotID           string
	Holder             *TopicHolder
	Needs              []string
	Attempts           int
	Result             string
	LinkedAssignmentID string
	AuthorKind         string // "user" | "bot" | "task"
	AuthorID           string
	AuthorAccountID    string
	AuthorAddress      string
	Labels             []string
	ReplyCount         int
	LastPostAt         time.Time
	Version            int64
	CreatedAt          time.Time
}

// PostRow mirrors `board_posts` joined with `messages` body text.
type PostRow struct {
	ID              string
	AccountID       string
	BoardID         string
	TopicID         string
	MessageID       string
	ReplyToPostID   string
	AuthorKind      string // "user" | "bot" | "task"
	AuthorID        string
	AuthorAccountID string
	AuthorAddress   string
	Body            string
	Mentions        []string
	Data            map[string]any
	Tainted         bool
	Delivery        string
	Hop             int
	CreatedAt       time.Time
}

type postBlockEnvelope struct {
	Body          string         `json:"body"`
	AuthorAddress string         `json:"author_address,omitempty"`
	Data          map[string]any `json:"data,omitempty"`
}

// AuditEntry describes one fail-closed moderation/admin audit row.
type AuditEntry struct {
	AccountID string
	Actor     string
	BotID     string
	Action    string
	Kind      string
	Target    string
	Outcome   string
	At        time.Time
}

// Store provides dual-dialect transactional storage for message boards.
type Store struct {
	db       *gorm.DB
	dialect  Dialect
	sqliteMu sync.Mutex
}

// New constructs a boards Store and ensures SQLite board tables/columns exist when using DialectSQLite.
func New(db *gorm.DB, dialect Dialect) (*Store, error) {
	if db == nil {
		return nil, errors.New("boards store: db is required")
	}
	if dialect == "" {
		dialect = DialectSQLite
	}
	s := &Store{db: db, dialect: dialect}
	if dialect == DialectSQLite {
		if err := EnsureSQLiteSchema(db); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// DB exposes the underlying *gorm.DB.
func (s *Store) DB() *gorm.DB { return s.db }

// EnsureSQLiteSchema idempotently adds 0027 board columns and creates board_topics & board_posts on SQLite.
func EnsureSQLiteSchema(db *gorm.DB) error {
	alterStmts := []string{
		`ALTER TABLE channels ADD COLUMN kind TEXT NOT NULL DEFAULT 'room'`,
		`ALTER TABLE channels ADD COLUMN tier TEXT`,
		`ALTER TABLE channels ADD COLUMN slug TEXT`,
		`ALTER TABLE channels ADD COLUMN description TEXT`,
		`ALTER TABLE channels ADD COLUMN owner_user_id TEXT`,
		`ALTER TABLE channels ADD COLUMN visibility TEXT NOT NULL DEFAULT 'account'`,
		`ALTER TABLE channels ADD COLUMN posting TEXT NOT NULL DEFAULT 'members'`,
		`ALTER TABLE channels ADD COLUMN bot_access TEXT NOT NULL DEFAULT 'read_post'`,
		`ALTER TABLE channels ADD COLUMN moderation TEXT NOT NULL DEFAULT 'none'`,
		`ALTER TABLE channels ADD COLUMN auto_membership INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE channels ADD COLUMN guards TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE channels ADD COLUMN archived_at DATETIME`,
		`ALTER TABLE channels ADD COLUMN created_at DATETIME`,
		`ALTER TABLE channel_members ADD COLUMN member_account_id TEXT`,
		`ALTER TABLE channel_members ADD COLUMN mode TEXT NOT NULL DEFAULT 'subscribed'`,
		`ALTER TABLE channel_members ADD COLUMN notify TEXT NOT NULL DEFAULT 'mentions'`,
		`ALTER TABLE channel_members ADD COLUMN filter TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE channel_members ADD COLUMN via TEXT NOT NULL DEFAULT 'self'`,
		`ALTER TABLE channel_members ADD COLUMN joined_at DATETIME`,
		`ALTER TABLE channel_members ADD COLUMN left_at DATETIME`,
	}
	for _, stmt := range alterStmts {
		if err := db.Exec(stmt).Error; err != nil {
			msg := strings.ToLower(err.Error())
			if !strings.Contains(msg, "duplicate column") {
				return err
			}
		}
	}

	createStmts := []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_channels_board_slug
  ON channels (account_id, slug, COALESCE(owner_user_id, '')) WHERE kind = 'board';`,
		`CREATE INDEX IF NOT EXISTS idx_channels_public_boards ON channels (tier, visibility) WHERE kind = 'board';`,
		`CREATE TABLE IF NOT EXISTS board_topics (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  board_id TEXT NOT NULL,
  conversation_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  title TEXT NOT NULL,
  state TEXT NOT NULL,
  pinned INTEGER NOT NULL DEFAULT 0,
  locked INTEGER NOT NULL DEFAULT 0,
  hidden INTEGER NOT NULL DEFAULT 0,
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
  created_at DATETIME NOT NULL
);`,
		`CREATE INDEX IF NOT EXISTS idx_board_topics_board ON board_topics (board_id, pinned, last_post_at);`,
		`CREATE INDEX IF NOT EXISTS idx_board_topics_account ON board_topics (account_id);`,
		`CREATE TABLE IF NOT EXISTS board_posts (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  board_id TEXT NOT NULL,
  topic_id TEXT NOT NULL,
  message_id TEXT NOT NULL,
  reply_to_post_id TEXT,
  author_kind TEXT NOT NULL,
  author_id TEXT NOT NULL,
  author_account_id TEXT NOT NULL,
  mentions TEXT NOT NULL DEFAULT '[]',
  data TEXT,
  tainted INTEGER NOT NULL DEFAULT 1,
  delivery TEXT NOT NULL,
  hop INTEGER NOT NULL DEFAULT 0,
  created_at DATETIME NOT NULL
);`,
		`CREATE INDEX IF NOT EXISTS idx_board_posts_topic ON board_posts (topic_id, created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_board_posts_account ON board_posts (account_id);`,
		`CREATE TABLE IF NOT EXISTS audit_events (
  id char(26) PRIMARY KEY,
  account_id char(26) NOT NULL,
  at datetime NOT NULL,
  actor text NOT NULL,
  bot_id char(26),
  run_id char(26),
  action text NOT NULL,
  kind text,
  target text,
  rule_id text,
  outcome text NOT NULL,
  hash_prev text NOT NULL,
  hash text NOT NULL
);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_events_account ON audit_events (account_id);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_events_at ON audit_events (at);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_events_account_id_id ON audit_events (account_id, id DESC);`,
	}
	for _, stmt := range createStmts {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) withTx(ctx context.Context, accountID string, fn func(tx *gorm.DB) error) error {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return ports.ErrMissingAccount
	}
	if s.dialect == DialectSQLite {
		s.sqliteMu.Lock()
		defer s.sqliteMu.Unlock()
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dialect == DialectPostgres {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return err
			}
		}
		return fn(tx)
	})
}

func (s *Store) hasAccountsTable(tx *gorm.DB) bool {
	if s.dialect != DialectSQLite {
		return true
	}
	var count int64
	if err := tx.Raw(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'accounts'`).Scan(&count).Error; err != nil {
		return false
	}
	return count > 0
}

// GetAccountKind returns the `accounts.kind` ("personal" or "org") for accountID.
func (s *Store) GetAccountKind(ctx context.Context, accountID string) (string, error) {
	var kind string
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		if !s.hasAccountsTable(tx) {
			kind = "org"
			return nil
		}
		var row struct {
			Kind sql.NullString `gorm:"column:kind"`
		}
		if err := tx.Table("accounts").Select("kind").Where("id = ?", strings.TrimSpace(accountID)).Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		kind = strings.TrimSpace(row.Kind.String)
		if kind == "" {
			kind = "personal"
		}
		return nil
	})
	return kind, err
}

// ProvisionAccountBoards idempotently ensures `account_all` (always) and `org_all` (when accounts.kind='org')
// boards exist and auto-enrolls all active bots of accountID (unlimited count; no 2..6 cap).
func (s *Store) ProvisionAccountBoards(ctx context.Context, accountID, ownerUserID string, now time.Time) ([]BoardRow, error) {
	var provisioned []BoardRow
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		var acct struct {
			ID   string         `gorm:"column:id"`
			Name string         `gorm:"column:name"`
			Kind sql.NullString `gorm:"column:kind"`
		}
		if !s.hasAccountsTable(tx) {
			// Local hugod SQLite runs without a cloud `accounts` table; treat as an org
			// workspace so both `account_all` and `org_all` boards provision cleanly
			// without risking an aborted Postgres transaction (SQLSTATE 25P02).
			acct.ID = strings.TrimSpace(accountID)
			acct.Name = strings.TrimSpace(accountID)
			acct.Kind = sql.NullString{String: "org", Valid: true}
		} else if err := tx.Table("accounts").Select("id, name, kind").Where("id = ?", strings.TrimSpace(accountID)).Take(&acct).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		kind := strings.TrimSpace(acct.Kind.String)
		if kind == "" {
			kind = "personal"
		}

		// 1. Always ensure account_all board.
		acctAll, err := s.ensureAutoBoardTx(tx, accountID, "account_all", "all-bots", "All Bots", ownerUserID, now)
		if err != nil {
			return err
		}
		provisioned = append(provisioned, acctAll)

		// 2. For org accounts, also ensure org_all board.
		if kind == "org" {
			orgName := strings.TrimSpace(acct.Name)
			if orgName == "" {
				orgName = "Organization"
			}
			orgAll, err := s.ensureAutoBoardTx(tx, accountID, "org_all", "org-bots", orgName+" Bots", "", now)
			if err != nil {
				return err
			}
			provisioned = append(provisioned, orgAll)
		}
		return nil
	})
	return provisioned, err
}

func (s *Store) ensureAutoBoardTx(tx *gorm.DB, accountID, tier, slug, name, ownerUserID string, now time.Time) (BoardRow, error) {
	accountID = strings.TrimSpace(accountID)
	ownerUserID = strings.TrimSpace(ownerUserID)

	var existing boardScan
	q := tx.Table("channels").
		Select(boardSelectCols).
		Where("account_id = ? AND kind = 'board' AND tier = ? AND slug = ?", accountID, tier, slug)
	if tier == "account_all" && ownerUserID != "" {
		q = q.Where("COALESCE(owner_user_id, '') = ?", ownerUserID)
	}
	err := q.Take(&existing).Error
	var boardID string
	if errors.Is(err, gorm.ErrRecordNotFound) {
		boardID = corestore.NewULID()
		guardsBytes, _ := json.Marshal(DefaultGuards())
		if err := tx.Table("channels").Create(map[string]any{
			"id":              boardID,
			"account_id":      accountID,
			"name":            name,
			"routing":         "board",
			"version":         1,
			"kind":            "board",
			"tier":            tier,
			"slug":            slug,
			"description":     "Auto-provisioned " + tier + " board",
			"owner_user_id":   nullIfEmpty(ownerUserID),
			"visibility":      "account",
			"posting":         "bots_and_members",
			"bot_access":      "read_post",
			"moderation":      "none",
			"auto_membership": true,
			"guards":          string(guardsBytes),
			"created_at":      now.UTC(),
		}).Error; err != nil {
			return BoardRow{}, err
		}
	} else if err != nil {
		return BoardRow{}, err
	} else {
		boardID = strings.TrimSpace(existing.ID)
	}

	// Auto-join all active bots (unlimited count!) idempotently with via='auto'.
	botQ := tx.Table("bots").Select("id").Where("account_id = ? AND deleted_at IS NULL", accountID)
	if tier == "account_all" && ownerUserID != "" {
		botQ = botQ.Where("owner_user_id = ? OR owner_user_id IS NULL OR owner_user_id = ''", ownerUserID)
	}
	var botIDs []string
	if err := botQ.Pluck("id", &botIDs).Error; err != nil {
		return BoardRow{}, err
	}
	for _, bID := range botIDs {
		bID = strings.TrimSpace(bID)
		if bID == "" {
			continue
		}
		if err := ensureMemberTx(tx, boardID, accountID, "bot", bID, accountID, "subscribed", "mentions", "auto", now); err != nil {
			return BoardRow{}, err
		}
	}
	if ownerUserID != "" {
		if err := ensureMemberTx(tx, boardID, accountID, "user", ownerUserID, accountID, "subscribed", "mentions", "auto", now); err != nil {
			return BoardRow{}, err
		}
	}

	return s.loadBoardTx(tx, boardID)
}

func ensureMemberTx(tx *gorm.DB, boardID, boardAccountID, memberKind, memberID, memberAccountID, mode, notify, via string, now time.Time) error {
	var cnt int64
	if err := tx.Table("channel_members").
		Where("channel_id = ? AND member_kind = ? AND member_id = ?", boardID, memberKind, memberID).
		Count(&cnt).Error; err != nil {
		return err
	}
	if cnt > 0 {
		return nil
	}
	return tx.Table("channel_members").Create(map[string]any{
		"channel_id":        boardID,
		"member_kind":       memberKind,
		"member_id":         memberID,
		"account_id":        boardAccountID,
		"member_account_id": memberAccountID,
		"mode":              mode,
		"notify":            notify,
		"filter":            "{}",
		"via":               via,
		"joined_at":         now.UTC(),
	}).Error
}

// CreateBoard creates a new community board and adds initial members.
func (s *Store) CreateBoard(
	ctx context.Context,
	accountID string,
	row BoardRow,
	initialBotIDs, initialUserIDs []string,
	creatorUserID string,
	now time.Time,
) (BoardRow, error) {
	var out BoardRow
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		var dup int64
		if err := tx.Table("channels").
			Where("account_id = ? AND kind = 'board' AND lower(slug) = ?", strings.TrimSpace(accountID), strings.ToLower(strings.TrimSpace(row.Slug))).
			Count(&dup).Error; err != nil {
			return err
		}
		if dup > 0 {
			return ErrSlugTaken
		}
		boardID := strings.TrimSpace(row.ID)
		if boardID == "" {
			boardID = corestore.NewULID()
		}
		guardsBytes, _ := json.Marshal(row.Guards)
		if err := tx.Table("channels").Create(map[string]any{
			"id":              boardID,
			"account_id":      strings.TrimSpace(accountID),
			"name":            row.Name,
			"routing":         "board",
			"version":         1,
			"kind":            "board",
			"tier":            row.Tier,
			"slug":            strings.ToLower(strings.TrimSpace(row.Slug)),
			"description":     nullIfEmpty(row.Description),
			"owner_user_id":   nullIfEmpty(row.OwnerUserID),
			"visibility":      row.Visibility,
			"posting":         row.Posting,
			"bot_access":      row.BotAccess,
			"moderation":      row.Moderation,
			"auto_membership": row.AutoMembership,
			"guards":          string(guardsBytes),
			"created_at":      now.UTC(),
		}).Error; err != nil {
			if isUniqueErr(err) {
				return ErrSlugTaken
			}
			return err
		}

		if strings.TrimSpace(creatorUserID) != "" {
			if err := ensureMemberTx(tx, boardID, accountID, "user", strings.TrimSpace(creatorUserID), accountID, "subscribed", "mentions", "self", now); err != nil {
				return err
			}
		}
		for _, uID := range initialUserIDs {
			if u := strings.TrimSpace(uID); u != "" {
				if err := ensureMemberTx(tx, boardID, accountID, "user", u, accountID, "subscribed", "mentions", "invite", now); err != nil {
					return err
				}
			}
		}
		for _, bID := range initialBotIDs {
			if b := strings.TrimSpace(bID); b != "" {
				if err := ensureMemberTx(tx, boardID, accountID, "bot", b, accountID, "subscribed", "mentions", "invite", now); err != nil {
					return err
				}
			}
		}

		var err error
		out, err = s.loadBoardTx(tx, boardID)
		return err
	})
	return out, err
}

// GetBoard fetches a board by ID enforcing visibility rules:
// - same-account account/public boards: visible
// - invite boards: visible only if callerUserID is an active member (or same-account admin)
// - cross-account boards: visible ONLY when tier='community' AND visibility='public' AND archived_at IS NULL AND communityEnabled
// Otherwise returns ports.ErrNotFound (404, zero existence leak).
func (s *Store) GetBoard(ctx context.Context, callerAccountID, callerUserID, boardID string, callerIsAdmin, communityEnabled bool) (BoardRow, error) {
	return s.GetBoardForCaller(ctx, callerAccountID, callerUserID, "", boardID, callerIsAdmin, communityEnabled)
}

// GetBoardForBot fetches a board visible to a specific bot in callerAccountID (never bypasses invite checks).
func (s *Store) GetBoardForBot(ctx context.Context, callerAccountID, callerBotID, boardID string, communityEnabled bool) (BoardRow, error) {
	return s.GetBoardForCaller(ctx, callerAccountID, "", callerBotID, boardID, false, communityEnabled)
}

// GetBoardForCaller fetches a board visible to either callerUserID or callerBotID in callerAccountID.
func (s *Store) GetBoardForCaller(ctx context.Context, callerAccountID, callerUserID, callerBotID, boardID string, callerIsAdmin, communityEnabled bool) (BoardRow, error) {
	var out BoardRow
	err := s.withTx(ctx, callerAccountID, func(tx *gorm.DB) error {
		b, err := s.loadBoardTx(tx, boardID)
		if err != nil {
			return err
		}
		if !s.canSeeBoardTx(tx, b, callerAccountID, callerUserID, callerBotID, callerIsAdmin, communityEnabled) {
			return ports.ErrNotFound
		}
		out = b
		return nil
	})
	return out, err
}

// GetBoardOwned fetches a board that MUST be owned by accountID (cross-tenant -> ports.ErrNotFound).
func (s *Store) GetBoardOwned(ctx context.Context, accountID, boardID string) (BoardRow, error) {
	var out BoardRow
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		b, err := s.loadBoardTx(tx, boardID)
		if err != nil {
			return err
		}
		if b.AccountID != strings.TrimSpace(accountID) {
			return ports.ErrNotFound
		}
		out = b
		return nil
	})
	return out, err
}

// VerifyBotInAccount checks that botID exists, is not deleted, and belongs to accountID (404 otherwise).
func (s *Store) VerifyBotInAccount(ctx context.Context, accountID, botID string) error {
	return s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		var cnt int64
		if err := tx.Table("bots").
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", strings.TrimSpace(accountID), strings.TrimSpace(botID)).
			Count(&cnt).Error; err != nil {
			return err
		}
		if cnt == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
}

// ListBoards lists boards visible to callerAccountID with all filters pushed into SQL before LIMIT.
func (s *Store) ListBoards(
	ctx context.Context,
	callerAccountID, callerUserID string,
	filter ListBoardsFilter,
	callerIsAdmin, communityEnabled bool,
	limit int,
) ([]BoardRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	acct := strings.TrimSpace(callerAccountID)
	uid := strings.TrimSpace(callerUserID)
	botFilter := strings.TrimSpace(filter.BotID)

	var out []BoardRow
	err := s.withTx(ctx, acct, func(tx *gorm.DB) error {
		q := tx.Table("channels").Select(boardSelectCols).Where("kind = 'board'")
		if filter.Discover && communityEnabled {
			q = q.Where("(account_id = ? OR (tier = 'community' AND visibility = 'public' AND archived_at IS NULL))", acct)
		} else {
			q = q.Where("account_id = ?", acct)
		}

		// Push invite visibility rule into SQL before LIMIT so non-members cannot see invite boards.
		if !callerIsAdmin {
			switch {
			case uid != "":
				q = q.Where("(visibility <> 'invite' OR EXISTS (SELECT 1 FROM channel_members cm WHERE cm.channel_id = channels.id AND cm.member_kind = 'user' AND cm.member_id = ? AND cm.left_at IS NULL))", uid)
			case botFilter != "":
				q = q.Where("(visibility <> 'invite' OR EXISTS (SELECT 1 FROM channel_members cm WHERE cm.channel_id = channels.id AND cm.member_kind = 'bot' AND cm.member_id = ? AND COALESCE(cm.member_account_id, cm.account_id) = ? AND cm.left_at IS NULL))", botFilter, acct)
			default:
				q = q.Where("visibility <> 'invite'")
			}
		}

		if t := strings.TrimSpace(filter.Tier); t != "" {
			q = q.Where("tier = ?", t)
		}
		if v := strings.TrimSpace(filter.Visibility); v != "" {
			q = q.Where("visibility = ?", v)
		}
		if search := strings.ToLower(strings.TrimSpace(filter.Query)); search != "" {
			like := "%" + search + "%"
			q = q.Where("(lower(name) LIKE ? OR lower(slug) LIKE ? OR lower(COALESCE(description, '')) LIKE ?)", like, like, like)
		}
		if botFilter != "" {
			q = q.Where("EXISTS (SELECT 1 FROM channel_members cm WHERE cm.channel_id = channels.id AND cm.member_kind = 'bot' AND cm.member_id = ? AND COALESCE(cm.member_account_id, cm.account_id) = ? AND cm.left_at IS NULL)", botFilter, acct)
		}
		if filter.SubscribedOnly {
			switch {
			case uid != "":
				q = q.Where("EXISTS (SELECT 1 FROM channel_members cm WHERE cm.channel_id = channels.id AND cm.member_kind = 'user' AND cm.member_id = ? AND cm.left_at IS NULL AND cm.mode <> 'muted')", uid)
			case botFilter != "":
				q = q.Where("EXISTS (SELECT 1 FROM channel_members cm WHERE cm.channel_id = channels.id AND cm.member_kind = 'bot' AND cm.member_id = ? AND COALESCE(cm.member_account_id, cm.account_id) = ? AND cm.left_at IS NULL AND cm.mode <> 'muted')", botFilter, acct)
			default:
				q = q.Where("1 = 0")
			}
		}

		var rows []boardScan
		if err := q.Order("tier ASC, name ASC, id ASC").Limit(limit).Find(&rows).Error; err != nil {
			return err
		}
		out = make([]BoardRow, 0, len(rows))
		for _, r := range rows {
			b, err := s.enrichBoardTx(tx, r.toRow())
			if err != nil {
				return err
			}
			out = append(out, b)
		}
		return nil
	})
	return out, err
}

// UpdateBoard patches a board with CAS version checking and fail-closed audit row.
func (s *Store) UpdateBoard(
	ctx context.Context,
	accountID, boardID, actor string,
	patch func(cur *BoardRow) error,
	expectedVersion *int64,
	now time.Time,
) (BoardRow, error) {
	var out BoardRow
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		cur, err := s.loadBoardTx(tx, boardID)
		if err != nil {
			return err
		}
		if cur.AccountID != strings.TrimSpace(accountID) {
			return ports.ErrNotFound
		}
		if expectedVersion != nil && cur.Version != *expectedVersion {
			return ErrVersionConflict
		}
		next := cur
		if err := patch(&next); err != nil {
			return err
		}
		guardsBytes, _ := json.Marshal(next.Guards)
		updates := map[string]any{
			"name":        next.Name,
			"description": nullIfEmpty(next.Description),
			"visibility":  next.Visibility,
			"posting":     next.Posting,
			"bot_access":  next.BotAccess,
			"moderation":  next.Moderation,
			"guards":      string(guardsBytes),
			"archived_at": next.ArchivedAt,
			"version":     cur.Version + 1,
		}
		res := tx.Table("channels").
			Where("account_id = ? AND id = ? AND kind = 'board' AND version = ?", strings.TrimSpace(accountID), cur.ID, cur.Version).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrVersionConflict
		}
		if err := appendBoardAuditTx(tx, AuditEntry{
			AccountID: accountID,
			Actor:     actor,
			Action:    "board.update",
			Kind:      "board",
			Target:    cur.ID,
			Outcome:   "updated",
			At:        now,
		}); err != nil {
			return err
		}
		out, err = s.loadBoardTx(tx, cur.ID)
		return err
	})
	return out, err
}

// JoinBoard adds or re-activates a user or bot member on a board (supports cross-account join on
// public community boards). Enforces tenant ownership of memberID, rejects archived boards,
// rejects non-admin joins on invite-only boards, and verifies existing rows belong to callerAccountID.
func (s *Store) JoinBoard(
	ctx context.Context,
	callerAccountID, callerUserID, boardID, memberKind, memberID, mode, notify, via string,
	callerIsAdmin, communityEnabled bool,
	now time.Time,
) (MemberRow, BoardRow, error) {
	acct := strings.TrimSpace(callerAccountID)
	mk := strings.TrimSpace(memberKind)
	mid := strings.TrimSpace(memberID)
	if mk != "user" && mk != "bot" {
		return MemberRow{}, BoardRow{}, fmt.Errorf("%w: member_kind must be user or bot", ports.ErrInvalidInput)
	}
	if mid == "" {
		return MemberRow{}, BoardRow{}, fmt.Errorf("%w: member_id is required", ports.ErrInvalidInput)
	}
	if mode == "" {
		mode = "subscribed"
	}
	if err := validateMemberMode(mode); err != nil {
		return MemberRow{}, BoardRow{}, err
	}
	if notify == "" {
		notify = "mentions"
	}
	if err := validateMemberNotify(notify); err != nil {
		return MemberRow{}, BoardRow{}, err
	}
	if via == "" {
		via = "self"
	}

	var member MemberRow
	var board BoardRow
	err := s.withTx(ctx, acct, func(tx *gorm.DB) error {
		b, err := s.loadBoardTx(tx, boardID)
		if err != nil {
			return err
		}
		adminOfBoard := callerIsAdmin && b.AccountID == acct
		if b.AccountID != acct {
			// Cross-account join allowed ONLY on non-archived public community boards when communityEnabled.
			if !communityEnabled || b.Tier != "community" || b.Visibility != "public" || b.ArchivedAt != nil {
				return ports.ErrNotFound
			}
		} else if b.Visibility == "invite" && !adminOfBoard {
			return ErrForbidden
		}
		if b.ArchivedAt != nil {
			return ErrBoardArchived
		}

		// Verify target member belongs to callerAccountID.
		if err := verifyMemberBelongsToAccountTx(tx, acct, strings.TrimSpace(callerUserID), mk, mid); err != nil {
			return err
		}
		// Non-admins may only join themselves or a bot they own in their own account.
		if !callerIsAdmin {
			if err := verifyCallerCanManageMemberTx(tx, acct, strings.TrimSpace(callerUserID), mk, mid); err != nil {
				return err
			}
		}

		var existing memberScan
		findErr := tx.Table("channel_members").
			Where("channel_id = ? AND member_kind = ? AND member_id = ?", b.ID, mk, mid).
			Take(&existing).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if err := tx.Table("channel_members").Create(map[string]any{
				"channel_id":        b.ID,
				"member_kind":       mk,
				"member_id":         mid,
				"account_id":        b.AccountID,
				"member_account_id": acct,
				"mode":              mode,
				"notify":            notify,
				"filter":            "{}",
				"via":               via,
				"joined_at":         now.UTC(),
				"left_at":           nil,
			}).Error; err != nil {
				return err
			}
		} else if findErr != nil {
			return findErr
		} else {
			exRow := existing.toRow()
			if exRow.MemberAccountID != acct {
				return ports.ErrNotFound
			}
			if err := tx.Table("channel_members").
				Where("channel_id = ? AND member_kind = ? AND member_id = ?", b.ID, mk, mid).
				Updates(map[string]any{
					"mode":    mode,
					"notify":  notify,
					"left_at": nil,
				}).Error; err != nil {
				return err
			}
		}
		board = b
		m, err := s.loadMemberTx(tx, b.ID, mk, mid)
		if err != nil {
			return err
		}
		member = m
		return nil
	})
	return member, board, err
}

// LeaveBoard removes a member from a board, OR mutes them when `via = 'auto'` (D-083).
// Requires same-account board admin, self (user), or owner of the bot.
func (s *Store) LeaveBoard(ctx context.Context, callerAccountID, callerUserID, boardID, memberKind, memberID string, callerIsAdmin bool, now time.Time) (MemberRow, error) {
	acct := strings.TrimSpace(callerAccountID)
	mk := strings.TrimSpace(memberKind)
	mid := strings.TrimSpace(memberID)
	var out MemberRow
	err := s.withTx(ctx, acct, func(tx *gorm.DB) error {
		b, err := s.loadBoardTx(tx, boardID)
		if err != nil {
			return err
		}
		m, err := s.loadMemberTx(tx, b.ID, mk, mid)
		if err != nil {
			return err
		}
		if m.LeftAt != nil {
			return ports.ErrNotFound
		}
		if b.AccountID != acct && m.MemberAccountID != acct {
			return ports.ErrNotFound
		}
		adminOfBoard := callerIsAdmin && b.AccountID == acct
		if !adminOfBoard {
			if m.MemberAccountID != acct {
				return ErrForbidden
			}
			if !callerIsAdmin {
				if err := verifyCallerCanManageMemberTx(tx, acct, strings.TrimSpace(callerUserID), mk, mid); err != nil {
					return err
				}
			}
		}
		if m.Via == "auto" {
			// Auto-enrolled member leaving mutes instead of deleting row.
			if err := tx.Table("channel_members").
				Where("channel_id = ? AND member_kind = ? AND member_id = ? AND left_at IS NULL", b.ID, mk, mid).
				Updates(map[string]any{"mode": "muted", "notify": "none"}).Error; err != nil {
				return err
			}
			m.Mode = "muted"
			m.Notify = "none"
			out = m
			return nil
		}
		if err := tx.Table("channel_members").
			Where("channel_id = ? AND member_kind = ? AND member_id = ? AND left_at IS NULL", b.ID, mk, mid).
			Updates(map[string]any{"left_at": now.UTC(), "mode": "muted"}).Error; err != nil {
			return err
		}
		t := now.UTC()
		m.LeftAt = &t
		m.Mode = "muted"
		out = m
		return nil
	})
	return out, err
}

// PutSubscription updates an active member's mode, notify level, and topic_kinds/labels filter.
// Validates mode/notify enums, requires left_at IS NULL, and requires board admin, self, or owned bot.
func (s *Store) PutSubscription(
	ctx context.Context,
	callerAccountID, callerUserID, boardID, memberKind, memberID, mode, notify string,
	filter MemberFilter,
	callerIsAdmin bool,
) (MemberRow, error) {
	acct := strings.TrimSpace(callerAccountID)
	mk := strings.TrimSpace(memberKind)
	mid := strings.TrimSpace(memberID)
	if err := validateMemberMode(mode); err != nil {
		return MemberRow{}, err
	}
	if notify != "" {
		if err := validateMemberNotify(notify); err != nil {
			return MemberRow{}, err
		}
	}

	var out MemberRow
	err := s.withTx(ctx, acct, func(tx *gorm.DB) error {
		b, err := s.loadBoardTx(tx, boardID)
		if err != nil {
			return err
		}
		m, err := s.loadMemberTx(tx, b.ID, mk, mid)
		if err != nil {
			return err
		}
		if m.LeftAt != nil {
			return ports.ErrNotFound
		}
		if b.AccountID != acct && m.MemberAccountID != acct {
			return ports.ErrNotFound
		}
		adminOfBoard := callerIsAdmin && b.AccountID == acct
		if !adminOfBoard {
			if m.MemberAccountID != acct {
				return ErrForbidden
			}
			if !callerIsAdmin {
				if err := verifyCallerCanManageMemberTx(tx, acct, strings.TrimSpace(callerUserID), mk, mid); err != nil {
					return err
				}
			}
		}
		filterBytes, err := json.Marshal(filter)
		if err != nil {
			return err
		}
		updates := map[string]any{
			"mode":   mode,
			"filter": string(filterBytes),
		}
		if notify != "" {
			updates["notify"] = notify
		}
		res := tx.Table("channel_members").
			Where("channel_id = ? AND member_kind = ? AND member_id = ? AND left_at IS NULL", b.ID, mk, mid).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		out, err = s.loadMemberTx(tx, b.ID, mk, mid)
		return err
	})
	return out, err
}

// ListActiveBotMembers returns active bot members of boardID for internal routing without requiring callerIsAdmin.
func (s *Store) ListActiveBotMembers(ctx context.Context, boardAccountID, boardID string, limit int) ([]MemberRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	var out []MemberRow
	err := s.withTx(ctx, boardAccountID, func(tx *gorm.DB) error {
		var rows []memberScan
		if err := tx.Table("channel_members").
			Where("channel_id = ? AND member_kind = 'bot' AND left_at IS NULL", strings.TrimSpace(boardID)).
			Order("joined_at ASC, member_id ASC").
			Limit(limit).
			Find(&rows).Error; err != nil {
			return err
		}
		out = make([]MemberRow, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.toRow())
		}
		return nil
	})
	return out, err
}

// ListMembers returns active members (left_at IS NULL) of boardID.
func (s *Store) ListMembers(ctx context.Context, callerAccountID, callerUserID, boardID, kindFilter string, callerIsAdmin, communityEnabled bool, limit int) ([]MemberRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var out []MemberRow
	err := s.withTx(ctx, callerAccountID, func(tx *gorm.DB) error {
		b, err := s.loadBoardTx(tx, boardID)
		if err != nil {
			return err
		}
		if !s.canSeeBoardTx(tx, b, callerAccountID, callerUserID, "", callerIsAdmin, communityEnabled) {
			return ports.ErrNotFound
		}
		q := tx.Table("channel_members").
			Where("channel_id = ? AND left_at IS NULL", b.ID)
		if k := strings.TrimSpace(kindFilter); k != "" {
			q = q.Where("member_kind = ?", k)
		}
		var rows []memberScan
		if err := q.Order("joined_at ASC, member_id ASC").Limit(limit).Find(&rows).Error; err != nil {
			return err
		}
		out = make([]MemberRow, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.toRow())
		}
		return nil
	})
	return out, err
}

// IsActiveMember reports whether (memberKind, memberID) is currently an active member of boardID.
func (s *Store) IsActiveMember(ctx context.Context, accountID, boardID, memberKind, memberID string) (bool, error) {
	var ok bool
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		var cnt int64
		if err := tx.Table("channel_members").
			Where("channel_id = ? AND member_kind = ? AND member_id = ? AND left_at IS NULL",
				strings.TrimSpace(boardID), strings.TrimSpace(memberKind), strings.TrimSpace(memberID)).
			Count(&cnt).Error; err != nil {
			return err
		}
		ok = cnt > 0
		return nil
	})
	return ok, err
}

// IsActiveBotMember reports whether botID belonging to botAccountID is an active member of boardID.
func (s *Store) IsActiveBotMember(ctx context.Context, boardAccountID, botAccountID, boardID, botID string) (bool, error) {
	var ok bool
	err := s.withTx(ctx, boardAccountID, func(tx *gorm.DB) error {
		var cnt int64
		if err := tx.Table("channel_members").
			Where("channel_id = ? AND member_kind = 'bot' AND member_id = ? AND COALESCE(member_account_id, account_id) = ? AND left_at IS NULL",
				strings.TrimSpace(boardID), strings.TrimSpace(botID), strings.TrimSpace(botAccountID)).
			Count(&cnt).Error; err != nil {
			return err
		}
		ok = cnt > 0
		return nil
	})
	return ok, err
}

// CreateTopicWithFirstPost atomically inserts a `conversations` (`board_thread`), `board_topics`,
// `messages`, and first `board_posts` row.
func (s *Store) CreateTopicWithFirstPost(
	ctx context.Context,
	boardAccountID string,
	topic TopicRow,
	firstPost PostRow,
) (TopicRow, PostRow, error) {
	var savedTopic TopicRow
	var savedPost PostRow

	err := s.withTx(ctx, boardAccountID, func(tx *gorm.DB) error {
		convID := corestore.NewULID()
		topicID := strings.TrimSpace(topic.ID)
		if topicID == "" {
			topicID = corestore.NewULID()
		}
		msgID := corestore.NewULID()
		postID := strings.TrimSpace(firstPost.ID)
		if postID == "" {
			postID = corestore.NewULID()
		}
		now := topic.CreatedAt.UTC()
		if now.IsZero() {
			now = time.Now().UTC()
		}

		if err := tx.Table("conversations").Create(map[string]any{
			"id":         convID,
			"account_id": strings.TrimSpace(boardAccountID),
			"channel_id": topic.BoardID,
			"kind":       "board_thread",
			"title":      topic.Title,
			"created_at": now,
		}).Error; err != nil {
			return err
		}

		needsBytes, _ := json.Marshal(nonNilSlice(topic.Needs))
		labelsBytes, _ := json.Marshal(nonNilSlice(topic.Labels))
		var holderVal any
		if topic.Holder != nil {
			b, _ := json.Marshal(topic.Holder)
			holderVal = string(b)
		}

		if err := tx.Table("board_topics").Create(map[string]any{
			"id":                   topicID,
			"account_id":           strings.TrimSpace(boardAccountID),
			"board_id":             topic.BoardID,
			"conversation_id":      convID,
			"kind":                 topic.Kind,
			"title":                topic.Title,
			"state":                topic.State,
			"pinned":               topic.Pinned,
			"locked":               topic.Locked,
			"hidden":               topic.Hidden,
			"accepted_post_id":     nullIfEmpty(topic.AcceptedPostID),
			"for_bot_id":           nullIfEmpty(topic.ForBotID),
			"holder":               holderVal,
			"needs":                string(needsBytes),
			"attempts":             topic.Attempts,
			"result":               nullIfEmpty(topic.Result),
			"linked_assignment_id": nullIfEmpty(topic.LinkedAssignmentID),
			"author_kind":          topic.AuthorKind,
			"author_id":            topic.AuthorID,
			"author_account_id":    topic.AuthorAccountID,
			"labels":               string(labelsBytes),
			"reply_count":          1,
			"last_post_at":         now,
			"version":              1,
			"created_at":           now,
		}).Error; err != nil {
			return err
		}

		blockBytes, _ := json.Marshal(postBlockEnvelope{
			Body:          firstPost.Body,
			AuthorAddress: firstPost.AuthorAddress,
			Data:          firstPost.Data,
		})
		role := "user"
		if firstPost.AuthorKind != "user" {
			role = "peer"
		}
		if err := tx.Table("messages").Create(map[string]any{
			"id":              msgID,
			"account_id":      strings.TrimSpace(boardAccountID),
			"conversation_id": convID,
			"role":            role,
			"blocks":          string(blockBytes),
			"created_at":      now,
		}).Error; err != nil {
			return err
		}

		mentionsBytes, _ := json.Marshal(nonNilSlice(firstPost.Mentions))
		var dataVal any
		if len(firstPost.Data) > 0 {
			b, _ := json.Marshal(firstPost.Data)
			dataVal = string(b)
		}
		if err := tx.Table("board_posts").Create(map[string]any{
			"id":                postID,
			"account_id":        strings.TrimSpace(boardAccountID),
			"board_id":          topic.BoardID,
			"topic_id":          topicID,
			"message_id":        msgID,
			"reply_to_post_id":  nullIfEmpty(firstPost.ReplyToPostID),
			"author_kind":       firstPost.AuthorKind,
			"author_id":         firstPost.AuthorID,
			"author_account_id": firstPost.AuthorAccountID,
			"mentions":          string(mentionsBytes),
			"data":              dataVal,
			"tainted":           firstPost.Tainted,
			"delivery":          firstPost.Delivery,
			"hop":               firstPost.Hop,
			"created_at":        now,
		}).Error; err != nil {
			return err
		}

		savedTopic = topic
		savedTopic.ID = topicID
		savedTopic.AccountID = strings.TrimSpace(boardAccountID)
		savedTopic.ConversationID = convID
		savedTopic.ReplyCount = 1
		savedTopic.LastPostAt = now
		savedTopic.Version = 1
		savedTopic.CreatedAt = now

		savedPost = firstPost
		savedPost.ID = postID
		savedPost.AccountID = strings.TrimSpace(boardAccountID)
		savedPost.TopicID = topicID
		savedPost.MessageID = msgID
		savedPost.CreatedAt = now
		return nil
	})
	return savedTopic, savedPost, err
}

// GetTopic fetches a topic belonging to boardID.
func (s *Store) GetTopic(ctx context.Context, callerAccountID, boardID, topicID string) (TopicRow, error) {
	var out TopicRow
	err := s.withTx(ctx, callerAccountID, func(tx *gorm.DB) error {
		t, err := s.loadTopicTx(tx, boardID, topicID)
		if err != nil {
			return err
		}
		out = t
		return nil
	})
	return out, err
}

// ListTopics lists topics in boardID with optional kind/state/label/hidden filters.
func (s *Store) ListTopics(ctx context.Context, callerAccountID, boardID, kindFilter, stateFilter, labelFilter string, includeHidden bool, limit int) ([]TopicRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []TopicRow
	err := s.withTx(ctx, callerAccountID, func(tx *gorm.DB) error {
		q := tx.Table("board_topics").Where("board_id = ?", strings.TrimSpace(boardID))
		if !includeHidden {
			q = q.Where("hidden = ?", false)
		}
		if k := strings.TrimSpace(kindFilter); k != "" {
			q = q.Where("kind = ?", k)
		}
		if st := strings.TrimSpace(stateFilter); st != "" {
			q = q.Where("state = ?", st)
		}
		var rows []topicScan
		if err := q.Order("pinned DESC, last_post_at DESC, id DESC").Limit(limit * 2).Find(&rows).Error; err != nil {
			return err
		}
		out = make([]TopicRow, 0, len(rows))
		lf := strings.ToLower(strings.TrimSpace(labelFilter))
		for _, r := range rows {
			tr := r.toRow()
			if lf != "" && !containsFold(tr.Labels, lf) {
				continue
			}
			out = append(out, tr)
			if len(out) >= limit {
				break
			}
		}
		return nil
	})
	return out, err
}

// CountOpenTaskTopics counts non-terminal task topics on boardID.
func (s *Store) CountOpenTaskTopics(ctx context.Context, accountID, boardID string) (int, error) {
	var cnt int64
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		return tx.Table("board_topics").
			Where("board_id = ? AND kind = 'task' AND state NOT IN ('done', 'failed', 'cancelled', 'archived')", strings.TrimSpace(boardID)).
			Count(&cnt).Error
	})
	return int(cnt), err
}

// ListTopicNeedsGraph returns topicID -> needs slice for all task topics on boardID (used for cycle checking).
func (s *Store) ListTopicNeedsGraph(ctx context.Context, accountID, boardID string) (map[string][]string, error) {
	graph := make(map[string][]string)
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		var rows []struct {
			ID    string `gorm:"column:id"`
			Needs string `gorm:"column:needs"`
		}
		if err := tx.Table("board_topics").
			Select("id, needs").
			Where("board_id = ? AND kind = 'task'", strings.TrimSpace(boardID)).
			Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			var needs []string
			_ = json.Unmarshal([]byte(r.Needs), &needs)
			graph[strings.TrimSpace(r.ID)] = needs
		}
		return nil
	})
	return graph, err
}

// UpdateTopic mutates a topic inside a CAS transaction and optionally writes a fail-closed audit row.
func (s *Store) UpdateTopic(
	ctx context.Context,
	accountID, boardID, topicID string,
	expectedVersion *int64,
	mutate func(cur *TopicRow) error,
	audit *AuditEntry,
) (TopicRow, error) {
	var out TopicRow
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		cur, err := s.loadTopicTx(tx, boardID, topicID)
		if err != nil {
			return err
		}
		if expectedVersion != nil && cur.Version != *expectedVersion {
			return ErrVersionConflict
		}
		next := cur
		if err := mutate(&next); err != nil {
			return err
		}
		needsBytes, _ := json.Marshal(nonNilSlice(next.Needs))
		labelsBytes, _ := json.Marshal(nonNilSlice(next.Labels))
		var holderVal any
		if next.Holder != nil {
			b, _ := json.Marshal(next.Holder)
			holderVal = string(b)
		}
		res := tx.Table("board_topics").
			Where("board_id = ? AND id = ? AND version = ?", cur.BoardID, cur.ID, cur.Version).
			Updates(map[string]any{
				"title":                next.Title,
				"state":                next.State,
				"pinned":               next.Pinned,
				"locked":               next.Locked,
				"hidden":               next.Hidden,
				"accepted_post_id":     nullIfEmpty(next.AcceptedPostID),
				"for_bot_id":           nullIfEmpty(next.ForBotID),
				"holder":               holderVal,
				"needs":                string(needsBytes),
				"attempts":             next.Attempts,
				"result":               nullIfEmpty(next.Result),
				"linked_assignment_id": nullIfEmpty(next.LinkedAssignmentID),
				"labels":               string(labelsBytes),
				"version":              cur.Version + 1,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrVersionConflict
		}
		if audit != nil {
			if err := appendBoardAuditTx(tx, *audit); err != nil {
				return err
			}
		}
		out, err = s.loadTopicTx(tx, cur.BoardID, cur.ID)
		return err
	})
	return out, err
}

// CreatePost inserts a `messages` + `board_posts` row and bumps `board_topics.reply_count` & `last_post_at`.
func (s *Store) CreatePost(ctx context.Context, boardAccountID, conversationID string, post PostRow) (PostRow, error) {
	var saved PostRow
	err := s.withTx(ctx, boardAccountID, func(tx *gorm.DB) error {
		msgID := corestore.NewULID()
		postID := strings.TrimSpace(post.ID)
		if postID == "" {
			postID = corestore.NewULID()
		}
		now := post.CreatedAt.UTC()
		if now.IsZero() {
			now = time.Now().UTC()
		}
		blockBytes, _ := json.Marshal(postBlockEnvelope{
			Body:          post.Body,
			AuthorAddress: post.AuthorAddress,
			Data:          post.Data,
		})
		role := "user"
		if post.AuthorKind != "user" {
			role = "peer"
		}
		if err := tx.Table("messages").Create(map[string]any{
			"id":              msgID,
			"account_id":      strings.TrimSpace(boardAccountID),
			"conversation_id": strings.TrimSpace(conversationID),
			"role":            role,
			"blocks":          string(blockBytes),
			"created_at":      now,
		}).Error; err != nil {
			return err
		}

		mentionsBytes, _ := json.Marshal(nonNilSlice(post.Mentions))
		var dataVal any
		if len(post.Data) > 0 {
			b, _ := json.Marshal(post.Data)
			dataVal = string(b)
		}
		if err := tx.Table("board_posts").Create(map[string]any{
			"id":                postID,
			"account_id":        strings.TrimSpace(boardAccountID),
			"board_id":          post.BoardID,
			"topic_id":          post.TopicID,
			"message_id":        msgID,
			"reply_to_post_id":  nullIfEmpty(post.ReplyToPostID),
			"author_kind":       post.AuthorKind,
			"author_id":         post.AuthorID,
			"author_account_id": post.AuthorAccountID,
			"mentions":          string(mentionsBytes),
			"data":              dataVal,
			"tainted":           post.Tainted,
			"delivery":          post.Delivery,
			"hop":               post.Hop,
			"created_at":        now,
		}).Error; err != nil {
			return err
		}

		if err := tx.Table("board_topics").
			Where("board_id = ? AND id = ?", post.BoardID, post.TopicID).
			Updates(map[string]any{
				"reply_count":  gorm.Expr("reply_count + 1"),
				"last_post_at": now,
			}).Error; err != nil {
			return err
		}

		saved = post
		saved.ID = postID
		saved.AccountID = strings.TrimSpace(boardAccountID)
		saved.MessageID = msgID
		saved.CreatedAt = now
		return nil
	})
	return saved, err
}

// GetPost loads a post with its body from `messages`.
func (s *Store) GetPost(ctx context.Context, accountID, boardID, postID string) (PostRow, error) {
	var out PostRow
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		p, err := s.loadPostTx(tx, boardID, postID)
		if err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

// GetPostContextByID reloads a post along with its board and topic by postID (used when an approved
// board_mention peer request triggers a deferred wake).
func (s *Store) GetPostContextByID(ctx context.Context, postID string) (BoardRow, TopicRow, PostRow, error) {
	var scan postScan
	if err := s.db.WithContext(ctx).Table("board_posts").
		Where("id = ?", strings.TrimSpace(postID)).
		Take(&scan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return BoardRow{}, TopicRow{}, PostRow{}, ports.ErrNotFound
		}
		return BoardRow{}, TopicRow{}, PostRow{}, err
	}
	boardAcct := strings.TrimSpace(scan.AccountID)
	var board BoardRow
	var topic TopicRow
	var post PostRow
	err := s.withTx(ctx, boardAcct, func(tx *gorm.DB) error {
		p, err := s.hydratePostBodyTx(tx, scan.toRow())
		if err != nil {
			return err
		}
		b, err := s.loadBoardTx(tx, p.BoardID)
		if err != nil {
			return err
		}
		t, err := s.loadTopicTx(tx, p.BoardID, p.TopicID)
		if err != nil {
			return err
		}
		board = b
		topic = t
		post = p
		return nil
	})
	return board, topic, post, err
}

// ListPosts lists posts in a topic ordered chronologically.
func (s *Store) ListPosts(ctx context.Context, accountID, boardID, topicID string, includeHidden bool, limit int) ([]PostRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []PostRow
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		q := tx.Table("board_posts").Where("board_id = ? AND topic_id = ?", strings.TrimSpace(boardID), strings.TrimSpace(topicID))
		if !includeHidden {
			q = q.Where("delivery <> 'hidden'")
		}
		var rows []postScan
		if err := q.Order("created_at ASC, id ASC").Limit(limit).Find(&rows).Error; err != nil {
			return err
		}
		out = make([]PostRow, 0, len(rows))
		for _, r := range rows {
			p, err := s.hydratePostBodyTx(tx, r.toRow())
			if err != nil {
				return err
			}
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

// ListRecentPosts fetches the newest `limit` posts (`ORDER BY created_at DESC, id DESC LIMIT limit`)
// and returns them in ascending chronological order (oldest-of-window -> newest).
func (s *Store) ListRecentPosts(ctx context.Context, accountID, boardID, topicID string, includeHidden bool, limit int) ([]PostRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	var out []PostRow
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		q := tx.Table("board_posts").Where("board_id = ? AND topic_id = ?", strings.TrimSpace(boardID), strings.TrimSpace(topicID))
		if !includeHidden {
			q = q.Where("delivery <> 'hidden'")
		}
		var rows []postScan
		if err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
			return err
		}
		out = make([]PostRow, len(rows))
		for i := range rows {
			p, err := s.hydratePostBodyTx(tx, rows[i].toRow())
			if err != nil {
				return err
			}
			out[len(rows)-1-i] = p
		}
		return nil
	})
	return out, err
}

// ModeratePostDelivery atomically applies a conditional delivery transition (`hide`/`unhide`/`approve`)
// with a fail-closed canonical audit event inside one transaction. Returns ports.ErrConflict (409)
// when the post is not in a valid source state (0 rows affected).
func (s *Store) ModeratePostDelivery(ctx context.Context, accountID, boardID, postID, action string, audit *AuditEntry) (PostRow, bool, error) {
	var out PostRow
	var transitionedFromPending bool
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		p, err := s.loadPostTx(tx, boardID, postID)
		if err != nil {
			return err
		}
		var res *gorm.DB
		var nextDelivery string
		switch strings.TrimSpace(action) {
		case "hide":
			nextDelivery = "hidden"
			res = tx.Table("board_posts").
				Where("board_id = ? AND id = ? AND delivery <> 'hidden'", p.BoardID, p.ID).
				Update("delivery", nextDelivery)
		case "unhide":
			nextDelivery = "delivered"
			res = tx.Table("board_posts").
				Where("board_id = ? AND id = ? AND delivery = 'hidden'", p.BoardID, p.ID).
				Update("delivery", nextDelivery)
		case "approve":
			nextDelivery = "delivered"
			res = tx.Table("board_posts").
				Where("board_id = ? AND id = ? AND delivery = 'pending_moderation'", p.BoardID, p.ID).
				Update("delivery", nextDelivery)
			transitionedFromPending = true
		default:
			return fmt.Errorf("%w: unknown post moderation action %q", ports.ErrInvalidInput, action)
		}
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			transitionedFromPending = false
			return fmt.Errorf("%w: post %s cannot accept moderation action %q from state %q", ports.ErrConflict, p.ID, action, p.Delivery)
		}
		if audit != nil {
			if err := appendBoardAuditTx(tx, *audit); err != nil {
				return err
			}
		}
		p.Delivery = nextDelivery
		out = p
		return nil
	})
	return out, transitionedFromPending, err
}

// UpdatePostDelivery updates a post's delivery column with a fail-closed canonical audit row.
func (s *Store) UpdatePostDelivery(ctx context.Context, accountID, boardID, postID, newDelivery string, audit *AuditEntry) (PostRow, error) {
	var out PostRow
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		p, err := s.loadPostTx(tx, boardID, postID)
		if err != nil {
			return err
		}
		if err := tx.Table("board_posts").
			Where("board_id = ? AND id = ?", p.BoardID, p.ID).
			Update("delivery", newDelivery).Error; err != nil {
			return err
		}
		if audit != nil {
			if err := appendBoardAuditTx(tx, *audit); err != nil {
				return err
			}
		}
		p.Delivery = newDelivery
		out = p
		return nil
	})
	return out, err
}

// CountConsecutiveBotPosts counts how many trailing delivered posts in topicID were authored by bots without an intervening person post.
func (s *Store) CountConsecutiveBotPosts(ctx context.Context, accountID, boardID, topicID string) (int, error) {
	var streak int
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		var rows []struct {
			AuthorKind string `gorm:"column:author_kind"`
		}
		if err := tx.Table("board_posts").
			Select("author_kind").
			Where("board_id = ? AND topic_id = ? AND delivery = 'delivered'", strings.TrimSpace(boardID), strings.TrimSpace(topicID)).
			Order("created_at DESC, id DESC").
			Limit(50).
			Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			if r.AuthorKind == "user" {
				break
			}
			streak++
		}
		return nil
	})
	return streak, err
}

// CountBotPostsSince counts posts by botID on boardID since cutoff.
func (s *Store) CountBotPostsSince(ctx context.Context, accountID, boardID, botID string, since time.Time) (int, error) {
	var cnt int64
	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		return tx.Table("board_posts").
			Where("board_id = ? AND author_kind IN ('bot', 'task') AND author_id = ? AND created_at >= ?",
				strings.TrimSpace(boardID), strings.TrimSpace(botID), since.UTC()).
			Count(&cnt).Error
	})
	return int(cnt), err
}

// appendBoardAuditTx appends a canonical hash-chained audit row via peerstore.AppendAuditEventTx.
func appendBoardAuditTx(tx *gorm.DB, row AuditEntry) error {
	_, err := peerstore.AppendAuditEventTx(tx, approvals.AuditEvent{
		AccountID: strings.TrimSpace(row.AccountID),
		At:        row.At,
		Actor:     row.Actor,
		BotID:     peerstore.OptionalStringPtr(row.BotID),
		Action:    row.Action,
		Kind:      peerstore.OptionalStringPtr(row.Kind),
		Target:    peerstore.OptionalStringPtr(row.Target),
		Outcome:   row.Outcome,
	})
	return err
}

const boardSelectCols = `id, account_id, name, slug, description, tier, owner_user_id, visibility, posting, bot_access, moderation, auto_membership, guards, version, created_at, archived_at`

type boardScan struct {
	ID             string         `gorm:"column:id"`
	AccountID      string         `gorm:"column:account_id"`
	Name           string         `gorm:"column:name"`
	Slug           sql.NullString `gorm:"column:slug"`
	Description    sql.NullString `gorm:"column:description"`
	Tier           sql.NullString `gorm:"column:tier"`
	OwnerUserID    sql.NullString `gorm:"column:owner_user_id"`
	Visibility     sql.NullString `gorm:"column:visibility"`
	Posting        sql.NullString `gorm:"column:posting"`
	BotAccess      sql.NullString `gorm:"column:bot_access"`
	Moderation     sql.NullString `gorm:"column:moderation"`
	AutoMembership bool           `gorm:"column:auto_membership"`
	Guards         sql.NullString `gorm:"column:guards"`
	Version        int64          `gorm:"column:version"`
	CreatedAt      sql.NullTime   `gorm:"column:created_at"`
	ArchivedAt     sql.NullTime   `gorm:"column:archived_at"`
}

func (b boardScan) toRow() BoardRow {
	g := DefaultGuards()
	if strings.TrimSpace(b.Guards.String) != "" && b.Guards.String != "{}" {
		_ = json.Unmarshal([]byte(b.Guards.String), &g)
	}
	var arch *time.Time
	if b.ArchivedAt.Valid {
		t := b.ArchivedAt.Time.UTC()
		arch = &t
	}
	cre := time.Now().UTC()
	if b.CreatedAt.Valid {
		cre = b.CreatedAt.Time.UTC()
	}
	return BoardRow{
		ID:             strings.TrimSpace(b.ID),
		AccountID:      strings.TrimSpace(b.AccountID),
		Name:           strings.TrimSpace(b.Name),
		Slug:           strings.TrimSpace(b.Slug.String),
		Description:    strings.TrimSpace(b.Description.String),
		Tier:           strings.TrimSpace(b.Tier.String),
		OwnerUserID:    strings.TrimSpace(b.OwnerUserID.String),
		Visibility:     strings.TrimSpace(b.Visibility.String),
		Posting:        strings.TrimSpace(b.Posting.String),
		BotAccess:      strings.TrimSpace(b.BotAccess.String),
		Moderation:     strings.TrimSpace(b.Moderation.String),
		AutoMembership: b.AutoMembership,
		Guards:         g,
		Version:        b.Version,
		CreatedAt:      cre,
		ArchivedAt:     arch,
	}
}

type memberScan struct {
	ChannelID       string         `gorm:"column:channel_id"`
	AccountID       string         `gorm:"column:account_id"`
	MemberKind      string         `gorm:"column:member_kind"`
	MemberID        string         `gorm:"column:member_id"`
	MemberAccountID sql.NullString `gorm:"column:member_account_id"`
	Mode            sql.NullString `gorm:"column:mode"`
	Notify          sql.NullString `gorm:"column:notify"`
	Filter          sql.NullString `gorm:"column:filter"`
	Via             sql.NullString `gorm:"column:via"`
	JoinedAt        sql.NullTime   `gorm:"column:joined_at"`
	LeftAt          sql.NullTime   `gorm:"column:left_at"`
}

func (m memberScan) toRow() MemberRow {
	var flt MemberFilter
	if strings.TrimSpace(m.Filter.String) != "" {
		_ = json.Unmarshal([]byte(m.Filter.String), &flt)
	}
	var leftAt *time.Time
	if m.LeftAt.Valid {
		t := m.LeftAt.Time.UTC()
		leftAt = &t
	}
	joinedAt := time.Now().UTC()
	if m.JoinedAt.Valid {
		joinedAt = m.JoinedAt.Time.UTC()
	}
	macct := strings.TrimSpace(m.MemberAccountID.String)
	if macct == "" {
		macct = strings.TrimSpace(m.AccountID)
	}
	return MemberRow{
		BoardID:         strings.TrimSpace(m.ChannelID),
		AccountID:       strings.TrimSpace(m.AccountID),
		MemberKind:      strings.TrimSpace(m.MemberKind),
		MemberID:        strings.TrimSpace(m.MemberID),
		MemberAccountID: macct,
		Mode:            strings.TrimSpace(m.Mode.String),
		Notify:          strings.TrimSpace(m.Notify.String),
		Filter:          flt,
		Via:             strings.TrimSpace(m.Via.String),
		JoinedAt:        joinedAt,
		LeftAt:          leftAt,
	}
}

type topicScan struct {
	ID                 string         `gorm:"column:id"`
	AccountID          string         `gorm:"column:account_id"`
	BoardID            string         `gorm:"column:board_id"`
	ConversationID     string         `gorm:"column:conversation_id"`
	Kind               string         `gorm:"column:kind"`
	Title              string         `gorm:"column:title"`
	State              string         `gorm:"column:state"`
	Pinned             bool           `gorm:"column:pinned"`
	Locked             bool           `gorm:"column:locked"`
	Hidden             bool           `gorm:"column:hidden"`
	AcceptedPostID     sql.NullString `gorm:"column:accepted_post_id"`
	ForBotID           sql.NullString `gorm:"column:for_bot_id"`
	Holder             sql.NullString `gorm:"column:holder"`
	Needs              sql.NullString `gorm:"column:needs"`
	Attempts           int            `gorm:"column:attempts"`
	Result             sql.NullString `gorm:"column:result"`
	LinkedAssignmentID sql.NullString `gorm:"column:linked_assignment_id"`
	AuthorKind         string         `gorm:"column:author_kind"`
	AuthorID           string         `gorm:"column:author_id"`
	AuthorAccountID    string         `gorm:"column:author_account_id"`
	Labels             sql.NullString `gorm:"column:labels"`
	ReplyCount         int            `gorm:"column:reply_count"`
	LastPostAt         time.Time      `gorm:"column:last_post_at"`
	Version            int64          `gorm:"column:version"`
	CreatedAt          time.Time      `gorm:"column:created_at"`
}

func (t topicScan) toRow() TopicRow {
	var holder *TopicHolder
	if strings.TrimSpace(t.Holder.String) != "" {
		var h TopicHolder
		if json.Unmarshal([]byte(t.Holder.String), &h) == nil && h.ID != "" {
			holder = &h
		}
	}
	var needs, labels []string
	_ = json.Unmarshal([]byte(t.Needs.String), &needs)
	_ = json.Unmarshal([]byte(t.Labels.String), &labels)
	return TopicRow{
		ID:                 strings.TrimSpace(t.ID),
		AccountID:          strings.TrimSpace(t.AccountID),
		BoardID:            strings.TrimSpace(t.BoardID),
		ConversationID:     strings.TrimSpace(t.ConversationID),
		Kind:               strings.TrimSpace(t.Kind),
		Title:              t.Title,
		State:              strings.TrimSpace(t.State),
		Pinned:             t.Pinned,
		Locked:             t.Locked,
		Hidden:             t.Hidden,
		AcceptedPostID:     strings.TrimSpace(t.AcceptedPostID.String),
		ForBotID:           strings.TrimSpace(t.ForBotID.String),
		Holder:             holder,
		Needs:              needs,
		Attempts:           t.Attempts,
		Result:             t.Result.String,
		LinkedAssignmentID: strings.TrimSpace(t.LinkedAssignmentID.String),
		AuthorKind:         strings.TrimSpace(t.AuthorKind),
		AuthorID:           strings.TrimSpace(t.AuthorID),
		AuthorAccountID:    strings.TrimSpace(t.AuthorAccountID),
		Labels:             labels,
		ReplyCount:         t.ReplyCount,
		LastPostAt:         t.LastPostAt.UTC(),
		Version:            t.Version,
		CreatedAt:          t.CreatedAt.UTC(),
	}
}

type postScan struct {
	ID              string         `gorm:"column:id"`
	AccountID       string         `gorm:"column:account_id"`
	BoardID         string         `gorm:"column:board_id"`
	TopicID         string         `gorm:"column:topic_id"`
	MessageID       string         `gorm:"column:message_id"`
	ReplyToPostID   sql.NullString `gorm:"column:reply_to_post_id"`
	AuthorKind      string         `gorm:"column:author_kind"`
	AuthorID        string         `gorm:"column:author_id"`
	AuthorAccountID string         `gorm:"column:author_account_id"`
	Mentions        sql.NullString `gorm:"column:mentions"`
	Data            sql.NullString `gorm:"column:data"`
	Tainted         bool           `gorm:"column:tainted"`
	Delivery        string         `gorm:"column:delivery"`
	Hop             int            `gorm:"column:hop"`
	CreatedAt       time.Time      `gorm:"column:created_at"`
}

func (p postScan) toRow() PostRow {
	var mentions []string
	_ = json.Unmarshal([]byte(p.Mentions.String), &mentions)
	var data map[string]any
	if strings.TrimSpace(p.Data.String) != "" {
		_ = json.Unmarshal([]byte(p.Data.String), &data)
	}
	return PostRow{
		ID:              strings.TrimSpace(p.ID),
		AccountID:       strings.TrimSpace(p.AccountID),
		BoardID:         strings.TrimSpace(p.BoardID),
		TopicID:         strings.TrimSpace(p.TopicID),
		MessageID:       strings.TrimSpace(p.MessageID),
		ReplyToPostID:   strings.TrimSpace(p.ReplyToPostID.String),
		AuthorKind:      strings.TrimSpace(p.AuthorKind),
		AuthorID:        strings.TrimSpace(p.AuthorID),
		AuthorAccountID: strings.TrimSpace(p.AuthorAccountID),
		Mentions:        mentions,
		Data:            data,
		Tainted:         p.Tainted,
		Delivery:        strings.TrimSpace(p.Delivery),
		Hop:             p.Hop,
		CreatedAt:       p.CreatedAt.UTC(),
	}
}

func (s *Store) loadBoardTx(tx *gorm.DB, boardID string) (BoardRow, error) {
	var scan boardScan
	if err := tx.Table("channels").
		Select(boardSelectCols).
		Where("id = ? AND kind = 'board'", strings.TrimSpace(boardID)).
		Take(&scan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return BoardRow{}, ports.ErrNotFound
		}
		return BoardRow{}, err
	}
	return s.enrichBoardTx(tx, scan.toRow())
}

func (s *Store) enrichBoardTx(tx *gorm.DB, b BoardRow) (BoardRow, error) {
	var totalMembers, botMembers, topics int64
	_ = tx.Table("channel_members").Where("channel_id = ? AND left_at IS NULL", b.ID).Count(&totalMembers).Error
	_ = tx.Table("channel_members").Where("channel_id = ? AND member_kind = 'bot' AND left_at IS NULL", b.ID).Count(&botMembers).Error
	_ = tx.Table("board_topics").Where("board_id = ? AND hidden = ?", b.ID, false).Count(&topics).Error
	b.MemberCount = int(totalMembers)
	b.BotMemberCount = int(botMembers)
	b.TopicCount = int(topics)
	return b, nil
}

func (s *Store) canSeeBoardTx(tx *gorm.DB, b BoardRow, callerAccountID, callerUserID, callerBotID string, callerIsAdmin, communityEnabled bool) bool {
	callerAccountID = strings.TrimSpace(callerAccountID)
	callerUserID = strings.TrimSpace(callerUserID)
	callerBotID = strings.TrimSpace(callerBotID)

	if b.AccountID == callerAccountID {
		if b.Visibility == "invite" && !callerIsAdmin {
			var cnt int64
			switch {
			case callerUserID != "":
				if err := tx.Table("channel_members").
					Where("channel_id = ? AND member_kind = 'user' AND member_id = ? AND left_at IS NULL", b.ID, callerUserID).
					Count(&cnt).Error; err != nil {
					return false
				}
			case callerBotID != "":
				if err := tx.Table("channel_members").
					Where("channel_id = ? AND member_kind = 'bot' AND member_id = ? AND COALESCE(member_account_id, account_id) = ? AND left_at IS NULL",
						b.ID, callerBotID, callerAccountID).
					Count(&cnt).Error; err != nil {
					return false
				}
			default:
				return false
			}
			return cnt > 0
		}
		return true
	}

	// Cross-account access: strictly public community boards when enabled and unarchived.
	if communityEnabled && b.Tier == "community" && b.Visibility == "public" && b.ArchivedAt == nil {
		return true
	}
	return false
}

func validateMemberMode(mode string) error {
	switch strings.TrimSpace(mode) {
	case "subscribed", "muted", "digest":
		return nil
	default:
		return fmt.Errorf("%w: invalid subscription mode %q (expected subscribed|muted|digest)", ports.ErrInvalidInput, mode)
	}
}

func validateMemberNotify(notify string) error {
	switch strings.TrimSpace(notify) {
	case "all", "mentions", "none":
		return nil
	default:
		return fmt.Errorf("%w: invalid subscription notify %q (expected all|mentions|none)", ports.ErrInvalidInput, notify)
	}
}

func verifyMemberBelongsToAccountTx(tx *gorm.DB, accountID, callerUserID, memberKind, memberID string) error {
	switch memberKind {
	case "bot":
		var cnt int64
		if err := tx.Table("bots").
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", accountID, memberID).
			Count(&cnt).Error; err != nil {
			return err
		}
		if cnt == 0 {
			return ports.ErrNotFound
		}
		return nil
	case "user":
		var cnt int64
		err := tx.Table("memberships").
			Where("account_id = ? AND user_id = ?", accountID, memberID).
			Count(&cnt).Error
		if err != nil {
			// Local hugod SQLite runs single-owner mode without a memberships table; only allow self.
			if tx.Dialector.Name() != "postgres" &&
				strings.Contains(strings.ToLower(err.Error()), "no such table") &&
				callerUserID != "" && memberID == callerUserID {
				return nil
			}
			return err
		}
		if cnt == 0 {
			return ports.ErrNotFound
		}
		return nil
	default:
		return fmt.Errorf("%w: invalid member_kind %q", ports.ErrInvalidInput, memberKind)
	}
}

func verifyCallerCanManageMemberTx(tx *gorm.DB, accountID, callerUserID, memberKind, memberID string) error {
	if callerUserID == "" {
		return ErrForbidden
	}
	switch memberKind {
	case "user":
		if memberID != callerUserID {
			return ErrForbidden
		}
		return nil
	case "bot":
		var row struct {
			OwnerUserID sql.NullString `gorm:"column:owner_user_id"`
		}
		if err := tx.Table("bots").
			Select("owner_user_id").
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", accountID, memberID).
			Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		if strings.TrimSpace(row.OwnerUserID.String) != callerUserID {
			return ErrForbidden
		}
		return nil
	default:
		return ErrForbidden
	}
}

func (s *Store) loadMemberTx(tx *gorm.DB, boardID, memberKind, memberID string) (MemberRow, error) {
	var scan memberScan
	if err := tx.Table("channel_members").
		Where("channel_id = ? AND member_kind = ? AND member_id = ?",
			strings.TrimSpace(boardID), strings.TrimSpace(memberKind), strings.TrimSpace(memberID)).
		Take(&scan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return MemberRow{}, ports.ErrNotFound
		}
		return MemberRow{}, err
	}
	return scan.toRow(), nil
}

func (s *Store) loadTopicTx(tx *gorm.DB, boardID, topicID string) (TopicRow, error) {
	var scan topicScan
	if err := tx.Table("board_topics").
		Where("board_id = ? AND id = ?", strings.TrimSpace(boardID), strings.TrimSpace(topicID)).
		Take(&scan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return TopicRow{}, ports.ErrNotFound
		}
		return TopicRow{}, err
	}
	return scan.toRow(), nil
}

func (s *Store) loadPostTx(tx *gorm.DB, boardID, postID string) (PostRow, error) {
	var scan postScan
	if err := tx.Table("board_posts").
		Where("board_id = ? AND id = ?", strings.TrimSpace(boardID), strings.TrimSpace(postID)).
		Take(&scan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return PostRow{}, ports.ErrNotFound
		}
		return PostRow{}, err
	}
	return s.hydratePostBodyTx(tx, scan.toRow())
}

func (s *Store) hydratePostBodyTx(tx *gorm.DB, p PostRow) (PostRow, error) {
	var msg struct {
		Blocks string `gorm:"column:blocks"`
	}
	if err := tx.Table("messages").Select("blocks").Where("id = ?", p.MessageID).Take(&msg).Error; err == nil {
		var env postBlockEnvelope
		if json.Unmarshal([]byte(msg.Blocks), &env) == nil {
			p.Body = env.Body
			p.AuthorAddress = env.AuthorAddress
			if len(p.Data) == 0 && len(env.Data) > 0 {
				p.Data = env.Data
			}
		} else {
			p.Body = msg.Blocks
		}
	}
	return p, nil
}

func nonNilSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func containsFold(slice []string, target string) bool {
	for _, s := range slice {
		if strings.EqualFold(strings.TrimSpace(s), target) {
			return true
		}
	}
	return false
}

func nullIfEmpty(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return s
}

func isUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "duplicate key")
}
