// Package kv implements HUGO's typed key-value memory service, secret
// rejection scrubber, collab.KVSnapshot provider, host<->cloud LWW sync, and
// policy-gated kv_* agent tools (CAP-MEM-KV-CALENDAR-01, D-082).
package kv

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	storekv "github.com/hugo-ai/hugo/internal/store/kv"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CodeSecretValueRejected is the stable RFC 9457 error code returned when a
	// KV value looks like a secret, credential, API key, or token (HTTP 422).
	CodeSecretValueRejected = "secret_value_rejected"

	// EventTypeKVChanged is the event name published on ports.Bus whenever a KV
	// entry is set, deleted, or expires. Values are never included.
	EventTypeKVChanged = "kv.changed"

	// DefaultPinnedBudgetBytes is the default ctx.kv.pinned snapshot budget.
	DefaultPinnedBudgetBytes = 2048
)

var (
	// ErrSecretValueRejected indicates a write value matched a secret pattern or
	// registered secret and was refused (HTTP 422 secret_value_rejected).
	ErrSecretValueRejected = fmt.Errorf("%w: secret value rejected", ports.ErrInvalidInput)

	// ErrPolicyDenied indicates policy.Decide or approval refused a KV tool call.
	ErrPolicyDenied = errors.New("kv: action denied by policy")

	// ErrAuditUnavailable indicates the pre-dispatch audit trail failed closed.
	ErrAuditUnavailable = errors.New("kv: audit trail unavailable")
)

var secretDetectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{16,}`),
	regexp.MustCompile(`\bsk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{20,}\b`),
	regexp.MustCompile(`\bxai-[A-Za-z0-9_-]{20,}\b`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
	regexp.MustCompile(`\b(?:sk|rk)_live_[0-9A-Za-z]{16,}\b`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
	regexp.MustCompile(`(?i)\b(?:api[_-]?key|secret[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|password|passwd|private[_-]?key|x-api-key|x-hugo-token|x-auth-token|x-bf-vk)\b\s*[:=]\s*["']?[A-Za-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`(?i)\b(?:postgres(?:ql)?|mysql|redis|rediss|mongodb(?:\+srv)?|https?)://[^/\s:@]+:[^/\s@]+@`),
}

// FieldValidationError carries an RFC 6901 JSON pointer and optional machine code
// for 422 responses.
type FieldValidationError struct {
	Code    string
	Field   string
	Message string
	Cause   error
}

func (e *FieldValidationError) Error() string {
	if e == nil {
		return ports.ErrInvalidInput.Error()
	}
	if e.Message != "" {
		return e.Message
	}
	return "validation failed"
}

func (e *FieldValidationError) Pointer() string {
	if e == nil {
		return ""
	}
	return e.Field
}

func (e *FieldValidationError) Unwrap() error {
	if e != nil && e.Cause != nil {
		return e.Cause
	}
	return ports.ErrInvalidInput
}

// ValidateAndEncodeValue validates value against declared valueType, rejects
// values containing secrets (via CheckSecrets), encodes canonical compact JSON,
// and enforces maxBytes. Returned errors never include raw value bytes.
func ValidateAndEncodeValue(value any, valueType string, maxBytes int, scrubber ports.SecretScrubber) ([]byte, error) {
	if !storekv.ValidValueType(valueType) {
		return nil, &FieldValidationError{
			Field:   "/value_type",
			Message: fmt.Sprintf("unsupported value_type %q", valueType),
		}
	}
	if value == nil {
		return nil, &FieldValidationError{
			Field:   "/value",
			Message: "value is required",
		}
	}

	raw, err := marshalCompact(value)
	if err != nil {
		return nil, &FieldValidationError{
			Field:   "/value",
			Message: "value must be JSON serializable",
		}
	}

	if maxBytes <= 0 {
		maxBytes = storekv.DefaultMaxValueBytes
	}
	if len(raw) > maxBytes {
		return nil, &FieldValidationError{
			Field:   "/value",
			Message: fmt.Sprintf("encoded value size %d bytes exceeds limit of %d bytes", len(raw), maxBytes),
			Cause:   storekv.ErrTooLarge,
		}
	}

	decoded, err := decodeWithNumbers(raw)
	if err != nil {
		return nil, &FieldValidationError{
			Field:   "/value",
			Message: "value must be valid JSON",
		}
	}

	if err := checkTypedValue(decoded, valueType); err != nil {
		return nil, err
	}

	if ContainsSecret(decoded, raw, scrubber) {
		return nil, &FieldValidationError{
			Code:    CodeSecretValueRejected,
			Field:   "/value",
			Message: "value appears to contain a secret or credential and was rejected",
			Cause:   ErrSecretValueRejected,
		}
	}

	return raw, nil
}

func marshalCompact(v any) ([]byte, error) {
	if rm, ok := v.(json.RawMessage); ok {
		var buf bytes.Buffer
		if err := json.Compact(&buf, rm); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	if jb, ok := v.(storekv.JSON); ok {
		var buf bytes.Buffer
		if err := json.Compact(&buf, []byte(jb)); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	return json.Marshal(v)
}

func decodeWithNumbers(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func checkTypedValue(decoded any, valueType string) error {
	switch valueType {
	case storekv.ValueTypeString:
		if _, ok := decoded.(string); !ok {
			return &FieldValidationError{
				Field:   "/value",
				Message: "value must be a JSON string for value_type=string",
			}
		}
	case storekv.ValueTypeNumber:
		num, ok := decoded.(json.Number)
		if !ok {
			return &FieldValidationError{
				Field:   "/value",
				Message: "value must be a JSON number for value_type=number",
			}
		}
		f, err := strconv.ParseFloat(num.String(), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return &FieldValidationError{
				Field:   "/value",
				Message: "value must be a finite JSON number for value_type=number",
			}
		}
	case storekv.ValueTypeBoolean:
		if _, ok := decoded.(bool); !ok {
			return &FieldValidationError{
				Field:   "/value",
				Message: "value must be a JSON boolean for value_type=boolean",
			}
		}
	case storekv.ValueTypeDatetime:
		s, ok := decoded.(string)
		if !ok {
			return &FieldValidationError{
				Field:   "/value",
				Message: "value must be an RFC 3339 date-time string for value_type=datetime",
			}
		}
		if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
			return &FieldValidationError{
				Field:   "/value",
				Message: "value must be a valid RFC 3339 date-time string for value_type=datetime",
			}
		}
	case storekv.ValueTypeList:
		if _, ok := decoded.([]any); !ok {
			return &FieldValidationError{
				Field:   "/value",
				Message: "value must be a JSON array for value_type=list",
			}
		}
	case storekv.ValueTypeJSON:
		switch decoded.(type) {
		case map[string]any, []any:
		default:
			return &FieldValidationError{
				Field:   "/value",
				Message: "value must be a JSON object or array for value_type=json",
			}
		}
	default:
		return &FieldValidationError{
			Field:   "/value_type",
			Message: fmt.Sprintf("unsupported value_type %q", valueType),
		}
	}
	return nil
}

// ContainsSecret reports whether decoded or raw appears to hold a secret,
// credential, API key, token, or registered vault secret.
func ContainsSecret(decoded any, raw []byte, scrubber ports.SecretScrubber) bool {
	if len(raw) > 0 && stringLooksSecret(string(raw), scrubber) {
		return true
	}
	return walkValueForSecret(decoded, scrubber)
}

func walkValueForSecret(v any, scrubber ports.SecretScrubber) bool {
	switch tv := v.(type) {
	case string:
		return stringLooksSecret(tv, scrubber)
	case []any:
		for _, elem := range tv {
			if walkValueForSecret(elem, scrubber) {
				return true
			}
		}
	case map[string]any:
		for k, elem := range tv {
			if isSensitiveFieldName(k) {
				if s, ok := elem.(string); ok && len(strings.TrimSpace(s)) >= 6 {
					return true
				}
			}
			if walkValueForSecret(elem, scrubber) {
				return true
			}
		}
	}
	return false
}

func isSensitiveFieldName(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	switch lk {
	case "password", "passwd", "secret", "api_key", "apikey", "access_token", "refresh_token",
		"client_secret", "private_key", "auth_token", "bearer_token", "session_token", "token":
		return true
	default:
		return strings.HasSuffix(lk, "_secret") || strings.HasSuffix(lk, "_api_key") || strings.HasSuffix(lk, "_password")
	}
}

func stringLooksSecret(s string, scrubber ports.SecretScrubber) bool {
	if s == "" {
		return false
	}
	if scrubber != nil && scrubber.ScrubString(s) != s {
		return true
	}
	if telemetry.ScrubString(s, false) != s {
		return true
	}
	for _, re := range secretDetectionPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}
