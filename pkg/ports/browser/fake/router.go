package fake

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Router is a deterministic in-memory implementation of ports.BrowserRouter
// enforcing F15 / D-046 hierarchical precedence and offline-laptop VPN non-downgrade.
type Router struct {
	routing  ports.BrowserRoutingRepo
	backends ports.BrowserBackendConfigRepo
}

// NewRouter constructs a fake BrowserRouter backed by routing and optional backend config repos.
func NewRouter(routing ports.BrowserRoutingRepo, backends ports.BrowserBackendConfigRepo) *Router {
	return &Router{
		routing:  routing,
		backends: backends,
	}
}

// Resolve implements ports.BrowserRouter.
func (r *Router) Resolve(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	dec, err := r.evaluate(ctx, req)
	if err != nil {
		return ports.RouteDecision{}, err
	}
	if dec.OfflineAction == ports.BrowserOfflineQueueAndNotify || dec.OfflineAction == ports.BrowserOfflineFailHostOffline {
		return dec, ports.ErrHostOfflineLocalOnly
	}
	return dec, nil
}

// Preview implements ports.BrowserRouter.
// Unlike Resolve, Preview returns offline_action in the RouteDecision without an error so UI dry-runs can display it.
func (r *Router) Preview(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	return r.evaluate(ctx, req)
}

func (r *Router) evaluate(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	if err := ctx.Err(); err != nil {
		return ports.RouteDecision{}, err
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ports.RouteDecision{}, err
	}
	if strings.TrimSpace(req.URL) == "" {
		return ports.RouteDecision{}, fmt.Errorf("%w: url is required", ports.ErrInvalidInput)
	}
	if ports.IsSensitiveBrowserURL(req.URL) {
		return ports.RouteDecision{}, ports.ErrSiteBlocked
	}

	var (
		orgPolicy ports.BrowserRoutingPolicy
		hasOrgPol bool
		orgRules  []ports.BrowserRoutingRule
		botPolicy ports.BrowserRoutingPolicy
		hasBotPol bool
		botRules  []ports.BrowserRoutingRule
	)

	if r.routing != nil {
		p, err := r.routing.GetOrgPolicy(ctx)
		if err == nil {
			orgPolicy = p
			hasOrgPol = true
			orgRules, _ = r.routing.ListRules(ctx, p.ID)
		} else if !errors.Is(err, ports.ErrNotFound) {
			return ports.RouteDecision{}, err
		}

		if strings.TrimSpace(req.BotID) != "" {
			bp, err := r.routing.GetBotPolicy(ctx, req.BotID)
			if err == nil {
				botPolicy = bp
				hasBotPol = true
				botRules, _ = r.routing.ListRules(ctx, bp.ID)
			} else if !errors.Is(err, ports.ErrNotFound) {
				return ports.RouteDecision{}, err
			}
		}
	}

	snapshotFirst := true
	screenshotMode := ports.BrowserScreenshotOnDemand
	if hasOrgPol {
		snapshotFirst = orgPolicy.SnapshotFirst
		if orgPolicy.ScreenshotMode != "" {
			screenshotMode = orgPolicy.ScreenshotMode
		}
	}
	if hasBotPol {
		snapshotFirst = botPolicy.SnapshotFirst
		if botPolicy.ScreenshotMode != "" {
			screenshotMode = botPolicy.ScreenshotMode
		}
	}

	var (
		mode              = ports.BrowserRoutingModeAuto
		backendOrder      []ports.BrowserBackendKind
		offlineFallback   = ports.BrowserOfflineQueueAndNotify
		matchedRuleID     string
		matchedScope      = "default"
		locked            bool
		stickyProxy       bool
		proxyCountry      string
		persistentContext bool
	)

	// Precedence (F15 / D-046):
	// (a) org locked rules -> (b) bot rules -> (c) org unlocked rules -> (d) bot policy -> (e) org policy -> default.
	if rule, ok := matchRule(orgRules, req.URL, true); ok {
		mode = rule.Mode
		backendOrder = rule.BackendOrder
		offlineFallback = rule.OfflineFallback
		matchedRuleID = rule.ID
		matchedScope = "org_locked_rule"
		locked = true
		stickyProxy = rule.StickyProxy
		proxyCountry = rule.ProxyCountry
		persistentContext = rule.PersistentContext
	} else if rule, ok := matchRule(botRules, req.URL, false); ok {
		mode = rule.Mode
		backendOrder = rule.BackendOrder
		offlineFallback = rule.OfflineFallback
		matchedRuleID = rule.ID
		matchedScope = "bot_rule"
		stickyProxy = rule.StickyProxy
		proxyCountry = rule.ProxyCountry
		persistentContext = rule.PersistentContext
	} else if rule, ok := matchRule(orgRules, req.URL, false); ok {
		mode = rule.Mode
		backendOrder = rule.BackendOrder
		offlineFallback = rule.OfflineFallback
		matchedRuleID = rule.ID
		matchedScope = "org_rule"
		stickyProxy = rule.StickyProxy
		proxyCountry = rule.ProxyCountry
		persistentContext = rule.PersistentContext
	} else if hasBotPol {
		mode = botPolicy.Mode
		backendOrder = botPolicy.BackendOrder
		offlineFallback = botPolicy.OfflineFallback
		matchedScope = "bot_policy"
	} else if hasOrgPol {
		mode = orgPolicy.Mode
		backendOrder = orgPolicy.BackendOrder
		offlineFallback = orgPolicy.OfflineFallback
		matchedScope = "org_policy"
	}

	isPrivate := ports.IsPrivateOrLocalURL(req.URL)
	if isPrivate {
		mode = ports.BrowserRoutingModeLocalOnly
		if offlineFallback == ports.BrowserOfflineFallbackCloudStealth {
			offlineFallback = ports.BrowserOfflineQueueAndNotify
		}
	}

	tier := modeToTier(mode, req.Placement, isPrivate)
	candidates := r.selectCandidates(ctx, tier, backendOrder)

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
		PersistentContext: persistentContext,
	}

	if tier == ports.BrowserTierLocalPortal && !req.HostOnline {
		if mode == ports.BrowserRoutingModeLocalOnly || isPrivate || offlineFallback != ports.BrowserOfflineFallbackCloudStealth {
			action := offlineFallback
			if action == "" || action == ports.BrowserOfflineFallbackCloudStealth {
				action = ports.BrowserOfflineQueueAndNotify
			}
			dec.OfflineAction = action
			if len(candidates) > 0 {
				dec.BackendKind = candidates[0]
				dec.RunsOn = candidates[0].DefaultRunsOn()
			} else {
				dec.BackendKind = ports.BrowserBackendPlaywrightPersistentMCP
				dec.RunsOn = ports.BrowserRunsOnHost
			}
			dec.Reason = "host_offline_local_only"
			return dec, nil
		}
		// Non-VPN, non-local_only route explicitly configured to fail over to cloud stealth.
		dec.Tier = ports.BrowserTierCloudStealth
		dec.Mode = ports.BrowserRoutingModeCloudStealth
		candidates = r.selectCandidates(ctx, ports.BrowserTierCloudStealth, nil)
		dec.FallbackOrder = candidates
		dec.Reason = "offline_fallback_cloud_stealth"
	}

	if len(candidates) == 0 {
		return ports.RouteDecision{}, ports.ErrBackendUnavailable
	}
	dec.BackendKind = candidates[0]
	dec.RunsOn = candidates[0].DefaultRunsOn()
	if dec.Reason == "" {
		dec.Reason = "matched_" + matchedScope
	}
	return dec, nil
}

func (r *Router) selectCandidates(ctx context.Context, tier ports.BrowserTier, preferred []ports.BrowserBackendKind) []ports.BrowserBackendKind {
	order := preferred
	if len(order) == 0 {
		switch tier {
		case ports.BrowserTierLocalPortal:
			order = []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightPersistentMCP}
		case ports.BrowserTierCloudStealth:
			order = []ports.BrowserBackendKind{ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP}
		default:
			order = []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightMCP, ports.BrowserBackendBoxChromeDP}
		}
	}
	if r.backends == nil {
		return append([]ports.BrowserBackendKind(nil), order...)
	}
	page, err := r.backends.List(ctx, ports.ListOpts{Limit: ports.MaxPageLimit})
	if err != nil || len(page.Items) == 0 {
		return append([]ports.BrowserBackendKind(nil), order...)
	}

	statusByKind := make(map[ports.BrowserBackendKind]ports.BrowserBackendConfig, len(page.Items))
	for _, cfg := range page.Items {
		statusByKind[cfg.Kind] = cfg
	}

	var healthy []ports.BrowserBackendKind
	for _, kind := range order {
		cfg, ok := statusByKind[kind]
		if !ok {
			healthy = append(healthy, kind)
			continue
		}
		if !cfg.Enabled || cfg.Health == ports.BrowserHealthUnhealthy || cfg.Health == ports.BrowserHealthDisabled {
			continue
		}
		healthy = append(healthy, kind)
	}
	return healthy
}

func modeToTier(mode ports.BrowserRoutingMode, placement string, isPrivate bool) ports.BrowserTier {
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
		if placement == "host" {
			return ports.BrowserTierStateless
		}
		return ports.BrowserTierStateless
	}
}

func matchRule(rules []ports.BrowserRoutingRule, rawURL string, lockedOnly bool) (ports.BrowserRoutingRule, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ports.BrowserRoutingRule{}, false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	reqPath := u.Path
	for _, rule := range rules {
		if lockedOnly && !rule.Locked {
			continue
		}
		if !lockedOnly && rule.Locked {
			continue
		}
		if matchDomainPattern(rule.DomainPattern, host, reqPath) {
			return rule, true
		}
	}
	return ports.BrowserRoutingRule{}, false
}

func matchDomainPattern(pattern, host, reqPath string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" || host == "" {
		return false
	}
	if idx := strings.Index(p, "://"); idx >= 0 {
		p = p[idx+3:]
	}
	var pathPattern string
	if idx := strings.IndexByte(p, '/'); idx >= 0 {
		pathPattern = p[idx:]
		p = p[:idx]
	}

	var hostMatched bool
	switch {
	case strings.HasPrefix(p, "*."):
		suffix := p[1:] // ".corp.acme.test"
		hostMatched = strings.HasSuffix(host, suffix) && len(host) > len(suffix)
	case strings.HasPrefix(p, "."):
		hostMatched = strings.HasSuffix(host, p) && len(host) > len(p)
	case strings.ContainsAny(p, "*?["):
		ok, err := path.Match(p, host)
		hostMatched = err == nil && ok
	default:
		hostMatched = host == p
	}
	if !hostMatched {
		return false
	}
	if pathPattern == "" {
		return true
	}
	if strings.HasSuffix(pathPattern, "*") {
		return strings.HasPrefix(reqPath, strings.TrimSuffix(pathPattern, "*"))
	}
	return strings.HasPrefix(reqPath, pathPattern)
}
