package browserbackends

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	maxBackendNameLen   = 128
	maxEndpointURLLen   = 2048
	maxSecretRefLen     = 256
	maxDomainPatternLen = 256
	maxProxyCountryLen  = 16
	maxRulesPerPolicy   = 256
	maxBackendOrderLen  = 16
	maxConfigKeys       = 64
	maxSecretBytes      = 16 << 10 // 16 KiB
	maxJSONBodyBytes    = 1 << 20  // 1 MiB
	maxHealthMessageLen = 512
	defaultPageLimit    = 50
)

var (
	ulidRe         = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	proxyCountryRe = regexp.MustCompile(`^[A-Za-z]{2}(-[A-Za-z0-9]{2,3})?$`)

	// forbiddenConfigSecretKeys prevents callers from accidentally smuggling
	// plaintext secrets into the unencrypted non-secret `config` JSON map.
	forbiddenConfigSecretKeys = map[string]bool{
		"secret":        true,
		"secrets":       true,
		"api_key":       true,
		"apikey":        true,
		"token":         true,
		"access_token":  true,
		"refresh_token": true,
		"password":      true,
		"private_key":   true,
		"credential":    true,
		"credentials":   true,
		"authorization": true,
		"bearer":        true,
		"client_secret": true,
	}
)

func fieldErr(pointer, msg string) *httpx.FieldError {
	return &httpx.FieldError{Field: pointer, Message: msg}
}

func validateULID(pointer, value string) error {
	trimmed := strings.TrimSpace(value)
	if !ulidRe.MatchString(trimmed) {
		return fieldErr(pointer, "must be a valid 26-character ULID")
	}
	return nil
}

func validateBackendName(pointer, name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", fieldErr(pointer, "name is required")
	}
	if len(trimmed) > maxBackendNameLen {
		return "", fieldErr(pointer, fmt.Sprintf("name must be at most %d characters", maxBackendNameLen))
	}
	return trimmed, nil
}

func validateConfigMap(pointer string, cfg map[string]any) error {
	if len(cfg) == 0 {
		return nil
	}
	if len(cfg) > maxConfigKeys {
		return fieldErr(pointer, fmt.Sprintf("config may contain at most %d keys", maxConfigKeys))
	}
	return checkNoSecretKeys(pointer, cfg, 0)
}

func checkNoSecretKeys(pointer string, m map[string]any, depth int) error {
	if depth > 8 {
		return fieldErr(pointer, "config nesting depth exceeds maximum")
	}
	for k, v := range m {
		lower := strings.ToLower(strings.TrimSpace(k))
		if forbiddenConfigSecretKeys[lower] {
			return fieldErr(pointer+"/"+escapeJSONPointer(k), "plaintext secrets must be supplied via the write-only secret field or secret_ref, never in config")
		}
		switch typed := v.(type) {
		case map[string]any:
			if err := checkNoSecretKeys(pointer+"/"+escapeJSONPointer(k), typed, depth+1); err != nil {
				return err
			}
		case []any:
			for i, elem := range typed {
				if sub, ok := elem.(map[string]any); ok {
					if err := checkNoSecretKeys(fmt.Sprintf("%s/%s/%d", pointer, escapeJSONPointer(k), i), sub, depth+1); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func escapeJSONPointer(seg string) string {
	seg = strings.ReplaceAll(seg, "~", "~0")
	seg = strings.ReplaceAll(seg, "/", "~1")
	return seg
}

func validateBackendConfigFields(cfg ports.BrowserBackendConfig) error {
	if _, err := validateBackendName("/name", cfg.Name); err != nil {
		return err
	}
	if !cfg.Kind.Valid() {
		return fieldErr("/kind", fmt.Sprintf("unsupported browser backend kind %q", cfg.Kind))
	}
	if !cfg.RunsOn.Valid() {
		return fieldErr("/runs_on", fmt.Sprintf("unsupported runs_on %q", cfg.RunsOn))
	}
	if cfg.CredentialSource != "" && !cfg.CredentialSource.Valid() {
		return fieldErr("/credential_source", fmt.Sprintf("unsupported credential_source %q", cfg.CredentialSource))
	}
	if len(cfg.EndpointURL) > maxEndpointURLLen {
		return fieldErr("/endpoint_url", fmt.Sprintf("endpoint_url must be at most %d characters", maxEndpointURLLen))
	}
	if len(cfg.SecretRef) > maxSecretRefLen {
		return fieldErr("/secret_ref", fmt.Sprintf("secret_ref must be at most %d characters", maxSecretRefLen))
	}
	if strings.TrimSpace(cfg.SecretRef) != "" {
		if _, err := ports.ParseSecretRef(strings.TrimSpace(cfg.SecretRef)); err != nil {
			return fieldErr("/secret_ref", "secret_ref must be a valid vault/env/keychain reference")
		}
	}
	if err := validateConfigMap("/config", cfg.Config); err != nil {
		return err
	}
	if cfg.Kind == ports.BrowserBackendChromeDevToolsMCP {
		if cfg.RunsOn != ports.BrowserRunsOnHost {
			return fieldErr("/runs_on", "chrome-devtools-mcp must run on host")
		}
		if err := ports.ValidateLoopbackDevToolsEndpoint(cfg.EndpointURL); err != nil {
			return fieldErr("/endpoint_url", "chrome-devtools-mcp endpoint_url must be loopback (127.0.0.1, ::1, localhost) or --remote-debugging-pipe")
		}
	} else if trimmedURL := strings.TrimSpace(cfg.EndpointURL); trimmedURL != "" {
		u, err := url.Parse(trimmedURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fieldErr("/endpoint_url", "endpoint_url must be a valid URL with scheme and host")
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "ws", "wss":
		default:
			return fieldErr("/endpoint_url", "endpoint_url scheme must be http, https, ws, or wss")
		}
	}
	if err := ports.ValidateBrowserBackendConfig(cfg); err != nil {
		return fieldErr("", err.Error())
	}
	return nil
}

func validateBackendOrder(pointer string, order []gen.BrowserBackendKind) ([]ports.BrowserBackendKind, error) {
	if len(order) > maxBackendOrderLen {
		return nil, fieldErr(pointer, fmt.Sprintf("backend_order may contain at most %d entries", maxBackendOrderLen))
	}
	out := make([]ports.BrowserBackendKind, 0, len(order))
	seen := make(map[ports.BrowserBackendKind]bool, len(order))
	for i, k := range order {
		pk := ports.BrowserBackendKind(strings.TrimSpace(string(k)))
		if !pk.Valid() {
			return nil, fieldErr(fmt.Sprintf("%s/%d", pointer, i), fmt.Sprintf("unsupported browser backend kind %q", k))
		}
		if !seen[pk] {
			seen[pk] = true
			out = append(out, pk)
		}
	}
	return out, nil
}

func validatePutRoutingRequest(req gen.PutBrowserRoutingRequest, isBotScope bool) (ports.BrowserRoutingPolicy, []ports.BrowserRoutingRule, error) {
	if req.Version < 0 {
		return ports.BrowserRoutingPolicy{}, nil, fieldErr("/version", "version must be >= 0")
	}

	mode := ports.BrowserRoutingMode(strings.TrimSpace(string(req.Mode)))
	if !mode.Valid() {
		return ports.BrowserRoutingPolicy{}, nil, fieldErr("/mode", fmt.Sprintf("unsupported routing mode %q", req.Mode))
	}

	offline := ports.BrowserOfflineFallback(strings.TrimSpace(string(req.OfflineFallback)))
	if !offline.Valid() {
		return ports.BrowserRoutingPolicy{}, nil, fieldErr("/offline_fallback", fmt.Sprintf("unsupported offline_fallback %q", req.OfflineFallback))
	}

	if mode == ports.BrowserRoutingModeLocalOnly && offline == ports.BrowserOfflineFallbackCloudStealth {
		return ports.BrowserRoutingPolicy{}, nil, fieldErr("/offline_fallback", "local_only policy cannot use fallback_cloud_stealth")
	}

	screenshotMode := ports.BrowserScreenshotOnDemand
	if req.ScreenshotMode != nil && strings.TrimSpace(string(*req.ScreenshotMode)) != "" {
		sm := ports.BrowserScreenshotMode(strings.TrimSpace(string(*req.ScreenshotMode)))
		if !sm.Valid() {
			return ports.BrowserRoutingPolicy{}, nil, fieldErr("/screenshot_mode", fmt.Sprintf("unsupported screenshot_mode %q", *req.ScreenshotMode))
		}
		screenshotMode = sm
	}

	snapshotFirst := true
	if req.SnapshotFirst != nil {
		snapshotFirst = *req.SnapshotFirst
	}

	var order []ports.BrowserBackendKind
	if req.BackendOrder != nil {
		var err error
		order, err = validateBackendOrder("/backend_order", *req.BackendOrder)
		if err != nil {
			return ports.BrowserRoutingPolicy{}, nil, err
		}
	}

	policy := ports.BrowserRoutingPolicy{
		Mode:            mode,
		BackendOrder:    order,
		OfflineFallback: offline,
		SnapshotFirst:   snapshotFirst,
		ScreenshotMode:  screenshotMode,
	}
	if err := ports.ValidateBrowserRoutingPolicy(policy); err != nil {
		return ports.BrowserRoutingPolicy{}, nil, fieldErr("", err.Error())
	}

	var rawRules []gen.BrowserRoutingRule
	if req.Rules != nil {
		rawRules = *req.Rules
	}
	if len(rawRules) > maxRulesPerPolicy {
		return ports.BrowserRoutingPolicy{}, nil, fieldErr("/rules", fmt.Sprintf("at most %d routing rules are allowed", maxRulesPerPolicy))
	}

	rules := make([]ports.BrowserRoutingRule, 0, len(rawRules))
	seenIDs := make(map[string]bool, len(rawRules))
	for i, rr := range rawRules {
		prefix := fmt.Sprintf("/rules/%d", i)
		pattern := strings.TrimSpace(rr.DomainPattern)
		if pattern == "" {
			return ports.BrowserRoutingPolicy{}, nil, fieldErr(prefix+"/domain_pattern", "domain_pattern is required")
		}
		if len(pattern) > maxDomainPatternLen {
			return ports.BrowserRoutingPolicy{}, nil, fieldErr(prefix+"/domain_pattern", fmt.Sprintf("domain_pattern must be at most %d characters", maxDomainPatternLen))
		}
		if rr.Priority < 0 {
			return ports.BrowserRoutingPolicy{}, nil, fieldErr(prefix+"/priority", "priority must be >= 0")
		}
		rMode := ports.BrowserRoutingMode(strings.TrimSpace(string(rr.Mode)))
		if !rMode.Valid() {
			return ports.BrowserRoutingPolicy{}, nil, fieldErr(prefix+"/mode", fmt.Sprintf("unsupported routing mode %q", rr.Mode))
		}
		rOffline := ports.BrowserOfflineFallback(strings.TrimSpace(string(rr.OfflineFallback)))
		if !rOffline.Valid() {
			return ports.BrowserRoutingPolicy{}, nil, fieldErr(prefix+"/offline_fallback", fmt.Sprintf("unsupported offline_fallback %q", rr.OfflineFallback))
		}
		if rMode == ports.BrowserRoutingModeLocalOnly && rOffline == ports.BrowserOfflineFallbackCloudStealth {
			return ports.BrowserRoutingPolicy{}, nil, fieldErr(prefix+"/offline_fallback", "local_only rule cannot use fallback_cloud_stealth")
		}
		if ports.IsPrivateOrLocalDomainPattern(pattern) && rOffline == ports.BrowserOfflineFallbackCloudStealth {
			return ports.BrowserRoutingPolicy{}, nil, fieldErr(prefix+"/offline_fallback", "private or local domain pattern cannot use fallback_cloud_stealth")
		}

		var rOrder []ports.BrowserBackendKind
		if rr.BackendOrder != nil {
			var err error
			rOrder, err = validateBackendOrder(prefix+"/backend_order", *rr.BackendOrder)
			if err != nil {
				return ports.BrowserRoutingPolicy{}, nil, err
			}
		}

		var ruleID string
		if rr.Id != nil && strings.TrimSpace(*rr.Id) != "" {
			if err := validateULID(prefix+"/id", *rr.Id); err != nil {
				return ports.BrowserRoutingPolicy{}, nil, err
			}
			ruleID = strings.TrimSpace(*rr.Id)
			if seenIDs[ruleID] {
				return ports.BrowserRoutingPolicy{}, nil, fieldErr(prefix+"/id", "duplicate rule id in request")
			}
			seenIDs[ruleID] = true
		}

		locked := rr.Locked != nil && *rr.Locked
		if isBotScope && locked {
			return ports.BrowserRoutingPolicy{}, nil, fieldErr(prefix+"/locked", "bot routing rules cannot set locked=true; only org rules may be locked")
		}

		proxyCountry := ""
		if rr.ProxyCountry != nil && strings.TrimSpace(*rr.ProxyCountry) != "" {
			pc := strings.ToUpper(strings.TrimSpace(*rr.ProxyCountry))
			if len(pc) > maxProxyCountryLen || !proxyCountryRe.MatchString(pc) {
				return ports.BrowserRoutingPolicy{}, nil, fieldErr(prefix+"/proxy_country", "proxy_country must be an ISO-3166 alpha-2 code")
			}
			proxyCountry = pc
		}

		rule := ports.BrowserRoutingRule{
			ID:                ruleID,
			Priority:          rr.Priority,
			DomainPattern:     pattern,
			Mode:              rMode,
			BackendOrder:      rOrder,
			OfflineFallback:   rOffline,
			StickyProxy:       rr.StickyProxy != nil && *rr.StickyProxy,
			ProxyCountry:      proxyCountry,
			PersistentContext: rr.PersistentContext != nil && *rr.PersistentContext,
			Locked:            locked,
		}
		if err := ports.ValidateBrowserRoutingRule(rule); err != nil {
			return ports.BrowserRoutingPolicy{}, nil, fieldErr(prefix, err.Error())
		}
		rules = append(rules, rule)
	}

	return policy, rules, nil
}

// validateBotDoesNotWeakenOrgLockedRules enforces AC3 / D-046: a per-bot browser
// routing override cannot weaken any organization rule marked locked=true.
func validateBotDoesNotWeakenOrgLockedRules(
	botPolicy ports.BrowserRoutingPolicy,
	botRules []ports.BrowserRoutingRule,
	orgRules []ports.BrowserRoutingRule,
) error {
	lockedOrgRules := make([]ports.BrowserRoutingRule, 0)
	for _, r := range orgRules {
		if r.Locked {
			lockedOrgRules = append(lockedOrgRules, r)
		}
	}
	if len(lockedOrgRules) == 0 {
		return nil
	}

	for _, orgRule := range lockedOrgRules {
		// If the org locked a catch-all pattern (* or *.*), the bot default policy itself cannot weaken it.
		if isCatchAllDomainPattern(orgRule.DomainPattern) {
			if modeWeakensLocked(orgRule.Mode, botPolicy.Mode) {
				return fieldErr("/mode", fmt.Sprintf("bot policy mode %q weakens locked org rule %q (%q)", botPolicy.Mode, orgRule.DomainPattern, orgRule.Mode))
			}
			if offlineFallbackWeakensLocked(orgRule.OfflineFallback, botPolicy.OfflineFallback) {
				return fieldErr("/offline_fallback", fmt.Sprintf("bot policy offline_fallback %q weakens locked org rule %q (%q)", botPolicy.OfflineFallback, orgRule.DomainPattern, orgRule.OfflineFallback))
			}
		}

		for idx, botRule := range botRules {
			if !domainPatternsOverlap(orgRule.DomainPattern, botRule.DomainPattern) {
				continue
			}
			prefix := fmt.Sprintf("/rules/%d", idx)
			if modeWeakensLocked(orgRule.Mode, botRule.Mode) {
				return fieldErr(prefix+"/mode", fmt.Sprintf("bot rule for %q with mode %q weakens locked org rule %q (%q)", botRule.DomainPattern, botRule.Mode, orgRule.DomainPattern, orgRule.Mode))
			}
			if offlineFallbackWeakensLocked(orgRule.OfflineFallback, botRule.OfflineFallback) {
				return fieldErr(prefix+"/offline_fallback", fmt.Sprintf("bot rule for %q with offline_fallback %q weakens locked org rule %q (%q)", botRule.DomainPattern, botRule.OfflineFallback, orgRule.DomainPattern, orgRule.OfflineFallback))
			}
			if backendOrderWeakensLocked(orgRule.BackendOrder, botRule.BackendOrder) {
				return fieldErr(prefix+"/backend_order", fmt.Sprintf("bot rule for %q weakens backend_order of locked org rule %q", botRule.DomainPattern, orgRule.DomainPattern))
			}
		}
	}
	return nil
}

// modeWeakensLocked reports whether botMode weakens an org locked rule's mode.
// For local_only, any non-local_only mode is weaker. For explicit cloud tiers,
// switching to a different mode (such as auto or another tier) weakens the lock.
func modeWeakensLocked(orgMode, botMode ports.BrowserRoutingMode) bool {
	if orgMode == botMode {
		return false
	}
	switch orgMode {
	case ports.BrowserRoutingModeLocalOnly:
		return botMode != ports.BrowserRoutingModeLocalOnly
	case ports.BrowserRoutingModeCloudStateless, ports.BrowserRoutingModeCloudStealth:
		return true
	case ports.BrowserRoutingModeAuto:
		// Pinning a stricter local_only mode under an auto lock is allowed;
		// switching to a different cloud mode overrides the org lock.
		return botMode != ports.BrowserRoutingModeLocalOnly
	default:
		return true
	}
}

// offlineFallbackWeakensLocked reports whether botFallback weakens an org locked rule's offline fallback.
// Strictness order: fail_host_offline > queue_and_notify > fallback_cloud_stealth.
func offlineFallbackWeakensLocked(orgFallback, botFallback ports.BrowserOfflineFallback) bool {
	return offlineStrictness(botFallback) < offlineStrictness(orgFallback)
}

func offlineStrictness(f ports.BrowserOfflineFallback) int {
	switch f {
	case ports.BrowserOfflineFailHostOffline:
		return 3
	case ports.BrowserOfflineQueueAndNotify:
		return 2
	case ports.BrowserOfflineFallbackCloudStealth:
		return 1
	default:
		return 0
	}
}

// backendOrderWeakensLocked reports whether a bot rule introduces a backend kind
// outside the locked org rule's explicit allowlist.
func backendOrderWeakensLocked(orgOrder, botOrder []ports.BrowserBackendKind) bool {
	if len(orgOrder) == 0 || len(botOrder) == 0 {
		return false
	}
	allowed := make(map[ports.BrowserBackendKind]bool, len(orgOrder))
	for _, k := range orgOrder {
		allowed[k] = true
	}
	for _, k := range botOrder {
		if !allowed[k] {
			return true
		}
	}
	return false
}

func isCatchAllDomainPattern(pattern string) bool {
	h, p := splitDomainPattern(pattern)
	return (h == "*" || h == "*.*") && (p == "" || p == "/" || p == "/*")
}

func splitDomainPattern(pattern string) (host, pathPart string) {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if idx := strings.Index(p, "://"); idx >= 0 {
		p = p[idx+3:]
	}
	if idx := strings.IndexByte(p, '/'); idx >= 0 {
		pathPart = p[idx:]
		p = p[:idx]
	}
	if h, _, err := net.SplitHostPort(p); err == nil {
		p = h
	}
	p = strings.TrimSuffix(p, ".")
	return p, pathPart
}

// domainPatternsOverlap reports whether two domain routing patterns could match
// at least one common host (conservative overlap check for locked org rule enforcement).
func domainPatternsOverlap(a, b string) bool {
	ha, pa := splitDomainPattern(a)
	hb, pb := splitDomainPattern(b)
	if ha == "" || hb == "" {
		return false
	}
	if !hostPatternsOverlap(ha, hb) {
		return false
	}
	return pathPatternsOverlap(pa, pb)
}

func hostPatternsOverlap(a, b string) bool {
	if a == b || a == "*" || b == "*" || a == "*.*" || b == "*.*" {
		return true
	}
	// Match concrete sample hosts generated from each pattern against the other pattern.
	for _, sample := range sampleHostsForPattern(a) {
		if matchHostPattern(b, sample) {
			return true
		}
	}
	for _, sample := range sampleHostsForPattern(b) {
		if matchHostPattern(a, sample) {
			return true
		}
	}
	return false
}

func sampleHostsForPattern(pattern string) []string {
	switch {
	case strings.HasPrefix(pattern, "*."):
		base := pattern[2:]
		return []string{"a." + base, "sub.a." + base}
	case strings.HasPrefix(pattern, "."):
		base := pattern[1:]
		return []string{"a." + base, "sub.a." + base}
	case strings.ContainsAny(pattern, "*?"):
		concrete := strings.ReplaceAll(strings.ReplaceAll(pattern, "*", "x"), "?", "x")
		return []string{concrete}
	default:
		return []string{pattern}
	}
}

func matchHostPattern(pattern, host string) bool {
	switch {
	case pattern == "*" || pattern == "*.*":
		return host != ""
	case strings.HasPrefix(pattern, "*."):
		suffix := pattern[1:]
		return strings.HasSuffix(host, suffix) && len(host) > len(suffix)
	case strings.HasPrefix(pattern, "."):
		return strings.HasSuffix(host, pattern) && len(host) > len(pattern)
	case strings.ContainsAny(pattern, "*?["):
		ok, err := path.Match(pattern, host)
		return err == nil && ok
	default:
		return host == pattern
	}
}

func pathPatternsOverlap(a, b string) bool {
	if a == "" || b == "" || a == "/" || b == "/" || a == "/*" || b == "/*" {
		return true
	}
	pa := strings.TrimSuffix(a, "*")
	pb := strings.TrimSuffix(b, "*")
	return strings.HasPrefix(pa, pb) || strings.HasPrefix(pb, pa)
}

func validatePreviewURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fieldErr("/url", "url is required")
	}
	if len(trimmed) > maxEndpointURLLen {
		return "", fieldErr("/url", fmt.Sprintf("url must be at most %d characters", maxEndpointURLLen))
	}
	if ports.IsSensitiveBrowserURL(trimmed) {
		return "", fieldErr("/url", "url is blocked by sensitive-site policy")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return "", fieldErr("/url", "url must be a valid http or https URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fieldErr("/url", "url scheme must be http or https")
	}
	return trimmed, nil
}
