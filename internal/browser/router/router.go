// Package router implements HUGO's hierarchical multi-backend BrowserRouter
// (CR-007 / CAP-BRW-ROUTER, D-046, D-048, DOMAIN-FLOWS.md F15).
//
// It evaluates org locked rules -> bot rules -> org unlocked rules -> bot
// policy -> org policy -> default (honoring BROWSER_DEFAULT_MODE), classifies
// mode=auto across the 3-tier Browser MCP stack, performs health-aware ordered
// failover across backend_order[], enforces the strict offline-laptop VPN /
// local-trust non-downgrade invariant, gates session opening audit-first via
// ports.Policy, records hugo.browser.route_decisions, and emits AsyncAPI
// browser.route.selected, browser.backend.failover, and browser.backend.health
// events without leaking secrets or URL query tokens.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/browser/cloudmcp"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log message for CAP-BRW-ROUTER.
	LogEvent = "brw.cap_brw_router"

	// EnvDefaultMode is the configuration key setting the fallback routing mode
	// when no org or bot routing policy exists (CONFIG-KEYS.md).
	EnvDefaultMode = "BROWSER_DEFAULT_MODE"

	// EventTopicRouteSelected is the AsyncAPI topic for browser.route.selected.
	EventTopicRouteSelected = string(gen.EventTypeBrowserRouteSelected)
	// EventTopicBackendFailover is the AsyncAPI topic for browser.backend.failover.
	EventTopicBackendFailover = string(gen.EventTypeBrowserBackendFailover)
	// EventTopicBackendHealth is the AsyncAPI topic for browser.backend.health.
	EventTopicBackendHealth = string(gen.EventTypeBrowserBackendHealth)

	// MatchedScope values recorded on RouteDecision.MatchedScope.
	ScopeOrgLockedRule = "org_locked_rule"
	ScopeBotRule       = "bot_rule"
	ScopeOrgRule       = "org_rule"
	ScopeBotPolicy     = "bot_policy"
	ScopeOrgPolicy     = "org_policy"
	ScopeDefault       = "default"

	// Repo registry names used by WireCloud on hugo-cloud's App.Repos.
	RepoNameBrowserRouter   = "browser_router"
	RepoNameBrowserBackends = "browser_backends"
	RepoNameBrowserRouting  = "browser_routing"
	RepoNameBrowserSessions = "browser_sessions"

	defaultDeviceID = "browser-router"
	tracerScopeName = "github.com/hugo-ai/hugo/internal/browser/router"
)

// Sentinel errors specific to policy enforcement during Router.Open.
var (
	// ErrPolicyDenied is returned when ports.Policy denies opening a browser session.
	ErrPolicyDenied = errors.New("browser router: policy denied browser session open")

	// ErrPolicyUnavailable is returned when Router.Open is invoked without a
	// configured ports.Policy engine (fail-closed safety invariant). It wraps
	// ErrPolicyDenied so callers checking either sentinel observe denial.
	ErrPolicyUnavailable = fmt.Errorf("%w: policy engine unavailable", ErrPolicyDenied)

	// ErrPolicyApprovalRequired is returned when ports.Policy returns ask for browser session open.
	ErrPolicyApprovalRequired = errors.New("browser router: policy requires human approval before opening browser session")
)

// SessionRecorder persists active browser session metadata into browser_sessions.
// *browserbackends.BrowserSessionRepo satisfies this interface.
type SessionRecorder interface {
	Put(ctx context.Context, item browserbackends.BrowserSessionRecord) error
}

// BackendFactory constructs or resolves a concrete ports.BrowserBackend for a
// tenant-configured BrowserBackendConfig during Router.Open.
type BackendFactory func(ctx context.Context, cfg ports.BrowserBackendConfig) (ports.BrowserBackend, error)

// EventSink receives every encoded AsyncAPI event emitted by the router.
type EventSink func(ctx context.Context, env gen.EventEnvelope, ev gen.HugoEvent)

// ResolveOptions carries optional per-call resolution overrides that remain
// subject to the hard non-downgrade invariant.
type ResolveOptions struct {
	// OfflineFallbackOverride allows a caller to propose an offline fallback
	// action (for example fallback_cloud_stealth). The router ALWAYS refuses
	// cloud downgrade for local_only rules, locked rules, and RFC 1918 / .local
	// / .internal / corporate-VPN URLs (D-046 / AC2).
	OfflineFallbackOverride ports.BrowserOfflineFallback
}

// OpenRequest configures Router.Open: route evaluation, policy check, ordered
// backend failover, event emission, and optional session persistence.
type OpenRequest struct {
	Route                   ports.RouteRequest
	Open                    ports.BrowserOpenRequest
	OfflineFallbackOverride ports.BrowserOfflineFallback
	ConversationID          string
	Fence                   int64
	PolicyMode              ports.PolicyMode
	Tainted                 bool
}

// FailoverAttempt records one failed backend open attempt before failover.
type FailoverAttempt struct {
	BackendKind ports.BrowserBackendKind
	BackendID   string
	Reason      string
	Err         error
}

// OpenResult returns the opened BrowserSession together with the concrete
// RouteDecision and any failover attempts performed.
type OpenResult struct {
	Session         ports.BrowserSession
	Decision        ports.RouteDecision
	Attempts        []FailoverAttempt
	SessionRecordID string
}

// Config configures a Router instance.
type Config struct {
	RoutingRepo       ports.BrowserRoutingRepo
	BackendConfigRepo ports.BrowserBackendConfigRepo
	Sessions          SessionRecorder
	Backends          map[ports.BrowserBackendKind]ports.BrowserBackend
	BackendFactory    BackendFactory
	Policy            ports.Policy
	Bus               ports.Bus
	EventSink         EventSink
	DeviceID          string
	DefaultMode       ports.BrowserRoutingMode
	EnvLookup         func(string) string
	Clock             ports.Clock
	Logger            *slog.Logger
	Telemetry         *telemetry.Providers
	Meter             metric.Meter
	Tracer            trace.Tracer
	FailureCooldown   time.Duration
}

// Router implements ports.BrowserRouter plus runtime session opening with
// ordered failover, policy gating, health tracking, and AsyncAPI event emission.
type Router struct {
	routing        ports.BrowserRoutingRepo
	backendConfigs ports.BrowserBackendConfigRepo
	sessions       SessionRecorder
	backendFactory BackendFactory
	policy         ports.Policy
	bus            ports.Bus
	eventSink      EventSink
	deviceID       string
	defaultMode    ports.BrowserRoutingMode
	envLookup      func(string) string
	clock          ports.Clock
	logger         *slog.Logger
	tracer         trace.Tracer
	routeDecisions telemetry.Int64Counter
	health         *healthTracker

	backendsMu sync.RWMutex
	backends   map[ports.BrowserBackendKind]ports.BrowserBackend

	seq atomic.Int64
}

var _ ports.BrowserRouter = (*Router)(nil)

// New constructs a Router from cfg with safe defaults for optional dependencies.
func New(cfg Config) *Router {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	envLookup := cfg.EnvLookup
	if envLookup == nil {
		envLookup = os.Getenv
	}
	deviceID := strings.TrimSpace(cfg.DeviceID)
	if deviceID == "" {
		deviceID = defaultDeviceID
	}

	logger := cfg.Logger
	if logger == nil && cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
		logger = cfg.Telemetry.Logger
	}
	if logger == nil {
		logger = telemetry.NewLogger("hugo-browser-router",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	tracer := cfg.Tracer
	if tracer == nil {
		if cfg.Telemetry != nil && cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer(tracerScopeName)
		} else {
			tracer = otel.Tracer(tracerScopeName)
		}
	}

	var routeDecisions telemetry.Int64Counter
	switch {
	case cfg.Meter != nil:
		routeDecisions, _ = telemetry.NewBrowserRouteDecisions(cfg.Meter)
	case cfg.Telemetry != nil && cfg.Telemetry.Instruments != nil:
		routeDecisions = cfg.Telemetry.Instruments.BrowserRouteDecisions
	case cfg.Telemetry != nil && cfg.Telemetry.MeterProvider != nil:
		routeDecisions, _ = telemetry.NewBrowserRouteDecisions(cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName))
	default:
		routeDecisions, _ = telemetry.NewBrowserRouteDecisions(noop.NewMeterProvider().Meter(telemetry.InstrumentationName))
	}

	backends := make(map[ports.BrowserBackendKind]ports.BrowserBackend, len(cfg.Backends))
	for k, b := range cfg.Backends {
		if k.Valid() && b != nil {
			backends[k] = b
		}
	}

	return &Router{
		routing:        cfg.RoutingRepo,
		backendConfigs: cfg.BackendConfigRepo,
		sessions:       cfg.Sessions,
		backendFactory: cfg.BackendFactory,
		policy:         cfg.Policy,
		bus:            cfg.Bus,
		eventSink:      cfg.EventSink,
		deviceID:       deviceID,
		defaultMode:    cfg.DefaultMode,
		envLookup:      envLookup,
		clock:          clk,
		logger:         logger,
		tracer:         tracer,
		routeDecisions: routeDecisions,
		health:         newHealthTracker(cfg.FailureCooldown),
		backends:       backends,
	}
}

// RegisterBackend registers or replaces the concrete adapter for backend.Kind().
func (r *Router) RegisterBackend(backend ports.BrowserBackend) {
	if backend == nil || !backend.Kind().Valid() {
		return
	}
	r.backendsMu.Lock()
	r.backends[backend.Kind()] = backend
	r.backendsMu.Unlock()
}

// Resolve implements ports.BrowserRouter.
// It evaluates hierarchical org/bot/domain rules, enforces the offline-laptop
// VPN/local-trust non-downgrade invariant, records hugo.browser.route_decisions,
// and returns ports.ErrHostOfflineLocalOnly when a local-only or private/VPN
// route cannot run because the paired host is offline.
func (r *Router) Resolve(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	return r.ResolveWithOptions(ctx, req, ResolveOptions{})
}

// ResolveWithOptions evaluates routing like Resolve while honoring optional
// caller hints that remain strictly bounded by the D-046 non-downgrade invariant.
func (r *Router) ResolveWithOptions(ctx context.Context, req ports.RouteRequest, opts ResolveOptions) (ports.RouteDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := r.tracer.Start(ctx, "browser.router.resolve")
	defer span.End()

	dec, siteOrigin, err := r.evaluate(ctx, req, opts)
	if err != nil {
		outcome := classifyErrorOutcome(err)
		r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, outcome)
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
		r.logRouteDecision(ctx, req, dec, "", outcome)
		return ports.RouteDecision{}, err
	}

	if dec.OfflineAction == ports.BrowserOfflineQueueAndNotify || dec.OfflineAction == ports.BrowserOfflineFailHostOffline {
		outcome := "host_offline_local_only"
		r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, outcome)
		span.SetAttributes(
			attribute.String("tier", string(dec.Tier)),
			attribute.String("backend_kind", string(dec.BackendKind)),
			attribute.String("routing_mode", string(dec.Mode)),
			attribute.String("offline_action", string(dec.OfflineAction)),
			attribute.Bool("host_online", req.HostOnline),
		)
		span.SetStatus(codes.Error, outcome)
		r.logRouteDecision(ctx, req, dec, "", outcome)

		acct, _ := ports.AccountFromContext(ctx)
		r.emitFailoverEvent(ctx, acct, req.BotID, "", "", 0, gen.BrowserBackendFailoverEvent{
			BotID:         req.BotID,
			FromBackend:   string(dec.BackendKind),
			ToBackend:     string(dec.OfflineAction),
			Reason:        "host_offline_local_only",
			Tier:          string(dec.Tier),
			RuleID:        dec.MatchedRuleID,
			SiteOrigin:    siteOrigin,
			OfflineAction: string(dec.OfflineAction),
		})
		return dec, ports.ErrHostOfflineLocalOnly
	}

	outcome := "ok"
	if dec.OfflineAction == ports.BrowserOfflineFallbackCloudStealth {
		outcome = "offline_fallback_cloud"
	}
	r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, outcome)
	span.SetAttributes(
		attribute.String("tier", string(dec.Tier)),
		attribute.String("backend_kind", string(dec.BackendKind)),
		attribute.String("routing_mode", string(dec.Mode)),
		attribute.String("matched_scope", dec.MatchedScope),
		attribute.Bool("host_online", req.HostOnline),
	)
	r.logRouteDecision(ctx, req, dec, "", outcome)
	return dec, nil
}

// Preview implements ports.BrowserRouter.
// Unlike Resolve, Preview is a pure side-effect-free dry run: it does not emit
// failover events and returns OfflineAction inside RouteDecision without an
// offline runtime error so UIs and callers can inspect the effective decision.
func (r *Router) Preview(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	return r.PreviewWithOptions(ctx, req, ResolveOptions{})
}

// PreviewWithOptions evaluates a pure dry-run route decision with optional overrides.
func (r *Router) PreviewWithOptions(ctx context.Context, req ports.RouteRequest, opts ResolveOptions) (ports.RouteDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := r.tracer.Start(ctx, "browser.router.preview")
	defer span.End()

	dec, _, err := r.evaluate(ctx, req, opts)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, classifyErrorOutcome(err))
		return ports.RouteDecision{}, err
	}
	span.SetAttributes(
		attribute.String("tier", string(dec.Tier)),
		attribute.String("backend_kind", string(dec.BackendKind)),
		attribute.String("routing_mode", string(dec.Mode)),
		attribute.String("matched_scope", dec.MatchedScope),
	)
	return dec, nil
}

// Open resolves the route, gates dispatch audit-first through ports.Policy
// (when configured), executes health-aware ordered failover across
// RouteDecision.FallbackOrder, emits browser.backend.failover and
// browser.route.selected events, and optionally records the active session.
func (r *Router) Open(ctx context.Context, req OpenRequest) (OpenResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := r.tracer.Start(ctx, "browser.router.open")
	defer span.End()

	routeReq := req.Route
	if routeReq.BotID == "" && req.Open.BotID != "" {
		routeReq.BotID = req.Open.BotID
	}
	if routeReq.AccountID == "" && req.Open.AccountID != "" {
		routeReq.AccountID = req.Open.AccountID
	}

	dec, siteOrigin, err := r.evaluate(ctx, routeReq, ResolveOptions{
		OfflineFallbackOverride: req.OfflineFallbackOverride,
	})
	if err != nil {
		outcome := classifyErrorOutcome(err)
		r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, outcome)
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
		r.logRouteDecision(ctx, routeReq, dec, req.Open.RunID, outcome)
		return OpenResult{}, err
	}

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return OpenResult{}, err
	}

	if dec.OfflineAction == ports.BrowserOfflineQueueAndNotify || dec.OfflineAction == ports.BrowserOfflineFailHostOffline {
		r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, "host_offline_local_only")
		span.SetStatus(codes.Error, "host_offline_local_only")
		r.logRouteDecision(ctx, routeReq, dec, req.Open.RunID, "host_offline_local_only")
		r.emitFailoverEvent(ctx, acct, routeReq.BotID, req.ConversationID, req.Open.RunID, req.Fence, gen.BrowserBackendFailoverEvent{
			BotID:         routeReq.BotID,
			FromBackend:   string(dec.BackendKind),
			ToBackend:     string(dec.OfflineAction),
			Reason:        "host_offline_local_only",
			Tier:          string(dec.Tier),
			RuleID:        dec.MatchedRuleID,
			SiteOrigin:    siteOrigin,
			OfflineAction: string(dec.OfflineAction),
		})
		return OpenResult{Decision: dec}, ports.ErrHostOfflineLocalOnly
	}

	// Fail-closed policy invariant (F2): Open MUST NEVER dispatch a browser
	// session when no ports.Policy engine is configured.
	if r.policy == nil {
		r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, "policy_unavailable")
		span.RecordError(ErrPolicyUnavailable)
		span.SetStatus(codes.Error, "policy_unavailable")
		r.logRouteDecision(ctx, routeReq, dec, req.Open.RunID, "policy_unavailable")
		return OpenResult{Decision: dec}, ErrPolicyUnavailable
	}

	candidates := dec.FallbackOrder
	if len(candidates) == 0 && dec.BackendKind != "" {
		candidates = []ports.BrowserBackendKind{dec.BackendKind}
	}
	if len(candidates) == 0 {
		r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, "unavailable")
		return OpenResult{Decision: dec}, ports.ErrBackendUnavailable
	}

	cfgsByKind := r.loadTenantConfigsByKind(ctx)

	var (
		attempts []FailoverAttempt
		lastErr  error
	)

	for idx, kind := range candidates {
		if ctxErr := ctx.Err(); ctxErr != nil {
			outcome := classifyErrorOutcome(ctxErr)
			r.recordDecisionMetric(ctx, dec.Tier, kind, outcome)
			span.RecordError(ctxErr)
			span.SetStatus(codes.Error, outcome)
			return OpenResult{Decision: dec, Attempts: attempts}, ctxErr
		}

		cfg, hasCfg := cfgsByKind[kind]
		backendID := ""
		if hasCfg {
			backendID = cfg.ID
		}

		candDec := dec
		candDec.BackendKind = kind
		candDec.BackendID = backendID
		if hasCfg && cfg.RunsOn.Valid() {
			candDec.RunsOn = cfg.RunsOn
		} else {
			candDec.RunsOn = kind.DefaultRunsOn()
		}

		// Fail-closed audit-first policy gate before dispatching to each browser
		// backend candidate (F2), ensuring failover targets are also
		// policy-checked and audited against their exact browser_backend attribute.
		if err := r.enforcePolicy(ctx, acct, req, candDec, siteOrigin); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "policy_blocked")
			return OpenResult{Decision: candDec, Attempts: attempts}, err
		}

		backend, bErr := r.resolveBackend(ctx, kind, cfg, hasCfg)
		if bErr != nil {
			reason := classifyFailoverReason(bErr)
			attempts = append(attempts, FailoverAttempt{
				BackendKind: kind,
				BackendID:   backendID,
				Reason:      reason,
				Err:         bErr,
			})
			lastErr = bErr
			if idx+1 < len(candidates) {
				nextKind := candidates[idx+1]
				attemptNum := int32(idx + 1)
				r.emitFailoverEvent(ctx, acct, routeReq.BotID, req.ConversationID, req.Open.RunID, req.Fence, gen.BrowserBackendFailoverEvent{
					BotID:       routeReq.BotID,
					FromBackend: string(kind),
					ToBackend:   string(nextKind),
					Reason:      reason,
					Tier:        string(dec.Tier),
					RuleID:      dec.MatchedRuleID,
					SiteOrigin:  siteOrigin,
					Attempt:     &attemptNum,
				})
				r.recordDecisionMetric(ctx, dec.Tier, kind, "failover")
				continue
			}
			break
		}

		openReq := buildOpenRequest(acct, routeReq.BotID, siteOrigin, req.Open, candDec, cfg, hasCfg)
		sess, openErr := backend.Open(ctx, openReq)
		if openErr == nil {
			// Record healthy state transition if backend previously degraded/unhealthy.
			now := r.now()
			r.SetBackendHealth(ctx, backendID, kind, ports.BrowserBackendHealth{
				Kind:      kind,
				State:     ports.BrowserHealthHealthy,
				CheckedAt: now,
			})

			finalDec := candDec

			outcome := "ok"
			if len(attempts) > 0 {
				outcome = "failover_ok"
			}
			r.recordDecisionMetric(ctx, finalDec.Tier, finalDec.BackendKind, outcome)
			r.logRouteDecision(ctx, routeReq, finalDec, req.Open.RunID, outcome)

			// Emit canonical browser.route.selected event (strictly origin-only, zero secrets).
			lockedCopy := finalDec.Locked
			routeEv := gen.BrowserRouteSelectedEvent{
				BotID:         routeReq.BotID,
				BackendKind:   string(finalDec.BackendKind),
				BackendID:     finalDec.BackendID,
				Tier:          string(finalDec.Tier),
				RoutingMode:   string(finalDec.Mode),
				RunsOn:        string(finalDec.RunsOn),
				RuleID:        finalDec.MatchedRuleID,
				MatchedScope:  finalDec.MatchedScope,
				SiteOrigin:    siteOrigin,
				OfflineAction: string(finalDec.OfflineAction),
				Reason:        finalDec.Reason,
			}
			if lockedCopy {
				routeEv.Locked = &lockedCopy
			}
			r.publishEvent(ctx, EventTopicRouteSelected, acct, routeReq.BotID, req.ConversationID, req.Open.RunID, req.Fence, routeEv)

			sessionRecordID := r.recordSession(ctx, acct, routeReq.BotID, req.Open.RunID, siteOrigin, finalDec, sess)

			span.SetAttributes(
				attribute.String("tier", string(finalDec.Tier)),
				attribute.String("backend_kind", string(finalDec.BackendKind)),
				attribute.Int("failover_attempts", len(attempts)),
			)
			return OpenResult{
				Session:         sess,
				Decision:        finalDec,
				Attempts:        attempts,
				SessionRecordID: sessionRecordID,
			}, nil
		}

		// Security, consent, validation, or caller context cancellation/deadline
		// must fail fast without poisoning backend health or failing over.
		if ctx.Err() != nil || isNonFailoverError(openErr) {
			outcome := classifyErrorOutcome(openErr)
			r.recordDecisionMetric(ctx, dec.Tier, kind, outcome)
			span.RecordError(openErr)
			span.SetStatus(codes.Error, outcome)
			r.logRouteDecision(ctx, routeReq, candDec, req.Open.RunID, outcome)
			return OpenResult{Decision: candDec, Attempts: attempts}, openErr
		}

		// Failover-eligible transport/provider failure (429, backend timeout, unavailable, disabled).
		reason := classifyFailoverReason(openErr)
		retryAfter := extractRetryAfter(openErr)
		updatedHealth, prevHealth, transitioned := r.health.recordFailure(acct, backendID, kind, r.now(), retryAfter, reason)
		if transitioned {
			r.emitBackendHealthEvent(ctx, backendID, kind, updatedHealth, prevHealth)
		}

		attempts = append(attempts, FailoverAttempt{
			BackendKind: kind,
			BackendID:   backendID,
			Reason:      reason,
			Err:         openErr,
		})
		lastErr = openErr

		if idx+1 < len(candidates) {
			nextKind := candidates[idx+1]
			attemptNum := int32(idx + 1)
			r.emitFailoverEvent(ctx, acct, routeReq.BotID, req.ConversationID, req.Open.RunID, req.Fence, gen.BrowserBackendFailoverEvent{
				BotID:       routeReq.BotID,
				FromBackend: string(kind),
				ToBackend:   string(nextKind),
				Reason:      reason,
				Tier:        string(dec.Tier),
				RuleID:      dec.MatchedRuleID,
				SiteOrigin:  siteOrigin,
				Attempt:     &attemptNum,
			})
			r.recordDecisionMetric(ctx, dec.Tier, kind, "failover")
			r.logger.WarnContext(ctx, LogEvent,
				slog.String("account_id", acct),
				slog.String("bot_id", routeReq.BotID),
				slog.String("run_id", req.Open.RunID),
				slog.String("tier", string(dec.Tier)),
				slog.String("from_backend", string(kind)),
				slog.String("to_backend", string(nextKind)),
				slog.String("rule_id", dec.MatchedRuleID),
				slog.String("site_origin", siteOrigin),
				slog.String("reason", reason),
				slog.String("outcome", "failover"),
			)
			continue
		}
	}

	r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, "unavailable")
	span.SetStatus(codes.Error, "unavailable")
	if lastErr != nil {
		if errors.Is(lastErr, ports.ErrBackendUnavailable) {
			return OpenResult{Decision: dec, Attempts: attempts}, lastErr
		}
		return OpenResult{Decision: dec, Attempts: attempts}, fmt.Errorf("%w: %w", ports.ErrBackendUnavailable, lastErr)
	}
	return OpenResult{Decision: dec, Attempts: attempts}, ports.ErrBackendUnavailable
}

func (r *Router) evaluate(ctx context.Context, req ports.RouteRequest, opts ResolveOptions) (ports.RouteDecision, string, error) {
	if err := ctx.Err(); err != nil {
		return ports.RouteDecision{}, "", err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.RouteDecision{}, "", err
	}
	if reqAcct := strings.TrimSpace(req.AccountID); reqAcct != "" && reqAcct != acct {
		return ports.RouteDecision{}, "", ports.ErrNotFound
	}
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		return ports.RouteDecision{}, "", fmt.Errorf("%w: url is required", ports.ErrInvalidInput)
	}
	if ports.IsSensitiveBrowserURL(rawURL) {
		return ports.RouteDecision{}, SanitizeSiteOrigin(rawURL), ports.ErrSiteBlocked
	}

	u, ok := parseNormalizedURL(rawURL)
	if !ok || strings.TrimSpace(u.Hostname()) == "" {
		return ports.RouteDecision{}, "", fmt.Errorf("%w: invalid browser url", ports.ErrInvalidInput)
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	reqPath := u.Path
	siteOrigin := SanitizeSiteOrigin(rawURL)

	var (
		orgPolicy ports.BrowserRoutingPolicy
		hasOrgPol bool
		orgRules  []ports.BrowserRoutingRule
		botPolicy ports.BrowserRoutingPolicy
		hasBotPol bool
		botRules  []ports.BrowserRoutingRule
	)

	if r.routing != nil {
		p, pErr := r.routing.GetOrgPolicy(ctx)
		if pErr == nil {
			orgPolicy = p
			hasOrgPol = true
			if p.ID != "" {
				rules, rErr := r.routing.ListRules(ctx, p.ID)
				if rErr != nil && !errors.Is(rErr, ports.ErrNotFound) {
					return ports.RouteDecision{}, siteOrigin, rErr
				}
				orgRules = SortRules(rules)
			}
		} else if !errors.Is(pErr, ports.ErrNotFound) {
			return ports.RouteDecision{}, siteOrigin, pErr
		}

		if botID := strings.TrimSpace(req.BotID); botID != "" {
			bp, bErr := r.routing.GetBotPolicy(ctx, botID)
			if bErr == nil {
				botPolicy = bp
				hasBotPol = true
				if bp.ID != "" {
					rules, rErr := r.routing.ListRules(ctx, bp.ID)
					if rErr != nil && !errors.Is(rErr, ports.ErrNotFound) {
						return ports.RouteDecision{}, siteOrigin, rErr
					}
					botRules = SortRules(rules)
				}
			} else if !errors.Is(bErr, ports.ErrNotFound) {
				return ports.RouteDecision{}, siteOrigin, bErr
			}
		}
	}

	snapshotFirst := true
	screenshotMode := ports.BrowserScreenshotOnDemand
	if hasOrgPol {
		snapshotFirst = orgPolicy.SnapshotFirst
		if orgPolicy.ScreenshotMode.Valid() {
			screenshotMode = orgPolicy.ScreenshotMode
		}
	}
	if hasBotPol {
		snapshotFirst = botPolicy.SnapshotFirst
		if botPolicy.ScreenshotMode.Valid() {
			screenshotMode = botPolicy.ScreenshotMode
		}
	}

	mode := r.effectiveDefaultMode()
	var (
		backendOrder      []ports.BrowserBackendKind
		offlineFallback   = ports.BrowserOfflineQueueAndNotify
		matchedRuleID     string
		matchedPattern    string
		matchedScope      = ScopeDefault
		locked            bool
		stickyProxy       bool
		proxyCountry      string
		persistentContext bool
	)

	// Strict hierarchical precedence (F15 / D-046):
	// (a) org locked:true domain rules
	// (b) bot domain rules (ascending priority)
	// (c) org unlocked domain rules (ascending priority)
	// (d) bot override policy
	// (e) org default policy
	// (f) fallback default (honoring BROWSER_DEFAULT_MODE)
	if rule, matched := matchFirstRule(orgRules, host, reqPath, lockFilterOnlyLocked); matched {
		mode = rule.Mode
		backendOrder = rule.BackendOrder
		offlineFallback = rule.OfflineFallback
		matchedRuleID = rule.ID
		matchedPattern = rule.DomainPattern
		matchedScope = ScopeOrgLockedRule
		locked = true
		stickyProxy = rule.StickyProxy
		proxyCountry = rule.ProxyCountry
		persistentContext = rule.PersistentContext
	} else if rule, matched := matchFirstRule(botRules, host, reqPath, lockFilterAny); matched {
		mode = rule.Mode
		backendOrder = rule.BackendOrder
		offlineFallback = rule.OfflineFallback
		matchedRuleID = rule.ID
		matchedPattern = rule.DomainPattern
		matchedScope = ScopeBotRule
		stickyProxy = rule.StickyProxy
		proxyCountry = rule.ProxyCountry
		persistentContext = rule.PersistentContext
	} else if rule, matched := matchFirstRule(orgRules, host, reqPath, lockFilterOnlyUnlocked); matched {
		mode = rule.Mode
		backendOrder = rule.BackendOrder
		offlineFallback = rule.OfflineFallback
		matchedRuleID = rule.ID
		matchedPattern = rule.DomainPattern
		matchedScope = ScopeOrgRule
		stickyProxy = rule.StickyProxy
		proxyCountry = rule.ProxyCountry
		persistentContext = rule.PersistentContext
	} else if hasBotPol {
		mode = botPolicy.Mode
		backendOrder = botPolicy.BackendOrder
		offlineFallback = botPolicy.OfflineFallback
		matchedScope = ScopeBotPolicy
	} else if hasOrgPol {
		mode = orgPolicy.Mode
		backendOrder = orgPolicy.BackendOrder
		offlineFallback = orgPolicy.OfflineFallback
		matchedScope = ScopeOrgPolicy
	}

	if !mode.Valid() {
		mode = ports.BrowserRoutingModeAuto
	}
	if !offlineFallback.Valid() {
		offlineFallback = ports.BrowserOfflineQueueAndNotify
	}

	// Hard local-trust / RFC 1918 / corporate-VPN non-downgrade invariant (D-046 / AC2).
	// Compute local-trust status before applying any caller OfflineFallbackOverride
	// so an illegal caller fallback_cloud_stealth override cannot clobber a rule's
	// configured fail_host_offline action.
	isPrivate := IsPrivateLocalOrVPNHost(host) || IsPrivateLocalOrVPNPattern(matchedPattern)
	if isPrivate {
		mode = ports.BrowserRoutingModeLocalOnly
	}
	forbidCloudDowngrade := locked || isPrivate || mode == ports.BrowserRoutingModeLocalOnly
	if opts.OfflineFallbackOverride.Valid() && !locked {
		if !(forbidCloudDowngrade && opts.OfflineFallbackOverride == ports.BrowserOfflineFallbackCloudStealth) {
			offlineFallback = opts.OfflineFallbackOverride
		}
	}
	if forbidCloudDowngrade && offlineFallback == ports.BrowserOfflineFallbackCloudStealth {
		offlineFallback = ports.BrowserOfflineQueueAndNotify
	}

	tier := classifyTier(mode, req, isPrivate)

	// Apply optional PreferredBackend hint when compatible with tier and not locked.
	effectiveOrder := append([]ports.BrowserBackendKind(nil), backendOrder...)
	if !locked && req.PreferredBackend.Valid() && backendMatchesTier(req.PreferredBackend, tier, mode, isPrivate) {
		effectiveOrder = prependUniqueKind(effectiveOrder, req.PreferredBackend)
	}

	// Enforce local-only backend filter so a cloud backend can NEVER enter
	// FallbackOrder for a local_only or private/VPN route.
	if mode == ports.BrowserRoutingModeLocalOnly || isPrivate {
		effectiveOrder = filterLocalOnlyKinds(effectiveOrder)
	}

	candidates, cfgsByKind := r.selectCandidates(ctx, tier, effectiveOrder)

	dec := ports.RouteDecision{
		Tier:              tier,
		Mode:              mode,
		FallbackOrder:     candidates,
		MatchedRuleID:     matchedRuleID,
		MatchedScope:      matchedScope,
		Locked:            locked,
		SnapshotFirst:     snapshotFirst,
		ScreenshotMode:    screenshotMode,
		StickyProxy:       stickyProxy,
		ProxyCountry:      proxyCountry,
		PersistentContext: persistentContext || tier == ports.BrowserTierLocalPortal,
	}

	// Offline-laptop state machine (D-046).
	if tier == ports.BrowserTierLocalPortal && !req.HostOnline {
		forbidCloudDowngrade := mode == ports.BrowserRoutingModeLocalOnly || isPrivate || locked
		if forbidCloudDowngrade || offlineFallback != ports.BrowserOfflineFallbackCloudStealth {
			action := offlineFallback
			if !action.Valid() || action == ports.BrowserOfflineFallbackCloudStealth {
				action = ports.BrowserOfflineQueueAndNotify
			}
			dec.OfflineAction = action
			if len(candidates) > 0 {
				dec.BackendKind = candidates[0]
			} else {
				dec.BackendKind = ports.BrowserBackendPlaywrightPersistentMCP
				dec.FallbackOrder = []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightPersistentMCP}
			}
			attachBackendMeta(&dec, cfgsByKind)
			dec.Reason = "host_offline_local_only"
			return dec, siteOrigin, nil
		}

		// Non-private, non-local_only, non-locked route explicitly permitted to
		// fall back to Tier 3 cloud stealth while paired host is offline.
		dec.Tier = ports.BrowserTierCloudStealth
		dec.Mode = ports.BrowserRoutingModeCloudStealth
		dec.OfflineAction = ports.BrowserOfflineFallbackCloudStealth
		cloudCandidates, cloudCfgs := r.selectCandidates(ctx, ports.BrowserTierCloudStealth, nil)
		dec.FallbackOrder = cloudCandidates
		cfgsByKind = cloudCfgs
		candidates = cloudCandidates
		dec.Reason = "offline_fallback_cloud_stealth"
	}

	if len(candidates) == 0 {
		return dec, siteOrigin, ports.ErrBackendUnavailable
	}

	dec.BackendKind = candidates[0]
	attachBackendMeta(&dec, cfgsByKind)
	if dec.Reason == "" {
		dec.Reason = "matched_" + matchedScope
	}
	return dec, siteOrigin, nil
}

func (r *Router) effectiveDefaultMode() ports.BrowserRoutingMode {
	if r.defaultMode.Valid() {
		return r.defaultMode
	}
	if r.envLookup != nil {
		raw := strings.ToLower(strings.TrimSpace(r.envLookup(EnvDefaultMode)))
		if raw != "" {
			if candidate := ports.BrowserRoutingMode(raw); candidate.Valid() {
				return candidate
			}
		}
	}
	return ports.BrowserRoutingModeAuto
}

// classifyTier implements the 3-tier Browser MCP classifier for mode=auto and
// explicit routing modes (D-045, D-046, AC4).
func classifyTier(mode ports.BrowserRoutingMode, req ports.RouteRequest, isPrivate bool) ports.BrowserTier {
	if isPrivate {
		return ports.BrowserTierLocalPortal
	}
	switch mode {
	case ports.BrowserRoutingModeLocalOnly:
		return ports.BrowserTierLocalPortal
	case ports.BrowserRoutingModeCloudStealth:
		return ports.BrowserTierCloudStealth
	case ports.BrowserRoutingModeCloudStateless:
		return ports.BrowserTierStateless
	default:
		// mode == auto:
		// - Private/local/VPN URLs already routed to Tier 2 above.
		// - Explicit local-portal preference or attended portal origin routes to Tier 2.
		// - Explicit cloud-stealth preference or unattended stealth origin routes to Tier 3.
		// - Public research / scraping URLs default to Tier 1 stateless playwright-mcp (AC4).
		if req.PreferredBackend.Valid() {
			if t := req.PreferredBackend.DefaultTier(); t.Valid() {
				return t
			}
		}
		switch strings.ToLower(strings.TrimSpace(req.RunOrigin)) {
		case "portal", "local_portal", "attended_local":
			return ports.BrowserTierLocalPortal
		case "unattended_stealth", "cloud_stealth", "routine_stealth":
			return ports.BrowserTierCloudStealth
		default:
			return ports.BrowserTierStateless
		}
	}
}

func backendMatchesTier(kind ports.BrowserBackendKind, tier ports.BrowserTier, mode ports.BrowserRoutingMode, isPrivate bool) bool {
	if !kind.Valid() {
		return false
	}
	if mode == ports.BrowserRoutingModeLocalOnly || isPrivate {
		return isLocalHostBackend(kind)
	}
	return kind.DefaultTier() == tier
}

func isLocalHostBackend(kind ports.BrowserBackendKind) bool {
	return kind == ports.BrowserBackendPlaywrightPersistentMCP || kind == ports.BrowserBackendChromeDevToolsMCP
}

func filterLocalOnlyKinds(order []ports.BrowserBackendKind) []ports.BrowserBackendKind {
	if len(order) == 0 {
		return nil
	}
	out := make([]ports.BrowserBackendKind, 0, len(order))
	for _, k := range order {
		if isLocalHostBackend(k) {
			out = append(out, k)
		}
	}
	return out
}

func prependUniqueKind(order []ports.BrowserBackendKind, kind ports.BrowserBackendKind) []ports.BrowserBackendKind {
	out := make([]ports.BrowserBackendKind, 0, len(order)+1)
	out = append(out, kind)
	for _, existing := range order {
		if existing != kind {
			out = append(out, existing)
		}
	}
	return out
}

func defaultBackendOrderForTier(tier ports.BrowserTier) []ports.BrowserBackendKind {
	switch tier {
	case ports.BrowserTierLocalPortal:
		// Tier 2 default is playwright-persistent-mcp; chrome-devtools-mcp is
		// opt-in only and never auto-selected unless explicitly listed (D-047).
		return []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightPersistentMCP}
	case ports.BrowserTierCloudStealth:
		return []ports.BrowserBackendKind{ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP}
	default:
		return []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightMCP, ports.BrowserBackendBoxChromeDP}
	}
}

func (r *Router) selectCandidates(
	ctx context.Context,
	tier ports.BrowserTier,
	preferred []ports.BrowserBackendKind,
) ([]ports.BrowserBackendKind, map[ports.BrowserBackendKind]ports.BrowserBackendConfig) {
	order := preferred
	if len(order) == 0 {
		order = defaultBackendOrderForTier(tier)
	}

	acct, _ := ports.AccountFromContext(ctx)
	cfgsByKind := r.loadTenantConfigsByKind(ctx)
	now := r.now()

	var (
		ready    []ports.BrowserBackendKind
		degraded []ports.BrowserBackendKind
	)
	seen := make(map[ports.BrowserBackendKind]bool, len(order))

	for _, kind := range order {
		if !kind.Valid() || seen[kind] {
			continue
		}
		seen[kind] = true

		cfg, hasCfg := cfgsByKind[kind]
		backendID := ""
		if hasCfg {
			backendID = cfg.ID
			if !cfg.Enabled || cfg.Health == ports.BrowserHealthDisabled || cfg.Health == ports.BrowserHealthUnhealthy {
				continue
			}
		}

		// Consult tenant-scoped live health tracker & failure cooldowns.
		if entry, ok := r.health.get(acct, backendID, kind); ok {
			if entry.health.State == ports.BrowserHealthDisabled || entry.health.State == ports.BrowserHealthUnhealthy {
				if r.health.isInCooldown(acct, backendID, kind, now) {
					continue
				}
			}
			if entry.health.State == ports.BrowserHealthDegraded {
				if r.health.isInCooldown(acct, backendID, kind, now) {
					degraded = append(degraded, kind)
					continue
				}
			}
		}

		if hasCfg && cfg.Health == ports.BrowserHealthDegraded {
			degraded = append(degraded, kind)
			continue
		}
		ready = append(ready, kind)
	}

	// Keep declared priority order among ready backends, appending degraded
	// backends as trailing fallbacks so transient degradation still fails over
	// to healthy peers first without dropping the last-resort candidate.
	candidates := append(ready, degraded...)
	return candidates, cfgsByKind
}

func configHealthRank(cfg ports.BrowserBackendConfig) int {
	if !cfg.Enabled || cfg.Health == ports.BrowserHealthDisabled {
		return 0
	}
	switch cfg.Health {
	case ports.BrowserHealthHealthy:
		return 4
	case ports.BrowserHealthUnknown, "":
		return 3
	case ports.BrowserHealthDegraded:
		return 2
	case ports.BrowserHealthUnhealthy:
		return 1
	default:
		return 0
	}
}

func (r *Router) loadTenantConfigsByKind(ctx context.Context) map[ports.BrowserBackendKind]ports.BrowserBackendConfig {
	out := make(map[ports.BrowserBackendKind]ports.BrowserBackendConfig)
	if r.backendConfigs == nil {
		return out
	}
	cursor := ""
	for pageNum := 0; pageNum < 16; pageNum++ {
		page, err := r.backendConfigs.List(ctx, ports.ListOpts{Cursor: cursor, Limit: ports.MaxPageLimit})
		if err != nil {
			return out
		}
		for _, cfg := range page.Items {
			if existing, exists := out[cfg.Kind]; exists {
				if configHealthRank(cfg) > configHealthRank(existing) {
					out[cfg.Kind] = cfg
				}
				continue
			}
			out[cfg.Kind] = cfg
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	return out
}

func attachBackendMeta(dec *ports.RouteDecision, cfgsByKind map[ports.BrowserBackendKind]ports.BrowserBackendConfig) {
	if cfg, ok := cfgsByKind[dec.BackendKind]; ok {
		dec.BackendID = cfg.ID
		if cfg.RunsOn.Valid() {
			dec.RunsOn = cfg.RunsOn
			return
		}
	}
	dec.RunsOn = dec.BackendKind.DefaultRunsOn()
}

func (r *Router) resolveBackend(
	ctx context.Context,
	kind ports.BrowserBackendKind,
	cfg ports.BrowserBackendConfig,
	hasCfg bool,
) (ports.BrowserBackend, error) {
	r.backendsMu.RLock()
	b := r.backends[kind]
	r.backendsMu.RUnlock()
	if b != nil {
		return b, nil
	}
	if r.backendFactory != nil {
		effectiveCfg := cfg
		if !hasCfg {
			effectiveCfg.Kind = kind
			effectiveCfg.RunsOn = kind.DefaultRunsOn()
		}
		return r.backendFactory(ctx, effectiveCfg)
	}
	return nil, fmt.Errorf("%w: no adapter registered for backend %q", ports.ErrBackendUnavailable, kind)
}

func buildOpenRequest(
	accountID, botID, siteOrigin string,
	base ports.BrowserOpenRequest,
	dec ports.RouteDecision,
	cfg ports.BrowserBackendConfig,
	hasCfg bool,
) ports.BrowserOpenRequest {
	req := base
	req.AccountID = accountID
	if req.BotID == "" {
		req.BotID = botID
	}
	if req.SiteOrigin == "" {
		req.SiteOrigin = siteOrigin
	}
	if req.BackendID == "" && hasCfg {
		req.BackendID = cfg.ID
	}
	if req.EndpointURL == "" && hasCfg && cfg.EndpointURL != "" {
		req.EndpointURL = cfg.EndpointURL
	}
	if dec.StickyProxy {
		req.StickyProxy = true
	}
	if req.ProxyCountry == "" && dec.ProxyCountry != "" {
		req.ProxyCountry = dec.ProxyCountry
	}
	if dec.PersistentContext {
		req.PersistentContext = true
	}
	req.SnapshotFirst = dec.SnapshotFirst
	if req.ScreenshotMode == "" {
		req.ScreenshotMode = dec.ScreenshotMode
	}
	return req
}

func (r *Router) enforcePolicy(
	ctx context.Context,
	acct string,
	req OpenRequest,
	dec ports.RouteDecision,
	siteOrigin string,
) error {
	if r.policy == nil {
		r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, "policy_unavailable")
		return ErrPolicyUnavailable
	}
	argsJSON, _ := json.Marshal(map[string]any{
		"site_origin":  siteOrigin,
		"backend_kind": string(dec.BackendKind),
		"tier":         string(dec.Tier),
		"routing_mode": string(dec.Mode),
	})
	mode := req.PolicyMode
	if mode == "" {
		mode = ports.PolicyModeFull
	}
	polDec, err := r.policy.Decide(ctx, ports.PolicyRequest{
		AccountID:      acct,
		BotID:          req.Route.BotID,
		ConversationID: req.ConversationID,
		RunID:          req.Open.RunID,
		Origin:         req.Route.RunOrigin,
		Mode:           mode,
		Tainted:        req.Tainted,
		Call: ports.ToolCall{
			Name:      "browser_open",
			Arguments: argsJSON,
		},
		Kind:         ports.ActionKindRead,
		Site:         ExtractHost(req.Route.URL),
		Target:       siteOrigin,
		ReadOnlyHint: true,
		Metadata: map[string]string{
			"browser_backend": string(dec.BackendKind),
			"browser_tier":    string(dec.Tier),
			"routing_mode":    string(dec.Mode),
			"runs_on":         string(dec.RunsOn),
			"rule_id":         dec.MatchedRuleID,
		},
	})
	if err != nil {
		r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, "policy_error")
		return fmt.Errorf("%w: %w", ErrPolicyDenied, err)
	}
	switch polDec.Outcome {
	case ports.PolicyOutcomeAllow:
		return nil
	case ports.PolicyOutcomeAsk:
		r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, "policy_ask")
		return fmt.Errorf("%w: %s", ErrPolicyApprovalRequired, telemetry.ScrubString(polDec.Reason, false))
	default:
		r.recordDecisionMetric(ctx, dec.Tier, dec.BackendKind, "policy_denied")
		return fmt.Errorf("%w: %s", ErrPolicyDenied, telemetry.ScrubString(polDec.Reason, false))
	}
}

func (r *Router) recordSession(
	ctx context.Context,
	acct, botID, runID, siteOrigin string,
	dec ports.RouteDecision,
	sess ports.BrowserSession,
) string {
	if r.sessions == nil || dec.BackendID == "" || botID == "" || sess == nil {
		return ""
	}
	id := browserbackends.NewULID()
	rec := browserbackends.BrowserSessionRecord{
		ID:          id,
		AccountID:   acct,
		BotID:       botID,
		BackendID:   dec.BackendID,
		BackendKind: string(dec.BackendKind),
		Tier:        string(dec.Tier),
		State:       string(ports.BrowserSessionActive),
		StartedAt:   r.now(),
	}
	if runID != "" {
		rec.RunID = &runID
	}
	if siteOrigin != "" {
		rec.SiteOrigin = &siteOrigin
	}
	if rs := strings.TrimSpace(sess.RemoteSessionID()); rs != "" {
		rec.RemoteSessionID = &rs
	}
	if rc := strings.TrimSpace(sess.RemoteContextID()); rc != "" {
		rec.RemoteContextID = &rc
	}
	if err := r.sessions.Put(ctx, rec); err != nil {
		r.logger.WarnContext(ctx, LogEvent,
			slog.String("account_id", acct),
			slog.String("bot_id", botID),
			slog.String("run_id", runID),
			slog.String("backend_kind", string(dec.BackendKind)),
			slog.String("outcome", "session_record_skipped"),
		)
		return ""
	}
	return id
}

func (r *Router) emitFailoverEvent(
	ctx context.Context,
	acct, botID, convID, runID string,
	fence int64,
	ev gen.BrowserBackendFailoverEvent,
) {
	if r.bus == nil && r.eventSink == nil {
		return
	}
	r.publishEvent(ctx, EventTopicBackendFailover, acct, botID, convID, runID, fence, ev)
}

func (r *Router) publishEvent(
	ctx context.Context,
	topic, acct, botID, convID, runID string,
	fence int64,
	ev gen.HugoEvent,
) {
	env := gen.EventEnvelope{
		Type:           ev.Type(),
		AccountID:      acct,
		DeviceID:       r.deviceID,
		Seq:            r.seq.Add(1),
		Fence:          fence,
		At:             r.now(),
		BotID:          botID,
		ConversationID: convID,
		RunID:          runID,
	}
	if r.eventSink != nil {
		r.eventSink(ctx, env, ev)
	}
	if r.bus != nil {
		wire, err := gen.EncodeEventEnvelope(env, ev)
		if err != nil {
			return
		}
		_ = r.bus.Publish(ctx, topic, wire)
	}
}

func (r *Router) recordDecisionMetric(ctx context.Context, tier ports.BrowserTier, kind ports.BrowserBackendKind, outcome string) {
	t := string(tier)
	if t == "" {
		t = "unknown"
	}
	k := string(kind)
	if k == "" {
		k = "none"
	}
	r.routeDecisions.Add(ctx, 1,
		attribute.String("tier", t),
		attribute.String("backend_kind", k),
		attribute.String("outcome", outcome),
	)
}

func (r *Router) logRouteDecision(ctx context.Context, req ports.RouteRequest, dec ports.RouteDecision, runID, outcome string) {
	if r.logger == nil {
		return
	}
	acct, _ := ports.AccountFromContext(ctx)
	r.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", acct),
		slog.String("bot_id", req.BotID),
		slog.String("run_id", runID),
		slog.String("tier", string(dec.Tier)),
		slog.String("backend_kind", string(dec.BackendKind)),
		slog.String("routing_mode", string(dec.Mode)),
		slog.String("rule_id", dec.MatchedRuleID),
		slog.String("matched_scope", dec.MatchedScope),
		slog.String("site_origin", SanitizeSiteOrigin(req.URL)),
		slog.Bool("host_online", req.HostOnline),
		slog.String("offline_action", string(dec.OfflineAction)),
		slog.String("outcome", outcome),
	)
}

func (r *Router) now() time.Time {
	if r.clock != nil {
		return r.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func isNonFailoverError(err error) bool {
	return errors.Is(err, ports.ErrSiteBlocked) ||
		errors.Is(err, ports.ErrTabConsentRequired) ||
		errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) ||
		errors.Is(err, ports.ErrMissingAccount) ||
		errors.Is(err, ports.ErrInvalidInput) ||
		errors.Is(err, context.Canceled)
}

func classifyFailoverReason(err error) string {
	if err == nil {
		return "unknown"
	}
	if errors.Is(err, cloudmcp.ErrRateLimited) {
		return "rate_limited"
	}
	var pErr *cloudmcp.ProviderError
	if errors.As(err, &pErr) {
		if pErr.StatusCode == http.StatusTooManyRequests {
			return "rate_limited"
		}
		if pErr.StatusCode == http.StatusGatewayTimeout || pErr.StatusCode == http.StatusRequestTimeout {
			return "timeout"
		}
		if pErr.StatusCode >= 500 {
			return "provider_5xx"
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, ports.ErrBrowserBackendDisabled) {
		return "disabled"
	}
	if errors.Is(err, ports.ErrBackendUnavailable) {
		return "unavailable"
	}
	return "unavailable"
}

func extractRetryAfter(err error) time.Duration {
	var pErr *cloudmcp.ProviderError
	if errors.As(err, &pErr) && pErr.RetryAfter > 0 {
		return pErr.RetryAfter
	}
	type retryAfterErr interface {
		RetryAfterDuration() time.Duration
	}
	var ra retryAfterErr
	if errors.As(err, &ra) {
		return ra.RetryAfterDuration()
	}
	return 0
}

func classifyErrorOutcome(err error) string {
	switch {
	case errors.Is(err, ports.ErrSiteBlocked):
		return "site_blocked"
	case errors.Is(err, ports.ErrHostOfflineLocalOnly):
		return "host_offline_local_only"
	case errors.Is(err, ports.ErrMissingAccount):
		return "missing_account"
	case errors.Is(err, ports.ErrInvalidInput):
		return "invalid_input"
	case errors.Is(err, ports.ErrNotFound):
		return "not_found"
	case errors.Is(err, ports.ErrTabConsentRequired):
		return "tab_consent_required"
	case errors.Is(err, ports.ErrNonLoopbackDevToolsRefused):
		return "non_loopback_refused"
	case errors.Is(err, ports.ErrBackendUnavailable):
		return "unavailable"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "error"
	}
}
