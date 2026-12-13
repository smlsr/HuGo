// Package peer implements dual-dialect (PostgreSQL + SQLite) storage for
// CAP-BOT-ROOMS-02 inbound peer governance: bot peer policies, standing grants,
// held peer requests, owner approval cards, and canonical hash-chained audit rows.
package peer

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
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect identifies the target SQL backend.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

var (
	// ErrVersionConflict indicates an optimistic concurrency expected_version mismatch.
	ErrVersionConflict = fmt.Errorf("%w: peer policy version mismatch", ports.ErrConflict)

	// ErrReopenCooldown indicates a denied peer pair attempted to reopen within 24 hours.
	ErrReopenCooldown = fmt.Errorf("%w: peer request reopen cooldown active", ports.ErrConflict)

	// ErrRequestNotPending indicates a peer request is already decided or expired.
	ErrRequestNotPending = fmt.Errorf("%w: peer request is no longer pending", ports.ErrConflict)
)

// BotPeerRow projects a bot's peer policy and owner columns.
type BotPeerRow struct {
	ID                string
	AccountID         string
	Handle            string
	OwnerUserID       string
	PeerInboundMode   string
	PeerMaxPerHour    int
	PeerPolicyVersion int64
}

// PeerGrantRow mirrors table `peer_grants`.
type PeerGrantRow struct {
	ID            string
	AccountID     string
	TargetBotID   string
	PeerKind      string // "bot" | "task"
	PeerID        string
	PeerAddress   string
	PeerAccountID string
	Status        string // "approved" | "blocked" | "revoked"
	Scope         string // "always" | "conversation"
	DMID          string
	DecidedBy     string
	DecidedAt     time.Time
	CreatedAt     time.Time
}

// PeerRequestRow mirrors table `peer_requests`.
type PeerRequestRow struct {
	ID             string
	AccountID      string
	DMID           string
	MessageID      string
	BoardPostID    string
	AssignmentID   string
	FromAddress    string
	FromBotID      string
	FromTaskSlug   string
	FromAccountID  string
	ToAddress      string
	ToBotID        string
	Channel        string
	Intent         string
	Preview        string
	Status         string // "pending" | "approved" | "denied" | "blocked" | "expired"
	Decision       string // "allow_once" | "always_allow" | "deny" | "block"
	RequestVersion int
	ApprovalID     string
	DecidedBy      string
	DecidedAt      *time.Time
	CreatedAt      time.Time
	ExpiresAt      time.Time
}

// AuditRow captures one hash-chained audit event row.
type AuditRow struct {
	AccountID string
	Actor     string
	BotID     string
	RunID     string
	Action    string
	Kind      string
	Target    string
	RuleID    string
	Outcome   string
	At        time.Time
}

func (r AuditRow) toApprovalAuditEvent() approvals.AuditEvent {
	return approvals.AuditEvent{
		AccountID: strings.TrimSpace(r.AccountID),
		At:        r.At,
		Actor:     strings.TrimSpace(r.Actor),
		BotID:     OptionalStringPtr(r.BotID),
		RunID:     OptionalStringPtr(r.RunID),
		Action:    strings.TrimSpace(r.Action),
		Kind:      OptionalStringPtr(r.Kind),
		Target:    OptionalStringPtr(r.Target),
		RuleID:    OptionalStringPtr(r.RuleID),
		Outcome:   strings.TrimSpace(r.Outcome),
	}
}

// Store provides dual-dialect transactional storage for CAP-BOT-ROOMS-02.
type Store struct {
	db       *gorm.DB
	dialect  Dialect
	sqliteMu sync.Mutex // serializes SQLite admission transactions just like Postgres FOR NO KEY UPDATE
}

// New constructs a Store and ensures SQLite tables exist when using DialectSQLite.
func New(db *gorm.DB, dialect Dialect) (*Store, error) {
	if db == nil {
		return nil, errors.New("peer store: db is required")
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

// DB exposes the underlying *gorm.DB for tests and cross-store transactions.
func (s *Store) DB() *gorm.DB { return s.db }

// EnsureSQLiteSchema idempotently ensures 0026 peer tables plus audit_events and approvals exist on SQLite.
func EnsureSQLiteSchema(db *gorm.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS peer_requests (
  id TEXT NOT NULL PRIMARY KEY,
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
  to_bot_id TEXT NOT NULL,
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
  expires_at DATETIME NOT NULL
);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_peer_requests_pending
  ON peer_requests (to_bot_id, from_bot_id, COALESCE(from_task_slug, '')) WHERE status = 'pending';`,
		`CREATE INDEX IF NOT EXISTS idx_peer_requests_account ON peer_requests (account_id, status);`,
		`CREATE TABLE IF NOT EXISTS peer_grants (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  target_bot_id TEXT NOT NULL,
  peer_kind TEXT NOT NULL,
  peer_id TEXT NOT NULL,
  peer_address TEXT NOT NULL,
  peer_account_id TEXT NOT NULL,
  status TEXT NOT NULL,
  scope TEXT NOT NULL,
  dm_id TEXT,
  decided_by TEXT NOT NULL,
  decided_at DATETIME NOT NULL,
  created_at DATETIME NOT NULL
);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_peer_grants_live
  ON peer_grants (target_bot_id, peer_kind, peer_id, COALESCE(dm_id, '')) WHERE status <> 'revoked';`,
		`CREATE INDEX IF NOT EXISTS idx_peer_grants_account ON peer_grants (account_id);`,
		`CREATE TABLE IF NOT EXISTS peer_guard_ledger (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  guard TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  bot_id TEXT,
  detail TEXT NOT NULL DEFAULT '{}',
  tripped_at DATETIME NOT NULL
);`,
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
		`CREATE TABLE IF NOT EXISTS approvals (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  run_id TEXT NOT NULL,
  tool_call_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  summary TEXT NOT NULL,
  detail TEXT NOT NULL,
  status TEXT NOT NULL,
  answer TEXT,
  answered_by TEXT,
  answered_at DATETIME,
  created_at DATETIME NOT NULL
);`,
		`CREATE INDEX IF NOT EXISTS idx_approvals_account_status ON approvals (account_id, status);`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) withTenantTx(ctx context.Context, accountID string, fn func(tx *gorm.DB) error) error {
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

type botPeerScan struct {
	ID                string         `gorm:"column:id"`
	AccountID         string         `gorm:"column:account_id"`
	Handle            sql.NullString `gorm:"column:handle"`
	OwnerUserID       sql.NullString `gorm:"column:owner_user_id"`
	PeerInboundMode   sql.NullString `gorm:"column:peer_inbound_mode"`
	PeerMaxPerHour    sql.NullInt64  `gorm:"column:peer_max_inbound_per_hour"`
	PeerPolicyVersion sql.NullInt64  `gorm:"column:peer_policy_version"`
}

func (r botPeerScan) toRow() BotPeerRow {
	mode := strings.TrimSpace(r.PeerInboundMode.String)
	if mode == "" {
		mode = "approve_requests"
	}
	maxPerHr := int(r.PeerMaxPerHour.Int64)
	if !r.PeerMaxPerHour.Valid || maxPerHr <= 0 {
		maxPerHr = 30
	}
	pv := r.PeerPolicyVersion.Int64
	if !r.PeerPolicyVersion.Valid || pv <= 0 {
		pv = 1
	}
	return BotPeerRow{
		ID:                strings.TrimSpace(r.ID),
		AccountID:         strings.TrimSpace(r.AccountID),
		Handle:            strings.TrimSpace(r.Handle.String),
		OwnerUserID:       strings.TrimSpace(r.OwnerUserID.String),
		PeerInboundMode:   mode,
		PeerMaxPerHour:    maxPerHr,
		PeerPolicyVersion: pv,
	}
}

type grantScan struct {
	ID            string         `gorm:"column:id"`
	AccountID     string         `gorm:"column:account_id"`
	TargetBotID   string         `gorm:"column:target_bot_id"`
	PeerKind      string         `gorm:"column:peer_kind"`
	PeerID        string         `gorm:"column:peer_id"`
	PeerAddress   string         `gorm:"column:peer_address"`
	PeerAccountID string         `gorm:"column:peer_account_id"`
	Status        string         `gorm:"column:status"`
	Scope         string         `gorm:"column:scope"`
	DMID          sql.NullString `gorm:"column:dm_id"`
	DecidedBy     string         `gorm:"column:decided_by"`
	DecidedAt     time.Time      `gorm:"column:decided_at"`
	CreatedAt     time.Time      `gorm:"column:created_at"`
}

func (g grantScan) toRow() PeerGrantRow {
	return PeerGrantRow{
		ID:            strings.TrimSpace(g.ID),
		AccountID:     strings.TrimSpace(g.AccountID),
		TargetBotID:   strings.TrimSpace(g.TargetBotID),
		PeerKind:      strings.TrimSpace(g.PeerKind),
		PeerID:        strings.TrimSpace(g.PeerID),
		PeerAddress:   strings.TrimSpace(g.PeerAddress),
		PeerAccountID: strings.TrimSpace(g.PeerAccountID),
		Status:        strings.TrimSpace(g.Status),
		Scope:         strings.TrimSpace(g.Scope),
		DMID:          strings.TrimSpace(g.DMID.String),
		DecidedBy:     strings.TrimSpace(g.DecidedBy),
		DecidedAt:     g.DecidedAt.UTC(),
		CreatedAt:     g.CreatedAt.UTC(),
	}
}

type reqScan struct {
	ID             string         `gorm:"column:id"`
	AccountID      string         `gorm:"column:account_id"`
	DMID           sql.NullString `gorm:"column:dm_id"`
	MessageID      sql.NullString `gorm:"column:message_id"`
	BoardPostID    sql.NullString `gorm:"column:board_post_id"`
	AssignmentID   sql.NullString `gorm:"column:assignment_id"`
	FromAddress    string         `gorm:"column:from_address"`
	FromBotID      string         `gorm:"column:from_bot_id"`
	FromTaskSlug   sql.NullString `gorm:"column:from_task_slug"`
	FromAccountID  string         `gorm:"column:from_account_id"`
	ToAddress      string         `gorm:"column:to_address"`
	ToBotID        string         `gorm:"column:to_bot_id"`
	Channel        string         `gorm:"column:channel"`
	Intent         sql.NullString `gorm:"column:intent"`
	Preview        string         `gorm:"column:preview"`
	Status         string         `gorm:"column:status"`
	Decision       sql.NullString `gorm:"column:decision"`
	RequestVersion int            `gorm:"column:request_version"`
	ApprovalID     sql.NullString `gorm:"column:approval_id"`
	DecidedBy      sql.NullString `gorm:"column:decided_by"`
	DecidedAt      sql.NullTime   `gorm:"column:decided_at"`
	CreatedAt      time.Time      `gorm:"column:created_at"`
	ExpiresAt      time.Time      `gorm:"column:expires_at"`
}

func (r reqScan) toRow() PeerRequestRow {
	var decAt *time.Time
	if r.DecidedAt.Valid {
		t := r.DecidedAt.Time.UTC()
		decAt = &t
	}
	return PeerRequestRow{
		ID:             strings.TrimSpace(r.ID),
		AccountID:      strings.TrimSpace(r.AccountID),
		DMID:           strings.TrimSpace(r.DMID.String),
		MessageID:      strings.TrimSpace(r.MessageID.String),
		BoardPostID:    strings.TrimSpace(r.BoardPostID.String),
		AssignmentID:   strings.TrimSpace(r.AssignmentID.String),
		FromAddress:    strings.TrimSpace(r.FromAddress),
		FromBotID:      strings.TrimSpace(r.FromBotID),
		FromTaskSlug:   strings.TrimSpace(r.FromTaskSlug.String),
		FromAccountID:  strings.TrimSpace(r.FromAccountID),
		ToAddress:      strings.TrimSpace(r.ToAddress),
		ToBotID:        strings.TrimSpace(r.ToBotID),
		Channel:        strings.TrimSpace(r.Channel),
		Intent:         strings.TrimSpace(r.Intent.String),
		Preview:        r.Preview,
		Status:         strings.TrimSpace(r.Status),
		Decision:       strings.TrimSpace(r.Decision.String),
		RequestVersion: r.RequestVersion,
		ApprovalID:     strings.TrimSpace(r.ApprovalID.String),
		DecidedBy:      strings.TrimSpace(r.DecidedBy.String),
		DecidedAt:      decAt,
		CreatedAt:      r.CreatedAt.UTC(),
		ExpiresAt:      r.ExpiresAt.UTC(),
	}
}

const botPeerSelectCols = `id, account_id, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version`

func (s *Store) loadBotTx(tx *gorm.DB, accountID, botID string, forUpdate bool) (BotPeerRow, error) {
	q := tx.Table("bots").
		Select(botPeerSelectCols).
		Where("account_id = ? AND id = ? AND deleted_at IS NULL", strings.TrimSpace(accountID), strings.TrimSpace(botID))
	if forUpdate && s.dialect == DialectPostgres {
		q = q.Clauses(clause.Locking{Strength: "NO KEY UPDATE"})
	}
	var scan botPeerScan
	if err := q.Take(&scan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return BotPeerRow{}, ports.ErrNotFound
		}
		return BotPeerRow{}, err
	}
	return scan.toRow(), nil
}

// GetBotPolicy returns a bot's peer policy and active (non-revoked) standing grants.
func (s *Store) GetBotPolicy(ctx context.Context, accountID, botID string) (BotPeerRow, []PeerGrantRow, error) {
	var bot BotPeerRow
	var grants []PeerGrantRow
	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		var err error
		bot, err = s.loadBotTx(tx, accountID, botID, false)
		if err != nil {
			return err
		}
		var rows []grantScan
		if err := tx.Table("peer_grants").
			Where("account_id = ? AND target_bot_id = ? AND status <> 'revoked'", strings.TrimSpace(accountID), bot.ID).
			Order("created_at ASC, id ASC").
			Find(&rows).Error; err != nil {
			return err
		}
		grants = make([]PeerGrantRow, 0, len(rows))
		for _, r := range rows {
			grants = append(grants, r.toRow())
		}
		return nil
	})
	return bot, grants, err
}

// PutBotPolicy updates a bot's inbound mode and max_inbound_per_hour with optional CAS version check and audit row.
func (s *Store) PutBotPolicy(
	ctx context.Context,
	accountID, botID, actor, inboundMode string,
	maxInboundPerHour *int,
	expectedVersion *int64,
	now time.Time,
) (BotPeerRow, []PeerGrantRow, error) {
	var bot BotPeerRow
	var grants []PeerGrantRow
	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		cur, err := s.loadBotTx(tx, accountID, botID, true)
		if err != nil {
			return err
		}
		if expectedVersion != nil && cur.PeerPolicyVersion != *expectedVersion {
			return ErrVersionConflict
		}
		newMax := cur.PeerMaxPerHour
		if maxInboundPerHour != nil {
			newMax = *maxInboundPerHour
		}
		newVer := cur.PeerPolicyVersion + 1
		res := tx.Table("bots").
			Where("account_id = ? AND id = ? AND deleted_at IS NULL AND peer_policy_version = ?",
				strings.TrimSpace(accountID), cur.ID, cur.PeerPolicyVersion).
			Updates(map[string]any{
				"peer_inbound_mode":         inboundMode,
				"peer_max_inbound_per_hour": newMax,
				"peer_policy_version":       newVer,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrVersionConflict
		}

		if _, err := AppendAuditEventTx(tx, (AuditRow{
			AccountID: accountID,
			Actor:     actor,
			BotID:     cur.ID,
			Action:    "peer.policy.put",
			Kind:      "peer_policy",
			Target:    cur.ID,
			Outcome:   inboundMode,
			At:        now,
		}).toApprovalAuditEvent()); err != nil {
			return err
		}

		bot = cur
		bot.PeerInboundMode = inboundMode
		bot.PeerMaxPerHour = newMax
		bot.PeerPolicyVersion = newVer

		var rows []grantScan
		if err := tx.Table("peer_grants").
			Where("account_id = ? AND target_bot_id = ? AND status <> 'revoked'", strings.TrimSpace(accountID), cur.ID).
			Order("created_at ASC, id ASC").
			Find(&rows).Error; err != nil {
			return err
		}
		grants = make([]PeerGrantRow, 0, len(rows))
		for _, r := range rows {
			grants = append(grants, r.toRow())
		}
		return nil
	})
	return bot, grants, err
}

// RevokeGrant marks a standing peer grant revoked and writes a canonical hash-chained audit row.
// decidedByUserID must be the raw 26-character user ULID stored in peer_grants.decided_by (char(26)).
func (s *Store) RevokeGrant(ctx context.Context, accountID, botID, grantID, decidedByUserID string, now time.Time) error {
	decidedByUserID = strings.TrimSpace(decidedByUserID)
	if decidedByUserID == "" {
		return fmt.Errorf("%w: decided_by user id is required", ports.ErrInvalidInput)
	}
	return s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		if _, err := s.loadBotTx(tx, accountID, botID, true); err != nil {
			return err
		}
		var g grantScan
		if err := tx.Table("peer_grants").
			Where("account_id = ? AND target_bot_id = ? AND id = ? AND status <> 'revoked'",
				strings.TrimSpace(accountID), strings.TrimSpace(botID), strings.TrimSpace(grantID)).
			Take(&g).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		if err := tx.Table("peer_grants").
			Where("account_id = ? AND id = ?", strings.TrimSpace(accountID), strings.TrimSpace(grantID)).
			Updates(map[string]any{
				"status":     "revoked",
				"decided_by": decidedByUserID,
				"decided_at": now.UTC(),
			}).Error; err != nil {
			return err
		}
		_, err := AppendAuditEventTx(tx, (AuditRow{
			AccountID: accountID,
			Actor:     "user:" + decidedByUserID,
			BotID:     strings.TrimSpace(botID),
			Action:    "peer.grant.revoke",
			Kind:      "peer_grant",
			Target:    strings.TrimSpace(grantID),
			Outcome:   "revoked",
			At:        now,
		}).toApprovalAuditEvent())
		return err
	})
}

// EvaluateAdmissionOutcome describes the transactional admission result inside the store.
type EvaluateAdmissionOutcome struct {
	Decision string          // "deliver" | "hold" | "refuse"
	Reason   string          // "allow_all" | "grant_approved" | "deny_all" | "grant_blocked" | "reopen_cooldown" | "approve_requests" | "cross_account" | "existing_pending"
	Request  *PeerRequestRow // populated when Decision == "hold"
	Created  bool            // true if a new pending peer_request was inserted
	Bot      BotPeerRow
}

// EvaluateAdmissionInput holds all data needed to atomically evaluate and record peer admission.
type EvaluateAdmissionInput struct {
	TargetAccountID string
	TargetBotID     string
	ToAddress       string
	FromAccountID   string
	FromBotID       string
	FromTaskSlug    string
	FromAddress     string
	Channel         string
	Intent          string
	Preview         string
	DMID            string
	MessageID       string
	BoardPostID     string
	AssignmentID    string
	CrossAccount    bool
	Now             time.Time
	TTL             time.Duration
}

// EvaluateAdmission runs inside a row-locked transaction on targetBot:
// expires stale pending requests for the pair, checks deny_all / peer_grants / allow_all,
// writes refusal audit rows fail-closed (and commits before returning refuse outcomes),
// or inserts/returns a single pending peer_request + approval card.
func (s *Store) EvaluateAdmission(ctx context.Context, in EvaluateAdmissionInput) (EvaluateAdmissionOutcome, error) {
	var out EvaluateAdmissionOutcome
	err := s.withTenantTx(ctx, in.TargetAccountID, func(tx *gorm.DB) error {
		bot, err := s.loadBotTx(tx, in.TargetAccountID, in.TargetBotID, true)
		if err != nil {
			return err
		}
		out.Bot = bot

		// 1. deny_all refuses immediately after writing a fail-closed refusal audit row.
		if bot.PeerInboundMode == "deny_all" {
			if _, err := AppendAuditEventTx(tx, (AuditRow{
				AccountID: in.TargetAccountID,
				Actor:     "bot:" + strings.TrimSpace(in.FromBotID),
				BotID:     bot.ID,
				Action:    "peer.admit",
				Kind:      "peer_delivery",
				Target:    in.FromAddress + "->" + in.ToAddress,
				Outcome:   "refused_deny_all",
				At:        in.Now,
			}).toApprovalAuditEvent()); err != nil {
				return err
			}
			out.Decision = "refuse"
			out.Reason = "deny_all"
			return nil
		}

		// 2. Check standing peer_grants (exact task grant or bot-level grant).
		grant, foundGrant, err := findLiveGrantTx(tx, in.TargetAccountID, bot.ID, in.FromBotID, in.FromTaskSlug, in.DMID)
		if err != nil {
			return err
		}
		if foundGrant {
			if grant.Status == "blocked" {
				if _, err := AppendAuditEventTx(tx, (AuditRow{
					AccountID: in.TargetAccountID,
					Actor:     "bot:" + strings.TrimSpace(in.FromBotID),
					BotID:     bot.ID,
					Action:    "peer.admit",
					Kind:      "peer_delivery",
					Target:    in.FromAddress + "->" + in.ToAddress,
					Outcome:   "refused_blocked",
					At:        in.Now,
				}).toApprovalAuditEvent()); err != nil {
					return err
				}
				out.Decision = "refuse"
				out.Reason = "grant_blocked"
				return nil
			}
			if grant.Status == "approved" {
				out.Decision = "deliver"
				out.Reason = "grant_approved"
				return nil
			}
		}

		// 3. allow_all delivers immediately within the same account; cross-account first contact still holds.
		if bot.PeerInboundMode == "allow_all" && !in.CrossAccount {
			out.Decision = "deliver"
			out.Reason = "allow_all"
			return nil
		}

		// 4. Expire any stale pending requests for this (to_bot, from_bot, from_task_slug) triple.
		normSlug := strings.TrimSpace(in.FromTaskSlug)
		var existingPending reqScan
		pendingErr := tx.Table("peer_requests").
			Where("account_id = ? AND to_bot_id = ? AND from_bot_id = ? AND COALESCE(from_task_slug, '') = ? AND status = 'pending'",
				strings.TrimSpace(in.TargetAccountID), bot.ID, strings.TrimSpace(in.FromBotID), normSlug).
			Take(&existingPending).Error
		if pendingErr == nil {
			row := existingPending.toRow()
			if !row.ExpiresAt.After(in.Now.UTC()) {
				// Expire counts as deny; fail closed on concurrent state transition so approval/audit side effects never run on stale rows.
				if err := expirePendingTx(tx, in.TargetAccountID, bot.ID, row, in.Now); err != nil {
					return err
				}
			} else {
				// Single pending request per pair: reuse existing pending request.
				out.Decision = "hold"
				out.Reason = "existing_pending"
				out.Request = &row
				out.Created = false
				return nil
			}
		} else if !errors.Is(pendingErr, gorm.ErrRecordNotFound) {
			return pendingErr
		}

		// 5. Check prior denied/expired requests for 24h reopen cooldown & request_version increment.
		var latestPrior reqScan
		reqVersion := 1
		priorErr := tx.Table("peer_requests").
			Where("account_id = ? AND to_bot_id = ? AND from_bot_id = ? AND COALESCE(from_task_slug, '') = ?",
				strings.TrimSpace(in.TargetAccountID), bot.ID, strings.TrimSpace(in.FromBotID), normSlug).
			Order("request_version DESC, created_at DESC").
			Take(&latestPrior).Error
		if priorErr == nil {
			prior := latestPrior.toRow()
			if prior.Status == "denied" || prior.Status == "expired" {
				refTime := prior.CreatedAt
				if prior.DecidedAt != nil {
					refTime = *prior.DecidedAt
				}
				if in.Now.UTC().Sub(refTime) < 24*time.Hour {
					if _, err := AppendAuditEventTx(tx, (AuditRow{
						AccountID: in.TargetAccountID,
						Actor:     "bot:" + strings.TrimSpace(in.FromBotID),
						BotID:     bot.ID,
						Action:    "peer.admit",
						Kind:      "peer_delivery",
						Target:    in.FromAddress + "->" + in.ToAddress,
						Outcome:   "refused_reopen_cooldown",
						At:        in.Now,
					}).toApprovalAuditEvent()); err != nil {
						return err
					}
					// Return nil so lazy expiry and refusal audit commit; caller maps to ErrPeerRefused.
					out.Decision = "refuse"
					out.Reason = "reopen_cooldown"
					return nil
				}
			}
			reqVersion = prior.RequestVersion + 1
		} else if !errors.Is(priorErr, gorm.ErrRecordNotFound) {
			return priorErr
		}

		// 6. Create owner approval card (approvals row) + held peer_request row.
		reqID := corestore.NewULID()
		expiresAt := in.Now.UTC().Add(in.TTL)
		preview := truncatePreview(in.Preview, 280)

		approvalID, err := s.createLinkedApprovalTx(tx, in.TargetAccountID, bot.ID, reqID, in.FromAddress, in.ToAddress, in.Channel, preview, in.Now)
		if err != nil {
			return err
		}

		rowMap := map[string]any{
			"id":              reqID,
			"account_id":      strings.TrimSpace(in.TargetAccountID),
			"dm_id":           nullIfEmpty(in.DMID),
			"message_id":      nullIfEmpty(in.MessageID),
			"board_post_id":   nullIfEmpty(in.BoardPostID),
			"assignment_id":   nullIfEmpty(in.AssignmentID),
			"from_address":    in.FromAddress,
			"from_bot_id":     strings.TrimSpace(in.FromBotID),
			"from_task_slug":  nullIfEmpty(normSlug),
			"from_account_id": strings.TrimSpace(in.FromAccountID),
			"to_address":      in.ToAddress,
			"to_bot_id":       bot.ID,
			"channel":         in.Channel,
			"intent":          nullIfEmpty(in.Intent),
			"preview":         preview,
			"status":          "pending",
			"request_version": reqVersion,
			"approval_id":     nullIfEmpty(approvalID),
			"created_at":      in.Now.UTC(),
			"expires_at":      expiresAt,
		}
		if err := tx.Table("peer_requests").Create(rowMap).Error; err != nil {
			return err
		}

		created := PeerRequestRow{
			ID:             reqID,
			AccountID:      strings.TrimSpace(in.TargetAccountID),
			DMID:           strings.TrimSpace(in.DMID),
			MessageID:      strings.TrimSpace(in.MessageID),
			BoardPostID:    strings.TrimSpace(in.BoardPostID),
			AssignmentID:   strings.TrimSpace(in.AssignmentID),
			FromAddress:    in.FromAddress,
			FromBotID:      strings.TrimSpace(in.FromBotID),
			FromTaskSlug:   normSlug,
			FromAccountID:  strings.TrimSpace(in.FromAccountID),
			ToAddress:      in.ToAddress,
			ToBotID:        bot.ID,
			Channel:        in.Channel,
			Intent:         strings.TrimSpace(in.Intent),
			Preview:        preview,
			Status:         "pending",
			RequestVersion: reqVersion,
			ApprovalID:     approvalID,
			CreatedAt:      in.Now.UTC(),
			ExpiresAt:      expiresAt,
		}
		out.Decision = "hold"
		if in.CrossAccount {
			out.Reason = "cross_account"
		} else {
			out.Reason = "approve_requests"
		}
		out.Request = &created
		out.Created = true
		return nil
	})
	return out, err
}

// GetPeerRequest fetches one peer request scoped to accountID.
func (s *Store) GetPeerRequest(ctx context.Context, accountID, requestID string) (PeerRequestRow, error) {
	var out PeerRequestRow
	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		var scan reqScan
		if err := tx.Table("peer_requests").
			Where("account_id = ? AND id = ?", strings.TrimSpace(accountID), strings.TrimSpace(requestID)).
			Take(&scan).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		out = scan.toRow()
		return nil
	})
	return out, err
}

// GetPeerRequestByApprovalID fetches the peer request linked to approvalID in accountID.
func (s *Store) GetPeerRequestByApprovalID(ctx context.Context, accountID, approvalID string) (PeerRequestRow, error) {
	var out PeerRequestRow
	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		var scan reqScan
		if err := tx.Table("peer_requests").
			Where("account_id = ? AND approval_id = ?", strings.TrimSpace(accountID), strings.TrimSpace(approvalID)).
			Take(&scan).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		out = scan.toRow()
		return nil
	})
	return out, err
}

// ListPeerRequests lists peer requests for botID in accountID (expiring stale pending rows first).
func (s *Store) ListPeerRequests(ctx context.Context, accountID, botID, statusFilter string, now time.Time, limit int) ([]PeerRequestRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []PeerRequestRow
	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		if _, err := s.loadBotTx(tx, accountID, botID, false); err != nil {
			return err
		}
		// Lazy expiry of past-due pending rows for this bot, using row.expires_at for decided_at.
		var stale []reqScan
		if err := tx.Table("peer_requests").
			Where("account_id = ? AND to_bot_id = ? AND status = 'pending' AND expires_at <= ?",
				strings.TrimSpace(accountID), strings.TrimSpace(botID), now.UTC()).
			Find(&stale).Error; err != nil {
			return err
		}
		for _, r := range stale {
			row := r.toRow()
			res := tx.Table("peer_requests").
				Where("account_id = ? AND id = ? AND status = 'pending'", strings.TrimSpace(accountID), row.ID).
				Updates(map[string]any{
					"status":     "expired",
					"decision":   "deny",
					"decided_at": row.ExpiresAt,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				if err := markLinkedApprovalTx(tx, accountID, row.ApprovalID, "expired", "deny", "", row.ExpiresAt); err != nil {
					return err
				}
				if _, err := AppendAuditEventTx(tx, (AuditRow{
					AccountID: accountID,
					Actor:     "system:expiry",
					BotID:     row.ToBotID,
					Action:    "peer.request.expire",
					Kind:      "peer_request",
					Target:    row.ID,
					Outcome:   "expired",
					At:        now,
				}).toApprovalAuditEvent()); err != nil {
					return err
				}
			}
		}

		q := tx.Table("peer_requests").
			Where("account_id = ? AND to_bot_id = ?", strings.TrimSpace(accountID), strings.TrimSpace(botID))
		if st := strings.TrimSpace(statusFilter); st != "" {
			q = q.Where("status = ?", st)
		}
		var rows []reqScan
		if err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
			return err
		}
		out = make([]PeerRequestRow, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.toRow())
		}
		return nil
	})
	return out, err
}

// DecidePeerRequest transitions a pending peer request and optionally creates a standing peer grant.
// Lock order: unlocked read for to_bot_id -> lock target bot -> FOR UPDATE re-read of request ->
// conditional UPDATE ... WHERE status='pending'. Lazy expiry commits before returning ErrRequestNotPending.
// decidedByUserID must be the raw 26-character user ULID stored in peer_requests.decided_by and peer_grants.decided_by.
func (s *Store) DecidePeerRequest(
	ctx context.Context,
	accountID, requestID, decision, decidedByUserID string,
	now time.Time,
	authorizeTarget func(bot BotPeerRow) error,
) (PeerRequestRow, *PeerGrantRow, error) {
	decidedByUserID = strings.TrimSpace(decidedByUserID)
	if decidedByUserID == "" {
		return PeerRequestRow{}, nil, fmt.Errorf("%w: decided_by user id is required", ports.ErrInvalidInput)
	}

	var updated PeerRequestRow
	var createdGrant *PeerGrantRow
	var lazyExpired bool

	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		// 1. Unlocked read to locate to_bot_id so we can lock bot before request (matching EvaluateAdmission lock order).
		var targetRef struct {
			ToBotID string `gorm:"column:to_bot_id"`
		}
		if err := tx.Table("peer_requests").
			Select("to_bot_id").
			Where("account_id = ? AND id = ?", strings.TrimSpace(accountID), strings.TrimSpace(requestID)).
			Take(&targetRef).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}

		// 2. Lock target bot FIRST.
		bot, err := s.loadBotTx(tx, accountID, strings.TrimSpace(targetRef.ToBotID), true)
		if err != nil {
			return err
		}
		if authorizeTarget != nil {
			if err := authorizeTarget(bot); err != nil {
				return err
			}
		}

		// 3. Re-read peer_requests row WITH FOR UPDATE lock.
		reqQuery := tx.Table("peer_requests").
			Where("account_id = ? AND id = ?", strings.TrimSpace(accountID), strings.TrimSpace(requestID))
		if s.dialect == DialectPostgres {
			reqQuery = reqQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var scan reqScan
		if err := reqQuery.Take(&scan).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		row := scan.toRow()
		if row.Status != "pending" {
			return ErrRequestNotPending
		}

		// 4. Lazy expiry check: persist expiry & commit, then return ErrRequestNotPending outside tx.
		if !row.ExpiresAt.After(now.UTC()) {
			res := tx.Table("peer_requests").
				Where("account_id = ? AND id = ? AND status = 'pending'", strings.TrimSpace(accountID), row.ID).
				Updates(map[string]any{
					"status":     "expired",
					"decision":   "deny",
					"decided_at": row.ExpiresAt,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				if err := markLinkedApprovalTx(tx, accountID, row.ApprovalID, "expired", "deny", "", row.ExpiresAt); err != nil {
					return err
				}
				if _, err := AppendAuditEventTx(tx, (AuditRow{
					AccountID: accountID,
					Actor:     "system:expiry",
					BotID:     row.ToBotID,
					Action:    "peer.request.expire",
					Kind:      "peer_request",
					Target:    row.ID,
					Outcome:   "expired",
					At:        now,
				}).toApprovalAuditEvent()); err != nil {
					return err
				}
			}
			lazyExpired = true
			return nil
		}

		var newStatus string
		var approvalStatus, approvalAnswer string
		switch decision {
		case "allow_once":
			newStatus = "approved"
			approvalStatus = "approved"
			approvalAnswer = "allow_once"
		case "always_allow":
			newStatus = "approved"
			approvalStatus = "approved"
			approvalAnswer = "allow_always"
		case "deny":
			newStatus = "denied"
			approvalStatus = "denied"
			approvalAnswer = "deny"
		case "block":
			newStatus = "blocked"
			approvalStatus = "denied"
			approvalAnswer = "deny"
		default:
			return fmt.Errorf("%w: invalid peer request decision %q", ports.ErrInvalidInput, decision)
		}

		decNow := now.UTC()
		res := tx.Table("peer_requests").
			Where("account_id = ? AND id = ? AND status = 'pending'", strings.TrimSpace(accountID), row.ID).
			Updates(map[string]any{
				"status":     newStatus,
				"decision":   decision,
				"decided_by": decidedByUserID,
				"decided_at": decNow,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrRequestNotPending
		}

		if err := markLinkedApprovalTx(tx, accountID, row.ApprovalID, approvalStatus, approvalAnswer, decidedByUserID, decNow); err != nil {
			return err
		}

		// Upsert standing peer_grants row on always_allow or block.
		if decision == "always_allow" || decision == "block" {
			grantStatus := "approved"
			if decision == "block" {
				grantStatus = "blocked"
			}
			peerKind := "bot"
			peerID := row.FromBotID
			if row.FromTaskSlug != "" {
				peerKind = "task"
				peerID = row.FromBotID + "/" + row.FromTaskSlug
			}
			if err := tx.Table("peer_grants").
				Where("account_id = ? AND target_bot_id = ? AND peer_kind = ? AND peer_id = ? AND COALESCE(dm_id, '') = '' AND status <> 'revoked'",
					strings.TrimSpace(accountID), row.ToBotID, peerKind, peerID).
				Updates(map[string]any{
					"status":     "revoked",
					"decided_by": decidedByUserID,
					"decided_at": decNow,
				}).Error; err != nil {
				return err
			}

			grantID := corestore.NewULID()
			if err := tx.Table("peer_grants").Create(map[string]any{
				"id":              grantID,
				"account_id":      strings.TrimSpace(accountID),
				"target_bot_id":   row.ToBotID,
				"peer_kind":       peerKind,
				"peer_id":         peerID,
				"peer_address":    row.FromAddress,
				"peer_account_id": row.FromAccountID,
				"status":          grantStatus,
				"scope":           "always",
				"dm_id":           nil,
				"decided_by":      decidedByUserID,
				"decided_at":      decNow,
				"created_at":      decNow,
			}).Error; err != nil {
				return err
			}
			createdGrant = &PeerGrantRow{
				ID:            grantID,
				AccountID:     strings.TrimSpace(accountID),
				TargetBotID:   row.ToBotID,
				PeerKind:      peerKind,
				PeerID:        peerID,
				PeerAddress:   row.FromAddress,
				PeerAccountID: row.FromAccountID,
				Status:        grantStatus,
				Scope:         "always",
				DecidedBy:     decidedByUserID,
				DecidedAt:     decNow,
				CreatedAt:     decNow,
			}
		}

		if _, err := AppendAuditEventTx(tx, (AuditRow{
			AccountID: accountID,
			Actor:     "user:" + decidedByUserID,
			BotID:     row.ToBotID,
			Action:    "peer.request.decide",
			Kind:      "peer_request",
			Target:    row.ID,
			Outcome:   decision,
			At:        decNow,
		}).toApprovalAuditEvent()); err != nil {
			return err
		}

		row.Status = newStatus
		row.Decision = decision
		row.DecidedBy = decidedByUserID
		row.DecidedAt = &decNow
		updated = row
		return nil
	})
	if err != nil {
		return PeerRequestRow{}, nil, err
	}
	if lazyExpired {
		return PeerRequestRow{}, nil, ErrRequestNotPending
	}
	return updated, createdGrant, nil
}

// ExpirePendingRequests expires all pending peer requests whose expires_at <= now across accountID
// and returns the expired rows so callers can emit peer.request.decided events.
func (s *Store) ExpirePendingRequests(ctx context.Context, accountID string, now time.Time) ([]PeerRequestRow, error) {
	var expired []PeerRequestRow
	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		var rows []reqScan
		if err := tx.Table("peer_requests").
			Where("account_id = ? AND status = 'pending' AND expires_at <= ?", strings.TrimSpace(accountID), now.UTC()).
			Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, r := range rows {
			row := r.toRow()
			decAt := row.ExpiresAt
			res := tx.Table("peer_requests").
				Where("account_id = ? AND id = ? AND status = 'pending'", strings.TrimSpace(accountID), row.ID).
				Updates(map[string]any{
					"status":     "expired",
					"decision":   "deny",
					"decided_at": decAt,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				continue
			}
			if err := markLinkedApprovalTx(tx, accountID, row.ApprovalID, "expired", "deny", "", decAt); err != nil {
				return err
			}
			if _, err := AppendAuditEventTx(tx, (AuditRow{
				AccountID: accountID,
				Actor:     "system:expiry",
				BotID:     row.ToBotID,
				Action:    "peer.request.expire",
				Kind:      "peer_request",
				Target:    row.ID,
				Outcome:   "expired",
				At:        now,
			}).toApprovalAuditEvent()); err != nil {
				return err
			}
			row.Status = "expired"
			row.Decision = "deny"
			row.DecidedAt = &decAt
			expired = append(expired, row)
		}
		return nil
	})
	return expired, err
}

// RecordAudit writes a standalone canonical hash-chained audit row (e.g., untrusted actor denial).
func (s *Store) RecordAudit(ctx context.Context, row AuditRow) error {
	return s.withTenantTx(ctx, row.AccountID, func(tx *gorm.DB) error {
		_, err := AppendAuditEventTx(tx, row.toApprovalAuditEvent())
		return err
	})
}

func findLiveGrantTx(tx *gorm.DB, accountID, targetBotID, fromBotID, fromTaskSlug, dmID string) (PeerGrantRow, bool, error) {
	var rows []grantScan
	peerIDs := []string{strings.TrimSpace(fromBotID)}
	if slug := strings.TrimSpace(fromTaskSlug); slug != "" {
		peerIDs = append(peerIDs, strings.TrimSpace(fromBotID)+"/"+slug)
	}
	if err := tx.Table("peer_grants").
		Where("account_id = ? AND target_bot_id = ? AND peer_id IN ? AND status <> 'revoked'",
			strings.TrimSpace(accountID), strings.TrimSpace(targetBotID), peerIDs).
		Order("created_at DESC").
		Find(&rows).Error; err != nil {
		return PeerGrantRow{}, false, err
	}
	// Blocked always wins over approved; otherwise prefer task-specific or matching scope.
	var best *PeerGrantRow
	for _, r := range rows {
		g := r.toRow()
		if g.Scope == "conversation" && g.DMID != "" && g.DMID != strings.TrimSpace(dmID) {
			continue
		}
		if g.Status == "blocked" {
			return g, true, nil
		}
		if best == nil {
			cp := g
			best = &cp
		}
	}
	if best == nil {
		return PeerGrantRow{}, false, nil
	}
	return *best, true, nil
}

func (s *Store) createLinkedApprovalTx(tx *gorm.DB, accountID, botID, requestID, fromAddr, toAddr, channel, preview string, now time.Time) (string, error) {
	var runRow struct {
		ID string `gorm:"column:id"`
	}
	err := tx.Table("runs").
		Select("id").
		Where("account_id = ? AND bot_id = ?", strings.TrimSpace(accountID), strings.TrimSpace(botID)).
		Order("started_at DESC, id DESC").
		Take(&runRow).Error
	runID := strings.TrimSpace(runRow.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) || runID == "" {
		convID := corestore.NewULID()
		runID = corestore.NewULID()
		if cErr := tx.Table("conversations").Create(map[string]any{
			"id":         convID,
			"account_id": strings.TrimSpace(accountID),
			"bot_id":     strings.TrimSpace(botID),
			"kind":       "direct",
			"title":      "Peer governance",
			"created_at": now.UTC(),
		}).Error; cErr != nil {
			return "", fmt.Errorf("peer: create approval conversation: %w", cErr)
		}
		if rErr := tx.Table("runs").Create(map[string]any{
			"id":              runID,
			"account_id":      strings.TrimSpace(accountID),
			"bot_id":          strings.TrimSpace(botID),
			"conversation_id": convID,
			"origin":          "peer",
			"status":          "waiting_approval",
			"fence":           1,
			"started_at":      now.UTC(),
		}).Error; rErr != nil {
			return "", fmt.Errorf("peer: create approval run: %w", rErr)
		}
	} else if err != nil {
		return "", fmt.Errorf("peer: lookup bot run for approval: %w", err)
	}

	approvalID := corestore.NewULID()
	detailBytes, err := json.Marshal(map[string]any{
		"peer_request_id": requestID,
		"from_address":    fromAddr,
		"to_address":      toAddr,
		"channel":         channel,
		"preview":         preview,
		"untrusted":       true,
	})
	if err != nil {
		return "", fmt.Errorf("peer: marshal approval detail: %w", err)
	}
	var detailVal any = string(detailBytes)
	if s.dialect == DialectPostgres {
		detailVal = gorm.Expr("?::jsonb", string(detailBytes))
	}
	summary := fmt.Sprintf("Peer request from %s to %s (%s)", fromAddr, toAddr, channel)
	if err := tx.Table("approvals").Create(map[string]any{
		"id":           approvalID,
		"account_id":   strings.TrimSpace(accountID),
		"run_id":       runID,
		"tool_call_id": requestID,
		"kind":         "peer_request",
		"summary":      summary,
		"detail":       detailVal,
		"status":       "open",
		"created_at":   now.UTC(),
	}).Error; err != nil {
		return "", fmt.Errorf("peer: create linked approval: %w", err)
	}
	return approvalID, nil
}

func markLinkedApprovalTx(tx *gorm.DB, accountID, approvalID, status, answer, answeredByUserID string, now time.Time) error {
	if strings.TrimSpace(approvalID) == "" {
		return nil
	}
	st := "answered"
	if status == "expired" {
		st = "expired"
	}
	return tx.Table("approvals").
		Where("account_id = ? AND id = ? AND status = 'open'", strings.TrimSpace(accountID), strings.TrimSpace(approvalID)).
		Updates(map[string]any{
			"status":      st,
			"answer":      answer,
			"answered_by": nullIfEmpty(answeredByUserID),
			"answered_at": now.UTC(),
		}).Error
}

// RebindRequestDM repoints peer_requests created against a tentative DM id that
// lost the OpenOrGetDMWithID pair race to the canonical DM id.
func (s *Store) RebindRequestDM(ctx context.Context, accountID, tentativeDMID, canonicalDMID string) error {
	tentativeDMID = strings.TrimSpace(tentativeDMID)
	canonicalDMID = strings.TrimSpace(canonicalDMID)
	if tentativeDMID == "" || canonicalDMID == "" || tentativeDMID == canonicalDMID {
		return nil
	}
	return s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		return tx.Table("peer_requests").
			Where("account_id = ? AND dm_id = ?", strings.TrimSpace(accountID), tentativeDMID).
			Update("dm_id", canonicalDMID).Error
	})
}

// expirePendingTx atomically transitions a stale pending peer_request to expired
// inside tx, failing closed with ports.ErrConflict when another writer already
// transitioned the row so linked approvals and audit events are never mutated.
func expirePendingTx(tx *gorm.DB, targetAccountID, botID string, row PeerRequestRow, now time.Time) error {
	acct := strings.TrimSpace(targetAccountID)
	res := tx.Table("peer_requests").
		Where("account_id = ? AND id = ? AND status = 'pending'", acct, row.ID).
		Updates(map[string]any{
			"status":     "expired",
			"decision":   "deny",
			"decided_at": row.ExpiresAt,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: peer request %s changed concurrently", ports.ErrConflict, row.ID)
	}
	if err := markLinkedApprovalTx(tx, acct, row.ApprovalID, "expired", "deny", "", row.ExpiresAt); err != nil {
		return err
	}
	if _, err := AppendAuditEventTx(tx, (AuditRow{
		AccountID: acct,
		Actor:     "system:expiry",
		BotID:     botID,
		Action:    "peer.request.expire",
		Kind:      "peer_request",
		Target:    row.ID,
		Outcome:   "expired",
		At:        now,
	}).toApprovalAuditEvent()); err != nil {
		return err
	}
	return nil
}

func truncatePreview(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxChars {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	return string(runes[:maxChars])
}

func nullIfEmpty(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return s
}
