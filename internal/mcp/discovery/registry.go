package discovery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	// LogEvent is the canonical structured slog event name for discovery operations.
	LogEvent = "mcp.discovery"

	registryDetectorName = "registry"
)

// RejectedCandidate captures a candidate rejected during discovery due to
// cross-origin spoofing, SSRF, insecure scheme, or malformed protocol payloads.
type RejectedCandidate struct {
	Candidate prodcap.DiscoveredCandidate `json:"candidate"`
	Reason    string                      `json:"reason"`
	Err       error                       `json:"-"`
}

// DetectionReport aggregates accepted candidates, rejected spoofed/unsafe
// candidates, and per-detector errors across one DetectAll pass.
type DetectionReport struct {
	Domain     string                        `json:"domain"`
	Candidates []prodcap.DiscoveredCandidate `json:"candidates"`
	Rejected   []RejectedCandidate           `json:"rejected,omitempty"`
	Errors     map[string]error              `json:"-"`
}

// DetailedDetector is an optional extension interface implemented by detectors
// that also surface structured rejection telemetry (e.g. spoofed cross-origin
// DNS records or SSRF attempts with origin_verified=false).
type DetailedDetector interface {
	prodcap.IntegrationDetector
	DetectDetailed(ctx context.Context, domain string) (accepted []prodcap.DiscoveredCandidate, rejected []RejectedCandidate, err error)
}

// RegistryOption configures a Registry.
type RegistryOption func(*Registry)

// WithRegistryLogger attaches a structured logger to the detector registry.
func WithRegistryLogger(logger *slog.Logger) RegistryOption {
	return func(r *Registry) {
		r.logger = logger
	}
}

// WithRegistryTracer attaches an OpenTelemetry tracer to the detector registry.
func WithRegistryTracer(tracer trace.Tracer) RegistryOption {
	return func(r *Registry) {
		if tracer != nil {
			r.tracer = tracer
		}
	}
}

// WithPerDetectorTimeout bounds how long each registered detector may execute.
func WithPerDetectorTimeout(d time.Duration) RegistryOption {
	return func(r *Registry) {
		if d > 0 {
			r.perDetectorTimeout = d
		}
	}
}

// Registry is a concurrency-safe, pluggable registry of prodcap.IntegrationDetector
// implementations. It implements prodcap.IntegrationDetector itself so callers
// (such as IntegrationRouter) can fan out across Cloud Directory, DNS,
// .well-known, and future protocols through a single port interface.
type Registry struct {
	mu                 sync.RWMutex
	order              []string
	detectors          map[string]prodcap.IntegrationDetector
	logger             *slog.Logger
	tracer             trace.Tracer
	perDetectorTimeout time.Duration
}

var _ prodcap.IntegrationDetector = (*Registry)(nil)

// NewRegistry creates a new pluggable IntegrationDetector registry.
func NewRegistry(opts ...RegistryOption) *Registry {
	r := &Registry{
		detectors:          make(map[string]prodcap.IntegrationDetector),
		tracer:             otel.Tracer(telemetry.InstrumentationName),
		perDetectorTimeout: DefaultProbeTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// Name returns the composite registry detector name.
func (r *Registry) Name() string { return registryDetectorName }

// Register adds a pluggable IntegrationDetector to the registry.
// Duplicate detector names are rejected with ports.ErrConflict.
func (r *Registry) Register(d prodcap.IntegrationDetector) error {
	if d == nil {
		return fmt.Errorf("%w: detector is nil", ports.ErrInvalidInput)
	}
	name := strings.ToLower(strings.TrimSpace(d.Name()))
	if name == "" {
		return fmt.Errorf("%w: detector name is required", ports.ErrInvalidInput)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.detectors[name]; exists {
		return fmt.Errorf("%w: detector %q already registered", ports.ErrConflict, name)
	}
	r.detectors[name] = d
	r.order = append(r.order, name)
	return nil
}

// Unregister removes a detector by name, returning true if it was present.
func (r *Registry) Unregister(name string) bool {
	key := strings.ToLower(strings.TrimSpace(name))
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.detectors[key]; !exists {
		return false
	}
	delete(r.detectors, key)
	r.order = slices.DeleteFunc(r.order, func(n string) bool { return n == key })
	return true
}

// Get looks up a registered detector by name.
func (r *Registry) Get(name string) (prodcap.IntegrationDetector, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.detectors[key]
	return d, ok
}

// Detectors returns the names of all registered detectors in deterministic
// registration order.
func (r *Registry) Detectors() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.order)
}

// Detect fans out to every registered detector and returns deduplicated,
// trust-ranked candidates implementing prodcap.IntegrationDetector.
func (r *Registry) Detect(ctx context.Context, domain string) ([]prodcap.DiscoveredCandidate, error) {
	report, err := r.DetectAll(ctx, domain)
	if err != nil {
		return nil, err
	}
	return report.Candidates, nil
}

// DetectAll executes all registered detectors for domain in deterministic
// registration order, collecting accepted candidates, rejected candidates, and
// per-detector errors. A single failing detector does not discard valid
// candidates from healthy detectors.
func (r *Registry) DetectAll(ctx context.Context, domain string) (DetectionReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return DetectionReport{}, err
	}

	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		return DetectionReport{}, err
	}

	var span trace.Span
	if r.tracer != nil {
		ctx, span = r.tracer.Start(ctx, "mcp.discovery.detect_all")
		defer span.End()
	}

	r.mu.RLock()
	snapshot := make([]struct {
		name string
		det  prodcap.IntegrationDetector
	}, 0, len(r.order))
	for _, name := range r.order {
		if d, ok := r.detectors[name]; ok {
			snapshot = append(snapshot, struct {
				name string
				det  prodcap.IntegrationDetector
			}{name: name, det: d})
		}
	}
	timeout := r.perDetectorTimeout
	r.mu.RUnlock()

	report := DetectionReport{
		Domain: normDomain,
		Errors: make(map[string]error),
	}

	var allCandidates []prodcap.DiscoveredCandidate
	for _, entry := range snapshot {
		detCtx := ctx
		var cancel context.CancelFunc
		if timeout > 0 {
			detCtx, cancel = context.WithTimeout(ctx, timeout)
		}

		var (
			cands    []prodcap.DiscoveredCandidate
			rejected []RejectedCandidate
			detErr   error
		)
		if detailed, ok := entry.det.(DetailedDetector); ok {
			cands, rejected, detErr = detailed.DetectDetailed(detCtx, normDomain)
		} else {
			cands, detErr = entry.det.Detect(detCtx, normDomain)
		}
		if cancel != nil {
			cancel()
		}

		if len(rejected) > 0 {
			report.Rejected = append(report.Rejected, rejected...)
		}
		if detErr != nil {
			report.Errors[entry.name] = detErr
			if r.logger != nil {
				r.logger.Warn(LogEvent,
					slog.String("op", "detect"),
					slog.String("detector", entry.name),
					slog.String("outcome", "error"),
					slog.String("error", detErr.Error()),
				)
			}
			continue
		}
		for _, c := range cands {
			allCandidates = append(allCandidates, cloneCandidate(c))
		}
	}

	report.Candidates = rankAndDedupeCandidates(allCandidates)

	if span != nil {
		span.SetAttributes(
			attribute.Int("detector_count", len(snapshot)),
			attribute.Int("candidate_count", len(report.Candidates)),
			attribute.Int("rejected_count", len(report.Rejected)),
			attribute.Int("error_count", len(report.Errors)),
		)
		if len(report.Errors) > 0 && len(report.Candidates) == 0 && len(report.Errors) == len(snapshot) {
			span.SetStatus(codes.Error, "all detectors failed")
		} else {
			span.SetStatus(codes.Ok, "")
		}
	}

	if r.logger != nil {
		r.logger.Info(LogEvent,
			slog.String("op", "detect_all"),
			slog.Int("detector_count", len(snapshot)),
			slog.Int("candidate_count", len(report.Candidates)),
			slog.Int("rejected_count", len(report.Rejected)),
			slog.Int("error_count", len(report.Errors)),
		)
	}

	if len(snapshot) > 0 && len(report.Candidates) == 0 && len(report.Errors) == len(snapshot) {
		errs := make([]error, 0, len(report.Errors))
		for _, entry := range snapshot {
			if e := report.Errors[entry.name]; e != nil {
				errs = append(errs, fmt.Errorf("%s: %w", entry.name, e))
			}
		}
		return report, errors.Join(errs...)
	}

	return report, nil
}

func rankAndDedupeCandidates(in []prodcap.DiscoveredCandidate) []prodcap.DiscoveredCandidate {
	if len(in) == 0 {
		return nil
	}
	sorted := make([]prodcap.DiscoveredCandidate, len(in))
	for i, c := range in {
		sorted[i] = cloneCandidate(c)
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.OriginVerified != b.OriginVerified {
			return a.OriginVerified
		}
		if ta, tb := trustTierRank(a.TrustTier), trustTierRank(b.TrustTier); ta != tb {
			return ta < tb
		}
		if pa, pb := protocolRank(a.Protocol), protocolRank(b.Protocol); pa != pb {
			return pa < pb
		}
		return a.EndpointURL < b.EndpointURL
	})

	seen := make(map[string]struct{}, len(sorted))
	out := make([]prodcap.DiscoveredCandidate, 0, len(sorted))
	for _, c := range sorted {
		key := string(c.Protocol) + "\x00" + strings.ToLower(strings.TrimRight(c.EndpointURL, "/"))
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, c)
	}
	return out
}

func trustTierRank(tier string) int {
	switch prodcap.ConnectorTrustTier(strings.ToLower(strings.TrimSpace(tier))) {
	case prodcap.TrustTierVerifiedFirstParty:
		return 0
	case prodcap.TrustTierVerifiedVendor:
		return 1
	case prodcap.TrustTierCommunity:
		return 2
	default:
		return 3
	}
}

func protocolRank(p prodcap.DiscoveryProtocol) int {
	switch p {
	case prodcap.ProtocolCloudDirectory:
		return 0
	case prodcap.ProtocolDNSTXT:
		return 1
	case prodcap.ProtocolDNSSRV:
		return 2
	case prodcap.ProtocolPoppy:
		return 3
	case prodcap.ProtocolWellKnownMCP:
		return 4
	case prodcap.ProtocolHTTPLink:
		return 5
	case prodcap.ProtocolWellKnownAgent:
		return 6
	case prodcap.ProtocolWellKnownOpenAPI:
		return 7
	default:
		return 8
	}
}

func cloneCandidate(c prodcap.DiscoveredCandidate) prodcap.DiscoveredCandidate {
	cp := c
	if c.DNSSECValid != nil {
		v := *c.DNSSECValid
		cp.DNSSECValid = &v
	}
	if len(c.Capabilities) > 0 {
		cp.Capabilities = slices.Clone(c.Capabilities)
	}
	if len(c.Metadata) > 0 {
		cp.Metadata = maps.Clone(c.Metadata)
	}
	return cp
}
