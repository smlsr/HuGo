package conflict

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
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
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	synccommands "github.com/hugo-ai/hugo/internal/sync/commands"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ResolveRequest describes a person's resolution decision for an open
// ConflictCard. For ChoiceMerged, set ClearText: true or pass a non-nil
// MergedTextPtr pointing to "" to explicitly clear text/instructions.
type ResolveRequest struct {
	CardID          string          `json:"card_id"`
	Choice          Choice          `json:"choice"`
	MergedText      string          `json:"merged_text,omitempty"`
	MergedTextPtr   *string         `json:"-"`
	ClearText       bool            `json:"clear_text,omitempty"`
	MergedSnapshot  json.RawMessage `json:"merged_snapshot,omitempty"`
	Actor           string          `json:"actor,omitempty"`
	IdempotencyKey  string          `json:"idempotency_key,omitempty"`
	TargetDeviceIDs []string        `json:"target_device_ids,omitempty"`
}

// ResolveResult captures the committed new version and convergence commands
// emitted when resolving a ConflictCard.
type ResolveResult struct {
	Card     ConflictCard    `json:"card"`
	Object   ConfigObject    `json:"object"`
	Version  int64           `json:"version"`
	Commands []ports.Command `json:"commands,omitempty"`
	Replayed bool            `json:"replayed"`
}

// ResolveIdempotencyRecord stores the committed ResolveResult for a tenant's
// Idempotency-Key so retries return the identical response without bumping
// config versions again or re-enqueuing duplicate commands.
type ResolveIdempotencyRecord struct {
	AccountID   string        `json:"account_id"`
	Key         string        `json:"key"`
	RequestHash string        `json:"request_hash"`
	Result      ResolveResult `json:"result"`
	CreatedAt   time.Time     `json:"created_at"`
	ExpiresAt   time.Time     `json:"expires_at"`
}

// IdempotencyStore persists tenant-scoped ResolveIdempotencyRecord values.
type IdempotencyStore interface {
	Get(ctx context.Context, key string) (ResolveIdempotencyRecord, bool, error)
	Put(ctx context.Context, rec ResolveIdempotencyRecord) error
}

type idemKey struct {
	accountID string
	key       string
}

// MemoryIdempotencyStore is a thread-safe, tenant-scoped in-memory
// IdempotencyStore with TTL expiry enforcement.
type MemoryIdempotencyStore struct {
	mu      sync.RWMutex
	clock   ports.Clock
	records map[idemKey]ResolveIdempotencyRecord
}

// NewMemoryIdempotencyStore creates an empty MemoryIdempotencyStore.
func NewMemoryIdempotencyStore(clock ports.Clock) *MemoryIdempotencyStore {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &MemoryIdempotencyStore{
		clock:   clock,
		records: make(map[idemKey]ResolveIdempotencyRecord),
	}
}

func (m *MemoryIdempotencyStore) Get(ctx context.Context, key string) (ResolveIdempotencyRecord, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ResolveIdempotencyRecord{}, false, err
	}
	k := idemKey{accountID: acct, key: strings.TrimSpace(key)}
	m.mu.RLock()
	rec, ok := m.records[k]
	m.mu.RUnlock()
	if !ok {
		return ResolveIdempotencyRecord{}, false, nil
	}
	if !rec.ExpiresAt.IsZero() && !m.clock.Now().UTC().Before(rec.ExpiresAt.UTC()) {
		m.mu.Lock()
		if cur, still := m.records[k]; still && !cur.ExpiresAt.IsZero() && !m.clock.Now().UTC().Before(cur.ExpiresAt.UTC()) {
			delete(m.records, k)
		}
		m.mu.Unlock()
		return ResolveIdempotencyRecord{}, false, nil
	}
	return cloneResolveIdempotencyRecord(rec), true, nil
}

func (m *MemoryIdempotencyStore) Put(ctx context.Context, rec ResolveIdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	rec.AccountID = acct
	rec.Key = strings.TrimSpace(rec.Key)
	if rec.Key == "" {
		return fmt.Errorf("%w: idempotency key is required", ports.ErrInvalidInput)
	}
	k := idemKey{accountID: acct, key: rec.Key}
	m.mu.Lock()
	m.records[k] = cloneResolveIdempotencyRecord(rec)
	m.mu.Unlock()
	return nil
}

// ResolverConfig configures a conflict Resolver.
type ResolverConfig struct {
	Configs        ConfigStore
	Conflicts      ConflictStore
	Commands       ports.Commands
	CommandsLookup func() ports.Commands
	Devices        DeviceLister
	DevicesLookup  func() DeviceLister
	Idempotency    IdempotencyStore
	IdempotencyTTL time.Duration
	Tx             ports.Tx
	Bus            ports.Bus
	BusLookup      func() ports.Bus
	Clock          ports.Clock
	Logger         *slog.Logger
	TracerProvider trace.TracerProvider
}

// Resolver atomically applies a person's conflict resolution (`mine`, `theirs`,
// or `merged`) as a new version (`cloud_version + 1`), enqueues `config.apply`
// commands so all devices converge, emits `config.changed` on ports.Bus, and
// guarantees idempotency and failure recovery via `Idempotency-Key`.
type Resolver struct {
	configs        ConfigStore
	conflicts      ConflictStore
	commands       ports.Commands
	commandsLookup func() ports.Commands
	devices        DeviceLister
	devicesLookup  func() DeviceLister
	idempotency    IdempotencyStore
	idempotencyTTL time.Duration
	tx             ports.Tx
	bus            ports.Bus
	busLookup      func() ports.Bus
	clock          ports.Clock
	logger         *slog.Logger
	tracer         trace.Tracer

	lockMu    sync.Mutex
	cardLocks map[cardKey]*sync.Mutex
	idemLocks map[idemKey]*sync.Mutex
}

// NewResolver constructs a conflict Resolver.
func NewResolver(cfg ResolverConfig) (*Resolver, error) {
	if cfg.Configs == nil {
		return nil, fmt.Errorf("%w: config store is required", ports.ErrInvalidInput)
	}
	if cfg.Conflicts == nil {
		return nil, fmt.Errorf("%w: conflict store is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	idem := cfg.Idempotency
	if idem == nil {
		idem = NewMemoryIdempotencyStore(clk)
	}
	ttl := cfg.IdempotencyTTL
	if ttl <= 0 {
		ttl = DefaultIdempotencyTTL
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	tp := cfg.TracerProvider
	if tp == nil {
		tp = tracenoop.NewTracerProvider()
	}

	return &Resolver{
		configs:        cfg.Configs,
		conflicts:      cfg.Conflicts,
		commands:       cfg.Commands,
		commandsLookup: cfg.CommandsLookup,
		devices:        cfg.Devices,
		devicesLookup:  cfg.DevicesLookup,
		idempotency:    idem,
		idempotencyTTL: ttl,
		tx:             cfg.Tx,
		bus:            cfg.Bus,
		busLookup:      cfg.BusLookup,
		clock:          clk,
		logger:         logger,
		tracer:         tp.Tracer("hugo/internal/sync/conflict/resolver"),
		cardLocks:      make(map[cardKey]*sync.Mutex),
		idemLocks:      make(map[idemKey]*sync.Mutex),
	}, nil
}

func (r *Resolver) resolveCommands() ports.Commands {
	if r.commands != nil {
		return r.commands
	}
	if r.commandsLookup != nil {
		return r.commandsLookup()
	}
	return nil
}

func (r *Resolver) resolveDevices() DeviceLister {
	if r.devices != nil {
		return r.devices
	}
	if r.devicesLookup != nil {
		return r.devicesLookup()
	}
	return nil
}

func (r *Resolver) resolveBus() ports.Bus {
	if r.bus != nil {
		return r.bus
	}
	if r.busLookup != nil {
		return r.busLookup()
	}
	return nil
}

func (r *Resolver) lockCard(acct, cardID string) *sync.Mutex {
	k := cardKey{accountID: acct, cardID: cardID}
	r.lockMu.Lock()
	defer r.lockMu.Unlock()
	mu, ok := r.cardLocks[k]
	if !ok {
		mu = &sync.Mutex{}
		r.cardLocks[k] = mu
	}
	return mu
}

func (r *Resolver) lockIdem(acct, key string) *sync.Mutex {
	k := idemKey{accountID: acct, key: key}
	r.lockMu.Lock()
	defer r.lockMu.Unlock()
	mu, ok := r.idemLocks[k]
	if !ok {
		mu = &sync.Mutex{}
		r.idemLocks[k] = mu
	}
	return mu
}

// Resolve atomically applies the person's choice (`mine`, `theirs`, or
// `merged`) for req.CardID as version `cloud_version + 1`, persists durable
// delivery progress (`CommandCSeqs`, `SkippedDevices`, `EventPublished`),
// enqueues `config.apply` convergence commands to every active target device,
// publishes `config.changed` on ports.Bus, and records the result under
// req.IdempotencyKey when supplied.
//
// If a post-commit `cmds.Enqueue` fails transiently, retrying with the same
// `Idempotency-Key` and identical payload resumes delivery ONLY for devices
// that have not yet received a command, persists updated `CommandCSeqs`,
// emits `config.changed`, and writes the idempotency record cleanly.
func (r *Resolver) Resolve(ctx context.Context, req ResolveRequest) (ResolveResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ResolveResult{}, err
	}

	normReq, err := normalizeResolveRequest(req)
	if err != nil {
		return ResolveResult{}, err
	}

	ctx, span := r.tracer.Start(ctx, "sync.conflict.resolve",
		trace.WithAttributes(attribute.String("conflict.choice", string(normReq.Choice))))
	defer span.End()

	reqHash := hashResolveRequest(normReq)

	// Serialize concurrent requests sharing the same Idempotency-Key first so a
	// duplicate in-flight retry waits for the primary call and replays cleanly.
	if normReq.IdempotencyKey != "" {
		iMu := r.lockIdem(acct, normReq.IdempotencyKey)
		iMu.Lock()
		defer iMu.Unlock()

		rec, found, gErr := r.idempotency.Get(ctx, normReq.IdempotencyKey)
		if gErr != nil {
			span.RecordError(gErr)
			span.SetStatus(codes.Error, "idempotency lookup failed")
			return ResolveResult{}, gErr
		}
		if found {
			if rec.RequestHash != reqHash {
				logConflictEvent(ctx, r.logger, slog.LevelWarn, acct, "", "", "idempotency_conflict",
					slog.String("choice", string(normReq.Choice)),
				)
				return ResolveResult{}, ErrIdempotencyKeyReuse
			}
			replayed := cloneResolveResult(rec.Result)
			replayed.Replayed = true
			logConflictEvent(ctx, r.logger, slog.LevelInfo, acct, replayed.Card.BotID, "", "resolved_replay",
				slog.String("choice", string(normReq.Choice)),
				slog.Int64("resolved_version", replayed.Version),
			)
			return replayed, nil
		}
	}

	cMu := r.lockCard(acct, normReq.CardID)
	cMu.Lock()
	defer cMu.Unlock()

	card, err := r.conflicts.GetCard(ctx, normReq.CardID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "card lookup failed")
		return ResolveResult{}, err
	}

	// If the card is already marked resolved, check whether this is a retry
	// carrying the SAME Idempotency-Key (for example recovering from an earlier
	// post-commit cmds.Enqueue failure).
	if card.Status == CardStatusResolved {
		if normReq.IdempotencyKey == "" || card.Resolution == nil || card.Resolution.IdempotencyKey != normReq.IdempotencyKey {
			logConflictEvent(ctx, r.logger, slog.LevelInfo, acct, card.BotID, "", "already_resolved",
				slog.String("object_type", string(card.ObjectType)),
			)
			return ResolveResult{}, ErrAlreadyResolved
		}
		if card.Resolution.RequestHash != "" && card.Resolution.RequestHash != reqHash {
			logConflictEvent(ctx, r.logger, slog.LevelWarn, acct, card.BotID, "", "idempotency_conflict",
				slog.String("choice", string(normReq.Choice)),
			)
			return ResolveResult{}, ErrIdempotencyKeyReuse
		}
		return r.resumeResolvedDelivery(ctx, span, acct, card, normReq, reqHash)
	}

	var (
		resolvedText      string
		resolvedClearText bool
		resolvedSnapshot  json.RawMessage
	)
	switch normReq.Choice {
	case ChoiceMine:
		resolvedText = card.LocalText
		resolvedSnapshot = cloneRawMessage(card.LocalSnapshot)
		resolvedClearText = resolvedText == "" && (card.LocalClearText || inferTextClearIntent(card.LocalText, normReq.ClearText, card.Field, card.LocalSnapshot))
	case ChoiceTheirs:
		resolvedText = card.CloudText
		resolvedSnapshot = cloneRawMessage(card.CloudSnapshot)
		resolvedClearText = resolvedText == "" && (card.CloudClearText || inferTextClearIntent(card.CloudText, normReq.ClearText, card.Field, card.CloudSnapshot))
	case ChoiceMerged:
		resolvedText = normReq.MergedText
		resolvedSnapshot = cloneRawMessage(normReq.MergedSnapshot)
		resolvedClearText = resolvedText == "" && (normReq.ClearText || snapshotHasExplicitEmptyText(normReq.MergedSnapshot))
	default:
		return ResolveResult{}, fmt.Errorf("%w: invalid choice %q", ports.ErrInvalidInput, normReq.Choice)
	}

	targetDevices, err := r.collectTargetDevices(ctx, card.DeviceID, normReq.TargetDeviceIDs)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "collect target devices failed")
		return ResolveResult{}, err
	}

	now := r.clock.Now().UTC().Truncate(time.Microsecond)
	nextVersion := card.CloudVersion + 1
	actor := firstNonEmpty(normReq.Actor, "user")

	var (
		resolvedCard ConflictCard
		nextObj      ConfigObject
	)

	runTx := func(txCtx context.Context) error {
		nextObj = ConfigObject{
			AccountID:  acct,
			ObjectType: card.ObjectType,
			ID:         card.ObjectID,
			Field:      card.Field,
			Version:    nextVersion,
			Text:       resolvedText,
			ClearText:  resolvedClearText,
			Snapshot:   cloneRawMessage(resolvedSnapshot),
			UpdatedBy:  actor,
			UpdatedAt:  now,
		}

		if err := r.configs.PutConfigIfVersion(txCtx, nextObj, card.CloudVersion); err != nil {
			if errors.Is(err, ports.ErrConflict) {
				return ErrVersionChanged
			}
			return err
		}
		if savedObj, gErr := r.configs.GetConfig(txCtx, card.ObjectType, card.ObjectID); gErr == nil {
			nextObj = savedObj
		}

		resolution := Resolution{
			Choice:           normReq.Choice,
			ResolvedVersion:  nextVersion,
			ResolvedText:     resolvedText,
			ClearText:        resolvedClearText,
			ResolvedSnapshot: cloneRawMessage(resolvedSnapshot),
			ResolvedBy:       actor,
			IdempotencyKey:   normReq.IdempotencyKey,
			RequestHash:      reqHash,
			TargetDeviceIDs:  cloneStrings(targetDevices),
			CommandCSeqs:     make(map[string]int64),
			EventPublished:   false,
			ResolvedAt:       now,
		}
		updatedCard, rErr := r.conflicts.ResolveCardIfOpen(txCtx, card.ID, resolution)
		if rErr != nil {
			return rErr
		}
		resolvedCard = updatedCard
		return nil
	}

	if r.tx != nil {
		err = r.tx.InTx(ctx, runTx)
	} else {
		err = runTx(ctx)
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logConflictEvent(ctx, r.logger, slog.LevelWarn, acct, card.BotID, "", "resolve_error",
			slog.String("object_type", string(card.ObjectType)),
			slog.String("choice", string(normReq.Choice)),
		)
		return ResolveResult{}, err
	}

	return r.completePostCommitDelivery(ctx, span, acct, resolvedCard, nextObj, targetDevices, normReq.IdempotencyKey, reqHash, false)
}

func (r *Resolver) resumeResolvedDelivery(
	ctx context.Context,
	span trace.Span,
	acct string,
	card ConflictCard,
	normReq ResolveRequest,
	reqHash string,
) (ResolveResult, error) {
	res := card.Resolution
	nextObj := ConfigObject{
		AccountID:  acct,
		ObjectType: card.ObjectType,
		ID:         card.ObjectID,
		Field:      card.Field,
		Version:    res.ResolvedVersion,
		Text:       res.ResolvedText,
		ClearText:  res.ClearText,
		Snapshot:   cloneRawMessage(res.ResolvedSnapshot),
		UpdatedBy:  res.ResolvedBy,
		UpdatedAt:  res.ResolvedAt,
	}
	if savedObj, gErr := r.configs.GetConfig(ctx, card.ObjectType, card.ObjectID); gErr == nil && savedObj.Version == res.ResolvedVersion {
		nextObj = savedObj
	}

	targetDevices := cloneStrings(res.TargetDeviceIDs)
	if len(targetDevices) == 0 {
		var err error
		targetDevices, err = r.collectTargetDevices(ctx, card.DeviceID, normReq.TargetDeviceIDs)
		if err != nil {
			return ResolveResult{}, err
		}
	}

	allDelivered := res.EventPublished
	if allDelivered && r.resolveCommands() != nil {
		skipped := toStringSet(res.SkippedDevices)
		for _, devID := range targetDevices {
			if _, isSkipped := skipped[devID]; isSkipped {
				continue
			}
			if res.CommandCSeqs[devID] <= 0 {
				allDelivered = false
				break
			}
		}
	}

	return r.completePostCommitDelivery(ctx, span, acct, card, nextObj, targetDevices, normReq.IdempotencyKey, reqHash, allDelivered)
}

func (r *Resolver) completePostCommitDelivery(
	ctx context.Context,
	span trace.Span,
	acct string,
	resolvedCard ConflictCard,
	nextObj ConfigObject,
	targetDevices []string,
	idempotencyKey string,
	reqHash string,
	alreadyComplete bool,
) (ResolveResult, error) {
	resMeta := resolvedCard.Resolution
	if resMeta == nil {
		return ResolveResult{}, fmt.Errorf("%w: resolved card missing resolution metadata", ports.ErrConflict)
	}
	now := resMeta.ResolvedAt.UTC()
	if now.IsZero() {
		now = r.clock.Now().UTC().Truncate(time.Microsecond)
	}

	cseqs := make(map[string]int64, len(resMeta.CommandCSeqs)+len(targetDevices))
	for k, v := range resMeta.CommandCSeqs {
		if v > 0 {
			cseqs[k] = v
		}
	}
	skippedSet := toStringSet(resMeta.SkippedDevices)
	var skippedList []string
	for d := range skippedSet {
		skippedList = append(skippedList, d)
	}
	sort.Strings(skippedList)

	var enqueued []ports.Command

	if cmds := r.resolveCommands(); cmds != nil && len(targetDevices) > 0 {
		applyPayload := ConfigApplyCommandPayload{
			CardID:      resolvedCard.ID,
			ObjectType:  resolvedCard.ObjectType,
			ObjectID:    resolvedCard.ObjectID,
			Field:       resolvedCard.Field,
			BaseVersion: resolvedCard.CloudVersion,
			Version:     resMeta.ResolvedVersion,
			Text:        resMeta.ResolvedText,
			ClearText:   resMeta.ClearText,
			Snapshot:    cloneRawMessage(resMeta.ResolvedSnapshot),
			Choice:      resMeta.Choice,
			ResolvedBy:  resMeta.ResolvedBy,
			ResolvedAt:  now,
		}
		rawApplyPayload, mErr := json.Marshal(applyPayload)
		if mErr != nil {
			span.RecordError(mErr)
			span.SetStatus(codes.Error, mErr.Error())
			return ResolveResult{}, fmt.Errorf("sync/conflict: marshal %s payload: %w", CommandTypeConfigApply, mErr)
		}

		for _, devID := range targetDevices {
			if cseqs[devID] > 0 {
				continue
			}
			if _, isSkipped := skippedSet[devID]; isSkipped {
				continue
			}
			cmd, eErr := cmds.Enqueue(ctx, devID, CommandTypeConfigApply, rawApplyPayload)
			if eErr != nil {
				if errors.Is(eErr, ports.ErrNotFound) {
					// Device was concurrently deleted/revoked after pre-check;
					// mark skipped and continue delivering to active devices.
					skippedSet[devID] = struct{}{}
					skippedList = append(skippedList, devID)
					sort.Strings(skippedList)
					logConflictEvent(ctx, r.logger, slog.LevelWarn, acct, resolvedCard.BotID, "", "enqueue_device_gone",
						slog.String("object_type", string(resolvedCard.ObjectType)),
					)
					continue
				}
				// Persist any progress achieved before this failure so a retry
				// with the same Idempotency-Key never double-enqueues prior devices.
				_, _ = r.conflicts.UpdateResolutionProgress(ctx, resolvedCard.ID, cseqs, skippedList, resMeta.EventPublished)
				span.RecordError(eErr)
				span.SetStatus(codes.Error, eErr.Error())
				logConflictEvent(ctx, r.logger, slog.LevelWarn, acct, resolvedCard.BotID, "", "enqueue_error",
					slog.String("object_type", string(resolvedCard.ObjectType)),
				)
				return ResolveResult{}, fmt.Errorf("sync/conflict: enqueue %s for device %s: %w", CommandTypeConfigApply, devID, eErr)
			}
			cseqs[devID] = cmd.CSeq
			enqueued = append(enqueued, cmd)
		}
	}

	published := resMeta.EventPublished
	if !published {
		if bus := r.resolveBus(); bus != nil {
			env, encErr := buildEventEnvelope(acct, "", resolvedCard.BotID, "", now, gen.ConfigChangedEvent{
				ObjectType:  string(resolvedCard.ObjectType),
				ID:          resolvedCard.ObjectID,
				Version:     resMeta.ResolvedVersion,
				BaseVersion: resolvedCard.CloudVersion,
				Operation:   "update",
				ChangedBy:   resMeta.ResolvedBy,
			})
			if encErr == nil {
				if pubErr := publishEnvelope(ctx, bus, env); pubErr != nil {
					logConflictEvent(ctx, r.logger, slog.LevelWarn, acct, resolvedCard.BotID, "", "publish_error")
				} else {
					published = true
				}
			}
		} else {
			published = true
		}
	}

	updatedCard, pErr := r.conflicts.UpdateResolutionProgress(ctx, resolvedCard.ID, cseqs, skippedList, published)
	if pErr == nil {
		resolvedCard = updatedCard
	} else {
		mergeResolutionProgress(resolvedCard.Resolution, cseqs, skippedList, published)
	}

	out := ResolveResult{
		Card:     cloneConflictCard(resolvedCard),
		Object:   cloneConfigObject(nextObj),
		Version:  resMeta.ResolvedVersion,
		Commands: clonePortCommands(enqueued),
		Replayed: alreadyComplete,
	}

	if idempotencyKey != "" {
		rec := ResolveIdempotencyRecord{
			AccountID:   acct,
			Key:         idempotencyKey,
			RequestHash: reqHash,
			Result:      cloneResolveResult(out),
			CreatedAt:   now,
			ExpiresAt:   now.Add(r.idempotencyTTL),
		}
		if pErr := r.idempotency.Put(ctx, rec); pErr != nil {
			logConflictEvent(ctx, r.logger, slog.LevelWarn, acct, resolvedCard.BotID, "", "idempotency_persist_error")
		}
	}

	span.SetAttributes(
		attribute.Int64("conflict.resolved_version", resMeta.ResolvedVersion),
		attribute.Int("conflict.target_devices", len(targetDevices)),
	)
	outcome := "resolved"
	if alreadyComplete {
		outcome = "resolved_replay"
	}
	logConflictEvent(ctx, r.logger, slog.LevelInfo, acct, resolvedCard.BotID, "", outcome,
		slog.String("object_type", string(resolvedCard.ObjectType)),
		slog.String("choice", string(resMeta.Choice)),
		slog.Int64("resolved_version", resMeta.ResolvedVersion),
		slog.Int("target_devices", len(targetDevices)),
	)
	return out, nil
}

// collectTargetDevices validates explicit TargetDeviceIDs against active tenant
// devices (failing pre-commit with ports.ErrNotFound for missing, revoked, or
// cross-tenant IDs when a DeviceLister is configured) and gracefully skips a
// deleted/revoked originating device so remaining active devices still converge.
func (r *Resolver) collectTargetDevices(ctx context.Context, originDeviceID string, explicit []string) ([]string, error) {
	devLister := r.resolveDevices()
	if devLister != nil {
		active, err := devLister.ListActiveDeviceIDs(ctx)
		if err != nil {
			return nil, err
		}
		activeSet := toStringSet(active)
		for _, id := range explicit {
			trimmed := strings.TrimSpace(id)
			if trimmed == "" {
				continue
			}
			if _, ok := activeSet[trimmed]; !ok {
				return nil, ports.ErrNotFound
			}
		}
		seen := make(map[string]struct{}, len(active))
		for _, id := range active {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				seen[trimmed] = struct{}{}
			}
		}
		if origin := strings.TrimSpace(originDeviceID); origin != "" {
			if _, ok := activeSet[origin]; ok {
				seen[origin] = struct{}{}
			}
		}
		out := make([]string, 0, len(seen))
		for id := range seen {
			out = append(out, id)
		}
		sort.Strings(out)
		return out, nil
	}

	seen := make(map[string]struct{})
	add := func(id string) {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			seen[trimmed] = struct{}{}
		}
	}
	add(originDeviceID)
	for _, id := range explicit {
		add(id)
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

func normalizeResolveRequest(req ResolveRequest) (ResolveRequest, error) {
	req.CardID = strings.TrimSpace(req.CardID)
	req.Choice = Choice(strings.ToLower(strings.TrimSpace(string(req.Choice))))
	req.Actor = strings.TrimSpace(req.Actor)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)

	if req.CardID == "" {
		return ResolveRequest{}, fmt.Errorf("%w: card_id is required", ports.ErrInvalidInput)
	}
	if !req.Choice.Valid() {
		return ResolveRequest{}, fmt.Errorf("%w: choice must be mine, theirs, or merged", ports.ErrInvalidInput)
	}
	if req.IdempotencyKey != "" {
		if len(req.IdempotencyKey) > MaxIdempotencyKeyLength {
			return ResolveRequest{}, fmt.Errorf("%w: idempotency_key exceeds %d bytes", ports.ErrInvalidInput, MaxIdempotencyKeyLength)
		}
		for i := 0; i < len(req.IdempotencyKey); i++ {
			if req.IdempotencyKey[i] < 0x21 || req.IdempotencyKey[i] > 0x7e {
				return ResolveRequest{}, fmt.Errorf("%w: idempotency_key contains invalid character", ports.ErrInvalidInput)
			}
		}
	}

	snap, err := normalizeOptionalJSON(req.MergedSnapshot)
	if err != nil {
		return ResolveRequest{}, err
	}
	req.MergedSnapshot = snap

	if req.MergedTextPtr != nil {
		req.MergedText = *req.MergedTextPtr
		if req.MergedText == "" {
			req.ClearText = true
		}
	}
	if req.Choice == ChoiceMerged && req.MergedText == "" && snapshotHasExplicitEmptyText(req.MergedSnapshot) {
		req.ClearText = true
	}

	if req.Choice == ChoiceMerged && strings.TrimSpace(req.MergedText) == "" && len(req.MergedSnapshot) == 0 && !req.ClearText {
		return ResolveRequest{}, fmt.Errorf("%w: merged choice requires merged_text, merged_snapshot, or clear_text", ports.ErrInvalidInput)
	}

	if len(req.TargetDeviceIDs) > 0 {
		cleaned := make([]string, 0, len(req.TargetDeviceIDs))
		seen := make(map[string]struct{}, len(req.TargetDeviceIDs))
		for _, id := range req.TargetDeviceIDs {
			trimmed := strings.TrimSpace(id)
			if trimmed == "" || len(trimmed) > 128 {
				return ResolveRequest{}, fmt.Errorf("%w: target device id must be 1..128 printable chars", ports.ErrInvalidInput)
			}
			for i := 0; i < len(trimmed); i++ {
				if trimmed[i] < 0x21 || trimmed[i] > 0x7e {
					return ResolveRequest{}, fmt.Errorf("%w: target device id contains invalid character", ports.ErrInvalidInput)
				}
			}
			if _, ok := seen[trimmed]; ok {
				continue
			}
			seen[trimmed] = struct{}{}
			cleaned = append(cleaned, trimmed)
		}
		sort.Strings(cleaned)
		req.TargetDeviceIDs = cleaned
	}
	return req, nil
}

func hashResolveRequest(req ResolveRequest) string {
	var canonicalSnap string
	if len(req.MergedSnapshot) > 0 {
		var buf bytes.Buffer
		if json.Compact(&buf, req.MergedSnapshot) == nil {
			canonicalSnap = buf.String()
		} else {
			canonicalSnap = string(req.MergedSnapshot)
		}
	}
	h := sha256.New()
	_, _ = io.WriteString(h, req.CardID)
	_, _ = io.WriteString(h, "\x00")
	_, _ = io.WriteString(h, string(req.Choice))
	_, _ = io.WriteString(h, "\x00")
	_, _ = io.WriteString(h, req.MergedText)
	_, _ = io.WriteString(h, "\x00")
	if req.ClearText {
		_, _ = io.WriteString(h, "clear:1")
	} else {
		_, _ = io.WriteString(h, "clear:0")
	}
	_, _ = io.WriteString(h, "\x00")
	_, _ = io.WriteString(h, canonicalSnap)
	_, _ = io.WriteString(h, "\x00")
	for _, dev := range req.TargetDeviceIDs {
		_, _ = io.WriteString(h, dev)
		_, _ = io.WriteString(h, ",")
	}
	return hex.EncodeToString(h.Sum(nil))
}

func cloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func toStringSet(in []string) map[string]struct{} {
	out := make(map[string]struct{}, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out[trimmed] = struct{}{}
		}
	}
	return out
}

func clonePortCommands(in []ports.Command) []ports.Command {
	if len(in) == 0 {
		return nil
	}
	out := make([]ports.Command, len(in))
	for i, c := range in {
		c.Payload = cloneRawMessage(c.Payload)
		c.Result = cloneRawMessage(c.Result)
		out[i] = c
	}
	return out
}

func cloneResolveResult(in ResolveResult) ResolveResult {
	in.Card = cloneConflictCard(in.Card)
	in.Object = cloneConfigObject(in.Object)
	in.Commands = clonePortCommands(in.Commands)
	return in
}

func cloneResolveIdempotencyRecord(in ResolveIdempotencyRecord) ResolveIdempotencyRecord {
	in.Result = cloneResolveResult(in.Result)
	return in
}

// --- Bot-side durable SQLite stores (hugod) ---

// SQLiteBotConflictStore persists conflict cards and applied source markers in
// hugod's local SQLite database using database/sql so conflict cards survive
// restarts and are visible to local APIs.
type SQLiteBotConflictStore struct {
	db      *sql.DB
	clock   ports.Clock
	writeMu sync.Mutex
}

var (
	_ ConflictStore      = (*SQLiteBotConflictStore)(nil)
	_ CardInserter       = (*SQLiteBotConflictStore)(nil)
	_ CardEnqueueClaimer = (*SQLiteBotConflictStore)(nil)
)

// NewSQLiteBotConflictStore creates a SQLiteBotConflictStore and idempotently
// ensures its local SQLite tables exist.
func NewSQLiteBotConflictStore(ctx context.Context, db *sql.DB, clock ports.Clock) (*SQLiteBotConflictStore, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: sqlite db is required", ports.ErrInvalidInput)
	}
	if clock == nil {
		clock = ports.RealClock{}
	}
	s := &SQLiteBotConflictStore{db: db, clock: clock}
	if err := s.EnsureSchema(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func ensureSQLiteTableColumns(ctx context.Context, db *sql.DB, table string, defs []schemaColumnDef) error {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return fmt.Errorf("sync/conflict: inspect sqlite table %s: %w", table, err)
	}
	cols := make(map[string]bool)
	for rows.Next() {
		var (
			cid     int
			name    string
			colType string
			notNull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return fmt.Errorf("sync/conflict: scan sqlite table_info %s: %w", table, err)
		}
		cols[strings.ToLower(strings.TrimSpace(name))] = true
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, col := range defs {
		if col.table != table || cols[strings.ToLower(col.column)] {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", col.table, col.column, col.ddl)
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("sync/conflict: add sqlite column %s.%s: %w", col.table, col.column, err)
		}
		cols[strings.ToLower(col.column)] = true
	}
	return nil
}

// EnsureSchema idempotently creates hugod's local sync conflict and config tables.
func (s *SQLiteBotConflictStore) EnsureSchema(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	for _, stmt := range conflictSchemaDDL() {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("sync/conflict: ensure bot sqlite schema: %w", err)
		}
	}
	defs := additiveSchemaColumns()
	if err := ensureSQLiteTableColumns(ctx, s.db, "sync_conflict_cards", defs); err != nil {
		return err
	}
	if err := ensureSQLiteTableColumns(ctx, s.db, "sync_config_objects", defs); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteBotConflictStore) GetCard(ctx context.Context, cardID string) (ConflictCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, err
	}
	cardID = strings.TrimSpace(cardID)
	if cardID == "" {
		return ConflictCard{}, ports.ErrNotFound
	}
	var row sqlConflictCardRow
	err = s.db.QueryRowContext(ctx, `
		SELECT id, account_id, device_id, bot_id, object_type, object_id, field,
		       base_version, local_version, cloud_version, local_text, cloud_text,
		       local_clear_text, cloud_clear_text,
		       local_snapshot, cloud_snapshot, source_seq, command_cseq, command_claimed_at_ns, summary,
		       status, resolution_json, created_at, resolved_at
		FROM sync_conflict_cards
		WHERE account_id = ? AND id = ?
	`, acct, cardID).Scan(
		&row.ID, &row.AccountID, &row.DeviceID, &row.BotID, &row.ObjectType, &row.ObjectID, &row.Field,
		&row.BaseVersion, &row.LocalVersion, &row.CloudVersion, &row.LocalText, &row.CloudText,
		&row.LocalClearText, &row.CloudClearText,
		&row.LocalSnapshot, &row.CloudSnapshot, &row.SourceSeq, &row.CommandCSeq, &row.CommandClaimedAtNS, &row.Summary,
		&row.Status, &row.ResolutionJSON, &row.CreatedAt, &row.ResolvedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ConflictCard{}, ports.ErrNotFound
	}
	if err != nil {
		return ConflictCard{}, fmt.Errorf("sync/conflict: bot sqlite get card: %w", err)
	}
	return conflictCardFromSQLRow(row)
}

func (s *SQLiteBotConflictStore) FindBySource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string) (ConflictCard, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConflictCard{}, false, err
	}
	if seq <= 0 {
		return ConflictCard{}, false, nil
	}
	var row sqlConflictCardRow
	err = s.db.QueryRowContext(ctx, `
		SELECT id, account_id, device_id, bot_id, object_type, object_id, field,
		       base_version, local_version, cloud_version, local_text, cloud_text,
		       local_clear_text, cloud_clear_text,
		       local_snapshot, cloud_snapshot, source_seq, command_cseq, command_claimed_at_ns, summary,
		       status, resolution_json, created_at, resolved_at
		FROM sync_conflict_cards
		WHERE account_id = ? AND device_id = ? AND source_seq = ? AND object_type = ? AND object_id = ?
		ORDER BY created_at ASC, id ASC
		LIMIT 1
	`, acct, strings.TrimSpace(deviceID), seq, strings.TrimSpace(string(objectType)), strings.TrimSpace(objectID)).Scan(
		&row.ID, &row.AccountID, &row.DeviceID, &row.BotID, &row.ObjectType, &row.ObjectID, &row.Field,
		&row.BaseVersion, &row.LocalVersion, &row.CloudVersion, &row.LocalText, &row.CloudText,
		&row.LocalClearText, &row.CloudClearText,
		&row.LocalSnapshot, &row.CloudSnapshot, &row.SourceSeq, &row.CommandCSeq, &row.CommandClaimedAtNS, &row.Summary,
		&row.Status, &row.ResolutionJSON, &row.CreatedAt, &row.ResolvedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ConflictCard{}, false, nil
	}
	if err != nil {
		return ConflictCard{}, false, fmt.Errorf("sync/conflict: bot sqlite find card by source: %w", err)
	}
	card, err := conflictCardFromSQLRow(row)
	if err != nil {
		return ConflictCard{}, false, err
	}
	return card, true, nil
}

func (s *SQLiteBotConflictStore) ListCards(ctx context.Context, filter CardFilter) ([]ConflictCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	var (
		clauses = []string{"account_id = ?"}
		args    = []any{acct}
	)
	if filter.Status != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, string(filter.Status))
	}
	if filter.ObjectType != "" {
		clauses = append(clauses, "object_type = ?")
		args = append(args, string(filter.ObjectType))
	}
	if filter.ObjectID != "" {
		clauses = append(clauses, "object_id = ?")
		args = append(args, strings.TrimSpace(filter.ObjectID))
	}
	if filter.DeviceID != "" {
		clauses = append(clauses, "device_id = ?")
		args = append(args, strings.TrimSpace(filter.DeviceID))
	}
	query := `
		SELECT id, account_id, device_id, bot_id, object_type, object_id, field,
		       base_version, local_version, cloud_version, local_text, cloud_text,
		       local_clear_text, cloud_clear_text,
		       local_snapshot, cloud_snapshot, source_seq, command_cseq, command_claimed_at_ns, summary,
		       status, resolution_json, created_at, resolved_at
		FROM sync_conflict_cards
		WHERE ` + strings.Join(clauses, " AND ") + `
		ORDER BY created_at ASC, id ASC`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("sync/conflict: bot sqlite list cards: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ConflictCard, 0)
	for rows.Next() {
		var row sqlConflictCardRow
		if err := rows.Scan(
			&row.ID, &row.AccountID, &row.DeviceID, &row.BotID, &row.ObjectType, &row.ObjectID, &row.Field,
			&row.BaseVersion, &row.LocalVersion, &row.CloudVersion, &row.LocalText, &row.CloudText,
			&row.LocalClearText, &row.CloudClearText,
			&row.LocalSnapshot, &row.CloudSnapshot, &row.SourceSeq, &row.CommandCSeq, &row.CommandClaimedAtNS, &row.Summary,
			&row.Status, &row.ResolutionJSON, &row.CreatedAt, &row.ResolvedAt,
		); err != nil {
			return nil, fmt.Errorf("sync/conflict: bot sqlite scan card: %w", err)
		}
		card, cErr := conflictCardFromSQLRow(row)
		if cErr != nil {
			return nil, cErr
		}
		out = append(out, card)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SQLiteBotConflictStore) PutCard(ctx context.Context, card ConflictCard) error {
	_, _, err := s.PutCardIfAbsent(ctx, card)
	return err
}

func (s *SQLiteBotConflictStore) PutCardIfAbsent(ctx context.Context, card ConflictCard) (ConflictCard, bool, error) {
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
	s.writeMu.Lock()
	execRes, execErr := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO sync_conflict_cards (
			id, account_id, device_id, bot_id, object_type, object_id, field,
			base_version, local_version, cloud_version, local_text, cloud_text,
			local_clear_text, cloud_clear_text,
			local_snapshot, cloud_snapshot, source_seq, command_cseq, command_claimed_at_ns, summary,
			status, resolution_json, created_at, resolved_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		row.ID, row.AccountID, row.DeviceID, row.BotID, row.ObjectType, row.ObjectID, row.Field,
		row.BaseVersion, row.LocalVersion, row.CloudVersion, row.LocalText, row.CloudText,
		row.LocalClearText, row.CloudClearText,
		row.LocalSnapshot, row.CloudSnapshot, row.SourceSeq, row.CommandCSeq, row.CommandClaimedAtNS, row.Summary,
		row.Status, row.ResolutionJSON, row.CreatedAt, row.ResolvedAt,
	)
	s.writeMu.Unlock()
	if execErr != nil {
		return ConflictCard{}, false, fmt.Errorf("sync/conflict: bot sqlite put card: %w", execErr)
	}
	if n, _ := execRes.RowsAffected(); n > 0 {
		return cloneConflictCard(card), true, nil
	}
	if card.SourceSeq > 0 {
		if existing, found, fErr := s.FindBySource(ctx, card.DeviceID, card.SourceSeq, card.ObjectType, card.ObjectID); fErr == nil && found {
			return existing, false, nil
		}
	}
	existing, gErr := s.GetCard(ctx, card.ID)
	if gErr != nil {
		return ConflictCard{}, false, gErr
	}
	return existing, false, nil
}

func (s *SQLiteBotConflictStore) UpdateCardCommandCSeq(ctx context.Context, cardID string, cseq int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	var claimedAtNS int64
	if cseq == commandCSeqInFlight {
		claimedAtNS = s.clock.Now().UTC().UnixNano()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.ExecContext(ctx, `
		UPDATE sync_conflict_cards SET command_cseq = ?, command_claimed_at_ns = ? WHERE account_id = ? AND id = ?
	`, cseq, claimedAtNS, acct, strings.TrimSpace(cardID))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func (s *SQLiteBotConflictStore) ClaimCardEnqueue(ctx context.Context, cardID string, now, staleBefore time.Time) (bool, error) {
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
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.ExecContext(ctx, `
		UPDATE sync_conflict_cards
		SET command_cseq = ?, command_claimed_at_ns = ?
		WHERE account_id = ? AND id = ? AND status = ?
		  AND (command_cseq = 0 OR (command_cseq = ? AND command_claimed_at_ns <= ?))
	`, commandCSeqInFlight, now.UnixNano(), acct, strings.TrimSpace(cardID), string(CardStatusOpen), commandCSeqInFlight, staleBefore.UnixNano())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *SQLiteBotConflictStore) ReleaseCardEnqueue(ctx context.Context, cardID string, claimedAt time.Time) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if claimedAt.IsZero() {
		_, err = s.db.ExecContext(ctx, `
			UPDATE sync_conflict_cards
			SET command_cseq = 0, command_claimed_at_ns = 0
			WHERE account_id = ? AND id = ? AND command_cseq = ?
		`, acct, strings.TrimSpace(cardID), commandCSeqInFlight)
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE sync_conflict_cards
		SET command_cseq = 0, command_claimed_at_ns = 0
		WHERE account_id = ? AND id = ? AND command_cseq = ?
		  AND (command_claimed_at_ns = ? OR command_claimed_at_ns = 0)
	`, acct, strings.TrimSpace(cardID), commandCSeqInFlight, claimedAt.UTC().UnixNano())
	return err
}

func (s *SQLiteBotConflictStore) ResolveCardIfOpen(ctx context.Context, cardID string, res Resolution) (ConflictCard, error) {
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
		return ConflictCard{}, fmt.Errorf("sync/conflict: marshal bot resolution: %w", err)
	}

	s.writeMu.Lock()
	execRes, execErr := s.db.ExecContext(ctx, `
		UPDATE sync_conflict_cards
		SET status = ?, resolution_json = ?, resolved_at = ?
		WHERE account_id = ? AND id = ? AND status = ?
	`, string(CardStatusResolved), string(resJSON), resolvedAt.Format(time.RFC3339Nano), acct, cardID, string(CardStatusOpen))
	s.writeMu.Unlock()
	if execErr != nil {
		return ConflictCard{}, execErr
	}
	if n, _ := execRes.RowsAffected(); n == 0 {
		if _, gErr := s.GetCard(ctx, cardID); errors.Is(gErr, ports.ErrNotFound) {
			return ConflictCard{}, ports.ErrNotFound
		}
		return ConflictCard{}, ErrAlreadyResolved
	}
	return s.GetCard(ctx, cardID)
}

func (s *SQLiteBotConflictStore) UpdateResolutionProgress(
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
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	card, err := s.GetCard(ctx, cardID)
	if err != nil {
		return ConflictCard{}, err
	}
	if card.Resolution == nil {
		return ConflictCard{}, fmt.Errorf("%w: conflict card has no resolution", ports.ErrConflict)
	}
	mergeResolutionProgress(card.Resolution, commandCSeqs, skippedDevices, eventPublished)
	resJSON, err := json.Marshal(card.Resolution)
	if err != nil {
		return ConflictCard{}, err
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE sync_conflict_cards SET resolution_json = ? WHERE account_id = ? AND id = ?
	`, string(resJSON), acct, strings.TrimSpace(cardID)); err != nil {
		return ConflictCard{}, err
	}
	return card, nil
}

func (s *SQLiteBotConflictStore) RecordAppliedSource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string, appliedVersion int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if seq <= 0 {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO sync_applied_events (
			account_id, device_id, source_seq, object_type, object_id, applied_version, applied_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)
	`, acct, strings.TrimSpace(deviceID), seq, strings.TrimSpace(string(objectType)), strings.TrimSpace(objectID), appliedVersion, s.clock.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *SQLiteBotConflictStore) FindAppliedSource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string) (int64, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, false, err
	}
	if seq <= 0 {
		return 0, false, nil
	}
	var ver int64
	err = s.db.QueryRowContext(ctx, `
		SELECT applied_version
		FROM sync_applied_events
		WHERE account_id = ? AND device_id = ? AND source_seq = ? AND object_type = ? AND object_id = ?
	`, acct, strings.TrimSpace(deviceID), seq, strings.TrimSpace(string(objectType)), strings.TrimSpace(objectID)).Scan(&ver)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return ver, true, nil
}

// SQLiteBotConfigStore binds hugod's bot config storage directly to
// botapp.App's SQLite `bots` repository (`a.Repos.Bots`) and durable
// `sync_config_objects` table on `a.Store.DB()` so resolved configs converge
// durably across local API reads, agent runs, and daemon restarts.
type SQLiteBotConfigStore struct {
	botsRepo   ports.BotRepo[botapp.BotRecord]
	db         *sql.DB
	tx         ports.Tx
	clock      ports.Clock
	memOther   *MemoryConfigStore
	mu         sync.Mutex
	schemaInit bool
}

func (s *SQLiteBotConfigStore) ensureGenericTable(ctx context.Context) error {
	if s.db == nil || s.schemaInit {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS sync_config_objects (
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
		)`)
	if err != nil {
		return fmt.Errorf("sync/conflict: ensure bot config table: %w", err)
	}
	if err := ensureSQLiteTableColumns(ctx, s.db, "sync_config_objects", additiveSchemaColumns()); err != nil {
		return err
	}
	s.schemaInit = true
	return nil
}

var (
	_ ConfigStore           = (*SQLiteBotConfigStore)(nil)
	_ ConvergingConfigStore = (*SQLiteBotConfigStore)(nil)
)

// NewSQLiteBotConfigStore constructs a hugod-backed ConfigStore wired to
// botsRepo and optionally sqlDB (for non-bot config objects).
func NewSQLiteBotConfigStore(
	botsRepo ports.BotRepo[botapp.BotRecord],
	sqlDB *sql.DB,
	tx ports.Tx,
	clock ports.Clock,
) *SQLiteBotConfigStore {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &SQLiteBotConfigStore{
		botsRepo: botsRepo,
		db:       sqlDB,
		tx:       tx,
		clock:    clock,
		memOther: NewMemoryConfigStore(),
	}
}

func (s *SQLiteBotConfigStore) getGenericLocked(ctx context.Context, acct string, objectType ObjectType, id string) (ConfigObject, error) {
	if err := s.ensureGenericTable(ctx); err != nil {
		return ConfigObject{}, err
	}
	var row sqlConfigObjectRow
	qErr := s.db.QueryRowContext(ctx, `
		SELECT account_id, object_type, id, field, version, text, clear_text, snapshot, updated_by, updated_at
		FROM sync_config_objects
		WHERE account_id = ? AND object_type = ? AND id = ?
	`, acct, string(objectType), id).Scan(
		&row.AccountID, &row.ObjectType, &row.ID, &row.Field, &row.Version,
		&row.Text, &row.ClearText, &row.Snapshot, &row.UpdatedBy, &row.UpdatedAt,
	)
	if errors.Is(qErr, sql.ErrNoRows) {
		return ConfigObject{}, ports.ErrNotFound
	}
	if qErr != nil {
		return ConfigObject{}, fmt.Errorf("sync/conflict: bot sqlite get config: %w", qErr)
	}
	return configObjectFromSQLRow(row), nil
}

func (s *SQLiteBotConfigStore) GetConfig(ctx context.Context, objectType ObjectType, id string) (ConfigObject, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConfigObject{}, err
	}
	id = strings.TrimSpace(id)
	objectType = ObjectType(strings.TrimSpace(string(objectType)))
	if id == "" || objectType == "" {
		return ConfigObject{}, ports.ErrNotFound
	}
	if objectType == ObjectTypeBot && s.botsRepo != nil {
		rec, gErr := s.botsRepo.Get(ctx, id)
		if gErr != nil {
			return ConfigObject{}, gErr
		}
		return botRecordToConfigObject(rec), nil
	}
	if s.db == nil {
		return s.memOther.GetConfig(ctx, objectType, id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getGenericLocked(ctx, acct, objectType, id)
}

func (s *SQLiteBotConfigStore) PutConfigIfVersion(ctx context.Context, obj ConfigObject, baseVersion int64) error {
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

	s.mu.Lock()
	defer s.mu.Unlock()

	if obj.ObjectType == ObjectTypeBot && s.botsRepo != nil {
		run := func(txCtx context.Context) error {
			existing, gErr := s.botsRepo.Get(txCtx, obj.ID)
			if baseVersion == 0 {
				if gErr == nil {
					return ports.ErrConflict
				}
				if !errors.Is(gErr, ports.ErrNotFound) {
					return gErr
				}
				now := obj.UpdatedAt.UTC()
				if now.IsZero() {
					now = s.clock.Now().UTC()
				}
				rec := botapp.BotRecord{
					ID:           obj.ID,
					AccountID:    acct,
					Name:         obj.ID,
					Instructions: obj.Text,
					ModelsJSON:   "{}",
					Placement:    "host",
					ApprovalMode: "balanced",
					MemoryOn:     true,
					Version:      max(obj.Version, 1),
					CreatedAt:    now,
				}
				applyBotRecordConfig(&rec, obj, false)
				return s.botsRepo.Put(txCtx, rec)
			}
			if gErr != nil {
				return gErr
			}
			if existing.Version != baseVersion {
				return ports.ErrConflict
			}
			applyBotRecordConfig(&existing, obj, true)
			if obj.Version > baseVersion {
				existing.Version = obj.Version
			} else {
				existing.Version = baseVersion + 1
			}
			return s.botsRepo.Put(txCtx, existing)
		}
		if s.tx != nil {
			return s.tx.InTx(ctx, run)
		}
		return run(ctx)
	}

	if s.db == nil {
		return s.memOther.PutConfigIfVersion(ctx, obj, baseVersion)
	}
	if err := s.ensureGenericTable(ctx); err != nil {
		return err
	}

	now := obj.UpdatedAt.UTC()
	if now.IsZero() {
		now = s.clock.Now().UTC()
	}
	if baseVersion == 0 {
		ver := max(obj.Version, 1)
		textVal, clearText := resolveGenericConfigText("", false, false, obj)
		res, execErr := s.db.ExecContext(ctx, `
			INSERT OR IGNORE INTO sync_config_objects (
				account_id, object_type, id, field, version, text, clear_text, snapshot, updated_by, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, acct, string(obj.ObjectType), obj.ID, obj.Field, ver, textVal, boolToInt(clearText), string(obj.Snapshot), obj.UpdatedBy, now.Format(time.RFC3339Nano))
		if execErr != nil {
			return execErr
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ports.ErrConflict
		}
		return nil
	}

	cur, gErr := s.getGenericLocked(ctx, acct, obj.ObjectType, obj.ID)
	if gErr != nil {
		return gErr
	}
	if cur.Version != baseVersion {
		return ports.ErrConflict
	}
	nextVersion := obj.Version
	if nextVersion <= baseVersion {
		nextVersion = baseVersion + 1
	}
	textVal, clearText := resolveGenericConfigText(cur.Text, cur.ClearText, true, obj)
	res, execErr := s.db.ExecContext(ctx, `
		UPDATE sync_config_objects
		SET field = ?, version = ?, text = ?, clear_text = ?, snapshot = ?, updated_by = ?, updated_at = ?
		WHERE account_id = ? AND object_type = ? AND id = ? AND version = ?
	`, firstNonEmpty(obj.Field, cur.Field), nextVersion, textVal, boolToInt(clearText), string(obj.Snapshot), obj.UpdatedBy, now.Format(time.RFC3339Nano),
		acct, string(obj.ObjectType), obj.ID, baseVersion)
	if execErr != nil {
		return execErr
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrConflict
	}
	return nil
}

// ApplyResolvedConfig durably converges hugod's SQLite `bots` row (or
// `sync_config_objects` row) onto a higher cloud-resolved version.
func (s *SQLiteBotConfigStore) ApplyResolvedConfig(ctx context.Context, obj ConfigObject) (bool, error) {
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

	s.mu.Lock()
	defer s.mu.Unlock()

	if obj.ObjectType == ObjectTypeBot && s.botsRepo != nil {
		var applied bool
		run := func(txCtx context.Context) error {
			existing, gErr := s.botsRepo.Get(txCtx, obj.ID)
			if errors.Is(gErr, ports.ErrNotFound) {
				now := obj.UpdatedAt.UTC()
				if now.IsZero() {
					now = s.clock.Now().UTC()
				}
				rec := botapp.BotRecord{
					ID:           obj.ID,
					AccountID:    acct,
					Name:         obj.ID,
					Instructions: obj.Text,
					ModelsJSON:   "{}",
					Placement:    "host",
					ApprovalMode: "balanced",
					MemoryOn:     true,
					Version:      obj.Version,
					CreatedAt:    now,
				}
				applyBotRecordConfig(&rec, obj, false)
				if err := s.botsRepo.Put(txCtx, rec); err != nil {
					return err
				}
				applied = true
				return nil
			}
			if gErr != nil {
				return gErr
			}
			if existing.Version >= obj.Version {
				return nil
			}
			applyBotRecordConfig(&existing, obj, true)
			existing.Version = obj.Version
			if err := s.botsRepo.Put(txCtx, existing); err != nil {
				return err
			}
			applied = true
			return nil
		}
		if s.tx != nil {
			if err := s.tx.InTx(ctx, run); err != nil {
				return false, err
			}
			return applied, nil
		}
		if err := run(ctx); err != nil {
			return false, err
		}
		return applied, nil
	}

	if s.db == nil {
		return s.memOther.ApplyResolvedConfig(ctx, obj)
	}
	if err := s.ensureGenericTable(ctx); err != nil {
		return false, err
	}

	cur, gErr := s.getGenericLocked(ctx, acct, obj.ObjectType, obj.ID)
	now := obj.UpdatedAt.UTC()
	if now.IsZero() {
		now = s.clock.Now().UTC()
	}
	if errors.Is(gErr, ports.ErrNotFound) {
		textVal, clearText := resolveGenericConfigText("", false, false, obj)
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO sync_config_objects (
				account_id, object_type, id, field, version, text, clear_text, snapshot, updated_by, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, acct, string(obj.ObjectType), obj.ID, obj.Field, obj.Version, textVal, boolToInt(clearText), string(obj.Snapshot), obj.UpdatedBy, now.Format(time.RFC3339Nano))
		if err != nil {
			return false, err
		}
		return true, nil
	}
	if gErr != nil {
		return false, gErr
	}
	if cur.Version >= obj.Version {
		return false, nil
	}
	textVal, clearText := resolveGenericConfigText(cur.Text, cur.ClearText, true, obj)
	_, err = s.db.ExecContext(ctx, `
		UPDATE sync_config_objects
		SET field = ?, version = ?, text = ?, clear_text = ?, snapshot = ?, updated_by = ?, updated_at = ?
		WHERE account_id = ? AND object_type = ? AND id = ? AND version < ?
	`, firstNonEmpty(obj.Field, cur.Field), obj.Version, textVal, boolToInt(clearText), string(obj.Snapshot), obj.UpdatedBy, now.Format(time.RFC3339Nano),
		acct, string(obj.ObjectType), obj.ID, obj.Version)
	if err != nil {
		return false, err
	}
	return true, nil
}

func botRecordToConfigObject(rec botapp.BotRecord) ConfigObject {
	snap, _ := json.Marshal(map[string]any{
		"name":          rec.Name,
		"instructions":  rec.Instructions,
		"placement":     rec.Placement,
		"approval_mode": rec.ApprovalMode,
		"memory_on":     rec.MemoryOn,
	})
	return ConfigObject{
		AccountID:  rec.AccountID,
		ObjectType: ObjectTypeBot,
		ID:         rec.ID,
		Field:      "instructions",
		Version:    rec.Version,
		Text:       rec.Instructions,
		Snapshot:   snap,
		UpdatedAt:  rec.CreatedAt,
	}
}

func applyBotRecordConfig(rec *botapp.BotRecord, obj ConfigObject, preserveExistingInstructions bool) {
	if rec == nil {
		return
	}
	fields, hasSnap := parseBotSnapshotPatch(obj.Snapshot)
	switch {
	case obj.Text != "":
		rec.Instructions = obj.Text
	case obj.ClearText:
		rec.Instructions = ""
	case hasSnap && fields.Instructions != nil:
		rec.Instructions = *fields.Instructions
	case !preserveExistingInstructions:
		rec.Instructions = obj.Text
	}
	if !hasSnap {
		return
	}
	if fields.Name != nil && strings.TrimSpace(*fields.Name) != "" {
		rec.Name = strings.TrimSpace(*fields.Name)
	}
	if fields.Placement != nil && strings.TrimSpace(*fields.Placement) != "" {
		rec.Placement = strings.TrimSpace(*fields.Placement)
	}
	if fields.ApprovalMode != nil && strings.TrimSpace(*fields.ApprovalMode) != "" {
		rec.ApprovalMode = strings.TrimSpace(*fields.ApprovalMode)
	}
	if fields.MemoryOn != nil {
		rec.MemoryOn = *fields.MemoryOn
	}
}

// --- Bot-side command appliers for device convergence ---

// BotApplierConfig configures the bot-side `config_conflict` and `config.apply`
// command appliers registered on hugod's ports.Appliers registry.
type BotApplierConfig struct {
	Configs   ConfigStore
	Conflicts ConflictStore
	Bus       ports.Bus
	Clock     ports.Clock
	Logger    *slog.Logger
}

// RegisterBotAppliers registers the `config_conflict` and `config.apply`
// appliers on appliers so a bot device surfaces incoming conflict cards without
// clobbering local edits and converges onto cloud-resolved versions when the
// person resolves a conflict.
func RegisterBotAppliers(appliers ports.Appliers, cfg BotApplierConfig) error {
	if appliers == nil {
		return fmt.Errorf("%w: appliers registry is required", ports.ErrInvalidInput)
	}
	if cfg.Configs == nil {
		cfg.Configs = NewMemoryConfigStore()
	}
	if cfg.Conflicts == nil {
		cfg.Conflicts = NewMemoryConflictStore()
	}
	if cfg.Clock == nil {
		cfg.Clock = ports.RealClock{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	h := &botConflictApplier{
		configs:   cfg.Configs,
		conflicts: cfg.Conflicts,
		bus:       cfg.Bus,
		clock:     cfg.Clock,
		logger:    cfg.Logger,
	}

	if err := appliers.Register(CommandTypeConfigConflict, h.applyConflictCard); err != nil {
		return fmt.Errorf("sync/conflict: register %s applier: %w", CommandTypeConfigConflict, err)
	}
	if err := appliers.Register(CommandTypeConfigApply, h.applyResolvedConfig); err != nil {
		return fmt.Errorf("sync/conflict: register %s applier: %w", CommandTypeConfigApply, err)
	}
	return nil
}

type botConflictApplier struct {
	configs   ConfigStore
	conflicts ConflictStore
	bus       ports.Bus
	clock     ports.Clock
	logger    *slog.Logger
}

func (a *botConflictApplier) applyConflictCard(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct := strings.TrimSpace(cmd.AccountID)
	if acct == "" {
		if ctxAcct, err := ports.RequireAccount(ctx); err == nil {
			acct = ctxAcct
		}
	}
	if acct == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing account_id"}, nil
	}
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok && ctxAcct != "" && ctxAcct != acct {
		return ports.CommandResult{Rejected: true, Reason: "account_id mismatch"}, nil
	}
	acctCtx := ports.WithAccount(ctx, acct)

	var payload ConflictCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid config_conflict payload"}, nil
	}
	payload.CardID = strings.TrimSpace(payload.CardID)
	payload.ObjectID = strings.TrimSpace(payload.ObjectID)
	payload.ObjectType = ObjectType(strings.TrimSpace(string(payload.ObjectType)))
	if payload.CardID == "" || payload.ObjectID == "" || payload.ObjectType == "" {
		return ports.CommandResult{Rejected: true, Reason: "config_conflict missing card_id, object_type, or object_id"}, nil
	}

	botID := ""
	if payload.ObjectType == ObjectTypeBot {
		botID = payload.ObjectID
	}
	createdAt := payload.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = a.clock.Now().UTC()
	}

	// Guard against late or replayed config_conflict commands overwriting an
	// already-resolved card or emitting a stale config.conflict bus event.
	if existing, gErr := a.conflicts.GetCard(acctCtx, payload.CardID); gErr == nil && existing.Status != CardStatusOpen {
		ackData, _ := json.Marshal(map[string]any{
			"card_id":          existing.ID,
			"cloud_version":    existing.CloudVersion,
			"already_resolved": true,
		})
		return ports.CommandResult{Data: ackData}, nil
	}

	card := ConflictCard{
		ID:             payload.CardID,
		AccountID:      acct,
		DeviceID:       strings.TrimSpace(cmd.DeviceID),
		BotID:          botID,
		ObjectType:     payload.ObjectType,
		ObjectID:       payload.ObjectID,
		Field:          strings.TrimSpace(payload.Field),
		BaseVersion:    payload.BaseVersion,
		LocalVersion:   payload.LocalVersion,
		CloudVersion:   payload.CloudVersion,
		LocalText:      payload.LocalText,
		CloudText:      payload.CloudText,
		LocalClearText: payload.LocalClearText,
		CloudClearText: payload.CloudClearText,
		LocalSnapshot:  cloneRawMessage(payload.LocalSnapshot),
		CloudSnapshot:  cloneRawMessage(payload.CloudSnapshot),
		CommandCSeq:    cmd.CSeq,
		Summary:        payload.Summary,
		Status:         CardStatusOpen,
		CreatedAt:      createdAt,
	}
	if err := a.conflicts.PutCard(acctCtx, card); err != nil {
		return ports.CommandResult{}, err
	}

	if a.bus != nil {
		baseVer := card.BaseVersion
		if env, err := buildEventEnvelope(acct, card.DeviceID, botID, "", createdAt, gen.ConfigConflictEvent{
			ObjectType:    string(card.ObjectType),
			ID:            card.ObjectID,
			LocalVersion:  card.LocalVersion,
			RemoteVersion: card.CloudVersion,
			BaseVersion:   &baseVer,
			Summary:       card.Summary,
		}); err == nil {
			_ = publishEnvelope(acctCtx, a.bus, env)
		}
	}

	logConflictEvent(acctCtx, a.logger, slog.LevelInfo, acct, botID, "", "bot_conflict_card_received",
		slog.String("object_type", string(card.ObjectType)),
		slog.Int64("base_version", card.BaseVersion),
		slog.Int64("cloud_version", card.CloudVersion),
	)

	ackData, _ := json.Marshal(map[string]any{
		"card_id":       card.ID,
		"cloud_version": card.CloudVersion,
	})
	return ports.CommandResult{Data: ackData}, nil
}

func (a *botConflictApplier) applyResolvedConfig(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct := strings.TrimSpace(cmd.AccountID)
	if acct == "" {
		if ctxAcct, err := ports.RequireAccount(ctx); err == nil {
			acct = ctxAcct
		}
	}
	if acct == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing account_id"}, nil
	}
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok && ctxAcct != "" && ctxAcct != acct {
		return ports.CommandResult{Rejected: true, Reason: "account_id mismatch"}, nil
	}
	acctCtx := ports.WithAccount(ctx, acct)

	var payload ConfigApplyCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid config.apply payload"}, nil
	}
	payload.ObjectID = strings.TrimSpace(payload.ObjectID)
	payload.ObjectType = ObjectType(strings.TrimSpace(string(payload.ObjectType)))
	if payload.ObjectID == "" || payload.ObjectType == "" || payload.Version <= 0 {
		return ports.CommandResult{Rejected: true, Reason: "config.apply missing object_type, object_id, or positive version"}, nil
	}

	resolvedAt := payload.ResolvedAt.UTC()
	if resolvedAt.IsZero() {
		resolvedAt = a.clock.Now().UTC()
	}

	obj := ConfigObject{
		AccountID:  acct,
		ObjectType: payload.ObjectType,
		ID:         payload.ObjectID,
		Field:      strings.TrimSpace(payload.Field),
		Version:    payload.Version,
		Text:       payload.Text,
		ClearText:  payload.ClearText,
		Snapshot:   cloneRawMessage(payload.Snapshot),
		UpdatedBy:  strings.TrimSpace(payload.ResolvedBy),
		UpdatedAt:  resolvedAt,
	}

	applied := false
	if conv, ok := a.configs.(ConvergingConfigStore); ok {
		var err error
		applied, err = conv.ApplyResolvedConfig(acctCtx, obj)
		if err != nil {
			return ports.CommandResult{}, err
		}
	} else {
		cur, gErr := a.configs.GetConfig(acctCtx, obj.ObjectType, obj.ID)
		switch {
		case errors.Is(gErr, ports.ErrNotFound):
			if err := a.configs.PutConfigIfVersion(acctCtx, obj, 0); err != nil {
				return ports.CommandResult{}, err
			}
			applied = true
		case gErr != nil:
			return ports.CommandResult{}, gErr
		case cur.Version < obj.Version:
			if err := a.configs.PutConfigIfVersion(acctCtx, obj, cur.Version); err != nil {
				return ports.CommandResult{}, err
			}
			applied = true
		}
	}

	// Mark any local conflict card resolved if present.
	if cardID := strings.TrimSpace(payload.CardID); cardID != "" {
		_, _ = a.conflicts.ResolveCardIfOpen(acctCtx, cardID, Resolution{
			Choice:           payload.Choice,
			ResolvedVersion:  payload.Version,
			ResolvedText:     payload.Text,
			ClearText:        payload.ClearText,
			ResolvedSnapshot: cloneRawMessage(payload.Snapshot),
			ResolvedBy:       payload.ResolvedBy,
			ResolvedAt:       resolvedAt,
		})
	}

	botID := ""
	if obj.ObjectType == ObjectTypeBot {
		botID = obj.ID
	}
	outcome := "bot_config_converged"
	if !applied {
		outcome = "bot_config_stale_skip"
	}
	logConflictEvent(acctCtx, a.logger, slog.LevelInfo, acct, botID, "", outcome,
		slog.String("object_type", string(obj.ObjectType)),
		slog.Int64("config_version", obj.Version),
	)

	ackData, _ := json.Marshal(map[string]any{
		"object_type": obj.ObjectType,
		"object_id":   obj.ID,
		"version":     obj.Version,
		"applied":     applied,
	})
	return ports.CommandResult{Data: ackData}, nil
}

// --- Lazy unified cloud store adapter (zero eager DB I/O at WireCloud) ---

type lazyCloudStore struct {
	dbLookup func() *gorm.DB
	clock    ports.Clock

	mu         sync.Mutex
	sqlDB      *gorm.DB
	sqlStore   *SQLStore
	memConfigs *MemoryConfigStore
	memCards   *MemoryConflictStore
	memIdem    *MemoryIdempotencyStore
}

func newLazyCloudStore(dbLookup func() *gorm.DB, clock ports.Clock) *lazyCloudStore {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &lazyCloudStore{
		dbLookup:   dbLookup,
		clock:      clock,
		memConfigs: NewMemoryConfigStore(),
		memCards:   NewMemoryConflictStore(),
		memIdem:    NewMemoryIdempotencyStore(clock),
	}
}

func (l *lazyCloudStore) sql() *SQLStore {
	if l == nil || l.dbLookup == nil {
		return nil
	}
	db := l.dbLookup()
	if db == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sqlStore != nil && l.sqlDB == db {
		return l.sqlStore
	}
	s, err := NewSQLStore(db, l.clock)
	if err != nil {
		return nil
	}
	l.sqlDB = db
	l.sqlStore = s
	return s
}

func (l *lazyCloudStore) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if s := l.sql(); s != nil {
		return s.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (l *lazyCloudStore) GetConfig(ctx context.Context, objectType ObjectType, id string) (ConfigObject, error) {
	if s := l.sql(); s != nil {
		return s.GetConfig(ctx, objectType, id)
	}
	return l.memConfigs.GetConfig(ctx, objectType, id)
}

func (l *lazyCloudStore) PutConfigIfVersion(ctx context.Context, obj ConfigObject, baseVersion int64) error {
	if s := l.sql(); s != nil {
		return s.PutConfigIfVersion(ctx, obj, baseVersion)
	}
	return l.memConfigs.PutConfigIfVersion(ctx, obj, baseVersion)
}

func (l *lazyCloudStore) GetCard(ctx context.Context, cardID string) (ConflictCard, error) {
	if s := l.sql(); s != nil {
		return s.GetCard(ctx, cardID)
	}
	return l.memCards.GetCard(ctx, cardID)
}

func (l *lazyCloudStore) FindBySource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string) (ConflictCard, bool, error) {
	if s := l.sql(); s != nil {
		return s.FindBySource(ctx, deviceID, seq, objectType, objectID)
	}
	return l.memCards.FindBySource(ctx, deviceID, seq, objectType, objectID)
}

func (l *lazyCloudStore) ListCards(ctx context.Context, filter CardFilter) ([]ConflictCard, error) {
	if s := l.sql(); s != nil {
		return s.ListCards(ctx, filter)
	}
	return l.memCards.ListCards(ctx, filter)
}

func (l *lazyCloudStore) PutCard(ctx context.Context, card ConflictCard) error {
	if s := l.sql(); s != nil {
		return s.PutCard(ctx, card)
	}
	return l.memCards.PutCard(ctx, card)
}

func (l *lazyCloudStore) PutCardIfAbsent(ctx context.Context, card ConflictCard) (ConflictCard, bool, error) {
	if s := l.sql(); s != nil {
		return s.PutCardIfAbsent(ctx, card)
	}
	return l.memCards.PutCardIfAbsent(ctx, card)
}

func (l *lazyCloudStore) UpdateCardCommandCSeq(ctx context.Context, cardID string, cseq int64) error {
	if s := l.sql(); s != nil {
		return s.UpdateCardCommandCSeq(ctx, cardID, cseq)
	}
	return l.memCards.UpdateCardCommandCSeq(ctx, cardID, cseq)
}

func (l *lazyCloudStore) ClaimCardEnqueue(ctx context.Context, cardID string, now, staleBefore time.Time) (bool, error) {
	if s := l.sql(); s != nil {
		return s.ClaimCardEnqueue(ctx, cardID, now, staleBefore)
	}
	return l.memCards.ClaimCardEnqueue(ctx, cardID, now, staleBefore)
}

func (l *lazyCloudStore) ReleaseCardEnqueue(ctx context.Context, cardID string, claimedAt time.Time) error {
	if s := l.sql(); s != nil {
		return s.ReleaseCardEnqueue(ctx, cardID, claimedAt)
	}
	return l.memCards.ReleaseCardEnqueue(ctx, cardID, claimedAt)
}

func (l *lazyCloudStore) ResolveCardIfOpen(ctx context.Context, cardID string, res Resolution) (ConflictCard, error) {
	if s := l.sql(); s != nil {
		return s.ResolveCardIfOpen(ctx, cardID, res)
	}
	return l.memCards.ResolveCardIfOpen(ctx, cardID, res)
}

func (l *lazyCloudStore) UpdateResolutionProgress(
	ctx context.Context,
	cardID string,
	commandCSeqs map[string]int64,
	skippedDevices []string,
	eventPublished bool,
) (ConflictCard, error) {
	if s := l.sql(); s != nil {
		return s.UpdateResolutionProgress(ctx, cardID, commandCSeqs, skippedDevices, eventPublished)
	}
	return l.memCards.UpdateResolutionProgress(ctx, cardID, commandCSeqs, skippedDevices, eventPublished)
}

func (l *lazyCloudStore) RecordAppliedSource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string, appliedVersion int64) error {
	if s := l.sql(); s != nil {
		return s.RecordAppliedSource(ctx, deviceID, seq, objectType, objectID, appliedVersion)
	}
	return l.memCards.RecordAppliedSource(ctx, deviceID, seq, objectType, objectID, appliedVersion)
}

func (l *lazyCloudStore) FindAppliedSource(ctx context.Context, deviceID string, seq int64, objectType ObjectType, objectID string) (int64, bool, error) {
	if s := l.sql(); s != nil {
		return s.FindAppliedSource(ctx, deviceID, seq, objectType, objectID)
	}
	return l.memCards.FindAppliedSource(ctx, deviceID, seq, objectType, objectID)
}

func (l *lazyCloudStore) Get(ctx context.Context, key string) (ResolveIdempotencyRecord, bool, error) {
	if s := l.sql(); s != nil {
		return s.Get(ctx, key)
	}
	return l.memIdem.Get(ctx, key)
}

func (l *lazyCloudStore) Put(ctx context.Context, rec ResolveIdempotencyRecord) error {
	if s := l.sql(); s != nil {
		return s.Put(ctx, rec)
	}
	return l.memIdem.Put(ctx, rec)
}

// --- Composition root wiring (hugo-cloud and hugod) ---

// ResolverFromApp returns the *Resolver wired onto hugo-cloud's App, or nil.
func ResolverFromApp(a *cloudapp.App) *Resolver {
	if a == nil || a.Repos == nil {
		return nil
	}
	raw, ok := a.Repos.Lookup(RepoNameResolver)
	if !ok {
		return nil
	}
	res, _ := raw.(*Resolver)
	return res
}

// WireCloud wires SYNC-CONFLICT's Detector and Resolver into hugo-cloud's
// composition root (called from cmd/hugo-cloud/wire.go after
// synccommands.WireCloud).
//
// It binds ConfigStore, ConflictStore, IdempotencyStore, and Tx onto one shared
// SQLStore over the app's *gorm.DB (resolved lazily with zero eager DB I/O at
// startup) so RoleHub and RoleAPI share persistent conflict/idempotency state
// and execute config CAS + conflict resolution inside one unified transaction
// without PostgreSQL split-commits or SQLite single-connection deadlocks.
// On RoleHub, it unconditionally registers Detector.RunBusSubscriber so late
// a.Bus wiring is honored at runtime.
func WireCloud(a *cloudapp.App) {
	if a == nil {
		return
	}

	lookupDB := func() *gorm.DB {
		if a.Repos == nil {
			return nil
		}
		if rawBots, ok := a.Repos.Lookup("bots.store"); ok {
			if bs, ok := rawBots.(*bots.Store); ok && bs != nil && bs.DB() != nil {
				return bs.DB()
			}
		}
		if rawCore, ok := a.Repos.Lookup("core.store"); ok {
			if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
				return cs.DB()
			}
		}
		return nil
	}

	cloudStore := newLazyCloudStore(lookupDB, a.Clock)

	var tp trace.TracerProvider
	if a.Telemetry != nil {
		tp = a.Telemetry.TracerProvider
	}

	commandsLookup := func() ports.Commands {
		if a.Commands != nil {
			return a.Commands
		}
		if q := synccommands.QueueFromApp(a); q != nil {
			return q
		}
		return nil
	}
	devicesLookup := func() DeviceLister {
		if a.Repos != nil {
			if rawDev, ok := a.Repos.Lookup("devices.store"); ok {
				if ds, ok := rawDev.(*devices.Store); ok && ds != nil && ds.Devices != nil {
					return NewDeviceRepoLister(ds.Devices)
				}
			}
		}
		if s := cloudStore.sql(); s != nil {
			return s
		}
		return nil
	}
	busLookup := func() ports.Bus { return a.Bus }

	detector, err := NewDetector(DetectorConfig{
		Configs:        cloudStore,
		Conflicts:      cloudStore,
		CommandsLookup: commandsLookup,
		Tx:             cloudStore,
		BusLookup:      busLookup,
		Clock:          a.Clock,
		Logger:         a.Logger,
		TracerProvider: tp,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error("sync/conflict: wire detector failed", slog.String("error", err.Error()))
		}
		return
	}

	resolver, err := NewResolver(ResolverConfig{
		Configs:        cloudStore,
		Conflicts:      cloudStore,
		CommandsLookup: commandsLookup,
		DevicesLookup:  devicesLookup,
		Idempotency:    cloudStore,
		Tx:             cloudStore,
		BusLookup:      busLookup,
		Clock:          a.Clock,
		Logger:         a.Logger,
		TracerProvider: tp,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error("sync/conflict: wire resolver failed", slog.String("error", err.Error()))
		}
		return
	}

	if a.Repos != nil {
		a.Repos.Register(RepoNameDetector, detector)
		a.Repos.Register(RepoNameResolver, resolver)
	}

	// Register RoleHub runner unconditionally; RunBusSubscriber resolves a.Bus
	// lazily at runtime so registrars populating a.Bus after WireCloud work.
	if a.Config.Role == cloudapp.RoleHub {
		a.AddRoleRunner(cloudapp.RoleHub, detector.RunBusSubscriber)
	}
}

type botConflictBinding struct {
	configs   ConfigStore
	conflicts ConflictStore
}

var (
	botConflictMu       sync.RWMutex
	botConflictBindings = make(map[*botapp.App]*botConflictBinding)
)

// BotConfigStoreFromApp returns the durable bot-side ConfigStore wired onto
// hugod's App, or nil if absent.
func BotConfigStoreFromApp(a *botapp.App) ConfigStore {
	if a == nil {
		return nil
	}
	botConflictMu.RLock()
	defer botConflictMu.RUnlock()
	if b := botConflictBindings[a]; b != nil {
		return b.configs
	}
	return nil
}

// BotConflictStoreFromApp returns the durable bot-side ConflictStore wired onto
// hugod's App, or nil if absent.
func BotConflictStoreFromApp(a *botapp.App) ConflictStore {
	if a == nil {
		return nil
	}
	botConflictMu.RLock()
	defer botConflictMu.RUnlock()
	if b := botConflictBindings[a]; b != nil {
		return b.conflicts
	}
	return nil
}

// WireBot registers SYNC-CONFLICT's bot-side `config_conflict` and
// `config.apply` appliers onto hugod's ports.Appliers registry (called from
// cmd/hugod/wire.go after synccommands.WireBot), binding directly to hugod's
// initialized SQLite store (`a.Store` / `a.Repos.Bots`) so conflict cards and
// resolved bot configs persist durably across local API reads, agent runs, and
// restarts.
func WireBot(a *botapp.App) error {
	if a == nil || a.Appliers == nil {
		return nil
	}

	var (
		configs   ConfigStore
		conflicts ConflictStore
		sqlDB     *sql.DB
	)
	if a.Store != nil && a.Store.DB() != nil {
		sqlDB = a.Store.DB()
		sqlConf, err := NewSQLiteBotConflictStore(context.Background(), sqlDB, a.Clock)
		if err != nil {
			return fmt.Errorf("sync/conflict: wire bot sqlite conflict store: %w", err)
		}
		conflicts = sqlConf
	} else {
		conflicts = NewMemoryConflictStore()
	}

	if a.Repos.Bots != nil || sqlDB != nil {
		configs = NewSQLiteBotConfigStore(a.Repos.Bots, sqlDB, a.Tx, a.Clock)
	} else {
		configs = NewMemoryConfigStore()
	}

	if err := RegisterBotAppliers(a.Appliers, BotApplierConfig{
		Configs:   configs,
		Conflicts: conflicts,
		Bus:       a.Bus,
		Clock:     a.Clock,
		Logger:    a.Logger,
	}); err != nil {
		return err
	}

	botConflictMu.Lock()
	botConflictBindings[a] = &botConflictBinding{
		configs:   configs,
		conflicts: conflicts,
	}
	botConflictMu.Unlock()

	a.AddCloseHook(func(context.Context) error {
		botConflictMu.Lock()
		delete(botConflictBindings, a)
		botConflictMu.Unlock()
		return nil
	})

	return nil
}
