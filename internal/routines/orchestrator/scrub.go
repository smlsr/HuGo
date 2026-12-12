package orchestrator

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/telemetry"
)

var (
	reOrchURLUserinfo = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^\s/@:]+:[^\s/@]+@)`)
	reOrchSecretKV    = regexp.MustCompile(`(?i)\b(authorization|cookie|x-bf-vk|password|passwd|secret|api[_-]?key|access[_-]?token|refresh[_-]?token|totp[_-]?seed|private[_-]?key)\s*[:=]\s*(?:Bearer\s+\S+|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s,;]+)`)
	reOrchBearer      = regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	reOrchPEM         = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]+-----[^-]+-----END [A-Z0-9 ]+-----`)
)

// scrubSecretText removes known runtime secrets (raw, URL-encoded, base64,
// JSON-escaped) plus credential/header/PEM/URL-userinfo patterns.
func scrubSecretText(s string, knownSecrets []string) string {
	if s == "" {
		return ""
	}
	out := s
	if len(knownSecrets) > 0 {
		variants := make([]string, 0, len(knownSecrets)*4)
		for _, raw := range knownSecrets {
			if len(raw) < 4 {
				continue
			}
			variants = append(variants,
				raw,
				url.QueryEscape(raw),
				base64.StdEncoding.EncodeToString([]byte(raw)),
				base64.RawStdEncoding.EncodeToString([]byte(raw)),
			)
			if jb, err := json.Marshal(raw); err == nil && len(jb) > 2 {
				variants = append(variants, string(jb[1:len(jb)-1]))
			}
		}
		sort.Slice(variants, func(i, j int) bool {
			if len(variants[i]) != len(variants[j]) {
				return len(variants[i]) > len(variants[j])
			}
			return variants[i] < variants[j]
		})
		for _, v := range variants {
			if len(v) >= 4 {
				out = strings.ReplaceAll(out, v, "[REDACTED]")
			}
		}
	}
	out = reOrchPEM.ReplaceAllString(out, "[REDACTED_PEM]")
	out = reOrchURLUserinfo.ReplaceAllString(out, "${1}[REDACTED]@")
	out = reOrchSecretKV.ReplaceAllString(out, "${1}=[REDACTED]")
	out = reOrchBearer.ReplaceAllString(out, "${1}[REDACTED]")
	out = telemetry.ScrubString(audit.RedactString(out), false)
	return out
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func firstMapString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if s, ok := v.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func mapBool(m map[string]any, key string) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	b, _ := v.(bool)
	return b
}

func extractStringListFromMap(m map[string]any, keys ...string) []string {
	var out []string
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch typed := v.(type) {
		case string:
			for _, part := range strings.Split(typed, ",") {
				if s := strings.TrimSpace(part); s != "" {
					out = append(out, s)
				}
			}
		case []string:
			for _, s := range typed {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		case []any:
			for _, elem := range typed {
				if s, ok := elem.(string); ok {
					if trimmed := strings.TrimSpace(s); trimmed != "" {
						out = append(out, trimmed)
					}
				}
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func extractFloatFromMap(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if f, err := parseNonNegFloat(v); err == nil {
				return f
			}
		}
	}
	return 0
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
