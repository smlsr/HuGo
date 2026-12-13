// Package dms implements dual-dialect (PostgreSQL + SQLite) storage for
// CAP-BOT-ROOMS-03 1:1 agent-to-agent direct_message conversations, canonical
// pair_key participant rows, and DM message persistence.
package dms

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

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

// OpenOrGetDM finds an existing DM for the unordered pair (initiator, recipient) or creates a new one.
// Returns the DMRow and whether it was newly created.
func (s *Store) OpenOrGetDM(
	ctx context.Context,
	accountID string,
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

		dmID := corestore.NewULID()
		metaBytes, _ := json.Marshal(dmTitleMeta{
			PairKey:      pairKey,
			InitAddress:  initiator.Address,
			InitTaskSlug: strings.ToLower(strings.TrimSpace(initiator.TaskSlug)),
			RecAddress:   recipient.Address,
			RecTaskSlug:  strings.ToLower(strings.TrimSpace(recipient.TaskSlug)),
		})
		if err := tx.Table("conversations").Create(map[string]any{
			"id":         dmID,
			"account_id": strings.TrimSpace(accountID),
			"bot_id":     strings.TrimSpace(recipient.BotID),
			"kind":       "direct_message",
			"title":      string(metaBytes),
			"created_at": now.UTC(),
		}).Error; err != nil {
			return err
		}

		initKind, initID := initiator.kindAndID()
		recKind, recID := recipient.kindAndID()

		if err := tx.Table("conversation_participants").Create(map[string]any{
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
			"created_at":             now.UTC(),
		}).Error; err != nil {
			return err
		}
		if err := tx.Table("conversation_participants").Create(map[string]any{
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
			"created_at":             now.UTC(),
		}).Error; err != nil {
			return err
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
		createdAt := msg.CreatedAt.UTC()
		if createdAt.IsZero() {
			createdAt = time.Now().UTC()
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

// MarkMessageDelivered flips a previously held DM message to `delivered` and opens the DM.
func (s *Store) MarkMessageDelivered(ctx context.Context, accountID, dmID, messageID, peerRequestID string) (MessageRow, DMRow, error) {
	var deliveredMsg MessageRow
	var updatedDM DMRow

	err := s.withTx(ctx, accountID, func(tx *gorm.DB) error {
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
			if (messageID != "" && m.ID == strings.TrimSpace(messageID)) ||
				(peerRequestID != "" && m.PeerRequestID == strings.TrimSpace(peerRequestID)) ||
				(messageID == "" && peerRequestID == "" && m.Delivery == "held") {
				target = &rows[i]
				break
			}
		}
		if target == nil {
			return ports.ErrNotFound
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
		if err := tx.Table("messages").
			Where("id = ?", msg.ID).
			Update("blocks", string(contentBytes)).Error; err != nil {
			return err
		}
		if err := tx.Table("conversation_participants").
			Where("conversation_id = ? AND status = 'pending'", strings.TrimSpace(dmID)).
			Update("status", "open").Error; err != nil {
			return err
		}
		deliveredMsg = msg
		dm, err := s.loadDMTx(tx, accountID, dmID)
		if err != nil {
			return err
		}
		updatedDM = dm
		return nil
	})
	return deliveredMsg, updatedDM, err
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

// ListBotDMs lists all DMs where botID (and optional taskSlug) is a participant visible to callerAccountID.
func (s *Store) ListBotDMs(ctx context.Context, callerAccountID, botID, taskSlug, statusFilter string, limit int) ([]DMRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []DMRow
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

		q := tx.Table("conversation_participants").
			Select("DISTINCT conversation_id").
			Where("participant_bot_id = ? AND participant_account_id = ?", strings.TrimSpace(botID), strings.TrimSpace(callerAccountID))
		if slug := strings.ToLower(strings.TrimSpace(taskSlug)); slug != "" {
			q = q.Where("participant_kind = 'task' AND participant_id = ?", strings.TrimSpace(botID)+"/"+slug)
		}
		if st := strings.TrimSpace(statusFilter); st != "" {
			q = q.Where("status = ?", st)
		}
		var ids []string
		if err := q.Limit(limit).Pluck("conversation_id", &ids).Error; err != nil {
			return err
		}
		out = make([]DMRow, 0, len(ids))
		for _, id := range ids {
			dm, err := s.loadDMTx(tx, callerAccountID, strings.TrimSpace(id))
			if err != nil {
				continue
			}
			out = append(out, dm)
		}
		sort.Slice(out, func(i, j int) bool {
			ti, tj := out[i].CreatedAt, out[j].CreatedAt
			if out[i].LastMessageAt != nil {
				ti = *out[i].LastMessageAt
			}
			if out[j].LastMessageAt != nil {
				tj = *out[j].LastMessageAt
			}
			if !ti.Equal(tj) {
				return ti.After(tj)
			}
			return out[i].ID > out[j].ID
		})
		return nil
	})
	return out, err
}

// ListMessages returns messages in dmID visible to callerAccountID.
func (s *Store) ListMessages(ctx context.Context, callerAccountID, dmID string, limit int) ([]MessageRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []MessageRow
	err := s.withTx(ctx, callerAccountID, func(tx *gorm.DB) error {
		if _, err := s.loadDMTx(tx, callerAccountID, dmID); err != nil {
			return err
		}
		var rows []msgScan
		if err := tx.Table("messages").
			Where("conversation_id = ?", strings.TrimSpace(dmID)).
			Order("created_at ASC, id ASC").
			Limit(limit).
			Find(&rows).Error; err != nil {
			return err
		}
		out = make([]MessageRow, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.toRow())
		}
		return nil
	})
	return out, err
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
		_ = tx.Table("conversations").Select("title").Where("id = ?", dm.ID).Take(&conv).Error
		var meta dmTitleMeta
		_ = json.Unmarshal([]byte(conv.Title.String), &meta)
		meta.ClosedAt = now.UTC().Format(time.RFC3339)
		meta.CloseReason = strings.TrimSpace(reason)
		metaBytes, _ := json.Marshal(meta)
		_ = tx.Table("conversations").Where("id = ?", dm.ID).Update("title", string(metaBytes)).Error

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
