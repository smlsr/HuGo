package gatherer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	failBundleTimeout            = 5 * time.Second
	defaultMaxCachedBundleClaims = 128
	maxSourceTitleRunes          = 180
)

// Service implements prodcap.ResearchGatherer with query decomposition,
// bounded parallel read-only source fan-out, off-context snapshot & note
// persistence, sticky POL-TAINT propagation, contradiction cross-checking,
// cited Markdown/HTML/PDF compilation, and research.bundle.updated streaming.
type Service struct {
	store               Store
	blobs               ports.Blobs
	clock               ports.Clock
	tracker             *taint.Tracker
	policyGuard         *taint.Guard
	decomposer          Decomposer
	fetchers            []SourceFetcher
	events              EventPublisher
	scrubber            ports.SecretScrubber
	logger              *slog.Logger
	maxParallel         int
	maxSourcesPerBundle int
	maxSnapshotBytes    int
	autoCompile         bool

	mu               sync.Mutex
	active           map[string]context.CancelFunc
	bundleClaim      map[string][]IndexedClaim
	bundleClaimOrder []string
	maxCachedClaims  int
}

// readOnlyTaintPolicy wraps an inner ports.Policy inside taint.Guard so that
// non-read actions on tainted research bundles are denied BEFORE taint.Guard's
// finalize step writes its single authoritative audit decision (preventing any
// stale allow audit row).
type readOnlyTaintPolicy struct {
	inner ports.Policy
}

func (p readOnlyTaintPolicy) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	kind := req.Kind
	if kind == "" {
		var ann *ports.ToolAnnotations
		if req.ReadOnlyHint {
			ann = &ports.ToolAnnotations{ReadOnlyHint: true}
		}
		kind = ports.ActionKind(kinds.Classify(kinds.FromToolCall(req.Call, ann), nil))
	}
	if req.Tainted && kind != ports.ActionKindRead {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    kind,
			Step:    taint.StepTaint,
			Reason:  taint.ReasonHardBlock,
			RuleID:  "research_gatherer:read_only_taint_block",
		}, nil
	}
	if p.inner == nil {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    kind,
			Step:    taint.StepTaint,
			Reason:  "no_inner_policy",
		}, nil
	}
	return p.inner.Decide(ctx, req)
}

var _ prodcap.ResearchGatherer = (*Service)(nil)

// New constructs a Research Gatherer Service with safe defaults.
func New(cfg Config) *Service {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	store := cfg.Store
	if store == nil {
		store = NewMemoryStore()
	}
	blobs := cfg.Blobs
	if blobs == nil {
		blobs = corefakes.NewMemoryBlobs(clk)
	}
	tracker := cfg.TaintTracker
	if tracker == nil {
		var opts []taint.Option
		if cfg.Logger != nil {
			opts = append(opts, taint.WithLogger(cfg.Logger))
		}
		tracker = taint.New(opts...)
	}
	var guard *taint.Guard
	if cfg.Policy != nil {
		var opts []taint.GuardOption
		if cfg.PolicyAudit != nil {
			opts = append(opts, taint.WithGuardAuditWriter(cfg.PolicyAudit))
		}
		guard = taint.NewGuard(readOnlyTaintPolicy{inner: cfg.Policy}, tracker, opts...)
	} else {
		guard = defaultPolicyEngine(tracker, cfg.PolicyAudit)
	}

	maxSubQ := cfg.MaxSubQuestions
	if maxSubQ <= 0 {
		maxSubQ = DefaultMaxSubQuestions
	}
	decomp := cfg.Decomposer
	if decomp == nil {
		decomp = &HeuristicDecomposer{MaxSubQuestions: maxSubQ}
	}

	events := cfg.Events
	if events == nil && cfg.Bus != nil {
		events = NewBusEventPublisher(cfg.Bus, cfg.DeviceID, clk)
	}

	maxPar := cfg.MaxParallel
	if maxPar <= 0 {
		maxPar = DefaultMaxParallel
	}
	maxSrc := cfg.MaxSourcesPerBundle
	if maxSrc <= 0 {
		maxSrc = DefaultMaxSourcesPerBundle
	}
	maxSnap := cfg.MaxSnapshotBytes
	if maxSnap <= 0 {
		maxSnap = DefaultMaxSnapshotBytes
	}
	autoCompile := true
	if cfg.AutoCompile != nil {
		autoCompile = *cfg.AutoCompile
	}

	return &Service{
		store:               store,
		blobs:               blobs,
		clock:               clk,
		tracker:             tracker,
		policyGuard:         guard,
		decomposer:          decomp,
		fetchers:            slices.Clone(cfg.Fetchers),
		events:              events,
		scrubber:            cfg.Scrubber,
		logger:              cfg.Logger,
		maxParallel:         maxPar,
		maxSourcesPerBundle: maxSrc,
		maxSnapshotBytes:    maxSnap,
		autoCompile:         autoCompile,
		active:              make(map[string]context.CancelFunc),
		bundleClaim:         make(map[string][]IndexedClaim),
		maxCachedClaims:     defaultMaxCachedBundleClaims,
	}
}

// TaintTracker returns the sticky POL-TAINT tracker bound to this Gatherer.
func (s *Service) TaintTracker() *taint.Tracker { return s.tracker }

// PolicyGuard returns the taint-enforced Policy Guard bound to this Gatherer.
func (s *Service) PolicyGuard() *taint.Guard { return s.policyGuard }

// Sources returns the persisted off-context source snapshots for bundleID.
func (s *Service) Sources(ctx context.Context, bundleID string) ([]SourceRecord, error) {
	return s.store.ListSources(ctx, bundleID)
}

// Notes returns the persisted structured notes for bundleID.
func (s *Service) Notes(ctx context.Context, bundleID string) ([]NoteRecord, error) {
	return s.store.ListNotes(ctx, bundleID)
}

// StartBundle creates a research bundle, decomposes the query into sub-questions,
// fans out bounded parallel read-only source fetches, persists off-context
// snapshots (`tainted=true`) and structured notes, cross-checks contradictions,
// streams `research.bundle.updated` events, and optionally compiles the requested
// artifact format into `ports.Blobs`.
func (s *Service) StartBundle(ctx context.Context, req prodcap.StartBundleRequest) (prodcap.ResearchBundleView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.ResearchBundleView{}, err
	}
	if req.AccountID != "" && req.AccountID != acct {
		return prodcap.ResearchBundleView{}, ports.ErrNotFound
	}
	if strings.TrimSpace(req.BotID) == "" || strings.TrimSpace(req.Title) == "" || strings.TrimSpace(req.Query) == "" {
		return prodcap.ResearchBundleView{}, fmt.Errorf("%w: bot_id, title, and query are required", ports.ErrInvalidInput)
	}

	format := req.ArtifactFormat
	if format == "" {
		format = prodcap.ArtifactFormatMD
	}
	if !format.Valid() {
		return prodcap.ResearchBundleView{}, fmt.Errorf("%w: invalid artifact_format %q", ports.ErrInvalidInput, format)
	}
	tier := req.StorageTier
	if tier == "" {
		tier = prodcap.StorageTierCloud
	}
	if !tier.ValidDefault() {
		return prodcap.ResearchBundleView{}, fmt.Errorf("%w: invalid storage_tier %q", ports.ErrInvalidInput, tier)
	}

	// Refuse any non-read-only fetcher before dispatching a single query.
	for _, f := range s.fetchers {
		if f == nil {
			continue
		}
		if !f.ReadOnly() {
			s.logWarn(ctx, "refused non-read-only fetcher",
				slog.String("fetcher", f.Name()),
				slog.String("account_id", acct),
				slog.String("bot_id", req.BotID),
			)
			return prodcap.ResearchBundleView{}, fmt.Errorf("%w: fetcher %q is not read-only", ErrWriteToolForbidden, f.Name())
		}
	}

	now := s.clock.Now().UTC()
	bundleID := storeprodcap.NewULID()
	taintRunID := strings.TrimSpace(req.RunID)
	if taintRunID == "" {
		taintRunID = "research_bundle:" + bundleID
	}

	runCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.active[bundleID] = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.active, bundleID)
		s.mu.Unlock()
	}()

	bundle := prodcap.ResearchBundleView{
		ID:             bundleID,
		AccountID:      acct,
		BotID:          strings.TrimSpace(req.BotID),
		ConversationID: strings.TrimSpace(req.ConversationID),
		RunID:          strings.TrimSpace(req.RunID),
		Title:          strings.TrimSpace(req.Title),
		Query:          strings.TrimSpace(req.Query),
		Status:         prodcap.ResearchStatusDecomposing,
		SubQuestions:   []string{},
		Contradictions: []prodcap.Contradiction{},
		ArtifactFormat: format,
		StorageTier:    tier,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.store.PutBundle(runCtx, bundle); err != nil {
		return prodcap.ResearchBundleView{}, err
	}
	s.emitProgress(runCtx, bundle, 0, 0, 0, "")

	// Stage 1: Decompose query into sub-questions.
	subQuestions, err := s.decomposer.Decompose(runCtx, bundle.Query, req.SubQuestions)
	if err != nil {
		return s.failBundle(ctx, bundle, 0, 0, 0, err)
	}
	bundle.SubQuestions = subQuestions
	bundle.Status = prodcap.ResearchStatusGathering
	bundle.UpdatedAt = s.clock.Now().UTC()
	if err := s.store.PutBundle(runCtx, bundle); err != nil {
		return prodcap.ResearchBundleView{}, err
	}
	s.emitProgress(runCtx, bundle, 0, 0, 0, "")

	// Stage 2: Bounded parallel fan-out across read-only SourceFetchers.
	fetchedItems, fetchErr := s.fanOutFetch(runCtx, bundle, taintRunID)
	if fetchErr != nil {
		return s.failBundle(ctx, bundle, 0, 0, 0, fetchErr)
	}

	// Stage 3: Persist raw snapshots off-context in ports.Blobs + gatherer_sources (tainted=true) + gatherer_notes.
	sourcesCount, notesCount, indexedClaims, persistErr := s.persistFetchedSources(runCtx, bundle, taintRunID, fetchedItems)
	if persistErr != nil {
		return s.failBundle(ctx, bundle, sourcesCount, notesCount, 0, persistErr)
	}

	s.cacheBundleClaims(bundle.ID, indexedClaims)

	// Stage 4: Synthesize and cross-check contradictions.
	bundle.Status = prodcap.ResearchStatusSynthesizing
	bundle.Contradictions = DetectContradictions(indexedClaims)
	bundle.UpdatedAt = s.clock.Now().UTC()
	if err := s.store.PutBundle(runCtx, bundle); err != nil {
		return prodcap.ResearchBundleView{}, err
	}
	s.emitProgress(runCtx, bundle, sourcesCount, notesCount, len(bundle.SubQuestions), "")

	// Stage 5: Optionally compile the default deliverable immediately.
	if s.autoCompile {
		if _, err := s.CompileDeliverable(runCtx, bundle.ID, format); err != nil {
			return s.failBundle(ctx, bundle, sourcesCount, notesCount, len(bundle.SubQuestions), err)
		}
		s.evictBundleClaims(bundle.ID)
		return s.store.GetBundle(ctx, bundle.ID)
	}

	return cloneBundleView(bundle), nil
}

// Status returns the current tenant-scoped ResearchBundleView.
func (s *Service) Status(ctx context.Context, bundleID string) (prodcap.ResearchBundleView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return prodcap.ResearchBundleView{}, err
	}
	return s.store.GetBundle(ctx, bundleID)
}

// Cancel cancels any in-flight gathering for bundleID and marks the bundle failed.
func (s *Service) Cancel(ctx context.Context, bundleID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return err
	}
	bundle, err := s.store.GetBundle(ctx, bundleID)
	if err != nil {
		return err
	}

	s.mu.Lock()
	cancel := s.active[bundleID]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.evictBundleClaims(bundleID)

	bundle.Status = prodcap.ResearchStatusFailed
	bundle.UpdatedAt = s.clock.Now().UTC()
	if err := s.store.PutBundle(ctx, bundle); err != nil {
		return err
	}

	sources, _ := s.store.ListSources(ctx, bundleID)
	notes, _ := s.store.ListNotes(ctx, bundleID)
	s.emitProgress(ctx, bundle, len(sources), len(notes), len(bundle.SubQuestions), "bundle canceled")
	return nil
}

// CompileDeliverable renders a cited Markdown, HTML, or PDF deliverable from
// the bundle's off-context persisted sources and notes, stores it in ports.Blobs,
// updates research_bundles, and emits a research.bundle.updated event.
func (s *Service) CompileDeliverable(ctx context.Context, bundleID string, format prodcap.ArtifactFormat) (prodcap.CompiledDeliverable, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return prodcap.CompiledDeliverable{}, err
	}
	if !format.Valid() {
		return prodcap.CompiledDeliverable{}, fmt.Errorf("%w: invalid artifact format %q", ports.ErrInvalidInput, format)
	}

	bundle, err := s.store.GetBundle(ctx, bundleID)
	if err != nil {
		return prodcap.CompiledDeliverable{}, err
	}
	if bundle.Status == prodcap.ResearchStatusFailed {
		return prodcap.CompiledDeliverable{}, fmt.Errorf("%w: bundle %s", ErrBundleCanceled, bundleID)
	}

	sources, err := s.store.ListSources(ctx, bundleID)
	if err != nil {
		return prodcap.CompiledDeliverable{}, err
	}
	notes, err := s.store.ListNotes(ctx, bundleID)
	if err != nil {
		return prodcap.CompiledDeliverable{}, err
	}

	// Recompute contradictions if not already populated on the bundle.
	if len(bundle.Contradictions) == 0 && len(notes) >= 2 {
		s.mu.Lock()
		cachedClaims := slices.Clone(s.bundleClaim[bundleID])
		s.mu.Unlock()
		if len(cachedClaims) >= 2 {
			bundle.Contradictions = DetectContradictions(cachedClaims)
		} else {
			bundle.Contradictions = DetectContradictions(rebuildClaimsFromRecords(sources, notes))
		}
	}

	now := s.clock.Now().UTC()
	out, err := Compile(CompileInput{
		Bundle:      bundle,
		Sources:     sources,
		Notes:       notes,
		GeneratedAt: now,
	}, format)
	if err != nil {
		return prodcap.CompiledDeliverable{}, err
	}

	payload := out.Bytes
	if s.scrubber != nil {
		payload = s.scrubber.ScrubBytes(payload)
	}

	blobInfo, err := s.blobs.Put(ctx, bytes.NewReader(payload), out.ContentType)
	if err != nil {
		return prodcap.CompiledDeliverable{}, fmt.Errorf("research gatherer: store compiled deliverable blob: %w", err)
	}

	bundle.Status = prodcap.ResearchStatusDone
	bundle.ArtifactFormat = format
	bundle.ArtifactBlobSHA = blobInfo.SHA256
	bundle.SourceCount = len(sources)
	bundle.NoteCount = len(notes)
	bundle.UpdatedAt = now
	if err := s.store.PutBundle(ctx, bundle); err != nil {
		return prodcap.CompiledDeliverable{}, err
	}
	s.evictBundleClaims(bundleID)

	citations := make([]string, 0, len(sources))
	indexed, _ := indexSources(sources)
	for _, src := range indexed {
		title := firstNonEmpty(src.Record.Title, src.Record.URI)
		citations = append(citations, fmt.Sprintf("[%d] %s — %s", src.Number, title, src.Record.URI))
	}

	s.emitProgress(ctx, bundle, len(sources), len(notes), len(bundle.SubQuestions), "")
	s.logInfo(ctx, "compiled research deliverable",
		slog.String("bundle_id", bundle.ID),
		slog.String("format", string(format)),
		slog.Int("sources_count", len(sources)),
		slog.Int("notes_count", len(notes)),
		slog.Int("contradictions_count", len(bundle.Contradictions)),
		slog.Int64("bytes", blobInfo.Size),
	)

	return prodcap.CompiledDeliverable{
		BundleID:       bundle.ID,
		Format:         format,
		BlobSHA:        blobInfo.SHA256,
		ContentType:    out.ContentType,
		SizeBytes:      blobInfo.Size,
		Title:          bundle.Title,
		Summary:        out.Summary,
		Citations:      citations,
		Contradictions: slices.Clone(bundle.Contradictions),
		CompiledAt:     now,
	}, nil
}

// EvaluateFollowUpAction enforces sticky POL-TAINT + read-only safety for any
// proposed tool call or policy mutation triggered in the context of bundleID.
// Untrusted content gathered into bundleID can never execute write tools or
// mutate bot policy, approval mode, approval answers, or plugin configuration.
func (s *Service) EvaluateFollowUpAction(ctx context.Context, bundleID string, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.PolicyDecision{}, err
	}
	bundle, err := s.store.GetBundle(ctx, bundleID)
	if err != nil {
		return ports.PolicyDecision{}, err
	}

	taintRunID := s.taintRunIDForBundle(bundle)
	req.AccountID = acct
	if req.BotID == "" {
		req.BotID = bundle.BotID
	}
	if req.RunID == "" {
		req.RunID = taintRunID
	}
	// If any source was persisted for this bundle, ensure taint is recorded on req.RunID.
	sources, err := s.store.ListSources(ctx, bundleID)
	if err != nil {
		return ports.PolicyDecision{}, err
	}
	if len(sources) > 0 {
		req.Tainted = true
		if _, err := s.tracker.RecordToolResult(ctx, taint.ToolObservation{
			AccountID: acct,
			BotID:     bundle.BotID,
			RunID:     req.RunID,
			ToolName:  "research_gather",
			Source:    taint.SourceResearchGatherer,
			Untrusted: true,
		}); err != nil {
			return ports.PolicyDecision{}, err
		}
	} else if !req.Tainted && s.tracker != nil {
		if runTainted, tErr := s.tracker.Tainted(ctx, req.RunID); tErr != nil || runTainted {
			req.Tainted = true
		} else if taintRunID != req.RunID {
			if bundleTainted, bErr := s.tracker.Tainted(ctx, taintRunID); bErr != nil || bundleTainted {
				req.Tainted = true
			}
		}
	}

	return s.policyGuard.Decide(ctx, req)
}

// RegisterTools registers read-only Special Research Mode tools on a RUN-LOOP
// ToolRegistry. Every tool is unconditionally marked WithUntrusted(research_gatherer)
// so any conversation run invoking the Gatherer inherits sticky POL-TAINT and
// receives only compact executive summaries + bundle references (never raw pages).
func (s *Service) RegisterTools(reg *loop.ToolRegistry) error {
	if reg == nil {
		return nil
	}

	startSchema := json.RawMessage(`{"type":"object","required":["title","query"],"properties":{"title":{"type":"string"},"query":{"type":"string"},"sub_questions":{"type":"array","items":{"type":"string"}},"artifact_format":{"type":"string","enum":["md","html","pdf"]},"storage_tier":{"type":"string","enum":["cloud","host"]}}}`)
	if err := reg.Register(
		"research_gather",
		func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
			var args struct {
				Title          string   `json:"title"`
				Query          string   `json:"query"`
				SubQuestions   []string `json:"sub_questions"`
				ArtifactFormat string   `json:"artifact_format"`
				StorageTier    string   `json:"storage_tier"`
			}
			if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
				return loop.ToolResult{IsError: true, Content: "invalid research_gather arguments", Untrusted: true, Source: string(taint.SourceResearchGatherer)}, nil
			}
			bundle, err := s.StartBundle(ctx, prodcap.StartBundleRequest{
				AccountID:      tc.AccountID,
				BotID:          tc.BotID,
				ConversationID: tc.ConversationID,
				RunID:          tc.RunID,
				Title:          args.Title,
				Query:          args.Query,
				SubQuestions:   args.SubQuestions,
				ArtifactFormat: prodcap.ArtifactFormat(args.ArtifactFormat),
				StorageTier:    prodcap.StorageTier(args.StorageTier),
			})
			if err != nil {
				return loop.ToolResult{IsError: true, Content: err.Error(), Untrusted: true, Source: string(taint.SourceResearchGatherer)}, nil
			}
			compact, _ := json.Marshal(map[string]any{
				"bundle_id":            bundle.ID,
				"status":               bundle.Status,
				"sub_questions_count":  len(bundle.SubQuestions),
				"contradictions_count": len(bundle.Contradictions),
				"artifact_format":      bundle.ArtifactFormat,
				"artifact_blob_sha":    bundle.ArtifactBlobSHA,
			})
			return loop.ToolResult{
				Content:   string(compact),
				Untrusted: true,
				Source:    string(taint.SourceResearchGatherer),
				Summary:   fmt.Sprintf("research bundle %s (%s)", bundle.ID, bundle.Status),
				ResultRef: bundle.ArtifactBlobSHA,
			}, nil
		},
		&ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription("Launch Special Research Mode Gatherer off-context to decompose a query, fetch read-only sources in parallel, cross-check contradictions, and compile a cited deliverable."),
		loop.WithInputSchema(startSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithActionKind(ports.ActionKindRead),
		loop.WithUntrusted(string(taint.SourceResearchGatherer)),
	); err != nil {
		return err
	}

	compileSchema := json.RawMessage(`{"type":"object","required":["bundle_id","format"],"properties":{"bundle_id":{"type":"string"},"format":{"type":"string","enum":["md","html","pdf"]}}}`)
	return reg.Register(
		"research_compile",
		func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
			var args struct {
				BundleID string `json:"bundle_id"`
				Format   string `json:"format"`
			}
			if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
				return loop.ToolResult{IsError: true, Content: "invalid research_compile arguments", Untrusted: true, Source: string(taint.SourceResearchGatherer)}, nil
			}
			deliv, err := s.CompileDeliverable(ctx, args.BundleID, prodcap.ArtifactFormat(args.Format))
			if err != nil {
				return loop.ToolResult{IsError: true, Content: err.Error(), Untrusted: true, Source: string(taint.SourceResearchGatherer)}, nil
			}
			compact, _ := json.Marshal(deliv)
			return loop.ToolResult{
				Content:   string(compact),
				Untrusted: true,
				Source:    string(taint.SourceResearchGatherer),
				Summary:   fmt.Sprintf("compiled %s deliverable for %s", deliv.Format, deliv.BundleID),
				ResultRef: deliv.BlobSHA,
			}, nil
		},
		&ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription("Compile a cited Markdown, HTML, or PDF deliverable from a persisted off-context research bundle."),
		loop.WithInputSchema(compileSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithActionKind(ports.ActionKindRead),
		loop.WithUntrusted(string(taint.SourceResearchGatherer)),
	)
}

// --- Internal execution helpers ---

type fetchedTaskItem struct {
	subQuestionIdx int
	subQuestion    string
	fetcherName    string
	source         FetchedSource
}

func (s *Service) fanOutFetch(ctx context.Context, bundle prodcap.ResearchBundleView, taintRunID string) ([]fetchedTaskItem, error) {
	if len(s.fetchers) == 0 || len(bundle.SubQuestions) == 0 {
		return nil, nil
	}

	type fetchJob struct {
		subQIdx int
		subQ    string
		fetcher SourceFetcher
	}

	jobs := make([]fetchJob, 0, len(bundle.SubQuestions)*len(s.fetchers))
	for idx, sq := range bundle.SubQuestions {
		for _, f := range s.fetchers {
			if f == nil {
				continue
			}
			jobs = append(jobs, fetchJob{subQIdx: idx, subQ: sq, fetcher: f})
		}
	}

	sem := make(chan struct{}, s.maxParallel)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		results  []fetchedTaskItem
		firstErr error
		loopErr  error
	)

fetchLoop:
	for _, job := range jobs {
		select {
		case <-ctx.Done():
			loopErr = ctx.Err()
			break fetchLoop
		case sem <- struct{}{}:
		}

		wg.Add(1)
		go func(j fetchJob) {
			defer wg.Done()
			defer func() { <-sem }()

			q := FetchQuery{
				AccountID:      bundle.AccountID,
				BotID:          bundle.BotID,
				RunID:          taintRunID,
				BundleID:       bundle.ID,
				Query:          bundle.Query,
				SubQuestion:    j.subQ,
				SubQuestionIdx: j.subQIdx,
			}
			srcs, err := j.fetcher.Fetch(ctx, q)
			if err != nil {
				mu.Lock()
				if firstErr == nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrWriteToolForbidden)) {
					firstErr = err
				}
				mu.Unlock()
				return
			}

			for _, src := range srcs {
				if !src.ReadOnly {
					mu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("%w: source %q from fetcher %q was not marked read-only", ErrWriteToolForbidden, sanitizeSourceURI(src.URI, s.scrubber), j.fetcher.Name())
					}
					mu.Unlock()
					return
				}
				mu.Lock()
				results = append(results, fetchedTaskItem{
					subQuestionIdx: j.subQIdx,
					subQuestion:    j.subQ,
					fetcherName:    j.fetcher.Name(),
					source:         src,
				})
				mu.Unlock()
			}
		}(job)
	}
	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}
	if loopErr != nil {
		return nil, loopErr
	}

	// Deterministic ordering regardless of goroutine completion timing.
	sort.Slice(results, func(i, j int) bool {
		if results[i].subQuestionIdx != results[j].subQuestionIdx {
			return results[i].subQuestionIdx < results[j].subQuestionIdx
		}
		if results[i].source.URI != results[j].source.URI {
			return results[i].source.URI < results[j].source.URI
		}
		return results[i].fetcherName < results[j].fetcherName
	})
	return results, nil
}

func (s *Service) persistFetchedSources(ctx context.Context, bundle prodcap.ResearchBundleView, taintRunID string, items []fetchedTaskItem) (int, int, []IndexedClaim, error) {
	sourceByURI := make(map[string]SourceRecord)
	sourcesCount := 0
	notesCount := 0
	claims := make([]IndexedClaim, 0, len(items)*2)
	doneSubQs := make(map[int]struct{})

	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return sourcesCount, notesCount, claims, err
		}

		src := item.source
		kind := src.SourceKind
		if !kind.Valid() {
			kind = prodcap.SourceKindWeb
		}
		uri := sanitizeSourceURI(src.URI, s.scrubber)
		if uri == "" {
			uri = fmt.Sprintf("gatherer://%s/%s/sq-%d", item.fetcherName, bundle.ID, item.subQuestionIdx)
		}
		cleanTitle, titleInjected := sanitizeSourceTitle(src.Title, uri, s.scrubber)
		sanitizedSrc := src
		sanitizedSrc.URI = uri
		sanitizedSrc.Title = cleanTitle

		// Immediately propagate sticky POL-TAINT for every fetched source.
		toolName := firstNonEmpty(src.ToolName, "research_fetch")
		if _, err := s.tracker.RecordToolResult(ctx, taint.ToolObservation{
			AccountID: bundle.AccountID,
			BotID:     bundle.BotID,
			RunID:     taintRunID,
			ToolName:  toolName,
			Source:    taintSourceForKind(kind),
			Untrusted: true,
		}); err != nil {
			return sourcesCount, notesCount, claims, err
		}
		// Also tag with SourceResearchGatherer so provenance always records gatherer origin.
		_, _ = s.tracker.RecordInput(ctx, taint.InputObservation{
			AccountID: bundle.AccountID,
			BotID:     bundle.BotID,
			RunID:     taintRunID,
			Source:    taint.SourceResearchGatherer,
			Label:     string(kind),
		})

		rec, exists := sourceByURI[uri]
		if !exists {
			if sourcesCount >= s.maxSourcesPerBundle {
				continue
			}
			rawBytes := src.RawContent
			if len(rawBytes) == 0 {
				rawBytes = []byte(firstNonEmpty(src.Excerpt, cleanTitle, uri))
			}
			if len(rawBytes) > s.maxSnapshotBytes {
				rawBytes = rawBytes[:s.maxSnapshotBytes]
			}
			if s.scrubber != nil {
				rawBytes = s.scrubber.ScrubBytes(rawBytes)
			}
			contentType := firstNonEmpty(src.ContentType, "text/plain; charset=utf-8")
			blobInfo, err := s.blobs.Put(ctx, bytes.NewReader(rawBytes), contentType)
			if err != nil {
				return sourcesCount, notesCount, claims, fmt.Errorf("research gatherer: store snapshot blob: %w", err)
			}
			sum := sha256.Sum256(rawBytes)
			contentHash := hex.EncodeToString(sum[:])

			rec = SourceRecord{
				ID:              storeprodcap.NewULID(),
				AccountID:       bundle.AccountID,
				BundleID:        bundle.ID,
				SourceKind:      kind,
				URI:             uri,
				Title:           cleanTitle,
				SnapshotBlobSHA: blobInfo.SHA256,
				ContentHash:     contentHash,
				Tainted:         true, // Unconditionally true per AC-3 / POL-TAINT.
				FetchedAt:       s.clock.Now().UTC(),
			}
			if err := s.store.PutSource(ctx, rec); err != nil {
				return sourcesCount, notesCount, claims, err
			}
			sourceByURI[uri] = rec
			sourcesCount++
		}

		extracted, injectionDetected := ExtractClaims(sanitizedSrc, item.subQuestion)
		if injectionDetected || titleInjected {
			s.logWarn(ctx, "quarantined prompt-injection text inside untrusted gathered source",
				slog.String("bundle_id", bundle.ID),
				slog.String("source_id", rec.ID),
				slog.String("source_kind", string(rec.SourceKind)),
			)
		}

		for _, c := range extracted {
			claimText := c.Claim
			excerptText := c.Excerpt
			if s.scrubber != nil {
				claimText = s.scrubber.ScrubString(claimText)
				excerptText = s.scrubber.ScrubString(excerptText)
			}
			note := NoteRecord{
				ID:             storeprodcap.NewULID(),
				AccountID:      bundle.AccountID,
				BundleID:       bundle.ID,
				SourceID:       rec.ID,
				SubQuestionIdx: item.subQuestionIdx,
				Claim:          claimText,
				Excerpt:        excerptText,
				Confidence:     c.Confidence,
				CreatedAt:      s.clock.Now().UTC(),
			}
			if err := s.store.PutNote(ctx, note); err != nil {
				return sourcesCount, notesCount, claims, err
			}
			notesCount++

			claims = append(claims, IndexedClaim{
				SourceID:    rec.ID,
				SourceLabel: firstNonEmpty(rec.Title, rec.URI),
				SourceURI:   rec.URI,
				Topic:       c.Topic,
				MetricKey:   c.Metric,
				Claim:       claimText,
				Value:       c.Value,
				Unit:        c.Unit,
			})
		}

		if _, seen := doneSubQs[item.subQuestionIdx]; !seen {
			doneSubQs[item.subQuestionIdx] = struct{}{}
			s.emitProgress(ctx, bundle, sourcesCount, notesCount, len(doneSubQs), "")
		}
	}

	return sourcesCount, notesCount, claims, nil
}

func (s *Service) failBundle(ctx context.Context, bundle prodcap.ResearchBundleView, sourcesCount, notesCount, subQDone int, cause error) (prodcap.ResearchBundleView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), failBundleTimeout)
	defer cancel()

	s.evictBundleClaims(bundle.ID)
	bundle.Status = prodcap.ResearchStatusFailed
	bundle.UpdatedAt = s.clock.Now().UTC()
	if err := s.store.PutBundle(persistCtx, bundle); err != nil {
		s.logWarn(persistCtx, "failed to persist failed bundle state",
			slog.String("bundle_id", bundle.ID),
			slog.String("error", err.Error()),
		)
	}
	errMsg := "research bundle failed"
	if cause != nil {
		errMsg = cause.Error()
		if s.scrubber != nil {
			errMsg = s.scrubber.ScrubString(errMsg)
		}
	}
	s.emitProgress(persistCtx, bundle, sourcesCount, notesCount, subQDone, errMsg)
	return prodcap.ResearchBundleView{}, cause
}

func (s *Service) cacheBundleClaims(bundleID string, claims []IndexedClaim) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.bundleClaim[bundleID]; !exists {
		s.bundleClaimOrder = append(s.bundleClaimOrder, bundleID)
	}
	s.bundleClaim[bundleID] = claims
	limit := s.maxCachedClaims
	if limit <= 0 {
		limit = defaultMaxCachedBundleClaims
	}
	for len(s.bundleClaimOrder) > limit {
		oldest := s.bundleClaimOrder[0]
		s.bundleClaimOrder = s.bundleClaimOrder[1:]
		delete(s.bundleClaim, oldest)
	}
}

func (s *Service) evictBundleClaims(bundleID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.bundleClaim[bundleID]; !exists {
		return
	}
	delete(s.bundleClaim, bundleID)
	for i, id := range s.bundleClaimOrder {
		if id == bundleID {
			s.bundleClaimOrder = append(s.bundleClaimOrder[:i], s.bundleClaimOrder[i+1:]...)
			break
		}
	}
}

var sensitiveQueryParams = map[string]struct{}{
	"access_token": {},
	"api_key":      {},
	"apikey":       {},
	"auth":         {},
	"bearer":       {},
	"cookie":       {},
	"credential":   {},
	"id_token":     {},
	"jwt":          {},
	"key":          {},
	"passwd":       {},
	"password":     {},
	"pwd":          {},
	"secret":       {},
	"session":      {},
	"sig":          {},
	"signature":    {},
	"token":        {},
}

var urlUserInfoFallbackRe = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s?#]+@`)

func isSensitiveQueryParam(key string) bool {
	lowerK := strings.ToLower(strings.TrimSpace(key))
	if _, sensitive := sensitiveQueryParams[lowerK]; sensitive {
		return true
	}
	return strings.Contains(lowerK, "token") ||
		strings.Contains(lowerK, "secret") ||
		strings.Contains(lowerK, "key") ||
		strings.Contains(lowerK, "pass") ||
		strings.Contains(lowerK, "auth")
}

func sanitizeQueryValues(q url.Values) (url.Values, bool) {
	changed := false
	for k, vals := range q {
		if isSensitiveQueryParam(k) || ContainsPromptInjection(k) {
			q.Del(k)
			changed = true
			continue
		}
		for _, v := range vals {
			if ContainsPromptInjection(v) {
				q.Del(k)
				changed = true
				break
			}
		}
	}
	return q, changed
}

func sanitizeRawQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	if q, err := url.ParseQuery(rawQuery); err == nil {
		cleaned, changed := sanitizeQueryValues(q)
		if !changed {
			return rawQuery
		}
		return cleaned.Encode()
	}
	// Fallback when rawQuery contains semicolon separators or malformed percent-escapes:
	// split on both '&' and ';' and fail closed on any malformed escape, sensitive key,
	// or prompt-injection key/value.
	parts := strings.FieldsFunc(rawQuery, func(r rune) bool {
		return r == '&' || r == ';'
	})
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		k, v, hasEq := strings.Cut(part, "=")
		decK, errK := url.QueryUnescape(k)
		decV, errV := url.QueryUnescape(v)
		if errK != nil || errV != nil {
			continue
		}
		if isSensitiveQueryParam(decK) || ContainsPromptInjection(decK) || ContainsPromptInjection(decV) {
			continue
		}
		if hasEq {
			kept = append(kept, url.QueryEscape(decK)+"="+url.QueryEscape(decV))
		} else {
			kept = append(kept, url.QueryEscape(decK))
		}
	}
	return strings.Join(kept, "&")
}

func sanitizeSourceURI(rawURI string, scrubber ports.SecretScrubber) string {
	// Take only the first non-empty line so embedded newlines can never smuggle
	// extra Markdown lines or trailing `%20` noise into URIs.
	s := ""
	for _, line := range strings.Split(strings.ReplaceAll(rawURI, "\r\n", "\n"), "\n") {
		for _, part := range strings.Split(line, "\r") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				s = trimmed
				break
			}
		}
		if s != "" {
			break
		}
	}
	s = strings.ReplaceAll(s, "`", "")
	if s == "" {
		return ""
	}
	// Parse and structurally sanitize credentials/query/fragment BEFORE secret
	// scrubbing so `[REDACTED]` replacements can never break `url.Parse` and leave
	// userinfo or sensitive query parameters exposed.
	if parsed, err := url.Parse(s); err == nil && parsed.Scheme != "" {
		parsed.User = nil
		if parsed.RawQuery != "" {
			parsed.RawQuery = sanitizeRawQuery(parsed.RawQuery)
		}
		if ContainsPromptInjection(parsed.Path) {
			parsed.Path = ""
			parsed.RawPath = ""
		}
		if ContainsPromptInjection(parsed.Fragment) {
			parsed.Fragment = ""
		}
		s = parsed.String()
	} else {
		// Unparseable fallback: strip scheme://userinfo@, sensitive query params,
		// and injection fragments even when url.Parse rejects malformed syntax.
		s = urlUserInfoFallbackRe.ReplaceAllString(s, "$1")
		base := s
		fragment := ""
		if idx := strings.IndexByte(base, '#'); idx >= 0 {
			fragment = base[idx+1:]
			base = base[:idx]
		}
		query := ""
		if idx := strings.IndexByte(base, '?'); idx >= 0 {
			query = base[idx+1:]
			base = base[:idx]
		}
		query = sanitizeRawQuery(query)
		if decFrag, err := url.PathUnescape(fragment); (err == nil && ContainsPromptInjection(decFrag)) || ContainsPromptInjection(fragment) {
			fragment = ""
		}
		var b strings.Builder
		b.WriteString(base)
		if query != "" {
			b.WriteByte('?')
			b.WriteString(query)
		}
		if fragment != "" {
			b.WriteByte('#')
			b.WriteString(fragment)
		}
		s = b.String()
	}
	if ContainsPromptInjection(s) {
		s, _ = SanitizeUntrustedText(s)
	}
	s = normalizeSpaces(strings.ReplaceAll(s, "`", ""))
	if scrubber != nil {
		s = scrubber.ScrubString(s)
	}
	return s
}

func sanitizeSourceTitle(rawTitle, fallbackURI string, scrubber ports.SecretScrubber) (string, bool) {
	cleaned, injected := SanitizeUntrustedText(rawTitle)
	cleaned = normalizeSpaces(strings.ReplaceAll(strings.ReplaceAll(cleaned, "\r", " "), "\n", " "))
	cleaned = strings.ReplaceAll(cleaned, "`", "")
	if scrubber != nil {
		cleaned = scrubber.ScrubString(cleaned)
	}
	cleaned = truncateRunes(cleaned, maxSourceTitleRunes)
	if cleaned == "" {
		return fallbackURI, injected
	}
	return cleaned, injected
}

func (s *Service) emitProgress(ctx context.Context, bundle prodcap.ResearchBundleView, sourcesCount, notesCount, subQDone int, errText string) {
	if s.events == nil {
		return
	}
	contraCount := int32(len(bundle.Contradictions))
	ev := gen.ResearchBundleUpdatedEvent{
		BundleID:            bundle.ID,
		Title:               bundle.Title,
		Status:              string(bundle.Status),
		SourcesCount:        int32(sourcesCount),
		NotesCount:          int32(notesCount),
		SubQuestionsDone:    int32(subQDone),
		SubQuestionsTotal:   int32(len(bundle.SubQuestions)),
		ContradictionsCount: &contraCount,
		ArtifactFormat:      string(bundle.ArtifactFormat),
		ArtifactBlobSHA:     bundle.ArtifactBlobSHA,
		StorageTier:         string(bundle.StorageTier),
		Error:               errText,
	}
	if err := s.events.PublishBundleUpdated(ctx, bundle.AccountID, bundle.BotID, bundle.ConversationID, bundle.RunID, ev); err != nil {
		s.logWarn(ctx, "failed to publish research.bundle.updated event",
			slog.String("bundle_id", bundle.ID),
			slog.String("status", string(bundle.Status)),
		)
	}
}

func (s *Service) taintRunIDForBundle(b prodcap.ResearchBundleView) string {
	if strings.TrimSpace(b.RunID) != "" {
		return strings.TrimSpace(b.RunID)
	}
	return "research_bundle:" + b.ID
}

func taintSourceForKind(kind prodcap.SourceKind) taint.Source {
	switch kind {
	case prodcap.SourceKindWeb:
		return taint.SourceWeb
	case prodcap.SourceKindMCP:
		return taint.SourceMCP
	case prodcap.SourceKindMail:
		return taint.SourceEmail
	case prodcap.SourceKindDoc, prodcap.SourceKindFile:
		return taint.SourceFile
	default:
		return taint.SourceResearchGatherer
	}
}

func rebuildClaimsFromRecords(sources []SourceRecord, notes []NoteRecord) []IndexedClaim {
	byID := make(map[string]SourceRecord, len(sources))
	for _, s := range sources {
		byID[s.ID] = s
	}
	out := make([]IndexedClaim, 0, len(notes))
	for _, n := range notes {
		src := byID[n.SourceID]
		topic := inferTopic(n.Claim, "")
		var valPtr *float64
		var unit string
		if val, u, ok := extractPrimaryNumber(n.Claim); ok {
			valPtr = &val
			unit = u
		}
		out = append(out, IndexedClaim{
			SourceID:    n.SourceID,
			SourceLabel: firstNonEmpty(src.Title, src.URI, n.SourceID),
			SourceURI:   src.URI,
			Topic:       topic,
			MetricKey:   normalizeTopicKey(topic),
			Claim:       n.Claim,
			Value:       valPtr,
			Unit:        unit,
		})
	}
	return out
}

func (s *Service) logInfo(ctx context.Context, msg string, attrs ...any) {
	if s.logger == nil {
		return
	}
	args := append([]any{slog.String("event", LogEvent)}, attrs...)
	s.logger.InfoContext(ctx, msg, args...)
}

func (s *Service) logWarn(ctx context.Context, msg string, attrs ...any) {
	if s.logger == nil {
		return
	}
	args := append([]any{slog.String("event", LogEvent)}, attrs...)
	s.logger.WarnContext(ctx, msg, args...)
}
