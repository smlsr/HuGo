// Package versiongate implements the CR-009 server-enforced Force-Update gate
// (D-051, docs/spec/VERSIONING.md#V11, docs/spec/DOMAIN-FLOWS.md#F23).
//
// It provides:
//   - An in-memory TTL cache (15s default, immediate invalidation on operator
//     PUT /api/v1/admin/client-version-policies/{platform} and cross-replica
//     ports.Bus fan-out) backed by pkg/ports/prodcap.VersionPolicyStore.
//   - A Chi HTTP middleware returning RFC 9457 HTTP 426 Upgrade Required
//     (`code: HUGO_FORCE_UPDATE_REQUIRED`) for outdated X-Hugo-Client-Version
//     headers while always exempting health, policy discovery, logout,
//     operator policy admin routes, and requests without X-Hugo-Client-Version.
//   - A tunnelhub.VersionGate adapter and live WebSocket 4426 eviction hook
//     that closes outdated active tunnel sessions immediately when an operator
//     raises min_supported_version.
package versiongate

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// HeaderClientVersion carries the client's build-stamped version string.
	HeaderClientVersion = "X-Hugo-Client-Version"

	// HeaderClientPlatform carries the client's platform identifier
	// (macos|windows|linux|ios|android|web|hugod).
	HeaderClientPlatform = "X-Hugo-Platform"

	// CodeForceUpdateRequired is the stable RFC 9457 problem code and WS close
	// reason emitted when a client version is below min_supported_version.
	CodeForceUpdateRequired = "HUGO_FORCE_UPDATE_REQUIRED"

	// CloseCodeForceUpdate is the private WebSocket close code (4426) sent when
	// closing outdated tunnel sessions (CR-009 D-051).
	CloseCodeForceUpdate = websocket.StatusCode(4426)

	// BusTopicPolicyChanged is the ports.Bus topic used to broadcast operator
	// client_version_policies updates across API and Hub replicas for immediate
	// cache invalidation and active WebSocket 4426 eviction.
	BusTopicPolicyChanged = "hugo.version_policy.changed"

	// EventTypeClientUpdateRequired is the CR-009 event type emitted when HTTP
	// 426 or WS close 4426 triggers a mandatory client update.
	EventTypeClientUpdateRequired = "client.update.required"

	// RepoNameGate is the App.Repos registration key for *Gate.
	RepoNameGate = "versiongate.gate"

	// DefaultCacheTTL is the default in-memory TTL for cached
	// client_version_policies lookups (CAP-UPDATE-GATE deliverable 1).
	DefaultCacheTTL = 15 * time.Second

	adminPolicyPrefix        = "/api/v1/admin/client-version-policies"
	maxRemotePolicyBodyBytes = 64 << 10
)

// PolicyFetcher retrieves a single platform's active ClientVersionPolicy from
// an upstream source when no local Postgres store is attached (for example,
// hugo-cloud RoleHub querying RoleAPI's public /api/v1/client/version-policy).
type PolicyFetcher interface {
	FetchPolicy(ctx context.Context, platform prodcap.Platform) (prodcap.ClientVersionPolicy, error)
}

// HTTPPolicyFetcher fetches GET <BaseURL>/api/v1/client/version-policy?platform=<p>.
type HTTPPolicyFetcher struct {
	BaseURL string
	Client  *http.Client
}

// FetchPolicy retrieves platform's version policy from hugo-cloud's public
// version-policy endpoint.
func (f *HTTPPolicyFetcher) FetchPolicy(ctx context.Context, platform prodcap.Platform) (prodcap.ClientVersionPolicy, error) {
	if f == nil {
		return prodcap.ClientVersionPolicy{}, errors.New("versiongate: nil http policy fetcher")
	}
	base := strings.TrimRight(strings.TrimSpace(f.BaseURL), "/")
	if base == "" {
		return prodcap.ClientVersionPolicy{}, errors.New("versiongate: policy api base url is empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint := base + "/api/v1/client/version-policy?platform=" + url.QueryEscape(string(platform))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return prodcap.ClientVersionPolicy{}, err
	}
	req.Header.Set("Accept", "application/json")

	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return prodcap.ClientVersionPolicy{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return prodcap.ClientVersionPolicy{}, ports.ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return prodcap.ClientVersionPolicy{}, fmt.Errorf("versiongate: unexpected status %d fetching policy", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRemotePolicyBodyBytes))
	if err != nil {
		return prodcap.ClientVersionPolicy{}, err
	}
	var pol prodcap.ClientVersionPolicy
	if err := json.Unmarshal(body, &pol); err != nil {
		return prodcap.ClientVersionPolicy{}, fmt.Errorf("versiongate: decode remote policy: %w", err)
	}
	if pol.Platform == "" {
		pol.Platform = platform
	}
	return pol, nil
}

// SessionEvictor evicts active WebSocket tunnel sessions whose reported version
// falls strictly below minSupportedVersion with close code 4426.
// *internal/tunnel/hub.Hub satisfies this interface directly.
type SessionEvictor interface {
	EvictOutdatedSessions(ctx context.Context, platform prodcap.Platform, minSupportedVersion string) (int, error)
}

// ForceUpdateProblem is the RFC 9457 application/problem+json response returned
// with HTTP 426 Upgrade Required when a client fails version policy enforcement.
type ForceUpdateProblem struct {
	Type                string `json:"type"`
	Title               string `json:"title"`
	Status              int    `json:"status"`
	Code                string `json:"code"`
	Detail              string `json:"detail"`
	Platform            string `json:"platform,omitempty"`
	CurrentVersion      string `json:"current_version,omitempty"`
	MinSupportedVersion string `json:"min_supported_version"`
	RecommendedVersion  string `json:"recommended_version,omitempty"`
	UpdateURL           string `json:"update_url"`
	ReleaseNotesURL     string `json:"release_notes_url,omitempty"`
	Message             string `json:"message,omitempty"`
	TraceID             string `json:"trace_id,omitempty"`
}

// PolicyChangedMessage is broadcast over ports.Bus on BusTopicPolicyChanged
// whenever an operator updates a platform's client version policy.
type PolicyChangedMessage struct {
	Platform            prodcap.Platform `json:"platform"`
	MinSupportedVersion string           `json:"min_supported_version"`
	RecommendedVersion  string           `json:"recommended_version,omitempty"`
	ForceUpdate         bool             `json:"force_update"`
	UpdateURL           string           `json:"update_url,omitempty"`
	ReleaseNotesURL     string           `json:"release_notes_url,omitempty"`
	Message             string           `json:"message,omitempty"`
	UpdatedAt           time.Time        `json:"updated_at"`
}

// ClientUpdateRequiredEvent is published to ports.Bus on
// EventTypeClientUpdateRequired whenever HTTP 426 or WS 4426 enforces an update.
type ClientUpdateRequiredEvent struct {
	Type string                   `json:"type"`
	At   time.Time                `json:"at"`
	Data ClientUpdateRequiredData `json:"data"`
}

// ClientUpdateRequiredData carries non-secret update metadata (docs/spec/EVENTS.md).
type ClientUpdateRequiredData struct {
	Platform            prodcap.Platform `json:"platform"`
	CurrentVersion      string           `json:"current_version"`
	MinSupportedVersion string           `json:"min_supported_version"`
	RecommendedVersion  string           `json:"recommended_version,omitempty"`
	UpdateURL           string           `json:"update_url,omitempty"`
	ReleaseNotesURL     string           `json:"release_notes_url,omitempty"`
	Message             string           `json:"message,omitempty"`
	Transport           string           `json:"transport"`
	EvictedSessions     int              `json:"evicted_sessions,omitempty"`
}

// Config configures a versiongate Gate.
type Config struct {
	// Store directly provides client_version_policies persistence.
	Store prodcap.VersionPolicyStore

	// StoreLookup lazily resolves a VersionPolicyStore (used by WireApp when
	// store registration order varies).
	StoreLookup func() prodcap.VersionPolicyStore

	// PolicyFetcher optionally fetches policies from an upstream endpoint when
	// no local VersionPolicyStore is available (e.g. RoleHub pods without Postgres).
	PolicyFetcher PolicyFetcher

	// PolicyFetcherLookup lazily resolves a PolicyFetcher.
	PolicyFetcherLookup func() PolicyFetcher

	// InitialPolicies optionally seeds the in-memory policy cache at startup
	// (retained across TTL expirations on storeless RoleHub replicas until
	// updated by a bus PolicyChangedMessage or remote fetch).
	InitialPolicies []prodcap.ClientVersionPolicy

	// Bus directly provides cross-replica pub/sub for cache invalidation,
	// hub WS eviction, and client.update.required event emission.
	Bus ports.Bus

	// BusLookup lazily resolves a ports.Bus.
	BusLookup func() ports.Bus

	// Evictor directly evicts outdated active WebSocket sessions (4426).
	Evictor SessionEvictor

	// EvictorLookup lazily resolves a SessionEvictor (e.g. *tunnelhub.Hub).
	EvictorLookup func() SessionEvictor

	// Clock supplies time for cache TTL expiration and event timestamps.
	// Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Logger receives structured inf.cap_update_gate log records.
	Logger *slog.Logger

	// Telemetry optionally supplies OTel providers for tracing.
	Telemetry *telemetry.Providers

	// CacheTTL sets the in-memory policy cache TTL. Defaults to DefaultCacheTTL (15s).
	CacheTTL time.Duration

	// Env is the deployment environment (local, dev, ci, staging, prod).
	// Used for 0.0.0.0.dev local exemption (V11) and default enforcement toggle.
	Env string

	// Enforce explicitly enables or disables enforcement when non-nil.
	// When nil and EnforceLookup is nil, defaults to true in staging/prod and
	// false in local/dev/ci.
	Enforce *bool

	// EnforceLookup optionally resolves enforcement dynamically per request.
	EnforceLookup func(ctx context.Context) bool
}

type cachedPolicy struct {
	policy             prodcap.ClientVersionPolicy
	found              bool
	expiresAt          time.Time
	retainWithoutStore bool
}

// Gate enforces CR-009 client version policies across HTTP APIs (426) and
// WebSocket tunnel connections (4426) with an in-memory TTL cache and immediate
// invalidation on operator policy updates.
type Gate struct {
	store               prodcap.VersionPolicyStore
	storeLookup         func() prodcap.VersionPolicyStore
	policyFetcher       PolicyFetcher
	policyFetcherLookup func() PolicyFetcher
	bus                 ports.Bus
	busLookup           func() ports.Bus
	evictor             SessionEvictor
	evictorLookup       func() SessionEvictor
	clock               ports.Clock
	logger              *slog.Logger
	tracer              trace.Tracer
	cacheTTL            time.Duration
	env                 string

	enforceStatic  atomic.Bool
	hasStaticForce atomic.Bool
	enforceLookup  func(ctx context.Context) bool

	cacheMu sync.RWMutex
	cache   map[prodcap.Platform]cachedPolicy
}

// New constructs a Gate with defaults applied.
func New(cfg Config) *Gate {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	env := strings.ToLower(strings.TrimSpace(cfg.Env))
	if env == "" {
		env = "local"
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	var tracer trace.Tracer
	if cfg.Telemetry != nil && cfg.Telemetry.TracerProvider != nil {
		tracer = cfg.Telemetry.TracerProvider.Tracer("hugo/versiongate")
	}

	g := &Gate{
		store:               cfg.Store,
		storeLookup:         cfg.StoreLookup,
		policyFetcher:       cfg.PolicyFetcher,
		policyFetcherLookup: cfg.PolicyFetcherLookup,
		bus:                 cfg.Bus,
		busLookup:           cfg.BusLookup,
		evictor:             cfg.Evictor,
		evictorLookup:       cfg.EvictorLookup,
		clock:               clk,
		logger:              logger,
		tracer:              tracer,
		cacheTTL:            ttl,
		env:                 env,
		enforceLookup:       cfg.EnforceLookup,
		cache:               make(map[prodcap.Platform]cachedPolicy, len(prodcap.AllPlatforms)),
	}
	if cfg.Enforce != nil {
		g.hasStaticForce.Store(true)
		g.enforceStatic.Store(*cfg.Enforce)
	} else {
		g.enforceStatic.Store(defaultEnforceForEnv(env))
	}
	now := clk.Now().UTC()
	for _, pol := range cfg.InitialPolicies {
		normPol, ok := normalizeAndValidatePolicy(pol)
		if !ok {
			g.logEvent(context.Background(), slog.LevelWarn, pol.Platform, "initial_policy_ignored", "invalid_policy_version")
			continue
		}
		g.cache[normPol.Platform] = cachedPolicy{
			policy:             normPol,
			found:              true,
			expiresAt:          now.Add(ttl),
			retainWithoutStore: true,
		}
	}
	return g
}

// SetPolicy directly populates or replaces a platform's cached policy in memory.
// On storeless replicas (such as RoleHub pods without Postgres), policies set
// via SetPolicy or PolicyChangedMessage are retained across CacheTTL until
// updated or invalidated. Invalid policy configurations are rejected and logged
// without poisoning the cache.
func (g *Gate) SetPolicy(policy prodcap.ClientVersionPolicy) {
	if g == nil {
		return
	}
	normPol, ok := normalizeAndValidatePolicy(policy)
	if !ok {
		g.logEvent(context.Background(), slog.LevelWarn, policy.Platform, "set_policy_ignored", "invalid_policy_version")
		return
	}
	now := g.clock.Now().UTC()
	g.cacheMu.Lock()
	g.cache[normPol.Platform] = cachedPolicy{
		policy:             normPol,
		found:              true,
		expiresAt:          now.Add(g.cacheTTL),
		retainWithoutStore: true,
	}
	g.cacheMu.Unlock()
}

// SetEnforce updates the static enforcement toggle at runtime (useful in tests
// and operator hot toggles).
func (g *Gate) SetEnforce(enabled bool) {
	if g == nil {
		return
	}
	g.enforceStatic.Store(enabled)
	g.hasStaticForce.Store(true)
}

// IsEnforced reports whether version-gate enforcement is currently active.
func (g *Gate) IsEnforced(ctx context.Context) bool {
	if g == nil {
		return false
	}
	if g.hasStaticForce.Load() {
		return g.enforceStatic.Load()
	}
	if g.enforceLookup != nil {
		return g.enforceLookup(ctx)
	}
	return g.enforceStatic.Load()
}

// CacheTTL returns the configured in-memory policy cache TTL.
func (g *Gate) CacheTTL() time.Duration {
	if g == nil {
		return DefaultCacheTTL
	}
	return g.cacheTTL
}

// Invalidate removes a single platform's cached policy immediately.
func (g *Gate) Invalidate(platform prodcap.Platform) {
	if g == nil || !platform.Valid() {
		return
	}
	g.cacheMu.Lock()
	delete(g.cache, platform)
	g.cacheMu.Unlock()
}

// InvalidateAll clears every cached platform policy immediately.
func (g *Gate) InvalidateAll() {
	if g == nil {
		return
	}
	g.cacheMu.Lock()
	clear(g.cache)
	g.cacheMu.Unlock()
}

// Evaluate checks clientVersion against the cached policy for platform.
// It satisfies internal/tunnel/hub.VersionGate directly.
func (g *Gate) Evaluate(ctx context.Context, platform prodcap.Platform, clientVersion string) (prodcap.ClientVersionEvaluation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rawVersion := strings.TrimSpace(clientVersion)
	if g == nil || !g.IsEnforced(ctx) || rawVersion == "" {
		return prodcap.ClientVersionEvaluation{
			Platform:      platform,
			ClientVersion: rawVersion,
			Status:        prodcap.VersionOK,
		}, nil
	}
	if !platform.Valid() {
		return prodcap.ClientVersionEvaluation{
			Platform:      platform,
			ClientVersion: rawVersion,
			Status:        prodcap.VersionOK,
		}, nil
	}

	pol, found, err := g.getPolicyCached(ctx, platform)
	if err != nil {
		return prodcap.ClientVersionEvaluation{}, err
	}
	if !found {
		return prodcap.ClientVersionEvaluation{
			Platform:      platform,
			ClientVersion: rawVersion,
			Status:        prodcap.VersionOK,
		}, nil
	}

	normPol, ok := normalizeAndValidatePolicy(pol)
	if !ok {
		// Malformed server policy configuration must never fail closed as a
		// client ErrInvalidInput and lock out compliant clients.
		g.logEvent(ctx, slog.LevelWarn, platform, "policy_config_error", "invalid_policy_version")
		return prodcap.ClientVersionEvaluation{}, errors.New("versiongate: invalid policy version configuration")
	}

	// VERSIONING.md V11: 0.0.0.0.dev is exempt ONLY when HUGO_ENV=local and force_update=false.
	if isDevZeroVersion(rawVersion) && strings.EqualFold(g.env, "local") && !normPol.ForceUpdate {
		return prodcap.ClientVersionEvaluation{
			Platform:            platform,
			ClientVersion:       rawVersion,
			Status:              prodcap.VersionOK,
			MinSupportedVersion: normPol.MinSupportedVersion,
			RecommendedVersion:  normPol.RecommendedVersion,
			UpdateURL:           normPol.UpdateURL,
			ReleaseNotesURL:     normPol.ReleaseNotesURL,
			Message:             normPol.Message,
		}, nil
	}

	effectiveMin := effectiveRequiredVersion(normPol.MinSupportedVersion, normPol.RecommendedVersion, normPol.ForceUpdate)
	normalized := normalizePolicyVersion(rawVersion)
	if _, err := prodcap.CompareVersions(normalized, normalized); err != nil {
		// Client supplied a malformed X-Hugo-Client-Version: fail closed with 426 / ErrInvalidInput.
		return prodcap.ClientVersionEvaluation{
			Platform:            platform,
			ClientVersion:       rawVersion,
			Status:              prodcap.VersionUpdateRequired,
			ForceUpdate:         true,
			MinSupportedVersion: effectiveMin,
			RecommendedVersion:  normPol.RecommendedVersion,
			UpdateURL:           normPol.UpdateURL,
			ReleaseNotesURL:     normPol.ReleaseNotesURL,
			Message:             normPol.Message,
		}, fmt.Errorf("%w: invalid client version %q", ports.ErrInvalidInput, rawVersion)
	}

	eval, evalErr := prodcap.EvaluatePolicy(normPol, normalized)
	if evalErr != nil {
		return prodcap.ClientVersionEvaluation{}, fmt.Errorf("versiongate: evaluate policy: %v", evalErr)
	}
	eval.ClientVersion = rawVersion
	if effectiveMin != "" {
		eval.MinSupportedVersion = effectiveMin
	}
	return eval, nil
}

// Middleware returns a Chi-compatible HTTP middleware enforcing CR-009 version
// policies on every non-exempt route carrying X-Hugo-Client-Version, and
// immediately invalidating cached policies + triggering WS 4426 eviction when
// an operator PUT to /api/v1/admin/client-version-policies/{platform} succeeds.
func (g *Gate) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if g == nil || r == nil {
				next.ServeHTTP(w, r)
				return
			}

			// Always check whether this is an operator PUT on client-version-policies/{platform}
			// so we can immediately invalidate the cache and evict outdated WS clients on 2xx.
			if r.Method == http.MethodPut {
				if plat, ok := extractAdminPolicyPlatform(r); ok {
					rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
					next.ServeHTTP(rec, r)
					if rec.status >= 200 && rec.status < 300 {
						g.NotifyPolicyUpdatedFromStore(r.Context(), plat)
					}
					return
				}
			}

			if IsExemptPath(r) {
				next.ServeHTTP(w, r)
				return
			}

			if !g.IsEnforced(r.Context()) {
				next.ServeHTTP(w, r)
				return
			}

			rawVersion := strings.TrimSpace(r.Header.Get(HeaderClientVersion))
			if rawVersion == "" {
				// Requests omitting X-Hugo-Client-Version (SSO/OAuth callbacks,
				// inbound webhooks, S2S) always pass through unaffected (AC-6).
				next.ServeHTTP(w, r)
				return
			}

			platform, ok := resolveHTTPPlatform(r)
			if !ok {
				next.ServeHTTP(w, r)
				return
			}

			eval, err := g.Evaluate(r.Context(), platform, rawVersion)
			if err != nil && !errors.Is(err, ports.ErrInvalidInput) {
				// Transient store error: fail open and log without secrets so a
				// temporary DB hiccup does not lock out compliant clients.
				g.logEvent(r.Context(), slog.LevelWarn, platform, "store_error", "lookup_failed")
				next.ServeHTTP(w, r)
				return
			}

			if (err != nil && errors.Is(err, ports.ErrInvalidInput)) || (eval.Status == prodcap.VersionUpdateRequired && eval.ForceUpdate) {
				g.recordBlockTrace(r.Context(), platform, "http_426")
				g.logEvent(r.Context(), slog.LevelWarn, platform, "blocked_426", CodeForceUpdateRequired)
				g.publishUpdateRequired(r.Context(), ClientUpdateRequiredData{
					Platform:            platform,
					CurrentVersion:      rawVersion,
					MinSupportedVersion: eval.MinSupportedVersion,
					RecommendedVersion:  eval.RecommendedVersion,
					UpdateURL:           eval.UpdateURL,
					ReleaseNotesURL:     eval.ReleaseNotesURL,
					Message:             eval.Message,
					Transport:           "http",
				})
				WriteForceUpdateProblem(w, r.Context(), eval, rawVersion)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// NotifyPolicyUpdated immediately refreshes the local cache with policy,
// broadcasts a cross-replica PolicyChangedMessage on ports.Bus, and evicts any
// active outdated WebSocket sessions on the local hub (WS close 4426).
func (g *Gate) NotifyPolicyUpdated(ctx context.Context, policy prodcap.ClientVersionPolicy) {
	if g == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	normPol, ok := normalizeAndValidatePolicy(policy)
	if !ok {
		g.logEvent(ctx, slog.LevelWarn, policy.Platform, "notify_policy_ignored", "invalid_policy_version")
		return
	}

	now := g.clock.Now().UTC()
	if normPol.UpdatedAt.IsZero() {
		normPol.UpdatedAt = now
	}
	g.cacheMu.Lock()
	g.cache[normPol.Platform] = cachedPolicy{
		policy:             normPol,
		found:              true,
		expiresAt:          now.Add(g.cacheTTL),
		retainWithoutStore: true,
	}
	g.cacheMu.Unlock()

	msg := PolicyChangedMessage{
		Platform:            normPol.Platform,
		MinSupportedVersion: normPol.MinSupportedVersion,
		RecommendedVersion:  normPol.RecommendedVersion,
		ForceUpdate:         normPol.ForceUpdate,
		UpdateURL:           normPol.UpdateURL,
		ReleaseNotesURL:     normPol.ReleaseNotesURL,
		Message:             normPol.Message,
		UpdatedAt:           normPol.UpdatedAt,
	}
	if bus := g.resolveBus(); bus != nil {
		if payload, err := json.Marshal(msg); err == nil {
			if pubErr := bus.Publish(ctx, BusTopicPolicyChanged, payload); pubErr != nil {
				g.logEvent(ctx, slog.LevelWarn, normPol.Platform, "bus_publish_error", "policy_changed_publish_failed")
			}
		}
	}

	g.evictOutdatedForPolicy(ctx, msg)
}

// NotifyPolicyUpdatedFromStore immediately invalidates the cached entry for
// platform, reloads the latest policy from the backing VersionPolicyStore,
// broadcasts the change on ports.Bus, and evicts outdated active WS sessions.
func (g *Gate) NotifyPolicyUpdatedFromStore(ctx context.Context, platform prodcap.Platform) {
	if g == nil || !platform.Valid() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	g.Invalidate(platform)

	store := g.resolveStore()
	if store == nil {
		return
	}
	pol, err := store.GetPolicy(ctx, platform)
	if err != nil {
		if !errors.Is(err, ports.ErrNotFound) {
			g.logEvent(ctx, slog.LevelWarn, platform, "reload_error", "post_put_reload_failed")
		}
		return
	}
	g.NotifyPolicyUpdated(ctx, pol)
}

// RunBusListener subscribes to BusTopicPolicyChanged on ports.Bus and processes
// cross-replica invalidation and active WebSocket 4426 eviction events until
// ctx is canceled. Intended for app.AddRoleRunner on RoleAPI and RoleHub.
func (g *Gate) RunBusListener(ctx context.Context) error {
	if g == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	bus := g.resolveBus()
	if bus == nil {
		<-ctx.Done()
		return nil
	}
	sub, err := bus.Subscribe(ctx, BusTopicPolicyChanged)
	if err != nil {
		return fmt.Errorf("versiongate: subscribe %s: %w", BusTopicPolicyChanged, err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-sub.Messages():
			if !ok {
				return nil
			}
			g.handlePolicyChangedPayload(ctx, msg.Payload)
		}
	}
}

func (g *Gate) handlePolicyChangedPayload(ctx context.Context, payload []byte) {
	var msg PolicyChangedMessage
	if err := json.Unmarshal(payload, &msg); err != nil || !msg.Platform.Valid() {
		g.logEvent(ctx, slog.LevelWarn, "", "bus_message_ignored", "malformed_policy_changed")
		return
	}
	appliedPol, applied := g.applyPolicyChanged(ctx, msg)
	if !applied {
		return
	}
	g.evictOutdatedForPolicy(ctx, PolicyChangedMessage{
		Platform:            appliedPol.Platform,
		MinSupportedVersion: appliedPol.MinSupportedVersion,
		RecommendedVersion:  appliedPol.RecommendedVersion,
		ForceUpdate:         appliedPol.ForceUpdate,
		UpdateURL:           appliedPol.UpdateURL,
		ReleaseNotesURL:     appliedPol.ReleaseNotesURL,
		Message:             appliedPol.Message,
		UpdatedAt:           appliedPol.UpdatedAt,
	})
}

func (g *Gate) applyPolicyChanged(ctx context.Context, msg PolicyChangedMessage) (prodcap.ClientVersionPolicy, bool) {
	if !msg.Platform.Valid() {
		return prodcap.ClientVersionPolicy{}, false
	}
	if strings.TrimSpace(msg.MinSupportedVersion) == "" {
		g.cacheMu.Lock()
		if existing, ok := g.cache[msg.Platform]; ok && existing.found &&
			!msg.UpdatedAt.IsZero() && !existing.policy.UpdatedAt.IsZero() &&
			msg.UpdatedAt.Before(existing.policy.UpdatedAt) {
			g.cacheMu.Unlock()
			return prodcap.ClientVersionPolicy{}, false
		}
		delete(g.cache, msg.Platform)
		g.cacheMu.Unlock()
		return prodcap.ClientVersionPolicy{}, false
	}
	normPol, ok := normalizeAndValidatePolicy(prodcap.ClientVersionPolicy{
		Platform:            msg.Platform,
		MinSupportedVersion: msg.MinSupportedVersion,
		RecommendedVersion:  msg.RecommendedVersion,
		ForceUpdate:         msg.ForceUpdate,
		UpdateURL:           msg.UpdateURL,
		ReleaseNotesURL:     msg.ReleaseNotesURL,
		Message:             msg.Message,
		UpdatedAt:           msg.UpdatedAt,
	})
	if !ok {
		g.logEvent(ctx, slog.LevelWarn, msg.Platform, "bus_message_ignored", "invalid_policy_version")
		return prodcap.ClientVersionPolicy{}, false
	}

	now := g.clock.Now().UTC()
	g.cacheMu.Lock()
	if existing, ok := g.cache[normPol.Platform]; ok && existing.found &&
		!normPol.UpdatedAt.IsZero() && !existing.policy.UpdatedAt.IsZero() &&
		normPol.UpdatedAt.Before(existing.policy.UpdatedAt) {
		g.cacheMu.Unlock()
		return prodcap.ClientVersionPolicy{}, false
	}
	g.cache[normPol.Platform] = cachedPolicy{
		policy:             normPol,
		found:              true,
		expiresAt:          now.Add(g.cacheTTL),
		retainWithoutStore: true,
	}
	g.cacheMu.Unlock()
	return normPol, true
}

func (g *Gate) evictOutdatedForPolicy(ctx context.Context, msg PolicyChangedMessage) {
	if !g.IsEnforced(ctx) {
		return
	}
	evictor := g.resolveEvictor()
	if evictor == nil {
		return
	}
	effectiveMin := effectiveRequiredVersion(msg.MinSupportedVersion, msg.RecommendedVersion, msg.ForceUpdate)
	threshold := normalizePolicyVersion(effectiveMin)
	if threshold == "" {
		return
	}
	evicted, err := evictor.EvictOutdatedSessions(ctx, msg.Platform, threshold)
	if err != nil {
		g.logEvent(ctx, slog.LevelWarn, msg.Platform, "ws_evict_error", "evict_outdated_failed")
		return
	}
	if evicted > 0 {
		g.recordBlockTrace(ctx, msg.Platform, "ws_4426")
		g.logEvent(ctx, slog.LevelInfo, msg.Platform, "ws_evicted_4426", CodeForceUpdateRequired)
		g.publishUpdateRequired(ctx, ClientUpdateRequiredData{
			Platform:            msg.Platform,
			CurrentVersion:      "<" + effectiveMin,
			MinSupportedVersion: effectiveMin,
			RecommendedVersion:  msg.RecommendedVersion,
			UpdateURL:           msg.UpdateURL,
			ReleaseNotesURL:     msg.ReleaseNotesURL,
			Message:             msg.Message,
			Transport:           "ws",
			EvictedSessions:     evicted,
		})
	}
}

// effectiveRequiredVersion returns the effective minimum version required to
// pass version-gate enforcement: max(minSupported, recommended) when
// forceUpdate is true, or minSupported otherwise.
func effectiveRequiredVersion(minSupported, recommended string, forceUpdate bool) string {
	minTrim := strings.TrimSpace(minSupported)
	recTrim := strings.TrimSpace(recommended)
	if !forceUpdate || recTrim == "" {
		return minTrim
	}
	if minTrim == "" {
		return recTrim
	}
	minNorm := normalizePolicyVersion(minTrim)
	recNorm := normalizePolicyVersion(recTrim)
	if cmp, err := prodcap.CompareVersions(recNorm, minNorm); err == nil && cmp > 0 {
		return recTrim
	}
	return minTrim
}

func (g *Gate) getPolicyCached(ctx context.Context, platform prodcap.Platform) (prodcap.ClientVersionPolicy, bool, error) {
	now := g.clock.Now().UTC()

	g.cacheMu.RLock()
	entry, ok := g.cache[platform]
	g.cacheMu.RUnlock()
	if ok && now.Before(entry.expiresAt) {
		return entry.policy, entry.found, nil
	}

	if store := g.resolveStore(); store != nil {
		pol, err := store.GetPolicy(ctx, platform)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				g.cacheMu.Lock()
				g.cache[platform] = cachedPolicy{
					found:     false,
					expiresAt: now.Add(g.cacheTTL),
				}
				g.cacheMu.Unlock()
				return prodcap.ClientVersionPolicy{}, false, nil
			}
			return prodcap.ClientVersionPolicy{}, false, err
		}

		normPol, ok := normalizeAndValidatePolicy(pol)
		if !ok {
			g.logEvent(ctx, slog.LevelWarn, platform, "policy_config_error", "invalid_store_policy_version")
			return prodcap.ClientVersionPolicy{}, false, errors.New("versiongate: invalid policy version configuration")
		}
		g.cacheMu.Lock()
		g.cache[platform] = cachedPolicy{
			policy:    normPol,
			found:     true,
			expiresAt: now.Add(g.cacheTTL),
		}
		g.cacheMu.Unlock()
		return normPol, true, nil
	}

	// Storeless replica (e.g. hugo-cloud RoleHub where UsesPostgres() is false):
	// fetch from remote PolicyFetcher if configured, retaining bus-pushed or
	// bootstrapped policies across transient fetch failures and TTL expirations.
	if fetcher := g.resolvePolicyFetcher(); fetcher != nil {
		pol, err := fetcher.FetchPolicy(ctx, platform)
		if err == nil {
			normPol, valid := normalizeAndValidatePolicy(pol)
			if !valid {
				g.logEvent(ctx, slog.LevelWarn, platform, "policy_config_error", "invalid_remote_policy_version")
				if ok && entry.retainWithoutStore && entry.found {
					return entry.policy, true, nil
				}
				return prodcap.ClientVersionPolicy{}, false, errors.New("versiongate: invalid remote policy version configuration")
			}
			g.cacheMu.Lock()
			if existing, hasExisting := g.cache[platform]; hasExisting && existing.found &&
				!normPol.UpdatedAt.IsZero() && !existing.policy.UpdatedAt.IsZero() &&
				normPol.UpdatedAt.Before(existing.policy.UpdatedAt) {
				res := existing.policy
				g.cacheMu.Unlock()
				return res, true, nil
			}
			g.cache[platform] = cachedPolicy{
				policy:             normPol,
				found:              true,
				expiresAt:          now.Add(g.cacheTTL),
				retainWithoutStore: true,
			}
			g.cacheMu.Unlock()
			return normPol, true, nil
		}
		if errors.Is(err, ports.ErrNotFound) {
			g.cacheMu.Lock()
			g.cache[platform] = cachedPolicy{
				found:     false,
				expiresAt: now.Add(g.cacheTTL),
			}
			g.cacheMu.Unlock()
			return prodcap.ClientVersionPolicy{}, false, nil
		}
		if ok && entry.retainWithoutStore && entry.found {
			g.logEvent(ctx, slog.LevelWarn, platform, "remote_fetch_error", "using_cached_policy")
			return entry.policy, true, nil
		}
		return prodcap.ClientVersionPolicy{}, false, err
	}

	if ok && entry.retainWithoutStore {
		return entry.policy, entry.found, nil
	}
	return prodcap.ClientVersionPolicy{}, false, nil
}

func (g *Gate) resolveStore() prodcap.VersionPolicyStore {
	if g.store != nil {
		return g.store
	}
	if g.storeLookup != nil {
		return g.storeLookup()
	}
	return nil
}

func (g *Gate) resolvePolicyFetcher() PolicyFetcher {
	if g.policyFetcher != nil {
		return g.policyFetcher
	}
	if g.policyFetcherLookup != nil {
		return g.policyFetcherLookup()
	}
	return nil
}

func (g *Gate) resolveBus() ports.Bus {
	if g.bus != nil {
		return g.bus
	}
	if g.busLookup != nil {
		return g.busLookup()
	}
	return nil
}

func (g *Gate) resolveEvictor() SessionEvictor {
	if g.evictor != nil {
		return g.evictor
	}
	if g.evictorLookup != nil {
		return g.evictorLookup()
	}
	return nil
}

func (g *Gate) publishUpdateRequired(ctx context.Context, data ClientUpdateRequiredData) {
	bus := g.resolveBus()
	if bus == nil {
		return
	}
	evt := ClientUpdateRequiredEvent{
		Type: EventTypeClientUpdateRequired,
		At:   g.clock.Now().UTC(),
		Data: data,
	}
	payload, err := json.Marshal(evt)
	if err != nil {
		return
	}
	if err := bus.Publish(ctx, EventTypeClientUpdateRequired, payload); err != nil {
		g.logEvent(ctx, slog.LevelWarn, data.Platform, "event_publish_error", "client_update_required_publish_failed")
	}
}

func (g *Gate) recordBlockTrace(ctx context.Context, platform prodcap.Platform, mode string) {
	if g.tracer != nil {
		_, span := g.tracer.Start(ctx, "versiongate.enforce")
		span.SetAttributes(
			attribute.String("platform", string(platform)),
			attribute.String("mode", mode),
			attribute.String("code", CodeForceUpdateRequired),
		)
		span.End()
	}
}

func (g *Gate) logEvent(ctx context.Context, level slog.Level, platform prodcap.Platform, outcome, reason string) {
	if g.logger == nil {
		return
	}
	g.logger.LogAttrs(ctx, level, "inf.cap_update_gate",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("platform", string(platform)),
		slog.String("outcome", outcome),
		slog.String("reason", reason),
	)
}

// WriteForceUpdateProblem writes the canonical RFC 9457 HTTP 426 Upgrade
// Required response with code HUGO_FORCE_UPDATE_REQUIRED and version headers.
func WriteForceUpdateProblem(w http.ResponseWriter, ctx context.Context, eval prodcap.ClientVersionEvaluation, currentVersion string) {
	minSupported := strings.TrimSpace(eval.MinSupportedVersion)
	if eval.ForceUpdate {
		if rec := strings.TrimSpace(eval.RecommendedVersion); rec != "" && minSupported != "" {
			curNorm := normalizePolicyVersion(currentVersion)
			minNorm := normalizePolicyVersion(minSupported)
			recNorm := normalizePolicyVersion(rec)
			if curNorm != "" && minNorm != "" && recNorm != "" {
				if cmpCur, err := prodcap.CompareVersions(curNorm, minNorm); err == nil && cmpCur >= 0 {
					if cmpRec, err := prodcap.CompareVersions(recNorm, minNorm); err == nil && cmpRec > 0 {
						minSupported = rec
					}
				}
			}
		}
	}
	body := ForceUpdateProblem{
		Type:                httpx.DefaultProblemType,
		Title:               http.StatusText(http.StatusUpgradeRequired),
		Status:              http.StatusUpgradeRequired,
		Code:                CodeForceUpdateRequired,
		Detail:              "Client build version is below minimum supported version",
		Platform:            string(eval.Platform),
		CurrentVersion:      strings.TrimSpace(currentVersion),
		MinSupportedVersion: minSupported,
		RecommendedVersion:  eval.RecommendedVersion,
		UpdateURL:           eval.UpdateURL,
		ReleaseNotesURL:     eval.ReleaseNotesURL,
		Message:             eval.Message,
		TraceID:             httpx.TraceIDFromContext(ctx),
	}
	w.Header().Set("Content-Type", httpx.ContentTypeProblemJSON)
	w.Header().Set("Cache-Control", "no-store")
	buildinfo.WriteHealthHeader(w)
	w.WriteHeader(http.StatusUpgradeRequired)
	_ = json.NewEncoder(w).Encode(body)
}

// IsExemptPath reports whether r targets a route that must never be blocked by
// HTTP 426 Upgrade Required (AC-2, AC-6, VERSIONING.md#V11, D-051):
//   - /healthz
//   - /api/v1/healthz
//   - /api/v1/client/version-policy
//   - /api/v1/auth/logout
//   - /api/v1/admin/client-version-policies and /api/v1/admin/client-version-policies/{platform}
//
// Path traversal segments ("..") and percent-encoded separators/dots are never
// treated as exempt.
func IsExemptPath(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	rawPath := r.URL.RawPath
	if rawPath == "" {
		rawPath = r.URL.Path
	}
	if hasPathTraversalOrEncodedSep(rawPath) || hasPathTraversalOrEncodedSep(r.URL.Path) {
		return false
	}
	if rawPath != r.URL.Path {
		return false
	}

	switch rawPath {
	case "/healthz",
		"/api/v1/healthz",
		"/api/v1/client/version-policy",
		"/api/v1/auth/logout",
		adminPolicyPrefix:
		return true
	}

	if strings.HasPrefix(rawPath, adminPolicyPrefix+"/") {
		rest := strings.TrimPrefix(rawPath, adminPolicyPrefix+"/")
		if rest != "" && !strings.Contains(rest, "/") {
			return true
		}
	}
	return false
}

func extractAdminPolicyPlatform(r *http.Request) (prodcap.Platform, bool) {
	if r == nil || r.URL == nil {
		return "", false
	}
	rawPath := r.URL.RawPath
	if rawPath == "" {
		rawPath = r.URL.Path
	}
	if hasPathTraversalOrEncodedSep(rawPath) || rawPath != r.URL.Path {
		return "", false
	}
	if !strings.HasPrefix(rawPath, adminPolicyPrefix+"/") {
		return "", false
	}
	seg := strings.TrimPrefix(rawPath, adminPolicyPrefix+"/")
	if seg == "" || strings.Contains(seg, "/") {
		return "", false
	}
	plat := prodcap.Platform(strings.ToLower(strings.TrimSpace(seg)))
	if !plat.Valid() {
		return "", false
	}
	return plat, true
}

func hasPathTraversalOrEncodedSep(p string) bool {
	if strings.Contains(p, "..") || strings.Contains(p, "\\") {
		return true
	}
	lower := strings.ToLower(p)
	return strings.Contains(lower, "%2e") || strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c")
}

func resolveHTTPPlatform(r *http.Request) (prodcap.Platform, bool) {
	raw := strings.ToLower(strings.TrimSpace(r.Header.Get(HeaderClientPlatform)))
	if raw != "" {
		p := prodcap.Platform(raw)
		if !p.Valid() {
			return "", false
		}
		return p, true
	}
	// When X-Hugo-Platform is omitted on an HTTP request carrying
	// X-Hugo-Client-Version, detect hugod by User-Agent prefix and otherwise
	// default to web so outdated browser/API clients cannot bypass the gate by
	// dropping X-Hugo-Platform.
	ua := strings.ToLower(strings.TrimSpace(r.Header.Get("User-Agent")))
	if strings.HasPrefix(ua, "hugod/") || ua == "hugod" {
		return prodcap.PlatformHugod, true
	}
	return prodcap.PlatformWeb, true
}

func defaultEnforceForEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "staging", "prod", "production":
		return true
	default:
		return false
	}
}

func isDevZeroVersion(raw string) bool {
	s := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "v"))
	return s == "0.0.0.0.dev"
}

// normalizeAndValidatePolicy validates a ClientVersionPolicy, defaulting an
// empty RecommendedVersion to MinSupportedVersion and normalizing 5-part HUGO
// build-stamped tuples so prodcap.EvaluatePolicy never rejects valid policies.
func normalizeAndValidatePolicy(pol prodcap.ClientVersionPolicy) (prodcap.ClientVersionPolicy, bool) {
	if !pol.Platform.Valid() {
		return prodcap.ClientVersionPolicy{}, false
	}
	minRaw := strings.TrimSpace(pol.MinSupportedVersion)
	if minRaw == "" {
		return prodcap.ClientVersionPolicy{}, false
	}
	minNorm := normalizePolicyVersion(minRaw)
	if _, err := prodcap.CompareVersions(minNorm, minNorm); err != nil {
		return prodcap.ClientVersionPolicy{}, false
	}
	recRaw := strings.TrimSpace(pol.RecommendedVersion)
	if recRaw == "" {
		recRaw = minRaw
	}
	recNorm := normalizePolicyVersion(recRaw)
	if _, err := prodcap.CompareVersions(recNorm, recNorm); err != nil {
		return prodcap.ClientVersionPolicy{}, false
	}
	pol.MinSupportedVersion = minNorm
	pol.RecommendedVersion = recNorm
	return pol, true
}

// normalizePolicyVersion converts HUGO's 5-part build version (e.g.
// "0.1.0.0.dev" or "0.2.0.42.a1b2c3d4e") to the 4-tuple numeric form accepted
// by prodcap.CompareVersions while leaving 2..4-part versions unchanged.
func normalizePolicyVersion(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	trimmed := strings.TrimPrefix(s, "v")
	if idx := strings.IndexAny(trimmed, "-+"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) == 5 {
		numericPrefix := true
		for i := 0; i < 4; i++ {
			if _, err := strconv.Atoi(parts[i]); err != nil {
				numericPrefix = false
				break
			}
		}
		if numericPrefix {
			return strings.Join(parts[:4], ".")
		}
	}
	return s
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (sr *statusRecorder) WriteHeader(code int) {
	if !sr.wroteHeader {
		sr.status = code
		sr.wroteHeader = true
	}
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(p []byte) (int, error) {
	if !sr.wroteHeader {
		sr.status = http.StatusOK
		sr.wroteHeader = true
	}
	return sr.ResponseWriter.Write(p)
}

func (sr *statusRecorder) Flush() {
	if fl, ok := sr.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (sr *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := sr.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, errors.New("versiongate: underlying ResponseWriter does not support Hijack")
}

func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}
