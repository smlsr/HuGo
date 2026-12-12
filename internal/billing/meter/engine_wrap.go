package meter

import (
	"context"
	"errors"
	"maps"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/hugo-ai/hugo/pkg/ports"
	portsengine "github.com/hugo-ai/hugo/pkg/ports/engine"
)

// UsageContext propagates per-call execution attribution through context.Context
// for WrapEngine and internal model/resource callers (such as MEM-UPKEEP,
// POL-AUTOREVIEW, RUN-COMPUTER-MODE, and CAP-MDL-RUNTIME).
type UsageContext struct {
	CallKind       ports.CallKind
	HostedBy       ports.HostedBy
	Provider       string
	ModelRef       string
	ModelRole      string
	BotID          string
	UserID         string
	ConversationID string
	RunID          string
	ParentRunID    string
	RootRunID      string
	SelectionID    string
	DeviceID       string
	StepIndex      *int
	Tags           map[string]string
}

type usageContextKey struct{}

// UsageContextOption overrides optional attribution fields on WithUsageContext.
type UsageContextOption func(*UsageContext)

// WithUsageAttribution applies a full UsageContext onto ctx, merging non-empty
// fields over any existing UsageContext on ctx.
func WithUsageAttribution(ctx context.Context, uc UsageContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	merged, _ := UsageContextFromContext(ctx)
	if uc.CallKind != "" {
		merged.CallKind = uc.CallKind
	}
	if uc.HostedBy != "" {
		merged.HostedBy = uc.HostedBy
	}
	if uc.Provider != "" {
		merged.Provider = strings.TrimSpace(uc.Provider)
	}
	if uc.ModelRef != "" {
		merged.ModelRef = strings.TrimSpace(uc.ModelRef)
	}
	if uc.ModelRole != "" {
		merged.ModelRole = strings.TrimSpace(uc.ModelRole)
	}
	if uc.BotID != "" {
		merged.BotID = strings.TrimSpace(uc.BotID)
	}
	if uc.UserID != "" {
		merged.UserID = strings.TrimSpace(uc.UserID)
	}
	if uc.ConversationID != "" {
		merged.ConversationID = strings.TrimSpace(uc.ConversationID)
	}
	if uc.RunID != "" {
		merged.RunID = strings.TrimSpace(uc.RunID)
	}
	if uc.ParentRunID != "" {
		merged.ParentRunID = strings.TrimSpace(uc.ParentRunID)
	}
	if uc.RootRunID != "" {
		merged.RootRunID = strings.TrimSpace(uc.RootRunID)
	}
	if uc.SelectionID != "" {
		merged.SelectionID = strings.TrimSpace(uc.SelectionID)
	}
	if uc.DeviceID != "" {
		merged.DeviceID = strings.TrimSpace(uc.DeviceID)
	}
	if uc.StepIndex != nil {
		v := *uc.StepIndex
		merged.StepIndex = &v
	}
	if len(uc.Tags) > 0 {
		next := make(map[string]string, len(merged.Tags)+len(uc.Tags))
		maps.Copy(next, merged.Tags)
		maps.Copy(next, sanitizeTags(uc.Tags))
		merged.Tags = next
	}
	return context.WithValue(ctx, usageContextKey{}, merged)
}

// WithUsageContext attaches callKind and rootRunID (plus any optional overrides)
// onto ctx, matching the concise helper signature consumed by MEM-UPKEEP,
// CAP-MDL-RUNTIME, and engine wrappers.
func WithUsageContext(ctx context.Context, callKind ports.CallKind, rootRunID string, opts ...UsageContextOption) context.Context {
	uc := UsageContext{
		CallKind:  callKind,
		RootRunID: strings.TrimSpace(rootRunID),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&uc)
		}
	}
	return WithUsageAttribution(ctx, uc)
}

// UsageContextFromContext extracts any UsageContext attached to ctx.
func UsageContextFromContext(ctx context.Context) (UsageContext, bool) {
	if ctx == nil {
		return UsageContext{}, false
	}
	uc, ok := ctx.Value(usageContextKey{}).(UsageContext)
	if !ok {
		return UsageContext{}, false
	}
	if len(uc.Tags) > 0 {
		cp := make(map[string]string, len(uc.Tags))
		maps.Copy(cp, uc.Tags)
		uc.Tags = cp
	}
	uc.StepIndex = cloneIntPtr(uc.StepIndex)
	return uc, true
}

// LocalUsageRecorder is the minimal write interface accepted by WrapEngine for
// recording non-cloud (BYOK / local) calls (satisfied by both ports.UsageMeter
// and LocalUsageStore via LocalUsageStoreRecorder).
type LocalUsageRecorder interface {
	Record(ctx context.Context, rec ports.UsageRecord) (ports.UsageLedgerRecord, error)
}

type localStoreAdapter struct {
	store *LocalUsageStore
}

func (a localStoreAdapter) Record(ctx context.Context, rec ports.UsageRecord) (ports.UsageLedgerRecord, error) {
	return a.store.RecordLocal(ctx, rec)
}

// AsUsageRecorder adapts *LocalUsageStore to LocalUsageRecorder for WrapEngine.
func AsUsageRecorder(s *LocalUsageStore) LocalUsageRecorder {
	if s == nil {
		return nil
	}
	return localStoreAdapter{store: s}
}

// WrapOption configures WrapEngine behavior.
type WrapOption func(*wrappedDriver)

// WithWrapClock overrides the clock used for latency and timestamp recording.
func WithWrapClock(clock ports.Clock) WrapOption {
	return func(w *wrappedDriver) {
		if clock != nil {
			w.clock = clock
		}
	}
}

// WithWrapDeviceID tags local idempotency keys with the local hugod device ID.
func WithWrapDeviceID(deviceID string) WrapOption {
	return func(w *wrappedDriver) {
		w.deviceID = strings.TrimSpace(deviceID)
	}
}

// WithWrapRecordCloud controls whether KindHugo (hugo_cloud) calls are also
// recorded locally by WrapEngine. Defaults to false because hugo-cloud's
// INFER-PROXY meters and settles hugo_cloud calls authoritatively (preventing
// double-billing while still propagating X-Hugo-* headers on TurnRequest.Metadata).
func WithWrapRecordCloud(recordCloud bool) WrapOption {
	return func(w *wrappedDriver) {
		w.recordCloud = recordCloud
	}
}

// WrapEngine wraps a ports.Driver so every model Stream call automatically:
//  1. Resolves call_kind (from WithUsageContext, model role, or non-empty parent_run_id),
//     root_run_id, and hosted_by (KindHugo -> hugo_cloud, KindAPI -> byok,
//     KindCompat/KindSubscription -> local).
//  2. Propagates X-Hugo-Call-Kind, X-Hugo-Root-Run, X-Hugo-Run, X-Hugo-Bot, and
//     X-Hugo-Selection into req.Metadata for KindHugo cloud calls.
//  3. Measures latency_ms, maps driver errors to UsageOutcome, normalizes
//     uncached/cached/output/reasoning tokens, and records idempotent usage
//     for non-cloud calls (or cloud calls when WithWrapRecordCloud(true) is set).
func WrapEngine(driver ports.Driver, recorder LocalUsageRecorder, opts ...WrapOption) ports.Driver {
	if driver == nil {
		return nil
	}
	w := &wrappedDriver{
		inner:    driver,
		recorder: recorder,
		clock:    ports.RealClock{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(w)
		}
	}
	return w
}

type wrappedDriver struct {
	inner       ports.Driver
	recorder    LocalUsageRecorder
	clock       ports.Clock
	deviceID    string
	recordCloud bool
	stepSeq     atomic.Int64
}

func (w *wrappedDriver) Kind() ports.Kind                 { return w.inner.Kind() }
func (w *wrappedDriver) Describe() ports.EngineDescriptor { return w.inner.Describe() }
func (w *wrappedDriver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	return w.inner.Models(ctx)
}

func (w *wrappedDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	uc, _ := UsageContextFromContext(ctx)
	desc := w.inner.Describe()

	provider := firstNonEmpty(uc.Provider, desc.ID, string(w.inner.Kind()))
	hostedBy := resolveHostedBy(uc.HostedBy, w.inner.Kind())
	callKind := resolveCallKind(uc, req.Metadata)
	runID := firstNonEmpty(uc.RunID, req.Metadata["run_id"], req.Metadata[ports.HeaderUsageRun])
	parentRunID := firstNonEmpty(uc.ParentRunID, req.Metadata["parent_run_id"])
	rootRunID := firstNonEmpty(uc.RootRunID, req.Metadata["root_run_id"], req.Metadata[ports.HeaderUsageRootRun], parentRunID, runID)
	botID := firstNonEmpty(uc.BotID, req.Metadata["bot_id"], req.Metadata[ports.HeaderUsageBot])
	userID := firstNonEmpty(uc.UserID, req.Metadata["user_id"])
	convID := firstNonEmpty(uc.ConversationID, req.Metadata["conversation_id"])
	selectionID := firstNonEmpty(uc.SelectionID, req.Metadata["selection_id"], req.Metadata[ports.HeaderUsageSelection])
	deviceID := firstNonEmpty(uc.DeviceID, w.deviceID, req.Metadata["device_id"], "local")

	// Propagate metering headers via cloned Metadata so callers' maps are never mutated.
	forwardedReq := req
	meta := make(map[string]string, len(req.Metadata)+5)
	maps.Copy(meta, req.Metadata)
	meta[ports.HeaderUsageCallKind] = string(callKind)
	if rootRunID != "" {
		meta[ports.HeaderUsageRootRun] = rootRunID
	}
	if runID != "" {
		meta[ports.HeaderUsageRun] = runID
	}
	if botID != "" {
		meta[ports.HeaderUsageBot] = botID
	}
	if selectionID != "" {
		meta[ports.HeaderUsageSelection] = selectionID
	}
	forwardedReq.Metadata = meta

	start := w.clock.Now().UTC()
	msg, err := w.inner.Stream(ctx, forwardedReq, out)
	end := w.clock.Now().UTC()

	// Cloud inference calls via KindHugo are metered authoritatively by
	// hugo-cloud (INFER-PROXY); skip local recording unless explicitly enabled.
	if w.recorder == nil || (w.inner.Kind() == ports.KindHugo && !w.recordCloud) {
		return msg, err
	}

	// Only record if caller supplied an account in context (or request metadata).
	recordCtx := ctx
	if _, ok := ports.AccountFromContext(recordCtx); !ok {
		if acct := strings.TrimSpace(req.Metadata["account_id"]); acct != "" {
			recordCtx = ports.WithAccount(recordCtx, acct)
		} else {
			return msg, err
		}
	}

	latencyMS := int(end.Sub(start).Milliseconds())
	if latencyMS < 0 {
		latencyMS = 0
	}

	modelID := req.Model
	var rawTokens ports.TokenCounts
	if msg != nil {
		if strings.TrimSpace(msg.Model) != "" {
			modelID = strings.TrimSpace(msg.Model)
		}
		rawTokens = ports.TokenCounts{
			InputTokens:      int64(msg.Usage.InputTokens),
			CacheReadTokens:  int64(msg.Usage.CacheReadTokens),
			CacheWriteTokens: int64(msg.Usage.CacheWriteTokens),
			OutputTokens:     int64(msg.Usage.OutputTokens),
			TotalTokens:      int64(msg.Usage.TotalTokens),
		}
	}

	modelRef := uc.ModelRef
	if modelRef == "" && modelID != "" {
		scope := "local"
		if hostedBy.IsCloudBilled() {
			scope = "cloud"
		}
		modelRef = scope + ":" + provider + "/" + modelID
	}

	stepIdx := resolveStepIndex(uc.StepIndex, req.Metadata["step_index"], &w.stepSeq)
	stepPtr := &stepIdx
	var idemKey string
	if runID != "" {
		idemKey = LocalUsageIdempotencyKey(deviceID, runID, stepIdx, callKind)
	}

	usageRec := ports.UsageRecord{
		IdempotencyKey: idemKey,
		At:             end,
		Kind:           ports.UsageKindLLM,
		CallKind:       callKind,
		HostedBy:       hostedBy,
		Provider:       provider,
		Model:          modelID,
		ModelRef:       modelRef,
		BotID:          botID,
		UserID:         userID,
		ConversationID: convID,
		RunID:          runID,
		RootRunID:      rootRunID,
		StepIndex:      stepPtr,
		SelectionID:    selectionID,
		Tokens:         NormalizeTokens(rawTokens, provider),
		LatencyMS:      latencyMS,
		Outcome:        mapDriverErrToOutcome(err),
		Tags:           uc.Tags,
	}

	// Best-effort recording: never mask the underlying model turn result or error.
	// Use WithoutCancel so cancelled turns still persist their outcome/usage row.
	_, _ = w.recorder.Record(context.WithoutCancel(recordCtx), usageRec)
	return msg, err
}

func resolveHostedBy(explicit ports.HostedBy, driverKind ports.Kind) ports.HostedBy {
	if explicit.Valid() {
		return explicit
	}
	switch driverKind {
	case ports.KindHugo:
		return ports.HostedByHugoCloud
	case ports.KindAPI:
		return ports.HostedByBYOK
	default:
		return ports.HostedByLocal
	}
}

func resolveCallKind(uc UsageContext, meta map[string]string) ports.CallKind {
	if uc.CallKind.Valid() {
		return uc.CallKind
	}
	if ck := ports.CallKind(strings.TrimSpace(meta[ports.HeaderUsageCallKind])); ck.Valid() {
		return ck
	}
	if ck := ports.CallKind(strings.TrimSpace(meta["call_kind"])); ck.Valid() {
		return ck
	}
	role := strings.ToLower(strings.TrimSpace(firstNonEmpty(uc.ModelRole, meta["model_role"])))
	switch role {
	case "approval", "autoreview":
		return ports.CallKindAutoReview
	case "computer", "computer_mode":
		return ports.CallKindComputerMode
	case "upkeep":
		return ports.CallKindUpkeep
	case "compaction":
		return ports.CallKindCompaction
	case "router":
		return ports.CallKindRouter
	}
	if strings.TrimSpace(firstNonEmpty(uc.ParentRunID, meta["parent_run_id"])) != "" {
		return ports.CallKindSubagent
	}
	return ports.CallKindTurn
}

func resolveStepIndex(explicit *int, metaVal string, seq *atomic.Int64) int {
	if explicit != nil {
		return *explicit
	}
	if s := strings.TrimSpace(metaVal); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 {
			return n
		}
	}
	return int(seq.Add(1) - 1)
}

func mapDriverErrToOutcome(err error) ports.UsageOutcome {
	if err == nil {
		return ports.UsageOutcomeOK
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return ports.UsageOutcomeCancelled
	case errors.Is(err, portsengine.ErrRateLimited):
		return ports.UsageOutcomeRateLimited
	case errors.Is(err, ports.ErrBudgetExceeded):
		return ports.UsageOutcomeBudgetExceeded
	case errors.Is(err, portsengine.ErrNoCredit), errors.Is(err, ports.ErrInsufficientBalance):
		return ports.UsageOutcomeInsufficientCredit
	default:
		return ports.UsageOutcomeError
	}
}
