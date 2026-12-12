package upkeep

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/memory/store"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ToolSessionSearch is the canonical built-in tool name for searching a bot's
	// past conversations (docs/spec/DESIGN.md §16).
	ToolSessionSearch = "session_search"

	// DefaultSearchLimit is the default maximum number of conversation search hits returned.
	DefaultSearchLimit = 20

	// MaxSearchLimit bounds the maximum number of conversation search hits returned per query.
	MaxSearchLimit = 100

	// MaxSnippetBytes bounds returned hit snippet byte lengths.
	MaxSnippetBytes = 320
)

var sessionSearchInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"limit":{"description":"Maximum number of matching past conversation messages to return (1-100, default 20).","maximum":100,"minimum":1,"type":"integer"},"query":{"description":"Search query across this bot's past conversations.","type":"string"}},"required":["query"],"type":"object"}`)

// SessionHit describes a single matching message from a bot's past conversations.
type SessionHit struct {
	ConversationID   string    `json:"conversation_id"`
	ConversationKind string    `json:"conversation_kind,omitempty"`
	Title            string    `json:"title,omitempty"`
	ChannelID        string    `json:"channel_id,omitempty"`
	MessageID        string    `json:"message_id"`
	Role             string    `json:"role"`
	Snippet          string    `json:"snippet"`
	Score            float64   `json:"score"`
	CreatedAt        time.Time `json:"created_at"`
	Source           string    `json:"source,omitempty"`
}

// SearchOptions configures scoping and limits for SessionSearcher.Search.
type SearchOptions struct {
	// Limit caps returned hits (defaults to DefaultSearchLimit, clamped to MaxSearchLimit).
	Limit int
	// GuestTurn enforces audience isolation: private direct conversations are excluded
	// and search is confined to ChannelID or ConversationID (failing closed if neither is set).
	GuestTurn bool
	// ConversationID optionally confines search to one conversation (required on non-channel guest turns).
	ConversationID string
	// ChannelID optionally confines search to one channel (used for audience-safe channel guest turns).
	ChannelID string
	// ExcludeConversationID optionally excludes the currently active conversation from results.
	ExcludeConversationID string
	// RunID optionally tags structured log output without logging query or content.
	RunID string
}

// SemanticSearchRequest carries scoped search parameters to an optional SemanticProvider.
type SemanticSearchRequest struct {
	AccountID             string
	BotID                 string
	Query                 string
	Limit                 int
	GuestTurn             bool
	ConversationID        string
	ChannelID             string
	ExcludeConversationID string
}

// SemanticProvider is an optional pluggable semantic recall provider (DESIGN.md §16).
// It is nil / off by default.
type SemanticProvider interface {
	Search(ctx context.Context, req SemanticSearchRequest) ([]SessionHit, error)
}

// SearchConfig configures a SessionSearcher.
type SearchConfig struct {
	// Store is the backing bots.Store (supports DialectSQLite FTS5 and DialectPostgres FTS). Required.
	Store *bots.Store
	// DefaultAccountID is an optional local single-tenant fallback when ctx has no account ID.
	DefaultAccountID string
	// MemorySwitch overrides Store.Bots() for resolving per-bot MemoryOn state.
	MemorySwitch store.MemorySwitchChecker
	// Semantic optionally plugs in a semantic recall provider (off / nil by default).
	Semantic SemanticProvider
	// Secrets registers concrete secret values scrubbed before indexing and returning snippets.
	Secrets []contextasm.NamedSecret
	// Scrub optionally applies additional redaction before indexing and returning snippets.
	Scrub func(string) string
	// Clock overrides time source.
	Clock ports.Clock
	// Telemetry wires OTel spans and structured logging (mem.mem_upkeep).
	Telemetry *telemetry.Providers
}

// SessionSearcher performs full-text search over a bot's own past conversations
// using SQLite FTS5 locally (`hugod`) and PostgreSQL full-text search in the cloud
// (`hugo-cloud`), with strict tenant, bot, memory-switch, guest-turn, and secret isolation.
type SessionSearcher struct {
	store            *bots.Store
	defaultAccountID string
	switchCheck      store.MemorySwitchChecker
	semantic         SemanticProvider
	scrubFn          func(string) string
	clock            ports.Clock
	tracer           trace.Tracer
	logger           *slog.Logger

	syncMu  sync.Mutex
	ftsInit bool
}

// NewSessionSearcher constructs a validated SessionSearcher from cfg.
func NewSessionSearcher(cfg SearchConfig) (*SessionSearcher, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: bots store is required", ports.ErrInvalidInput)
	}
	sw := cfg.MemorySwitch
	if sw == nil {
		sw = store.NewBotRepoSwitchChecker(cfg.Store.Bots())
	}

	var (
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.memory.search")
		}
		logger = cfg.Telemetry.Logger
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.memory.search")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	s := &SessionSearcher{
		store:            cfg.Store,
		defaultAccountID: strings.TrimSpace(cfg.DefaultAccountID),
		switchCheck:      sw,
		semantic:         cfg.Semantic,
		scrubFn:          buildSecretScrubber(cfg.Secrets, cfg.Scrub),
		clock:            cfg.Clock,
		tracer:           tracer,
		logger:           logger,
	}

	if cfg.Store.Dialect() == bots.DialectSQLite {
		if err := s.ensureSQLiteFTS(context.Background()); err != nil {
			return nil, fmt.Errorf("upkeep: initialize sqlite fts5: %w", err)
		}
	}

	return s, nil
}

// IsMemoryEnabled reports whether memory and conversation search are enabled for botID.
func (s *SessionSearcher) IsMemoryEnabled(ctx context.Context, botID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	id, err := validateBotID(botID)
	if err != nil {
		return false, err
	}
	ctx, _, err = s.resolveAccount(ctx)
	if err != nil {
		return false, err
	}
	if s.switchCheck == nil {
		return true, nil
	}
	return s.switchCheck.IsMemoryEnabled(ctx, id)
}

// Search searches botID's own past conversations for query.
// When the bot's MemoryOn switch is false, Search returns (nil, nil).
// On guest turns, Search enforces audience isolation and fails closed if neither
// ChannelID nor ConversationID is provided.
func (s *SessionSearcher) Search(ctx context.Context, botID, query string, opts SearchOptions) ([]SessionHit, error) {
	ctx, span := s.tracer.Start(ctx, "memory.search.session")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return nil, err
	}

	id, err := validateBotID(botID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_bot")
		return nil, err
	}

	ctx, accountID, err := s.resolveAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return nil, err
	}

	enabled, err := s.IsMemoryEnabled(ctx, id)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "switch_error")
		s.logSearch(ctx, accountID, id, opts.RunID, "search_error", 0)
		return nil, err
	}
	if !enabled {
		span.SetStatus(codes.Ok, "memory_disabled")
		s.logSearch(ctx, accountID, id, opts.RunID, "search_memory_disabled", 0)
		return nil, nil
	}

	normOpts, scopeOK := normalizeSearchOptions(opts)
	if !scopeOK {
		// Fail closed on guest turns without an explicit channel or conversation scope.
		span.SetStatus(codes.Ok, "guest_scope_empty")
		s.logSearch(ctx, accountID, id, normOpts.RunID, "search_guest_scoped_empty", 0)
		return nil, nil
	}

	trimmedQuery := strings.TrimSpace(query)
	if trimmedQuery == "" {
		span.SetStatus(codes.Ok, "empty_query")
		s.logSearch(ctx, accountID, id, normOpts.RunID, "search_empty_query", 0)
		return nil, nil
	}

	var hits []SessionHit
	switch s.store.Dialect() {
	case bots.DialectSQLite:
		hits, err = s.searchSQLite(ctx, accountID, id, trimmedQuery, normOpts)
	case bots.DialectPostgres:
		hits, err = s.searchPostgres(ctx, accountID, id, trimmedQuery, normOpts)
	default:
		err = fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, s.store.Dialect())
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "search_error")
		s.logSearch(ctx, accountID, id, normOpts.RunID, "search_error", 0)
		return nil, err
	}

	if s.semantic != nil {
		semHits, semErr := s.semantic.Search(ctx, SemanticSearchRequest{
			AccountID:             accountID,
			BotID:                 id,
			Query:                 s.scrub(trimmedQuery),
			Limit:                 normOpts.Limit,
			GuestTurn:             normOpts.GuestTurn,
			ConversationID:        normOpts.ConversationID,
			ChannelID:             normOpts.ChannelID,
			ExcludeConversationID: normOpts.ExcludeConversationID,
		})
		if semErr != nil {
			span.RecordError(semErr)
			span.SetStatus(codes.Error, "semantic_error")
			s.logSearch(ctx, accountID, id, normOpts.RunID, "search_semantic_error", 0)
			return nil, semErr
		}
		hits, err = s.mergeSemanticHits(ctx, accountID, id, normOpts, hits, semHits)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "semantic_verify_error")
			s.logSearch(ctx, accountID, id, normOpts.RunID, "search_error", 0)
			return nil, err
		}
	}

	span.SetAttributes(
		attribute.Int("hit_count", len(hits)),
		attribute.Bool("guest_turn", normOpts.GuestTurn),
	)
	span.SetStatus(codes.Ok, "ok")
	s.logSearch(ctx, accountID, id, normOpts.RunID, "search_ok", len(hits))
	return hits, nil
}

// Sync explicitly synchronizes the SQLite FTS5 index for botID under the context account.
// It is a no-op on PostgreSQL (which evaluates full-text search directly against messages).
func (s *SessionSearcher) Sync(ctx context.Context, botID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.store.Dialect() != bots.DialectSQLite {
		return nil
	}
	id, err := validateBotID(botID)
	if err != nil {
		return err
	}
	ctx, accountID, err := s.resolveAccount(ctx)
	if err != nil {
		return err
	}
	enabled, err := s.IsMemoryEnabled(ctx, id)
	if err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	return s.syncSQLiteFTS(ctx, accountID, id)
}

// --- SQLite FTS5 implementation ---

var sqliteFTSDDL = []string{
	`CREATE TABLE IF NOT EXISTS session_search_docs (
		rowid INTEGER PRIMARY KEY AUTOINCREMENT,
		message_id TEXT NOT NULL UNIQUE,
		account_id TEXT NOT NULL,
		bot_id TEXT NOT NULL,
		conversation_id TEXT NOT NULL,
		conversation_kind TEXT NOT NULL,
		channel_id TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL,
		body TEXT NOT NULL,
		created_at DATETIME NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_session_search_docs_scope
		ON session_search_docs (account_id, bot_id, conversation_id)`,
	`CREATE INDEX IF NOT EXISTS idx_session_search_docs_channel
		ON session_search_docs (account_id, channel_id, conversation_id)`,
	`CREATE VIRTUAL TABLE IF NOT EXISTS session_search_fts USING fts5(
		body,
		title,
		content='session_search_docs',
		content_rowid='rowid',
		tokenize='unicode61'
	)`,
	`CREATE TRIGGER IF NOT EXISTS session_search_docs_ai AFTER INSERT ON session_search_docs BEGIN
		INSERT INTO session_search_fts(rowid, body, title) VALUES (new.rowid, new.body, new.title);
	END`,
	`CREATE TRIGGER IF NOT EXISTS session_search_docs_ad AFTER DELETE ON session_search_docs BEGIN
		INSERT INTO session_search_fts(session_search_fts, rowid, body, title) VALUES ('delete', old.rowid, old.body, old.title);
	END`,
	`CREATE TRIGGER IF NOT EXISTS session_search_docs_au AFTER UPDATE ON session_search_docs BEGIN
		INSERT INTO session_search_fts(session_search_fts, rowid, body, title) VALUES ('delete', old.rowid, old.body, old.title);
		INSERT INTO session_search_fts(rowid, body, title) VALUES (new.rowid, new.body, new.title);
	END`,
}

func (s *SessionSearcher) ensureSQLiteFTS(ctx context.Context) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	return s.ensureSQLiteFTSLocked(ctx)
}

func (s *SessionSearcher) ensureSQLiteFTSLocked(ctx context.Context) error {
	if s.ftsInit {
		return nil
	}
	db := s.store.DB().WithContext(ctx)
	for _, stmt := range sqliteFTSDDL {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	s.ftsInit = true
	return nil
}

func (s *SessionSearcher) syncSQLiteFTS(ctx context.Context, accountID, botID string) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	if err := s.ensureSQLiteFTSLocked(ctx); err != nil {
		return err
	}

	db := s.store.DB().WithContext(ctx)

	// Prune indexed rows whose underlying messages have been deleted.
	if err := db.Exec(`
		DELETE FROM session_search_docs
		WHERE account_id = ?
		  AND NOT EXISTS (
			SELECT 1 FROM messages m
			WHERE m.id = session_search_docs.message_id
			  AND m.account_id = session_search_docs.account_id
		  )
	`, accountID).Error; err != nil {
		return err
	}

	type pendingRow struct {
		MessageID        string
		ConversationID   string
		BotID            string
		ChannelID        string
		ConversationKind string
		Title            string
		Role             string
		Blocks           string
		CreatedAt        any
	}

	rows, err := db.Raw(`
		SELECT
			m.id,
			m.conversation_id,
			COALESCE(c.bot_id, ''),
			COALESCE(c.channel_id, ''),
			c.kind,
			COALESCE(c.title, ''),
			m.role,
			m.blocks,
			m.created_at
		FROM messages m
		JOIN conversations c
		  ON c.id = m.conversation_id AND c.account_id = m.account_id
		WHERE m.account_id = ?
		  AND LOWER(m.role) <> 'tool'
		  AND (
			c.bot_id = ?
			OR (
			  c.channel_id IS NOT NULL
			  AND EXISTS (
				SELECT 1 FROM channel_members cm
				WHERE cm.account_id = c.account_id
				  AND cm.channel_id = c.channel_id
				  AND cm.member_kind = 'bot'
				  AND cm.member_id = ?
			  )
			)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM session_search_docs d
			WHERE d.message_id = m.id
		  )
		ORDER BY m.created_at ASC, m.id ASC
	`, accountID, botID, botID).Rows()
	if err != nil {
		return err
	}

	var pending []pendingRow
	for rows.Next() {
		var r pendingRow
		if scanErr := rows.Scan(
			&r.MessageID,
			&r.ConversationID,
			&r.BotID,
			&r.ChannelID,
			&r.ConversationKind,
			&r.Title,
			&r.Role,
			&r.Blocks,
			&r.CreatedAt,
		); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		pending = append(pending, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	if len(pending) == 0 {
		return nil
	}

	return s.store.DB().WithContext(ctx).Transaction(func(txDB *gorm.DB) error {
		for _, r := range pending {
			body := s.scrub(extractTextFromBlocks(r.Blocks))
			title := s.scrub(strings.TrimSpace(r.Title))
			createdAt := parseSQLTime(r.CreatedAt)
			if err := txDB.Exec(`
				INSERT OR IGNORE INTO session_search_docs (
					message_id, account_id, bot_id, conversation_id,
					conversation_kind, channel_id, title, role, body, created_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			`,
				strings.TrimSpace(r.MessageID),
				accountID,
				strings.TrimSpace(r.BotID),
				strings.TrimSpace(r.ConversationID),
				strings.TrimSpace(r.ConversationKind),
				strings.TrimSpace(r.ChannelID),
				title,
				strings.TrimSpace(r.Role),
				body,
				createdAt,
			).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *SessionSearcher) searchSQLite(ctx context.Context, accountID, botID, query string, opts SearchOptions) ([]SessionHit, error) {
	ftsQuery, ok := buildFTS5Query(query)
	if !ok {
		return nil, nil
	}
	if err := s.syncSQLiteFTS(ctx, accountID, botID); err != nil {
		return nil, err
	}

	var (
		conds []string
		args  []any
	)
	conds = append(conds, "session_search_fts MATCH ?")
	args = append(args, ftsQuery)

	conds = append(conds, "d.account_id = ?")
	args = append(args, accountID)

	conds = append(conds, `(
		d.bot_id = ?
		OR (
			d.channel_id <> ''
			AND EXISTS (
				SELECT 1 FROM channel_members cm
				WHERE cm.account_id = d.account_id
				  AND cm.channel_id = d.channel_id
				  AND cm.member_kind = 'bot'
				  AND cm.member_id = ?
			)
		)
	)`)
	args = append(args, botID, botID)

	if opts.GuestTurn {
		if opts.ChannelID != "" {
			conds = append(conds, "d.channel_id = ?")
			args = append(args, opts.ChannelID)
			conds = append(conds, "LOWER(d.conversation_kind) <> 'direct'")
		} else {
			conds = append(conds, "d.conversation_id = ?")
			args = append(args, opts.ConversationID)
		}
	} else {
		if opts.ChannelID != "" {
			conds = append(conds, "d.channel_id = ?")
			args = append(args, opts.ChannelID)
		}
		if opts.ConversationID != "" {
			conds = append(conds, "d.conversation_id = ?")
			args = append(args, opts.ConversationID)
		}
	}
	if opts.ExcludeConversationID != "" {
		conds = append(conds, "d.conversation_id <> ?")
		args = append(args, opts.ExcludeConversationID)
	}
	conds = append(conds, "LOWER(d.role) <> 'tool'", "d.body <> ''")

	args = append(args, opts.Limit)

	sqlStr := fmt.Sprintf(`
		SELECT
			d.conversation_id,
			d.conversation_kind,
			d.title,
			d.channel_id,
			d.message_id,
			d.role,
			snippet(session_search_fts, -1, '[', ']', '...', 16) AS snippet,
			d.body,
			bm25(session_search_fts) AS rank,
			d.created_at
		FROM session_search_fts
		JOIN session_search_docs d ON d.rowid = session_search_fts.rowid
		WHERE %s
		ORDER BY rank ASC, d.created_at DESC, d.message_id DESC
		LIMIT ?
	`, strings.Join(conds, "\n\t\t  AND "))

	rows, err := s.store.DB().WithContext(ctx).Raw(sqlStr, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var hits []SessionHit
	for rows.Next() {
		var (
			convID    string
			convKind  string
			title     string
			channelID string
			msgID     string
			role      string
			snippet   sql.NullString
			body      string
			rank      float64
			createdAt any
		)
		if scanErr := rows.Scan(
			&convID,
			&convKind,
			&title,
			&channelID,
			&msgID,
			&role,
			&snippet,
			&body,
			&rank,
			&createdAt,
		); scanErr != nil {
			return nil, scanErr
		}
		snip := strings.TrimSpace(snippet.String)
		if snip == "" {
			snip = strings.TrimSpace(body)
		}
		snip = trimSnippet(s.scrub(snip), MaxSnippetBytes)
		hits = append(hits, SessionHit{
			ConversationID:   strings.TrimSpace(convID),
			ConversationKind: strings.TrimSpace(convKind),
			Title:            s.scrub(strings.TrimSpace(title)),
			ChannelID:        strings.TrimSpace(channelID),
			MessageID:        strings.TrimSpace(msgID),
			Role:             strings.TrimSpace(role),
			Snippet:          snip,
			Score:            normalizeBM25Score(rank),
			CreatedAt:        parseSQLTime(createdAt),
			Source:           "fts5",
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return hits, nil
}

// --- PostgreSQL full-text search implementation ---

// BuildPostgresSearchQuery builds the parameterized PostgreSQL full-text search SQL
// query (`to_tsvector`, `plainto_tsquery`, `ts_rank_cd`, `ts_headline`) enforcing tenant,
// bot ownership, channel membership, and guest-turn audience isolation.
func BuildPostgresSearchQuery(accountID, botID, query string, opts SearchOptions) (sqlStr string, args []any, ok bool) {
	trimmedQuery := strings.TrimSpace(query)
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(botID) == "" || trimmedQuery == "" {
		return "", nil, false
	}
	normOpts, scopeOK := normalizeSearchOptions(opts)
	if !scopeOK {
		return "", nil, false
	}

	var scopeConds []string
	args = append(args, strings.TrimSpace(accountID), strings.TrimSpace(botID), strings.TrimSpace(botID))

	if normOpts.GuestTurn {
		if normOpts.ChannelID != "" {
			scopeConds = append(scopeConds, "c.channel_id = ?")
			args = append(args, normOpts.ChannelID)
			scopeConds = append(scopeConds, "LOWER(c.kind) <> 'direct'")
		} else {
			scopeConds = append(scopeConds, "c.id = ?")
			args = append(args, normOpts.ConversationID)
		}
	} else {
		if normOpts.ChannelID != "" {
			scopeConds = append(scopeConds, "c.channel_id = ?")
			args = append(args, normOpts.ChannelID)
		}
		if normOpts.ConversationID != "" {
			scopeConds = append(scopeConds, "c.id = ?")
			args = append(args, normOpts.ConversationID)
		}
	}
	if normOpts.ExcludeConversationID != "" {
		scopeConds = append(scopeConds, "c.id <> ?")
		args = append(args, normOpts.ExcludeConversationID)
	}

	extraWhere := ""
	if len(scopeConds) > 0 {
		extraWhere = "\n\t\t  AND " + strings.Join(scopeConds, "\n\t\t  AND ")
	}

	// Query arguments for ts_headline, ts_rank_cd, WHERE @@, and LIMIT.
	args = append(args, trimmedQuery, trimmedQuery, trimmedQuery, normOpts.Limit)

	sqlStr = fmt.Sprintf(`
		WITH scoped_messages AS (
			SELECT
				m.id AS message_id,
				m.conversation_id,
				c.kind AS conversation_kind,
				COALESCE(c.channel_id, '') AS channel_id,
				COALESCE(c.title, '') AS title,
				m.role,
				m.created_at,
				COALESCE((
					SELECT string_agg(elem->>'text', E'\n')
					FROM jsonb_array_elements(
						CASE WHEN jsonb_typeof(m.blocks) = 'array' THEN m.blocks ELSE '[]'::jsonb END
					) AS elem
					WHERE COALESCE(elem->>'kind', 'text') = 'text'
					  AND COALESCE(elem->>'text', '') <> ''
				), '') AS body
			FROM messages m
			JOIN conversations c
			  ON c.id = m.conversation_id AND c.account_id = m.account_id
			WHERE m.account_id = ?
			  AND LOWER(m.role) <> 'tool'
			  AND (
				c.bot_id = ?
				OR (
					c.channel_id IS NOT NULL
					AND EXISTS (
						SELECT 1 FROM channel_members cm
						WHERE cm.account_id = c.account_id
						  AND cm.channel_id = c.channel_id
						  AND cm.member_kind = 'bot'
						  AND cm.member_id = ?
					)
				)
			  )%s
		)
		SELECT
			sm.conversation_id,
			sm.conversation_kind,
			sm.title,
			sm.channel_id,
			sm.message_id,
			sm.role,
			ts_headline(
				'english',
				sm.body,
				plainto_tsquery('english', ?),
				'StartSel=[, StopSel=], MaxWords=28, MinWords=8, MaxFragments=1'
			) AS snippet,
			ts_rank_cd(
				to_tsvector('english', sm.title || ' ' || sm.body),
				plainto_tsquery('english', ?)
			) AS score,
			sm.created_at
		FROM scoped_messages sm
		WHERE sm.body <> ''
		  AND to_tsvector('english', sm.title || ' ' || sm.body) @@ plainto_tsquery('english', ?)
		ORDER BY score DESC, sm.created_at DESC, sm.message_id DESC
		LIMIT ?
	`, extraWhere)

	return sqlStr, args, true
}

func (s *SessionSearcher) searchPostgres(ctx context.Context, accountID, botID, query string, opts SearchOptions) ([]SessionHit, error) {
	sqlStr, args, ok := BuildPostgresSearchQuery(accountID, botID, query, opts)
	if !ok {
		return nil, nil
	}

	rows, err := s.store.DB().WithContext(ctx).Raw(sqlStr, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var hits []SessionHit
	for rows.Next() {
		var (
			convID    string
			convKind  string
			title     string
			channelID string
			msgID     string
			role      string
			snippet   sql.NullString
			score     float64
			createdAt any
		)
		if scanErr := rows.Scan(
			&convID,
			&convKind,
			&title,
			&channelID,
			&msgID,
			&role,
			&snippet,
			&score,
			&createdAt,
		); scanErr != nil {
			return nil, scanErr
		}
		hits = append(hits, SessionHit{
			ConversationID:   strings.TrimRight(strings.TrimSpace(convID), " "),
			ConversationKind: strings.TrimSpace(convKind),
			Title:            s.scrub(strings.TrimSpace(title)),
			ChannelID:        strings.TrimRight(strings.TrimSpace(channelID), " "),
			MessageID:        strings.TrimRight(strings.TrimSpace(msgID), " "),
			Role:             strings.TrimSpace(role),
			Snippet:          trimSnippet(s.scrub(strings.TrimSpace(snippet.String)), MaxSnippetBytes),
			Score:            score,
			CreatedAt:        parseSQLTime(createdAt),
			Source:           "postgres_fts",
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return hits, nil
}

// mergeSemanticHits post-filters every hit returned by an optional SemanticProvider
// against the authoritative conversations/channel_members tables so a semantic adapter
// can never bypass tenant, bot, or guest-turn audience isolation, and scrubs secrets.
func (s *SessionSearcher) mergeSemanticHits(
	ctx context.Context,
	accountID, botID string,
	opts SearchOptions,
	ftsHits, semHits []SessionHit,
) ([]SessionHit, error) {
	if len(semHits) == 0 {
		return ftsHits, nil
	}

	byMsg := make(map[string]SessionHit, len(ftsHits)+len(semHits))
	for _, h := range ftsHits {
		byMsg[h.MessageID] = h
	}

	convCache := make(map[string]bool)
	for _, h := range semHits {
		convID := strings.TrimSpace(h.ConversationID)
		msgID := strings.TrimSpace(h.MessageID)
		if convID == "" || msgID == "" {
			continue
		}
		if opts.ExcludeConversationID != "" && convID == opts.ExcludeConversationID {
			continue
		}
		allowed, cached := convCache[convID]
		if !cached {
			var err error
			allowed, err = s.conversationAllowedForScope(ctx, accountID, botID, convID, opts)
			if err != nil {
				return nil, err
			}
			convCache[convID] = allowed
		}
		if !allowed {
			continue
		}
		h.ConversationID = convID
		h.MessageID = msgID
		h.Title = s.scrub(strings.TrimSpace(h.Title))
		h.Snippet = trimSnippet(s.scrub(strings.TrimSpace(h.Snippet)), MaxSnippetBytes)
		if h.Source == "" {
			h.Source = "semantic"
		}
		if existing, exists := byMsg[msgID]; !exists || h.Score > existing.Score {
			byMsg[msgID] = h
		}
	}

	merged := make([]SessionHit, 0, len(byMsg))
	for _, h := range byMsg {
		merged = append(merged, h)
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Score != merged[j].Score {
			return merged[i].Score > merged[j].Score
		}
		if !merged[i].CreatedAt.Equal(merged[j].CreatedAt) {
			return merged[i].CreatedAt.After(merged[j].CreatedAt)
		}
		return merged[i].MessageID > merged[j].MessageID
	})
	if len(merged) > opts.Limit {
		merged = merged[:opts.Limit]
	}
	return merged, nil
}

func (s *SessionSearcher) conversationAllowedForScope(
	ctx context.Context,
	accountID, botID, convID string,
	opts SearchOptions,
) (bool, error) {
	conv, err := s.store.Conversations().Get(ctx, convID)
	if errors.Is(err, ports.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if conv.AccountID != accountID {
		return false, nil
	}

	botMatch := conv.BotID != nil && *conv.BotID == botID
	convChannel := ""
	if conv.ChannelID != nil {
		convChannel = *conv.ChannelID
	}
	if !botMatch && convChannel != "" {
		var count int64
		if err := s.store.DB().WithContext(ctx).Raw(`
			SELECT COUNT(1) FROM channel_members
			WHERE account_id = ? AND channel_id = ? AND member_kind = 'bot' AND member_id = ?
		`, accountID, convChannel, botID).Scan(&count).Error; err != nil {
			return false, err
		}
		botMatch = count > 0
	}
	if !botMatch {
		return false, nil
	}

	if opts.GuestTurn {
		if opts.ChannelID != "" {
			return convChannel == opts.ChannelID && !strings.EqualFold(conv.Kind, "direct"), nil
		}
		return conv.ID == opts.ConversationID, nil
	}
	if opts.ChannelID != "" && convChannel != opts.ChannelID {
		return false, nil
	}
	if opts.ConversationID != "" && conv.ID != opts.ConversationID {
		return false, nil
	}
	return true, nil
}

// --- Built-in `session_search` tool wiring ---

// SessionSearchArgs defines the JSON input accepted by `session_search`.
type SessionSearchArgs struct {
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty"`
}

// SessionSearchResult defines the JSON output returned by `session_search`.
type SessionSearchResult struct {
	Hits []SessionHit `json:"hits"`
}

// SearchToolsetConfig configures the built-in `session_search` tool.
type SearchToolsetConfig struct {
	// Searcher is the backing SessionSearcher (required).
	Searcher *SessionSearcher
	// ExcludeCurrentConversation omits the caller's active conversation from hits when true.
	ExcludeCurrentConversation bool
	// GuestTurn optionally reports whether a tool call executes on a guest turn.
	GuestTurn func(ctx context.Context, tc loop.ToolContext) bool
	// ChannelID optionally resolves the channel ID associated with tc for audience scoping.
	ChannelID func(ctx context.Context, tc loop.ToolContext) string
	// Telemetry wires optional OTel tracing and structured logging.
	Telemetry *telemetry.Providers
}

// SearchToolset binds `session_search` to a SessionSearcher and integrates with
// loop.ToolRegistry and the per-bot MemoryOn switch.
type SearchToolset struct {
	searcher        *SessionSearcher
	excludeCurrent  bool
	guestTurn       func(ctx context.Context, tc loop.ToolContext) bool
	channelResolver func(ctx context.Context, tc loop.ToolContext) string
	tracer          trace.Tracer
	logger          *slog.Logger
}

// NewSearchToolset constructs a validated SearchToolset from cfg.
func NewSearchToolset(cfg SearchToolsetConfig) (*SearchToolset, error) {
	if cfg.Searcher == nil {
		return nil, fmt.Errorf("%w: session searcher is required", ports.ErrInvalidInput)
	}
	var (
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.memory.tools")
		}
		logger = cfg.Telemetry.Logger
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.memory.tools")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	return &SearchToolset{
		searcher:        cfg.Searcher,
		excludeCurrent:  cfg.ExcludeCurrentConversation,
		guestTurn:       cfg.GuestTurn,
		channelResolver: cfg.ChannelID,
		tracer:          tracer,
		logger:          logger,
	}, nil
}

// Register adds `session_search` to reg with canonical schema and read-only annotations.
func (t *SearchToolset) Register(reg *loop.ToolRegistry) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	return reg.Register(ToolSessionSearch, t.SessionSearchHandler, sessionSearchAnnotations(),
		loop.WithDescription("Full-text search across this bot's past conversations."),
		loop.WithInputSchema(sessionSearchInputSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithActionKind(ports.ActionKindRead),
	)
}

// RegisterForBot registers `session_search` in reg only when the bot's MemoryOn
// switch is true, and unregisters it when disabled so the tool stays hidden.
func (t *SearchToolset) RegisterForBot(ctx context.Context, reg *loop.ToolRegistry, botID string) (bool, error) {
	if reg == nil {
		return false, fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	enabled, err := t.searcher.IsMemoryEnabled(ctx, botID)
	if err != nil {
		return false, err
	}
	if !enabled {
		reg.Unregister(ToolSessionSearch)
		return false, nil
	}
	if _, ok := reg.Lookup(ToolSessionSearch); !ok {
		if err := t.Register(reg); err != nil {
			return false, err
		}
	}
	return true, nil
}

// SessionSearchHandler implements loop.ToolHandler for `session_search`.
func (t *SearchToolset) SessionSearchHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args SessionSearchArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content: fmt.Sprintf("invalid session_search arguments: %v", err),
			IsError: true,
			Summary: "session_search invalid arguments",
		}, err
	}

	res, err := t.SessionSearch(ctx, tc, args)
	if err != nil {
		return loop.ToolResult{
			Content: t.searcher.scrub(err.Error()),
			IsError: true,
			Summary: sessionSearchErrSummary(err),
		}, err
	}

	payload, marshalErr := json.Marshal(res)
	if marshalErr != nil {
		return loop.ToolResult{
			Content: "failed to encode session_search result",
			IsError: true,
			Summary: "session_search encode error",
		}, marshalErr
	}

	return loop.ToolResult{
		Content: string(payload),
		IsError: false,
		Summary: fmt.Sprintf("found %d past conversation hits", len(res.Hits)),
	}, nil
}

// SessionSearch executes `session_search` for tc, refusing when memory is disabled
// or policy denied, and applying guest-turn audience scoping.
func (t *SearchToolset) SessionSearch(ctx context.Context, tc loop.ToolContext, args SessionSearchArgs) (SessionSearchResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.memory.session_search",
		trace.WithAttributes(attribute.String("tool", ToolSessionSearch)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return SessionSearchResult{}, err
	}
	if strings.TrimSpace(tc.AccountID) != "" {
		ctx = ports.WithAccount(ctx, tc.AccountID)
	}
	if tc.Decision.Outcome == ports.PolicyOutcomeDeny {
		err := fmt.Errorf("%w: %s", store.ErrPolicyDenied, tc.Decision.Reason)
		span.RecordError(err)
		span.SetStatus(codes.Error, "policy_denied")
		t.logToolOutcome(ctx, tc, "policy_denied", 0)
		return SessionSearchResult{}, err
	}

	enabled, err := t.searcher.IsMemoryEnabled(ctx, tc.BotID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "switch_error")
		return SessionSearchResult{}, err
	}
	if !enabled {
		span.RecordError(store.ErrMemoryDisabled)
		span.SetStatus(codes.Error, "memory_disabled")
		t.logToolOutcome(ctx, tc, "memory_disabled", 0)
		return SessionSearchResult{}, store.ErrMemoryDisabled
	}

	guest := false
	if t.guestTurn != nil {
		guest = t.guestTurn(ctx, tc)
	}
	channelID := ""
	if t.channelResolver != nil {
		channelID = strings.TrimSpace(t.channelResolver(ctx, tc))
	}

	opts := SearchOptions{
		Limit:     args.Limit,
		GuestTurn: guest,
		ChannelID: channelID,
		RunID:     tc.RunID,
	}
	if guest {
		if channelID == "" {
			opts.ConversationID = strings.TrimSpace(tc.ConversationID)
		} else if t.excludeCurrent {
			opts.ExcludeConversationID = strings.TrimSpace(tc.ConversationID)
		}
	} else if t.excludeCurrent {
		opts.ExcludeConversationID = strings.TrimSpace(tc.ConversationID)
	}

	hits, err := t.searcher.Search(ctx, tc.BotID, args.Query, opts)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "search_error")
		t.logToolOutcome(ctx, tc, "error", 0)
		return SessionSearchResult{}, err
	}
	if hits == nil {
		hits = []SessionHit{}
	}

	span.SetAttributes(attribute.Int("hit_count", len(hits)))
	span.SetStatus(codes.Ok, "ok")
	t.logToolOutcome(ctx, tc, "ok", len(hits))
	return SessionSearchResult{Hits: hits}, nil
}

// --- Helpers ---

func normalizeSearchOptions(opts SearchOptions) (SearchOptions, bool) {
	out := opts
	if out.Limit <= 0 {
		out.Limit = DefaultSearchLimit
	}
	if out.Limit > MaxSearchLimit {
		out.Limit = MaxSearchLimit
	}
	out.ConversationID = strings.TrimSpace(out.ConversationID)
	out.ChannelID = strings.TrimSpace(out.ChannelID)
	out.ExcludeConversationID = strings.TrimSpace(out.ExcludeConversationID)
	out.RunID = strings.TrimSpace(out.RunID)

	if out.GuestTurn {
		if out.ChannelID == "" && out.ConversationID == "" {
			return out, false
		}
		if out.ChannelID == "" && out.ExcludeConversationID != "" && out.ExcludeConversationID == out.ConversationID {
			return out, false
		}
	}
	return out, true
}

// buildFTS5Query converts arbitrary user/model text into a safe SQLite FTS5 MATCH
// query consisting solely of quoted unicode letter/digit tokens.
func buildFTS5Query(raw string) (string, bool) {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		tok := strings.ReplaceAll(cur.String(), `"`, "")
		if tok != "" {
			tokens = append(tokens, `"`+tok+`"`)
		}
		cur.Reset()
	}

	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(unicode.ToLower(r))
		} else {
			flush()
		}
	}
	flush()

	if len(tokens) == 0 {
		return "", false
	}
	if len(tokens) > 32 {
		tokens = tokens[:32]
	}
	return strings.Join(tokens, " "), true
}

// extractTextFromBlocks parses messages.blocks JSON and extracts plain text blocks
// only (skipping thinking, images, tool calls, and raw tool outputs).
func extractTextFromBlocks(rawJSON string) string {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var blocks []ports.ContentBlock
	if err := json.Unmarshal([]byte(trimmed), &blocks); err == nil {
		var parts []string
		for _, b := range blocks {
			if (b.Kind == "" || b.Kind == ports.BlockKindText) && strings.TrimSpace(b.Text) != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}

	// Fallback if blocks is a single JSON object {"kind":"text","text":"..."} or string.
	var single ports.ContentBlock
	if err := json.Unmarshal([]byte(trimmed), &single); err == nil {
		if (single.Kind == "" || single.Kind == ports.BlockKindText) && strings.TrimSpace(single.Text) != "" {
			return single.Text
		}
	}
	var plain string
	if err := json.Unmarshal([]byte(trimmed), &plain); err == nil {
		return plain
	}
	return ""
}

func normalizeBM25Score(rank float64) float64 {
	if math.IsNaN(rank) || math.IsInf(rank, 0) {
		return 0
	}
	// SQLite FTS5 bm25() returns negative scores where more negative = better match.
	if rank < 0 {
		return -rank
	}
	return rank
}

func trimSnippet(s string, maxBytes int) string {
	clean := strings.TrimSpace(s)
	if len(clean) <= maxBytes {
		return clean
	}
	const ellipsis = "..."
	if maxBytes <= len(ellipsis) {
		return sliceUTF8Bytes(clean, maxBytes)
	}
	return sliceUTF8Bytes(clean, maxBytes-len(ellipsis)) + ellipsis
}

func parseSQLTime(v any) time.Time {
	switch t := v.(type) {
	case time.Time:
		return t.UTC().Truncate(time.Microsecond)
	case string:
		return parseTimeString(t)
	case []byte:
		return parseTimeString(string(t))
	default:
		return time.Time{}
	}
}

func parseTimeString(s string) time.Time {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return time.Time{}
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999-07:00",
		"2006-01-02 15:04:05.999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed.UTC().Truncate(time.Microsecond)
		}
	}
	return time.Time{}
}

func (s *SessionSearcher) resolveAccount(ctx context.Context) (context.Context, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if id, ok := ports.AccountFromContext(ctx); ok {
		return ctx, id, nil
	}
	if s.defaultAccountID != "" {
		return ports.WithAccount(ctx, s.defaultAccountID), s.defaultAccountID, nil
	}
	return ctx, "", ports.ErrMissingAccount
}

func (s *SessionSearcher) scrub(text string) string {
	if text == "" {
		return ""
	}
	return s.scrubFn(text)
}

func (s *SessionSearcher) logSearch(ctx context.Context, accountID, botID, runID, outcome string, hitCount int) {
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, EventMemUpkeep,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.Int("hit_count", hitCount),
	)
}

func (t *SearchToolset) logToolOutcome(ctx context.Context, tc loop.ToolContext, outcome string, hitCount int) {
	if t.logger == nil {
		return
	}
	t.logger.InfoContext(ctx, EventMemUpkeep,
		slog.String("account_id", tc.AccountID),
		slog.String("bot_id", tc.BotID),
		slog.String("run_id", tc.RunID),
		slog.String("tool", ToolSessionSearch),
		slog.String("outcome", outcome),
		slog.Int("hit_count", hitCount),
	)
}

func sessionSearchAnnotations() *ports.ToolAnnotations {
	f := false
	return &ports.ToolAnnotations{
		Title:           "Session Search",
		ReadOnlyHint:    true,
		IdempotentHint:  true,
		DestructiveHint: &f,
		OpenWorldHint:   &f,
	}
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("%w: tool arguments must be a JSON object", ports.ErrInvalidInput)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing tokens in tool arguments", ports.ErrInvalidInput)
	}
	return nil
}

func sessionSearchErrSummary(err error) string {
	switch {
	case errors.Is(err, store.ErrMemoryDisabled):
		return "session_search disabled"
	case errors.Is(err, store.ErrPolicyDenied):
		return "session_search denied by policy"
	default:
		return "session_search failed"
	}
}
