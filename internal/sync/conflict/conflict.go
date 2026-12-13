// Package conflict implements SYNC-CONFLICT ("Config versions and conflict
// cards"): optimistic base_version comparison on synced config events, conflict
// card creation + config_conflict command emission (keeping the cloud copy on
// mismatch instead of silent last-writer-wins), atomic conflict resolution
// (mine, theirs, merged text) as version+1 with Idempotency-Key support,
// durable PostgreSQL/SQLite persistence across hugo-cloud and hugod, and
// bot-side appliers for device convergence.
package conflict

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured slog event emitted by SYNC-CONFLICT
	// (docs/spec/OBSERVABILITY.md).
	LogEvent = "tun.sync_conflict"

	// RepoNameDetector is the App.Repos registration key for *Detector.
	RepoNameDetector = "sync.conflict.detector"

	// RepoNameResolver is the App.Repos registration key for *Resolver.
	RepoNameResolver = "sync.conflict.resolver"

	// CommandTypeConfigConflict is the cloud-to-bot command type emitted when
	// an offline config edit's base_version mismatches the cloud version
	// (DESIGN.md §6, DOMAIN-FLOWS.md F4).
	CommandTypeConfigConflict = "config_conflict"

	// CommandTypeConfigApply is the cloud-to-bot command type emitted when a
	// conflict card is resolved so all devices converge on the new version.
	CommandTypeConfigApply = "config.apply"

	// MaxIdempotencyKeyLength bounds Idempotency-Key values (matching httpx).
	MaxIdempotencyKeyLength = 128

	// DefaultIdempotencyTTL bounds retention of resolve idempotency records.
	DefaultIdempotencyTTL = 24 * time.Hour
)

var (
	// ErrAlreadyResolved indicates a conflict card has already been resolved.
	ErrAlreadyResolved = fmt.Errorf("%w: conflict card already resolved", ports.ErrConflict)

	// ErrVersionChanged indicates the cloud config object advanced again before
	// resolution could commit, preventing silent last-writer-wins overwrites.
	ErrVersionChanged = fmt.Errorf("%w: cloud config version changed since conflict was recorded", ports.ErrConflict)

	// ErrIdempotencyKeyReuse indicates an Idempotency-Key was reused with a
	// different resolution payload.
	ErrIdempotencyKeyReuse = fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
)

// ObjectType identifies a versioned configuration entity kind (DESIGN.md §6).
type ObjectType string

const (
	ObjectTypeBot          ObjectType = "bot"
	ObjectTypeChannel      ObjectType = "channel"
	ObjectTypeRoutine      ObjectType = "routine"
	ObjectTypeMCPServer    ObjectType = "mcp_server"
	ObjectTypePlugin       ObjectType = "plugin"
	ObjectTypePolicyRule   ObjectType = "policy_rule"
	ObjectTypeModelProfile ObjectType = "model_profile"
	ObjectTypeGrant        ObjectType = "grant"
)

// Choice identifies the person's resolution selection for a conflict card.
type Choice string

const (
	// ChoiceMine applies the offline/local text as the new version (cloud + 1).
	ChoiceMine Choice = "mine"

	// ChoiceTheirs keeps the cloud text as the new version (cloud + 1) so the
	// offline device converges onto the cloud copy.
	ChoiceTheirs Choice = "theirs"

	// ChoiceMerged applies caller-supplied merged text as the new version
	// (cloud + 1).
	ChoiceMerged Choice = "merged"
)

// Valid reports whether c is a supported resolution choice.
func (c Choice) Valid() bool {
	switch c {
	case ChoiceMine, ChoiceTheirs, ChoiceMerged:
		return true
	default:
		return false
	}
}

// CardStatus tracks the lifecycle state of a ConflictCard.
type CardStatus string

const (
	CardStatusOpen     CardStatus = "open"
	CardStatusResolved CardStatus = "resolved"
)

// EvalOutcome classifies the result of evaluating a synced config event.
type EvalOutcome string

const (
	OutcomeApplied   EvalOutcome = "applied"
	OutcomeConflict  EvalOutcome = "conflict"
	OutcomeDuplicate EvalOutcome = "duplicate"
)

// AccountEventsTopic returns the per-tenant event stream bus topic subscribed
// by SSE/WebSocket clients ("events.<account_id>").
func AccountEventsTopic(accountID string) string {
	return "events." + strings.TrimSpace(accountID)
}

// ConfigObject represents one versioned configuration entity in cloud or local
// bot storage. When ClearText is false and Text is empty (and Snapshot omits an
// explicit "instructions" key), bot config updates preserve existing
// instructions rather than wiping them.
type ConfigObject struct {
	AccountID  string          `json:"account_id"`
	ObjectType ObjectType      `json:"object_type"`
	ID         string          `json:"id"`
	Field      string          `json:"field,omitempty"`
	Version    int64           `json:"version"`
	Text       string          `json:"text,omitempty"`
	ClearText  bool            `json:"clear_text,omitempty"`
	Snapshot   json.RawMessage `json:"snapshot,omitempty"`
	UpdatedBy  string          `json:"updated_by,omitempty"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

// ConfigEvent describes an incoming device config mutation event carrying the
// offline edit's base_version and content.
type ConfigEvent struct {
	DeviceID     string          `json:"device_id"`
	Seq          int64           `json:"seq,omitempty"`
	Fence        int64           `json:"fence,omitempty"`
	BotID        string          `json:"bot_id,omitempty"`
	RunID        string          `json:"run_id,omitempty"`
	ObjectType   ObjectType      `json:"object_type"`
	ObjectID     string          `json:"object_id"`
	Field        string          `json:"field,omitempty"`
	BaseVersion  int64           `json:"base_version"`
	LocalVersion int64           `json:"local_version,omitempty"`
	Operation    string          `json:"operation,omitempty"`
	ChangedBy    string          `json:"changed_by,omitempty"`
	Text         string          `json:"text,omitempty"`
	ClearText    bool            `json:"clear_text,omitempty"`
	Snapshot     json.RawMessage `json:"snapshot,omitempty"`
	At           time.Time       `json:"at,omitempty"`
}

// ConflictCard represents an offline-vs-cloud version conflict carrying both
// versions and both texts so no edit is silently lost.
type ConflictCard struct {
	ID               string          `json:"id"`
	AccountID        string          `json:"account_id"`
	DeviceID         string          `json:"device_id"`
	BotID            string          `json:"bot_id,omitempty"`
	ObjectType       ObjectType      `json:"object_type"`
	ObjectID         string          `json:"object_id"`
	Field            string          `json:"field,omitempty"`
	BaseVersion      int64           `json:"base_version"`
	LocalVersion     int64           `json:"local_version"`
	CloudVersion     int64           `json:"cloud_version"`
	LocalText        string          `json:"local_text"`
	CloudText        string          `json:"cloud_text"`
	LocalClearText   bool            `json:"local_clear_text,omitempty"`
	CloudClearText   bool            `json:"cloud_clear_text,omitempty"`
	LocalSnapshot    json.RawMessage `json:"local_snapshot,omitempty"`
	CloudSnapshot    json.RawMessage `json:"cloud_snapshot,omitempty"`
	SourceSeq        int64           `json:"source_seq,omitempty"`
	CommandCSeq      int64           `json:"command_cseq,omitempty"`
	CommandClaimedAt *time.Time      `json:"command_claimed_at,omitempty"`
	Summary          string          `json:"summary,omitempty"`
	Status           CardStatus      `json:"status"`
	Resolution       *Resolution     `json:"resolution,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	ResolvedAt       *time.Time      `json:"resolved_at,omitempty"`
}

// Resolution captures the committed resolution of a ConflictCard, including
// durable post-commit delivery progress (`CommandCSeqs`, `SkippedDevices`,
// `EventPublished`) so retries with the same Idempotency-Key can resume
// incomplete device deliveries without duplicating commands or wedging.
type Resolution struct {
	Choice           Choice           `json:"choice"`
	ResolvedVersion  int64            `json:"resolved_version"`
	ResolvedText     string           `json:"resolved_text"`
	ClearText        bool             `json:"clear_text,omitempty"`
	ResolvedSnapshot json.RawMessage  `json:"resolved_snapshot,omitempty"`
	ResolvedBy       string           `json:"resolved_by,omitempty"`
	IdempotencyKey   string           `json:"idempotency_key,omitempty"`
	RequestHash      string           `json:"request_hash,omitempty"`
	TargetDeviceIDs  []string         `json:"target_device_ids,omitempty"`
	CommandCSeqs     map[string]int64 `json:"command_cseqs,omitempty"`
	SkippedDevices   []string         `json:"skipped_devices,omitempty"`
	EventPublished   bool             `json:"event_published,omitempty"`
	ResolvedAt       time.Time        `json:"resolved_at"`
}

// ConflictCommandPayload is the JSON payload carried by a `config_conflict`
// cloud-to-bot command. It carries both the offline/local and cloud versions so
// the app can render a conflict resolution card.
type ConflictCommandPayload struct {
	CardID         string          `json:"card_id"`
	ObjectType     ObjectType      `json:"object_type"`
	ObjectID       string          `json:"object_id"`
	Field          string          `json:"field,omitempty"`
	BaseVersion    int64           `json:"base_version"`
	LocalVersion   int64           `json:"local_version"`
	CloudVersion   int64           `json:"cloud_version"`
	LocalText      string          `json:"local_text"`
	CloudText      string          `json:"cloud_text"`
	LocalClearText bool            `json:"local_clear_text,omitempty"`
	CloudClearText bool            `json:"cloud_clear_text,omitempty"`
	LocalSnapshot  json.RawMessage `json:"local_snapshot,omitempty"`
	CloudSnapshot  json.RawMessage `json:"cloud_snapshot,omitempty"`
	Summary        string          `json:"summary,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

// ConfigApplyCommandPayload is the JSON payload carried by a `config.apply`
// cloud-to-bot command emitted on resolution so all devices converge on the
// winning version.
type ConfigApplyCommandPayload struct {
	CardID      string          `json:"card_id"`
	ObjectType  ObjectType      `json:"object_type"`
	ObjectID    string          `json:"object_id"`
	Field       string          `json:"field,omitempty"`
	BaseVersion int64           `json:"base_version"`
	Version     int64           `json:"version"`
	Text        string          `json:"text"`
	ClearText   bool            `json:"clear_text,omitempty"`
	Snapshot    json.RawMessage `json:"snapshot,omitempty"`
	Choice      Choice          `json:"choice"`
	ResolvedBy  string          `json:"resolved_by,omitempty"`
	ResolvedAt  time.Time       `json:"resolved_at"`
}

// EvalResult reports the outcome of Detector.Evaluate or Detector.ProcessEvent.
type EvalResult struct {
	Outcome EvalOutcome    `json:"outcome"`
	Version int64          `json:"version"`
	Object  ConfigObject   `json:"object"`
	Card    *ConflictCard  `json:"card,omitempty"`
	Command *ports.Command `json:"command,omitempty"`
}

// CardFilter narrows ConflictStore.ListCards queries.
type CardFilter struct {
	Status     CardStatus
	ObjectType ObjectType
	ObjectID   string
	DeviceID   string
}

// ConfigStore provides tenant-scoped optimistic CAS access to versioned config
// objects.
type ConfigStore interface {
	GetConfig(ctx context.Context, objectType ObjectType, id string) (ConfigObject, error)
	PutConfigIfVersion(ctx context.Context, obj ConfigObject, baseVersion int64) error
}

// ConvergingConfigStore is optionally implemented by bot-side ConfigStore
// implementations that converge directly onto higher resolved versions from the
// cloud without requiring the local working version to match base_version.
type ConvergingConfigStore interface {
	ApplyResolvedConfig(ctx context.Context, obj ConfigObject) (applied bool, err error)
}

// ConflictStore persists tenant-scoped ConflictCards, applied source-event
// markers (for replay idempotency on `(device_id, seq)`), and durable
// post-commit resolution delivery progress.
type ConflictStore interface {
	GetCard(ctx context.Context, cardID string) (ConflictCard, error)
	FindBySource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string) (ConflictCard, bool, error)
	ListCards(ctx context.Context, filter CardFilter) ([]ConflictCard, error)
	PutCard(ctx context.Context, card ConflictCard) error
	UpdateCardCommandCSeq(ctx context.Context, cardID string, cseq int64) error
	ResolveCardIfOpen(ctx context.Context, cardID string, res Resolution) (ConflictCard, error)
	UpdateResolutionProgress(ctx context.Context, cardID string, commandCSeqs map[string]int64, skippedDevices []string, eventPublished bool) (ConflictCard, error)
	RecordAppliedSource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string, appliedVersion int64) error
	FindAppliedSource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string) (appliedVersion int64, found bool, err error)
}

// CardInserter is optionally implemented by ConflictStore backends that report
// atomically whether PutCard inserted a new card (`created == true`) or collided
// with an existing card on `(account_id, id)` or `(account_id, device_id,
// source_seq, object_type, object_id)` (`created == false`), allowing
// multi-replica RoleHub detectors to guarantee at-most-once command emission.
type CardInserter interface {
	PutCardIfAbsent(ctx context.Context, card ConflictCard) (stored ConflictCard, created bool, err error)
}

// commandCSeqInFlight marks a ConflictCard whose `config_conflict` command
// enqueue is currently in flight on a RoleHub replica so concurrent replicas
// never race to double-enqueue. Released back to 0 on transient enqueue failure
// via a detached bounded context, and automatically reclaimable after
// commandCSeqLeaseTTL if a replica crashes mid-enqueue.
const (
	commandCSeqInFlight       int64 = -1
	commandCSeqLeaseTTL             = 30 * time.Second
	commandCSeqPersistTimeout       = 5 * time.Second
)

// CardEnqueueClaimer is optionally implemented by ConflictStore backends to
// atomically claim a pending `config_conflict` command enqueue (`command_cseq:
// 0 -> -1`, or reclaiming an expired `-1` lease with claim timestamp
// `<= staleBefore`, while `status == 'open'`) and safely release only the
// caller's own claim on transient enqueue failure across multiple RoleHub
// replicas.
type CardEnqueueClaimer interface {
	ClaimCardEnqueue(ctx context.Context, cardID string, now, staleBefore time.Time) (claimed bool, err error)
	ReleaseCardEnqueue(ctx context.Context, cardID string, claimedAt time.Time) error
}

// DeviceLister enumerates active non-revoked device IDs for the tenant in ctx
// so conflict resolution converges every paired device in the account.
type DeviceLister interface {
	ListActiveDeviceIDs(ctx context.Context) ([]string, error)
}

// DeviceRepoLister adapts ports.DeviceRepo[devices.Device] to DeviceLister.
type DeviceRepoLister struct {
	repo ports.DeviceRepo[devices.Device]
}

// NewDeviceRepoLister wraps a tenant-scoped DeviceRepo as a DeviceLister.
func NewDeviceRepoLister(repo ports.DeviceRepo[devices.Device]) *DeviceRepoLister {
	return &DeviceRepoLister{repo: repo}
}

// ListActiveDeviceIDs returns all non-revoked device IDs owned by the account
// in ctx.
func (l *DeviceRepoLister) ListActiveDeviceIDs(ctx context.Context) ([]string, error) {
	if l == nil || l.repo == nil {
		return nil, nil
	}
	var (
		cursor string
		ids    []string
	)
	for {
		page, err := l.repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return nil, err
		}
		for _, dev := range page.Items {
			if dev.RevokedAt != nil {
				continue
			}
			if id := strings.TrimSpace(dev.ID); id != "" {
				ids = append(ids, id)
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	sort.Strings(ids)
	return ids, nil
}

// BotRepoConfigStore adapts a tenant-scoped ports.VersionedRepo[bots.Bot]
// (such as *bots.BotRepo) to ConfigStore for ObjectTypeBot instructions and
// versioned bot config.
type BotRepoConfigStore struct {
	repo ports.VersionedRepo[bots.Bot]
}

// NewBotRepoConfigStore wraps a bots.BotRepo as a ConfigStore.
func NewBotRepoConfigStore(repo ports.VersionedRepo[bots.Bot]) *BotRepoConfigStore {
	return &BotRepoConfigStore{repo: repo}
}

// GetConfig loads a bot's current versioned instructions from the bot repo.
func (s *BotRepoConfigStore) GetConfig(ctx context.Context, objectType ObjectType, id string) (ConfigObject, error) {
	if s == nil || s.repo == nil {
		return ConfigObject{}, fmt.Errorf("%w: bot repo is nil", ports.ErrInvalidInput)
	}
	if objectType != ObjectTypeBot {
		return ConfigObject{}, ports.ErrNotFound
	}
	bot, err := s.repo.Get(ctx, strings.TrimSpace(id))
	if err != nil {
		return ConfigObject{}, err
	}
	return botModelToConfigObject(bot), nil
}

// PutConfigIfVersion atomically updates a bot's config fields and version via
// PutIfVersion compare-and-swap. When obj.Text is empty, obj.ClearText is
// false, and obj.Snapshot omits an explicit "instructions" key, the bot's
// existing instructions are preserved rather than wiped.
func (s *BotRepoConfigStore) PutConfigIfVersion(ctx context.Context, obj ConfigObject, baseVersion int64) error {
	if s == nil || s.repo == nil {
		return fmt.Errorf("%w: bot repo is nil", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if obj.ObjectType != ObjectTypeBot {
		return fmt.Errorf("%w: bot repo config store only handles object_type=bot", ports.ErrInvalidInput)
	}
	if baseVersion < 0 {
		return fmt.Errorf("%w: negative baseVersion", ports.ErrInvalidInput)
	}
	if baseVersion == 0 {
		bot := bots.Bot{
			ID:           strings.TrimSpace(obj.ID),
			AccountID:    acct,
			Name:         strings.TrimSpace(obj.ID),
			Instructions: obj.Text,
			Models:       bots.JSON(`{}`),
			Placement:    "host",
			ApprovalMode: "balanced",
			MemoryOn:     true,
			Version:      max(obj.Version, 1),
			CreatedAt:    obj.UpdatedAt,
		}
		applyBotModelConfig(&bot, obj, false)
		return s.repo.PutIfVersion(ctx, bot, 0)
	}

	existing, err := s.repo.Get(ctx, strings.TrimSpace(obj.ID))
	if err != nil {
		return err
	}
	if existing.Version != baseVersion {
		return ports.ErrConflict
	}
	applyBotModelConfig(&existing, obj, true)
	if obj.Version > baseVersion {
		existing.Version = obj.Version
	} else {
		existing.Version = baseVersion + 1
	}
	return s.repo.PutIfVersion(ctx, existing, baseVersion)
}

// ApplyResolvedConfig updates a bot's local row to a higher cloud-resolved
// version, skipping idempotently if the local version is already >= obj.Version.
func (s *BotRepoConfigStore) ApplyResolvedConfig(ctx context.Context, obj ConfigObject) (bool, error) {
	if s == nil || s.repo == nil {
		return false, fmt.Errorf("%w: bot repo is nil", ports.ErrInvalidInput)
	}
	if obj.ObjectType != ObjectTypeBot {
		return false, nil
	}
	existing, err := s.repo.Get(ctx, strings.TrimSpace(obj.ID))
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			if putErr := s.PutConfigIfVersion(ctx, obj, 0); putErr != nil {
				return false, putErr
			}
			return true, nil
		}
		return false, err
	}
	if existing.Version >= obj.Version {
		return false, nil
	}
	base := existing.Version
	applyBotModelConfig(&existing, obj, true)
	existing.Version = obj.Version
	if err := s.repo.PutIfVersion(ctx, existing, base); err != nil {
		return false, err
	}
	return true, nil
}

func botModelToConfigObject(bot bots.Bot) ConfigObject {
	snap, _ := json.Marshal(map[string]any{
		"name":          bot.Name,
		"instructions":  bot.Instructions,
		"placement":     bot.Placement,
		"approval_mode": bot.ApprovalMode,
		"memory_on":     bot.MemoryOn,
	})
	return ConfigObject{
		AccountID:  bot.AccountID,
		ObjectType: ObjectTypeBot,
		ID:         bot.ID,
		Field:      "instructions",
		Version:    bot.Version,
		Text:       bot.Instructions,
		Snapshot:   snap,
		UpdatedAt:  bot.CreatedAt,
	}
}

type botSnapshotPatch struct {
	Name         *string `json:"name,omitempty"`
	Instructions *string `json:"instructions,omitempty"`
	Placement    *string `json:"placement,omitempty"`
	ApprovalMode *string `json:"approval_mode,omitempty"`
	MemoryOn     *bool   `json:"memory_on,omitempty"`
}

func parseBotSnapshotPatch(snap json.RawMessage) (botSnapshotPatch, bool) {
	if len(bytes.TrimSpace(snap)) == 0 {
		return botSnapshotPatch{}, false
	}
	var fields botSnapshotPatch
	if err := json.Unmarshal(snap, &fields); err != nil {
		return botSnapshotPatch{}, false
	}
	return fields, true
}

func snapshotHasExplicitEmptyText(snap json.RawMessage) bool {
	if len(bytes.TrimSpace(snap)) == 0 {
		return false
	}
	var obj struct {
		Instructions *string `json:"instructions,omitempty"`
		Text         *string `json:"text,omitempty"`
	}
	if err := json.Unmarshal(snap, &obj); err != nil {
		return false
	}
	if obj.Instructions != nil && *obj.Instructions == "" {
		return true
	}
	if obj.Text != nil && *obj.Text == "" {
		return true
	}
	return false
}

func inferTextClearIntent(text string, explicitClear bool, field string, snap json.RawMessage) bool {
	if text != "" {
		return false
	}
	if explicitClear || snapshotHasExplicitEmptyText(snap) {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(field), "instructions") && len(bytes.TrimSpace(snap)) == 0 {
		return true
	}
	return false
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// resolveGenericConfigText computes the stored text and durable clear_text
// flag for non-bot ConfigObjects persisted in sync_config_objects (and
// MemoryConfigStore), preserving existing text/clear_text on metadata-only
// snapshot updates while recording explicit text clears so ChoiceTheirs
// propagates ClearText=true to devices.
func resolveGenericConfigText(existingText string, existingClearText bool, hasExisting bool, obj ConfigObject) (string, bool) {
	if obj.Text != "" {
		return obj.Text, false
	}
	if obj.ClearText || snapshotHasExplicitEmptyText(obj.Snapshot) {
		return "", true
	}
	if len(bytes.TrimSpace(obj.Snapshot)) == 0 {
		return "", true
	}
	if hasExisting {
		if existingText != "" {
			return existingText, false
		}
		return "", existingClearText
	}
	return "", false
}

// applyBotModelConfig merges obj into bot while preserving bot.Instructions
// when updating non-text fields (obj.Text == "" && !obj.ClearText and snapshot
// does not explicitly provide an "instructions" field).
func applyBotModelConfig(bot *bots.Bot, obj ConfigObject, preserveExistingInstructions bool) {
	if bot == nil {
		return
	}
	fields, hasSnap := parseBotSnapshotPatch(obj.Snapshot)
	switch {
	case obj.Text != "":
		bot.Instructions = obj.Text
	case obj.ClearText:
		bot.Instructions = ""
	case hasSnap && fields.Instructions != nil:
		bot.Instructions = *fields.Instructions
	case !preserveExistingInstructions:
		bot.Instructions = obj.Text
	}
	if !hasSnap {
		return
	}
	if fields.Name != nil && strings.TrimSpace(*fields.Name) != "" {
		bot.Name = strings.TrimSpace(*fields.Name)
	}
	if fields.Placement != nil && strings.TrimSpace(*fields.Placement) != "" {
		bot.Placement = strings.TrimSpace(*fields.Placement)
	}
	if fields.ApprovalMode != nil && strings.TrimSpace(*fields.ApprovalMode) != "" {
		bot.ApprovalMode = strings.TrimSpace(*fields.ApprovalMode)
	}
	if fields.MemoryOn != nil {
		bot.MemoryOn = *fields.MemoryOn
	}
}

// --- Unified SQLStore for hugo-cloud (PostgreSQL & SQLite) ---

type sqlTxKey struct {
	store *SQLStore
}

// SQLStore is a unified GORM-backed persistence layer for hugo-cloud that
// implements ports.Tx, ConfigStore, ConvergingConfigStore, ConflictStore,
// IdempotencyStore, and DeviceLister over ONE shared *gorm.DB and transaction
// context. Using SQLStore across RoleHub and RoleAPI ensures conflict cards
// and idempotency records survive restarts and multi-replica hops, and that
// PutConfigIfVersion + ResolveCardIfOpen execute atomically in the exact same
// SQL transaction without PostgreSQL split-commits or SQLite deadlocks.
type SQLStore struct {
	db     *gorm.DB
	clock  ports.Clock
	spSeq  atomic.Uint64
	initMu sync.Mutex
	inited bool
}

var (
	_ ports.Tx              = (*SQLStore)(nil)
	_ ConfigStore           = (*SQLStore)(nil)
	_ ConvergingConfigStore = (*SQLStore)(nil)
	_ ConflictStore         = (*SQLStore)(nil)
	_ CardInserter          = (*SQLStore)(nil)
	_ CardEnqueueClaimer    = (*SQLStore)(nil)
	_ IdempotencyStore      = (*SQLStore)(nil)
	_ DeviceLister          = (*SQLStore)(nil)
)

// NewSQLStore constructs a unified GORM-backed SQLStore over db. No eager DB
// I/O is performed at construction time; sync_conflict_* tables are created
// idempotently on first use.
func NewSQLStore(db *gorm.DB, clock ports.Clock) (*SQLStore, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: gorm db is required", ports.ErrInvalidInput)
	}
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &SQLStore{db: db, clock: clock}, nil
}

func (s *SQLStore) isPostgres() bool {
	return s != nil && s.db != nil && s.db.Dialector != nil &&
		strings.EqualFold(s.db.Dialector.Name(), "postgres")
}

func (s *SQLStore) ensureSchema(ctx context.Context) error {
	s.initMu.Lock()
	defer s.initMu.Unlock()
	if s.inited {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	err := retrySQLiteBusy(ctx, s.isPostgres(), func() error {
		stmts := conflictSchemaDDL()
		for _, stmt := range stmts {
			if err := s.db.WithContext(ctx).Exec(stmt).Error; err != nil {
				return fmt.Errorf("sync/conflict: ensure sql schema: %w", err)
			}
		}
		return s.ensureAdditiveColumns(ctx)
	})
	if err != nil {
		return err
	}
	s.inited = true
	return nil
}

type schemaColumnDef struct {
	table  string
	column string
	ddl    string
}

func additiveSchemaColumns() []schemaColumnDef {
	return []schemaColumnDef{
		{table: "sync_conflict_cards", column: "local_clear_text", ddl: "INTEGER NOT NULL DEFAULT 0"},
		{table: "sync_conflict_cards", column: "cloud_clear_text", ddl: "INTEGER NOT NULL DEFAULT 0"},
		{table: "sync_conflict_cards", column: "command_claimed_at_ns", ddl: "BIGINT NOT NULL DEFAULT 0"},
		{table: "sync_config_objects", column: "clear_text", ddl: "INTEGER NOT NULL DEFAULT 0"},
	}
}

func (s *SQLStore) ensureAdditiveColumns(ctx context.Context) error {
	db := s.db.WithContext(ctx)
	if s.isPostgres() {
		for _, col := range additiveSchemaColumns() {
			stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s %s", col.table, col.column, col.ddl)
			if err := db.Exec(stmt).Error; err != nil {
				return fmt.Errorf("sync/conflict: ensure postgres column %s.%s: %w", col.table, col.column, err)
			}
		}
		return nil
	}
	existing := make(map[string]map[string]bool)
	for _, col := range additiveSchemaColumns() {
		cols, ok := existing[col.table]
		if !ok {
			cols = make(map[string]bool)
			var info []struct {
				Name string `gorm:"column:name"`
			}
			if err := db.Raw("PRAGMA table_info(" + col.table + ")").Scan(&info).Error; err != nil {
				return fmt.Errorf("sync/conflict: inspect sqlite table %s: %w", col.table, err)
			}
			for _, row := range info {
				cols[strings.ToLower(strings.TrimSpace(row.Name))] = true
			}
			existing[col.table] = cols
		}
		if !cols[strings.ToLower(col.column)] {
			stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", col.table, col.column, col.ddl)
			if err := db.Exec(stmt).Error; err != nil {
				return fmt.Errorf("sync/conflict: add sqlite column %s.%s: %w", col.table, col.column, err)
			}
			cols[strings.ToLower(col.column)] = true
		}
	}
	return nil
}

func conflictSchemaDDL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS sync_conflict_cards (
			id                    TEXT NOT NULL,
			account_id            TEXT NOT NULL,
			device_id             TEXT NOT NULL,
			bot_id                TEXT NOT NULL DEFAULT '',
			object_type           TEXT NOT NULL,
			object_id             TEXT NOT NULL,
			field                 TEXT NOT NULL DEFAULT '',
			base_version          BIGINT NOT NULL,
			local_version         BIGINT NOT NULL,
			cloud_version         BIGINT NOT NULL,
			local_text            TEXT NOT NULL DEFAULT '',
			cloud_text            TEXT NOT NULL DEFAULT '',
			local_clear_text      INTEGER NOT NULL DEFAULT 0,
			cloud_clear_text      INTEGER NOT NULL DEFAULT 0,
			local_snapshot        TEXT NOT NULL DEFAULT '',
			cloud_snapshot        TEXT NOT NULL DEFAULT '',
			source_seq            BIGINT NOT NULL DEFAULT 0,
			command_cseq          BIGINT NOT NULL DEFAULT 0,
			command_claimed_at_ns BIGINT NOT NULL DEFAULT 0,
			summary               TEXT NOT NULL DEFAULT '',
			status                TEXT NOT NULL,
			resolution_json       TEXT NOT NULL DEFAULT '',
			created_at            TEXT NOT NULL,
			resolved_at           TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (account_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_sync_conflict_cards_source
			ON sync_conflict_cards (account_id, device_id, source_seq, object_type, object_id)
			WHERE source_seq > 0`,
		`CREATE TABLE IF NOT EXISTS sync_applied_events (
			account_id      TEXT NOT NULL,
			device_id       TEXT NOT NULL,
			source_seq      BIGINT NOT NULL,
			object_type     TEXT NOT NULL,
			object_id       TEXT NOT NULL,
			applied_version BIGINT NOT NULL,
			applied_at      TEXT NOT NULL,
			PRIMARY KEY (account_id, device_id, source_seq, object_type, object_id)
		)`,
		`CREATE TABLE IF NOT EXISTS sync_conflict_idempotency (
			account_id   TEXT NOT NULL,
			idem_key     TEXT NOT NULL,
			request_hash TEXT NOT NULL,
			result_json  TEXT NOT NULL,
			created_at   TEXT NOT NULL,
			expires_at   TEXT NOT NULL,
			PRIMARY KEY (account_id, idem_key)
		)`,
		`CREATE TABLE IF NOT EXISTS sync_config_objects (
			account_id  TEXT NOT NULL,
			object_type TEXT NOT NULL,
			id          TEXT NOT NULL,
			field       TEXT NOT NULL DEFAULT '',
			version     BIGINT NOT NULL,
			text        TEXT NOT NULL DEFAULT '',
			clear_text  INTEGER NOT NULL DEFAULT 0,
			snapshot    TEXT NOT NULL DEFAULT '',
			updated_by  TEXT NOT NULL DEFAULT '',
			updated_at  TEXT NOT NULL,
			PRIMARY KEY (account_id, object_type, id)
		)`,
	}
}

func (s *SQLStore) txFromCtx(ctx context.Context) (*gorm.DB, bool) {
	if ctx == nil {
		return nil, false
	}
	tx, ok := ctx.Value(sqlTxKey{store: s}).(*gorm.DB)
	return tx, ok && tx != nil
}

func isSQLiteBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "sqlite_busy")
}

func retrySQLiteBusy(ctx context.Context, isPostgres bool, fn func() error) error {
	const maxAttempts = 12
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err := fn()
		if err == nil || isPostgres || !isSQLiteBusyError(err) {
			return err
		}
		lastErr = err
		delay := time.Duration(5*(attempt+1)) * time.Millisecond
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return lastErr
}

func (s *SQLStore) withDB(ctx context.Context, acct string, fn func(db *gorm.DB) error) error {
	if tx, ok := s.txFromCtx(ctx); ok {
		return fn(tx)
	}
	if err := s.ensureSchema(ctx); err != nil {
		return err
	}
	if s.isPostgres() && acct != "" {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error; err != nil {
				return err
			}
			return fn(tx)
		})
	}
	return retrySQLiteBusy(ctx, s.isPostgres(), func() error {
		return fn(s.db.WithContext(ctx))
	})
}

// InTx executes fn inside a single atomic GORM transaction bound to this
// SQLStore. Nested calls run inside savepoints. On PostgreSQL, sets
// `app.account_id` transaction-locally for RLS.
func (s *SQLStore) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if fn == nil {
		return fmt.Errorf("%w: nil transaction callback", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if existing, ok := s.txFromCtx(ctx); ok {
		sp := fmt.Sprintf("sp_sync_conflict_%d", s.spSeq.Add(1))
		if err := existing.Exec("SAVEPOINT " + sp).Error; err != nil {
			return err
		}
		var err error
		defer func() {
			if r := recover(); r != nil {
				_ = existing.Exec("ROLLBACK TO SAVEPOINT " + sp).Error
				_ = existing.Exec("RELEASE SAVEPOINT " + sp).Error
				panic(r)
			}
		}()
		if err = fn(ctx); err != nil {
			_ = existing.Exec("ROLLBACK TO SAVEPOINT " + sp).Error
			_ = existing.Exec("RELEASE SAVEPOINT " + sp).Error
			return err
		}
		return existing.Exec("RELEASE SAVEPOINT " + sp).Error
	}

	if err := s.ensureSchema(ctx); err != nil {
		return err
	}
	acct, _ := ports.AccountFromContext(ctx)
	return retrySQLiteBusy(ctx, s.isPostgres(), func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if s.isPostgres() && acct != "" {
				if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error; err != nil {
					return err
				}
			}
			txCtx := context.WithValue(ctx, sqlTxKey{store: s}, tx)
			return fn(txCtx)
		})
	})
}

type sqlConflictCardRow struct {
	ID                 string `gorm:"column:id"`
	AccountID          string `gorm:"column:account_id"`
	DeviceID           string `gorm:"column:device_id"`
	BotID              string `gorm:"column:bot_id"`
	ObjectType         string `gorm:"column:object_type"`
	ObjectID           string `gorm:"column:object_id"`
	Field              string `gorm:"column:field"`
	BaseVersion        int64  `gorm:"column:base_version"`
	LocalVersion       int64  `gorm:"column:local_version"`
	CloudVersion       int64  `gorm:"column:cloud_version"`
	LocalText          string `gorm:"column:local_text"`
	CloudText          string `gorm:"column:cloud_text"`
	LocalClearText     int    `gorm:"column:local_clear_text"`
	CloudClearText     int    `gorm:"column:cloud_clear_text"`
	LocalSnapshot      string `gorm:"column:local_snapshot"`
	CloudSnapshot      string `gorm:"column:cloud_snapshot"`
	SourceSeq          int64  `gorm:"column:source_seq"`
	CommandCSeq        int64  `gorm:"column:command_cseq"`
	CommandClaimedAtNS int64  `gorm:"column:command_claimed_at_ns"`
	Summary            string `gorm:"column:summary"`
	Status             string `gorm:"column:status"`
	ResolutionJSON     string `gorm:"column:resolution_json"`
	CreatedAt          string `gorm:"column:created_at"`
	ResolvedAt         string `gorm:"column:resolved_at"`
}

func (sqlConflictCardRow) TableName() string { return "sync_conflict_cards" }

type sqlConfigObjectRow struct {
	AccountID  string `gorm:"column:account_id"`
	ObjectType string `gorm:"column:object_type"`
	ID         string `gorm:"column:id"`
	Field      string `gorm:"column:field"`
	Version    int64  `gorm:"column:version"`
	Text       string `gorm:"column:text"`
	ClearText  int    `gorm:"column:clear_text"`
	Snapshot   string `gorm:"column:snapshot"`
	UpdatedBy  string `gorm:"column:updated_by"`
	UpdatedAt  string `gorm:"column:updated_at"`
}

func (sqlConfigObjectRow) TableName() string { return "sync_config_objects" }

type sqlAppliedEventRow struct {
	AccountID      string `gorm:"column:account_id"`
	DeviceID       string `gorm:"column:device_id"`
	SourceSeq      int64  `gorm:"column:source_seq"`
	ObjectType     string `gorm:"column:object_type"`
	ObjectID       string `gorm:"column:object_id"`
	AppliedVersion int64  `gorm:"column:applied_version"`
	AppliedAt      string `gorm:"column:applied_at"`
}

func (sqlAppliedEventRow) TableName() string { return "sync_applied_events" }

type sqlIdempotencyRow struct {
	AccountID   string `gorm:"column:account_id"`
	IdemKey     string `gorm:"column:idem_key"`
	RequestHash string `gorm:"column:request_hash"`
	ResultJSON  string `gorm:"column:result_json"`
	CreatedAt   string `gorm:"column:created_at"`
	ExpiresAt   string `gorm:"column:expires_at"`
}

func (sqlIdempotencyRow) TableName() string { return "sync_conflict_idempotency" }

func (s *SQLStore) GetConfig(ctx context.Context, objectType ObjectType, id string) (ConfigObject, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConfigObject{}, err
	}
	id = strings.TrimSpace(id)
	objectType = ObjectType(strings.TrimSpace(string(objectType)))
	if id == "" || objectType == "" {
		return ConfigObject{}, ports.ErrNotFound
	}

	var out ConfigObject
	err = s.withDB(ctx, acct, func(db *gorm.DB) error {
		if objectType == ObjectTypeBot {
			var bot bots.Bot
			qErr := db.Where(`"id" = ? AND "account_id" = ? AND "deleted_at" IS NULL`, id, acct).Take(&bot).Error
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			if qErr != nil {
				return qErr
			}
			out = botModelToConfigObject(bot)
			return nil
		}
		var row sqlConfigObjectRow
		qErr := db.Table("sync_config_objects").
			Where("account_id = ? AND object_type = ? AND id = ?", acct, string(objectType), id).
			Take(&row).Error
		if errors.Is(qErr, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if qErr != nil {
			return qErr
		}
		out = configObjectFromSQLRow(row)
		return nil
	})
	if err != nil {
		return ConfigObject{}, err
	}
	return out, nil
}

func (s *SQLStore) PutConfigIfVersion(ctx context.Context, obj ConfigObject, baseVersion int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if baseVersion < 0 {
		return fmt.Errorf("%w: negative baseVersion", ports.ErrInvalidInput)
	}
	obj.AccountID = acct
	obj.ID = strings.TrimSpace(obj.ID)
	obj.ObjectType = ObjectType(strings.TrimSpace(string(obj.ObjectType)))
	if obj.ID == "" || obj.ObjectType == "" {
		return fmt.Errorf("%w: object_type and id are required", ports.ErrInvalidInput)
	}
	snap, err := normalizeOptionalJSON(obj.Snapshot)
	if err != nil {
		return err
	}
	obj.Snapshot = snap

	return s.withDB(ctx, acct, func(db *gorm.DB) error {
		if obj.ObjectType == ObjectTypeBot {
			return s.putBotConfigTx(db, acct, obj, baseVersion)
		}
		return s.putGenericConfigTx(db, acct, obj, baseVersion)
	})
}

func (s *SQLStore) putBotConfigTx(db *gorm.DB, acct string, obj ConfigObject, baseVersion int64) error {
	if baseVersion == 0 {
		now := obj.UpdatedAt.UTC()
		if now.IsZero() {
			now = s.clock.Now().UTC()
		}
		bot := bots.Bot{
			ID:           obj.ID,
			AccountID:    acct,
			Name:         obj.ID,
			Instructions: obj.Text,
			Models:       bots.JSON(`{}`),
			Placement:    "host",
			ApprovalMode: "balanced",
			MemoryOn:     true,
			Version:      max(obj.Version, 1),
			CreatedAt:    now,
		}
		applyBotModelConfig(&bot, obj, false)
		res := db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoNothing: true,
		}).Create(&bot)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	}

	var existing bots.Bot
	qErr := db.Where(`"id" = ? AND "account_id" = ? AND "deleted_at" IS NULL`, obj.ID, acct).Take(&existing).Error
	if errors.Is(qErr, gorm.ErrRecordNotFound) {
		return ports.ErrNotFound
	}
	if qErr != nil {
		return qErr
	}
	if existing.Version != baseVersion {
		return ports.ErrConflict
	}

	applyBotModelConfig(&existing, obj, true)
	nextVersion := obj.Version
	if nextVersion <= baseVersion {
		nextVersion = baseVersion + 1
	}
	res := db.Model(&bots.Bot{}).
		Where(`"id" = ? AND "account_id" = ? AND "version" = ? AND "deleted_at" IS NULL`, obj.ID, acct, baseVersion).
		Updates(map[string]any{
			"name":          existing.Name,
			"instructions":  existing.Instructions,
			"placement":     existing.Placement,
			"approval_mode": existing.ApprovalMode,
			"memory_on":     existing.MemoryOn,
			"version":       nextVersion,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

func (s *SQLStore) putGenericConfigTx(db *gorm.DB, acct string, obj ConfigObject, baseVersion int64) error {
	now := obj.UpdatedAt.UTC()
	if now.IsZero() {
		now = s.clock.Now().UTC()
	}
	if baseVersion == 0 {
		ver := max(obj.Version, 1)
		textVal, clearText := resolveGenericConfigText("", false, false, obj)
		row := sqlConfigObjectRow{
			AccountID:  acct,
			ObjectType: string(obj.ObjectType),
			ID:         obj.ID,
			Field:      obj.Field,
			Version:    ver,
			Text:       textVal,
			ClearText:  boolToInt(clearText),
			Snapshot:   string(obj.Snapshot),
			UpdatedBy:  obj.UpdatedBy,
			UpdatedAt:  now.Format(time.RFC3339Nano),
		}
		res := db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "account_id"}, {Name: "object_type"}, {Name: "id"}},
			DoNothing: true,
		}).Create(&row)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	}

	var existing sqlConfigObjectRow
	qErr := db.Table("sync_config_objects").
		Where("account_id = ? AND object_type = ? AND id = ?", acct, string(obj.ObjectType), obj.ID).
		Take(&existing).Error
	if errors.Is(qErr, gorm.ErrRecordNotFound) {
		return ports.ErrNotFound
	}
	if qErr != nil {
		return qErr
	}
	if existing.Version != baseVersion {
		return ports.ErrConflict
	}

	nextVersion := obj.Version
	if nextVersion <= baseVersion {
		nextVersion = baseVersion + 1
	}
	textVal, clearText := resolveGenericConfigText(existing.Text, existing.ClearText != 0, true, obj)
	res := db.Table("sync_config_objects").
		Where("account_id = ? AND object_type = ? AND id = ? AND version = ?", acct, string(obj.ObjectType), obj.ID, baseVersion).
		Updates(map[string]any{
			"field":      firstNonEmpty(obj.Field, existing.Field),
			"version":    nextVersion,
			"text":       textVal,
			"clear_text": boolToInt(clearText),
			"snapshot":   string(obj.Snapshot),
			"updated_by": obj.UpdatedBy,
			"updated_at": now.Format(time.RFC3339Nano),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// ApplyResolvedConfig updates a config object to a higher cloud-resolved
// version, skipping idempotently if stored version >= obj.Version.
func (s *SQLStore) ApplyResolvedConfig(ctx context.Context, obj ConfigObject) (bool, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return false, err
	}
	var applied bool
	err := s.InTx(ctx, func(txCtx context.Context) error {
		cur, gErr := s.GetConfig(txCtx, obj.ObjectType, obj.ID)
		if errors.Is(gErr, ports.ErrNotFound) {
			if err := s.PutConfigIfVersion(txCtx, obj, 0); err != nil {
				return err
			}
			applied = true
			return nil
		}
		if gErr != nil {
			return gErr
		}
		if cur.Version >= obj.Version {
			return nil
		}
		if err := s.PutConfigIfVersion(txCtx, obj, cur.Version); err != nil {
			return err
		}
		applied = true
		return nil
	})
	return applied, err
}

func (s *SQLStore) GetCard(ctx context.Context, cardID string) (ConflictCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, err
	}
	cardID = strings.TrimSpace(cardID)
	if cardID == "" {
		return ConflictCard{}, ports.ErrNotFound
	}
	var row sqlConflictCardRow
	err = s.withDB(ctx, acct, func(db *gorm.DB) error {
		qErr := db.Table("sync_conflict_cards").
			Where("account_id = ? AND id = ?", acct, cardID).
			Take(&row).Error
		if errors.Is(qErr, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		return qErr
	})
	if err != nil {
		return ConflictCard{}, err
	}
	return conflictCardFromSQLRow(row)
}

func (s *SQLStore) FindBySource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string) (ConflictCard, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, false, err
	}
	if seq <= 0 {
		return ConflictCard{}, false, nil
	}
	var (
		row   sqlConflictCardRow
		found bool
	)
	err = s.withDB(ctx, acct, func(db *gorm.DB) error {
		qErr := db.Table("sync_conflict_cards").
			Where("account_id = ? AND device_id = ? AND source_seq = ? AND object_type = ? AND object_id = ?",
				acct, strings.TrimSpace(deviceID), seq, strings.TrimSpace(string(objectType)), strings.TrimSpace(objectID)).
			Order("created_at ASC, id ASC").
			Take(&row).Error
		if errors.Is(qErr, gorm.ErrRecordNotFound) {
			return nil
		}
		if qErr != nil {
			return qErr
		}
		found = true
		return nil
	})
	if err != nil || !found {
		return ConflictCard{}, false, err
	}
	card, err := conflictCardFromSQLRow(row)
	if err != nil {
		return ConflictCard{}, false, err
	}
	return card, true, nil
}

func (s *SQLStore) ListCards(ctx context.Context, filter CardFilter) ([]ConflictCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	var rows []sqlConflictCardRow
	err = s.withDB(ctx, acct, func(db *gorm.DB) error {
		q := db.Table("sync_conflict_cards").Where("account_id = ?", acct)
		if filter.Status != "" {
			q = q.Where("status = ?", string(filter.Status))
		}
		if filter.ObjectType != "" {
			q = q.Where("object_type = ?", string(filter.ObjectType))
		}
		if filter.ObjectID != "" {
			q = q.Where("object_id = ?", strings.TrimSpace(filter.ObjectID))
		}
		if filter.DeviceID != "" {
			q = q.Where("device_id = ?", strings.TrimSpace(filter.DeviceID))
		}
		return q.Order("created_at ASC, id ASC").Find(&rows).Error
	})
	if err != nil {
		return nil, err
	}
	out := make([]ConflictCard, 0, len(rows))
	for _, r := range rows {
		card, cErr := conflictCardFromSQLRow(r)
		if cErr != nil {
			return nil, cErr
		}
		out = append(out, card)
	}
	return out, nil
}

func (s *SQLStore) PutCard(ctx context.Context, card ConflictCard) error {
	_, _, err := s.PutCardIfAbsent(ctx, card)
	return err
}

// PutCardIfAbsent inserts card atomically guarded by BOTH the primary key
// `(account_id, id)` and the unique source index
// `(account_id, device_id, source_seq, object_type, object_id) WHERE source_seq > 0`.
// Returns `(card, true, nil)` when this call created the row, or
// `(existing, false, nil)` when another replica already persisted it.
func (s *SQLStore) PutCardIfAbsent(ctx context.Context, card ConflictCard) (ConflictCard, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, false, err
	}
	card.ID = strings.TrimSpace(card.ID)
	if card.ID == "" {
		return ConflictCard{}, false, fmt.Errorf("%w: card id is required", ports.ErrInvalidInput)
	}
	card.AccountID = acct
	row, err := sqlRowFromConflictCard(card)
	if err != nil {
		return ConflictCard{}, false, err
	}
	var (
		stored  ConflictCard
		created bool
	)
	err = s.withDB(ctx, acct, func(db *gorm.DB) error {
		txRes := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if txRes.Error != nil {
			return txRes.Error
		}
		if txRes.RowsAffected > 0 {
			stored = cloneConflictCard(card)
			created = true
			return nil
		}
		var existingRow sqlConflictCardRow
		var qErr error
		if card.SourceSeq > 0 {
			qErr = db.Table("sync_conflict_cards").
				Where("account_id = ? AND device_id = ? AND source_seq = ? AND object_type = ? AND object_id = ?",
					acct, strings.TrimSpace(card.DeviceID), card.SourceSeq, strings.TrimSpace(string(card.ObjectType)), strings.TrimSpace(card.ObjectID)).
				Take(&existingRow).Error
		}
		if card.SourceSeq <= 0 || errors.Is(qErr, gorm.ErrRecordNotFound) {
			qErr = db.Table("sync_conflict_cards").
				Where("account_id = ? AND id = ?", acct, card.ID).
				Take(&existingRow).Error
		}
		if qErr != nil {
			return qErr
		}
		stored, qErr = conflictCardFromSQLRow(existingRow)
		return qErr
	})
	return stored, created, err
}

func (s *SQLStore) UpdateCardCommandCSeq(ctx context.Context, cardID string, cseq int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	cardID = strings.TrimSpace(cardID)
	var claimedAtNS int64
	if cseq == commandCSeqInFlight {
		claimedAtNS = s.clock.Now().UTC().UnixNano()
	}
	return s.withDB(ctx, acct, func(db *gorm.DB) error {
		res := db.Table("sync_conflict_cards").
			Where("account_id = ? AND id = ?", acct, cardID).
			Updates(map[string]any{
				"command_cseq":          cseq,
				"command_claimed_at_ns": claimedAtNS,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
}

func (s *SQLStore) ClaimCardEnqueue(ctx context.Context, cardID string, now, staleBefore time.Time) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	if now.IsZero() {
		now = s.clock.Now().UTC()
	} else {
		now = now.UTC()
	}
	if staleBefore.IsZero() {
		staleBefore = now.Add(-commandCSeqLeaseTTL)
	} else {
		staleBefore = staleBefore.UTC()
	}
	cardID = strings.TrimSpace(cardID)
	var claimed bool
	err = s.withDB(ctx, acct, func(db *gorm.DB) error {
		res := db.Table("sync_conflict_cards").
			Where("account_id = ? AND id = ? AND status = ? AND (command_cseq = 0 OR (command_cseq = ? AND command_claimed_at_ns <= ?))",
				acct, cardID, string(CardStatusOpen), commandCSeqInFlight, staleBefore.UnixNano()).
			Updates(map[string]any{
				"command_cseq":          commandCSeqInFlight,
				"command_claimed_at_ns": now.UnixNano(),
			})
		if res.Error != nil {
			return res.Error
		}
		claimed = res.RowsAffected > 0
		return nil
	})
	return claimed, err
}

func (s *SQLStore) ReleaseCardEnqueue(ctx context.Context, cardID string, claimedAt time.Time) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	cardID = strings.TrimSpace(cardID)
	return s.withDB(ctx, acct, func(db *gorm.DB) error {
		q := db.Table("sync_conflict_cards").
			Where("account_id = ? AND id = ? AND command_cseq = ?", acct, cardID, commandCSeqInFlight)
		if !claimedAt.IsZero() {
			q = q.Where("command_claimed_at_ns = ? OR command_claimed_at_ns = 0", claimedAt.UTC().UnixNano())
		}
		return q.Updates(map[string]any{
			"command_cseq":          0,
			"command_claimed_at_ns": 0,
		}).Error
	})
}

func (s *SQLStore) ResolveCardIfOpen(ctx context.Context, cardID string, res Resolution) (ConflictCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, err
	}
	cardID = strings.TrimSpace(cardID)
	resCopy := cloneResolution(res)
	resolvedAt := resCopy.ResolvedAt.UTC()
	if resolvedAt.IsZero() {
		resolvedAt = s.clock.Now().UTC()
		resCopy.ResolvedAt = resolvedAt
	}
	resJSON, err := json.Marshal(resCopy)
	if err != nil {
		return ConflictCard{}, fmt.Errorf("sync/conflict: marshal resolution: %w", err)
	}

	var updated ConflictCard
	err = s.withDB(ctx, acct, func(db *gorm.DB) error {
		upd := db.Table("sync_conflict_cards").
			Where("account_id = ? AND id = ? AND status = ?", acct, cardID, string(CardStatusOpen)).
			Updates(map[string]any{
				"status":          string(CardStatusResolved),
				"resolution_json": string(resJSON),
				"resolved_at":     resolvedAt.Format(time.RFC3339Nano),
			})
		if upd.Error != nil {
			return upd.Error
		}
		if upd.RowsAffected == 0 {
			var status string
			qErr := db.Table("sync_conflict_cards").
				Select("status").
				Where("account_id = ? AND id = ?", acct, cardID).
				Take(&status).Error
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			if qErr != nil {
				return qErr
			}
			return ErrAlreadyResolved
		}
		var row sqlConflictCardRow
		if qErr := db.Table("sync_conflict_cards").
			Where("account_id = ? AND id = ?", acct, cardID).
			Take(&row).Error; qErr != nil {
			return qErr
		}
		var cErr error
		updated, cErr = conflictCardFromSQLRow(row)
		return cErr
	})
	return updated, err
}

func (s *SQLStore) UpdateResolutionProgress(
	ctx context.Context,
	cardID string,
	commandCSeqs map[string]int64,
	skippedDevices []string,
	eventPublished bool,
) (ConflictCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, err
	}
	cardID = strings.TrimSpace(cardID)
	var updated ConflictCard
	err = s.withDB(ctx, acct, func(db *gorm.DB) error {
		var row sqlConflictCardRow
		qErr := db.Table("sync_conflict_cards").
			Where("account_id = ? AND id = ?", acct, cardID).
			Take(&row).Error
		if errors.Is(qErr, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if qErr != nil {
			return qErr
		}
		card, cErr := conflictCardFromSQLRow(row)
		if cErr != nil {
			return cErr
		}
		if card.Resolution == nil {
			return fmt.Errorf("%w: conflict card has no resolution", ports.ErrConflict)
		}
		mergeResolutionProgress(card.Resolution, commandCSeqs, skippedDevices, eventPublished)
		resJSON, mErr := json.Marshal(card.Resolution)
		if mErr != nil {
			return fmt.Errorf("sync/conflict: marshal resolution progress: %w", mErr)
		}
		if uErr := db.Table("sync_conflict_cards").
			Where("account_id = ? AND id = ?", acct, cardID).
			Update("resolution_json", string(resJSON)).Error; uErr != nil {
			return uErr
		}
		updated = cloneConflictCard(card)
		return nil
	})
	return updated, err
}

func (s *SQLStore) RecordAppliedSource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string, appliedVersion int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if seq <= 0 {
		return nil
	}
	row := sqlAppliedEventRow{
		AccountID:      acct,
		DeviceID:       strings.TrimSpace(deviceID),
		SourceSeq:      seq,
		ObjectType:     strings.TrimSpace(string(objectType)),
		ObjectID:       strings.TrimSpace(objectID),
		AppliedVersion: appliedVersion,
		AppliedAt:      s.clock.Now().UTC().Format(time.RFC3339Nano),
	}
	return s.withDB(ctx, acct, func(db *gorm.DB) error {
		return db.Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "account_id"}, {Name: "device_id"}, {Name: "source_seq"},
				{Name: "object_type"}, {Name: "object_id"},
			},
			DoNothing: true,
		}).Create(&row).Error
	})
}

func (s *SQLStore) FindAppliedSource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string) (int64, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, false, err
	}
	if seq <= 0 {
		return 0, false, nil
	}
	var (
		row   sqlAppliedEventRow
		found bool
	)
	err = s.withDB(ctx, acct, func(db *gorm.DB) error {
		qErr := db.Table("sync_applied_events").
			Where("account_id = ? AND device_id = ? AND source_seq = ? AND object_type = ? AND object_id = ?",
				acct, strings.TrimSpace(deviceID), seq, strings.TrimSpace(string(objectType)), strings.TrimSpace(objectID)).
			Take(&row).Error
		if errors.Is(qErr, gorm.ErrRecordNotFound) {
			return nil
		}
		if qErr != nil {
			return qErr
		}
		found = true
		return nil
	})
	if err != nil || !found {
		return 0, false, err
	}
	return row.AppliedVersion, true, nil
}

// Get retrieves an unexpired ResolveIdempotencyRecord from SQL persistence.
func (s *SQLStore) Get(ctx context.Context, key string) (ResolveIdempotencyRecord, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ResolveIdempotencyRecord{}, false, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return ResolveIdempotencyRecord{}, false, nil
	}
	var (
		row   sqlIdempotencyRow
		found bool
	)
	err = s.withDB(ctx, acct, func(db *gorm.DB) error {
		qErr := db.Table("sync_conflict_idempotency").
			Where("account_id = ? AND idem_key = ?", acct, key).
			Take(&row).Error
		if errors.Is(qErr, gorm.ErrRecordNotFound) {
			return nil
		}
		if qErr != nil {
			return qErr
		}
		found = true
		return nil
	})
	if err != nil || !found {
		return ResolveIdempotencyRecord{}, false, err
	}
	rec, err := idempotencyRecordFromSQLRow(row)
	if err != nil {
		return ResolveIdempotencyRecord{}, false, err
	}
	if !rec.ExpiresAt.IsZero() && !s.clock.Now().UTC().Before(rec.ExpiresAt.UTC()) {
		_ = s.withDB(ctx, acct, func(db *gorm.DB) error {
			return db.Table("sync_conflict_idempotency").
				Where("account_id = ? AND idem_key = ?", acct, key).
				Delete(&sqlIdempotencyRow{}).Error
		})
		return ResolveIdempotencyRecord{}, false, nil
	}
	return rec, true, nil
}

// Put persists a tenant-scoped ResolveIdempotencyRecord in SQL storage.
func (s *SQLStore) Put(ctx context.Context, rec ResolveIdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	rec.AccountID = acct
	rec.Key = strings.TrimSpace(rec.Key)
	if rec.Key == "" {
		return fmt.Errorf("%w: idempotency key is required", ports.ErrInvalidInput)
	}
	resJSON, err := json.Marshal(rec.Result)
	if err != nil {
		return fmt.Errorf("sync/conflict: marshal idempotency result: %w", err)
	}
	createdAt := rec.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = s.clock.Now().UTC()
	}
	expiresAt := ""
	if !rec.ExpiresAt.IsZero() {
		expiresAt = rec.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	row := sqlIdempotencyRow{
		AccountID:   acct,
		IdemKey:     rec.Key,
		RequestHash: rec.RequestHash,
		ResultJSON:  string(resJSON),
		CreatedAt:   createdAt.Format(time.RFC3339Nano),
		ExpiresAt:   expiresAt,
	}
	return s.withDB(ctx, acct, func(db *gorm.DB) error {
		return db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "account_id"}, {Name: "idem_key"}},
			DoUpdates: clause.AssignmentColumns([]string{"request_hash", "result_json", "created_at", "expires_at"}),
		}).Create(&row).Error
	})
}

// ListActiveDeviceIDs lists all active (non-revoked) devices belonging to the
// account in ctx directly from the shared `devices` table.
func (s *SQLStore) ListActiveDeviceIDs(ctx context.Context) ([]string, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	var rawIDs []string
	err = s.withDB(ctx, acct, func(db *gorm.DB) error {
		return db.Table("devices").
			Where("account_id = ? AND revoked_at IS NULL", acct).
			Order("id ASC").
			Pluck("id", &rawIDs).Error
	})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rawIDs))
	for _, id := range rawIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	sort.Strings(out)
	return out, nil
}

func configObjectFromSQLRow(r sqlConfigObjectRow) ConfigObject {
	var snap json.RawMessage
	if r.Snapshot != "" {
		snap = json.RawMessage(r.Snapshot)
	}
	updatedAt, _ := time.Parse(time.RFC3339Nano, r.UpdatedAt)
	return ConfigObject{
		AccountID:  strings.TrimSpace(r.AccountID),
		ObjectType: ObjectType(strings.TrimSpace(r.ObjectType)),
		ID:         strings.TrimSpace(r.ID),
		Field:      r.Field,
		Version:    r.Version,
		Text:       r.Text,
		ClearText:  r.ClearText != 0 && r.Text == "",
		Snapshot:   snap,
		UpdatedBy:  r.UpdatedBy,
		UpdatedAt:  updatedAt.UTC(),
	}
}

func sqlRowFromConflictCard(card ConflictCard) (sqlConflictCardRow, error) {
	resJSON := ""
	if card.Resolution != nil {
		b, err := json.Marshal(card.Resolution)
		if err != nil {
			return sqlConflictCardRow{}, fmt.Errorf("sync/conflict: marshal card resolution: %w", err)
		}
		resJSON = string(b)
	}
	resolvedAt := ""
	if card.ResolvedAt != nil && !card.ResolvedAt.IsZero() {
		resolvedAt = card.ResolvedAt.UTC().Format(time.RFC3339Nano)
	}
	createdAt := card.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	var claimedAtNS int64
	if card.CommandCSeq == commandCSeqInFlight {
		if card.CommandClaimedAt != nil && !card.CommandClaimedAt.IsZero() {
			claimedAtNS = card.CommandClaimedAt.UTC().UnixNano()
		} else {
			claimedAtNS = createdAt.UnixNano()
		}
	}
	return sqlConflictCardRow{
		ID:                 card.ID,
		AccountID:          card.AccountID,
		DeviceID:           card.DeviceID,
		BotID:              card.BotID,
		ObjectType:         string(card.ObjectType),
		ObjectID:           card.ObjectID,
		Field:              card.Field,
		BaseVersion:        card.BaseVersion,
		LocalVersion:       card.LocalVersion,
		CloudVersion:       card.CloudVersion,
		LocalText:          card.LocalText,
		CloudText:          card.CloudText,
		LocalClearText:     boolToInt(card.LocalClearText),
		CloudClearText:     boolToInt(card.CloudClearText),
		LocalSnapshot:      string(card.LocalSnapshot),
		CloudSnapshot:      string(card.CloudSnapshot),
		SourceSeq:          card.SourceSeq,
		CommandCSeq:        card.CommandCSeq,
		CommandClaimedAtNS: claimedAtNS,
		Summary:            card.Summary,
		Status:             string(card.Status),
		ResolutionJSON:     resJSON,
		CreatedAt:          createdAt.Format(time.RFC3339Nano),
		ResolvedAt:         resolvedAt,
	}, nil
}

func conflictCardFromSQLRow(r sqlConflictCardRow) (ConflictCard, error) {
	createdAt, _ := time.Parse(time.RFC3339Nano, r.CreatedAt)
	var resolvedAt *time.Time
	if r.ResolvedAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, r.ResolvedAt); err == nil {
			utc := t.UTC()
			resolvedAt = &utc
		}
	}
	var claimedAt *time.Time
	if r.CommandClaimedAtNS > 0 {
		t := time.Unix(0, r.CommandClaimedAtNS).UTC()
		claimedAt = &t
	}
	var resolution *Resolution
	if strings.TrimSpace(r.ResolutionJSON) != "" {
		var res Resolution
		if err := json.Unmarshal([]byte(r.ResolutionJSON), &res); err != nil {
			return ConflictCard{}, fmt.Errorf("sync/conflict: unmarshal card resolution: %w", err)
		}
		resolution = &res
	}
	var localSnap, cloudSnap json.RawMessage
	if r.LocalSnapshot != "" {
		localSnap = json.RawMessage(r.LocalSnapshot)
	}
	if r.CloudSnapshot != "" {
		cloudSnap = json.RawMessage(r.CloudSnapshot)
	}
	return ConflictCard{
		ID:               strings.TrimSpace(r.ID),
		AccountID:        strings.TrimSpace(r.AccountID),
		DeviceID:         strings.TrimSpace(r.DeviceID),
		BotID:            strings.TrimSpace(r.BotID),
		ObjectType:       ObjectType(strings.TrimSpace(r.ObjectType)),
		ObjectID:         strings.TrimSpace(r.ObjectID),
		Field:            r.Field,
		BaseVersion:      r.BaseVersion,
		LocalVersion:     r.LocalVersion,
		CloudVersion:     r.CloudVersion,
		LocalText:        r.LocalText,
		CloudText:        r.CloudText,
		LocalClearText:   r.LocalClearText != 0,
		CloudClearText:   r.CloudClearText != 0,
		LocalSnapshot:    localSnap,
		CloudSnapshot:    cloudSnap,
		SourceSeq:        r.SourceSeq,
		CommandCSeq:      r.CommandCSeq,
		CommandClaimedAt: claimedAt,
		Summary:          r.Summary,
		Status:           CardStatus(r.Status),
		Resolution:       resolution,
		CreatedAt:        createdAt.UTC(),
		ResolvedAt:       resolvedAt,
	}, nil
}

func idempotencyRecordFromSQLRow(r sqlIdempotencyRow) (ResolveIdempotencyRecord, error) {
	var result ResolveResult
	if err := json.Unmarshal([]byte(r.ResultJSON), &result); err != nil {
		return ResolveIdempotencyRecord{}, fmt.Errorf("sync/conflict: unmarshal idempotency result: %w", err)
	}
	createdAt, _ := time.Parse(time.RFC3339Nano, r.CreatedAt)
	var expiresAt time.Time
	if r.ExpiresAt != "" {
		expiresAt, _ = time.Parse(time.RFC3339Nano, r.ExpiresAt)
	}
	return ResolveIdempotencyRecord{
		AccountID:   strings.TrimSpace(r.AccountID),
		Key:         strings.TrimSpace(r.IdemKey),
		RequestHash: r.RequestHash,
		Result:      result,
		CreatedAt:   createdAt.UTC(),
		ExpiresAt:   expiresAt.UTC(),
	}, nil
}

func mergeResolutionProgress(res *Resolution, commandCSeqs map[string]int64, skippedDevices []string, eventPublished bool) {
	if res == nil {
		return
	}
	if len(commandCSeqs) > 0 {
		if res.CommandCSeqs == nil {
			res.CommandCSeqs = make(map[string]int64, len(commandCSeqs))
		}
		for k, v := range commandCSeqs {
			if trimmed := strings.TrimSpace(k); trimmed != "" && v > 0 {
				res.CommandCSeqs[trimmed] = v
			}
		}
	}
	if len(skippedDevices) > 0 {
		seen := make(map[string]struct{}, len(res.SkippedDevices)+len(skippedDevices))
		for _, d := range res.SkippedDevices {
			if trimmed := strings.TrimSpace(d); trimmed != "" {
				seen[trimmed] = struct{}{}
			}
		}
		for _, d := range skippedDevices {
			if trimmed := strings.TrimSpace(d); trimmed != "" {
				seen[trimmed] = struct{}{}
			}
		}
		merged := make([]string, 0, len(seen))
		for d := range seen {
			merged = append(merged, d)
		}
		sort.Strings(merged)
		res.SkippedDevices = merged
	}
	if eventPublished {
		res.EventPublished = true
	}
}

// --- In-memory stores (for lightweight unit tests & fallback) ---

type configKey struct {
	accountID  string
	objectType ObjectType
	id         string
}

// MemoryConfigStore is a thread-safe, tenant-isolated in-memory ConfigStore
// enforcing strict optimistic CAS version checks.
type MemoryConfigStore struct {
	mu      sync.RWMutex
	objects map[configKey]ConfigObject
}

// NewMemoryConfigStore creates an empty MemoryConfigStore.
func NewMemoryConfigStore() *MemoryConfigStore {
	return &MemoryConfigStore{
		objects: make(map[configKey]ConfigObject),
	}
}

// Seed directly inserts or overwrites a config object for the account in ctx
// (useful for tests or initial device snapshots).
func (m *MemoryConfigStore) Seed(ctx context.Context, obj ConfigObject) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	obj.AccountID = acct
	obj.ID = strings.TrimSpace(obj.ID)
	obj.ObjectType = ObjectType(strings.TrimSpace(string(obj.ObjectType)))
	if obj.ID == "" || obj.ObjectType == "" {
		return fmt.Errorf("%w: object_type and id are required", ports.ErrInvalidInput)
	}
	if obj.Version < 0 {
		return fmt.Errorf("%w: version must be >= 0", ports.ErrInvalidInput)
	}
	snap, err := normalizeOptionalJSON(obj.Snapshot)
	if err != nil {
		return err
	}
	obj.Snapshot = snap
	if obj.Text != "" {
		obj.ClearText = false
	} else {
		obj.ClearText = obj.ClearText || snapshotHasExplicitEmptyText(obj.Snapshot)
	}
	m.mu.Lock()
	m.objects[configKey{accountID: acct, objectType: obj.ObjectType, id: obj.ID}] = cloneConfigObject(obj)
	m.mu.Unlock()
	return nil
}

// GetConfig loads the tenant-scoped ConfigObject or returns ports.ErrNotFound.
func (m *MemoryConfigStore) GetConfig(ctx context.Context, objectType ObjectType, id string) (ConfigObject, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConfigObject{}, err
	}
	id = strings.TrimSpace(id)
	objectType = ObjectType(strings.TrimSpace(string(objectType)))
	if id == "" || objectType == "" {
		return ConfigObject{}, ports.ErrNotFound
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj, ok := m.objects[configKey{accountID: acct, objectType: objectType, id: id}]
	if !ok {
		return ConfigObject{}, ports.ErrNotFound
	}
	return cloneConfigObject(obj), nil
}

// PutConfigIfVersion atomically creates (baseVersion == 0) or updates
// (baseVersion > 0) a ConfigObject guarded by stored version == baseVersion.
func (m *MemoryConfigStore) PutConfigIfVersion(ctx context.Context, obj ConfigObject, baseVersion int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if baseVersion < 0 {
		return fmt.Errorf("%w: negative baseVersion", ports.ErrInvalidInput)
	}
	obj.AccountID = acct
	obj.ID = strings.TrimSpace(obj.ID)
	obj.ObjectType = ObjectType(strings.TrimSpace(string(obj.ObjectType)))
	if obj.ID == "" || obj.ObjectType == "" {
		return fmt.Errorf("%w: object_type and id are required", ports.ErrInvalidInput)
	}
	snap, err := normalizeOptionalJSON(obj.Snapshot)
	if err != nil {
		return err
	}
	obj.Snapshot = snap

	key := configKey{accountID: acct, objectType: obj.ObjectType, id: obj.ID}
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.objects[key]
	if baseVersion == 0 {
		if exists {
			return ports.ErrConflict
		}
		if obj.Version <= 0 {
			obj.Version = 1
		}
		obj.Text, obj.ClearText = resolveMemoryConfigText("", false, false, obj)
		m.objects[key] = cloneConfigObject(obj)
		return nil
	}
	if !exists {
		return ports.ErrNotFound
	}
	if existing.Version != baseVersion {
		return ports.ErrConflict
	}
	if obj.Version <= baseVersion {
		obj.Version = baseVersion + 1
	}
	obj.Text, obj.ClearText = resolveMemoryConfigText(existing.Text, existing.ClearText, true, obj)
	m.objects[key] = cloneConfigObject(obj)
	return nil
}

func resolveMemoryConfigText(existingText string, existingClearText bool, hasExisting bool, obj ConfigObject) (string, bool) {
	if obj.ObjectType == ObjectTypeBot && obj.Text == "" && !obj.ClearText && len(obj.Snapshot) > 0 {
		fields, hasSnap := parseBotSnapshotPatch(obj.Snapshot)
		if hasSnap && fields.Instructions != nil {
			if *fields.Instructions == "" {
				return "", true
			}
			return *fields.Instructions, false
		}
	}
	return resolveGenericConfigText(existingText, existingClearText, hasExisting, obj)
}

// ApplyResolvedConfig converges the local config object onto obj if obj.Version
// is strictly greater than the currently stored version (or absent). Stale or
// duplicate versions are skipped idempotently.
func (m *MemoryConfigStore) ApplyResolvedConfig(ctx context.Context, obj ConfigObject) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	obj.AccountID = acct
	obj.ID = strings.TrimSpace(obj.ID)
	obj.ObjectType = ObjectType(strings.TrimSpace(string(obj.ObjectType)))
	if obj.ID == "" || obj.ObjectType == "" || obj.Version <= 0 {
		return false, fmt.Errorf("%w: object_type, id, and positive version are required", ports.ErrInvalidInput)
	}
	snap, err := normalizeOptionalJSON(obj.Snapshot)
	if err != nil {
		return false, err
	}
	obj.Snapshot = snap

	key := configKey{accountID: acct, objectType: obj.ObjectType, id: obj.ID}
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, exists := m.objects[key]; exists {
		if existing.Version >= obj.Version {
			return false, nil
		}
		obj.Text, obj.ClearText = resolveMemoryConfigText(existing.Text, existing.ClearText, true, obj)
	} else {
		obj.Text, obj.ClearText = resolveMemoryConfigText("", false, false, obj)
	}
	m.objects[key] = cloneConfigObject(obj)
	return true, nil
}

type cardKey struct {
	accountID string
	cardID    string
}

type sourceKey struct {
	accountID  string
	deviceID   string
	seq        int64
	objectType ObjectType
	objectID   string
}

// MemoryConflictStore is a thread-safe, tenant-isolated in-memory ConflictStore.
type MemoryConflictStore struct {
	mu      sync.RWMutex
	cards   map[cardKey]ConflictCard
	sources map[sourceKey]string // maps conflicting source event -> cardID
	applied map[sourceKey]int64  // maps applied source event -> appliedVersion
}

// NewMemoryConflictStore creates an empty MemoryConflictStore.
func NewMemoryConflictStore() *MemoryConflictStore {
	return &MemoryConflictStore{
		cards:   make(map[cardKey]ConflictCard),
		sources: make(map[sourceKey]string),
		applied: make(map[sourceKey]int64),
	}
}

func (m *MemoryConflictStore) GetCard(ctx context.Context, cardID string) (ConflictCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, err
	}
	cardID = strings.TrimSpace(cardID)
	if cardID == "" {
		return ConflictCard{}, ports.ErrNotFound
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	card, ok := m.cards[cardKey{accountID: acct, cardID: cardID}]
	if !ok {
		return ConflictCard{}, ports.ErrNotFound
	}
	return cloneConflictCard(card), nil
}

func (m *MemoryConflictStore) FindBySource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string) (ConflictCard, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, false, err
	}
	if seq <= 0 {
		return ConflictCard{}, false, nil
	}
	sk := sourceKey{
		accountID:  acct,
		deviceID:   strings.TrimSpace(deviceID),
		seq:        seq,
		objectType: ObjectType(strings.TrimSpace(string(objectType))),
		objectID:   strings.TrimSpace(objectID),
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cardID, ok := m.sources[sk]
	if !ok {
		return ConflictCard{}, false, nil
	}
	card, exists := m.cards[cardKey{accountID: acct, cardID: cardID}]
	if !exists {
		return ConflictCard{}, false, nil
	}
	return cloneConflictCard(card), true, nil
}

func (m *MemoryConflictStore) ListCards(ctx context.Context, filter CardFilter) ([]ConflictCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ConflictCard, 0)
	for k, card := range m.cards {
		if k.accountID != acct {
			continue
		}
		if filter.Status != "" && card.Status != filter.Status {
			continue
		}
		if filter.ObjectType != "" && card.ObjectType != filter.ObjectType {
			continue
		}
		if filter.ObjectID != "" && card.ObjectID != filter.ObjectID {
			continue
		}
		if filter.DeviceID != "" && card.DeviceID != filter.DeviceID {
			continue
		}
		out = append(out, cloneConflictCard(card))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *MemoryConflictStore) PutCard(ctx context.Context, card ConflictCard) error {
	_, _, err := m.PutCardIfAbsent(ctx, card)
	return err
}

func (m *MemoryConflictStore) PutCardIfAbsent(ctx context.Context, card ConflictCard) (ConflictCard, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, false, err
	}
	card.ID = strings.TrimSpace(card.ID)
	if card.ID == "" {
		return ConflictCard{}, false, fmt.Errorf("%w: card id is required", ports.ErrInvalidInput)
	}
	card.AccountID = acct
	ck := cardKey{accountID: acct, cardID: card.ID}

	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, exists := m.cards[ck]; exists {
		return cloneConflictCard(existing), false, nil
	}
	if card.SourceSeq > 0 {
		sk := sourceKey{
			accountID:  acct,
			deviceID:   card.DeviceID,
			seq:        card.SourceSeq,
			objectType: card.ObjectType,
			objectID:   card.ObjectID,
		}
		if existingID, ok := m.sources[sk]; ok {
			if existing, exists := m.cards[cardKey{accountID: acct, cardID: existingID}]; exists {
				return cloneConflictCard(existing), false, nil
			}
		}
		m.sources[sk] = card.ID
	}
	if card.CommandCSeq == commandCSeqInFlight && card.CommandClaimedAt == nil {
		t := card.CreatedAt.UTC()
		if t.IsZero() {
			t = time.Now().UTC()
		}
		card.CommandClaimedAt = &t
	}
	stored := cloneConflictCard(card)
	m.cards[ck] = stored
	return cloneConflictCard(stored), true, nil
}

func (m *MemoryConflictStore) UpdateCardCommandCSeq(ctx context.Context, cardID string, cseq int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	ck := cardKey{accountID: acct, cardID: strings.TrimSpace(cardID)}
	m.mu.Lock()
	defer m.mu.Unlock()
	card, ok := m.cards[ck]
	if !ok {
		return ports.ErrNotFound
	}
	card.CommandCSeq = cseq
	if cseq == commandCSeqInFlight {
		now := time.Now().UTC()
		card.CommandClaimedAt = &now
	} else {
		card.CommandClaimedAt = nil
	}
	m.cards[ck] = card
	return nil
}

func (m *MemoryConflictStore) ClaimCardEnqueue(ctx context.Context, cardID string, now, staleBefore time.Time) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if staleBefore.IsZero() {
		staleBefore = now.Add(-commandCSeqLeaseTTL)
	} else {
		staleBefore = staleBefore.UTC()
	}
	ck := cardKey{accountID: acct, cardID: strings.TrimSpace(cardID)}
	m.mu.Lock()
	defer m.mu.Unlock()
	card, ok := m.cards[ck]
	if !ok {
		return false, nil
	}
	if card.Status != CardStatusOpen {
		return false, nil
	}
	switch card.CommandCSeq {
	case 0:
		// Open card with no command enqueued yet.
	case commandCSeqInFlight:
		if !isClaimExpired(card, staleBefore) {
			return false, nil
		}
	default:
		return false, nil
	}
	card.CommandCSeq = commandCSeqInFlight
	claimedAt := now
	card.CommandClaimedAt = &claimedAt
	m.cards[ck] = card
	return true, nil
}

func (m *MemoryConflictStore) ReleaseCardEnqueue(ctx context.Context, cardID string, claimedAt time.Time) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	ck := cardKey{accountID: acct, cardID: strings.TrimSpace(cardID)}
	m.mu.Lock()
	defer m.mu.Unlock()
	card, ok := m.cards[ck]
	if !ok {
		return ports.ErrNotFound
	}
	if card.CommandCSeq != commandCSeqInFlight {
		return nil
	}
	if !claimedAt.IsZero() && card.CommandClaimedAt != nil && !card.CommandClaimedAt.IsZero() &&
		card.CommandClaimedAt.UTC().UnixNano() != claimedAt.UTC().UnixNano() {
		return nil
	}
	card.CommandCSeq = 0
	card.CommandClaimedAt = nil
	m.cards[ck] = card
	return nil
}

func (m *MemoryConflictStore) ResolveCardIfOpen(ctx context.Context, cardID string, res Resolution) (ConflictCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, err
	}
	ck := cardKey{accountID: acct, cardID: strings.TrimSpace(cardID)}
	m.mu.Lock()
	defer m.mu.Unlock()
	card, ok := m.cards[ck]
	if !ok {
		return ConflictCard{}, ports.ErrNotFound
	}
	if card.Status == CardStatusResolved {
		return ConflictCard{}, ErrAlreadyResolved
	}
	resCopy := cloneResolution(res)
	resolvedAt := resCopy.ResolvedAt.UTC()
	card.Status = CardStatusResolved
	card.Resolution = &resCopy
	card.ResolvedAt = &resolvedAt
	m.cards[ck] = cloneConflictCard(card)
	return cloneConflictCard(card), nil
}

func (m *MemoryConflictStore) UpdateResolutionProgress(
	ctx context.Context,
	cardID string,
	commandCSeqs map[string]int64,
	skippedDevices []string,
	eventPublished bool,
) (ConflictCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, err
	}
	ck := cardKey{accountID: acct, cardID: strings.TrimSpace(cardID)}
	m.mu.Lock()
	defer m.mu.Unlock()
	card, ok := m.cards[ck]
	if !ok {
		return ConflictCard{}, ports.ErrNotFound
	}
	if card.Resolution == nil {
		return ConflictCard{}, fmt.Errorf("%w: conflict card has no resolution", ports.ErrConflict)
	}
	mergeResolutionProgress(card.Resolution, commandCSeqs, skippedDevices, eventPublished)
	m.cards[ck] = cloneConflictCard(card)
	return cloneConflictCard(card), nil
}

func (m *MemoryConflictStore) RecordAppliedSource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string, appliedVersion int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if seq <= 0 {
		return nil
	}
	sk := sourceKey{
		accountID:  acct,
		deviceID:   strings.TrimSpace(deviceID),
		seq:        seq,
		objectType: ObjectType(strings.TrimSpace(string(objectType))),
		objectID:   strings.TrimSpace(objectID),
	}
	m.mu.Lock()
	if _, exists := m.applied[sk]; !exists {
		m.applied[sk] = appliedVersion
	}
	m.mu.Unlock()
	return nil
}

func (m *MemoryConflictStore) FindAppliedSource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string) (int64, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, false, err
	}
	if seq <= 0 {
		return 0, false, nil
	}
	sk := sourceKey{
		accountID:  acct,
		deviceID:   strings.TrimSpace(deviceID),
		seq:        seq,
		objectType: ObjectType(strings.TrimSpace(string(objectType))),
		objectID:   strings.TrimSpace(objectID),
	}
	m.mu.RLock()
	ver, ok := m.applied[sk]
	m.mu.RUnlock()
	return ver, ok, nil
}

// --- Cloud-side conflict Detector ---

// DetectorConfig configures a cloud-side conflict Detector.
type DetectorConfig struct {
	Configs        ConfigStore
	Conflicts      ConflictStore
	Commands       ports.Commands
	CommandsLookup func() ports.Commands
	Tx             ports.Tx
	Bus            ports.Bus
	BusLookup      func() ports.Bus
	Clock          ports.Clock
	Logger         *slog.Logger
	TracerProvider trace.TracerProvider
}

// Detector compares base_version on synced config events against the cloud's
// authoritative version. Matching versions advance via optimistic CAS (recording
// `(device_id, seq)` idempotency); version mismatches preserve the cloud copy
// untouched, record a ConflictCard carrying both versions, enqueue a
// `config_conflict` command to the device, and publish a canonical AsyncAPI
// `config.conflict` event on ports.Bus.
type Detector struct {
	configs        ConfigStore
	conflicts      ConflictStore
	commands       ports.Commands
	commandsLookup func() ports.Commands
	tx             ports.Tx
	bus            ports.Bus
	busLookup      func() ports.Bus
	clock          ports.Clock
	logger         *slog.Logger
	tracer         trace.Tracer

	objMuLock sync.Mutex
	objMus    map[configKey]*sync.Mutex
}

// NewDetector constructs a conflict Detector.
func NewDetector(cfg DetectorConfig) (*Detector, error) {
	if cfg.Configs == nil {
		return nil, fmt.Errorf("%w: config store is required", ports.ErrInvalidInput)
	}
	conflicts := cfg.Conflicts
	if conflicts == nil {
		conflicts = NewMemoryConflictStore()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	tp := cfg.TracerProvider
	if tp == nil {
		tp = tracenoop.NewTracerProvider()
	}
	return &Detector{
		configs:        cfg.Configs,
		conflicts:      conflicts,
		commands:       cfg.Commands,
		commandsLookup: cfg.CommandsLookup,
		tx:             cfg.Tx,
		bus:            cfg.Bus,
		busLookup:      cfg.BusLookup,
		clock:          clk,
		logger:         logger,
		tracer:         tp.Tracer("hugo/internal/sync/conflict/detector"),
		objMus:         make(map[configKey]*sync.Mutex),
	}, nil
}

// Conflicts returns the ConflictStore backing d.
func (d *Detector) Conflicts() ConflictStore {
	if d == nil {
		return nil
	}
	return d.conflicts
}

// Configs returns the ConfigStore backing d.
func (d *Detector) Configs() ConfigStore {
	if d == nil {
		return nil
	}
	return d.configs
}

func (d *Detector) resolveCommands() ports.Commands {
	if d.commands != nil {
		return d.commands
	}
	if d.commandsLookup != nil {
		return d.commandsLookup()
	}
	return nil
}

func (d *Detector) resolveBus() ports.Bus {
	if d.bus != nil {
		return d.bus
	}
	if d.busLookup != nil {
		return d.busLookup()
	}
	return nil
}

func (d *Detector) lockObject(acct string, objectType ObjectType, objectID string) *sync.Mutex {
	key := configKey{accountID: acct, objectType: objectType, id: objectID}
	d.objMuLock.Lock()
	defer d.objMuLock.Unlock()
	mu, ok := d.objMus[key]
	if !ok {
		mu = &sync.Mutex{}
		d.objMus[key] = mu
	}
	return mu
}

var errCASRaceRetry = errors.New("sync/conflict: cas race retry")

const crockfordBase32Alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// deterministicConflictCardID derives a deterministic 26-character Crockford
// Base32 ULID-compatible identifier from (account_id, device_id, seq,
// object_type, object_id) so multiple RoleHub replicas processing the same
// sequenced config.changed event simultaneously converge on one card ID.
func deterministicConflictCardID(accountID, deviceID string, seq int64, objectType ObjectType, objectID string) string {
	h := sha256.New()
	_, _ = h.Write([]byte("hugo.sync_conflict_card.v1\x00"))
	_, _ = h.Write([]byte(strings.TrimSpace(accountID)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(deviceID)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.FormatInt(seq, 10)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(string(objectType))))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(objectID)))
	sum := h.Sum(nil)

	var out [26]byte
	// Encode 128 bits (sum[0:16]) into 26 Crockford Base32 chars (top 2 bits zero).
	out[0] = crockfordBase32Alphabet[(sum[0]>>5)&0x07]
	bitPos := 3
	for i := 1; i < 26; i++ {
		byteIdx := bitPos / 8
		bitOff := bitPos % 8
		var val uint16
		val = uint16(sum[byteIdx]) << 8
		if byteIdx+1 < 16 {
			val |= uint16(sum[byteIdx+1])
		}
		shift := 16 - bitOff - 5
		out[i] = crockfordBase32Alphabet[(val>>shift)&0x1f]
		bitPos += 5
	}
	return string(out[:])
}

func putCardIfAbsent(ctx context.Context, store ConflictStore, card ConflictCard) (ConflictCard, bool, error) {
	if ins, ok := store.(CardInserter); ok {
		return ins.PutCardIfAbsent(ctx, card)
	}
	if card.SourceSeq > 0 {
		existing, found, err := store.FindBySource(ctx, card.DeviceID, card.SourceSeq, card.ObjectType, card.ObjectID)
		if err != nil {
			return ConflictCard{}, false, err
		}
		if found {
			return existing, false, nil
		}
	}
	if err := store.PutCard(ctx, card); err != nil {
		return ConflictCard{}, false, err
	}
	return cloneConflictCard(card), true, nil
}

func isClaimExpired(card ConflictCard, staleBefore time.Time) bool {
	if card.CommandClaimedAt != nil && !card.CommandClaimedAt.IsZero() {
		return !card.CommandClaimedAt.UTC().After(staleBefore.UTC())
	}
	if !card.CreatedAt.IsZero() {
		return !card.CreatedAt.UTC().After(staleBefore.UTC())
	}
	return true
}

func claimCardEnqueue(ctx context.Context, store ConflictStore, cardID string, now, staleBefore time.Time) (bool, error) {
	if c, ok := store.(CardEnqueueClaimer); ok {
		return c.ClaimCardEnqueue(ctx, cardID, now, staleBefore)
	}
	card, err := store.GetCard(ctx, cardID)
	if err != nil {
		return false, err
	}
	if card.Status != CardStatusOpen {
		return false, nil
	}
	return card.CommandCSeq == 0 || (card.CommandCSeq == commandCSeqInFlight && isClaimExpired(card, staleBefore)), nil
}

func releaseCardEnqueue(ctx context.Context, store ConflictStore, cardID string, claimedAt time.Time) error {
	if c, ok := store.(CardEnqueueClaimer); ok {
		return c.ReleaseCardEnqueue(ctx, cardID, claimedAt)
	}
	return store.UpdateCardCommandCSeq(ctx, cardID, 0)
}

func (d *Detector) updateCardCommandCSeqDetached(ctx context.Context, cardID string, cseq int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commandCSeqPersistTimeout)
	defer cancel()
	return d.conflicts.UpdateCardCommandCSeq(rbCtx, cardID, cseq)
}

func (d *Detector) releaseCardEnqueueDetached(ctx context.Context, cardID string, claimedAt time.Time) error {
	if ctx == nil {
		ctx = context.Background()
	}
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commandCSeqPersistTimeout)
	defer cancel()
	return releaseCardEnqueue(rbCtx, d.conflicts, cardID, claimedAt)
}

func (d *Detector) handleExistingSourceCard(
	ctx context.Context,
	span trace.Span,
	acct string,
	norm ConfigEvent,
	existingCard ConflictCard,
) (EvalResult, error) {
	cloudObj, _ := d.configs.GetConfig(ctx, norm.ObjectType, norm.ObjectID)
	// If the snapshot we saw inside a racing transaction had command_cseq == -1,
	// refresh once so we immediately observe a concurrent rollback to 0, a
	// completed positive cseq, or a resolution.
	if existingCard.Status == CardStatusOpen && existingCard.CommandCSeq == commandCSeqInFlight {
		if latest, gErr := d.conflicts.GetCard(ctx, existingCard.ID); gErr == nil {
			existingCard = latest
		}
	}

	now := d.clock.Now().UTC()
	staleBefore := now.Add(-commandCSeqLeaseTTL)
	// Only attempt pending config_conflict enqueue recovery when the card is
	// STILL OPEN and either has never had a command_cseq assigned (0) or has
	// an expired in-flight lease (-1 older than commandCSeqLeaseTTL, e.g. from
	// a crashed replica). Once a card has been resolved (Status !=
	// CardStatusOpen), replayed events MUST return OutcomeDuplicate immediately
	// without re-emitting config_conflict.
	eligible := existingCard.Status == CardStatusOpen &&
		(existingCard.CommandCSeq == 0 ||
			(existingCard.CommandCSeq == commandCSeqInFlight && isClaimExpired(existingCard, staleBefore)))
	if eligible {
		if cmds := d.resolveCommands(); cmds != nil {
			claimed, cErr := claimCardEnqueue(ctx, d.conflicts, existingCard.ID, now, staleBefore)
			if cErr != nil {
				return EvalResult{}, cErr
			}
			if claimed {
				cmd, eErr := d.enqueueConflictCommand(ctx, existingCard, cmds)
				if eErr != nil {
					_ = d.releaseCardEnqueueDetached(ctx, existingCard.ID, now)
					span.RecordError(eErr)
					span.SetStatus(codes.Error, eErr.Error())
					d.logOutcome(ctx, acct, norm.BotID, norm.RunID, "enqueue_error",
						slog.String("object_type", string(norm.ObjectType)),
					)
					return EvalResult{}, eErr
				}
				existingCard.CommandCSeq = cmd.CSeq
				existingCard.CommandClaimedAt = nil
				if uErr := d.updateCardCommandCSeqDetached(ctx, existingCard.ID, cmd.CSeq); uErr != nil {
					return EvalResult{}, uErr
				}
				d.publishConflictEvent(ctx, acct, norm.BotID, norm.RunID, existingCard)
				span.SetAttributes(attribute.String("sync.conflict.outcome", "conflict_detected"))
				d.logOutcome(ctx, acct, norm.BotID, norm.RunID, "conflict_detected",
					slog.String("object_type", string(norm.ObjectType)),
					slog.Int64("base_version", existingCard.BaseVersion),
					slog.Int64("cloud_version", existingCard.CloudVersion),
				)
				cardCopy := cloneConflictCard(existingCard)
				return EvalResult{
					Outcome: OutcomeConflict,
					Version: existingCard.CloudVersion,
					Object:  cloudObj,
					Card:    &cardCopy,
					Command: &cmd,
				}, nil
			}
		}
	}

	span.SetAttributes(attribute.String("sync.conflict.outcome", "conflict_duplicate"))
	d.logOutcome(ctx, acct, norm.BotID, norm.RunID, "conflict_duplicate",
		slog.String("object_type", string(norm.ObjectType)),
		slog.Int64("base_version", norm.BaseVersion),
		slog.Int64("cloud_version", existingCard.CloudVersion),
	)
	cardCopy := cloneConflictCard(existingCard)
	return EvalResult{
		Outcome: OutcomeDuplicate,
		Version: existingCard.CloudVersion,
		Object:  cloudObj,
		Card:    &cardCopy,
	}, nil
}

// Evaluate compares ev.BaseVersion against the current cloud version for
// (ev.ObjectType, ev.ObjectID). On match, it advances the cloud copy to
// version+1 and records the source `(device_id, seq)` inside the transaction so
// replayed events and concurrent RoleHub replicas never self-conflict. On
// mismatch, it preserves the cloud copy, persists a ConflictCard (idempotently
// across replicas via DB unique constraint + deterministic card ID) containing
// both versions and explicit text-clear intent, enqueues a `config_conflict`
// command carrying both versions to ev.DeviceID (retrying pending delivery ONLY
// while the card stays open), and publishes `config.conflict` on ports.Bus.
func (d *Detector) Evaluate(ctx context.Context, ev ConfigEvent) (EvalResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return EvalResult{}, err
	}

	norm, err := normalizeConfigEvent(ev, d.clock.Now().UTC())
	if err != nil {
		return EvalResult{}, err
	}

	ctx, span := d.tracer.Start(ctx, "sync.conflict.evaluate",
		trace.WithAttributes(attribute.String("config.object_type", string(norm.ObjectType))))
	defer span.End()

	mu := d.lockObject(acct, norm.ObjectType, norm.ObjectID)
	mu.Lock()
	defer mu.Unlock()

	// 1. Fast pre-tx idempotent check for retried device events carrying the
	// same (device_id, seq, object_type, object_id). Multi-replica races are
	// additionally protected INSIDE runTx below.
	if norm.Seq > 0 {
		appliedVer, wasApplied, aErr := d.conflicts.FindAppliedSource(ctx, norm.DeviceID, norm.Seq, norm.ObjectType, norm.ObjectID)
		if aErr != nil {
			span.RecordError(aErr)
			span.SetStatus(codes.Error, "lookup applied source failed")
			return EvalResult{}, aErr
		}
		if wasApplied {
			cloudObj, _ := d.configs.GetConfig(ctx, norm.ObjectType, norm.ObjectID)
			d.logOutcome(ctx, acct, norm.BotID, norm.RunID, "applied_duplicate",
				slog.String("object_type", string(norm.ObjectType)),
				slog.Int64("base_version", norm.BaseVersion),
				slog.Int64("cloud_version", appliedVer),
			)
			return EvalResult{
				Outcome: OutcomeDuplicate,
				Version: appliedVer,
				Object:  cloudObj,
			}, nil
		}

		existingCard, found, fErr := d.conflicts.FindBySource(ctx, norm.DeviceID, norm.Seq, norm.ObjectType, norm.ObjectID)
		if fErr != nil {
			span.RecordError(fErr)
			span.SetStatus(codes.Error, "lookup conflict source failed")
			return EvalResult{}, fErr
		}
		if found {
			return d.handleExistingSourceCard(ctx, span, acct, norm, existingCard)
		}
	}

	var (
		res          EvalResult
		publishEv    *gen.EventEnvelope
		createdCard  *ConflictCard
		existingCard *ConflictCard
		dupOutcome   string
	)

	const maxCASRaceRetries = 3
	for attempt := 0; attempt <= maxCASRaceRetries; attempt++ {
		res = EvalResult{}
		publishEv = nil
		createdCard = nil
		existingCard = nil
		dupOutcome = ""

		runTx := func(txCtx context.Context) error {
			// Re-check applied and conflict sources INSIDE the transaction so
			// two RoleHub replicas racing on the exact same (device_id, seq)
			// never raise a false conflict or insert a duplicate card.
			if norm.Seq > 0 {
				appliedVer, wasApplied, aErr := d.conflicts.FindAppliedSource(txCtx, norm.DeviceID, norm.Seq, norm.ObjectType, norm.ObjectID)
				if aErr != nil {
					return aErr
				}
				if wasApplied {
					cloudObj, _ := d.configs.GetConfig(txCtx, norm.ObjectType, norm.ObjectID)
					dupOutcome = "applied_duplicate"
					res = EvalResult{
						Outcome: OutcomeDuplicate,
						Version: appliedVer,
						Object:  cloudObj,
					}
					return nil
				}

				existing, found, fErr := d.conflicts.FindBySource(txCtx, norm.DeviceID, norm.Seq, norm.ObjectType, norm.ObjectID)
				if fErr != nil {
					return fErr
				}
				if found {
					// Capture existing card and delegate to handleExistingSourceCard
					// after runTx exits so pending open cards (CommandCSeq == 0 or
					// expired -1 lease) still recover and enqueue config_conflict.
					cardCopy := cloneConflictCard(existing)
					existingCard = &cardCopy
					return nil
				}
			}

			cloudObj, getErr := d.configs.GetConfig(txCtx, norm.ObjectType, norm.ObjectID)
			exists := true
			if getErr != nil {
				if errors.Is(getErr, ports.ErrNotFound) {
					exists = false
					cloudObj = ConfigObject{
						AccountID:  acct,
						ObjectType: norm.ObjectType,
						ID:         norm.ObjectID,
						Field:      norm.Field,
						Version:    0,
					}
				} else {
					return getErr
				}
			}

			// Matching version -> fast-forward via CAS.
			if (!exists && norm.BaseVersion == 0) || (exists && cloudObj.Version == norm.BaseVersion) {
				nextVersion := norm.BaseVersion + 1
				nextObj := ConfigObject{
					AccountID:  acct,
					ObjectType: norm.ObjectType,
					ID:         norm.ObjectID,
					Field:      firstNonEmpty(norm.Field, cloudObj.Field),
					Version:    nextVersion,
					Text:       norm.Text,
					ClearText:  norm.ClearText,
					Snapshot:   cloneRawMessage(norm.Snapshot),
					UpdatedBy:  firstNonEmpty(norm.ChangedBy, "device:"+norm.DeviceID),
					UpdatedAt:  norm.At,
				}
				putErr := d.configs.PutConfigIfVersion(txCtx, nextObj, norm.BaseVersion)
				if putErr == nil {
					if norm.Seq > 0 {
						if rErr := d.conflicts.RecordAppliedSource(txCtx, norm.DeviceID, norm.Seq, norm.ObjectType, norm.ObjectID, nextVersion); rErr != nil {
							return fmt.Errorf("sync/conflict: record applied source: %w", rErr)
						}
					}
					// Read back canonical object if instructions were preserved.
					if savedObj, gErr := d.configs.GetConfig(txCtx, norm.ObjectType, norm.ObjectID); gErr == nil {
						nextObj = savedObj
					}
					res = EvalResult{
						Outcome: OutcomeApplied,
						Version: nextVersion,
						Object:  nextObj,
					}
					op := norm.Operation
					if op == "" {
						if norm.BaseVersion == 0 {
							op = "create"
						} else {
							op = "update"
						}
					}
					env, encErr := buildEventEnvelope(acct, "", norm.BotID, norm.RunID, norm.At, gen.ConfigChangedEvent{
						ObjectType:  string(norm.ObjectType),
						ID:          norm.ObjectID,
						Version:     nextVersion,
						BaseVersion: norm.BaseVersion,
						Operation:   op,
						ChangedBy:   nextObj.UpdatedBy,
					})
					if encErr != nil {
						return encErr
					}
					publishEv = &env
					return nil
				}
				if !errors.Is(putErr, ports.ErrConflict) {
					return putErr
				}
				// Concurrent write won the race: re-open a fresh transaction
				// snapshot so if another RoleHub replica just committed this
				// exact (device_id, seq), FindAppliedSource detects it cleanly
				// as OutcomeDuplicate instead of creating a false conflict.
				if attempt < maxCASRaceRetries {
					return errCASRaceRetry
				}
				if norm.Seq > 0 {
					appliedVer, wasApplied, aErr := d.conflicts.FindAppliedSource(txCtx, norm.DeviceID, norm.Seq, norm.ObjectType, norm.ObjectID)
					if aErr != nil {
						return aErr
					}
					if wasApplied {
						curObj, _ := d.configs.GetConfig(txCtx, norm.ObjectType, norm.ObjectID)
						dupOutcome = "applied_duplicate"
						res = EvalResult{
							Outcome: OutcomeDuplicate,
							Version: appliedVer,
							Object:  curObj,
						}
						return nil
					}
				}
				reRead, reErr := d.configs.GetConfig(txCtx, norm.ObjectType, norm.ObjectID)
				if reErr != nil && !errors.Is(reErr, ports.ErrNotFound) {
					return reErr
				}
				if reErr == nil {
					cloudObj = reRead
				}
			}

			// Version mismatch: keep the cloud copy untouched and persist a
			// ConflictCard carrying both versions and explicit text-clear intent.
			now := d.clock.Now().UTC()
			cardID := devices.NewULID(now)
			if norm.Seq > 0 {
				cardID = deterministicConflictCardID(acct, norm.DeviceID, norm.Seq, norm.ObjectType, norm.ObjectID)
			}
			cardField := firstNonEmpty(norm.Field, cloudObj.Field)
			localClearText := inferTextClearIntent(norm.Text, norm.ClearText, cardField, norm.Snapshot)
			cloudClearText := cloudObj.Text == "" && (cloudObj.ClearText ||
				snapshotHasExplicitEmptyText(cloudObj.Snapshot) ||
				cloudObj.ObjectType == ObjectTypeBot ||
				strings.EqualFold(cardField, "instructions") ||
				len(bytes.TrimSpace(cloudObj.Snapshot)) == 0)
			summary := fmt.Sprintf("%s %s conflict: base v%d vs cloud v%d",
				norm.ObjectType, norm.ObjectID, norm.BaseVersion, cloudObj.Version)

			var (
				initialCmdCSeq   int64
				initialClaimedAt *time.Time
			)
			if d.resolveCommands() != nil {
				// Atomically claim the in-flight enqueue lease on insert so
				// concurrent RoleHub replicas hitting FindBySource before
				// UpdateCardCommandCSeq completes never race to double-enqueue.
				initialCmdCSeq = commandCSeqInFlight
				claimedCopy := now
				initialClaimedAt = &claimedCopy
			}
			card := ConflictCard{
				ID:               cardID,
				AccountID:        acct,
				DeviceID:         norm.DeviceID,
				BotID:            norm.BotID,
				ObjectType:       norm.ObjectType,
				ObjectID:         norm.ObjectID,
				Field:            cardField,
				BaseVersion:      norm.BaseVersion,
				LocalVersion:     norm.LocalVersion,
				CloudVersion:     cloudObj.Version,
				LocalText:        norm.Text,
				CloudText:        cloudObj.Text,
				LocalClearText:   localClearText,
				CloudClearText:   cloudClearText,
				LocalSnapshot:    cloneRawMessage(norm.Snapshot),
				CloudSnapshot:    cloneRawMessage(cloudObj.Snapshot),
				SourceSeq:        norm.Seq,
				CommandCSeq:      initialCmdCSeq,
				CommandClaimedAt: initialClaimedAt,
				Summary:          summary,
				Status:           CardStatusOpen,
				CreatedAt:        now,
			}

			storedCard, created, pErr := putCardIfAbsent(txCtx, d.conflicts, card)
			if pErr != nil {
				return fmt.Errorf("sync/conflict: store conflict card: %w", pErr)
			}
			cardCopy := cloneConflictCard(storedCard)
			if !created {
				// Another replica won the insert on PK / uq_sync_conflict_cards_source.
				// Delegate to handleExistingSourceCard after runTx commits/exits so
				// pending open cards (CommandCSeq == 0 or expired -1 lease) recover.
				existingCard = &cardCopy
				return nil
			}
			createdCard = &cardCopy
			res = EvalResult{
				Outcome: OutcomeConflict,
				Version: cloudObj.Version,
				Object:  cloneConfigObject(cloudObj),
				Card:    &cardCopy,
			}
			return nil
		}

		if d.tx != nil {
			err = d.tx.InTx(ctx, runTx)
		} else {
			err = runTx(ctx)
		}
		if errors.Is(err, errCASRaceRetry) {
			continue
		}
		break
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		d.logOutcome(ctx, acct, norm.BotID, norm.RunID, "error",
			slog.String("object_type", string(norm.ObjectType)),
		)
		return EvalResult{}, err
	}

	if existingCard != nil {
		return d.handleExistingSourceCard(ctx, span, acct, norm, *existingCard)
	}

	if res.Outcome == OutcomeDuplicate {
		label := firstNonEmpty(dupOutcome, "conflict_duplicate")
		span.SetAttributes(attribute.String("sync.conflict.outcome", label))
		d.logOutcome(ctx, acct, norm.BotID, norm.RunID, label,
			slog.String("object_type", string(norm.ObjectType)),
			slog.Int64("base_version", norm.BaseVersion),
			slog.Int64("cloud_version", res.Version),
		)
		return res, nil
	}

	// Enqueue the `config_conflict` command outside d.tx so stores using
	// independent DB transaction contexts (for example SQLStore +
	// devices.CommandRepo on single-connection SQLite) never deadlock.
	if createdCard != nil {
		if cmds := d.resolveCommands(); cmds != nil {
			cmd, eErr := d.enqueueConflictCommand(ctx, *createdCard, cmds)
			if eErr != nil {
				// Release the in-flight claim back to 0 via a detached bounded
				// context so a canceled/timed-out ctx never wedges command_cseq
				// at -1, allowing a subsequent replay while open to recover.
				var claimedAt time.Time
				if createdCard.CommandClaimedAt != nil {
					claimedAt = *createdCard.CommandClaimedAt
				}
				_ = d.releaseCardEnqueueDetached(ctx, createdCard.ID, claimedAt)
				span.RecordError(eErr)
				span.SetStatus(codes.Error, eErr.Error())
				d.logOutcome(ctx, acct, norm.BotID, norm.RunID, "enqueue_error",
					slog.String("object_type", string(norm.ObjectType)),
				)
				return EvalResult{}, eErr
			}
			createdCard.CommandCSeq = cmd.CSeq
			createdCard.CommandClaimedAt = nil
			if uErr := d.updateCardCommandCSeqDetached(ctx, createdCard.ID, cmd.CSeq); uErr != nil {
				return EvalResult{}, uErr
			}
			res.Card = createdCard
			res.Command = &cmd
		} else if createdCard.CommandCSeq == commandCSeqInFlight {
			var claimedAt time.Time
			if createdCard.CommandClaimedAt != nil {
				claimedAt = *createdCard.CommandClaimedAt
			}
			createdCard.CommandCSeq = 0
			createdCard.CommandClaimedAt = nil
			_ = d.releaseCardEnqueueDetached(ctx, createdCard.ID, claimedAt)
			res.Card = createdCard
		}
		d.publishConflictEvent(ctx, acct, norm.BotID, norm.RunID, *createdCard)
	} else if publishEv != nil {
		if bus := d.resolveBus(); bus != nil {
			if pubErr := publishEnvelope(ctx, bus, *publishEv); pubErr != nil {
				d.logOutcome(ctx, acct, norm.BotID, norm.RunID, "publish_error",
					slog.String("object_type", string(norm.ObjectType)),
				)
			}
		}
	}

	outcomeLabel := "applied"
	if res.Outcome == OutcomeConflict {
		outcomeLabel = "conflict_detected"
	}
	span.SetAttributes(attribute.String("sync.conflict.outcome", outcomeLabel))
	d.logOutcome(ctx, acct, norm.BotID, norm.RunID, outcomeLabel,
		slog.String("object_type", string(norm.ObjectType)),
		slog.Int64("base_version", norm.BaseVersion),
		slog.Int64("cloud_version", res.Version),
	)
	return res, nil
}

func (d *Detector) enqueueConflictCommand(ctx context.Context, card ConflictCard, cmds ports.Commands) (ports.Command, error) {
	cmdPayload := ConflictCommandPayload{
		CardID:         card.ID,
		ObjectType:     card.ObjectType,
		ObjectID:       card.ObjectID,
		Field:          card.Field,
		BaseVersion:    card.BaseVersion,
		LocalVersion:   card.LocalVersion,
		CloudVersion:   card.CloudVersion,
		LocalText:      card.LocalText,
		CloudText:      card.CloudText,
		LocalClearText: card.LocalClearText,
		CloudClearText: card.CloudClearText,
		LocalSnapshot:  cloneRawMessage(card.LocalSnapshot),
		CloudSnapshot:  cloneRawMessage(card.CloudSnapshot),
		Summary:        card.Summary,
		CreatedAt:      card.CreatedAt,
	}
	rawPayload, mErr := json.Marshal(cmdPayload)
	if mErr != nil {
		return ports.Command{}, fmt.Errorf("sync/conflict: marshal config_conflict payload: %w", mErr)
	}
	cmd, eErr := cmds.Enqueue(ctx, card.DeviceID, CommandTypeConfigConflict, rawPayload)
	if eErr != nil {
		return ports.Command{}, fmt.Errorf("sync/conflict: enqueue %s: %w", CommandTypeConfigConflict, eErr)
	}
	return cmd, nil
}

func (d *Detector) publishConflictEvent(ctx context.Context, acct, botID, runID string, card ConflictCard) {
	bus := d.resolveBus()
	if bus == nil {
		return
	}
	baseVer := card.BaseVersion
	env, err := buildEventEnvelope(acct, "", botID, runID, card.CreatedAt, gen.ConfigConflictEvent{
		ObjectType:    string(card.ObjectType),
		ID:            card.ObjectID,
		LocalVersion:  card.LocalVersion,
		RemoteVersion: card.CloudVersion,
		BaseVersion:   &baseVer,
		Summary:       card.Summary,
	})
	if err != nil {
		return
	}
	if pubErr := publishEnvelope(ctx, bus, env); pubErr != nil {
		d.logOutcome(ctx, acct, botID, runID, "publish_error",
			slog.String("object_type", string(card.ObjectType)),
		)
	}
}

type configChangedEnvelopeData struct {
	gen.ConfigChangedEvent
	Field        string          `json:"field,omitempty"`
	Text         string          `json:"text,omitempty"`
	ClearText    bool            `json:"clear_text,omitempty"`
	Instructions *string         `json:"instructions,omitempty"`
	Snapshot     json.RawMessage `json:"snapshot,omitempty"`
	BotID        string          `json:"bot_id,omitempty"`
	RunID        string          `json:"run_id,omitempty"`
}

// ProcessEvent decodes an AsyncAPI `config.changed` EventEnvelope (for example
// ingested by SYNC-INGEST) and runs conflict evaluation via Evaluate.
func (d *Detector) ProcessEvent(ctx context.Context, env gen.EventEnvelope) (EvalResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return EvalResult{}, err
	}
	if strings.TrimSpace(env.Type) != string(gen.EventTypeConfigChanged) {
		return EvalResult{}, fmt.Errorf("%w: expected %s event, got %q", ports.ErrInvalidInput, gen.EventTypeConfigChanged, env.Type)
	}
	if evAcct := strings.TrimSpace(env.AccountID); evAcct != "" && evAcct != acct {
		return EvalResult{}, ports.ErrConflict
	}

	var data configChangedEnvelopeData
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return EvalResult{}, fmt.Errorf("%w: decode config.changed data: %v", ports.ErrInvalidInput, err)
	}

	text := data.Text
	clearText := data.ClearText
	if text == "" && data.Instructions != nil {
		text = *data.Instructions
		if *data.Instructions == "" {
			clearText = true
		}
	}
	if text == "" && !clearText && len(bytes.TrimSpace(data.Snapshot)) > 0 {
		var snapObj struct {
			Instructions *string `json:"instructions,omitempty"`
			Text         *string `json:"text,omitempty"`
		}
		if json.Unmarshal(data.Snapshot, &snapObj) == nil {
			if snapObj.Instructions != nil {
				text = *snapObj.Instructions
				if *snapObj.Instructions == "" {
					clearText = true
				}
			} else if snapObj.Text != nil {
				text = *snapObj.Text
				if *snapObj.Text == "" {
					clearText = true
				}
			}
		}
	}

	ev := ConfigEvent{
		DeviceID:     strings.TrimSpace(env.DeviceID),
		Seq:          env.Seq,
		Fence:        env.Fence,
		BotID:        firstNonEmpty(env.BotID, data.BotID),
		RunID:        firstNonEmpty(env.RunID, data.RunID),
		ObjectType:   ObjectType(strings.TrimSpace(data.ObjectType)),
		ObjectID:     strings.TrimSpace(data.ID),
		Field:        strings.TrimSpace(data.Field),
		BaseVersion:  data.BaseVersion,
		LocalVersion: data.Version,
		Operation:    strings.TrimSpace(data.Operation),
		ChangedBy:    strings.TrimSpace(data.ChangedBy),
		Text:         text,
		ClearText:    clearText,
		Snapshot:     cloneRawMessage(data.Snapshot),
		At:           env.At,
	}
	return d.Evaluate(ctx, ev)
}

// RunBusSubscriber listens for synced device `config.changed` events published
// on ports.Bus (for example by SYNC-INGEST) and evaluates them for version
// conflicts. Bus resolution happens lazily at runtime so registrars wiring
// a.Bus after WireCloud are honored. Cloud-originated events (DeviceID == ""
// or "cloud") are skipped so conflict resolution never re-triggers detection.
func (d *Detector) RunBusSubscriber(ctx context.Context) error {
	bus := d.resolveBus()
	if bus == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sub, err := bus.Subscribe(ctx, string(gen.EventTypeConfigChanged))
	if err != nil {
		return err
	}
	defer func() { _ = sub.Unsubscribe() }()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case msg, ok := <-sub.Messages():
			if !ok {
				return nil
			}
			var env gen.EventEnvelope
			if err := json.Unmarshal(msg.Payload, &env); err != nil {
				continue
			}
			devID := strings.TrimSpace(env.DeviceID)
			if devID == "" || devID == "cloud" {
				continue
			}
			acct := strings.TrimSpace(env.AccountID)
			if acct == "" {
				continue
			}
			_, _ = d.ProcessEvent(ports.WithAccount(ctx, acct), env)
		}
	}
}

// GetCard fetches a tenant-scoped ConflictCard by ID.
func (d *Detector) GetCard(ctx context.Context, cardID string) (ConflictCard, error) {
	return d.conflicts.GetCard(ctx, cardID)
}

// ListCards lists tenant-scoped ConflictCards matching filter.
func (d *Detector) ListCards(ctx context.Context, filter CardFilter) ([]ConflictCard, error) {
	return d.conflicts.ListCards(ctx, filter)
}

func (d *Detector) logOutcome(ctx context.Context, accountID, botID, runID, outcome string, extra ...slog.Attr) {
	logConflictEvent(ctx, d.logger, slog.LevelInfo, accountID, botID, runID, outcome, extra...)
}

func normalizeConfigEvent(ev ConfigEvent, fallbackAt time.Time) (ConfigEvent, error) {
	ev.DeviceID = strings.TrimSpace(ev.DeviceID)
	ev.ObjectType = ObjectType(strings.TrimSpace(string(ev.ObjectType)))
	ev.ObjectID = strings.TrimSpace(ev.ObjectID)
	ev.Field = strings.TrimSpace(ev.Field)
	ev.BotID = strings.TrimSpace(ev.BotID)
	ev.RunID = strings.TrimSpace(ev.RunID)
	ev.Operation = strings.ToLower(strings.TrimSpace(ev.Operation))
	ev.ChangedBy = strings.TrimSpace(ev.ChangedBy)

	if ev.DeviceID == "" {
		return ConfigEvent{}, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	if ev.ObjectType == "" || ev.ObjectID == "" {
		return ConfigEvent{}, fmt.Errorf("%w: object_type and object_id are required", ports.ErrInvalidInput)
	}
	if ev.BaseVersion < 0 {
		return ConfigEvent{}, fmt.Errorf("%w: base_version must be >= 0", ports.ErrInvalidInput)
	}
	if ev.LocalVersion <= 0 {
		ev.LocalVersion = ev.BaseVersion + 1
	}
	if ev.ObjectType == ObjectTypeBot {
		if ev.BotID == "" {
			ev.BotID = ev.ObjectID
		}
		if ev.Field == "" {
			ev.Field = "instructions"
		}
	}
	snap, err := normalizeOptionalJSON(ev.Snapshot)
	if err != nil {
		return ConfigEvent{}, err
	}
	ev.Snapshot = snap
	if ev.At.IsZero() {
		ev.At = fallbackAt.UTC().Truncate(time.Microsecond)
	} else {
		ev.At = ev.At.UTC().Truncate(time.Microsecond)
	}
	return ev, nil
}

func buildEventEnvelope(accountID, deviceID, botID, runID string, at time.Time, ev gen.HugoEvent) (gen.EventEnvelope, error) {
	data, err := json.Marshal(ev)
	if err != nil {
		return gen.EventEnvelope{}, fmt.Errorf("sync/conflict: marshal %s event: %w", ev.Type(), err)
	}
	return gen.EventEnvelope{
		Type:      ev.Type(),
		AccountID: accountID,
		DeviceID:  deviceID,
		At:        at.UTC().Truncate(time.Microsecond),
		BotID:     botID,
		RunID:     runID,
		Data:      data,
	}, nil
}

func publishEnvelope(ctx context.Context, bus ports.Bus, env gen.EventEnvelope) error {
	if bus == nil {
		return nil
	}
	payload, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("sync/conflict: marshal event %s: %w", env.Type, err)
	}
	var firstErr error
	if acct := strings.TrimSpace(env.AccountID); acct != "" {
		if err := bus.Publish(ctx, AccountEventsTopic(acct), payload); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if evType := strings.TrimSpace(env.Type); evType != "" {
		if err := bus.Publish(ctx, evType, payload); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// logConflictEvent emits the canonical `tun.sync_conflict` structured log
// record without ever logging config text, snapshots, tokens, secrets,
// passwords, or email addresses.
func logConflictEvent(
	ctx context.Context,
	logger *slog.Logger,
	level slog.Level,
	accountID, botID, runID, outcome string,
	extra ...slog.Attr,
) {
	if logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 6+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
	attrs = append(attrs, extra...)
	logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

func normalizeOptionalJSON(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: snapshot must be valid JSON", ports.ErrInvalidInput)
	}
	return cloneRawMessage(trimmed), nil
}

func cloneRawMessage(in json.RawMessage) json.RawMessage {
	if len(in) == 0 {
		return nil
	}
	out := make(json.RawMessage, len(in))
	copy(out, in)
	return out
}

func cloneConfigObject(in ConfigObject) ConfigObject {
	in.Snapshot = cloneRawMessage(in.Snapshot)
	return in
}

func cloneResolution(in Resolution) Resolution {
	in.ResolvedSnapshot = cloneRawMessage(in.ResolvedSnapshot)
	if in.TargetDeviceIDs != nil {
		cp := make([]string, len(in.TargetDeviceIDs))
		copy(cp, in.TargetDeviceIDs)
		in.TargetDeviceIDs = cp
	}
	if in.CommandCSeqs != nil {
		cp := make(map[string]int64, len(in.CommandCSeqs))
		for k, v := range in.CommandCSeqs {
			cp[k] = v
		}
		in.CommandCSeqs = cp
	}
	if in.SkippedDevices != nil {
		cp := make([]string, len(in.SkippedDevices))
		copy(cp, in.SkippedDevices)
		in.SkippedDevices = cp
	}
	return in
}

func cloneConflictCard(in ConflictCard) ConflictCard {
	in.LocalSnapshot = cloneRawMessage(in.LocalSnapshot)
	in.CloudSnapshot = cloneRawMessage(in.CloudSnapshot)
	if in.Resolution != nil {
		r := cloneResolution(*in.Resolution)
		in.Resolution = &r
	}
	if in.ResolvedAt != nil {
		t := *in.ResolvedAt
		in.ResolvedAt = &t
	}
	if in.CommandClaimedAt != nil {
		t := *in.CommandClaimedAt
		in.CommandClaimedAt = &t
	}
	return in
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// DetectorFromApp returns the *Detector wired onto hugo-cloud's App, or nil.
func DetectorFromApp(a *cloudapp.App) *Detector {
	if a == nil || a.Repos == nil {
		return nil
	}
	raw, ok := a.Repos.Lookup(RepoNameDetector)
	if !ok {
		return nil
	}
	d, _ := raw.(*Detector)
	return d
}
