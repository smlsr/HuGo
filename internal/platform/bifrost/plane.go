package bifrost

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"sort"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
	"go.yaml.in/yaml/v4"
)

var (
	gcpProjectIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	gcpRegionRe    = regexp.MustCompile(`^[a-z][a-z0-9-]{2,31}$`)

	// Patterns matching accidentally embedded static API keys inside Bifrost config text.
	// Platform Bifrost configs MUST reference ADC or platform_secrets metadata refs, never raw keys.
	embeddedSecretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{12,}\b`),
		regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`),
		regexp.MustCompile(`\bxai-[A-Za-z0-9_-]{16,}\b`),
	}

	// Forbidden cross-plane keys rejected on every platform Bifrost config or provider-secret payload.
	forbiddenCrossPlaneKeys = map[string]bool{
		"account_id":       true,
		"tenant_id":        true,
		"credential_id":    true,
		"user_byok":        true,
		"byok":             true,
		"byok_key":         true,
		"byok_secret":      true,
		"tenant_byok":      true,
		"tenant_secret_id": true,
	}

	// Forbidden cross-plane tokens rejected inside platform Bifrost config_text.
	forbiddenConfigTextTokens = []string{
		"tenant_byok",
		"user_byok",
		"byok_key",
		"byok_secret",
		"credential_id",
		"tenant_credential",
	}

	allowedRoutingProviders = map[string]bool{
		ProviderGoogle:         true,
		ProviderGoogleVertex:   true,
		ProviderGoogleAIStudio: true,
		ProviderOpenAI:         true,
		ProviderAnthropic:      true,
		ProviderXAI:            true,
	}
)

// ValidatePlaneSeparation enforces the strict separation between the platform-managed
// Inference-as-a-Service plane (`platform_managed`) and tenant/user BYOK (`tenant_byok`).
func ValidatePlaneSeparation(plane, credentialSource string, extra map[string]any) error {
	if p := strings.TrimSpace(plane); p != "" && p != PlanePlatformManaged {
		return fmt.Errorf("%w: plane must be %q (got %q)", ErrCrossPlaneForbidden, PlanePlatformManaged, p)
	}
	if cs := strings.TrimSpace(credentialSource); cs != "" && cs != CredentialSourcePlatformManaged {
		return fmt.Errorf("%w: credential_source must be %q (got %q)", ErrCrossPlaneForbidden, CredentialSourcePlatformManaged, cs)
	}
	for k, v := range extra {
		norm := strings.ToLower(strings.TrimSpace(k))
		if forbiddenCrossPlaneKeys[norm] {
			return fmt.Errorf("%w: cross-plane field %q is not permitted on platform Bifrost endpoints", ErrCrossPlaneForbidden, k)
		}
		if s, ok := v.(string); ok {
			lower := strings.ToLower(strings.TrimSpace(s))
			if lower == CredentialSourceTenantBYOK || lower == "user_byok" || strings.HasPrefix(lower, "tenant_byok:") {
				return fmt.Errorf("%w: cross-plane value in field %q is not permitted on platform Bifrost endpoints", ErrCrossPlaneForbidden, k)
			}
		}
	}
	return nil
}

// ValidateConfigDocument deterministically validates a candidate platform Bifrost
// configuration payload without mutating persisted state. It returns the normalized
// configuration parameters alongside human-readable validation messages.
func ValidateConfigDocument(in PutConfigInput, fallback ConfigDocument) (ConfigDocument, []string, error) {
	if err := ValidatePlaneSeparation(in.Plane, in.CredentialSource, in.ExtraFields); err != nil {
		return ConfigDocument{}, []string{err.Error()}, err
	}

	var errs []string

	mode := strings.TrimSpace(in.GoogleBackendMode)
	if mode == "" {
		mode = fallback.GoogleBackendMode
	}
	if mode == "" {
		mode = GoogleBackendVertex
	}
	if mode != GoogleBackendVertex && mode != GoogleBackendAIStudio {
		errs = append(errs, fmt.Sprintf("google_backend_mode must be %q or %q (got %q)", GoogleBackendVertex, GoogleBackendAIStudio, mode))
	}

	reloadMode := strings.TrimSpace(in.ReloadMode)
	if reloadMode == "" {
		reloadMode = fallback.ReloadMode
	}
	if reloadMode == "" {
		reloadMode = ReloadModeReloadOrRestart
	}
	switch reloadMode {
	case ReloadModeReloadOrRestart, ReloadModeReloadOnly, ReloadModeSupervisedRestart:
	default:
		errs = append(errs, fmt.Sprintf("reload_mode must be one of %q, %q, %q (got %q)",
			ReloadModeReloadOrRestart, ReloadModeReloadOnly, ReloadModeSupervisedRestart, reloadMode))
	}

	projectID := strings.TrimSpace(in.DefaultVertexProjectID)
	if projectID == "" {
		projectID = fallback.DefaultVertexProjectID
	}
	if projectID == "" {
		projectID = DefaultVertexProjectID
	}
	if mode == GoogleBackendVertex && !gcpProjectIDRe.MatchString(projectID) {
		errs = append(errs, fmt.Sprintf("default_vertex_project_id %q is not a valid GCP project ID", projectID))
	}

	region := strings.TrimSpace(in.DefaultVertexRegion)
	if region == "" {
		region = fallback.DefaultVertexRegion
	}
	if region == "" {
		region = DefaultVertexRegion
	}
	if mode == GoogleBackendVertex && !gcpRegionRe.MatchString(region) {
		errs = append(errs, fmt.Sprintf("default_vertex_region %q is not a valid GCP region", region))
	}

	regions := normalizeRegions(in.VertexRegions, fallback.VertexRegions, region)
	for _, r := range regions {
		if !gcpRegionRe.MatchString(r) {
			errs = append(errs, fmt.Sprintf("vertex_regions contains invalid GCP region %q", r))
		}
	}

	routing := fallback.Routing
	if routing.DefaultProvider == "" {
		routing = DefaultRoutingPolicy()
	}
	if in.Routing != nil {
		if p := strings.TrimSpace(in.Routing.DefaultProvider); p != "" {
			routing.DefaultProvider = strings.ToLower(p)
		}
		if in.Routing.FallbackOrder != nil {
			normOrder := make([]string, 0, len(in.Routing.FallbackOrder))
			seen := make(map[string]bool, len(in.Routing.FallbackOrder))
			for _, p := range in.Routing.FallbackOrder {
				lp := strings.ToLower(strings.TrimSpace(p))
				if lp == "" {
					continue
				}
				if seen[lp] {
					errs = append(errs, fmt.Sprintf("routing.fallback_order contains duplicate provider %q", lp))
					continue
				}
				seen[lp] = true
				normOrder = append(normOrder, lp)
			}
			routing.FallbackOrder = normOrder
		}
		if in.Routing.CircuitBreaker.FailureThreshold != 0 {
			routing.CircuitBreaker.FailureThreshold = in.Routing.CircuitBreaker.FailureThreshold
		}
		if in.Routing.CircuitBreaker.CooldownSeconds != 0 {
			routing.CircuitBreaker.CooldownSeconds = in.Routing.CircuitBreaker.CooldownSeconds
		}
		if in.Routing.CircuitBreaker.HalfOpenMaxCalls != 0 {
			routing.CircuitBreaker.HalfOpenMaxCalls = in.Routing.CircuitBreaker.HalfOpenMaxCalls
		}
		if st := strings.TrimSpace(in.Routing.CircuitBreaker.State); st != "" {
			routing.CircuitBreaker.State = strings.ToLower(st)
		}
	}

	if !allowedRoutingProviders[routing.DefaultProvider] {
		errs = append(errs, fmt.Sprintf("routing.default_provider %q is not an allowed platform provider pool", routing.DefaultProvider))
	}
	for _, p := range routing.FallbackOrder {
		if !allowedRoutingProviders[p] {
			errs = append(errs, fmt.Sprintf("routing.fallback_order entry %q is not an allowed platform provider pool", p))
		}
	}
	if routing.CircuitBreaker.FailureThreshold < 1 {
		errs = append(errs, "routing.circuit_breaker.failure_threshold must be >= 1")
	}
	if routing.CircuitBreaker.CooldownSeconds < 1 {
		errs = append(errs, "routing.circuit_breaker.cooldown_seconds must be >= 1")
	}
	if routing.CircuitBreaker.HalfOpenMaxCalls < 1 {
		errs = append(errs, "routing.circuit_breaker.half_open_max_calls must be >= 1")
	}
	switch routing.CircuitBreaker.State {
	case "", "closed", "open", "half_open":
		if routing.CircuitBreaker.State == "" {
			routing.CircuitBreaker.State = "closed"
		}
	default:
		errs = append(errs, fmt.Sprintf("routing.circuit_breaker.state must be closed, open, or half_open (got %q)", routing.CircuitBreaker.State))
	}

	configText := strings.TrimSpace(in.ConfigText)
	if configText == "" {
		if strings.TrimSpace(fallback.ConfigText) != "" {
			configText = fallback.ConfigText
		} else {
			configText = DefaultConfigText(mode, projectID, region, routing)
		}
	} else {
		textErrs, crossPlaneErr := validateConfigText(configText)
		if crossPlaneErr != nil {
			return ConfigDocument{}, append(errs, crossPlaneErr.Error()), crossPlaneErr
		}
		errs = append(errs, textErrs...)
	}

	if len(errs) > 0 {
		sort.Strings(errs)
		return ConfigDocument{}, errs, fmt.Errorf("%w: %s", ErrInvalidInput, strings.Join(errs, "; "))
	}

	doc := ConfigDocument{
		Revision:               strings.TrimSpace(in.Revision),
		Plane:                  PlanePlatformManaged,
		CredentialSource:       CredentialSourcePlatformManaged,
		ConfigText:             configText,
		GoogleBackendMode:      mode,
		DefaultVertexProjectID: projectID,
		DefaultVertexRegion:    region,
		VertexRegions:          regions,
		ReloadMode:             reloadMode,
		Routing:                routing,
	}
	return doc, []string{"config accepted"}, nil
}

func validateConfigText(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{"config_text must not be empty"}, nil
	}
	if len(trimmed) > 256*1024 {
		return []string{"config_text exceeds maximum size of 256 KiB"}, nil
	}

	lower := strings.ToLower(trimmed)
	for _, tok := range forbiddenConfigTextTokens {
		if strings.Contains(lower, tok) {
			return nil, fmt.Errorf("%w: config_text must not reference tenant BYOK token %q", ErrCrossPlaneForbidden, tok)
		}
	}
	for _, rx := range embeddedSecretPatterns {
		if rx.MatchString(trimmed) {
			return []string{"config_text must not contain plaintext API keys; reference platform_secrets or ADC instead"}, nil
		}
	}

	// Accept either valid JSON object or valid YAML mapping.
	var parsed map[string]any
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return []string{fmt.Sprintf("config_text invalid JSON: %v", err)}, nil
		}
	} else {
		if err := yaml.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return []string{fmt.Sprintf("config_text invalid YAML: %v", err)}, nil
		}
	}
	if len(parsed) == 0 {
		return []string{"config_text must decode to a non-empty JSON/YAML mapping"}, nil
	}
	if err := inspectParsedMapForCrossPlane(parsed); err != nil {
		return nil, err
	}
	return nil, nil
}

func inspectParsedMapForCrossPlane(m map[string]any) error {
	for k, v := range m {
		norm := strings.ToLower(strings.TrimSpace(k))
		if forbiddenCrossPlaneKeys[norm] {
			return fmt.Errorf("%w: config_text contains forbidden cross-plane key %q", ErrCrossPlaneForbidden, k)
		}
		if err := inspectAnyForCrossPlane(k, v); err != nil {
			return err
		}
	}
	return nil
}

func inspectAnyForCrossPlane(key string, v any) error {
	switch typed := v.(type) {
	case string:
		lower := strings.ToLower(strings.TrimSpace(typed))
		if lower == CredentialSourceTenantBYOK || lower == "user_byok" || strings.HasPrefix(lower, "tenant_byok:") {
			return fmt.Errorf("%w: config_text key %q contains forbidden cross-plane value", ErrCrossPlaneForbidden, key)
		}
	case map[string]any:
		return inspectParsedMapForCrossPlane(typed)
	case []any:
		for _, elem := range typed {
			if err := inspectAnyForCrossPlane(key, elem); err != nil {
				return err
			}
		}
	}
	return nil
}

func normalizeRegions(inRegions, fallbackRegions []string, primary string) []string {
	src := inRegions
	if len(src) == 0 {
		src = fallbackRegions
	}
	seen := make(map[string]bool)
	out := make([]string, 0, len(src)+1)
	if p := strings.TrimSpace(primary); p != "" {
		seen[p] = true
		out = append(out, p)
	}
	for _, r := range src {
		tr := strings.TrimSpace(r)
		if tr == "" || seen[tr] {
			continue
		}
		seen[tr] = true
		out = append(out, tr)
	}
	return out
}

// ResolveCredentialSource maps a usage record's HostedBy mode to the canonical
// low-cardinality `credential_source` telemetry/ledger attribute:
//   - HostedByBYOK -> `tenant_byok`
//   - HostedByHugoCloud / HostedByPlatformIncluded -> `platform_managed`
//   - HostedByLocal -> `local`
func ResolveCredentialSource(hostedBy ports.HostedBy) string {
	switch hostedBy {
	case ports.HostedByBYOK:
		return CredentialSourceTenantBYOK
	case ports.HostedByHugoCloud, ports.HostedByPlatformIncluded:
		return CredentialSourcePlatformManaged
	case ports.HostedByLocal:
		return CredentialSourcePlatformNone
	default:
		return CredentialSourcePlatformNone
	}
}

// EnforceUsageAttribution validates strict plane separation on a usage record
// before metering/recording and stamps canonical `Tags["credential_source"]`.
//   - BYOK-funded runs (`HostedByBYOK`) always carry `credential_source=tenant_byok`
//     and are forbidden from carrying `platform_managed` tags or platform Bifrost pool refs.
//   - Platform-managed runs (`HostedByHugoCloud`) always carry `credential_source=platform_managed`
//     and are forbidden from carrying `tenant_byok` tags.
func EnforceUsageAttribution(rec ports.UsageRecord) (ports.UsageRecord, error) {
	expected := ResolveCredentialSource(rec.HostedBy)
	if expected == "" {
		return ports.UsageRecord{}, fmt.Errorf("%w: unsupported hosted_by %q", ErrInvalidInput, rec.HostedBy)
	}

	tags := make(map[string]string, len(rec.Tags)+1)
	maps.Copy(tags, rec.Tags)

	if existing := strings.TrimSpace(tags["credential_source"]); existing != "" && existing != expected {
		return ports.UsageRecord{}, fmt.Errorf(
			"%w: hosted_by %q requires credential_source=%q (got %q)",
			ErrCrossPlaneForbidden, rec.HostedBy, expected, existing,
		)
	}
	if rec.HostedBy == ports.HostedByBYOK {
		if pool := strings.TrimSpace(tags["bifrost_pool"]); pool != "" {
			return ports.UsageRecord{}, fmt.Errorf(
				"%w: tenant_byok run must not consume platform Bifrost pool %q",
				ErrCrossPlaneForbidden, pool,
			)
		}
		if ref := strings.TrimSpace(tags["platform_secret_ref"]); ref != "" {
			return ports.UsageRecord{}, fmt.Errorf(
				"%w: tenant_byok run must not reference platform secret %q",
				ErrCrossPlaneForbidden, ref,
			)
		}
	}

	tags["credential_source"] = expected
	rec.Tags = tags
	return rec, nil
}
