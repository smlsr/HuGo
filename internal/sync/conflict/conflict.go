// Package conflict implements SYNC-CONFLICT ("Config versions and conflict
// cards"): optimistic base_version comparison on synced config events, conflict
// card creation + config_conflict command emission (keeping the cloud copy on
// mismatch instead of silent last-writer-wins), atomic conflict resolution
// (mine, theirs, merged text) as version+1 with Idempotency-Key support, and
// bot-side appliers for device convergence.
package conflict

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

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
// bot storage.
type ConfigObject struct {
	AccountID  string          `json:"account_id"`
	ObjectType ObjectType      `json:"object_type"`
	ID         string          `json:"id"`
	Field      string          `json:"field,omitempty"`
	Version    int64           `json:"version"`
	Text       string          `json:"text,omitempty"`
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
	Snapshot     json.RawMessage `json:"snapshot,omitempty"`
	At           time.Time       `json:"at,omitempty"`
}

// ConflictCard represents an offline-vs-cloud version conflict carrying both
// versions and both texts so no edit is silently lost.
type ConflictCard struct {
	ID            string          `json:"id"`
	AccountID     string          `json:"account_id"`
	DeviceID      string          `json:"device_id"`
	BotID         string          `json:"bot_id,omitempty"`
	ObjectType    ObjectType      `json:"object_type"`
	ObjectID      string          `json:"object_id"`
	Field         string          `json:"field,omitempty"`
	BaseVersion   int64           `json:"base_version"`
	LocalVersion  int64           `json:"local_version"`
	CloudVersion  int64           `json:"cloud_version"`
	LocalText     string          `json:"local_text"`
	CloudText     string          `json:"cloud_text"`
	LocalSnapshot json.RawMessage `json:"local_snapshot,omitempty"`
	CloudSnapshot json.RawMessage `json:"cloud_snapshot,omitempty"`
	SourceSeq     int64           `json:"source_seq,omitempty"`
	CommandCSeq   int64           `json:"command_cseq,omitempty"`
	Summary       string          `json:"summary,omitempty"`
	Status        CardStatus      `json:"status"`
	Resolution    *Resolution     `json:"resolution,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	ResolvedAt    *time.Time      `json:"resolved_at,omitempty"`
}

// Resolution captures the committed resolution of a ConflictCard.
type Resolution struct {
	Choice           Choice           `json:"choice"`
	ResolvedVersion  int64            `json:"resolved_version"`
	ResolvedText     string           `json:"resolved_text"`
	ResolvedSnapshot json.RawMessage  `json:"resolved_snapshot,omitempty"`
	ResolvedBy       string           `json:"resolved_by,omitempty"`
	IdempotencyKey   string           `json:"idempotency_key,omitempty"`
	CommandCSeqs     map[string]int64 `json:"command_cseqs,omitempty"`
	ResolvedAt       time.Time        `json:"resolved_at"`
}

// ConflictCommandPayload is the JSON payload carried by a `config_conflict`
// cloud-to-bot command. It carries both the offline/local and cloud versions so
// the app can render a conflict resolution card.
type ConflictCommandPayload struct {
	CardID        string          `json:"card_id"`
	ObjectType    ObjectType      `json:"object_type"`
	ObjectID      string          `json:"object_id"`
	Field         string          `json:"field,omitempty"`
	BaseVersion   int64           `json:"base_version"`
	LocalVersion  int64           `json:"local_version"`
	CloudVersion  int64           `json:"cloud_version"`
	LocalText     string          `json:"local_text"`
	CloudText     string          `json:"cloud_text"`
	LocalSnapshot json.RawMessage `json:"local_snapshot,omitempty"`
	CloudSnapshot json.RawMessage `json:"cloud_snapshot,omitempty"`
	Summary       string          `json:"summary,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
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

// ConflictStore persists tenant-scoped ConflictCards.
type ConflictStore interface {
	GetCard(ctx context.Context, cardID string) (ConflictCard, error)
	FindBySource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string) (ConflictCard, bool, error)
	ListCards(ctx context.Context, filter CardFilter) ([]ConflictCard, error)
	PutCard(ctx context.Context, card ConflictCard) error
	UpdateCardCommandCSeq(ctx context.Context, cardID string, cseq int64) error
	ResolveCardIfOpen(ctx context.Context, cardID string, res Resolution) (ConflictCard, error)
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
	}, nil
}

// PutConfigIfVersion atomically updates a bot's instructions and version via
// PutIfVersion compare-and-swap.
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
		applyBotSnapshot(&bot, obj.Snapshot)
		return s.repo.PutIfVersion(ctx, bot, 0)
	}

	existing, err := s.repo.Get(ctx, strings.TrimSpace(obj.ID))
	if err != nil {
		return err
	}
	if existing.Version != baseVersion {
		return ports.ErrConflict
	}
	existing.Instructions = obj.Text
	applyBotSnapshot(&existing, obj.Snapshot)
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
	existing.Instructions = obj.Text
	applyBotSnapshot(&existing, obj.Snapshot)
	existing.Version = obj.Version
	if err := s.repo.PutIfVersion(ctx, existing, base); err != nil {
		return false, err
	}
	return true, nil
}

func applyBotSnapshot(bot *bots.Bot, snap json.RawMessage) {
	if bot == nil || len(bytes.TrimSpace(snap)) == 0 {
		return
	}
	var fields struct {
		Name         *string `json:"name,omitempty"`
		Instructions *string `json:"instructions,omitempty"`
		Placement    *string `json:"placement,omitempty"`
		ApprovalMode *string `json:"approval_mode,omitempty"`
		MemoryOn     *bool   `json:"memory_on,omitempty"`
	}
	if err := json.Unmarshal(snap, &fields); err != nil {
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
	m.objects[key] = cloneConfigObject(obj)
	return nil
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
	if existing, exists := m.objects[key]; exists && existing.Version >= obj.Version {
		return false, nil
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
	sources map[sourceKey]string // maps source event -> cardID for idempotent dedup
}

// NewMemoryConflictStore creates an empty MemoryConflictStore.
func NewMemoryConflictStore() *MemoryConflictStore {
	return &MemoryConflictStore{
		cards:   make(map[cardKey]ConflictCard),
		sources: make(map[sourceKey]string),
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
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	card.ID = strings.TrimSpace(card.ID)
	if card.ID == "" {
		return fmt.Errorf("%w: card id is required", ports.ErrInvalidInput)
	}
	card.AccountID = acct
	ck := cardKey{accountID: acct, cardID: card.ID}

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.cards[ck]; exists {
		return nil
	}
	m.cards[ck] = cloneConflictCard(card)
	if card.SourceSeq > 0 {
		sk := sourceKey{
			accountID:  acct,
			deviceID:   card.DeviceID,
			seq:        card.SourceSeq,
			objectType: card.ObjectType,
			objectID:   card.ObjectID,
		}
		m.sources[sk] = card.ID
	}
	return nil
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
// authoritative version. Matching versions advance via optimistic CAS; version
// mismatches preserve the cloud copy untouched, record a ConflictCard carrying
// both versions, enqueue a `config_conflict` command to the device, and publish
// a canonical AsyncAPI `config.conflict` event on ports.Bus.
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

// Evaluate compares ev.BaseVersion against the current cloud version for
// (ev.ObjectType, ev.ObjectID). On match, it advances the cloud copy to
// version+1. On mismatch, it preserves the cloud copy, persists a ConflictCard
// containing both versions, enqueues a `config_conflict` command carrying both
// versions to ev.DeviceID, and publishes `config.conflict` on ports.Bus.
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

	// Idempotent deduplication for retried device events carrying the same
	// (device_id, seq, object_type, object_id).
	if norm.Seq > 0 {
		existingCard, found, fErr := d.conflicts.FindBySource(ctx, norm.DeviceID, norm.Seq, norm.ObjectType, norm.ObjectID)
		if fErr != nil {
			span.RecordError(fErr)
			span.SetStatus(codes.Error, "lookup conflict source failed")
			return EvalResult{}, fErr
		}
		if found {
			cloudObj, _ := d.configs.GetConfig(ctx, norm.ObjectType, norm.ObjectID)
			d.logOutcome(ctx, acct, norm.BotID, norm.RunID, "conflict_duplicate",
				slog.String("object_type", string(norm.ObjectType)),
				slog.Int64("base_version", norm.BaseVersion),
				slog.Int64("cloud_version", existingCard.CloudVersion),
			)
			return EvalResult{
				Outcome: OutcomeDuplicate,
				Version: existingCard.CloudVersion,
				Object:  cloudObj,
				Card:    &existingCard,
			}, nil
		}
	}

	var (
		res          EvalResult
		publishEv    *gen.EventEnvelope
		conflictCard *ConflictCard
	)

	runTx := func(txCtx context.Context) error {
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
				Snapshot:   cloneRawMessage(norm.Snapshot),
				UpdatedBy:  firstNonEmpty(norm.ChangedBy, "device:"+norm.DeviceID),
				UpdatedAt:  norm.At,
			}
			putErr := d.configs.PutConfigIfVersion(txCtx, nextObj, norm.BaseVersion)
			if putErr == nil {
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
			// Concurrent write won the race: re-read authoritative cloud copy
			// and fall through to conflict handling.
			reRead, reErr := d.configs.GetConfig(txCtx, norm.ObjectType, norm.ObjectID)
			if reErr != nil && !errors.Is(reErr, ports.ErrNotFound) {
				return reErr
			}
			if reErr == nil {
				cloudObj = reRead
			}
		}

		// Version mismatch: keep the cloud copy untouched and persist a
		// ConflictCard carrying both versions.
		now := d.clock.Now().UTC()
		cardID := devices.NewULID(now)
		summary := fmt.Sprintf("%s %s conflict: base v%d vs cloud v%d",
			norm.ObjectType, norm.ObjectID, norm.BaseVersion, cloudObj.Version)

		card := ConflictCard{
			ID:            cardID,
			AccountID:     acct,
			DeviceID:      norm.DeviceID,
			BotID:         norm.BotID,
			ObjectType:    norm.ObjectType,
			ObjectID:      norm.ObjectID,
			Field:         firstNonEmpty(norm.Field, cloudObj.Field),
			BaseVersion:   norm.BaseVersion,
			LocalVersion:  norm.LocalVersion,
			CloudVersion:  cloudObj.Version,
			LocalText:     norm.Text,
			CloudText:     cloudObj.Text,
			LocalSnapshot: cloneRawMessage(norm.Snapshot),
			CloudSnapshot: cloneRawMessage(cloudObj.Snapshot),
			SourceSeq:     norm.Seq,
			Summary:       summary,
			Status:        CardStatusOpen,
			CreatedAt:     now,
		}

		if err := d.conflicts.PutCard(txCtx, card); err != nil {
			return fmt.Errorf("sync/conflict: store conflict card: %w", err)
		}

		baseVer := card.BaseVersion
		env, encErr := buildEventEnvelope(acct, "", norm.BotID, norm.RunID, now, gen.ConfigConflictEvent{
			ObjectType:    string(card.ObjectType),
			ID:            card.ObjectID,
			LocalVersion:  card.LocalVersion,
			RemoteVersion: card.CloudVersion,
			BaseVersion:   &baseVer,
			Summary:       card.Summary,
		})
		if encErr != nil {
			return encErr
		}
		publishEv = &env

		cardCopy := cloneConflictCard(card)
		conflictCard = &cardCopy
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
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		d.logOutcome(ctx, acct, norm.BotID, norm.RunID, "error",
			slog.String("object_type", string(norm.ObjectType)),
		)
		return EvalResult{}, err
	}

	// Enqueue the `config_conflict` command outside d.tx so stores using
	// independent DB transaction contexts (for example bots.Store +
	// devices.CommandRepo on single-connection SQLite) never deadlock.
	if conflictCard != nil {
		if cmds := d.resolveCommands(); cmds != nil {
			cmdPayload := ConflictCommandPayload{
				CardID:        conflictCard.ID,
				ObjectType:    conflictCard.ObjectType,
				ObjectID:      conflictCard.ObjectID,
				Field:         conflictCard.Field,
				BaseVersion:   conflictCard.BaseVersion,
				LocalVersion:  conflictCard.LocalVersion,
				CloudVersion:  conflictCard.CloudVersion,
				LocalText:     conflictCard.LocalText,
				CloudText:     conflictCard.CloudText,
				LocalSnapshot: cloneRawMessage(conflictCard.LocalSnapshot),
				CloudSnapshot: cloneRawMessage(conflictCard.CloudSnapshot),
				Summary:       conflictCard.Summary,
				CreatedAt:     conflictCard.CreatedAt,
			}
			rawPayload, mErr := json.Marshal(cmdPayload)
			if mErr != nil {
				span.RecordError(mErr)
				span.SetStatus(codes.Error, mErr.Error())
				return EvalResult{}, fmt.Errorf("sync/conflict: marshal config_conflict payload: %w", mErr)
			}
			cmd, eErr := cmds.Enqueue(ctx, norm.DeviceID, CommandTypeConfigConflict, rawPayload)
			if eErr != nil {
				span.RecordError(eErr)
				span.SetStatus(codes.Error, eErr.Error())
				d.logOutcome(ctx, acct, norm.BotID, norm.RunID, "enqueue_error",
					slog.String("object_type", string(norm.ObjectType)),
				)
				return EvalResult{}, fmt.Errorf("sync/conflict: enqueue %s: %w", CommandTypeConfigConflict, eErr)
			}
			conflictCard.CommandCSeq = cmd.CSeq
			_ = d.conflicts.UpdateCardCommandCSeq(ctx, conflictCard.ID, cmd.CSeq)
			res.Card = conflictCard
			res.Command = &cmd
		}
	}

	if publishEv != nil {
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

type configChangedEnvelopeData struct {
	gen.ConfigChangedEvent
	Field        string          `json:"field,omitempty"`
	Text         string          `json:"text,omitempty"`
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
	if text == "" && data.Instructions != nil {
		text = *data.Instructions
	}
	if text == "" && len(bytes.TrimSpace(data.Snapshot)) > 0 {
		var snapObj struct {
			Instructions string `json:"instructions"`
			Text         string `json:"text"`
		}
		if json.Unmarshal(data.Snapshot, &snapObj) == nil {
			if snapObj.Instructions != "" {
				text = snapObj.Instructions
			} else if snapObj.Text != "" {
				text = snapObj.Text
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
		Snapshot:     cloneRawMessage(data.Snapshot),
		At:           env.At,
	}
	return d.Evaluate(ctx, ev)
}

// RunBusSubscriber listens for synced device `config.changed` events published
// on ports.Bus (for example by SYNC-INGEST) and evaluates them for version
// conflicts. Cloud-originated events (DeviceID == "" or "cloud") are skipped so
// conflict resolution never re-triggers detection.
func (d *Detector) RunBusSubscriber(ctx context.Context) error {
	bus := d.resolveBus()
	if bus == nil {
		if ctx != nil {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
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
	if in.CommandCSeqs != nil {
		cp := make(map[string]int64, len(in.CommandCSeqs))
		for k, v := range in.CommandCSeqs {
			cp[k] = v
		}
		in.CommandCSeqs = cp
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
