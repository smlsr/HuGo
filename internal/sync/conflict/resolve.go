package conflict

import (
	"bytes"
	"context"
	"crypto/sha256"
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
// ConflictCard.
type ResolveRequest struct {
	CardID          string          `json:"card_id"`
	Choice          Choice          `json:"choice"`
	MergedText      string          `json:"merged_text,omitempty"`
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
// guarantees idempotency via `Idempotency-Key`.
type Resolver struct {
	configs        ConfigStore
	conflicts      ConflictStore
	commands       ports.Commands
	commandsLookup func() ports.Commands
	devices        DeviceLister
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
// `merged`) for req.CardID as version `cloud_version + 1`, enqueues
// `config.apply` convergence commands to every target device, publishes
// `config.changed` on ports.Bus, and records the result under
// req.IdempotencyKey when supplied.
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
	if card.Status == CardStatusResolved {
		logConflictEvent(ctx, r.logger, slog.LevelInfo, acct, card.BotID, "", "already_resolved",
			slog.String("object_type", string(card.ObjectType)),
		)
		return ResolveResult{}, ErrAlreadyResolved
	}

	var (
		resolvedText     string
		resolvedSnapshot json.RawMessage
	)
	switch normReq.Choice {
	case ChoiceMine:
		resolvedText = card.LocalText
		resolvedSnapshot = cloneRawMessage(card.LocalSnapshot)
	case ChoiceTheirs:
		resolvedText = card.CloudText
		resolvedSnapshot = cloneRawMessage(card.CloudSnapshot)
	case ChoiceMerged:
		resolvedText = normReq.MergedText
		resolvedSnapshot = cloneRawMessage(normReq.MergedSnapshot)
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
		resolvedCard    ConflictCard
		nextObj         ConfigObject
		enqueued        []ports.Command
		rawApplyPayload json.RawMessage
	)

	if r.resolveCommands() != nil && len(targetDevices) > 0 {
		applyPayload := ConfigApplyCommandPayload{
			CardID:      card.ID,
			ObjectType:  card.ObjectType,
			ObjectID:    card.ObjectID,
			Field:       card.Field,
			BaseVersion: card.CloudVersion,
			Version:     nextVersion,
			Text:        resolvedText,
			Snapshot:    cloneRawMessage(resolvedSnapshot),
			Choice:      normReq.Choice,
			ResolvedBy:  actor,
			ResolvedAt:  now,
		}
		var mErr error
		rawApplyPayload, mErr = json.Marshal(applyPayload)
		if mErr != nil {
			span.RecordError(mErr)
			span.SetStatus(codes.Error, mErr.Error())
			return ResolveResult{}, fmt.Errorf("sync/conflict: marshal %s payload: %w", CommandTypeConfigApply, mErr)
		}
	}

	runTx := func(txCtx context.Context) error {
		nextObj = ConfigObject{
			AccountID:  acct,
			ObjectType: card.ObjectType,
			ID:         card.ObjectID,
			Field:      card.Field,
			Version:    nextVersion,
			Text:       resolvedText,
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

		resolution := Resolution{
			Choice:           normReq.Choice,
			ResolvedVersion:  nextVersion,
			ResolvedText:     resolvedText,
			ResolvedSnapshot: cloneRawMessage(resolvedSnapshot),
			ResolvedBy:       actor,
			IdempotencyKey:   normReq.IdempotencyKey,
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

	// Enqueue convergence commands outside r.tx so stores using separate DB
	// transaction contexts (e.g. bots.Store + devices.CommandRepo on
	// single-connection SQLite) never deadlock.
	if cmds := r.resolveCommands(); cmds != nil && len(targetDevices) > 0 {
		cseqs := make(map[string]int64, len(targetDevices))
		enqueued = make([]ports.Command, 0, len(targetDevices))
		for _, devID := range targetDevices {
			cmd, eErr := cmds.Enqueue(ctx, devID, CommandTypeConfigApply, rawApplyPayload)
			if eErr != nil {
				span.RecordError(eErr)
				span.SetStatus(codes.Error, eErr.Error())
				logConflictEvent(ctx, r.logger, slog.LevelWarn, acct, card.BotID, "", "enqueue_error",
					slog.String("object_type", string(card.ObjectType)),
				)
				return ResolveResult{}, fmt.Errorf("sync/conflict: enqueue %s for device %s: %w", CommandTypeConfigApply, devID, eErr)
			}
			cseqs[devID] = cmd.CSeq
			enqueued = append(enqueued, cmd)
		}
		if resolvedCard.Resolution != nil {
			resolvedCard.Resolution.CommandCSeqs = cseqs
		}
	}

	res := ResolveResult{
		Card:     cloneConflictCard(resolvedCard),
		Object:   cloneConfigObject(nextObj),
		Version:  nextVersion,
		Commands: clonePortCommands(enqueued),
		Replayed: false,
	}

	if normReq.IdempotencyKey != "" {
		rec := ResolveIdempotencyRecord{
			AccountID:   acct,
			Key:         normReq.IdempotencyKey,
			RequestHash: reqHash,
			Result:      cloneResolveResult(res),
			CreatedAt:   now,
			ExpiresAt:   now.Add(r.idempotencyTTL),
		}
		if pErr := r.idempotency.Put(ctx, rec); pErr != nil {
			logConflictEvent(ctx, r.logger, slog.LevelWarn, acct, card.BotID, "", "idempotency_persist_error")
		}
	}

	if bus := r.resolveBus(); bus != nil {
		env, encErr := buildEventEnvelope(acct, "", card.BotID, "", now, gen.ConfigChangedEvent{
			ObjectType:  string(card.ObjectType),
			ID:          card.ObjectID,
			Version:     nextVersion,
			BaseVersion: card.CloudVersion,
			Operation:   "update",
			ChangedBy:   actor,
		})
		if encErr == nil {
			if pubErr := publishEnvelope(ctx, bus, env); pubErr != nil {
				logConflictEvent(ctx, r.logger, slog.LevelWarn, acct, card.BotID, "", "publish_error")
			}
		}
	}

	span.SetAttributes(
		attribute.Int64("conflict.resolved_version", nextVersion),
		attribute.Int("conflict.target_devices", len(targetDevices)),
	)
	logConflictEvent(ctx, r.logger, slog.LevelInfo, acct, card.BotID, "", "resolved",
		slog.String("object_type", string(card.ObjectType)),
		slog.String("choice", string(normReq.Choice)),
		slog.Int64("resolved_version", nextVersion),
		slog.Int("target_devices", len(targetDevices)),
	)
	return res, nil
}

func (r *Resolver) collectTargetDevices(ctx context.Context, originDeviceID string, explicit []string) ([]string, error) {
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
	if r.devices != nil {
		active, err := r.devices.ListActiveDeviceIDs(ctx)
		if err != nil {
			return nil, err
		}
		for _, id := range active {
			add(id)
		}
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

	if req.Choice == ChoiceMerged && strings.TrimSpace(req.MergedText) == "" && len(req.MergedSnapshot) == 0 {
		return ResolveRequest{}, fmt.Errorf("%w: merged choice requires merged_text or merged_snapshot", ports.ErrInvalidInput)
	}

	if len(req.TargetDeviceIDs) > 0 {
		cleaned := make([]string, 0, len(req.TargetDeviceIDs))
		seen := make(map[string]struct{}, len(req.TargetDeviceIDs))
		for _, id := range req.TargetDeviceIDs {
			trimmed := strings.TrimSpace(id)
			if trimmed == "" {
				continue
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
	_, _ = io.WriteString(h, canonicalSnap)
	_, _ = io.WriteString(h, "\x00")
	for _, dev := range req.TargetDeviceIDs {
		_, _ = io.WriteString(h, dev)
		_, _ = io.WriteString(h, ",")
	}
	return hex.EncodeToString(h.Sum(nil))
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

	card := ConflictCard{
		ID:            payload.CardID,
		AccountID:     acct,
		DeviceID:      strings.TrimSpace(cmd.DeviceID),
		BotID:         botID,
		ObjectType:    payload.ObjectType,
		ObjectID:      payload.ObjectID,
		Field:         strings.TrimSpace(payload.Field),
		BaseVersion:   payload.BaseVersion,
		LocalVersion:  payload.LocalVersion,
		CloudVersion:  payload.CloudVersion,
		LocalText:     payload.LocalText,
		CloudText:     payload.CloudText,
		LocalSnapshot: cloneRawMessage(payload.LocalSnapshot),
		CloudSnapshot: cloneRawMessage(payload.CloudSnapshot),
		CommandCSeq:   cmd.CSeq,
		Summary:       payload.Summary,
		Status:        CardStatusOpen,
		CreatedAt:     createdAt,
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
// synccommands.WireCloud). It performs no eager DB I/O at startup.
func WireCloud(a *cloudapp.App) {
	if a == nil {
		return
	}

	var (
		configStore ConfigStore
		devLister   DeviceLister
	)
	if a.Repos != nil {
		if rawBots, ok := a.Repos.Lookup("bots.store"); ok {
			if bs, ok := rawBots.(*bots.Store); ok && bs != nil && bs.Bots() != nil {
				configStore = NewBotRepoConfigStore(bs.Bots())
			}
		}
		if configStore == nil {
			if rawCore, ok := a.Repos.Lookup("core.store"); ok {
				if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
					dialect := bots.DialectPostgres
					if cs.Dialect() == corestore.DialectSQLite {
						dialect = bots.DialectSQLite
					}
					if bs, err := bots.New(cs.DB(), dialect, bots.WithClock(a.Clock), bots.WithLogger(a.Logger)); err == nil && bs.Bots() != nil {
						configStore = NewBotRepoConfigStore(bs.Bots())
					}
				}
			}
		}
		if rawDev, ok := a.Repos.Lookup("devices.store"); ok {
			if ds, ok := rawDev.(*devices.Store); ok && ds != nil && ds.Devices != nil {
				devLister = NewDeviceRepoLister(ds.Devices)
			}
		}
	}
	if configStore == nil {
		configStore = NewMemoryConfigStore()
	}

	conflictStore := NewMemoryConflictStore()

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
	busLookup := func() ports.Bus { return a.Bus }

	detector, err := NewDetector(DetectorConfig{
		Configs:        configStore,
		Conflicts:      conflictStore,
		CommandsLookup: commandsLookup,
		Tx:             a.Tx,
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
		Configs:        configStore,
		Conflicts:      conflictStore,
		CommandsLookup: commandsLookup,
		Devices:        devLister,
		Tx:             a.Tx,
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

	if a.Config.Role == cloudapp.RoleHub && a.Bus != nil {
		a.AddRoleRunner(cloudapp.RoleHub, detector.RunBusSubscriber)
	}
}

// WireBot registers SYNC-CONFLICT's bot-side `config_conflict` and
// `config.apply` appliers onto hugod's ports.Appliers registry (called from
// cmd/hugod/wire.go after synccommands.WireBot).
func WireBot(a *botapp.App) error {
	if a == nil || a.Appliers == nil {
		return nil
	}
	return RegisterBotAppliers(a.Appliers, BotApplierConfig{
		Configs:   NewMemoryConfigStore(),
		Conflicts: NewMemoryConflictStore(),
		Bus:       a.Bus,
		Clock:     a.Clock,
		Logger:    a.Logger,
	})
}
