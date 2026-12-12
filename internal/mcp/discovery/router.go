package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	// ActionIntegrationInstall is the canonical tool/action name submitted to
	// Policy.Decide, Approvals.Await, and AuditRecorder when approving a discovered
	// digital/MCP connector (matches internal/policy/taint plugin/connector install rules).
	ActionIntegrationInstall = "mcp_connector_install"
)

// DomainPolicyRecord describes a tenant/bot per-domain routing policy evaluated
// by Router.
type DomainPolicyRecord struct {
	AccountID          string              `json:"account_id"`
	BotID              string              `json:"bot_id,omitempty"`
	Domain             string              `json:"domain"`
	Mode               prodcap.RoutingMode `json:"routing_mode"`
	DeniedConnectors   []string            `json:"denied_connectors,omitempty"`
	ApprovedConnectors []string            `json:"approved_connectors,omitempty"`
	Reason             string              `json:"reason,omitempty"`
}

// ApprovedConnector represents a connector that a tenant has explicitly approved
// and bound to a domain.
type ApprovedConnector struct {
	AccountID   string                    `json:"account_id"`
	BotID       string                    `json:"bot_id,omitempty"`
	Domain      string                    `json:"domain"`
	ConnectorID string                    `json:"connector_id"`
	EndpointURL string                    `json:"endpoint_url"`
	Protocol    prodcap.DiscoveryProtocol `json:"protocol"`
	TrustTier   string                    `json:"trust_tier"`
	ApprovedBy  string                    `json:"approved_by,omitempty"`
	ApprovedAt  time.Time                 `json:"approved_at,omitempty"`
	ExpiresAt   time.Time                 `json:"expires_at,omitempty"`
}

// DomainPolicyStore resolves tenant/bot domain policies for Router.
type DomainPolicyStore interface {
	LookupDomainPolicy(ctx context.Context, accountID, botID, domain string) (DomainPolicyRecord, bool, error)
}

// ApprovedConnectorStore reads and persists tenant-approved digital connectors.
type ApprovedConnectorStore interface {
	ListApprovedConnectors(ctx context.Context, accountID, botID, domain string) ([]ApprovedConnector, error)
	SaveApprovedConnector(ctx context.Context, conn ApprovedConnector) error
}

// DiscoveryCacheStore optionally caches raw discovered candidates with
// status="discovered" (never auto-approving them).
type DiscoveryCacheStore interface {
	RecordDiscovered(ctx context.Context, accountID string, cand prodcap.DiscoveredCandidate) error
}

// AuditRecorder is the pre-dispatch hash-chained audit contract satisfied by
// *internal/policy/audit.Recorder.
type AuditRecorder interface {
	Record(ctx context.Context, entry audit.Entry) (approvals.AuditEvent, error)
}

var _ AuditRecorder = (*audit.Recorder)(nil)

// RouterConfig configures a discovery-backed IntegrationRouter.
type RouterConfig struct {
	// Policies provides per-domain routing mode and denied_connectors[].
	Policies DomainPolicyStore
	// Approved stores explicitly approved tenant connectors per domain.
	Approved ApprovedConnectorStore
	// DiscoveryCache optionally persists discovered candidates as status="discovered".
	DiscoveryCache DiscoveryCacheStore
	// Detector runs multi-protocol discovery (typically *Registry).
	Detector prodcap.IntegrationDetector
	// DefaultMode is applied when no explicit domain policy exists (defaults to ask_on_discover).
	DefaultMode prodcap.RoutingMode
	// Policy gates connector installation via Policy.Decide (required for ApproveCandidate).
	Policy ports.Policy
	// Approvals posts human consent cards via Approvals.Await (required for ApproveCandidate).
	Approvals ports.Approvals
	// Audit writes pre-dispatch audit rows before connector approval (required, fail-closed).
	Audit AuditRecorder
	// TaintTracker optionally tracks run taint state so tainted runs are hard-blocked
	// from installing discovered connectors or mutating integration policies.
	TaintTracker *taint.Tracker
	// URLOptions validates candidate endpoint URLs before routing or installation.
	URLOptions URLValidationOptions
	Clock      ports.Clock
	Logger     *slog.Logger
	Tracer     trace.Tracer
}

// Router implements prodcap.IntegrationRouter and enforces HuGo's digital-vs-browser
// routing policy (digital_preferred, ask_on_discover, force_browser, digital_only,
// and denied_connectors[]) with zero silent auto-install of untrusted discoveries.
type Router struct {
	cfg    RouterConfig
	clock  ports.Clock
	tracer trace.Tracer
}

var _ prodcap.IntegrationRouter = (*Router)(nil)

// NewRouter constructs a Router with safe fail-closed defaults.
func NewRouter(cfg RouterConfig) *Router {
	if !cfg.DefaultMode.Valid() {
		cfg.DefaultMode = prodcap.RoutingModeAskOnDiscover
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	tr := cfg.Tracer
	if tr == nil {
		tr = otel.Tracer(telemetry.InstrumentationName)
	}
	return &Router{
		cfg:    cfg,
		clock:  clk,
		tracer: tr,
	}
}

// ResolveRoute evaluates tenant/bot policy, approved connectors, denied_connectors[],
// and multi-protocol discovery for (accountID, botID, domain).
//
// Invariants enforced:
//  1. routing_mode=force_browser ALWAYS returns RouteForceBrowser (hard-blocking digital MCP).
//  2. Any connector listed in denied_connectors[] (or wildcard "*") is hard-blocked
//     from digital dispatch, returning RouteForceBrowser (or RouteDenied under digital_only).
//  3. Approved non-denied connectors under digital_preferred/ask_on_discover/digital_only
//     return RouteDigital.
//  4. Newly discovered unapproved/untrusted candidates NEVER auto-install and NEVER
//     return RouteDigital; they return RouteAsk (or RouteDenied under digital_only).
//  5. Candidates with OriginVerified=false or SSRF/non-HTTPS URLs are ignored fail-closed.
func (r *Router) ResolveRoute(ctx context.Context, accountID, botID, domain string) (prodcap.RouteResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return prodcap.RouteResult{}, err
	}

	acct := strings.TrimSpace(accountID)
	if acct == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			acct = strings.TrimSpace(ctxAcct)
		}
	}
	if acct == "" {
		return prodcap.RouteResult{}, ports.ErrMissingAccount
	}
	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		return prodcap.RouteResult{}, err
	}

	var span trace.Span
	if r.tracer != nil {
		ctx, span = r.tracer.Start(ctx, "mcp.discovery.resolve_route")
		defer span.End()
	}

	pol, hasPol, err := r.lookupEffectivePolicy(ctx, acct, strings.TrimSpace(botID), normDomain)
	if err != nil {
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		return prodcap.RouteResult{}, err
	}
	mode := r.cfg.DefaultMode
	if hasPol && pol.Mode.Valid() {
		mode = pol.Mode
	}

	// Hard Rule 1: force_browser unconditionally blocks digital MCP and routes to Browser MCP.
	if mode == prodcap.RoutingModeForceBrowser {
		res := prodcap.RouteResult{
			Domain:   normDomain,
			Decision: prodcap.RouteForceBrowser,
			Mode:     prodcap.RoutingModeForceBrowser,
			Reason:   firstNonEmptyString(pol.Reason, "domain policy enforces force_browser; use Browser MCP"),
		}
		r.finishRouteSpan(span, res)
		return res, nil
	}

	deniedSet := normalizeConnectorSet(pol.DeniedConnectors)
	approvedList, err := r.listApproved(ctx, acct, strings.TrimSpace(botID), normDomain)
	if err != nil {
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		return prodcap.RouteResult{}, err
	}

	// Check approved connectors; enforce denied_connectors[] precedence over approvals.
	var deniedHit string
	for _, conn := range approvedList {
		if isConnectorDenied(deniedSet, conn.ConnectorID, conn.Domain, conn.EndpointURL) {
			deniedHit = conn.ConnectorID
			continue
		}
		if _, urlErr := ValidateEndpointURL(ctx, conn.EndpointURL, r.cfg.URLOptions); urlErr != nil {
			continue
		}
		res := prodcap.RouteResult{
			Domain:      normDomain,
			Decision:    prodcap.RouteDigital,
			Mode:        mode,
			ConnectorID: conn.ConnectorID,
			EndpointURL: conn.EndpointURL,
			Protocol:    conn.Protocol,
			TrustTier:   conn.TrustTier,
			Reason:      "approved digital connector",
		}
		r.finishRouteSpan(span, res)
		return res, nil
	}

	// If an approved connector existed for this domain but was denied by denied_connectors[],
	// hard-block MCP dispatch immediately (Browser MCP fallback unless digital_only).
	if deniedHit != "" || isWildcardDenied(deniedSet) {
		decision := prodcap.RouteForceBrowser
		reason := fmt.Sprintf("connector %q denied by policy; falling back to Browser MCP", firstNonEmptyString(deniedHit, "*"))
		if mode == prodcap.RoutingModeDigitalOnly {
			decision = prodcap.RouteDenied
			reason = fmt.Sprintf("connector %q denied by policy and domain enforces digital_only", firstNonEmptyString(deniedHit, "*"))
		}
		res := prodcap.RouteResult{
			Domain:      normDomain,
			Decision:    decision,
			Mode:        mode,
			ConnectorID: deniedHit,
			Reason:      reason,
		}
		r.finishRouteSpan(span, res)
		return res, nil
	}

	// No approved connector yet: run multi-protocol discovery (never silently auto-install).
	var candidates []prodcap.DiscoveredCandidate
	var deniedDiscovered bool
	if r.cfg.Detector != nil {
		rawCands, detErr := r.cfg.Detector.Detect(ctx, normDomain)
		if detErr == nil {
			for _, cand := range rawCands {
				// Defense-in-depth: never surface unverified or SSRF-invalid endpoints.
				if !cand.OriginVerified {
					continue
				}
				if _, urlErr := ValidateEndpointURL(ctx, cand.EndpointURL, r.cfg.URLOptions); urlErr != nil {
					continue
				}
				derivedID := deriveConnectorID(cand)
				if isConnectorDenied(deniedSet, derivedID, cand.Domain, cand.EndpointURL) {
					deniedDiscovered = true
					continue
				}
				candidates = append(candidates, cloneCandidate(cand))
				if r.cfg.DiscoveryCache != nil {
					_ = r.cfg.DiscoveryCache.RecordDiscovered(ctx, acct, cand)
				}
			}
		}
	}

	if len(candidates) > 0 {
		// ZERO SILENT AUTO-INSTALL: even under digital_preferred or digital_only,
		// newly discovered connectors require explicit approval + policy.Decide + audit.
		if mode == prodcap.RoutingModeDigitalOnly {
			res := prodcap.RouteResult{
				Domain:     normDomain,
				Decision:   prodcap.RouteDenied,
				Mode:       mode,
				Reason:     "digital_only domain has no approved connector; explicit approval required before dispatch",
				Candidates: candidates,
			}
			r.finishRouteSpan(span, res)
			return res, nil
		}
		res := prodcap.RouteResult{
			Domain:      normDomain,
			Decision:    prodcap.RouteAsk,
			Mode:        mode,
			EndpointURL: candidates[0].EndpointURL,
			Protocol:    candidates[0].Protocol,
			TrustTier:   candidates[0].TrustTier,
			Reason:      "discovered digital integration requires explicit approval card before install",
			Candidates:  candidates,
		}
		r.finishRouteSpan(span, res)
		return res, nil
	}

	if mode == prodcap.RoutingModeDigitalOnly {
		reason := "no approved digital connector available for digital_only domain"
		if deniedDiscovered {
			reason = "discovered connectors denied by policy on digital_only domain"
		}
		res := prodcap.RouteResult{
			Domain:   normDomain,
			Decision: prodcap.RouteDenied,
			Mode:     mode,
			Reason:   reason,
		}
		r.finishRouteSpan(span, res)
		return res, nil
	}

	reason := "no digital connector available; falling back to Browser MCP"
	if deniedDiscovered {
		reason = "discovered connector denied by policy; falling back to Browser MCP"
	}
	res := prodcap.RouteResult{
		Domain:   normDomain,
		Decision: prodcap.RouteForceBrowser,
		Mode:     mode,
		Reason:   reason,
	}
	r.finishRouteSpan(span, res)
	return res, nil
}

// InstallCandidateRequest captures all inputs required to explicitly approve
// and install a newly discovered digital/MCP connector through the consent card,
// policy.Decide, and pre-dispatch hash-chained audit gate (DOMAIN-FLOWS.md §F2, §F28, AC-3).
type InstallCandidateRequest struct {
	AccountID      string
	BotID          string
	ConversationID string
	RunID          string
	Origin         string
	PolicyMode     ports.PolicyMode
	Actor          string
	ConnectorID    string
	Candidate      prodcap.DiscoveredCandidate
}

// InstallCandidateResult reports the outcome of ApproveCandidate.
type InstallCandidateResult struct {
	Approved      bool
	Connector     ApprovedConnector
	Decision      ports.PolicyDecision
	Approval      ports.ApprovalAnswer
	AuditEventIDs []string
}

// ApproveCandidate enforces the full HUGO approval + policy.Decide + pre-dispatch
// audit invariant before installing any discovered connector:
//  1. Rejects unverified (`OriginVerified == false`) or SSRF/non-HTTPS candidates.
//  2. Rejects if domain policy is `force_browser` or connector is in `denied_connectors[]`.
//  3. Requires Policy, Approvals, Audit, and Approved store to be wired (fail-closed).
//  4. Evaluates `Policy.Decide` (propagating sticky taint from TaintTracker so
//     tainted runs are hard-blocked from installing discovered connectors).
//  5. Writes a pre-dispatch audit row for the policy decision (fail-closed on error).
//  6. Posts an explicit human consent card via `Approvals.Await` (zero silent auto-install).
//  7. Writes a pre-dispatch audit row for the consent decision BEFORE saving the
//     approved connector (fail-closed on error).
//  8. Persists the approved connector ONLY after all gates succeed.
func (r *Router) ApproveCandidate(ctx context.Context, req InstallCandidateRequest) (InstallCandidateResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return InstallCandidateResult{}, err
	}

	acct := strings.TrimSpace(req.AccountID)
	if acct == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			acct = strings.TrimSpace(ctxAcct)
		}
	}
	if acct == "" {
		return InstallCandidateResult{}, ports.ErrMissingAccount
	}
	ctx = ports.WithAccount(ctx, acct)

	normDomain, err := NormalizeDomain(req.Candidate.Domain)
	if err != nil {
		return InstallCandidateResult{}, err
	}
	if !req.Candidate.OriginVerified {
		return InstallCandidateResult{}, fmt.Errorf("%w: candidate for %q has origin_verified=false", ErrCrossOriginRejected, normDomain)
	}
	parsedURL, err := ValidateEndpointURL(ctx, req.Candidate.EndpointURL, r.cfg.URLOptions)
	if err != nil {
		return InstallCandidateResult{}, err
	}
	if !req.Candidate.Protocol.Valid() {
		return InstallCandidateResult{}, fmt.Errorf("%w: invalid candidate protocol %q", ports.ErrInvalidInput, req.Candidate.Protocol)
	}

	if r.cfg.Policy == nil {
		return InstallCandidateResult{}, fmt.Errorf("%w: policy engine is required", ErrPolicyDenied)
	}
	if r.cfg.Approvals == nil {
		return InstallCandidateResult{}, fmt.Errorf("%w: approvals consent gate is required", ErrApprovalRequired)
	}
	if r.cfg.Audit == nil {
		return InstallCandidateResult{}, ErrAuditRequired
	}
	if r.cfg.Approved == nil {
		return InstallCandidateResult{}, fmt.Errorf("%w: approved connector store is required", ports.ErrInvalidInput)
	}

	connectorID := strings.ToLower(strings.TrimSpace(req.ConnectorID))
	if connectorID == "" {
		connectorID = deriveConnectorID(req.Candidate)
	}

	// Enforce domain policy hard-blocks before even prompting.
	pol, hasPol, err := r.lookupEffectivePolicy(ctx, acct, strings.TrimSpace(req.BotID), normDomain)
	if err != nil {
		return InstallCandidateResult{}, err
	}
	if hasPol {
		if pol.Mode == prodcap.RoutingModeForceBrowser {
			return InstallCandidateResult{}, fmt.Errorf("%w: domain %q enforces force_browser", ErrPolicyDenied, normDomain)
		}
		if isConnectorDenied(normalizeConnectorSet(pol.DeniedConnectors), connectorID, normDomain, parsedURL.String()) {
			return InstallCandidateResult{}, fmt.Errorf("%w: connector %q is denied for domain %q", ErrPolicyDenied, connectorID, normDomain)
		}
	}

	argsJSON, _ := json.Marshal(map[string]any{
		"domain":          normDomain,
		"connector_id":    connectorID,
		"endpoint_url":    parsedURL.String(),
		"protocol":        string(req.Candidate.Protocol),
		"trust_tier":      req.Candidate.TrustTier,
		"origin_verified": req.Candidate.OriginVerified,
	})
	toolCall := ports.ToolCall{
		ID:        prodcapstore.NewULID(),
		Name:      ActionIntegrationInstall,
		Arguments: argsJSON,
	}

	tainted := false
	if r.cfg.TaintTracker != nil && strings.TrimSpace(req.RunID) != "" {
		var taintErr error
		tainted, taintErr = r.cfg.TaintTracker.Tainted(ctx, req.RunID)
		if taintErr != nil {
			tainted = true // fail closed
		}
	}

	policyMode := req.PolicyMode
	if policyMode == "" {
		policyMode = ports.PolicyModeAsk
	}
	polReq := ports.PolicyRequest{
		AccountID:      acct,
		BotID:          strings.TrimSpace(req.BotID),
		ConversationID: strings.TrimSpace(req.ConversationID),
		RunID:          strings.TrimSpace(req.RunID),
		Origin:         firstNonEmptyString(req.Origin, "person"),
		Mode:           policyMode,
		Tainted:        tainted,
		Call:           toolCall,
		Kind:           ports.ActionKindAccountSetting,
		Site:           normDomain,
		Target:         parsedURL.String(),
		Metadata: map[string]string{
			"connector_id":    connectorID,
			"protocol":        string(req.Candidate.Protocol),
			"trust_tier":      req.Candidate.TrustTier,
			"origin_verified": "true",
		},
	}

	decision, err := r.cfg.Policy.Decide(ctx, polReq)
	if err != nil {
		return InstallCandidateResult{}, fmt.Errorf("policy decide: %w", err)
	}

	actor := firstNonEmptyString(req.Actor, "bot:"+strings.TrimSpace(req.BotID), "system")
	var auditIDs []string

	// Pre-dispatch audit row #1: record policy decision BEFORE taking any action (fail-closed).
	ev1, err := r.cfg.Audit.Record(ctx, audit.Entry{
		AccountID: acct,
		Actor:     actor,
		BotID:     strings.TrimSpace(req.BotID),
		RunID:     strings.TrimSpace(req.RunID),
		Tool:      ActionIntegrationInstall,
		Kind:      ports.ActionKindAccountSetting,
		Target:    parsedURL.String(),
		RuleID:    decision.RuleID,
		Outcome:   string(decision.Outcome),
	})
	if err != nil {
		return InstallCandidateResult{}, err
	}
	auditIDs = append(auditIDs, ev1.ID)

	if decision.Outcome == ports.PolicyOutcomeDeny {
		return InstallCandidateResult{
			Approved:      false,
			Decision:      decision,
			AuditEventIDs: auditIDs,
		}, fmt.Errorf("%w: %s", ErrPolicyDenied, firstNonEmptyString(decision.Reason, decision.RuleID, "denied by policy"))
	}

	// Always require explicit human consent card for newly discovered connectors
	// (even if a permissive policy returned allow), ensuring zero silent auto-install.
	dnssecLabel := "unknown"
	if req.Candidate.DNSSECValid != nil {
		if *req.Candidate.DNSSECValid {
			dnssecLabel = "valid"
		} else {
			dnssecLabel = "unsigned"
		}
	}
	apprReq := ports.ApprovalRequest{
		AccountID:      acct,
		BotID:          strings.TrimSpace(req.BotID),
		ConversationID: strings.TrimSpace(req.ConversationID),
		RunID:          strings.TrimSpace(req.RunID),
		Call:           toolCall,
		Decision:       decision,
		Summary: fmt.Sprintf(
			"Approve discovered %s connector for %s (%s, trust=%s, dnssec=%s)",
			req.Candidate.Protocol, normDomain, parsedURL.String(), req.Candidate.TrustTier, dnssecLabel,
		),
		Metadata: map[string]string{
			"domain":          normDomain,
			"connector_id":    connectorID,
			"endpoint_url":    parsedURL.String(),
			"protocol":        string(req.Candidate.Protocol),
			"trust_tier":      req.Candidate.TrustTier,
			"origin_verified": "true",
			"dnssec_valid":    dnssecLabel,
		},
	}

	answer, err := r.cfg.Approvals.Await(ctx, apprReq)
	if err != nil {
		return InstallCandidateResult{
			Approved:      false,
			Decision:      decision,
			AuditEventIDs: auditIDs,
		}, fmt.Errorf("%w: %v", ErrApprovalRequired, err)
	}

	approvalOutcome := "approval_denied"
	if answer.Allowed {
		approvalOutcome = "approved"
	}
	approverActor := firstNonEmptyString(answer.AnsweredBy, actor)

	// Pre-dispatch audit row #2: record consent card answer BEFORE installing (fail-closed).
	ev2, err := r.cfg.Audit.Record(ctx, audit.Entry{
		AccountID: acct,
		Actor:     approverActor,
		BotID:     strings.TrimSpace(req.BotID),
		RunID:     strings.TrimSpace(req.RunID),
		Tool:      ActionIntegrationInstall,
		Kind:      ports.ActionKindAccountSetting,
		Target:    parsedURL.String(),
		RuleID:    decision.RuleID,
		Outcome:   approvalOutcome,
	})
	if err != nil {
		return InstallCandidateResult{
			Approved:      false,
			Decision:      decision,
			Approval:      answer,
			AuditEventIDs: auditIDs,
		}, err
	}
	auditIDs = append(auditIDs, ev2.ID)

	if !answer.Allowed {
		return InstallCandidateResult{
			Approved:      false,
			Decision:      decision,
			Approval:      answer,
			AuditEventIDs: auditIDs,
		}, fmt.Errorf("%w: human denied connector approval card", ErrApprovalRequired)
	}

	conn := ApprovedConnector{
		AccountID:   acct,
		BotID:       strings.TrimSpace(req.BotID),
		Domain:      normDomain,
		ConnectorID: connectorID,
		EndpointURL: parsedURL.String(),
		Protocol:    req.Candidate.Protocol,
		TrustTier:   req.Candidate.TrustTier,
		ApprovedBy:  approverActor,
		ApprovedAt:  r.clock.Now().UTC(),
	}
	if err := r.cfg.Approved.SaveApprovedConnector(ctx, conn); err != nil {
		return InstallCandidateResult{
			Approved:      false,
			Decision:      decision,
			Approval:      answer,
			AuditEventIDs: auditIDs,
		}, err
	}

	return InstallCandidateResult{
		Approved:      true,
		Connector:     conn,
		Decision:      decision,
		Approval:      answer,
		AuditEventIDs: auditIDs,
	}, nil
}

// RegistryAdapter returns an internal/mcp/registry.IntegrationRouter backed by
// this Router so MCP session dispatch (registry.Manager.Connect/Create/Update)
// is hard-blocked whenever a domain has routing_mode=force_browser or the
// connector is listed in denied_connectors[].
func (r *Router) RegistryAdapter() registry.IntegrationRouter {
	return &registryRouterAdapter{router: r}
}

type registryRouterAdapter struct {
	router *Router
}

var _ registry.IntegrationRouter = (*registryRouterAdapter)(nil)

func (a *registryRouterAdapter) CheckDigitalMCP(ctx context.Context, req registry.RouteCheckRequest) (registry.RouteCheckDecision, error) {
	if a == nil || a.router == nil {
		return registry.RouteCheckDecision{Allowed: true}, nil
	}

	// Built-in Browser MCP presets (playwright-mcp, chrome-devtools-mcp,
	// browserbase-mcp, kernel-mcp) are the fallback browser tier itself and must
	// remain dispatchable when digital connectors are forced to browser.
	if isVerifiedBrowserPresetRequest(req) {
		return registry.RouteCheckDecision{Allowed: true}, nil
	}

	acct := strings.TrimSpace(req.AccountID)
	if acct == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			acct = strings.TrimSpace(ctxAcct)
		}
	}

	domains := collectRequestDomains(req.Domain, req.Domains)
	connectorID := strings.ToLower(strings.TrimSpace(req.ConnectorID))
	serverName := strings.ToLower(strings.TrimSpace(req.ServerName))

	for _, domain := range domains {
		pol, found, err := a.router.lookupEffectivePolicy(ctx, acct, "", domain)
		if err != nil {
			return registry.RouteCheckDecision{}, err
		}
		if !found {
			continue
		}
		if pol.Mode == prodcap.RoutingModeForceBrowser {
			return registry.RouteCheckDecision{
				Allowed:       false,
				Reason:        "force_browser",
				Domain:        domain,
				FallbackRoute: registry.FallbackRouteBrowserMCP,
				Message:       fmt.Sprintf("domain %q enforces force_browser policy; dispatch Browser MCP instead", pol.Domain),
			}, nil
		}
		deniedSet := normalizeConnectorSet(pol.DeniedConnectors)
		if isWildcardDenied(deniedSet) ||
			(connectorID != "" && isConnectorDenied(deniedSet, connectorID, domain, "")) ||
			(serverName != "" && isConnectorDenied(deniedSet, serverName, domain, "")) {
			if pol.Mode == prodcap.RoutingModeDigitalOnly {
				return registry.RouteCheckDecision{
					Allowed:       false,
					Reason:        "denied_connector",
					Domain:        domain,
					FallbackRoute: "",
					NoFallback:    true,
					Message:       fmt.Sprintf("connector %q is in denied_connectors for digital_only domain %q; browser fallback is disabled", firstNonEmptyString(connectorID, serverName), pol.Domain),
				}, nil
			}
			return registry.RouteCheckDecision{
				Allowed:       false,
				Reason:        "denied_connector",
				Domain:        domain,
				FallbackRoute: registry.FallbackRouteBrowserMCP,
				Message:       fmt.Sprintf("connector %q is in denied_connectors for %q; dispatch Browser MCP instead", firstNonEmptyString(connectorID, serverName), pol.Domain),
			}, nil
		}
	}

	return registry.RouteCheckDecision{Allowed: true}, nil
}

func isVerifiedBrowserPresetRequest(req registry.RouteCheckRequest) bool {
	trimmed := strings.TrimSpace(req.Source)
	if !strings.HasPrefix(trimmed, registry.SourceBuiltinPrefix) {
		return false
	}
	presetID := strings.TrimPrefix(trimmed, registry.SourceBuiltinPrefix)
	preset, ok := registry.LookupBrowserPreset(presetID)
	if !ok {
		return false
	}
	if preset.DefaultURL == "" {
		return len(collectRequestDomains(req.Domain, req.Domains)) == 0
	}
	expected := extractHostFromDomainOrURL(preset.DefaultURL)
	for _, d := range collectRequestDomains(req.Domain, req.Domains) {
		if d != expected {
			return false
		}
	}
	return true
}

func collectRequestDomains(primary string, extra []string) []string {
	var out []string
	if d := extractHostFromDomainOrURL(primary); d != "" {
		out = append(out, d)
	}
	for _, raw := range extra {
		if d := extractHostFromDomainOrURL(raw); d != "" && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

func extractHostFromDomainOrURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := ValidateEndpointURL(context.Background(), s, URLValidationOptions{AllowInsecureHTTP: true, AllowPrivateForTest: true}); err == nil {
			s = u.Hostname()
		}
	}
	norm, err := NormalizeDomain(s)
	if err != nil {
		return ""
	}
	return norm
}

func (r *Router) lookupEffectivePolicy(ctx context.Context, accountID, botID, normDomain string) (DomainPolicyRecord, bool, error) {
	if r.cfg.Policies == nil {
		return DomainPolicyRecord{}, false, nil
	}
	// Check exact domain first, then parent domain suffixes (e.g. api.github.com -> github.com).
	candidates := domainLookupOrder(normDomain)
	for _, d := range candidates {
		pol, ok, err := r.cfg.Policies.LookupDomainPolicy(ctx, accountID, botID, d)
		if err != nil {
			return DomainPolicyRecord{}, false, err
		}
		if ok {
			return pol, true, nil
		}
	}
	return DomainPolicyRecord{}, false, nil
}

func (r *Router) listApproved(ctx context.Context, accountID, botID, normDomain string) ([]ApprovedConnector, error) {
	if r.cfg.Approved == nil {
		return nil, nil
	}
	candidates := domainLookupOrder(normDomain)
	var out []ApprovedConnector
	seen := make(map[string]struct{})
	for i, d := range candidates {
		// Never inherit approvals across a shared public suffix (e.g. github.io,
		// s3.amazonaws.com, amazonaws.com, co.uk) or parents above one; exact-domain
		// approvals on normDomain (i == 0) are still honored.
		if i > 0 && isPublicSuffix(d) {
			break
		}
		items, err := r.cfg.Approved.ListApprovedConnectors(ctx, accountID, botID, d)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			key := strings.ToLower(item.ConnectorID) + "\x00" + strings.ToLower(item.EndpointURL)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, item)
		}
	}
	return out, nil
}

func domainLookupOrder(normDomain string) []string {
	parts := strings.Split(normDomain, ".")
	if len(parts) < 2 {
		return []string{normDomain}
	}
	// Walk every multi-label suffix from most-specific to least-specific so nested
	// shared-hosting suffixes (e.g. foo.s3.amazonaws.com -> s3.amazonaws.com ->
	// amazonaws.com) still evaluate parent domain policies without ever matching
	// bare single-label TLDs like "com" or "uk".
	out := make([]string, 0, len(parts)-1)
	for i := 0; i <= len(parts)-2; i++ {
		out = append(out, strings.Join(parts[i:], "."))
	}
	return out
}

func (r *Router) finishRouteSpan(span trace.Span, res prodcap.RouteResult) {
	if span != nil {
		span.SetAttributes(
			attribute.String("routing_mode", string(res.Mode)),
			attribute.String("route_decision", string(res.Decision)),
			attribute.Int("candidate_count", len(res.Candidates)),
		)
		span.SetStatus(codes.Ok, "")
	}
	if r.cfg.Logger != nil {
		r.cfg.Logger.Info(LogEvent,
			slog.String("op", "resolve_route"),
			slog.String("domain", res.Domain),
			slog.String("mode", string(res.Mode)),
			slog.String("decision", string(res.Decision)),
			slog.String("protocol", string(res.Protocol)),
			slog.Int("candidate_count", len(res.Candidates)),
		)
	}
}

func normalizeConnectorSet(list []string) map[string]struct{} {
	if len(list) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(list))
	for _, id := range list {
		if norm := strings.ToLower(strings.TrimSpace(id)); norm != "" {
			out[norm] = struct{}{}
		}
	}
	return out
}

func isWildcardDenied(denied map[string]struct{}) bool {
	if len(denied) == 0 {
		return false
	}
	_, ok := denied["*"]
	return ok
}

func isConnectorDenied(denied map[string]struct{}, connectorID, domain, endpointURL string) bool {
	if len(denied) == 0 {
		return false
	}
	if _, all := denied["*"]; all {
		return true
	}
	for _, probe := range []string{
		strings.ToLower(strings.TrimSpace(connectorID)),
		strings.ToLower(strings.TrimSpace(domain)),
		strings.ToLower(strings.TrimRight(strings.TrimSpace(endpointURL), "/")),
	} {
		if probe == "" {
			continue
		}
		if _, blocked := denied[probe]; blocked {
			return true
		}
	}
	return false
}

func deriveConnectorID(c prodcap.DiscoveredCandidate) string {
	if v := strings.ToLower(strings.TrimSpace(c.VendorName)); v != "" {
		slug := strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
				return r
			case r == '-' || r == '_' || r == ' ':
				return '-'
			default:
				return -1
			}
		}, v)
		slug = strings.Trim(slug, "-")
		if slug != "" {
			return slug
		}
	}
	if norm, err := NormalizeDomain(c.Domain); err == nil {
		return norm
	}
	return "discovered"
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// --- In-memory router store (for tests, fakes, and conformance suites) ---

// MemoryRouterStore is a concurrency-safe, tenant-scoped in-memory implementation
// of DomainPolicyStore, ApprovedConnectorStore, and DiscoveryCacheStore.
type MemoryRouterStore struct {
	mu         sync.RWMutex
	policies   map[string]DomainPolicyRecord            // key: account|bot|domain
	approved   map[string][]ApprovedConnector           // key: account|bot|domain
	discovered map[string][]prodcap.DiscoveredCandidate // key: account|domain
	Clock      ports.Clock
}

var (
	_ DomainPolicyStore      = (*MemoryRouterStore)(nil)
	_ ApprovedConnectorStore = (*MemoryRouterStore)(nil)
	_ DiscoveryCacheStore    = (*MemoryRouterStore)(nil)
)

// NewMemoryRouterStore constructs an empty MemoryRouterStore.
func NewMemoryRouterStore() *MemoryRouterStore {
	return &MemoryRouterStore{
		policies:   make(map[string]DomainPolicyRecord),
		approved:   make(map[string][]ApprovedConnector),
		discovered: make(map[string][]prodcap.DiscoveredCandidate),
	}
}

func policyKey(accountID, botID, domain string) string {
	return strings.TrimSpace(accountID) + "\x00" + strings.TrimSpace(botID) + "\x00" + strings.ToLower(strings.TrimSpace(domain))
}

// SetPolicy stores a tenant- or bot-scoped routing policy for a domain.
func (s *MemoryRouterStore) SetPolicy(pol DomainPolicyRecord) error {
	norm, err := NormalizeDomain(pol.Domain)
	if err != nil {
		return err
	}
	if !pol.Mode.Valid() {
		return fmt.Errorf("%w: invalid routing mode %q", ports.ErrInvalidInput, pol.Mode)
	}
	pol.Domain = norm
	pol.DeniedConnectors = slices.Clone(pol.DeniedConnectors)
	pol.ApprovedConnectors = slices.Clone(pol.ApprovedConnectors)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.policies[policyKey(pol.AccountID, pol.BotID, norm)] = pol
	return nil
}

// LookupDomainPolicy returns the bot-scoped policy if present, else the account-wide policy.
func (s *MemoryRouterStore) LookupDomainPolicy(_ context.Context, accountID, botID, domain string) (DomainPolicyRecord, bool, error) {
	norm, err := NormalizeDomain(domain)
	if err != nil {
		return DomainPolicyRecord{}, false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if strings.TrimSpace(botID) != "" {
		if pol, ok := s.policies[policyKey(accountID, botID, norm)]; ok {
			return cloneDomainPolicy(pol), true, nil
		}
	}
	if pol, ok := s.policies[policyKey(accountID, "", norm)]; ok {
		return cloneDomainPolicy(pol), true, nil
	}
	return DomainPolicyRecord{}, false, nil
}

// SaveApprovedConnector saves an explicitly approved connector for (account, bot, domain).
func (s *MemoryRouterStore) SaveApprovedConnector(_ context.Context, conn ApprovedConnector) error {
	norm, err := NormalizeDomain(conn.Domain)
	if err != nil {
		return err
	}
	conn.Domain = norm
	key := policyKey(conn.AccountID, conn.BotID, norm)
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.approved[key]
	for i, existing := range list {
		if strings.EqualFold(existing.ConnectorID, conn.ConnectorID) {
			list[i] = conn
			s.approved[key] = list
			return nil
		}
	}
	s.approved[key] = append(list, conn)
	return nil
}

// ListApprovedConnectors returns non-expired approved connectors for
// (account, bot, domain), combining bot-scoped and account-wide approvals.
func (s *MemoryRouterStore) ListApprovedConnectors(_ context.Context, accountID, botID, domain string) ([]ApprovedConnector, error) {
	norm, err := NormalizeDomain(domain)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if s.Clock != nil {
		now = s.Clock.Now().UTC()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ApprovedConnector
	appendActive := func(items []ApprovedConnector) {
		for _, item := range items {
			if !item.ExpiresAt.IsZero() && !item.ExpiresAt.After(now) {
				continue
			}
			out = append(out, item)
		}
	}
	if strings.TrimSpace(botID) != "" {
		appendActive(s.approved[policyKey(accountID, botID, norm)])
	}
	appendActive(s.approved[policyKey(accountID, "", norm)])
	return out, nil
}

// RecordDiscovered records a discovered (unapproved) candidate in memory,
// upserting in place by (protocol, endpoint_url) to prevent unbounded growth.
func (s *MemoryRouterStore) RecordDiscovered(_ context.Context, accountID string, cand prodcap.DiscoveredCandidate) error {
	norm, err := NormalizeDomain(cand.Domain)
	if err != nil {
		return err
	}
	cand.Domain = norm
	key := strings.TrimSpace(accountID) + "\x00" + norm
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.discovered[key]
	for i, existing := range list {
		if existing.Protocol == cand.Protocol && existing.EndpointURL == cand.EndpointURL {
			list[i] = cloneCandidate(cand)
			s.discovered[key] = list
			return nil
		}
	}
	s.discovered[key] = append(list, cloneCandidate(cand))
	return nil
}

// DiscoveredFor returns all cached unapproved candidates recorded for (account, domain).
func (s *MemoryRouterStore) DiscoveredFor(accountID, domain string) []prodcap.DiscoveredCandidate {
	norm, err := NormalizeDomain(domain)
	if err != nil {
		return nil
	}
	key := strings.TrimSpace(accountID) + "\x00" + norm
	s.mu.RLock()
	defer s.mu.RUnlock()
	in := s.discovered[key]
	out := make([]prodcap.DiscoveredCandidate, len(in))
	for i, c := range in {
		out[i] = cloneCandidate(c)
	}
	return out
}

func cloneDomainPolicy(p DomainPolicyRecord) DomainPolicyRecord {
	cp := p
	cp.DeniedConnectors = slices.Clone(p.DeniedConnectors)
	cp.ApprovedConnectors = slices.Clone(p.ApprovedConnectors)
	return cp
}

// --- Adapter for internal/store/prodcap repositories ---

// StoreBackedRouterStore adapts internal/store/prodcap's IntegrationDomainPolicyRepo
// and DiscoveredIntegrationRepo for use by Router in hugo-cloud and hugod.
type StoreBackedRouterStore struct {
	Policies   *prodcapstore.IntegrationDomainPolicyRepo
	Discovered *prodcapstore.DiscoveredIntegrationRepo
	// Clock provides the current UTC timestamp for active expiry checks and
	// discovery timestamps. Defaults to time.Now().UTC() when nil.
	Clock ports.Clock
}

var (
	_ DomainPolicyStore      = (*StoreBackedRouterStore)(nil)
	_ ApprovedConnectorStore = (*StoreBackedRouterStore)(nil)
	_ DiscoveryCacheStore    = (*StoreBackedRouterStore)(nil)
)

func (s *StoreBackedRouterStore) now() time.Time {
	if s != nil && s.Clock != nil {
		return s.Clock.Now().UTC()
	}
	return time.Now().UTC()
}

// LookupDomainPolicy queries integration_domain_policies for (account, bot, domain).
func (s *StoreBackedRouterStore) LookupDomainPolicy(ctx context.Context, accountID, botID, domain string) (DomainPolicyRecord, bool, error) {
	if s == nil || s.Policies == nil {
		return DomainPolicyRecord{}, false, nil
	}
	acctCtx := ports.WithAccount(ctx, accountID)
	row, err := s.Policies.LookupByDomain(acctCtx, botID, domain)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return DomainPolicyRecord{}, false, nil
		}
		return DomainPolicyRecord{}, false, err
	}
	var denied, approved []string
	if row.DeniedConnectors != "" {
		_ = json.Unmarshal([]byte(row.DeniedConnectors), &denied)
	}
	if row.ApprovedConnectors != "" {
		_ = json.Unmarshal([]byte(row.ApprovedConnectors), &approved)
	}
	bot := ""
	if row.BotID != nil {
		bot = *row.BotID
	}
	reason := ""
	if row.Reason != nil {
		reason = *row.Reason
	}
	return DomainPolicyRecord{
		AccountID:          row.AccountID,
		BotID:              bot,
		Domain:             row.Domain,
		Mode:               prodcap.RoutingMode(row.RoutingMode),
		DeniedConnectors:   denied,
		ApprovedConnectors: approved,
		Reason:             reason,
	}, true, nil
}

// ListApprovedConnectors lists non-expired approved rows from discovered_integrations
// matching (accountID, botID|tenant-wide, domain).
func (s *StoreBackedRouterStore) ListApprovedConnectors(ctx context.Context, accountID, botID, domain string) ([]ApprovedConnector, error) {
	if s == nil || s.Discovered == nil {
		return nil, nil
	}
	acctCtx := ports.WithAccount(ctx, accountID)
	rows, err := s.Discovered.ListByDomain(acctCtx, domain, s.now())
	if err != nil {
		return nil, err
	}
	reqBot := strings.TrimSpace(botID)
	var botScoped, tenantWide []ApprovedConnector
	for _, row := range rows {
		if prodcap.DiscoveryStatus(row.Status) != prodcap.DiscoveryStatusApproved || !row.OriginVerified {
			continue
		}
		connID := row.Domain
		var rowBotID, approvedBy string
		var approvedAt time.Time
		var meta map[string]any
		if row.Metadata != "" && json.Unmarshal([]byte(row.Metadata), &meta) == nil {
			if id, ok := meta["connector_id"].(string); ok && strings.TrimSpace(id) != "" {
				connID = strings.TrimSpace(id)
			}
			if b, ok := meta["bot_id"].(string); ok {
				rowBotID = strings.TrimSpace(b)
			}
			if ab, ok := meta["approved_by"].(string); ok {
				approvedBy = strings.TrimSpace(ab)
			}
			if at, ok := meta["approved_at"].(string); ok && strings.TrimSpace(at) != "" {
				if parsed, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(at)); parseErr == nil {
					approvedAt = parsed.UTC()
				}
			}
		}
		// Tenant-wide approvals (rowBotID == "") apply to any bot in the account;
		// bot-scoped approvals apply strictly to the matching botID and always
		// take precedence over tenant-wide approvals regardless of row ID order.
		if rowBotID != "" && rowBotID != reqBot {
			continue
		}
		item := ApprovedConnector{
			AccountID:   row.AccountID,
			BotID:       rowBotID,
			Domain:      row.Domain,
			ConnectorID: connID,
			EndpointURL: row.EndpointURL,
			Protocol:    prodcap.DiscoveryProtocol(row.Protocol),
			TrustTier:   row.TrustTier,
			ApprovedBy:  approvedBy,
			ApprovedAt:  approvedAt,
			ExpiresAt:   row.ExpiresAt,
		}
		if rowBotID != "" {
			botScoped = append(botScoped, item)
		} else {
			tenantWide = append(tenantWide, item)
		}
	}
	return append(botScoped, tenantWide...), nil
}

// SaveApprovedConnector upserts an approved connector into discovered_integrations
// with status="approved", origin_verified=true, and bot_id scope metadata.
func (s *StoreBackedRouterStore) SaveApprovedConnector(ctx context.Context, conn ApprovedConnector) error {
	if s == nil || s.Discovered == nil {
		return fmt.Errorf("%w: discovered integration repo is nil", ports.ErrInvalidInput)
	}
	normDomain, err := NormalizeDomain(conn.Domain)
	if err != nil {
		return err
	}
	acctCtx := ports.WithAccount(ctx, conn.AccountID)
	botScope := strings.TrimSpace(conn.BotID)
	now := conn.ApprovedAt.UTC()
	if now.IsZero() {
		now = s.now()
	}
	expiresAt := conn.ExpiresAt.UTC()
	if expiresAt.IsZero() {
		expiresAt = now.Add(365 * 24 * time.Hour)
	}
	meta := map[string]any{
		"connector_id": conn.ConnectorID,
		"bot_id":       botScope,
		"approved_by":  conn.ApprovedBy,
		"approved_at":  now.Format(time.RFC3339),
	}
	metaBytes, _ := json.Marshal(meta)

	rowID := deterministicDiscoveredID(conn.AccountID, string(prodcap.DiscoveryStatusApproved), botScope, normDomain, string(conn.Protocol), conn.EndpointURL)
	if existing, listErr := s.Discovered.ListByDomain(acctCtx, normDomain, time.Time{}); listErr == nil {
		for _, row := range existing {
			if prodcap.DiscoveryStatus(row.Status) == prodcap.DiscoveryStatusApproved &&
				row.Protocol == string(conn.Protocol) &&
				row.EndpointURL == conn.EndpointURL &&
				extractMetadataString(row.Metadata, "bot_id") == botScope {
				rowID = row.ID
				break
			}
		}
	}

	return s.Discovered.Put(acctCtx, prodcapstore.DiscoveredIntegration{
		ID:             rowID,
		Domain:         normDomain,
		Protocol:       string(conn.Protocol),
		EndpointURL:    conn.EndpointURL,
		OriginVerified: true,
		TrustTier:      firstNonEmptyString(conn.TrustTier, string(prodcap.TrustTierCommunity)),
		Status:         string(prodcap.DiscoveryStatusApproved),
		Metadata:       prodcapstore.JSONText(metaBytes),
		DiscoveredAt:   now,
		ExpiresAt:      expiresAt,
	})
}

// RecordDiscovered upserts a discovered candidate into discovered_integrations
// strictly with status="discovered" (never approved and never creating duplicate
// rows for repeated lookups of the same endpoint).
func (s *StoreBackedRouterStore) RecordDiscovered(ctx context.Context, accountID string, cand prodcap.DiscoveredCandidate) error {
	if s == nil || s.Discovered == nil {
		return nil
	}
	normDomain, err := NormalizeDomain(cand.Domain)
	if err != nil {
		return err
	}
	acctCtx := ports.WithAccount(ctx, accountID)
	metaBytes, _ := json.Marshal(cand.Metadata)
	now := s.now()
	ttl := cand.TTL
	if ttl <= 0 {
		ttl = DefaultDNSTTL
	}

	rowID := deterministicDiscoveredID(accountID, string(prodcap.DiscoveryStatusDiscovered), "", normDomain, string(cand.Protocol), cand.EndpointURL)
	if existing, listErr := s.Discovered.ListByDomain(acctCtx, normDomain, time.Time{}); listErr == nil {
		for _, row := range existing {
			if prodcap.DiscoveryStatus(row.Status) == prodcap.DiscoveryStatusDiscovered &&
				row.Protocol == string(cand.Protocol) &&
				row.EndpointURL == cand.EndpointURL {
				rowID = row.ID
				break
			}
		}
	}

	return s.Discovered.Put(acctCtx, prodcapstore.DiscoveredIntegration{
		ID:             rowID,
		Domain:         normDomain,
		Protocol:       string(cand.Protocol),
		EndpointURL:    cand.EndpointURL,
		OriginVerified: cand.OriginVerified,
		DNSSECValid:    cloneBoolPtr(cand.DNSSECValid),
		TrustTier:      firstNonEmptyString(cand.TrustTier, string(prodcap.TrustTierCommunity)),
		Status:         string(prodcap.DiscoveryStatusDiscovered),
		Metadata:       prodcapstore.JSONText(metaBytes),
		DiscoveredAt:   now,
		ExpiresAt:      now.Add(ttl),
	})
}

// deterministicDiscoveredID derives a stable 26-character identifier scoped to
// (accountID, status, botScope, domain, protocol, endpointURL) so repeated
// RecordDiscovered / SaveApprovedConnector calls upsert in place without
// cross-tenant PK collisions.
func deterministicDiscoveredID(accountID, status, botScope, normDomain, protocol, endpointURL string) string {
	h := sha256.New()
	h.Write([]byte("hugo.discovered.v1\x00"))
	h.Write([]byte(strings.TrimSpace(accountID)))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(status)))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(botScope)))
	h.Write([]byte{0})
	h.Write([]byte(strings.ToLower(strings.TrimSpace(normDomain))))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(protocol)))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(endpointURL)))
	sum := h.Sum(nil)
	return strings.ToUpper(hex.EncodeToString(sum[:13]))
}

func extractMetadataString(raw prodcapstore.JSONText, key string) string {
	if raw == "" {
		return ""
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		return ""
	}
	if s, ok := meta[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}
