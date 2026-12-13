package parity

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ParityResponse captures the HTTP status, headers, and decoded JSON body returned by
// either hugod's local API or hugo-cloud over the tunnel.
type ParityResponse struct {
	Status  int
	Headers map[string]string
	Raw     []byte
	Body    any
}

// FieldDiff describes a single parity discrepancy between local and cloud
// responses, naming both the OpenAPI operationId and the exact JSON field path.
type FieldDiff struct {
	OperationID string
	Field       string
	Kind        string // "status", "missing_in_cloud", "extra_in_cloud", "value_mismatch", "length_mismatch"
	LocalValue  any
	CloudValue  any
}

func (d FieldDiff) Error() string {
	return fmt.Sprintf("parity mismatch operation=%s field=%s kind=%s local=%v cloud=%v",
		d.OperationID, d.Field, d.Kind, d.LocalValue, d.CloudValue)
}

// ComparisonError aggregates every parity discrepancy for a single operation.
type ComparisonError struct {
	OperationID string
	Diffs       []FieldDiff
}

func (e *ComparisonError) Error() string {
	parts := make([]string, 0, len(e.Diffs))
	for _, d := range e.Diffs {
		parts = append(parts, d.Error())
	}
	return strings.Join(parts, "; ")
}

var (
	ulidRe = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// volatileKeys are keys whose values legitimately differ across independent
// local vs cloud instances (generated IDs, timestamps, request IDs, and
// transient run execution state that can transition asynchronously).
var volatileKeys = map[string]struct{}{
	"id":                  {},
	"bot_id":              {},
	"conversation_id":     {},
	"message_id":          {},
	"run_id":              {},
	"root_run_id":         {},
	"approval_id":         {},
	"routine_id":          {},
	"skill_id":            {},
	"trigger_id":          {},
	"revision_id":         {},
	"device_id":           {},
	"computer_id":         {},
	"request_id":          {},
	"trace_id":            {},
	"created_at":          {},
	"updated_at":          {},
	"started_at":          {},
	"ended_at":            {},
	"finished_at":         {},
	"answered_at":         {},
	"expires_at":          {},
	"last_seen_at":        {},
	"next_fire_at":        {},
	"last_fired_at":       {},
	"deleted_at":          {},
	"timestamp":           {},
	"etag":                {},
	"next_cursor":         {},
	"cursor":              {},
	"active_revision_id":  {},
	"current_revision_id": {},
	"content_sha":         {},
	"sha":                 {},
}

func isVolatileKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	if _, ok := volatileKeys[k]; ok {
		return true
	}
	return strings.HasSuffix(k, "_id") || strings.HasSuffix(k, "_at")
}

func normalizeScalar(key string, v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	if isVolatileKey(key) {
		if s == "" {
			return ""
		}
		return "<VOLATILE:" + strings.ToLower(key) + ">"
	}
	if ulidRe.MatchString(s) {
		return "<ULID>"
	}
	if uuidRe.MatchString(s) {
		return "<UUID>"
	}
	if len(s) >= 20 && (strings.Contains(s, "T") || strings.Contains(s, "Z")) {
		if _, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return "<TIMESTAMP>"
		}
	}
	return s
}

// NormalizeValue returns a deep copy of v with volatile IDs and timestamps
// replaced by canonical placeholders so structurally equivalent payloads compare equal.
func NormalizeValue(key string, v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, child := range val {
			out[k] = NormalizeValue(k, child)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = NormalizeValue("", item)
		}
		return out
	default:
		return normalizeScalar(key, v)
	}
}

// DecodeJSONBody decodes raw JSON bytes using standard float64 numbers into any.
func DecodeJSONBody(raw []byte) (any, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	var out any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CompareResponses compares status and normalized JSON bodies for operationID.
// Any field present locally and absent in cloud (or vice versa) or any value
// mismatch returns a *ComparisonError naming both operationID and the exact field path.
func CompareResponses(operationID string, localResp, cloudResp ParityResponse) error {
	var diffs []FieldDiff
	if localResp.Status != cloudResp.Status {
		diffs = append(diffs, FieldDiff{
			OperationID: operationID,
			Field:       "$status",
			Kind:        "status",
			LocalValue:  localResp.Status,
			CloudValue:  cloudResp.Status,
		})
	}

	localNorm := NormalizeValue("", localResp.Body)
	cloudNorm := NormalizeValue("", cloudResp.Body)
	diffValues(operationID, "", localNorm, cloudNorm, &diffs)

	if len(diffs) > 0 {
		return &ComparisonError{
			OperationID: operationID,
			Diffs:       diffs,
		}
	}
	return nil
}

func joinPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

func diffValues(opID, path string, localVal, cloudVal any, diffs *[]FieldDiff) {
	if localVal == nil && cloudVal == nil {
		return
	}
	lMap, lIsMap := localVal.(map[string]any)
	cMap, cIsMap := cloudVal.(map[string]any)
	if lIsMap && cIsMap {
		keys := make([]string, 0, len(lMap)+len(cMap))
		seen := make(map[string]struct{}, len(lMap)+len(cMap))
		for k := range lMap {
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
		for k := range cMap {
			if _, ok := seen[k]; !ok {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			childPath := joinPath(path, k)
			lv, lOK := lMap[k]
			cv, cOK := cMap[k]
			if lOK && !cOK {
				*diffs = append(*diffs, FieldDiff{
					OperationID: opID,
					Field:       childPath,
					Kind:        "missing_in_cloud",
					LocalValue:  lv,
					CloudValue:  nil,
				})
				continue
			}
			if !lOK && cOK {
				*diffs = append(*diffs, FieldDiff{
					OperationID: opID,
					Field:       childPath,
					Kind:        "extra_in_cloud",
					LocalValue:  nil,
					CloudValue:  cv,
				})
				continue
			}
			diffValues(opID, childPath, lv, cv, diffs)
		}
		return
	}

	lSlice, lIsSlice := localVal.([]any)
	cSlice, cIsSlice := cloudVal.([]any)
	if lIsSlice && cIsSlice {
		if len(lSlice) != len(cSlice) {
			field := path
			if field == "" {
				field = "$root"
			}
			*diffs = append(*diffs, FieldDiff{
				OperationID: opID,
				Field:       field,
				Kind:        "length_mismatch",
				LocalValue:  len(lSlice),
				CloudValue:  len(cSlice),
			})
			return
		}
		for i := range lSlice {
			elemPath := fmt.Sprintf("%s[%d]", path, i)
			if path == "" {
				elemPath = fmt.Sprintf("[%d]", i)
			}
			diffValues(opID, elemPath, lSlice[i], cSlice[i], diffs)
		}
		return
	}

	if !reflect.DeepEqual(localVal, cloudVal) {
		field := path
		if field == "" {
			field = "$root"
		}
		*diffs = append(*diffs, FieldDiff{
			OperationID: opID,
			Field:       field,
			Kind:        "value_mismatch",
			LocalValue:  localVal,
			CloudValue:  cloudVal,
		})
	}
}

// ExtractJSONField traverses dot-separated path segments in decoded JSON.
func ExtractJSONField(body any, path string) (string, bool) {
	cur := body
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return "", false
		}
		next, ok := m[seg]
		if !ok || next == nil {
			return "", false
		}
		cur = next
	}
	s, ok := cur.(string)
	if !ok {
		return fmt.Sprintf("%v", cur), true
	}
	return s, true
}
