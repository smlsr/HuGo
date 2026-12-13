// Package dms implements dual-dialect (PostgreSQL + SQLite) storage for
// CAP-BOT-ROOMS-03 1:1 agent-to-agent direct_message conversations, canonical
// pair_key participant rows, and DM message persistence.
package dms

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect identifies the target SQL backend.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

// ParticipantRow mirrors `conversation_participants`.
type ParticipantRow struct {
	ConversationID       string
	AccountID            string
	ParticipantKind      string // "bot" | "task" | "user"
	ParticipantID        string
	ParticipantBotID     string
	ParticipantAccountID string
	Address              string
	TaskSlug             string
	Role                 string // "initiator" | "recipient"
	PairKey              string
	Hop                  int
	Status               string // "pending" | "open" | "paused" | "closed" | "refused"
	CreatedAt            time.Time
}

// DMRow projects a 1:1 direct_message conversation with its two endpoints.
type DMRow struct {
	ID            string
	AccountID     string
	PairKey       string
	Initiator     ParticipantRow
	Recipient     ParticipantRow
	Status        string
	CrossAccount  bool
	Hop           int
	MessageCount  int
	LastMessageAt *time.Time
	CreatedAt     time.Time
	ClosedAt      *time.Time
}

// ArtifactRefRow holds one content-addressed artifact reference attached to a DM message.
type ArtifactRefRow struct {
	BlobID    string `json:"blob_id,omitempty"`
	SHA256    string `json:"sha256"`
	Filename  string `json:"filename,omitempty"`
	MimeType  string `json:"mime_type,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

// MessageRow represents one DM entry persisted in `messages`.
type MessageRow struct {
	ID            string
	DMID          string
	AccountID     string
	FromAddress   string
	ToAddress     string
	Intent        string
	Text          string
	Data          map[string]any
	ArtifactRefs  []ArtifactRefRow
	Reply         string
	Hop           int
	Tainted       bool
	Delivery      string // "delivered" | "held" | "refused"
	PeerRequestID string
	CreatedAt     time.Time
}

type dmMessageEnvelope struct {
	FromAddress   string           `json:"from_address"`
	ToAddress     string           `json:"to_address"`
	Intent        string           `json:"intent,omitempty"`
	Text          string           `json:"text"`
	Data          map[string]any   `json:"data,omitempty"`
	ArtifactRefs  []ArtifactRefRow `json:"artifact_refs,omitempty"`
	Reply         string           `json:"reply,omitempty"`
	Hop           int              `json:"hop"`
	Tainted       bool             `json:"tainted"`
	Delivery      string           `json:"delivery"`
	PeerRequestID string           `json:"peer_request_id,omitempty"`
}

type dmTitleMeta struct {
	PairKey      string `json:"pair_key"`
	InitAddress  string `json:"init_address"`
	InitTaskSlug string `json:"init_task_slug,omitempty"`
	RecAddress   string `json:"rec_address"`
	RecTaskSlug  string `json:"rec_task_slug,omitempty"`
	ClosedAt     string `json:"closed_at,omitempty"`
	CloseReason  string `json:"close_reason,omitempty"`
}

// CanonicalPairKey returns a deterministic, order-independent key for an unordered pair of endpoints
// so `@a -> @b` and `@b -> @a` always map to the same single DM conversation (D-085).
func CanonicalPairKey(aAccountID, aBotID, aTaskSlug, bAccountID, bBotID, bTaskSlug string) string {
	epA := canonicalEndpointKey(aAccountID, aBotID, aTaskSlug)
	epB := canonicalEndpointKey(bAccountID, bBotID, bTaskSlug)
	parts := []string{epA, epB}
	sort.Strings(parts)
	return parts[0] + "<->" + parts[1]
}

func canonicalEndpointKey(accountID, botID, taskSlug string) string {
	base := strings.TrimSpace(accountID) + ":" + strings.TrimSpace(botID)
	if slug := strings.ToLower(strings.TrimSpace(taskSlug)); slug != "" {
		return base + "/" + slug
	}
	return base
}

// Store provides dual-dialect transactional storage for CAP-BOT-ROOMS-03 direct messages.
type Store struct {
	db       *gorm.DB
	dialect  Dialect
	sqliteMu sync.Mutex
}

// New constructs a DM Store and ensures SQLite tables exist when DialectSQLite is used.
func New(db *gorm.DB, dialect Dialect) (*Store, error) {
	if db == nil {
		return nil, errors.New("dms store: db is required")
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

// EnsureSQLiteSchema idempotently creates conversation_participants on SQLite.
func EnsureSQLiteSchema(db *gorm.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS conversation_participants (
  conversation_id TEXT NOT NULL,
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
);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_conversation_participants_pair
  ON conversation_participants (pair_key, role);`,
		`CREATE INDEX IF NOT EXISTS idx_conversation_participants_account ON conversation_participants (account_id);`,
		`CREATE INDEX IF NOT EXISTS idx_conversation_participants_bot ON conversation_participants (participant_bot_id);`,
	}
	for _, stmt := range stmts {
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

// EndpointInput describes one participant of a DM.
type EndpointInput struct {
	AccountID string
	BotID     string
	TaskSlug  string
	Address   string
}

func (e EndpointInput) kindAndID() (string, string) {
	if slug := strings.ToLower(strings.TrimSpace(e.TaskSlug)); slug != "" {
		return "task", strings.TrimSpace(e.BotID) + "/" + slug
	}
	return "bot", strings.TrimSpace(e.BotID)
}

// FindDMByPairKey returns an existing DM matching pairKey if one exists.
// Returns (DMRow{}, false, nil) when no DM exists for that pair yet.
func (s *Store) FindDMByPairKey(ctx context.Context, callerAccountID, pairKey string) (DMRow, bool, error) {
	var out DMRow
	var found bool
	err := s.withTx(ctx, callerAccountID, func(tx *gorm.DB) error {
		var existing struct {
			ConversationID string `gorm:"column:conversation_id"`
		}
		err := tx.Table("conversation_participants").
			Select("conversation_id").
			Where("pair_key = ?", strings.TrimSpace(pairKey)).
			Limit(1).
			Take(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		dm, err := s.loadDMTx(tx, callerAccountID, strings.TrimSpace(existing.ConversationID))
		if err != nil {
			return err
		}
		out = dm
		found = true
		return nil
	})
	return out, found, err
}

// OpenOrGetDM finds an existing DM for the unordered pair (initiator, recipient) or creates a new one.
// Returns the DMRow and whether it was newly created.
func (s *Store) OpenOrGetDM(
	ctx context.Context,
	accountID string,
	initiator, recipient EndpointInput,
	initialStatus string,
	now time.Time,
) (DMRow, bool, error) {
	return s.OpenOrGetDMWithID(ctx, accountID, "", initiator, recipient, initialStatus, now)
}

// OpenOrGetDMWithID finds an existing DM for the unordered pair (initiator, recipient) or creates
// a new one using preAllocatedDMID (generating one when empty). Concurrent pair-creation races on
// `(pair_key, role)` are resolved via ON CONFLICT DO NOTHING followed by a re-select.
func (s *Store) OpenOrGetDMWithID(
	ctx context.Context,
	accountID string,
	preAllocatedDMID string,
	initiator, recipient EndpointInput,
	initialStatus string,
	now time.Time,
) (DMRow, bool, error) {
	pairKey := CanonicalPairKey(
		initiator.AccountID, initiator.BotID, initiator.TaskSlug,
		recipient.AccountID, recipient.BotID, recipient.TaskSlug,
	)
	if initialStatus == "" {
		initialStatus = "open"
	}
	now = now.UTC().Truncate(time.Microsecond)

	var out DMRow
	var created bool

	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		// Look up by canonical pair_key across conversation_participants.
		var existing struct {
			ConversationID string `gorm:"column:conversation_id"`
		}
		findErr := tx.Table("conversation_participants").
			Select("conversation_id").
			Where("pair_key = ?", pairKey).
			Limit(1).
			Take(&existing).Error
		if findErr == nil && strings.TrimSpace(existing.ConversationID) != "" {
			dm, err := s.loadDMTx(tx, accountID, strings.TrimSpace(existing.ConversationID))
			if err != nil {
				return err
			}
			out = dm
			created = false
			return nil
		}
		if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}

		dmID := strings.TrimSpace(preAllocatedDMID)
		if dmID == "" {
			dmID = corestore.NewULID()
		}
		metaBytes, err := json.Marshal(dmTitleMeta{
			PairKey:      pairKey,
			InitAddress:  initiator.Address,
			InitTaskSlug: strings.ToLower(strings.TrimSpace(initiator.TaskSlug)),
			RecAddress:   recipient.Address,
			RecTaskSlug:  strings.ToLower(strings.TrimSpace(recipient.TaskSlug)),
		})
		if err != nil {
			return err
		}
		if err := tx.Table("conversations").Create(map[string]any{
			"id":         dmID,
			"account_id": strings.TrimSpace(accountID),
			"bot_id":     strings.TrimSpace(recipient.BotID),
			"kind":       "direct_message",
			"title":      string(metaBytes),
			"created_at": now,
		}).Error; err != nil {
			return err
		}

		initKind, initID := initiator.kindAndID()
		recKind, recID := recipient.kindAndID()

		initRes := tx.Clauses(clause.OnConflict{DoNothing: true}).
			Table("conversation_participants").Create(map[string]any{
			"conversation_id":        dmID,
			"account_id":             strings.TrimSpace(accountID),
			"participant_kind":       initKind,
			"participant_id":         initID,
			"participant_bot_id":     strings.TrimSpace(initiator.BotID),
			"participant_account_id": strings.TrimSpace(initiator.AccountID),
			"role":                   "initiator",
			"pair_key":               pairKey,
			"hop":                    0,
			"status":                 initialStatus,
			"created_at":             now,
		})
		if initRes.Error != nil {
			return initRes.Error
		}
		if initRes.RowsAffected == 0 {
			// Concurrent transaction won the (pair_key, role) race; clean up our unused conversation row and reload winner.
			if delErr := tx.Table("conversations").Where("id = ?", dmID).Delete(nil).Error; delErr != nil {
				return delErr
			}
			var winner struct {
				ConversationID string `gorm:"column:conversation_id"`
			}
			if err := tx.Table("conversation_participants").
				Select("conversation_id").
				Where("pair_key = ?", pairKey).
				Limit(1).
				Take(&winner).Error; err != nil {
				return err
			}
			dm, err := s.loadDMTx(tx, accountID, strings.TrimSpace(winner.ConversationID))
			if err != nil {
				return err
			}
			out = dm
			created = false
			return nil
		}

		recRes := tx.Clauses(clause.OnConflict{DoNothing: true}).
			Table("conversation_participants").Create(map[string]any{
			"conversation_id":        dmID,
			"account_id":             strings.TrimSpace(accountID),
			"participant_kind":       recKind,
			"participant_id":         recID,
			"participant_bot_id":     strings.TrimSpace(recipient.BotID),
			"participant_account_id": strings.TrimSpace(recipient.AccountID),
			"role":                   "recipient",
			"pair_key":               pairKey,
			"hop":                    0,
			"status":                 initialStatus,
			"created_at":             now,
		})
		if recRes.Error != nil {
			return recRes.Error
		}
		if recRes.RowsAffected == 0 {
			if delErr := tx.Table("conversation_participants").Where("conversation_id = ?", dmID).Delete(nil).Error; delErr != nil {
				return delErr
			}
			if delErr := tx.Table("conversations").Where("id = ?", dmID).Delete(nil).Error; delErr != nil {
				return delErr
			}
			var winner struct {
				ConversationID string `gorm:"column:conversation_id"`
			}
			if err := tx.Table("conversation_participants").
				Select("conversation_id").
				Where("pair_key = ?", pairKey).
				Limit(1).
				Take(&winner).Error; err != nil {
				return err
			}
			dm, err := s.loadDMTx(tx, accountID, strings.TrimSpace(winner.ConversationID))
			if err != nil {
				return err
			}
			out = dm
			created = false
			return nil
		}

		dm, err := s.loadDMTx(tx, accountID, dmID)
		if err != nil {
			return err
		}
		out = dm
		created = true
		return nil
	})
	return out, created, err
}

// AppendMessage persists one DM message and updates conversation_participants hop/status.
func (s *Store) AppendMessage(ctx context.Context, accountID, dmID string, msg MessageRow, newDMStatus string) (MessageRow, DMRow, error) {
	var savedMsg MessageRow
	var updatedDM DMRow

	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		if _, err := s.loadDMTx(tx, accountID, dmID); err != nil {
			return err
		}
		msgID := strings.TrimSpace(msg.ID)
		if msgID == "" {
			msgID = corestore.NewULID()
		}
		createdAt := msg.CreatedAt.UTC().Truncate(time.Microsecond)
		if createdAt.IsZero() {
			createdAt = time.Now().UTC().Truncate(time.Microsecond)
		}
		env := dmMessageEnvelope{
			FromAddress:   msg.FromAddress,
			ToAddress:     msg.ToAddress,
			Intent:        msg.Intent,
			Text:          msg.Text,
			Data:          msg.Data,
			ArtifactRefs:  msg.ArtifactRefs,
			Reply:         msg.Reply,
			Hop:           msg.Hop,
			Tainted:       msg.Tainted,
			Delivery:      msg.Delivery,
			PeerRequestID: msg.PeerRequestID,
		}
		contentBytes, err := json.Marshal(env)
		if err != nil {
			return err
		}
		role := "peer"
		if !msg.Tainted {
			role = "user"
		}
		if err := tx.Table("messages").Create(map[string]any{
			"id":              msgID,
			"account_id":      strings.TrimSpace(accountID),
			"conversation_id": strings.TrimSpace(dmID),
			"role":            role,
			"blocks":          string(contentBytes),
			"created_at":      createdAt,
		}).Error; err != nil {
			return err
		}

		updates := map[string]any{"hop": msg.Hop}
		if newDMStatus != "" {
			updates["status"] = newDMStatus
		}
		if err := tx.Table("conversation_participants").
			Where("conversation_id = ?", strings.TrimSpace(dmID)).
			Updates(updates).Error; err != nil {
			return err
		}

		savedMsg = msg
		savedMsg.ID = msgID
		savedMsg.DMID = strings.TrimSpace(dmID)
		savedMsg.AccountID = strings.TrimSpace(accountID)
		savedMsg.CreatedAt = createdAt

		dm, err := s.loadDMTx(tx, accountID, dmID)
		if err != nil {
			return err
		}
		updatedDM = dm
		return nil
	})
	return savedMsg, updatedDM, err
}

// MarkMessageDelivered atomically flips a previously `held` DM message to `delivered` on a
// non-closed DM and opens the DM. Returns `(msg, dm, true, nil)` when flipped, or
// `(MessageRow{}, DMRow{}, false, nil)` as an idempotent no-op when already delivered, missing,
// or when the DM has been closed.
func (s *Store) MarkMessageDelivered(ctx context.Context, accountID, dmID, messageID, peerRequestID string) (MessageRow, DMRow, bool, error) {
	var deliveredMsg MessageRow
	var updatedDM DMRow
	var transitioned bool

	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		dm, err := s.loadDMTx(tx, accountID, dmID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return nil
			}
			return err
		}
		if dm.Status == "closed" {
			return nil
		}

		var rows []msgScan
		q := tx.Table("messages").Where("conversation_id = ?", strings.TrimSpace(dmID))
		if strings.TrimSpace(messageID) != "" {
			q = q.Where("id = ?", strings.TrimSpace(messageID))
		}
		if err := q.Order("created_at ASC, id ASC").Find(&rows).Error; err != nil {
			return err
		}
		var target *msgScan
		for i := range rows {
			m := rows[i].toRow()
			if m.Delivery != "held" {
				continue
			}
			if (strings.TrimSpace(messageID) != "" && m.ID == strings.TrimSpace(messageID)) ||
				(strings.TrimSpace(peerRequestID) != "" && m.PeerRequestID == strings.TrimSpace(peerRequestID)) ||
				(strings.TrimSpace(messageID) == "" && strings.TrimSpace(peerRequestID) == "") {
				target = &rows[i]
				break
			}
		}
		if target == nil {
			return nil
		}
		msg := target.toRow()
		msg.Delivery = "delivered"
		env := dmMessageEnvelope{
			FromAddress:   msg.FromAddress,
			ToAddress:     msg.ToAddress,
			Intent:        msg.Intent,
			Text:          msg.Text,
			Data:          msg.Data,
			ArtifactRefs:  msg.ArtifactRefs,
			Reply:         msg.Reply,
			Hop:           msg.Hop,
			Tainted:       msg.Tainted,
			Delivery:      "delivered",
			PeerRequestID: msg.PeerRequestID,
		}
		contentBytes, err := json.Marshal(env)
		if err != nil {
			return err
		}
		// Conditional update guarded by original held blocks payload and non-closed DM state.
		upd := tx.Table("messages").
			Where("id = ? AND blocks = ? AND EXISTS (SELECT 1 FROM conversation_participants cp WHERE cp.conversation_id = ? AND cp.status <> 'closed')",
				msg.ID, target.Blocks, strings.TrimSpace(dmID)).
			Update("blocks", string(contentBytes))
		if upd.Error != nil {
			return upd.Error
		}
		if upd.RowsAffected == 0 {
			return nil
		}
		if err := tx.Table("conversation_participants").
			Where("conversation_id = ? AND status = 'pending'", strings.TrimSpace(dmID)).
			Update("status", "open").Error; err != nil {
			return err
		}
		deliveredMsg = msg
		reloaded, err := s.loadDMTx(tx, accountID, dmID)
		if err != nil {
			return err
		}
		updatedDM = reloaded
		transitioned = true
		return nil
	})
	return deliveredMsg, updatedDM, transitioned, err
}

// AttachPeerRequestToMessage updates a held message's peer_request_id metadata.
func (s *Store) AttachPeerRequestToMessage(ctx context.Context, accountID, dmID, messageID, peerRequestID string) error {
	return s.withTx(ctx, accountID, func(tx *gorm.DB) error {
		var row msgScan
		if err := tx.Table("messages").
			Where("conversation_id = ? AND id = ?", strings.TrimSpace(dmID), strings.TrimSpace(messageID)).
			Take(&row).Error; err != nil {
			return err
		}
		msg := row.toRow()
		msg.PeerRequestID = strings.TrimSpace(peerRequestID)
		env := dmMessageEnvelope{
			FromAddress:   msg.FromAddress,
			ToAddress:     msg.ToAddress,
			Intent:        msg.Intent,
			Text:          msg.Text,
			Data:          msg.Data,
			ArtifactRefs:  msg.ArtifactRefs,
			Reply:         msg.Reply,
			Hop:           msg.Hop,
			Tainted:       msg.Tainted,
			Delivery:      msg.Delivery,
			PeerRequestID: msg.PeerRequestID,
		}
		contentBytes, err := json.Marshal(env)
		if err != nil {
			return err
		}
		return tx.Table("messages").Where("id = ?", msg.ID).Update("blocks", string(contentBytes)).Error
	})
}

// GetDM returns one DM visible to callerAccountID (either owning account or participating account).
func (s *Store) GetDM(ctx context.Context, callerAccountID, dmID string) (DMRow, error) {
	var out DMRow
	err := s.withTx(ctx, callerAccountID, func(tx *gorm.DB) error {
		dm, err := s.loadDMTx(tx, callerAccountID, dmID)
		if err != nil {
			return err
		}
		out = dm
		return nil
	})
	return out, err
}

// ListBotDMs lists DMs where botID (and optional taskSlug) is a participant visible to
// callerAccountID, ordered in SQL by `last_message_at DESC NULLS LAST, created_at DESC, id DESC`
// before LIMIT, with keyset cursor pagination.
func (s *Store) ListBotDMs(ctx context.Context, callerAccountID, botID, taskSlug, statusFilter, cursor string, limit int) ([]DMRow, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var cur dmListCursor
	hasCursor := false
	if strings.TrimSpace(cursor) != "" {
		parsed, err := decodeDMListCursor(cursor)
		if err != nil {
			return nil, "", err
		}
		cur = parsed
		hasCursor = true
	}

	var out []DMRow
	var nextCursor string
	err := s.withTx(ctx, callerAccountID, func(tx *gorm.DB) error {
		// Verify bot exists in callerAccountID.
		var botCount int64
		if err := tx.Table("bots").
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", strings.TrimSpace(callerAccountID), strings.TrimSpace(botID)).
			Count(&botCount).Error; err != nil {
			return err
		}
		if botCount == 0 {
			return ports.ErrNotFound
		}

		whereParts := []string{
			"c.kind = 'direct_message'",
			"cp.participant_bot_id = ?",
			"cp.participant_account_id = ?",
		}
		args := []any{strings.TrimSpace(botID), strings.TrimSpace(callerAccountID)}
		if slug := strings.ToLower(strings.TrimSpace(taskSlug)); slug != "" {
			whereParts = append(whereParts, "cp.participant_kind = 'task' AND cp.participant_id = ?")
			args = append(args, strings.TrimSpace(botID)+"/"+slug)
		}
		if st := strings.TrimSpace(statusFilter); st != "" {
			whereParts = append(whereParts, "cp.status = ?")
			args = append(args, st)
		}

		outerWhere := ""
		if hasCursor {
			if cur.HasLastMessage {
				outerWhere = "WHERE last_message_at IS NULL OR last_message_at < ? OR (last_message_at = ? AND (created_at < ? OR (created_at = ? AND id < ?)))"
				args = append(args, cur.LastMessageAt, cur.LastMessageAt, cur.CreatedAt, cur.CreatedAt, cur.ID)
			} else {
				outerWhere = "WHERE last_message_at IS NULL AND (created_at < ? OR (created_at = ? AND id < ?))"
				args = append(args, cur.CreatedAt, cur.CreatedAt, cur.ID)
			}
		}
		args = append(args, limit+1)

		query := fmt.Sprintf(`
WITH dm_candidates AS (
  SELECT DISTINCT
    c.id,
    c.created_at,
    (SELECT MAX(m.created_at) FROM messages m WHERE m.conversation_id = c.id) AS last_message_at
  FROM conversations c
  JOIN conversation_participants cp ON cp.conversation_id = c.id
  WHERE %s
)
SELECT id
FROM dm_candidates
%s
ORDER BY last_message_at DESC NULLS LAST, created_at DESC, id DESC
LIMIT ?
`, strings.Join(whereParts, " AND "), outerWhere)

		var ids []string
		if err := tx.Raw(query, args...).Scan(&ids).Error; err != nil {
			return err
		}

		hasMore := len(ids) > limit
		if hasMore {
			ids = ids[:limit]
		}
		out = make([]DMRow, 0, len(ids))
		for _, id := range ids {
			dm, err := s.loadDMTx(tx, callerAccountID, strings.TrimSpace(id))
			if err != nil {
				return err
			}
			out = append(out, dm)
		}
		if hasMore && len(out) > 0 {
			last := out[len(out)-1]
			nextCursor = encodeDMListCursor(last)
		}
		return nil
	})
	return out, nextCursor, err
}

// ListMessages returns the latest page of messages in dmID visible to callerAccountID,
// fetched descending on `(created_at, id)` with keyset cursor pagination and returned in
// ascending chronological order along with `nextCursor` for fetching older messages.
func (s *Store) ListMessages(ctx context.Context, callerAccountID, dmID, cursor string, limit int) ([]MessageRow, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var curAt time.Time
	var curID string
	hasCursor := false
	if strings.TrimSpace(cursor) != "" {
		at, id, err := decodeMsgCursor(cursor)
		if err != nil {
			return nil, "", err
		}
		curAt = at
		curID = id
		hasCursor = true
	}

	var out []MessageRow
	var nextCursor string
	err := s.withTx(ctx, callerAccountID, func(tx *gorm.DB) error {
		if _, err := s.loadDMTx(tx, callerAccountID, dmID); err != nil {
			return err
		}
		q := tx.Table("messages").Where("conversation_id = ?", strings.TrimSpace(dmID))
		if hasCursor {
			q = q.Where("created_at < ? OR (created_at = ? AND id < ?)", curAt, curAt, curID)
		}
		var rows []msgScan
		if err := q.Order("created_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
			return err
		}
		hasMore := len(rows) > limit
		if hasMore {
			rows = rows[:limit]
		}
		if hasMore && len(rows) > 0 {
			oldest := rows[len(rows)-1]
			nextCursor = encodeMsgCursor(oldest.CreatedAt.UTC(), strings.TrimSpace(oldest.ID))
		}
		// Reverse descending page into ascending chronological order.
		out = make([]MessageRow, len(rows))
		for i := range rows {
			out[len(rows)-1-i] = rows[i].toRow()
		}
		return nil
	})
	return out, nextCursor, err
}

type dmListCursor struct {
	HasLastMessage bool
	LastMessageAt  time.Time
	CreatedAt      time.Time
	ID             string
}

func encodeDMListCursor(dm DMRow) string {
	var raw string
	if dm.LastMessageAt != nil {
		raw = "1|" + dm.LastMessageAt.UTC().Format(time.RFC3339Nano) + "|" + dm.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + dm.ID
	} else {
		raw = "0||" + dm.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + dm.ID
	}
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeDMListCursor(cursor string) (dmListCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return dmListCursor{}, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	parts := strings.Split(string(b), "|")
	if len(parts) != 4 || strings.TrimSpace(parts[3]) == "" {
		return dmListCursor{}, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[2])
	if err != nil {
		return dmListCursor{}, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	out := dmListCursor{
		CreatedAt: createdAt.UTC(),
		ID:        strings.TrimSpace(parts[3]),
	}
	switch parts[0] {
	case "1":
		lastAt, err := time.Parse(time.RFC3339Nano, parts[1])
		if err != nil {
			return dmListCursor{}, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
		}
		out.HasLastMessage = true
		out.LastMessageAt = lastAt.UTC()
	case "0":
		out.HasLastMessage = false
	default:
		return dmListCursor{}, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	return out, nil
}

func encodeMsgCursor(createdAt time.Time, id string) string {
	raw := createdAt.UTC().Format(time.RFC3339Nano) + "|" + strings.TrimSpace(id)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeMsgCursor(cursor string) (time.Time, string, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return time.Time{}, "", fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	parts := strings.Split(string(b), "|")
	if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
		return time.Time{}, "", fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	at, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	return at.UTC(), strings.TrimSpace(parts[1]), nil
}

// CloseDM transitions a DM to `closed` and records closed_at / close_reason.
func (s *Store) CloseDM(ctx context.Context, callerAccountID, dmID, reason string, now time.Time) (DMRow, error) {
	var out DMRow
	err := s.withTx(ctx, callerAccountID, func(tx *gorm.DB) error {
		dm, err := s.loadDMTx(tx, callerAccountID, dmID)
		if err != nil {
			return err
		}
		if err := tx.Table("conversation_participants").
			Where("conversation_id = ?", dm.ID).
			Update("status", "closed").Error; err != nil {
			return err
		}
		var conv struct {
			Title sql.NullString `gorm:"column:title"`
		}
		if err := tx.Table("conversations").Select("title").Where("id = ?", dm.ID).Take(&conv).Error; err != nil {
			return err
		}
		var meta dmTitleMeta
		_ = json.Unmarshal([]byte(conv.Title.String), &meta)
		meta.ClosedAt = now.UTC().Format(time.RFC3339)
		meta.CloseReason = strings.TrimSpace(reason)
		metaBytes, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		if err := tx.Table("conversations").Where("id = ?", dm.ID).Update("title", string(metaBytes)).Error; err != nil {
			return err
		}

		out, err = s.loadDMTx(tx, callerAccountID, dm.ID)
		return err
	})
	return out, err
}

type partScan struct {
	ConversationID       string         `gorm:"column:conversation_id"`
	AccountID            string         `gorm:"column:account_id"`
	ParticipantKind      string         `gorm:"column:participant_kind"`
	ParticipantID        string         `gorm:"column:participant_id"`
	ParticipantBotID     sql.NullString `gorm:"column:participant_bot_id"`
	ParticipantAccountID string         `gorm:"column:participant_account_id"`
	Role                 string         `gorm:"column:role"`
	PairKey              string         `gorm:"column:pair_key"`
	Hop                  int            `gorm:"column:hop"`
	Status               string         `gorm:"column:status"`
	CreatedAt            time.Time      `gorm:"column:created_at"`
}

type msgScan struct {
	ID             string    `gorm:"column:id"`
	AccountID      string    `gorm:"column:account_id"`
	ConversationID string    `gorm:"column:conversation_id"`
	Role           string    `gorm:"column:role"`
	Blocks         string    `gorm:"column:blocks"`
	CreatedAt      time.Time `gorm:"column:created_at"`
}

func (m msgScan) toRow() MessageRow {
	var env dmMessageEnvelope
	if err := json.Unmarshal([]byte(m.Blocks), &env); err != nil {
		env = dmMessageEnvelope{Text: m.Blocks, Delivery: "delivered"}
	}
	return MessageRow{
		ID:            strings.TrimSpace(m.ID),
		DMID:          strings.TrimSpace(m.ConversationID),
		AccountID:     strings.TrimSpace(m.AccountID),
		FromAddress:   env.FromAddress,
		ToAddress:     env.ToAddress,
		Intent:        env.Intent,
		Text:          env.Text,
		Data:          env.Data,
		ArtifactRefs:  env.ArtifactRefs,
		Reply:         env.Reply,
		Hop:           env.Hop,
		Tainted:       env.Tainted,
		Delivery:      env.Delivery,
		PeerRequestID: env.PeerRequestID,
		CreatedAt:     m.CreatedAt.UTC(),
	}
}

func (s *Store) loadDMTx(tx *gorm.DB, callerAccountID, dmID string) (DMRow, error) {
	dmID = strings.TrimSpace(dmID)
	callerAccountID = strings.TrimSpace(callerAccountID)
	var conv struct {
		ID        string         `gorm:"column:id"`
		AccountID string         `gorm:"column:account_id"`
		Kind      string         `gorm:"column:kind"`
		Title     sql.NullString `gorm:"column:title"`
		CreatedAt time.Time      `gorm:"column:created_at"`
	}
	if err := tx.Table("conversations").
		Select("id, account_id, kind, title, created_at").
		Where("id = ? AND kind = 'direct_message'", dmID).
		Take(&conv).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return DMRow{}, ports.ErrNotFound
		}
		return DMRow{}, err
	}

	var parts []partScan
	if err := tx.Table("conversation_participants").
		Where("conversation_id = ?", dmID).
		Order("role ASC").
		Find(&parts).Error; err != nil {
		return DMRow{}, err
	}
	if len(parts) < 2 {
		return DMRow{}, ports.ErrNotFound
	}

	var meta dmTitleMeta
	_ = json.Unmarshal([]byte(conv.Title.String), &meta)

	var initPart, recPart ParticipantRow
	visible := strings.TrimSpace(conv.AccountID) == callerAccountID
	for _, p := range parts {
		if strings.TrimSpace(p.ParticipantAccountID) == callerAccountID {
			visible = true
		}
		pr := ParticipantRow{
			ConversationID:       strings.TrimSpace(p.ConversationID),
			AccountID:            strings.TrimSpace(p.AccountID),
			ParticipantKind:      strings.TrimSpace(p.ParticipantKind),
			ParticipantID:        strings.TrimSpace(p.ParticipantID),
			ParticipantBotID:     strings.TrimSpace(p.ParticipantBotID.String),
			ParticipantAccountID: strings.TrimSpace(p.ParticipantAccountID),
			Role:                 strings.TrimSpace(p.Role),
			PairKey:              strings.TrimSpace(p.PairKey),
			Hop:                  p.Hop,
			Status:               strings.TrimSpace(p.Status),
			CreatedAt:            p.CreatedAt.UTC(),
		}
		if pr.Role == "initiator" {
			pr.Address = meta.InitAddress
			pr.TaskSlug = meta.InitTaskSlug
			initPart = pr
		} else {
			pr.Address = meta.RecAddress
			pr.TaskSlug = meta.RecTaskSlug
			recPart = pr
		}
	}
	if !visible {
		// Non-participant / cross-tenant caller gets 404.
		return DMRow{}, ports.ErrNotFound
	}

	var msgCount int64
	_ = tx.Table("messages").Where("conversation_id = ?", dmID).Count(&msgCount).Error
	var lastMsg struct {
		CreatedAt time.Time `gorm:"column:created_at"`
	}
	var lastAt *time.Time
	if err := tx.Table("messages").Select("created_at").Where("conversation_id = ?", dmID).
		Order("created_at DESC, id DESC").Limit(1).Take(&lastMsg).Error; err == nil {
		t := lastMsg.CreatedAt.UTC()
		lastAt = &t
	}
	var closedAt *time.Time
	if meta.ClosedAt != "" {
		if t, err := time.Parse(time.RFC3339, meta.ClosedAt); err == nil {
			u := t.UTC()
			closedAt = &u
		}
	}

	status := initPart.Status
	if recPart.Status == "closed" {
		status = "closed"
	} else if recPart.Status == "pending" && status == "" {
		status = "pending"
	}
	hop := initPart.Hop
	if recPart.Hop > hop {
		hop = recPart.Hop
	}

	return DMRow{
		ID:            strings.TrimSpace(conv.ID),
		AccountID:     strings.TrimSpace(conv.AccountID),
		PairKey:       initPart.PairKey,
		Initiator:     initPart,
		Recipient:     recPart,
		Status:        status,
		CrossAccount:  initPart.ParticipantAccountID != recPart.ParticipantAccountID,
		Hop:           hop,
		MessageCount:  int(msgCount),
		LastMessageAt: lastAt,
		CreatedAt:     conv.CreatedAt.UTC(),
		ClosedAt:      closedAt,
	}, nil
}

// FormatSummary returns a compact debug summary string.
func (d DMRow) FormatSummary() string {
	return fmt.Sprintf("dm(%s %s <-> %s status=%s hop=%d)", d.ID, d.Initiator.Address, d.Recipient.Address, d.Status, d.Hop)
}
