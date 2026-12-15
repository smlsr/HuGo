// Package otel implements the Platform Admin OpenTelemetry Collector config
// validator, revision persistence, atomic disk writer, and reload/restart
// supervisor (CAP-PLAT-OTEL-SUPERVISOR / CR-014).
package otel

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"
)

const (
	// ServiceName is the canonical telemetry and healthshim service name for
	// the HUGO OpenTelemetry Collector.
	ServiceName = "hugo-otel-collector"

	// DefaultProjectID is the default managed Google Cloud project ID for
	// Platform Cloud Logging / Cloud Trace / Cloud Monitoring export (CR-014).
	DefaultProjectID = "hugo-517401"

	// ReloadModeSighupThenRestart attempts SIGHUP / hot reload first and falls
	// back to a supervised restart if reload fails or is unsupported.
	ReloadModeSighupThenRestart = "sighup_then_restart"
	// ReloadModeRestartOnly skips hot reload and runs supervised restart.
	ReloadModeRestartOnly = "restart_only"
	// ReloadModeSighupOnly attempts hot reload only without restart fallback.
	ReloadModeSighupOnly = "sighup_only"

	// DefaultReloadMode is the default supervisor reload strategy.
	DefaultReloadMode = ReloadModeSighupThenRestart

	// ExporterModeGoogleCloud exports signals to Google Cloud Trace/Logging/Monitoring.
	ExporterModeGoogleCloud = "googlecloud"
	// ExporterModeFile exports JSONL files locally for offline/CI parity.
	ExporterModeFile = "file"
	// ExporterModeOTLP forwards signals to an upstream OTLP collector.
	ExporterModeOTLP = "otlp"

	// MaxConfigBytes caps collector config payloads to prevent abuse.
	MaxConfigBytes = 256 * 1024
)

var (
	gcpProjectIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	// envRefPattern is used exclusively for non-secret fields (e.g. GCP project_id
	// and exporter project placeholders) where ${env:VAR:-default} is permitted.
	envRefPattern = regexp.MustCompile(`^\$\{(?:env:)?[A-Za-z_][A-Za-z0-9_]*(?::-[^}]*)?\}$`)
	// secretEnvRefPattern and bearerEnvRefPattern strictly forbid :-default
	// fallbacks and trailing plaintext on secret-bearing values (F3).
	secretEnvRefPattern = regexp.MustCompile(`^\$\{(?:env:)?[A-Za-z_][A-Za-z0-9_]*\}$`)
	bearerEnvRefPattern = regexp.MustCompile(`(?i)^bearer\s+\$\{(?:env:)?[A-Za-z_][A-Za-z0-9_]*\}$`)
	secretRefPrefixes   = []string{"gsm://", "vault://", "kms://", "secret://", "env://"}

	rawSecretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
		regexp.MustCompile(`\bsk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`\bAIzaSy[A-Za-z0-9_-]{20,}\b`),
		regexp.MustCompile(`\bxai-[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
		regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{16,}\b`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{16,}`),
	}

	sensitiveKeyTokens = []string{
		"api_key",
		"apikey",
		"x-api-key",
		"x_api_key",
		"authorization",
		"bearer_token",
		"access_token",
		"refresh_token",
		"client_secret",
		"private_key",
		"secret_key",
		"password",
		"passwd",
		"credentials_json",
		"service_account_key",
	}
)

// ConfigInput represents an operator-provided candidate or stored collector config.
type ConfigInput struct {
	ConfigText   string
	ExporterMode string
	ProjectID    string
	// FallbackProjectID is used only when neither ProjectID nor an exporter
	// project is set (e.g. Service.cfg.DefaultProjectID).
	FallbackProjectID string
	ReloadMode        string
	Summary           string
	Reason            string
}

// ValidationError is a deterministic, secret-free validation finding.
type ValidationError struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ValidationResult is the deterministic result of ValidateConfig.
type ValidationResult struct {
	OK           bool              `json:"ok"`
	Messages     []string          `json:"messages"`
	Errors       []ValidationError `json:"errors,omitempty"`
	Digest       string            `json:"digest,omitempty"`
	ExporterMode string            `json:"exporter_mode,omitempty"`
	ProjectID    string            `json:"project_id,omitempty"`
	ReloadMode   string            `json:"reload_mode,omitempty"`
}

// DefaultCloudConfigYAML returns the canonical managed Google Cloud collector
// configuration for the given GCP project ID (defaulting to hugo-517401).
func DefaultCloudConfigYAML(projectID string) string {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		projectID = DefaultProjectID
	}
	return fmt.Sprintf(`extensions:
  health_check:
    endpoint: 127.0.0.1:13133

receivers:
  otlp:
    protocols:
      grpc:
        endpoint: 0.0.0.0:4317
      http:
        endpoint: 0.0.0.0:4318

processors:
  memory_limiter:
    check_interval: 1s
    limit_percentage: 75
    spike_limit_percentage: 15
  batch:
    send_batch_size: 200
    send_batch_max_size: 200
    timeout: 1s

exporters:
  googlecloud:
    project: %s
    log:
      default_log_name: hugo-otel
    metric:
      prefix: custom.googleapis.com/hugo
  googlemanagedprometheus:
    project: %s

service:
  extensions: [health_check]
  telemetry:
    logs:
      encoding: json
  pipelines:
    traces:
      receivers: [otlp]
      processors: [memory_limiter, batch]
      exporters: [googlecloud]
    metrics/googlecloud:
      receivers: [otlp]
      processors: [memory_limiter, batch]
      exporters: [googlecloud]
    metrics/gmp:
      receivers: [otlp]
      processors: [memory_limiter, batch]
      exporters: [googlemanagedprometheus]
    logs:
      receivers: [otlp]
      processors: [memory_limiter, batch]
      exporters: [googlecloud]
`, projectID, projectID)
}

// DefaultLocalConfigYAML returns the offline JSONL file-exporter collector
// configuration used for local Compose and CI parity.
func DefaultLocalConfigYAML() string {
	return `extensions:
  health_check:
    endpoint: 127.0.0.1:13133

receivers:
  otlp:
    protocols:
      grpc:
        endpoint: 0.0.0.0:4317
      http:
        endpoint: 0.0.0.0:4318

processors:
  batch:
    timeout: 1s
    send_batch_size: 256

exporters:
  file/metrics:
    path: /var/lib/hugo/otel/metrics.jsonl
    flush_interval: 1s
  file/traces:
    path: /var/lib/hugo/otel/traces.jsonl
    flush_interval: 1s
  file/logs:
    path: /var/lib/hugo/otel/logs.jsonl
    flush_interval: 1s
  debug:
    verbosity: basic

service:
  extensions: [health_check]
  pipelines:
    metrics:
      receivers: [otlp]
      processors: [batch]
      exporters: [file/metrics, debug]
    traces:
      receivers: [otlp]
      processors: [batch]
      exporters: [file/traces, debug]
    logs:
      receivers: [otlp]
      processors: [batch]
      exporters: [file/logs, debug]
`
}

// SanitizeText scrubs any credential-like token patterns from strings before
// they are returned in API responses or emitted to structured logs.
func SanitizeText(s string) string {
	out := s
	for _, pat := range rawSecretPatterns {
		out = pat.ReplaceAllString(out, "[REDACTED]")
	}
	return out
}

func containsRawSecret(s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	for _, pat := range rawSecretPatterns {
		if pat.MatchString(s) {
			return true
		}
	}
	return false
}

// ConfigDigest computes a deterministic SHA-256 digest of config text.
func ConfigDigest(configText string) string {
	sum := sha256.Sum256([]byte(configText))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// IsValidReloadMode reports whether mode is a recognized supervisor reload mode.
func IsValidReloadMode(mode string) bool {
	switch strings.TrimSpace(mode) {
	case ReloadModeSighupThenRestart, ReloadModeRestartOnly, ReloadModeSighupOnly:
		return true
	default:
		return false
	}
}

// ValidateConfig performs deterministic, pure, secret-safe validation of a
// candidate OpenTelemetry Collector configuration without mutating any state.
func ValidateConfig(input ConfigInput) ValidationResult {
	var errs []ValidationError
	addErr := func(path, code, msg string) {
		errs = append(errs, ValidationError{
			Code:    code,
			Path:    path,
			Message: SanitizeText(msg),
		})
	}

	raw := input.ConfigText
	trimmed := strings.TrimSpace(raw)

	if trimmed == "" {
		addErr("config_text", "config_empty", "collector config_text is required and must not be empty")
	} else if len(raw) > MaxConfigBytes {
		addErr("config_text", "config_too_large", fmt.Sprintf("collector config_text exceeds maximum size of %d bytes", MaxConfigBytes))
	}

	reloadMode := strings.TrimSpace(input.ReloadMode)
	if reloadMode != "" && !IsValidReloadMode(reloadMode) {
		addErr("reload_mode", "invalid_reload_mode", "reload_mode must be one of: sighup_then_restart, restart_only, sighup_only")
	}

	explicitMode := strings.ToLower(strings.TrimSpace(input.ExporterMode))
	if explicitMode != "" &&
		explicitMode != ExporterModeGoogleCloud &&
		explicitMode != ExporterModeFile &&
		explicitMode != ExporterModeOTLP {
		addErr("exporter_mode", "invalid_exporter_mode", "exporter_mode must be one of: googlecloud, file, otlp")
	}

	// Scan raw text, summary, and reason for inline secret literals before parsing YAML so even
	// malformed configs or operator metadata containing leaked keys fail deterministically and never echo values.
	if containsRawSecret(input.Summary) {
		addErr("summary", "embedded_secret_forbidden", "summary must not contain credentials")
	}
	if containsRawSecret(input.Reason) {
		addErr("reason", "embedded_secret_forbidden", "reason must not contain credentials")
	}
	if trimmed != "" && containsRawSecret(raw) {
		addErr("config_text", "embedded_secret_forbidden", "plaintext secrets are forbidden in OTel collector config; reference platform secrets via environment placeholders")
	}

	var doc map[string]any
	parsedOK := false
	if trimmed != "" && len(raw) <= MaxConfigBytes {
		if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
			addErr("config_text", "yaml_syntax_error", "collector config_text is not valid YAML: "+SanitizeText(err.Error()))
		} else if len(doc) == 0 {
			addErr("config_text", "yaml_root_empty", "collector config_text must be a non-empty YAML mapping")
		} else {
			parsedOK = true
		}
	}

	detectedMode := explicitMode
	resolvedProject := strings.TrimSpace(input.ProjectID)

	if parsedOK {
		// Walk YAML tree for sensitive keys with literal plaintext values.
		secretPaths := findSecretPaths(doc, "")
		for _, p := range secretPaths {
			addErr(p, "embedded_secret_forbidden", "plaintext secrets are forbidden in OTel collector config; reference platform secrets via environment placeholders")
		}

		// 1. extensions.health_check is required for post-reload/restart /healthz verification.
		exts, hasExts := asStringMap(doc["extensions"])
		if !hasExts || len(exts) == 0 {
			addErr("extensions", "missing_extensions", "extensions section with health_check is required")
		} else if _, ok := exts["health_check"]; !ok {
			addErr("extensions.health_check", "missing_health_check", "extensions.health_check is required for collector readiness verification")
		}

		// 2. receivers.otlp is required so HUGO services can export OTLP signals.
		receivers, hasReceivers := asStringMap(doc["receivers"])
		if !hasReceivers || len(receivers) == 0 {
			addErr("receivers", "missing_receivers", "receivers section with otlp is required")
		} else if !hasComponentKey(receivers, "otlp") {
			addErr("receivers.otlp", "missing_otlp_receiver", "receivers.otlp is required for OTLP ingestion")
		}

		// 3. processors (optional map, validate type if present).
		processors, hasProcessors := asStringMap(doc["processors"])
		if _, exists := doc["processors"]; exists && !hasProcessors {
			addErr("processors", "invalid_processors", "processors must be a YAML mapping")
		}

		// 4. exporters (required, non-empty).
		exporters, hasExporters := asStringMap(doc["exporters"])
		if !hasExporters || len(exporters) == 0 {
			addErr("exporters", "missing_exporters", "exporters section must define at least one exporter")
		}

		// 5. service.extensions & service.pipelines.
		serviceMap, hasService := asStringMap(doc["service"])
		if !hasService || len(serviceMap) == 0 {
			addErr("service", "missing_service", "service section with extensions and pipelines is required")
		} else {
			svcExts := asStringSlice(serviceMap["extensions"])
			if !containsString(svcExts, "health_check") {
				addErr("service.extensions", "health_check_not_enabled", "service.extensions must include health_check")
			}

			pipelines, hasPipelines := asStringMap(serviceMap["pipelines"])
			if !hasPipelines || len(pipelines) == 0 {
				addErr("service.pipelines", "missing_pipelines", "service.pipelines must define at least one telemetry pipeline")
			} else {
				pipelineNames := sortedKeys(pipelines)
				for _, pname := range pipelineNames {
					baseSignal := strings.SplitN(pname, "/", 2)[0]
					if baseSignal != "traces" && baseSignal != "metrics" && baseSignal != "logs" {
						addErr("service.pipelines."+pname, "invalid_pipeline_signal", "pipeline name must start with traces, metrics, or logs")
					}
					pmap, ok := asStringMap(pipelines[pname])
					if !ok {
						addErr("service.pipelines."+pname, "invalid_pipeline", "pipeline definition must be a YAML mapping")
						continue
					}
					pRecs := asStringSlice(pmap["receivers"])
					if len(pRecs) == 0 {
						addErr("service.pipelines."+pname+".receivers", "empty_pipeline_receivers", "pipeline must reference at least one receiver")
					} else if hasReceivers {
						for _, rName := range pRecs {
							if _, exists := receivers[rName]; !exists {
								addErr("service.pipelines."+pname+".receivers", "unknown_receiver", fmt.Sprintf("pipeline references undefined receiver %q", rName))
							}
						}
					}

					pProcs := asStringSlice(pmap["processors"])
					if len(pProcs) > 0 {
						for _, procName := range pProcs {
							if _, exists := processors[procName]; !exists {
								addErr("service.pipelines."+pname+".processors", "unknown_processor", fmt.Sprintf("pipeline references undefined processor %q", procName))
							}
						}
					}

					pExps := asStringSlice(pmap["exporters"])
					if len(pExps) == 0 {
						addErr("service.pipelines."+pname+".exporters", "empty_pipeline_exporters", "pipeline must reference at least one exporter")
					} else if hasExporters {
						for _, eName := range pExps {
							if _, exists := exporters[eName]; !exists {
								addErr("service.pipelines."+pname+".exporters", "unknown_exporter", fmt.Sprintf("pipeline references undefined exporter %q", eName))
							}
						}
					}
				}
			}
		}

		// 6. Infer/validate exporter_mode & project_id against configured exporters.
		if hasExporters && len(exporters) > 0 {
			hasGCPExporter := hasExporterKind(exporters, "googlecloud") || hasExporterKind(exporters, "googlemanagedprometheus")
			hasFileExporter := hasExporterKind(exporters, "file")
			hasOTLPExporter := hasExporterKind(exporters, "otlp") || hasExporterKind(exporters, "otlphttp")

			if detectedMode == "" {
				switch {
				case hasGCPExporter:
					detectedMode = ExporterModeGoogleCloud
				case hasFileExporter:
					detectedMode = ExporterModeFile
				case hasOTLPExporter:
					detectedMode = ExporterModeOTLP
				}
			}

			// Validate literal (and env-fallback) GCP project values on every googlecloud* /
			// googlemanagedprometheus* exporter even when project_id is supplied explicitly.
			for _, expKey := range sortedKeys(exporters) {
				base := strings.SplitN(expKey, "/", 2)[0]
				if base != "googlecloud" && base != "googlemanagedprometheus" {
					continue
				}
				m, ok := asStringMap(exporters[expKey])
				if !ok {
					continue
				}
				proj, ok := m["project"].(string)
				if !ok {
					continue
				}
				proj = strings.TrimSpace(proj)
				if proj == "" {
					continue
				}
				if !envRefPattern.MatchString(proj) {
					if !gcpProjectIDPattern.MatchString(proj) {
						addErr("exporters."+expKey+".project", "invalid_project_id", "exporter project must be a valid GCP project ID (6-30 lowercase letters, digits, or hyphens)")
					}
				} else if idx := strings.Index(proj, ":-"); idx > 0 && strings.HasSuffix(proj, "}") {
					fallback := strings.TrimSpace(proj[idx+2 : len(proj)-1])
					if fallback != "" && !gcpProjectIDPattern.MatchString(fallback) {
						addErr("exporters."+expKey+".project", "invalid_project_id", "exporter project fallback must be a valid GCP project ID (6-30 lowercase letters, digits, or hyphens)")
					}
				}
			}

			switch detectedMode {
			case ExporterModeGoogleCloud:
				if !hasGCPExporter {
					addErr("exporters", "exporter_mode_mismatch", "exporter_mode googlecloud requires a googlecloud or googlemanagedprometheus exporter")
				}
				if resolvedProject == "" {
					resolvedProject = extractGCPProject(exporters)
				}
				if resolvedProject == "" {
					resolvedProject = strings.TrimSpace(input.FallbackProjectID)
				}
				if resolvedProject == "" {
					resolvedProject = DefaultProjectID
				}
			case ExporterModeFile:
				if !hasFileExporter {
					addErr("exporters", "exporter_mode_mismatch", "exporter_mode file requires at least one file exporter")
				}
			case ExporterModeOTLP:
				if !hasOTLPExporter {
					addErr("exporters", "exporter_mode_mismatch", "exporter_mode otlp requires at least one otlp or otlphttp exporter")
				}
			}
		}
	}

	// Validate GCP project_id format whenever present (skip env var placeholders).
	if resolvedProject != "" && !envRefPattern.MatchString(resolvedProject) {
		if !gcpProjectIDPattern.MatchString(resolvedProject) {
			addErr("project_id", "invalid_project_id", "project_id must be a valid GCP project ID (6-30 lowercase letters, digits, or hyphens)")
		}
	}

	// Deduplicate and deterministically sort validation errors.
	errs = dedupeAndSortErrors(errs)

	res := ValidationResult{
		OK:           len(errs) == 0,
		Errors:       errs,
		ExporterMode: detectedMode,
		ProjectID:    resolvedProject,
		ReloadMode:   reloadMode,
	}

	if res.OK {
		res.Digest = ConfigDigest(raw)
		res.Messages = []string{"config accepted"}
	} else {
		msgs := make([]string, 0, len(errs))
		for _, e := range errs {
			msgs = append(msgs, fmt.Sprintf("%s: %s (%s)", e.Path, e.Message, e.Code))
		}
		res.Messages = msgs
	}
	return res
}

func findSecretPaths(node any, prefix string) []string {
	var found []string
	switch v := node.(type) {
	case map[string]any:
		keys := sortedKeys(v)
		for _, k := range keys {
			path := k
			if prefix != "" {
				path = prefix + "." + k
			}
			val := v[k]
			if isSensitiveKey(k) {
				switch sv := val.(type) {
				case string:
					trimmed := strings.TrimSpace(sv)
					if trimmed != "" && !isSecretReference(trimmed) {
						found = append(found, path)
						continue
					}
				case nil, map[string]any, []any:
					// Recurse into nested collections or ignore explicit null.
				default:
					// Non-string scalar (e.g. password: 12345678, api_key: true) on a sensitive key.
					found = append(found, path)
					continue
				}
			}
			found = append(found, findSecretPaths(val, path)...)
		}
	case []any:
		for i, elem := range v {
			path := fmt.Sprintf("%s[%d]", prefix, i)
			found = append(found, findSecretPaths(elem, path)...)
		}
	case string:
		if !isSecretReference(strings.TrimSpace(v)) {
			for _, pat := range rawSecretPatterns {
				if pat.MatchString(v) {
					p := prefix
					if p == "" {
						p = "config_text"
					}
					found = append(found, p)
					break
				}
			}
		}
	}
	return found
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, tok := range sensitiveKeyTokens {
		if lower == tok || strings.HasSuffix(lower, "_"+tok) || strings.HasSuffix(lower, "-"+tok) {
			return true
		}
	}
	return false
}

func isSecretReference(val string) bool {
	if secretEnvRefPattern.MatchString(val) || bearerEnvRefPattern.MatchString(val) {
		return true
	}
	lower := strings.ToLower(val)
	for _, p := range secretRefPrefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

func extractGCPProject(exporters map[string]any) string {
	for _, k := range sortedKeys(exporters) {
		base := strings.SplitN(k, "/", 2)[0]
		if base != "googlecloud" && base != "googlemanagedprometheus" {
			continue
		}
		m, ok := asStringMap(exporters[k])
		if !ok {
			continue
		}
		if proj, ok := m["project"].(string); ok {
			proj = strings.TrimSpace(proj)
			if proj != "" && !envRefPattern.MatchString(proj) {
				return proj
			}
			// Handle `${env:GOOGLE_CLOUD_PROJECT:-hugo-517401}` fallback value.
			if idx := strings.Index(proj, ":-"); idx > 0 && strings.HasSuffix(proj, "}") {
				fallback := strings.TrimSpace(proj[idx+2 : len(proj)-1])
				if fallback != "" {
					return fallback
				}
			}
		}
	}
	return ""
}

func hasComponentKey(m map[string]any, kind string) bool {
	for k := range m {
		if k == kind || strings.HasPrefix(k, kind+"/") {
			return true
		}
	}
	return false
}

func hasExporterKind(exporters map[string]any, kind string) bool {
	return hasComponentKey(exporters, kind)
}

func asStringMap(v any) (map[string]any, bool) {
	if v == nil {
		return nil, false
	}
	if m, ok := v.(map[string]any); ok {
		return m, true
	}
	return nil, false
}

func asStringSlice(v any) []string {
	switch s := v.(type) {
	case []string:
		return s
	case []any:
		out := make([]string, 0, len(s))
		for _, item := range s {
			if str, ok := item.(string); ok && strings.TrimSpace(str) != "" {
				out = append(out, strings.TrimSpace(str))
			}
		}
		return out
	default:
		return nil
	}
}

func containsString(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func dedupeAndSortErrors(in []ValidationError) []ValidationError {
	if len(in) == 0 {
		return nil
	}
	sort.Slice(in, func(i, j int) bool {
		if in[i].Path != in[j].Path {
			return in[i].Path < in[j].Path
		}
		if in[i].Code != in[j].Code {
			return in[i].Code < in[j].Code
		}
		return in[i].Message < in[j].Message
	})
	out := make([]ValidationError, 0, len(in))
	for _, e := range in {
		if len(out) > 0 && out[len(out)-1] == e {
			continue
		}
		out = append(out, e)
	}
	return out
}
