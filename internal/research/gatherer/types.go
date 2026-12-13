// Package gatherer implements Special Research Mode and the off-context
// Research Gatherer multi-source document compiler (CAP-RESEARCH-GATHERER,
// docs/spec/DOMAIN-FLOWS.md F24, pkg/ports/prodcap.ResearchGatherer).
package gatherer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// LogEvent is the canonical structured log event name for CAP-RESEARCH-GATHERER.
	LogEvent = "cap.cap_research_gatherer"

	// DefaultMaxParallel caps concurrent read-only source fetches per bundle.
	DefaultMaxParallel = 4
	// DefaultMaxSourcesPerBundle caps total persisted sources per research bundle.
	DefaultMaxSourcesPerBundle = 32
	// DefaultMaxSnapshotBytes caps raw snapshot size stored per fetched source (2 MiB).
	DefaultMaxSnapshotBytes = 2 << 20
	// DefaultMaxSubQuestions caps decomposed sub-questions per bundle.
	DefaultMaxSubQuestions = 8
	// EventSubjectResearchBundleUpdated is the ports.Bus subject for bundle lifecycle events.
	EventSubjectResearchBundleUpdated = "events.research.bundle.updated"
)

var (
	// ErrWriteToolForbidden is returned when a non-read-only fetcher or write tool
	// attempts to execute inside the read-only Research Gatherer sandbox.
	ErrWriteToolForbidden = errors.New("research gatherer: write tools are forbidden in read-only gatherer mode")

	// ErrPromptInjectionBlocked is returned when untrusted fetched content attempts
	// to trigger a write tool or mutate bot policy / approval / plugin configuration.
	ErrPromptInjectionBlocked = errors.New("research gatherer: untrusted source cannot execute write tools or alter policy")

	// ErrBundleCanceled is returned when a research bundle has been canceled or failed.
	ErrBundleCanceled = errors.New("research gatherer: bundle is canceled or failed")
)

// FetchQuery describes a single read-only source lookup for a research sub-question.
type FetchQuery struct {
	AccountID      string
	BotID          string
	RunID          string
	BundleID       string
	Query          string
	SubQuestion    string
	SubQuestionIdx int
}

// ExtractedClaim is a structured claim derived from a fetched source.
type ExtractedClaim struct {
	Topic      string
	Claim      string
	Excerpt    string
	Metric     string
	Value      *float64
	Unit       string
	Confidence prodcap.NoteConfidence
}

// FetchedSource represents raw data returned by a read-only SourceFetcher.
// RawContent is persisted strictly off-context in ports.Blobs and never injected
// verbatim into the main conversation context.
type FetchedSource struct {
	SourceKind  prodcap.SourceKind
	URI         string
	Title       string
	ContentType string
	RawContent  []byte
	Excerpt     string
	Claims      []ExtractedClaim
	ToolName    string
	// ReadOnly must be true; the Gatherer refuses non-read-only source results.
	ReadOnly bool
}

// SourceFetcher retrieves read-only fixture or live evidence for a sub-question
// across web, MCP, mail, doc, or file sources.
type SourceFetcher interface {
	Name() string
	Kind() prodcap.SourceKind
	ReadOnly() bool
	Fetch(ctx context.Context, q FetchQuery) ([]FetchedSource, error)
}

// Decomposer splits a research query into bounded, ordered sub-questions.
type Decomposer interface {
	Decompose(ctx context.Context, query string, explicit []string) ([]string, error)
}

// EventPublisher emits typed research.bundle.updated events across the bundle lifecycle.
type EventPublisher interface {
	PublishBundleUpdated(ctx context.Context, accountID, botID, conversationID, runID string, ev gen.ResearchBundleUpdatedEvent) error
}

// SourceRecord is the persisted off-context snapshot metadata for a fetched source.
type SourceRecord struct {
	ID              string
	AccountID       string
	BundleID        string
	SourceKind      prodcap.SourceKind
	URI             string
	Title           string
	SnapshotBlobSHA string
	ContentHash     string
	Tainted         bool
	FetchedAt       time.Time
}

// NoteRecord is a structured claim extracted from a persisted tainted source.
type NoteRecord struct {
	ID             string
	AccountID      string
	BundleID       string
	SourceID       string
	SubQuestionIdx int
	Claim          string
	Excerpt        string
	Confidence     prodcap.NoteConfidence
	CreatedAt      time.Time
}

// Store persists research_bundles, gatherer_sources, and gatherer_notes with
// strict tenant isolation (`ports.RequireAccount`).
type Store interface {
	PutBundle(ctx context.Context, b prodcap.ResearchBundleView) error
	GetBundle(ctx context.Context, bundleID string) (prodcap.ResearchBundleView, error)
	PutSource(ctx context.Context, s SourceRecord) error
	ListSources(ctx context.Context, bundleID string) ([]SourceRecord, error)
	PutNote(ctx context.Context, n NoteRecord) error
	ListNotes(ctx context.Context, bundleID string) ([]NoteRecord, error)
}

// Config configures a Gatherer Service instance.
type Config struct {
	Store               Store
	Blobs               ports.Blobs
	Clock               ports.Clock
	TaintTracker        *taint.Tracker
	Policy              ports.Policy
	PolicyAudit         engine.AuditWriter
	Decomposer          Decomposer
	Fetchers            []SourceFetcher
	Events              EventPublisher
	Bus                 ports.Bus
	DeviceID            string
	Scrubber            ports.SecretScrubber
	Logger              *slog.Logger
	MaxParallel         int
	MaxSourcesPerBundle int
	MaxSnapshotBytes    int
	MaxSubQuestions     int
	// AutoCompile compiles the requested ArtifactFormat deliverable automatically
	// at the end of StartBundle when true (default true when nil).
	AutoCompile *bool
}

// --- MemoryStore (tenant-isolated in-memory Store for pure-port tests & defaults) ---

// MemoryStore is a concurrency-safe, tenant-scoped in-memory Store.
type MemoryStore struct {
	mu      sync.RWMutex
	bundles map[string]prodcap.ResearchBundleView
	sources map[string][]SourceRecord
	notes   map[string][]NoteRecord
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore constructs an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		bundles: make(map[string]prodcap.ResearchBundleView),
		sources: make(map[string][]SourceRecord),
		notes:   make(map[string][]NoteRecord),
	}
}

func (m *MemoryStore) PutBundle(ctx context.Context, b prodcap.ResearchBundleView) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if b.AccountID != "" && b.AccountID != acct {
		return ports.ErrNotFound
	}
	b.AccountID = acct
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.bundles[b.ID]; ok && existing.AccountID != acct {
		return ports.ErrNotFound
	}
	m.bundles[b.ID] = cloneBundleView(b)
	return nil
}

func (m *MemoryStore) GetBundle(ctx context.Context, bundleID string) (prodcap.ResearchBundleView, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.ResearchBundleView{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.bundles[bundleID]
	if !ok || b.AccountID != acct {
		return prodcap.ResearchBundleView{}, ports.ErrNotFound
	}
	out := cloneBundleView(b)
	out.SourceCount = len(m.sources[bundleID])
	out.NoteCount = len(m.notes[bundleID])
	return out, nil
}

func (m *MemoryStore) PutSource(ctx context.Context, s SourceRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.bundles[s.BundleID]
	if !ok || b.AccountID != acct {
		return ports.ErrNotFound
	}
	s.AccountID = acct
	// Security invariant: fetched sources are ALWAYS marked tainted=true.
	s.Tainted = true
	list := m.sources[s.BundleID]
	for i := range list {
		if list[i].ID == s.ID {
			list[i] = s
			m.sources[s.BundleID] = list
			return nil
		}
	}
	m.sources[s.BundleID] = append(list, s)
	return nil
}

func (m *MemoryStore) ListSources(ctx context.Context, bundleID string) ([]SourceRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.bundles[bundleID]
	if !ok || b.AccountID != acct {
		return nil, ports.ErrNotFound
	}
	return slices.Clone(m.sources[bundleID]), nil
}

func (m *MemoryStore) PutNote(ctx context.Context, n NoteRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.bundles[n.BundleID]
	if !ok || b.AccountID != acct {
		return ports.ErrNotFound
	}
	n.AccountID = acct
	list := m.notes[n.BundleID]
	for i := range list {
		if list[i].ID == n.ID {
			list[i] = n
			m.notes[n.BundleID] = list
			return nil
		}
	}
	m.notes[n.BundleID] = append(list, n)
	return nil
}

func (m *MemoryStore) ListNotes(ctx context.Context, bundleID string) ([]NoteRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.bundles[bundleID]
	if !ok || b.AccountID != acct {
		return nil, ports.ErrNotFound
	}
	return slices.Clone(m.notes[bundleID]), nil
}

// --- ProdcapStore adapter over internal/store/prodcap (Postgres 17 & SQLite) ---

// ProdcapStore adapts internal/store/prodcap repositories to the Gatherer Store interface.
type ProdcapStore struct {
	store *storeprodcap.Store
}

var _ Store = (*ProdcapStore)(nil)

// NewProdcapStore constructs a Store backed by internal/store/prodcap.
func NewProdcapStore(s *storeprodcap.Store) *ProdcapStore {
	return &ProdcapStore{store: s}
}

func (p *ProdcapStore) PutBundle(ctx context.Context, b prodcap.ResearchBundleView) error {
	if p == nil || p.store == nil {
		return fmt.Errorf("%w: prodcap store is nil", ports.ErrInvalidInput)
	}
	subQ, err := json.Marshal(nonNilStrings(b.SubQuestions))
	if err != nil {
		return fmt.Errorf("research gatherer: marshal sub_questions: %w", err)
	}
	contras, err := json.Marshal(nonNilContradictions(b.Contradictions))
	if err != nil {
		return fmt.Errorf("research gatherer: marshal contradictions: %w", err)
	}
	row := storeprodcap.ResearchBundle{
		ID:              b.ID,
		AccountID:       b.AccountID,
		BotID:           b.BotID,
		ConversationID:  strPtrOrNil(b.ConversationID),
		RunID:           strPtrOrNil(b.RunID),
		Title:           b.Title,
		Query:           b.Query,
		Status:          string(b.Status),
		SubQuestions:    storeprodcap.JSONText(subQ),
		Contradictions:  storeprodcap.JSONText(contras),
		ArtifactBlobSHA: strPtrOrNil(b.ArtifactBlobSHA),
		ArtifactFormat:  string(b.ArtifactFormat),
		StorageTier:     string(b.StorageTier),
		CreatedAt:       b.CreatedAt.UTC(),
		UpdatedAt:       b.UpdatedAt.UTC(),
	}
	return p.store.ResearchBundles().Put(ctx, row)
}

func (p *ProdcapStore) GetBundle(ctx context.Context, bundleID string) (prodcap.ResearchBundleView, error) {
	if p == nil || p.store == nil {
		return prodcap.ResearchBundleView{}, fmt.Errorf("%w: prodcap store is nil", ports.ErrInvalidInput)
	}
	row, err := p.store.ResearchBundles().Get(ctx, bundleID)
	if err != nil {
		return prodcap.ResearchBundleView{}, err
	}
	var subQ []string
	if strings.TrimSpace(string(row.SubQuestions)) != "" {
		if err := json.Unmarshal([]byte(row.SubQuestions), &subQ); err != nil {
			return prodcap.ResearchBundleView{}, fmt.Errorf("research gatherer: decode sub_questions: %w", err)
		}
	}
	var contras []prodcap.Contradiction
	if strings.TrimSpace(string(row.Contradictions)) != "" {
		if err := json.Unmarshal([]byte(row.Contradictions), &contras); err != nil {
			return prodcap.ResearchBundleView{}, fmt.Errorf("research gatherer: decode contradictions: %w", err)
		}
	}
	srcs, _ := p.store.GathererSources().ListByBundle(ctx, bundleID)
	notes, _ := p.store.GathererNotes().ListByBundle(ctx, bundleID)
	return prodcap.ResearchBundleView{
		ID:              row.ID,
		AccountID:       row.AccountID,
		BotID:           row.BotID,
		ConversationID:  derefStr(row.ConversationID),
		RunID:           derefStr(row.RunID),
		Title:           row.Title,
		Query:           row.Query,
		Status:          prodcap.ResearchStatus(row.Status),
		SubQuestions:    nonNilStrings(subQ),
		Contradictions:  nonNilContradictions(contras),
		SourceCount:     len(srcs),
		NoteCount:       len(notes),
		ArtifactBlobSHA: derefStr(row.ArtifactBlobSHA),
		ArtifactFormat:  prodcap.ArtifactFormat(row.ArtifactFormat),
		StorageTier:     prodcap.StorageTier(row.StorageTier),
		CreatedAt:       row.CreatedAt.UTC(),
		UpdatedAt:       row.UpdatedAt.UTC(),
	}, nil
}

func (p *ProdcapStore) PutSource(ctx context.Context, s SourceRecord) error {
	if p == nil || p.store == nil {
		return fmt.Errorf("%w: prodcap store is nil", ports.ErrInvalidInput)
	}
	row := storeprodcap.GathererSource{
		ID:              s.ID,
		AccountID:       s.AccountID,
		BundleID:        s.BundleID,
		SourceKind:      string(s.SourceKind),
		URI:             s.URI,
		Title:           strPtrOrNil(s.Title),
		SnapshotBlobSHA: strPtrOrNil(s.SnapshotBlobSHA),
		ContentHash:     strPtrOrNil(s.ContentHash),
		// Security invariant: fetched sources are ALWAYS marked tainted=true.
		Tainted:   true,
		FetchedAt: s.FetchedAt.UTC(),
	}
	return p.store.GathererSources().Put(ctx, row)
}

func (p *ProdcapStore) ListSources(ctx context.Context, bundleID string) ([]SourceRecord, error) {
	if p == nil || p.store == nil {
		return nil, fmt.Errorf("%w: prodcap store is nil", ports.ErrInvalidInput)
	}
	// Verify bundle ownership first so cross-tenant lookups return ErrNotFound.
	if _, err := p.store.ResearchBundles().Get(ctx, bundleID); err != nil {
		return nil, err
	}
	rows, err := p.store.GathererSources().ListByBundle(ctx, bundleID)
	if err != nil {
		return nil, err
	}
	out := make([]SourceRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, SourceRecord{
			ID:              r.ID,
			AccountID:       r.AccountID,
			BundleID:        r.BundleID,
			SourceKind:      prodcap.SourceKind(r.SourceKind),
			URI:             r.URI,
			Title:           derefStr(r.Title),
			SnapshotBlobSHA: derefStr(r.SnapshotBlobSHA),
			ContentHash:     derefStr(r.ContentHash),
			Tainted:         r.Tainted,
			FetchedAt:       r.FetchedAt.UTC(),
		})
	}
	return out, nil
}

func (p *ProdcapStore) PutNote(ctx context.Context, n NoteRecord) error {
	if p == nil || p.store == nil {
		return fmt.Errorf("%w: prodcap store is nil", ports.ErrInvalidInput)
	}
	row := storeprodcap.GathererNote{
		ID:             n.ID,
		AccountID:      n.AccountID,
		BundleID:       n.BundleID,
		SourceID:       strPtrOrNil(n.SourceID),
		SubQuestionIdx: n.SubQuestionIdx,
		Claim:          n.Claim,
		Excerpt:        n.Excerpt,
		Confidence:     string(n.Confidence),
		CreatedAt:      n.CreatedAt.UTC(),
	}
	return p.store.GathererNotes().Put(ctx, row)
}

func (p *ProdcapStore) ListNotes(ctx context.Context, bundleID string) ([]NoteRecord, error) {
	if p == nil || p.store == nil {
		return nil, fmt.Errorf("%w: prodcap store is nil", ports.ErrInvalidInput)
	}
	if _, err := p.store.ResearchBundles().Get(ctx, bundleID); err != nil {
		return nil, err
	}
	rows, err := p.store.GathererNotes().ListByBundle(ctx, bundleID)
	if err != nil {
		return nil, err
	}
	out := make([]NoteRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, NoteRecord{
			ID:             r.ID,
			AccountID:      r.AccountID,
			BundleID:       r.BundleID,
			SourceID:       derefStr(r.SourceID),
			SubQuestionIdx: r.SubQuestionIdx,
			Claim:          r.Claim,
			Excerpt:        r.Excerpt,
			Confidence:     prodcap.NoteConfidence(r.Confidence),
			CreatedAt:      r.CreatedAt.UTC(),
		})
	}
	return out, nil
}

// --- EventPublisher adapters ---

// EventLogPublisher writes research.bundle.updated events into hugod's eventlog.Log.
type EventLogPublisher struct {
	log *eventlog.Log
}

// NewEventLogPublisher constructs an EventPublisher backed by eventlog.Log.
func NewEventLogPublisher(l *eventlog.Log) *EventLogPublisher {
	return &EventLogPublisher{log: l}
}

func (p *EventLogPublisher) PublishBundleUpdated(ctx context.Context, _ string, botID, conversationID, runID string, ev gen.ResearchBundleUpdatedEvent) error {
	if p == nil || p.log == nil {
		return nil
	}
	_, err := p.log.Append(ctx, eventlog.AppendRequest{
		BotID:          botID,
		ConversationID: conversationID,
		RunID:          runID,
		Event:          ev,
	})
	return err
}

// BusEventPublisher publishes encoded gen.EventEnvelope JSON to ports.Bus.
type BusEventPublisher struct {
	bus      ports.Bus
	deviceID string
	clock    ports.Clock
	mu       sync.Mutex
	seq      int64
}

// NewBusEventPublisher constructs an EventPublisher backed by ports.Bus.
func NewBusEventPublisher(bus ports.Bus, deviceID string, clk ports.Clock) *BusEventPublisher {
	if clk == nil {
		clk = ports.RealClock{}
	}
	if strings.TrimSpace(deviceID) == "" {
		deviceID = "research-gatherer"
	}
	return &BusEventPublisher{
		bus:      bus,
		deviceID: deviceID,
		clock:    clk,
	}
}

func (p *BusEventPublisher) PublishBundleUpdated(ctx context.Context, accountID, botID, conversationID, runID string, ev gen.ResearchBundleUpdatedEvent) error {
	if p == nil || p.bus == nil {
		return nil
	}
	p.mu.Lock()
	p.seq++
	seq := p.seq
	p.mu.Unlock()

	raw, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
		AccountID:      accountID,
		DeviceID:       p.deviceID,
		Seq:            seq,
		Fence:          1,
		At:             p.clock.Now().UTC(),
		BotID:          botID,
		ConversationID: conversationID,
		RunID:          runID,
	}, ev)
	if err != nil {
		return err
	}
	return p.bus.Publish(ctx, EventSubjectResearchBundleUpdated, raw)
}

// MultiEventPublisher fans out bundle events to all non-nil publishers.
type MultiEventPublisher []EventPublisher

func (m MultiEventPublisher) PublishBundleUpdated(ctx context.Context, accountID, botID, conversationID, runID string, ev gen.ResearchBundleUpdatedEvent) error {
	var firstErr error
	for _, pub := range m {
		if pub == nil {
			continue
		}
		if err := pub.PublishBundleUpdated(ctx, accountID, botID, conversationID, runID, ev); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// --- Helper utilities ---

func defaultPolicyEngine(tracker *taint.Tracker, audit engine.AuditWriter) *taint.Guard {
	inner := readOnlyTaintPolicy{inner: engine.New(engine.WithTaintChecker(tracker))}
	var opts []taint.GuardOption
	if audit != nil {
		opts = append(opts, taint.WithGuardAuditWriter(audit))
	}
	return taint.NewGuard(inner, tracker, opts...)
}

func cloneBundleView(b prodcap.ResearchBundleView) prodcap.ResearchBundleView {
	out := b
	out.SubQuestions = nonNilStrings(slices.Clone(b.SubQuestions))
	out.Contradictions = nonNilContradictions(slices.Clone(b.Contradictions))
	return out
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nonNilContradictions(in []prodcap.Contradiction) []prodcap.Contradiction {
	if in == nil {
		return []prodcap.Contradiction{}
	}
	return in
}

func strPtrOrNil(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
