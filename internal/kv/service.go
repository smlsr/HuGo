package kv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/hugo-ai/hugo/api/gen"
	storekv "github.com/hugo-ai/hugo/internal/store/kv"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

// ChangedEvent is the secret-free payload emitted on ports.Bus for `kv.changed`.
// Values are NEVER included (docs/spec/EVENTS.md).
type ChangedEvent struct {
	Namespace string `json:"namespace"`
	BotID     string `json:"bot_id,omitempty"`
	TaskSlug  string `json:"task_slug,omitempty"`
	Key       string `json:"key"`
	Version   int64  `json:"version"`
	Op        string `json:"op"` // set | delete | expired
	Pinned    bool   `json:"pinned"`
	Tainted   bool   `json:"tainted"`
	SizeBytes int    `json:"size_bytes"`
}

// Config configures the KV domain service.
type Config struct {
	Repo              *storekv.Repo
	Clock             ports.Clock
	Bus               ports.Bus
	Scrubber          ports.SecretScrubber
	Logger            *slog.Logger
	Telemetry         *telemetry.Providers
	Meter             metric.Meter
	DeviceID          string
	MaxValueBytes     int
	PinnedBudgetBytes int
}

// SetRequest defines inputs for Service.Set.
type SetRequest struct {
	Namespace       string
	BotID           string
	TaskSlug        string
	Key             string
	Value           any
	ValueType       string
	ExpectedVersion *int64
	Pinned          bool
	Provenance      string
	Tainted         bool
	Tags            []string
	TTLSeconds      *int
	ActorKind       string // user | bot | system
	ActorID         string
}

// SyncConflict describes a host<->cloud KV version divergence without exposing values.
type SyncConflict struct {
	Namespace     string `json:"namespace"`
	BotID         string `json:"bot_id"`
	TaskSlug      string `json:"task_slug,omitempty"`
	Key           string `json:"key"`
	LocalVersion  int64  `json:"local_version"`
	RemoteVersion int64  `json:"remote_version"`
	WinnerVersion int64  `json:"winner_version"`
}

// SyncReport summarizes a host<->cloud KV sync batch.
type SyncReport struct {
	Applied   int            `json:"applied"`
	Unchanged int            `json:"unchanged"`
	Conflicts []SyncConflict `json:"conflicts,omitempty"`
}

// Service implements HUGO's typed KV domain operations, collab.KVSnapshot,
// TTL sweeping, host<->cloud sync, event publishing, and OTel metrics.
type Service struct {
	repo              *storekv.Repo
	clock             ports.Clock
	bus               ports.Bus
	scrubber          ports.SecretScrubber
	logger            *slog.Logger
	deviceID          string
	maxValueBytes     int
	pinnedBudgetBytes int
	kvOps             telemetry.Int64Counter
	eventSeq          atomic.Int64
}

var _ collab.KVSnapshot = (*Service)(nil)

// NewService constructs a KV domain Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Repo == nil {
		return nil, fmt.Errorf("%w: kv repo is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	lgr := cfg.Logger
	if lgr == nil {
		lgr = slog.New(slog.DiscardHandler)
	}
	deviceID := strings.TrimSpace(cfg.DeviceID)
	if deviceID == "" {
		deviceID = "cloud"
	}

	maxVal := cfg.MaxValueBytes
	if maxVal <= 0 {
		maxVal = envIntOrDefault("HUGO_KV_MAX_VALUE_BYTES", storekv.DefaultMaxValueBytes)
	}
	pinnedBudget := cfg.PinnedBudgetBytes
	if pinnedBudget <= 0 {
		pinnedBudget = envIntOrDefault("HUGO_KV_PINNED_BUDGET_BYTES", DefaultPinnedBudgetBytes)
	}

	s := &Service{
		repo:              cfg.Repo,
		clock:             clk,
		bus:               cfg.Bus,
		scrubber:          cfg.Scrubber,
		logger:            lgr,
		deviceID:          deviceID,
		maxValueBytes:     maxVal,
		pinnedBudgetBytes: pinnedBudget,
	}

	if cfg.Meter != nil {
		if ctr, err := telemetry.NewKVOps(cfg.Meter); err == nil {
			s.kvOps = ctr
		}
	} else if cfg.Telemetry != nil {
		if cfg.Telemetry.Instruments != nil {
			s.kvOps = cfg.Telemetry.Instruments.KVOps
		} else if cfg.Telemetry.MeterProvider != nil {
			if ctr, err := telemetry.NewKVOps(cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)); err == nil {
				s.kvOps = ctr
			}
		}
	}

	return s, nil
}

// MaxValueBytes returns the enforced value byte limit.
func (s *Service) MaxValueBytes() int { return s.maxValueBytes }

// PinnedBudgetBytes returns the default ctx.kv.pinned byte budget.
func (s *Service) PinnedBudgetBytes() int { return s.pinnedBudgetBytes }

// Get fetches one live KV entry. Expired entries return ports.ErrNotFound.
func (s *Service) Get(ctx context.Context, key storekv.EntryKey) (storekv.Entry, error) {
	now := s.clock.Now().UTC()
	entry, err := s.repo.Get(ctx, key, false, &now)
	if err != nil {
		return storekv.Entry{}, err
	}
	s.recordOp(ctx, "get", "ok")
	return entry, nil
}

// List returns paginated KV entries matching f.
func (s *Service) List(ctx context.Context, f storekv.ListFilter) (storekv.ListPage, error) {
	now := s.clock.Now().UTC()
	if f.Now == nil {
		f.Now = &now
	}
	page, err := s.repo.List(ctx, f)
	if err != nil {
		return storekv.ListPage{}, err
	}
	s.recordOp(ctx, "list", "ok")
	return page, nil
}

// Set validates value type, size, and secret hygiene, applies provenance/taint
// rules (person writes clear taint), enforces CAS, persists the row, and emits
// `kv.changed(op=set)` without the value.
func (s *Service) Set(ctx context.Context, req SetRequest) (storekv.Entry, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return storekv.Entry{}, err
	}
	if err := storekv.ValidateNamespaceKey(req.Namespace, req.BotID, req.TaskSlug, req.Key); err != nil {
		return storekv.Entry{}, err
	}

	encoded, err := ValidateAndEncodeValue(req.Value, req.ValueType, s.maxValueBytes, s.scrubber)
	if err != nil {
		if errors.Is(err, storekv.ErrTooLarge) {
			s.recordOp(ctx, "set", "too_large")
		} else if errors.Is(err, ErrSecretValueRejected) {
			s.recordOp(ctx, "set", "denied")
		}
		return storekv.Entry{}, err
	}

	if len(req.Tags) > storekv.MaxTags {
		return storekv.Entry{}, &FieldValidationError{
			Field:   "/tags",
			Message: fmt.Sprintf("at most %d tags allowed", storekv.MaxTags),
		}
	}
	if req.TTLSeconds != nil && (*req.TTLSeconds < storekv.MinTTLSeconds || *req.TTLSeconds > storekv.MaxTTLSeconds) {
		return storekv.Entry{}, &FieldValidationError{
			Field:   "/ttl_seconds",
			Message: fmt.Sprintf("ttl_seconds must be between %d and %d", storekv.MinTTLSeconds, storekv.MaxTTLSeconds),
		}
	}

	actorKind := strings.TrimSpace(req.ActorKind)
	if actorKind == "" {
		actorKind = storekv.ActorBot
	}
	provenance := strings.TrimSpace(req.Provenance)
	tainted := req.Tainted
	if actorKind == storekv.ActorUser {
		// Person writes always clear taint (D-082 / kv.yaml).
		tainted = false
		if provenance == "" || provenance == storekv.ProvenanceBot {
			provenance = storekv.ProvenancePerson
		}
	} else if provenance == "" {
		provenance = storekv.ProvenanceBot
	}

	now := s.clock.Now().UTC()
	res, err := s.repo.Put(ctx, storekv.PutInput{
		EntryKey: storekv.EntryKey{
			Namespace: req.Namespace,
			BotID:     req.BotID,
			TaskSlug:  req.TaskSlug,
			Key:       req.Key,
		},
		Value:           encoded,
		ValueType:       req.ValueType,
		ExpectedVersion: req.ExpectedVersion,
		Pinned:          req.Pinned,
		Provenance:      provenance,
		Tainted:         tainted,
		Tags:            req.Tags,
		TTLSeconds:      req.TTLSeconds,
		UpdatedByKind:   actorKind,
		UpdatedByID:     req.ActorID,
		Now:             &now,
	})
	if err != nil {
		var conflict *storekv.ConflictError
		if errors.As(err, &conflict) {
			s.recordOp(ctx, "set", "conflict")
		} else if errors.Is(err, storekv.ErrTooLarge) {
			s.recordOp(ctx, "set", "too_large")
		}
		return storekv.Entry{}, err
	}

	s.recordOp(ctx, "set", "ok")
	s.publishChanged(ctx, accountID, res.Entry, "set", now)
	return res.Entry, nil
}

// Delete removes one entry, emits `kv.changed(op=delete)` without value, and
// records the metric.
func (s *Service) Delete(ctx context.Context, key storekv.EntryKey, expectedVersion *int64) (storekv.Entry, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return storekv.Entry{}, err
	}
	deleted, err := s.repo.Delete(ctx, key, expectedVersion)
	if err != nil {
		var conflict *storekv.ConflictError
		if errors.As(err, &conflict) {
			s.recordOp(ctx, "delete", "conflict")
		}
		return storekv.Entry{}, err
	}
	s.recordOp(ctx, "delete", "ok")
	s.publishChanged(ctx, accountID, deleted, "delete", s.clock.Now().UTC())
	return deleted, nil
}

// SweepExpired removes expired entries for the account on ctx and emits
// `kv.changed(op=expired)` for each swept key.
func (s *Service) SweepExpired(ctx context.Context, limit int) (int, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, err
	}
	now := s.clock.Now().UTC()
	swept, err := s.repo.SweepExpired(ctx, &now, limit)
	if err != nil {
		return 0, err
	}
	for _, e := range swept {
		s.recordOp(ctx, "expire", "ok")
		s.publishChanged(ctx, accountID, e, "expired", now)
	}
	return len(swept), nil
}

// Pinned implements collab.KVSnapshot: returns the frozen snapshot of pinned,
// untainted, unexpired entries across account, bot, and task namespaces bounded
// by maxBytes (default HUGO_KV_PINNED_BUDGET_BYTES = 2048).
func (s *Service) Pinned(ctx context.Context, botID, taskSlug string, maxBytes int) (collab.KVPinned, error) {
	if maxBytes <= 0 {
		maxBytes = s.pinnedBudgetBytes
	}
	now := s.clock.Now().UTC()
	rows, err := s.repo.ListPinnedForSnapshot(ctx, botID, taskSlug, &now)
	if err != nil {
		return collab.KVPinned{}, err
	}

	snap := collab.KVPinned{
		Entries: make([]collab.KVEntry, 0, len(rows)),
	}
	usedBytes := 0
	for _, row := range rows {
		// Defensive guard: never include tainted or expired entries in ctx.kv.pinned.
		if row.Tainted || row.IsExpired(now) {
			continue
		}
		valCopy := make([]byte, len(row.Value))
		copy(valCopy, row.Value)
		lineBytes := len(row.Namespace) + 1 + len(row.Key) + 3 + len(valCopy) + 1
		if usedBytes+lineBytes > maxBytes {
			snap.Truncated = true
			continue
		}
		usedBytes += lineBytes
		if row.Version > snap.SnapshotVersion {
			snap.SnapshotVersion = row.Version
		}
		snap.Entries = append(snap.Entries, collab.KVEntry{
			Namespace:  row.Namespace,
			Key:        row.Key,
			Value:      valCopy,
			Version:    row.Version,
			Provenance: row.Provenance,
		})
	}
	return snap, nil
}

// RenderPinnedSlot formats a frozen KVPinned snapshot for injection into the
// `ctx.kv.pinned` prompt slot. Only untainted entries appear in the snapshot.
func RenderPinnedSlot(snap collab.KVPinned) string {
	if len(snap.Entries) == 0 {
		return ""
	}
	var b strings.Builder
	for _, e := range snap.Entries {
		b.WriteString(e.Namespace)
		b.WriteByte(':')
		b.WriteString(e.Key)
		b.WriteString(" = ")
		b.Write(e.Value)
		b.WriteByte('\n')
	}
	if snap.Truncated {
		b.WriteString("... (additional pinned KV entries omitted due to budget)\n")
	}
	return b.String()
}

// SyncBatch merges a batch of host<->cloud KV entries (bot and task namespaces,
// plus account when allowAccount=true for cloud->bot replication) using LWW per
// version and returning a secret-free SyncReport with conflict metadata.
func (s *Service) SyncBatch(ctx context.Context, entries []storekv.Entry, allowAccount bool) (SyncReport, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return SyncReport{}, err
	}
	var report SyncReport
	now := s.clock.Now().UTC()
	for _, e := range entries {
		decoded, decErr := decodeWithNumbers(e.Value)
		if decErr != nil {
			return report, fmt.Errorf("%w: synced entry %s has invalid JSON value", ports.ErrInvalidInput, e.Key)
		}
		if ContainsSecret(decoded, e.Value, s.scrubber) {
			s.recordOp(ctx, "set", "denied")
			return report, ErrSecretValueRejected
		}
		res, applyErr := s.repo.ApplySyncEntry(ctx, e, allowAccount)
		if applyErr != nil {
			return report, applyErr
		}
		switch res.Outcome {
		case storekv.SyncApplied:
			report.Applied++
			s.publishChanged(ctx, accountID, res.Winner, "set", now)
		case storekv.SyncUnchanged:
			report.Unchanged++
		case storekv.SyncConflict:
			report.Conflicts = append(report.Conflicts, SyncConflict{
				Namespace:     res.Winner.Namespace,
				BotID:         res.Winner.BotID,
				TaskSlug:      res.Winner.TaskSlug,
				Key:           res.Winner.Key,
				LocalVersion:  res.LocalVersion,
				RemoteVersion: res.RemoteVersion,
				WinnerVersion: res.Winner.Version,
			})
			if res.Mutated {
				s.publishChanged(ctx, accountID, res.Winner, "set", now)
			}
			s.recordOp(ctx, "set", "conflict")
		}
	}
	return report, nil
}

// ExportBotNamespaces lists all live `bot` and `task` entries belonging to botID
// for host<->cloud synchronization.
func (s *Service) ExportBotNamespaces(ctx context.Context, botID string) ([]storekv.Entry, error) {
	now := s.clock.Now().UTC()
	var out []storekv.Entry
	var cursor string
	for {
		page, err := s.repo.List(ctx, storekv.ListFilter{
			BotID:          botID,
			IncludeExpired: false,
			Cursor:         cursor,
			Limit:          storekv.MaxPageLimit,
			Now:            &now,
		})
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			if item.Namespace == storekv.NamespaceBot || item.Namespace == storekv.NamespaceTask {
				out = append(out, item)
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return out, nil
}

func (s *Service) recordOp(ctx context.Context, op, outcome string) {
	if s == nil {
		return
	}
	s.kvOps.Add(ctx, 1,
		attribute.String("op", op),
		attribute.String("outcome", outcome),
	)
}

func (s *Service) publishChanged(ctx context.Context, accountID string, entry storekv.Entry, op string, at time.Time) {
	if s.bus == nil {
		return
	}
	dataBytes, err := json.Marshal(ChangedEvent{
		Namespace: entry.Namespace,
		BotID:     entry.BotID,
		TaskSlug:  entry.TaskSlug,
		Key:       entry.Key,
		Version:   entry.Version,
		Op:        op,
		Pinned:    entry.Pinned,
		Tainted:   entry.Tainted,
		SizeBytes: entry.SizeBytes,
	})
	if err != nil {
		return
	}
	env := gen.EventEnvelope{
		Type:      EventTypeKVChanged,
		AccountID: accountID,
		DeviceID:  s.deviceID,
		Seq:       s.eventSeq.Add(1),
		Fence:     0,
		At:        at.UTC(),
		BotID:     entry.BotID,
		Data:      json.RawMessage(dataBytes),
	}
	wire, err := json.Marshal(env)
	if err != nil {
		return
	}
	topic := EventTypeKVChanged + "." + accountID
	if err := s.bus.Publish(ctx, topic, wire); err != nil {
		s.logger.LogAttrs(ctx, slog.LevelWarn, "kv.event_publish_failed",
			slog.String("account_id", accountID),
			slog.String("bot_id", entry.BotID),
			slog.String("op", op),
		)
	}
}

func envIntOrDefault(name string, def int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	return n
}
