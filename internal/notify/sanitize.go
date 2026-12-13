package notify

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/hugo-ai/hugo/internal/httpx"
)

// idShapeRe validates canonical 26-character uppercase alphanumeric IDs
// (including seed identifiers such as 01J00000000000000000GLOB01 that lie
// outside strict Crockford base32).
var idShapeRe = regexp.MustCompile(`^[0-9A-Z]{26}$`)

func isValidIDShape(s string) bool {
	return idShapeRe.MatchString(s)
}

const (
	MaxTitleLength    = 200
	MaxBodyLength     = 4000
	MaxURLLength      = 2048
	MaxCategoryLength = 64
	redactedValue     = "[REDACTED]"
)

var secretKeySubstrings = []string{
	"secret",
	"password",
	"passwd",
	"token",
	"api_key",
	"apikey",
	"authorization",
	"cookie",
	"private_key",
	"privatekey",
	"credential",
	"access_key",
	"bearer",
}

// ValidateMediaURL validates an optional icon_url or image_url, permitting
// strictly HTTPS URLs with a non-empty host (rejecting javascript:, data:, etc.).
func ValidateMediaURL(raw, pointer string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > MaxURLLength || containsControlChar(trimmed) {
		return "", &httpx.FieldError{Field: pointer, Message: "URL exceeds maximum length or contains control characters"}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", &httpx.FieldError{Field: pointer, Message: "must be a valid HTTPS URL"}
	}
	if !strings.EqualFold(u.Scheme, "https") || strings.TrimSpace(u.Host) == "" {
		return "", &httpx.FieldError{Field: pointer, Message: "must use https:// with a valid host"}
	}
	return trimmed, nil
}

// ValidateActionURL validates an optional action_url, permitting strictly
// https:// or hugo:// deep links (rejecting javascript:, data:, vbscript:, etc.).
func ValidateActionURL(raw, pointer string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > MaxURLLength || containsControlChar(trimmed) {
		return "", &httpx.FieldError{Field: pointer, Message: "action_url exceeds maximum length or contains control characters"}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", &httpx.FieldError{Field: pointer, Message: "action_url must be a valid https:// or hugo:// URI"}
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
		if strings.TrimSpace(u.Host) == "" {
			return "", &httpx.FieldError{Field: pointer, Message: "https action_url must include a host"}
		}
	case "hugo":
		if strings.TrimSpace(u.Host) == "" && strings.TrimSpace(u.Path) == "" {
			return "", &httpx.FieldError{Field: pointer, Message: "hugo:// action_url must include a target path"}
		}
	default:
		return "", &httpx.FieldError{Field: pointer, Message: "action_url must use https:// or hugo:// scheme"}
	}
	return trimmed, nil
}

// ScrubMetadata returns a deep copy of metadata with secret keys and
// credential-shaped values redacted so secrets never reach the notification
// store, push providers, or SSE event stream (F33).
func ScrubMetadata(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if isSecretKey(k) {
			out[k] = redactedValue
			continue
		}
		out[k] = scrubValue(v)
	}
	return out
}

func scrubValue(v any) any {
	switch tv := v.(type) {
	case string:
		if looksLikeSecretValue(tv) {
			return redactedValue
		}
		return tv
	case map[string]any:
		return ScrubMetadata(tv)
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = scrubValue(item)
		}
		return out
	default:
		return v
	}
}

func isSecretKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, sub := range secretKeySubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func looksLikeSecretValue(val string) bool {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "bearer ") || strings.HasPrefix(lower, "basic ") {
		return true
	}
	for _, prefix := range []string{"sk-", "sk_", "pk_live_", "rk_live_", "ghp_", "gho_", "xoxb-", "xoxp-", "xai-", "hugo_ak_"} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	// Redact JWT-shaped 3-part tokens starting with eyJ.
	if strings.HasPrefix(trimmed, "eyJ") && strings.Count(trimmed, ".") == 2 && len(trimmed) >= 32 {
		return true
	}
	return false
}

func containsControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// buildPushData constructs a flat string map passed to ports.Push.Send carrying
// rich notification fields and scrubbed metadata.
func buildPushData(notifID string, reqTitle, iconURL, imageURL, actionURL, priority, category string, metadata map[string]any) map[string]string {
	data := map[string]string{
		"notification_id": notifID,
		"priority":        priority,
	}
	if reqTitle != "" {
		data["title"] = reqTitle
	}
	if iconURL != "" {
		data["icon_url"] = iconURL
	}
	if imageURL != "" {
		data["image_url"] = imageURL
	}
	if actionURL != "" {
		data["action_url"] = actionURL
	}
	if category != "" {
		data["category"] = category
	}
	for k, v := range metadata {
		if strings.TrimSpace(k) == "" {
			continue
		}
		data["meta."+k] = fmt.Sprint(v)
	}
	return data
}
