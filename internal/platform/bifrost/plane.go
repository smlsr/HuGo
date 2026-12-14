package bifrost

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	billingmeter "github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.yaml.in/yaml/v4"
)

const maxWalkDepth = 32

var (
	gcpProjectIDRe  = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	gcpRegionRe     = regexp.MustCompile(`^[a-z][a-z0-9-]{2,31}$`)
	pemPrivateKeyRe = regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----`)

	envDotSecretRefRe = regexp.MustCompile(`^env\.[A-Za-z_][A-Za-z0-9_]*$`)
	uriSecretRefRe    = regexp.MustCompile(`^(env|gsm|vault|k8s|adc):/{0,2}[A-Za-z0-9][A-Za-z0-9_./:@-]*$`)

	vertexADCRefRe = regexp.MustCompile(`^adc://[a-z][a-z0-9-]{4,28}[a-z0-9]/[a-z][a-z0-9-]{2,31}/vertex-ai$`)
	vertexGSMRefRe = regexp.MustCompile(`^gsm://[a-z][a-z0-9-]{4,28}[a-z0-9]/[A-Za-z0-9_-]{1,255}$`)
	vertexEnvRefRe = regexp.MustCompile(`^env:[A-Z][A-Z0-9_]{0,127}$`)

	// Patterns matching accidentally embedded static API keys or PEM private keys.
	// Platform Bifrost configs MUST reference ADC or platform_secrets metadata refs, never raw keys.
	embeddedAPIKeyPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{12,}\b`),
		regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`),
		regexp.MustCompile(`\bxai-[A-Za-z0-9_-]{16,}\b`),
	}
	embeddedSecretPatterns = append(append([]*regexp.Regexp(nil), embeddedAPIKeyPatterns...), pemPrivateKeyRe)

	// Forbidden cross-plane keys rejected on every platform Bifrost config or provider-secret payload.
	forbiddenCrossPlaneKeys = map[string]bool{
		"account_id":        true,
		"tenant_id":         true,
		"credential_id":     true,
		"user_byok":         true,
		"personal_byok":     true,
		"team_byok":         true,
		"org_byok":          true,
		"byok":              true,
		"byok_key":          true,
		"byok_secret":       true,
		"team_byok_key":     true,
		"user_byok_key":     true,
		"personal_byok_key": true,
		"tenant_byok":       true,
		"tenant_secret_id":  true,
	}

	// Sensitive scalar fields in parsed Bifrost config_text that must hold secret references, never inline values.
	sensitiveConfigSecretKeys = map[string]bool{
		"api_key":          true,
		"apikey":           true,
		"secret":           true,
		"secret_value":     true,
		"client_secret":    true,
		"password":         true,
		"admin_password":   true,
		"auth_credentials": true,
		"private_key":      true,
		"access_token":     true,
		"refresh_token":    true,
		"bearer_token":     true,
		"token":            true,
	}

	// Forbidden cross-plane tokens rejected inside platform Bifrost config_text.
	forbiddenConfigTextTokens = []string{
		"tenant_byok",
		"team_byok",
		"org_byok",
		"user_byok",
		"personal_byok",
		"byok_key",
		"byok_secret",
		"direct_provider",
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

func containsEmbeddedSecret(s string) bool {
	for _, rx := range embeddedSecretPatterns {
		if rx.MatchString(s) {
			return true
		}
	}
	return false
}

func isSecretReference(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || containsEmbeddedSecret(trimmed) {
		return false
	}
	return envDotSecretRefRe.MatchString(trimmed) || uriSecretRefRe.MatchString(trimmed)
}

func validateVertexSecretRef(ref string) error {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return fmt.Errorf("%w: google_vertex secret_ref must not be empty", ErrInvalidInput)
	}
	if containsEmbeddedSecret(trimmed) {
		return fmt.Errorf("%w: google_vertex secret_ref must not contain raw secret material", ErrInvalidInput)
	}
	if vertexADCRefRe.MatchString(trimmed) || vertexGSMRefRe.MatchString(trimmed) || vertexEnvRefRe.MatchString(trimmed) {
		return nil
	}
	return fmt.Errorf("%w: google_vertex secret_ref must match adc://<project>/<region>/vertex-ai, gsm://<project>/<id>, or env:<VAR>", ErrInvalidInput)
}

func joinJSONPointer(base, segment string) string {
	escaped := strings.ReplaceAll(strings.ReplaceAll(segment, "~", "~0"), "/", "~1")
	return base + "/" + escaped
}

func walkCrossPlane(source, pointer string, v any, depth int) error {
	if depth > maxWalkDepth {
		return fmt.Errorf("%w: %s exceeds maximum nesting depth (%d) at %s", ErrInvalidInput, source, maxWalkDepth, pointer)
	}
	switch typed := v.(type) {
	case string:
		lower := strings.ToLower(strings.TrimSpace(typed))
		if lower == CredentialSourceTenantBYOK ||
			lower == "user_byok" ||
			lower == "personal_byok" ||
			lower == "team_byok" ||
			lower == "org_byok" ||
			lower == "direct_provider" ||
			strings.HasPrefix(lower, "tenant_byok:") ||
			strings.HasPrefix(lower, "team_byok:") ||
			strings.HasPrefix(lower, "org_byok:") ||
			strings.HasPrefix(lower, "user_byok:") ||
			strings.HasPrefix(lower, "personal_byok:") {
			return fmt.Errorf("%w: %s field %s contains forbidden cross-plane value", ErrCrossPlaneForbidden, source, pointer)
		}
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for k := range typed {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			ptr := joinJSONPointer(pointer, k)
			norm := strings.ToLower(strings.TrimSpace(k))
			if forbiddenCrossPlaneKeys[norm] {
				return fmt.Errorf("%w: %s contains forbidden cross-plane field %s", ErrCrossPlaneForbidden, source, ptr)
			}
			if err := walkCrossPlane(source, ptr, typed[k], depth+1); err != nil {
				return err
			}
		}
	case map[any]any:
		keys := make([]string, 0, len(typed))
		byStr := make(map[string]any, len(typed))
		for k, val := range typed {
			ks := fmt.Sprint(k)
			keys = append(keys, ks)
			byStr[ks] = val
		}
		sort.Strings(keys)
		for _, k := range keys {
			ptr := joinJSONPointer(pointer, k)
			norm := strings.ToLower(strings.TrimSpace(k))
			if forbiddenCrossPlaneKeys[norm] {
				return fmt.Errorf("%w: %s contains forbidden cross-plane field %s", ErrCrossPlaneForbidden, source, ptr)
			}
			if err := walkCrossPlane(source, ptr, byStr[k], depth+1); err != nil {
				return err
			}
		}
	case []any:
		for i, elem := range typed {
			elemPtr := fmt.Sprintf("%s/%d", pointer, i)
			if err := walkCrossPlane(source, elemPtr, elem, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func collectInlineSecrets(pointer string, v any, depth int) []string {
	if depth > maxWalkDepth {
		return []string{fmt.Sprintf("config_text exceeds maximum nesting depth (%d) at %s", maxWalkDepth, pointer)}
	}
	var errs []string
	checkSecretScalar := func(fieldPtr string, val any) {
		switch tv := val.(type) {
		case nil:
			return
		case string:
			if strings.TrimSpace(tv) == "" {
				return
			}
			if !isSecretReference(tv) {
				errs = append(errs, fmt.Sprintf("config_text field %s must reference a secret (env.NAME, env:, gsm:, vault:, k8s:, adc:)", fieldPtr))
			}
		case map[string]any, map[any]any, []any:
			errs = append(errs, collectInlineSecrets(fieldPtr, tv, depth+1)...)
		default:
			errs = append(errs, fmt.Sprintf("config_text field %s must reference a secret (env.NAME, env:, gsm:, vault:, k8s:, adc:)", fieldPtr))
		}
	}

	inspectEntries := func(entries map[string]any) {
		keys := make([]string, 0, len(entries))
		for k := range entries {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			val := entries[k]
			ptr := joinJSONPointer(pointer, k)
			norm := strings.ToLower(strings.TrimSpace(k))
			if sensitiveConfigSecretKeys[norm] {
				checkSecretScalar(ptr, val)
				continue
			}
			if norm == "keys" {
				if arr, ok := val.([]any); ok {
					for i, item := range arr {
						itemPtr := fmt.Sprintf("%s/%d", ptr, i)
						switch m := item.(type) {
						case map[string]any:
							mKeys := make([]string, 0, len(m))
							for mk := range m {
								mKeys = append(mKeys, mk)
							}
							sort.Strings(mKeys)
							for _, mk := range mKeys {
								if strings.ToLower(strings.TrimSpace(mk)) == "value" {
									checkSecretScalar(joinJSONPointer(itemPtr, mk), m[mk])
								}
							}
							errs = append(errs, collectInlineSecrets(itemPtr, m, depth+1)...)
						case map[any]any:
							strMap := make(map[string]any, len(m))
							mKeys := make([]string, 0, len(m))
							for mk, mv := range m {
								ks := fmt.Sprint(mk)
								strMap[ks] = mv
								mKeys = append(mKeys, ks)
							}
							sort.Strings(mKeys)
							for _, mk := range mKeys {
								if strings.ToLower(strings.TrimSpace(mk)) == "value" {
									checkSecretScalar(joinJSONPointer(itemPtr, mk), strMap[mk])
								}
							}
							errs = append(errs, collectInlineSecrets(itemPtr, strMap, depth+1)...)
						default:
							errs = append(errs, collectInlineSecrets(itemPtr, item, depth+1)...)
						}
					}
					continue
				}
			}
			errs = append(errs, collectInlineSecrets(ptr, val, depth+1)...)
		}
	}

	switch typed := v.(type) {
	case map[string]any:
		inspectEntries(typed)
	case map[any]any:
		strMap := make(map[string]any, len(typed))
		for k, val := range typed {
			strMap[fmt.Sprint(k)] = val
		}
		inspectEntries(strMap)
	case []any:
		for i, elem := range typed {
			errs = append(errs, collectInlineSecrets(fmt.Sprintf("%s/%d", pointer, i), elem, depth+1)...)
		}
	}
	return errs
}

// ValidatePlaneSeparation enforces the strict separation between the platform-managed
// Inference-as-a-Service plane (`platform_managed`) and tenant/user BYOK (`tenant_byok`).
func ValidatePlaneSeparation(plane, credentialSource string, extra map[string]any) error {
	if p := strings.TrimSpace(plane); p != "" && p != PlanePlatformManaged {
		return fmt.Errorf("%w: plane must be %q (got %q)", ErrCrossPlaneForbidden, PlanePlatformManaged, p)
	}
	if cs := strings.TrimSpace(credentialSource); cs != "" && cs != CredentialSourcePlatformManaged {
		return fmt.Errorf("%w: credential_source must be %q (got %q)", ErrCrossPlaneForbidden, CredentialSourcePlatformManaged, cs)
	}
	if len(extra) > 0 {
		return walkCrossPlane("request", "", extra, 0)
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
	if !gcpProjectIDRe.MatchString(projectID) {
		errs = append(errs, fmt.Sprintf("default_vertex_project_id %q is not a valid GCP project ID", projectID))
	}

	region := strings.TrimSpace(in.DefaultVertexRegion)
	if region == "" {
		region = fallback.DefaultVertexRegion
	}
	if region == "" {
		region = DefaultVertexRegion
	}
	if !gcpRegionRe.MatchString(region) {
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

	enabledModels := append([]string(nil), fallback.EnabledModels...)
	enabledModelsSet := fallback.EnabledModelsSet
	if in.EnabledModelsSet {
		normModels, modelErr := ValidateEnabledModels(in.EnabledModels)
		if modelErr != nil {
			return ConfigDocument{}, []string{modelErr.Error()}, modelErr
		}
		enabledModels = normModels
		enabledModelsSet = true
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
		EnabledModels:          enabledModels,
		EnabledModelsSet:       enabledModelsSet,
	}
	return doc, []string{"config accepted"}, nil
}

// ValidateEnabledModels normalizes and deduplicates model IDs enabled on the
// Cloud Bifrost Router, strictly rejecting tenant/personal BYOK prefixes so
// Cloud Bifrost remains exclusively platform-managed (CR-034).
func ValidateEnabledModels(raw []string) ([]string, error) {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > 128 {
			return nil, fmt.Errorf("%w: model_id %q exceeds 128 characters", ErrInvalidInput, trimmed)
		}
		canonical := trimmed
		for len(canonical) >= len("cloud:") && strings.EqualFold(canonical[:len("cloud:")], "cloud:") {
			canonical = strings.TrimSpace(canonical[len("cloud:"):])
		}
		if canonical == "" {
			continue
		}
		lower := strings.ToLower(canonical)
		if strings.HasPrefix(lower, "personal_byok:") ||
			strings.HasPrefix(lower, "user_byok:") ||
			strings.HasPrefix(lower, "team_byok:") ||
			strings.HasPrefix(lower, "org_byok:") ||
			strings.HasPrefix(lower, "tenant_byok:") ||
			strings.HasPrefix(lower, "byok:") ||
			strings.HasPrefix(lower, "local:") ||
			strings.Contains(lower, "byok:") {
			return nil, fmt.Errorf("%w: BYOK/local model ref %q cannot be enabled on Cloud Bifrost Router", ErrCrossPlaneForbidden, trimmed)
		}
		key := lower
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, canonical)
	}
	sort.Strings(out)
	return out, nil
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
	if pemPrivateKeyRe.MatchString(trimmed) {
		return []string{"config_text must not contain PEM private key material; reference ADC or platform_secrets instead"}, nil
	}
	for _, rx := range embeddedAPIKeyPatterns {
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
	if err := walkCrossPlane("config_text", "", parsed, 0); err != nil {
		if errors.Is(err, ErrCrossPlaneForbidden) {
			return nil, err
		}
		return []string{err.Error()}, nil
	}
	if inlineErrs := collectInlineSecrets("", parsed, 0); len(inlineErrs) > 0 {
		return inlineErrs, nil
	}
	return nil, nil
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

// ResolveCredentialSource delegates to internal/billing/meter so both packages
// share one canonical HostedBy -> credential_source mapping.
func ResolveCredentialSource(hostedBy ports.HostedBy) string {
	return billingmeter.ResolveCredentialSource(hostedBy)
}

// EnforceUsageAttribution delegates to internal/billing/meter.ApplyCredentialSource
// and maps plane conflicts to ErrCrossPlaneForbidden and malformed inputs to ErrInvalidInput.
func EnforceUsageAttribution(rec ports.UsageRecord) (ports.UsageRecord, error) {
	if _, err := billingmeter.ApplyCredentialSource(&rec); err != nil {
		if errors.Is(err, billingmeter.ErrCredentialPlaneConflict) {
			return ports.UsageRecord{}, fmt.Errorf("%w: %v", ErrCrossPlaneForbidden, err)
		}
		return ports.UsageRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	return rec, nil
}
