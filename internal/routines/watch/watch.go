// Package watch implements HUGO's routine watch triggers for URLs, commands,
// workspace folders, and MCP tool outputs (ticket RTN-WATCH; DESIGN.md §14,
// DOMAIN-FLOWS.md F8).
//
// Watch triggers poll on a validated interval between 5 minutes and 24 hours,
// hash canonicalized, secret-scrubbed source output, skip model invocation on
// unchanged ticks, and claim deterministic fires via internal/routines/fire
// with the new content hash as event_id and the bounded diff attached as
// untrusted input.
package watch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Domain limits and defaults frozen in docs/spec/DESIGN.md §14 and RTN-WATCH.
const (
	// MinInterval is the minimum allowed polling interval for watch triggers (5 minutes).
	MinInterval = fire.MinWatchInterval

	// MaxInterval is the maximum allowed polling interval for watch triggers (24 hours / 1 day).
	MaxInterval = 24 * time.Hour

	// DefaultMaxBodyBytes caps URL response bodies, command output, and MCP payloads (1 MiB).
	DefaultMaxBodyBytes = 1 << 20

	// DefaultMaxSnapshotBytes caps the scrubbed snapshot retained per watch for diffing (64 KiB).
	DefaultMaxSnapshotBytes = 64 * 1024

	// DefaultMaxDiffBytes caps the scrubbed diff attached as untrusted input (16 KiB).
	DefaultMaxDiffBytes = 16 * 1024

	// DefaultCheckTimeout bounds a single watch source check when unspecified.
	DefaultCheckTimeout = 30 * time.Second

	// MaxCheckTimeout is the upper bound on per-check timeout.
	MaxCheckTimeout = 5 * time.Minute

	// LogEvent is the canonical structured log event name for RTN-WATCH.
	LogEvent = "rtn.rtn_watch"

	maxRedirects       = 10
	maxDiffMatrixLines = 400
	maxTemplateOffset  = 10000
	execChunkBuffer    = 32
)

var (
	// ErrIntervalTooShort indicates a watch trigger interval below the 5-minute minimum.
	ErrIntervalTooShort = fmt.Errorf("%w: watch interval below 5-minute minimum", ports.ErrInvalidInput)

	// ErrIntervalTooLong indicates a watch trigger interval exceeding the 24-hour maximum.
	ErrIntervalTooLong = fmt.Errorf("%w: watch interval exceeds 24-hour maximum", ports.ErrInvalidInput)

	// ErrUnsupportedSource indicates an unrecognized watch source kind.
	ErrUnsupportedSource = fmt.Errorf("%w: unsupported watch source", ports.ErrInvalidInput)

	// ErrInvalidTemplate indicates malformed or unsupported {{...}} argument syntax.
	ErrInvalidTemplate = fmt.Errorf("%w: invalid watch template expression", ports.ErrInvalidInput)

	// ErrSourceUnavailable indicates the required runtime backend (HTTP, Box, or MCP) is not configured.
	ErrSourceUnavailable = errors.New("watch: source backend unavailable")

	// ErrHTTPStatus indicates a non-2xx HTTP status from a watched URL when AllowNon2xx is false.
	ErrHTTPStatus = errors.New("watch: unexpected http status")
)

// SourceKind enumerates the four canonical watch trigger sources.
type SourceKind string

const (
	SourceURL     SourceKind = "url"
	SourceCommand SourceKind = "command"
	SourceFiles   SourceKind = "files"
	SourceMCP     SourceKind = "mcp"
)

var allSourceKinds = []SourceKind{
	SourceURL,
	SourceCommand,
	SourceFiles,
	SourceMCP,
}

// AllSourceKinds returns a copy of all four canonical watch source kinds.
func AllSourceKinds() []SourceKind {
	return slices.Clone(allSourceKinds)
}

// Valid reports whether k is one of the four canonical watch source kinds.
func (k SourceKind) Valid() bool {
	return slices.Contains(allSourceKinds, k)
}

// Owner identifies which scheduler evaluates a watch trigger ("where the watched thing lives").
type Owner string

const (
	// OwnerAny matches watches owned by either scheduler.
	OwnerAny Owner = ""
	// OwnerCloud evaluates URL watches and cloud/gateway MCP watches on hugo-cloud.
	OwnerCloud Owner = "cloud"
	// OwnerLocal evaluates file, command, and local-MCP watches on hugod/companion.
	OwnerLocal Owner = "local"
)

// Valid reports whether o is a recognized watch owner value.
func (o Owner) Valid() bool {
	return o == OwnerAny || o == OwnerCloud || o == OwnerLocal
}

// Spec is the JSON schema for `watch` routine_triggers.spec.
type Spec struct {
	// Source identifies what is watched: "url", "command", "files", or "mcp".
	Source SourceKind `json:"source"`

	// Interval specifies the polling interval as a Go duration string or day shorthand
	// (for example "5m", "15m", "1h", "24h", "1d"). Must be between 5m and 24h.
	Interval string `json:"interval,omitempty"`

	// IntervalSeconds optionally specifies the polling interval in whole seconds
	// (300..86400). Mutually consistent with Interval if both are set.
	IntervalSeconds *int64 `json:"interval_seconds,omitempty"`

	// Owner optionally overrides default placement ("cloud" or "local").
	Owner Owner `json:"owner,omitempty"`

	// TZ / Timezone selects the IANA time zone used for {{today+2d}} template expansion (default UTC).
	TZ       string `json:"tz,omitempty"`
	Timezone string `json:"timezone,omitempty"`

	// FireOnInitial triggers a fire on the very first check instead of recording a silent baseline.
	FireOnInitial bool `json:"fire_on_initial,omitempty"`

	// TimeoutMs optionally bounds one check in milliseconds (defaults to 30s, max 5m).
	TimeoutMs int `json:"timeout_ms,omitempty"`

	// --- URL watch fields (SourceURL) ---
	URL         string            `json:"url,omitempty"`
	Method      string            `json:"method,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	AllowNon2xx bool              `json:"allow_non_2xx,omitempty"`

	// --- Command watch fields (SourceCommand) ---
	Command         string            `json:"command,omitempty"`
	Argv            []string          `json:"argv,omitempty"`
	Cwd             string            `json:"cwd,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
	RequireZeroExit bool              `json:"require_zero_exit,omitempty"`

	// --- Folder listing watch fields (SourceFiles) ---
	Path      string `json:"path,omitempty"`
	Recursive bool   `json:"recursive,omitempty"`
	Pattern   string `json:"pattern,omitempty"`

	// --- MCP tool output watch fields (SourceMCP) ---
	Server    string             `json:"server,omitempty"`
	Tool      string             `json:"tool,omitempty"`
	Args      map[string]any     `json:"args,omitempty"`
	Placement registry.Placement `json:"placement,omitempty"`
}

// ParseSpec decodes and validates a `watch` trigger's raw JSON specification.
func ParseSpec(raw json.RawMessage) (Spec, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return Spec{}, fmt.Errorf("%w: watch spec is required", ports.ErrInvalidInput)
	}
	var spec Spec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return Spec{}, fmt.Errorf("%w: invalid watch spec json", ports.ErrInvalidInput)
	}
	if err := spec.Validate(); err != nil {
		return Spec{}, err
	}
	return spec, nil
}

// EffectiveOwner returns which scheduler should evaluate s based on explicit
// Owner override or source/placement defaults (DESIGN.md §14).
func (s Spec) EffectiveOwner() Owner {
	if s.Owner == OwnerCloud || s.Owner == OwnerLocal {
		return s.Owner
	}
	switch s.Source {
	case SourceURL:
		return OwnerCloud
	case SourceMCP:
		if s.Placement == registry.RunsOnCloud || s.Placement == registry.RunsOnGateway {
			return OwnerCloud
		}
		return OwnerLocal
	default:
		return OwnerLocal
	}
}

// Location resolves s's IANA time zone (defaulting to UTC when omitted).
func (s Spec) Location() (*time.Location, error) {
	tz := strings.TrimSpace(s.TZ)
	if tz == "" {
		tz = strings.TrimSpace(s.Timezone)
	}
	if tz == "" {
		return time.UTC, nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid IANA timezone %q", ports.ErrInvalidInput, tz)
	}
	return loc, nil
}

// ResolvedInterval parses and validates s's polling interval against [5m, 24h].
func (s Spec) ResolvedInterval() (time.Duration, error) {
	rawStr := strings.TrimSpace(s.Interval)
	hasStr := rawStr != ""
	hasSec := s.IntervalSeconds != nil

	if !hasStr && !hasSec {
		return 0, fmt.Errorf("%w: watch interval is required (minimum %s, maximum %s)", ports.ErrInvalidInput, MinInterval, MaxInterval)
	}

	var parsed time.Duration
	if hasStr {
		d, err := parseIntervalDuration(rawStr)
		if err != nil {
			return 0, err
		}
		parsed = d
	}

	if hasSec {
		sec := *s.IntervalSeconds
		if sec <= 0 {
			return 0, fmt.Errorf("%w: watch interval_seconds (%d) must be at least %d seconds (5-minute minimum)", ErrIntervalTooShort, sec, int64(MinInterval/time.Second))
		}
		if sec > int64(MaxInterval/time.Second) {
			return 0, fmt.Errorf("%w: watch interval_seconds (%d) exceeds 24-hour maximum (%d seconds)", ErrIntervalTooLong, sec, int64(MaxInterval/time.Second))
		}
		secDur := time.Duration(sec) * time.Second
		if hasStr && parsed != secDur {
			return 0, fmt.Errorf("%w: interval %q conflicts with interval_seconds %d", ports.ErrInvalidInput, rawStr, sec)
		}
		parsed = secDur
	}

	if parsed < MinInterval {
		return 0, fmt.Errorf("%w: got %s (5-minute minimum is %s)", ErrIntervalTooShort, parsed, MinInterval)
	}
	if parsed > MaxInterval {
		return 0, fmt.Errorf("%w: got %s (24-hour maximum is %s)", ErrIntervalTooLong, parsed, MaxInterval)
	}
	return parsed, nil
}

func parseIntervalDuration(raw string) (time.Duration, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 0, fmt.Errorf("%w: watch interval is empty", ports.ErrInvalidInput)
	}
	if strings.HasSuffix(s, "d") {
		numStr := strings.TrimSpace(strings.TrimSuffix(s, "d"))
		if numStr != "" {
			if n, err := strconv.ParseFloat(numStr, 64); err == nil && n > 0 {
				// Guard against float64 -> time.Duration overflow before multiplying.
				if n > 365 {
					return 0, fmt.Errorf("%w: %q exceeds 24-hour maximum", ErrIntervalTooLong, raw)
				}
				return time.Duration(n * float64(24*time.Hour)), nil
			}
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid watch interval %q", ports.ErrInvalidInput, raw)
	}
	return d, nil
}

// Validate checks every structural, interval, template, path, and secret-hygiene
// invariant on s.
func (s Spec) Validate() error {
	if !s.Source.Valid() {
		return fmt.Errorf("%w: %q", ErrUnsupportedSource, s.Source)
	}
	if !s.Owner.Valid() {
		return fmt.Errorf("%w: invalid watch owner %q", ports.ErrInvalidInput, s.Owner)
	}
	if _, err := s.ResolvedInterval(); err != nil {
		return err
	}
	if _, err := s.Location(); err != nil {
		return err
	}
	if s.TimeoutMs < 0 || time.Duration(s.TimeoutMs)*time.Millisecond > MaxCheckTimeout {
		return fmt.Errorf("%w: timeout_ms must be between 0 and %d", ports.ErrInvalidInput, int(MaxCheckTimeout/time.Millisecond))
	}

	switch s.Source {
	case SourceURL:
		return s.validateURLSpec()
	case SourceCommand:
		return s.validateCommandSpec()
	case SourceFiles:
		return s.validateFilesSpec()
	case SourceMCP:
		return s.validateMCPSpec()
	default:
		return fmt.Errorf("%w: %q", ErrUnsupportedSource, s.Source)
	}
}

func (s Spec) validateURLSpec() error {
	rawURL := strings.TrimSpace(s.URL)
	if rawURL == "" {
		return fmt.Errorf("%w: url watch requires url", ports.ErrInvalidInput)
	}
	if err := ValidateTemplate(rawURL); err != nil {
		return err
	}
	expanded, err := ExpandTemplate(rawURL, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC), time.UTC)
	if err != nil {
		return err
	}
	if _, err := parseAndValidateURL(expanded, nil); err != nil {
		return err
	}
	method := strings.ToUpper(strings.TrimSpace(s.Method))
	if method != "" && method != http.MethodGet && method != http.MethodHead {
		return fmt.Errorf("%w: url watch method must be GET or HEAD, got %q", ports.ErrInvalidInput, s.Method)
	}
	for k, v := range s.Headers {
		if err := validateHeaderEntry(k, v); err != nil {
			return err
		}
		if err := ValidateTemplate(v); err != nil {
			return err
		}
	}
	return nil
}

func (s Spec) validateCommandSpec() error {
	cmd := strings.TrimSpace(s.Command)
	hasArgv := len(s.Argv) > 0
	if cmd == "" && !hasArgv {
		return fmt.Errorf("%w: command watch requires command or argv", ports.ErrInvalidInput)
	}
	if cmd != "" && hasArgv {
		return fmt.Errorf("%w: command watch cannot set both command and argv", ports.ErrInvalidInput)
	}
	if cmd != "" {
		if err := ValidateTemplate(cmd); err != nil {
			return err
		}
	}
	for i, arg := range s.Argv {
		if i == 0 && strings.TrimSpace(arg) == "" {
			return fmt.Errorf("%w: command watch argv[0] must be non-empty", ports.ErrInvalidInput)
		}
		if err := ValidateTemplate(arg); err != nil {
			return err
		}
	}
	if strings.TrimSpace(s.Cwd) != "" {
		if err := ValidateTemplate(s.Cwd); err != nil {
			return err
		}
		expanded, err := ExpandTemplate(s.Cwd, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC), time.UTC)
		if err != nil {
			return err
		}
		if _, err := confineBoxPath(expanded); err != nil {
			return err
		}
	}
	for k, v := range s.Env {
		if err := validateEnvEntry(k, v); err != nil {
			return err
		}
		if err := ValidateTemplate(v); err != nil {
			return err
		}
	}
	return nil
}

func (s Spec) validateFilesSpec() error {
	if strings.TrimSpace(s.Path) != "" {
		if err := ValidateTemplate(s.Path); err != nil {
			return err
		}
		expanded, err := ExpandTemplate(s.Path, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC), time.UTC)
		if err != nil {
			return err
		}
		if _, err := confineBoxPath(expanded); err != nil {
			return err
		}
	}
	if pat := strings.TrimSpace(s.Pattern); pat != "" {
		if _, err := path.Match(pat, "sample.txt"); err != nil {
			return fmt.Errorf("%w: invalid files watch pattern %q", ports.ErrInvalidInput, pat)
		}
	}
	return nil
}

func (s Spec) validateMCPSpec() error {
	if strings.TrimSpace(s.Server) == "" {
		return fmt.Errorf("%w: mcp watch requires server", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(s.Tool) == "" {
		return fmt.Errorf("%w: mcp watch requires tool", ports.ErrInvalidInput)
	}
	if s.Placement != "" && !s.Placement.Valid() {
		return fmt.Errorf("%w: invalid mcp placement %q", ports.ErrInvalidInput, s.Placement)
	}
	return ValidateArgs(s.Args)
}

// ValidateTrigger validates a fire.Trigger, enforcing watch spec rules whenever
// tr.Kind == fire.TriggerWatch.
func ValidateTrigger(tr fire.Trigger) error {
	if err := tr.Validate(); err != nil {
		return err
	}
	if tr.Kind == fire.TriggerWatch {
		if _, err := ParseSpec(tr.Spec); err != nil {
			return err
		}
	}
	return nil
}

// ValidateRoutine validates a fire.Routine and every attached watch trigger
// before saving (AC-2: refuses intervals below the 5-minute minimum).
func ValidateRoutine(r fire.Routine) error {
	if err := r.Validate(); err != nil {
		return err
	}
	for _, tr := range r.Triggers {
		if err := ValidateTrigger(tr); err != nil {
			return err
		}
	}
	return nil
}

// --- Template expansion ({{today+2d}}, {{yesterday}}, {{now-1h}}, ...) ---

var (
	reTemplateExpr = regexp.MustCompile(`^(today|date|yesterday|tomorrow|now)(?:\s*([+-])\s*(\d+)\s*([a-zA-Z]+))?(?:\s*\|\s*([a-zA-Z0-9_-]+))?$`)
)

// ValidateTemplate verifies that every {{...}} placeholder in s is syntactically
// valid and uses a supported watch date/time expression.
func ValidateTemplate(s string) error {
	_, err := ExpandTemplate(s, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC), time.UTC)
	return err
}

// ValidateArgs recursively verifies every string value inside args for valid
// {{...}} watch template syntax.
func ValidateArgs(args map[string]any) error {
	if len(args) == 0 {
		return nil
	}
	_, err := ExpandArgs(args, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC), time.UTC)
	return err
}

// ExpandArgs returns a deep-copied map with all string values recursively
// expanded for {{today+2d}} style expressions evaluated at now in loc.
func ExpandArgs(args map[string]any, now time.Time, loc *time.Location) (map[string]any, error) {
	if args == nil {
		return nil, nil
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		expanded, err := expandAny(v, now, loc)
		if err != nil {
			return nil, fmt.Errorf("arg %q: %w", k, err)
		}
		out[k] = expanded
	}
	return out, nil
}

func expandAny(v any, now time.Time, loc *time.Location) (any, error) {
	switch tv := v.(type) {
	case string:
		return ExpandTemplate(tv, now, loc)
	case map[string]any:
		return ExpandArgs(tv, now, loc)
	case []any:
		out := make([]any, len(tv))
		for i, elem := range tv {
			exp, err := expandAny(elem, now, loc)
			if err != nil {
				return nil, err
			}
			out[i] = exp
		}
		return out, nil
	case []string:
		out := make([]string, len(tv))
		for i, elem := range tv {
			exp, err := ExpandTemplate(elem, now, loc)
			if err != nil {
				return nil, err
			}
			out[i] = exp
		}
		return out, nil
	default:
		return v, nil
	}
}

// ExpandTemplate evaluates {{today}}, {{today+2d}}, {{today-7d}}, {{yesterday}},
// {{tomorrow}}, {{now}}, {{now+3h}}, and optional format suffixes (|date,
// |rfc3339, |unix) at now in loc (defaulting to UTC).
func ExpandTemplate(input string, now time.Time, loc *time.Location) (string, error) {
	if !strings.Contains(input, "{{") && !strings.Contains(input, "}}") {
		return input, nil
	}
	if loc == nil {
		loc = time.UTC
	}
	localNow := now.In(loc)

	var b strings.Builder
	b.Grow(len(input))
	cursor := 0
	for cursor < len(input) {
		openIdx := strings.Index(input[cursor:], "{{")
		closeIdx := strings.Index(input[cursor:], "}}")
		if closeIdx >= 0 && (openIdx < 0 || closeIdx < openIdx) {
			return "", fmt.Errorf("%w: unexpected closing delimiter '}}'", ErrInvalidTemplate)
		}
		if openIdx < 0 {
			b.WriteString(input[cursor:])
			break
		}
		b.WriteString(input[cursor : cursor+openIdx])
		exprStart := cursor + openIdx + 2
		relClose := strings.Index(input[exprStart:], "}}")
		if relClose < 0 {
			return "", fmt.Errorf("%w: unclosed template delimiter '{{'", ErrInvalidTemplate)
		}
		expr := strings.TrimSpace(input[exprStart : exprStart+relClose])
		if strings.Contains(expr, "{{") {
			return "", fmt.Errorf("%w: nested template delimiter in %q", ErrInvalidTemplate, expr)
		}
		val, err := evalTemplateExpr(expr, localNow)
		if err != nil {
			return "", err
		}
		b.WriteString(val)
		cursor = exprStart + relClose + 2
	}
	return b.String(), nil
}

func evalTemplateExpr(expr string, localNow time.Time) (string, error) {
	m := reTemplateExpr.FindStringSubmatch(strings.ToLower(strings.TrimSpace(expr)))
	if m == nil {
		return "", fmt.Errorf("%w: unsupported expression %q", ErrInvalidTemplate, expr)
	}
	anchor, sign, numStr, unit, formatSpec := m[1], m[2], m[3], m[4], m[5]

	isDateOnly := true
	base := localNow
	switch anchor {
	case "today", "date":
		// date-only at local calendar date
	case "yesterday":
		base = base.AddDate(0, 0, -1)
	case "tomorrow":
		base = base.AddDate(0, 0, 1)
	case "now":
		isDateOnly = false
	default:
		return "", fmt.Errorf("%w: unsupported anchor %q", ErrInvalidTemplate, anchor)
	}

	if sign != "" {
		n, err := strconv.Atoi(numStr)
		if err != nil || n < 0 || n > maxTemplateOffset {
			return "", fmt.Errorf("%w: offset %q out of bounds in %q", ErrInvalidTemplate, numStr, expr)
		}
		if sign == "-" {
			n = -n
		}
		switch unit {
		case "d", "day", "days":
			if isDateOnly {
				base = base.AddDate(0, 0, n)
			} else {
				base = base.Add(time.Duration(n) * 24 * time.Hour)
			}
		case "w", "week", "weeks":
			if isDateOnly {
				base = base.AddDate(0, 0, n*7)
			} else {
				base = base.Add(time.Duration(n*7) * 24 * time.Hour)
			}
		case "mo", "month", "months":
			base = base.AddDate(0, n, 0)
		case "y", "yr", "year", "years":
			base = base.AddDate(n, 0, 0)
		case "m", "min", "mins", "minute", "minutes":
			if isDateOnly && unit == "m" {
				// For date-only anchors ({{today+1m}}), "m" means months.
				base = base.AddDate(0, n, 0)
			} else {
				base = base.Add(time.Duration(n) * time.Minute)
			}
		case "h", "hr", "hrs", "hour", "hours":
			base = base.Add(time.Duration(n) * time.Hour)
		case "s", "sec", "secs", "second", "seconds":
			base = base.Add(time.Duration(n) * time.Second)
		default:
			return "", fmt.Errorf("%w: unsupported offset unit %q in %q", ErrInvalidTemplate, unit, expr)
		}
	}

	switch formatSpec {
	case "":
		if isDateOnly {
			return base.Format("2006-01-02"), nil
		}
		return base.Format(time.RFC3339), nil
	case "date":
		return base.Format("2006-01-02"), nil
	case "rfc3339", "iso8601":
		return base.Format(time.RFC3339), nil
	case "unix":
		return strconv.FormatInt(base.Unix(), 10), nil
	default:
		return "", fmt.Errorf("%w: unsupported format %q in %q", ErrInvalidTemplate, formatSpec, expr)
	}
}

// --- Watch State Persistence ---

// WatchState records the last observed hash and scrubbed snapshot for one
// tenant-scoped (routine_id, trigger_id) watch trigger.
type WatchState struct {
	AccountID     string    `json:"account_id"`
	RoutineID     string    `json:"routine_id"`
	TriggerID     string    `json:"trigger_id"`
	LastHash      string    `json:"last_hash"`
	LastSnapshot  string    `json:"last_snapshot,omitempty"`
	LastCheckedAt time.Time `json:"last_checked_at"`
	LastChangedAt time.Time `json:"last_changed_at,omitempty"`
	Initialized   bool      `json:"initialized"`
}

// StateStore persists per-trigger watch state scoped by the caller's tenant
// account attached to ctx via ports.WithAccount.
type StateStore interface {
	Get(ctx context.Context, routineID, triggerID string) (WatchState, bool, error)
	Put(ctx context.Context, state WatchState) error
}

type stateKey struct {
	accountID string
	routineID string
	triggerID string
}

// MemoryStateStore is a concurrency-safe, tenant-scoped in-memory StateStore.
type MemoryStateStore struct {
	mu    sync.RWMutex
	items map[stateKey]WatchState
}

// NewMemoryStateStore constructs an empty MemoryStateStore.
func NewMemoryStateStore() *MemoryStateStore {
	return &MemoryStateStore{
		items: make(map[stateKey]WatchState),
	}
}

// Get loads the persisted WatchState for (routineID, triggerID) in the caller's account.
func (s *MemoryStateStore) Get(ctx context.Context, routineID, triggerID string) (WatchState, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return WatchState{}, false, err
	}
	s.mu.RLock()
	st, ok := s.items[stateKey{
		accountID: acct,
		routineID: strings.TrimSpace(routineID),
		triggerID: strings.TrimSpace(triggerID),
	}]
	s.mu.RUnlock()
	return st, ok, nil
}

// Put stores state under the caller's account.
func (s *MemoryStateStore) Put(ctx context.Context, state WatchState) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if state.AccountID != "" && state.AccountID != acct {
		return ports.ErrConflict
	}
	state.AccountID = acct
	state.RoutineID = strings.TrimSpace(state.RoutineID)
	state.TriggerID = strings.TrimSpace(state.TriggerID)
	if state.RoutineID == "" || state.TriggerID == "" {
		return fmt.Errorf("%w: routine_id and trigger_id are required", ports.ErrInvalidInput)
	}
	s.mu.Lock()
	s.items[stateKey{
		accountID: acct,
		routineID: state.RoutineID,
		triggerID: state.TriggerID,
	}] = state
	s.mu.Unlock()
	return nil
}

// --- Change Payload & Dispatch Interface ---

// ChangePayload carries the hash transition and scrubbed diff wrapped as
// untrusted input so downstream routine runs treat watched content strictly as
// untrusted data (DOMAIN-FLOWS.md F2, F8).
type ChangePayload struct {
	Source          SourceKind         `json:"source"`
	PreviousHash    string             `json:"previous_hash,omitempty"`
	CurrentHash     string             `json:"current_hash"`
	CheckedAt       time.Time          `json:"checked_at"`
	Untrusted       bool               `json:"untrusted"`
	UntrustedSource string             `json:"untrusted_source"`
	Diff            string             `json:"diff"`
	UntrustedInput  string             `json:"untrusted_input"`
	Block           ports.ContentBlock `json:"block"`
	Truncated       bool               `json:"truncated,omitempty"`
}

// FireEvent bundles the winning fire.Claim (with Claim.EventID == Change.CurrentHash)
// and the untrusted ChangePayload delivered to a watch Dispatcher.
type FireEvent struct {
	Claim  fire.Claim
	Change ChangePayload
}

// Dispatcher handles a winning watch trigger fire after ClaimFire succeeds.
// Implementations enqueue a cloud `routine.fire` command or start a local run
// with ev.Change.Block / ev.Change.UntrustedInput attached as untrusted input.
type Dispatcher interface {
	DispatchWatch(ctx context.Context, ev FireEvent) error
}

// DispatchFunc adapts a function to Dispatcher.
type DispatchFunc func(ctx context.Context, ev FireEvent) error

// DispatchWatch invokes f(ctx, ev).
func (f DispatchFunc) DispatchWatch(ctx context.Context, ev FireEvent) error {
	if f == nil {
		return fmt.Errorf("%w: watch dispatch function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, ev)
}

// WrapFireDispatcher adapts a plain fire.Dispatcher to watch.Dispatcher when
// callers only need the fire.Claim.
func WrapFireDispatcher(d fire.Dispatcher) Dispatcher {
	if d == nil {
		return nil
	}
	return DispatchFunc(func(ctx context.Context, ev FireEvent) error {
		return d.Dispatch(ctx, ev.Claim)
	})
}

// --- MCP Caller Abstraction ---

// MCPCaller invokes an MCP tool on behalf of botID within the tenant account
// attached to ctx via ports.WithAccount.
type MCPCaller interface {
	CallMCP(ctx context.Context, botID, serverRef, toolName string, args map[string]any) (*ports.MCPToolResult, error)
}

// MCPCallerFunc adapts a plain function to MCPCaller.
type MCPCallerFunc func(ctx context.Context, botID, serverRef, toolName string, args map[string]any) (*ports.MCPToolResult, error)

// CallMCP invokes f(ctx, botID, serverRef, toolName, args).
func (f MCPCallerFunc) CallMCP(ctx context.Context, botID, serverRef, toolName string, args map[string]any) (*ports.MCPToolResult, error) {
	if f == nil {
		return nil, ErrSourceUnavailable
	}
	return f(ctx, botID, serverRef, toolName, args)
}

// NewRegistryMCPCaller adapts *registry.Manager (MCP-REGISTRY) into an MCPCaller,
// enforcing per-bot server grant visibility and per-tool block policies before
// calling the live ports.MCPSession.
func NewRegistryMCPCaller(mgr *registry.Manager) MCPCaller {
	if mgr == nil {
		return nil
	}
	return MCPCallerFunc(func(ctx context.Context, botID, serverRef, toolName string, args map[string]any) (*ports.MCPToolResult, error) {
		if _, err := ports.RequireAccount(ctx); err != nil {
			return nil, err
		}
		servers, err := mgr.ListBotServers(ctx, botID)
		if err != nil {
			return nil, err
		}
		ref := strings.TrimSpace(serverRef)
		var matched *registry.ServerConfig
		for i := range servers {
			if servers[i].ID == ref || servers[i].Name == ref {
				cp := servers[i].Clone()
				matched = &cp
				break
			}
		}
		if matched == nil {
			return nil, fmt.Errorf("%w: mcp server %q is not visible to bot", registry.ErrServerNotFound, ref)
		}
		sess, ok, err := mgr.Session(ctx, matched.ID)
		if err != nil {
			return nil, err
		}
		if !ok || sess == nil {
			sess, err = mgr.Connect(ctx, *matched)
			if err != nil {
				return nil, err
			}
		}
		tools, err := sess.Tools(ctx)
		if err != nil {
			return nil, err
		}
		found := false
		for _, tool := range tools {
			if tool.Name == toolName {
				if registry.EffectiveToolPolicy(*matched, tool) == registry.ToolPolicyBlock {
					return nil, fmt.Errorf("%w: mcp tool %q is blocked by policy", ports.ErrUnknownTool, toolName)
				}
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: %q on server %q", ports.ErrUnknownTool, toolName, matched.Name)
		}
		timeout := matched.Timeout
		if timeout <= 0 {
			timeout = registry.DefaultCallTimeout
		}
		callCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return sess.Call(callCtx, toolName, args)
	})
}

// NewStaticMCPCaller adapts a fixed server-name/id -> ports.MCPSession map
// into an MCPCaller for deterministic tests and embedded callers.
func NewStaticMCPCaller(sessions map[string]ports.MCPSession) MCPCaller {
	cp := make(map[string]ports.MCPSession, len(sessions))
	for k, v := range sessions {
		cp[strings.TrimSpace(k)] = v
	}
	return MCPCallerFunc(func(ctx context.Context, _, serverRef, toolName string, args map[string]any) (*ports.MCPToolResult, error) {
		if _, err := ports.RequireAccount(ctx); err != nil {
			return nil, err
		}
		sess, ok := cp[strings.TrimSpace(serverRef)]
		if !ok || sess == nil {
			return nil, fmt.Errorf("%w: mcp server %q not registered", registry.ErrServerNotFound, serverRef)
		}
		return sess.Call(ctx, toolName, args)
	})
}

// --- Watcher Configuration & Engine ---

// URLValidator optionally validates resolved target URLs (for example to enforce
// SSRF private-network blocking in cloud deployments) on initial requests and
// every redirect hop.
type URLValidator func(u *url.URL) error

// ScrubFunc optionally strips known runtime secret values in addition to the
// built-in credential/token scrubbers.
type ScrubFunc func(string) string

// Config configures a Watcher constructed by New.
type Config struct {
	// Claimer atomically claims deterministic fire IDs (required).
	Claimer ports.FireClaimer[fire.RoutineRun]

	// Dispatcher handles winning watch fires with their untrusted diffs (required).
	Dispatcher Dispatcher

	// State persists per-trigger last hashes and snapshots. Defaults to MemoryStateStore.
	State StateStore

	// HTTPClient executes URL watch requests. Defaults to a timeout-bounded client.
	HTTPClient *http.Client

	// URLValidator optionally enforces additional URL restrictions (e.g. SSRF policy).
	URLValidator URLValidator

	// Box executes command and folder-listing watches via ports.Box.
	Box ports.Box

	// MCP invokes MCP tools for mcp watches (e.g. NewRegistryMCPCaller(mgr)).
	MCP MCPCaller

	// Secrets resolves ports.SecretRef values in URL headers and command env vars.
	Secrets ports.Secrets

	// Owner restricts which watches this Watcher evaluates (OwnerAny evaluates all).
	Owner Owner

	// InitialStatus sets RoutineRun.Status stored during ClaimFire (defaults to StatusPending).
	InitialStatus fire.RunStatus

	// MaxBodyBytes caps source payload bytes (defaults to 1 MiB).
	MaxBodyBytes int

	// MaxSnapshotBytes caps retained snapshot bytes for diffing (defaults to 64 KiB).
	MaxSnapshotBytes int

	// MaxDiffBytes caps diff text attached as untrusted input (defaults to 16 KiB).
	MaxDiffBytes int

	// DefaultTimeout bounds one source check when Spec.TimeoutMs is 0 (defaults to 30s).
	DefaultTimeout time.Duration

	// ScrubFn optionally scrubs additional runtime secrets before hashing/diffing.
	ScrubFn ScrubFunc

	// Clock controls interval gating and timestamps. Defaults to ports.RealClock.
	Clock ports.Clock

	// Meter provides OTel metric instruments (hugo.routine.fires). Defaults to noop.
	Meter metric.Meter

	// Tracer provides OTel tracing spans. Defaults to noop.
	Tracer trace.Tracer

	// Logger receives secret-safe rtn.rtn_watch structured logs. Defaults to discard.
	Logger *slog.Logger
}

// CheckOptions customizes a single Check call.
type CheckOptions struct {
	// Force bypasses interval gating and evaluates the watch source immediately.
	Force bool
}

// CheckResult reports the outcome of evaluating one watch trigger.
type CheckResult struct {
	RoutineID    string
	TriggerID    string
	Source       SourceKind
	Checked      bool
	Changed      bool
	Fired        bool
	Duplicate    bool
	Outcome      string
	Hash         string
	PreviousHash string
	FireID       string
	EventID      string
	Change       *ChangePayload
	FireResult   fire.Result
}

// Watcher evaluates watch triggers across URL, command, folder listing, and MCP
// sources, enforces interval and secret-hygiene invariants, and claims fires via
// internal/routines/fire only when the hashed output changes.
type Watcher struct {
	claimer          ports.FireClaimer[fire.RoutineRun]
	dispatcher       Dispatcher
	state            StateStore
	httpClient       *http.Client
	urlValidator     URLValidator
	box              ports.Box
	mcp              MCPCaller
	secrets          ports.Secrets
	owner            Owner
	initialStatus    fire.RunStatus
	maxBodyBytes     int
	maxSnapshotBytes int
	maxDiffBytes     int
	defaultTimeout   time.Duration
	scrubFn          ScrubFunc
	clock            ports.Clock
	firesCounter     telemetry.Int64Counter
	tracer           trace.Tracer
	logger           *slog.Logger

	locksMu sync.Mutex
	locks   map[stateKey]*triggerLockEntry
}

type triggerLockEntry struct {
	mu   sync.Mutex
	refs int
}

// New constructs a Watcher from cfg.
func New(cfg Config) (*Watcher, error) {
	if cfg.Claimer == nil {
		return nil, fmt.Errorf("%w: watcher requires non-nil Claimer", ports.ErrInvalidInput)
	}
	if cfg.Dispatcher == nil {
		return nil, fmt.Errorf("%w: watcher requires non-nil Dispatcher", ports.ErrInvalidInput)
	}
	if fn, ok := cfg.Dispatcher.(DispatchFunc); ok && fn == nil {
		return nil, fmt.Errorf("%w: watcher requires non-nil Dispatcher", ports.ErrInvalidInput)
	}
	if !cfg.Owner.Valid() {
		return nil, fmt.Errorf("%w: invalid watcher owner %q", ports.ErrInvalidInput, cfg.Owner)
	}

	state := cfg.State
	if state == nil {
		state = NewMemoryStateStore()
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	meter := cfg.Meter
	if meter == nil {
		meter = noop.NewMeterProvider().Meter("hugo.routines.watch")
	}
	firesCounter, err := telemetry.NewRoutineFires(meter)
	if err != nil {
		return nil, fmt.Errorf("watch: create hugo.routine.fires counter: %w", err)
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.routines.watch")
	}

	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}
	maxSnap := cfg.MaxSnapshotBytes
	if maxSnap <= 0 {
		maxSnap = DefaultMaxSnapshotBytes
	}
	maxDiff := cfg.MaxDiffBytes
	if maxDiff <= 0 {
		maxDiff = DefaultMaxDiffBytes
	}
	defaultTimeout := cfg.DefaultTimeout
	if defaultTimeout <= 0 {
		defaultTimeout = DefaultCheckTimeout
	}
	initialStatus := cfg.InitialStatus
	if initialStatus == "" {
		initialStatus = fire.StatusPending
	}
	if !initialStatus.Valid() {
		return nil, fmt.Errorf("%w: unsupported initial run status %q", ports.ErrInvalidInput, initialStatus)
	}

	baseClient := &http.Client{}
	if cfg.HTTPClient != nil {
		cp := *cfg.HTTPClient
		baseClient = &cp
	}
	origCheckRedirect := baseClient.CheckRedirect
	urlValidator := cfg.URLValidator
	baseClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("watch: stopped after %d redirects", maxRedirects)
		}
		if _, err := parseAndValidateURL(req.URL.String(), urlValidator); err != nil {
			return err
		}
		if origCheckRedirect != nil {
			return origCheckRedirect(req, via)
		}
		return nil
	}

	return &Watcher{
		claimer:          cfg.Claimer,
		dispatcher:       cfg.Dispatcher,
		state:            state,
		httpClient:       baseClient,
		urlValidator:     urlValidator,
		box:              cfg.Box,
		mcp:              cfg.MCP,
		secrets:          cfg.Secrets,
		owner:            cfg.Owner,
		initialStatus:    initialStatus,
		maxBodyBytes:     maxBody,
		maxSnapshotBytes: maxSnap,
		maxDiffBytes:     maxDiff,
		defaultTimeout:   defaultTimeout,
		scrubFn:          cfg.ScrubFn,
		clock:            clock,
		firesCounter:     firesCounter,
		tracer:           tracer,
		logger:           logger,
		locks:            make(map[stateKey]*triggerLockEntry),
	}, nil
}

// Check evaluates one watch trigger according to its configured interval.
func (w *Watcher) Check(ctx context.Context, routine fire.Routine, trigger fire.Trigger) (CheckResult, error) {
	return w.CheckWithOptions(ctx, routine, trigger, CheckOptions{})
}

// CheckWithOptions evaluates one watch trigger with optional interval bypass.
func (w *Watcher) CheckWithOptions(ctx context.Context, routine fire.Routine, trigger fire.Trigger, opts CheckOptions) (CheckResult, error) {
	if w == nil || w.claimer == nil || w.dispatcher == nil || w.state == nil {
		return CheckResult{}, fmt.Errorf("%w: watcher is not properly initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CheckResult{}, err
	}

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return CheckResult{}, err
	}
	if err := routine.Validate(); err != nil {
		return CheckResult{}, err
	}
	if err := trigger.Validate(); err != nil {
		return CheckResult{}, err
	}
	if trigger.Kind != fire.TriggerWatch {
		return CheckResult{}, fmt.Errorf("%w: expected trigger kind %q, got %q", ports.ErrInvalidInput, fire.TriggerWatch, trigger.Kind)
	}

	routineID := strings.TrimSpace(routine.ID)
	triggerID := strings.TrimSpace(trigger.ID)
	if trRoutineID := strings.TrimSpace(trigger.RoutineID); trRoutineID != "" && trRoutineID != routineID {
		return CheckResult{}, fmt.Errorf("%w: trigger routine_id does not match routine id", ports.ErrInvalidInput)
	}
	if rAcct := strings.TrimSpace(routine.AccountID); rAcct != "" && rAcct != accountID {
		return CheckResult{}, ports.ErrConflict
	}
	if tAcct := strings.TrimSpace(trigger.AccountID); tAcct != "" && tAcct != accountID {
		return CheckResult{}, ports.ErrConflict
	}

	spec, err := ParseSpec(trigger.Spec)
	if err != nil {
		return CheckResult{}, err
	}

	res := CheckResult{
		RoutineID: routineID,
		TriggerID: triggerID,
		Source:    spec.Source,
	}

	if w.owner != OwnerAny && spec.EffectiveOwner() != w.owner {
		res.Outcome = "wrong_owner"
		return res, nil
	}

	ctx, span := w.tracer.Start(ctx, "routines.watch.check",
		trace.WithAttributes(
			attribute.String("watch.source", string(spec.Source)),
			attribute.String("watch.owner", string(spec.EffectiveOwner())),
		),
	)
	defer span.End()

	unlock := w.lockTrigger(stateKey{accountID: accountID, routineID: routineID, triggerID: triggerID})
	defer unlock()

	prev, hasPrev, err := w.state.Get(ctx, routineID, triggerID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "state_get_error")
		w.recordFireMetric(ctx, "error")
		w.logOutcome(ctx, accountID, routine.BotID, "", routineID, triggerID, spec.Source, "", "state_error")
		return res, fmt.Errorf("watch: load state: %w", err)
	}

	interval, err := spec.ResolvedInterval()
	if err != nil {
		return res, err
	}
	now := w.clock.Now().UTC()

	if hasPrev && prev.Initialized && !opts.Force && now.Sub(prev.LastCheckedAt) < interval {
		res.Checked = false
		res.Hash = prev.LastHash
		res.PreviousHash = prev.LastHash
		res.Outcome = "not_due"
		return res, nil
	}

	timeout := w.defaultTimeout
	if spec.TimeoutMs > 0 {
		timeout = time.Duration(spec.TimeoutMs) * time.Millisecond
	}
	evalCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rawContent, extraSecrets, evalErr := w.evaluateSource(evalCtx, routine.BotID, spec, now)
	if evalErr != nil {
		span.RecordError(evalErr)
		span.SetStatus(codes.Error, "eval_error")
		w.recordFireMetric(ctx, "error")
		w.logOutcome(ctx, accountID, routine.BotID, "", routineID, triggerID, spec.Source, "", "eval_error")
		res.Outcome = "eval_error"
		return res, evalErr
	}

	canonical := w.scrubWithExtras(rawContent, extraSecrets)
	newHash := sha256Hex(canonical)
	snapshot := truncateUTF8(canonical, w.maxSnapshotBytes)

	res.Checked = true
	res.Hash = newHash
	if hasPrev {
		res.PreviousHash = prev.LastHash
	}

	// First observation: record baseline silently unless FireOnInitial is explicitly enabled.
	if (!hasPrev || !prev.Initialized) && !spec.FireOnInitial {
		nextState := WatchState{
			AccountID:     accountID,
			RoutineID:     routineID,
			TriggerID:     triggerID,
			LastHash:      newHash,
			LastSnapshot:  snapshot,
			LastCheckedAt: now,
			Initialized:   true,
		}
		if err := w.state.Put(ctx, nextState); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "state_put_error")
			w.recordFireMetric(ctx, "error")
			w.logOutcome(ctx, accountID, routine.BotID, "", routineID, triggerID, spec.Source, "", "state_error")
			return res, fmt.Errorf("watch: save baseline state: %w", err)
		}
		res.Outcome = "baseline"
		w.recordFireMetric(ctx, "baseline")
		w.logOutcome(ctx, accountID, routine.BotID, "", routineID, triggerID, spec.Source, "", "baseline")
		return res, nil
	}

	// Unchanged content: update LastCheckedAt only, claim no fire, call no model.
	if hasPrev && prev.Initialized && newHash == prev.LastHash {
		nextState := prev
		nextState.AccountID = accountID
		nextState.LastCheckedAt = now
		if err := w.state.Put(ctx, nextState); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "state_put_error")
			w.recordFireMetric(ctx, "error")
			w.logOutcome(ctx, accountID, routine.BotID, "", routineID, triggerID, spec.Source, "", "state_error")
			return res, fmt.Errorf("watch: save unchanged state: %w", err)
		}
		res.Outcome = "no_changes"
		w.recordFireMetric(ctx, "no_changes")
		w.logOutcome(ctx, accountID, routine.BotID, "", routineID, triggerID, spec.Source, "", "no_changes")
		return res, nil
	}

	// Content changed: compute bounded diff wrapped as untrusted input and claim fire with newHash as EventID.
	prevSnap := ""
	prevHash := ""
	if hasPrev && prev.Initialized {
		prevSnap = prev.LastSnapshot
		prevHash = prev.LastHash
	}
	diffText, truncated := computeDiff(prevSnap, snapshot, w.maxDiffBytes)
	diffText = w.scrubWithExtras(diffText, extraSecrets)

	untrustedSrc := "watch:" + string(spec.Source)
	wrapped := contextasm.WrapUntrusted(untrustedSrc, diffText)

	change := ChangePayload{
		Source:          spec.Source,
		PreviousHash:    prevHash,
		CurrentHash:     newHash,
		CheckedAt:       now,
		Untrusted:       true,
		UntrustedSource: untrustedSrc,
		Diff:            diffText,
		UntrustedInput:  wrapped,
		Block: ports.ContentBlock{
			Kind:      ports.BlockKindText,
			Text:      wrapped,
			Untrusted: true,
			Source:    untrustedSrc,
		},
		Truncated: truncated,
	}

	res.Changed = true
	res.EventID = newHash
	res.Change = &change

	fireRes, fireErr := fire.Fire(
		ctx,
		w.claimer,
		fire.DispatchFunc(func(dCtx context.Context, claim fire.Claim) error {
			return w.dispatcher.DispatchWatch(dCtx, FireEvent{
				Claim:  claim,
				Change: change,
			})
		}),
		fire.Request{
			Routine:       routine,
			Trigger:       trigger,
			ScheduledAt:   now,
			EventID:       newHash,
			InitialStatus: w.initialStatus,
		},
		fire.WithClock(w.clock),
		fire.WithLogger(w.logger),
	)
	res.FireID = fireRes.FireID
	res.FireResult = fireRes

	runID := ""
	if fireRes.Run.RunID != nil {
		runID = *fireRes.Run.RunID
	}

	if fireErr != nil {
		span.RecordError(fireErr)
		span.SetStatus(codes.Error, "fire_error")
		outcome := "dispatch_error"
		if !fireRes.Claimed {
			outcome = "claim_error"
		}
		res.Outcome = outcome
		w.recordFireMetric(ctx, "error")
		w.logOutcome(ctx, accountID, routine.BotID, runID, routineID, triggerID, spec.Source, fireRes.FireID, outcome)
		return res, fireErr
	}

	nextState := WatchState{
		AccountID:     accountID,
		RoutineID:     routineID,
		TriggerID:     triggerID,
		LastHash:      newHash,
		LastSnapshot:  snapshot,
		LastCheckedAt: now,
		LastChangedAt: now,
		Initialized:   true,
	}
	if err := w.state.Put(ctx, nextState); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "state_put_error")
		w.recordFireMetric(ctx, "error")
		w.logOutcome(ctx, accountID, routine.BotID, runID, routineID, triggerID, spec.Source, fireRes.FireID, "state_error")
		return res, fmt.Errorf("watch: save changed state: %w", err)
	}

	if !fireRes.Claimed {
		res.Duplicate = true
		res.Fired = false
		res.Outcome = "duplicate"
		w.recordFireMetric(ctx, "duplicate")
		w.logOutcome(ctx, accountID, routine.BotID, runID, routineID, triggerID, spec.Source, fireRes.FireID, "duplicate")
		return res, nil
	}

	res.Fired = true
	res.Outcome = "fired"
	w.recordFireMetric(ctx, "fired")
	w.logOutcome(ctx, accountID, routine.BotID, runID, routineID, triggerID, spec.Source, fireRes.FireID, "fired")
	return res, nil
}

// Tick evaluates all enabled watch triggers across routines that are owned by w
// and due at clock.Now(). Errors on individual triggers are collected via
// errors.Join so one failing target never stalls sibling watches.
func (w *Watcher) Tick(ctx context.Context, routines []fire.Routine) ([]CheckResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var (
		results []CheckResult
		errs    []error
	)
	for _, r := range routines {
		if !r.Enabled {
			continue
		}
		for _, tr := range r.Triggers {
			if tr.Kind != fire.TriggerWatch {
				continue
			}
			callCtx := ctx
			if rAcct := strings.TrimSpace(r.AccountID); rAcct != "" {
				if _, err := ports.RequireAccount(callCtx); errors.Is(err, ports.ErrMissingAccount) {
					callCtx = ports.WithAccount(callCtx, rAcct)
				}
			}
			res, err := w.Check(callCtx, r, tr)
			if err != nil {
				errs = append(errs, err)
			}
			if res.Outcome != "wrong_owner" {
				results = append(results, res)
			}
		}
	}
	return results, errors.Join(errs...)
}

// --- Source Evaluators ---

func (w *Watcher) evaluateSource(ctx context.Context, botID string, spec Spec, now time.Time) (string, []string, error) {
	loc, err := spec.Location()
	if err != nil {
		return "", nil, err
	}
	switch spec.Source {
	case SourceURL:
		return w.evalURL(ctx, spec, now, loc)
	case SourceCommand:
		return w.evalCommand(ctx, spec, now, loc)
	case SourceFiles:
		return w.evalFiles(ctx, spec, now, loc)
	case SourceMCP:
		return w.evalMCP(ctx, botID, spec, now, loc)
	default:
		return "", nil, fmt.Errorf("%w: %q", ErrUnsupportedSource, spec.Source)
	}
}

func (w *Watcher) evalURL(ctx context.Context, spec Spec, now time.Time, loc *time.Location) (string, []string, error) {
	expandedURL, err := ExpandTemplate(strings.TrimSpace(spec.URL), now, loc)
	if err != nil {
		return "", nil, err
	}
	parsedURL, err := parseAndValidateURL(expandedURL, w.urlValidator)
	if err != nil {
		return "", nil, err
	}
	method := strings.ToUpper(strings.TrimSpace(spec.Method))
	if method == "" {
		method = http.MethodGet
	}

	req, err := http.NewRequestWithContext(ctx, method, parsedURL.String(), nil)
	if err != nil {
		return "", nil, fmt.Errorf("watch: build url request for %s: %w", redactURL(parsedURL.String()), err)
	}

	var resolvedSecrets []string
	for k, rawVal := range spec.Headers {
		val, err := ExpandTemplate(rawVal, now, loc)
		if err != nil {
			return "", nil, err
		}
		prefix, ref, hasRef := extractHeaderSecretRef(val)
		if hasRef {
			if w.secrets == nil {
				return "", nil, fmt.Errorf("%w: secrets store required to resolve header %q", ports.ErrInvalidInput, k)
			}
			secretVal, err := w.secrets.Get(ctx, ref)
			if err != nil {
				return "", nil, fmt.Errorf("watch: resolve header %q: %w", k, sanitizeSecretErr(err))
			}
			resolvedSecrets = append(resolvedSecrets, secretVal)
			val = prefix + secretVal
		}
		req.Header.Set(k, val)
	}

	resp, err := w.httpClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return "", resolvedSecrets, fmt.Errorf("watch: fetch %s: %w", redactURL(ue.URL), ue.Err)
		}
		return "", resolvedSecrets, fmt.Errorf("watch: fetch %s: %w", redactURL(parsedURL.String()), err)
	}
	defer func() { _ = resp.Body.Close() }()

	if !spec.AllowNon2xx && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return "", resolvedSecrets, fmt.Errorf("%w: %s returned %d", ErrHTTPStatus, redactURL(parsedURL.String()), resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(w.maxBodyBytes)+1))
	if err != nil {
		return "", resolvedSecrets, fmt.Errorf("watch: read body from %s: %w", redactURL(parsedURL.String()), err)
	}
	if len(body) > w.maxBodyBytes {
		body = body[:w.maxBodyBytes]
	}
	return string(body), resolvedSecrets, nil
}

func (w *Watcher) evalCommand(ctx context.Context, spec Spec, now time.Time, loc *time.Location) (string, []string, error) {
	if w.box == nil {
		return "", nil, fmt.Errorf("%w: box is required for command watch", ErrSourceUnavailable)
	}

	var argv []string
	if len(spec.Argv) > 0 {
		argv = make([]string, len(spec.Argv))
		for i, a := range spec.Argv {
			exp, err := ExpandTemplate(a, now, loc)
			if err != nil {
				return "", nil, err
			}
			argv[i] = exp
		}
	} else {
		expCmd, err := ExpandTemplate(strings.TrimSpace(spec.Command), now, loc)
		if err != nil {
			return "", nil, err
		}
		argv = []string{"sh", "-c", expCmd}
	}

	cwd := ports.BoxHomeDir
	if strings.TrimSpace(spec.Cwd) != "" {
		expCwd, err := ExpandTemplate(spec.Cwd, now, loc)
		if err != nil {
			return "", nil, err
		}
		confined, err := confineBoxPath(expCwd)
		if err != nil {
			return "", nil, err
		}
		cwd = confined
	}

	var (
		env             map[string]string
		resolvedSecrets []string
	)
	if len(spec.Env) > 0 {
		env = make(map[string]string, len(spec.Env))
		for k, rawVal := range spec.Env {
			val, err := ExpandTemplate(rawVal, now, loc)
			if err != nil {
				return "", nil, err
			}
			if _, err := ports.ParseSecretRef(strings.TrimSpace(val)); err == nil {
				if w.secrets == nil {
					return "", nil, fmt.Errorf("%w: secrets store required to resolve env %q", ports.ErrInvalidInput, k)
				}
				secretVal, err := w.secrets.Get(ctx, strings.TrimSpace(val))
				if err != nil {
					return "", nil, fmt.Errorf("watch: resolve env %q: %w", k, sanitizeSecretErr(err))
				}
				resolvedSecrets = append(resolvedSecrets, secretVal)
				val = secretVal
			}
			env[k] = val
		}
	}

	timeoutMs := spec.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = int(w.defaultTimeout / time.Millisecond)
	}

	chunks := make(chan ports.ExecChunk, execChunkBuffer)
	var (
		stdoutBuf bytes.Buffer
		stderrBuf bytes.Buffer
		total     int
		wg        sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ch := range chunks {
			if total >= w.maxBodyBytes || len(ch.Data) == 0 {
				continue
			}
			data := ch.Data
			if remain := w.maxBodyBytes - total; len(data) > remain {
				data = data[:remain]
			}
			if ch.Stream == ports.ExecStreamStderr {
				_, _ = stderrBuf.Write(data)
			} else {
				_, _ = stdoutBuf.Write(data)
			}
			total += len(data)
		}
	}()

	execRes, execErr := w.box.Exec(ctx, ports.ExecRequest{
		Argv:      argv,
		Cwd:       cwd,
		Env:       env,
		TimeoutMs: timeoutMs,
	}, chunks)
	wg.Wait()

	if execErr != nil {
		return "", resolvedSecrets, fmt.Errorf("watch: command exec: %w", execErr)
	}
	if execRes == nil {
		return "", resolvedSecrets, errors.New("watch: command exec returned nil result")
	}
	if execRes.TimedOut {
		return "", resolvedSecrets, fmt.Errorf("watch: command timed out: %w", context.DeadlineExceeded)
	}
	if spec.RequireZeroExit && execRes.ExitCode != 0 {
		return "", resolvedSecrets, fmt.Errorf("watch: command exited with status %d", execRes.ExitCode)
	}

	var out strings.Builder
	if execRes.ExitCode != 0 {
		fmt.Fprintf(&out, "[exit_code=%d]\n", execRes.ExitCode)
	}
	out.Write(stdoutBuf.Bytes())
	if stderrBuf.Len() > 0 {
		if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
			out.WriteByte('\n')
		}
		out.WriteString("[stderr]\n")
		out.Write(stderrBuf.Bytes())
	}
	return out.String(), resolvedSecrets, nil
}

func (w *Watcher) evalFiles(ctx context.Context, spec Spec, now time.Time, loc *time.Location) (string, []string, error) {
	if w.box == nil || w.box.Files() == nil {
		return "", nil, fmt.Errorf("%w: box files is required for files watch", ErrSourceUnavailable)
	}
	targetPath := ports.BoxHomeDir
	if strings.TrimSpace(spec.Path) != "" {
		expPath, err := ExpandTemplate(spec.Path, now, loc)
		if err != nil {
			return "", nil, err
		}
		confined, err := confineBoxPath(expPath)
		if err != nil {
			return "", nil, err
		}
		targetPath = confined
	}

	listRes, err := w.box.Files().List(ctx, ports.FileListRequest{
		Path:      targetPath,
		Recursive: spec.Recursive,
	})
	if err != nil {
		return "", nil, fmt.Errorf("watch: list files: %w", err)
	}
	if listRes == nil {
		return "", nil, nil
	}

	entries := make([]ports.FileEntry, 0, len(listRes.Entries))
	pat := strings.TrimSpace(spec.Pattern)
	for _, entry := range listRes.Entries {
		if pat != "" {
			matched, matchErr := path.Match(pat, entry.Name)
			if matchErr != nil {
				return "", nil, fmt.Errorf("%w: invalid files pattern %q", ports.ErrInvalidInput, pat)
			}
			if !matched {
				continue
			}
		}
		entries = append(entries, entry)
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Path != entries[j].Path {
			return entries[i].Path < entries[j].Path
		}
		return entries[i].Name < entries[j].Name
	})

	var b strings.Builder
	for _, e := range entries {
		if e.IsDir {
			fmt.Fprintf(&b, "dir %s mode=%04o\n", e.Path, e.Mode)
		} else {
			fmt.Fprintf(&b, "file %s size=%d mode=%04o mtime=%s\n",
				e.Path, e.Size, e.Mode, e.ModTime.UTC().Format(time.RFC3339Nano))
		}
	}
	return b.String(), nil, nil
}

func (w *Watcher) evalMCP(ctx context.Context, botID string, spec Spec, now time.Time, loc *time.Location) (string, []string, error) {
	if w.mcp == nil {
		return "", nil, fmt.Errorf("%w: mcp caller is required for mcp watch", ErrSourceUnavailable)
	}
	expandedArgs, err := ExpandArgs(spec.Args, now, loc)
	if err != nil {
		return "", nil, err
	}
	res, err := w.mcp.CallMCP(ctx, botID, strings.TrimSpace(spec.Server), strings.TrimSpace(spec.Tool), expandedArgs)
	if err != nil {
		return "", nil, fmt.Errorf("watch: mcp tool %s/%s: %w", strings.TrimSpace(spec.Server), strings.TrimSpace(spec.Tool), err)
	}
	if res == nil {
		return "", nil, errors.New("watch: mcp tool returned nil result")
	}
	if res.IsError {
		return "", nil, fmt.Errorf("watch: mcp tool %s/%s returned error result", strings.TrimSpace(spec.Server), strings.TrimSpace(spec.Tool))
	}
	canonical := canonicalizeMCPResult(res, w.maxBodyBytes)
	return canonical, nil, nil
}

func canonicalizeMCPResult(res *ports.MCPToolResult, limit int) string {
	var b strings.Builder
	for _, item := range res.Content {
		if b.Len() >= limit {
			break
		}
		switch item.Type {
		case "text", "":
			if item.Text != "" {
				if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
					b.WriteByte('\n')
				}
				b.WriteString(item.Text)
			}
		case "resource":
			if item.Resource != nil {
				if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
					b.WriteByte('\n')
				}
				fmt.Fprintf(&b, "[resource uri=%s mime=%s]\n", item.Resource.URI, item.Resource.MIMEType)
				if item.Resource.Text != "" {
					b.WriteString(item.Resource.Text)
				} else if len(item.Resource.Blob) > 0 {
					sum := sha256.Sum256(item.Resource.Blob)
					fmt.Fprintf(&b, "blob_sha256=%s bytes=%d", hex.EncodeToString(sum[:]), len(item.Resource.Blob))
				}
			}
		default:
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
				b.WriteByte('\n')
			}
			sum := sha256.Sum256(item.Data)
			fmt.Fprintf(&b, "[%s mime=%s sha256=%s bytes=%d]", item.Type, item.MIMEType, hex.EncodeToString(sum[:]), len(item.Data))
		}
	}
	if len(bytes.TrimSpace(res.StructuredContent)) > 0 && b.Len() < limit {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
		var normalized any
		if err := json.Unmarshal(res.StructuredContent, &normalized); err == nil {
			if enc, err := json.Marshal(normalized); err == nil {
				b.Write(enc)
			} else {
				b.Write(bytes.TrimSpace(res.StructuredContent))
			}
		} else {
			b.Write(bytes.TrimSpace(res.StructuredContent))
		}
	}
	return truncateUTF8(b.String(), limit)
}

// --- Diff Computation ---

// computeDiff builds a deterministic, bounded line diff between prev and curr.
func computeDiff(prev, curr string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxDiffBytes
	}
	if prev == "" {
		lines := splitNormalizedLines(curr)
		var b strings.Builder
		for _, line := range lines {
			b.WriteString("+ ")
			b.WriteString(line)
			b.WriteByte('\n')
			if b.Len() > maxBytes {
				break
			}
		}
		return boundDiffText(b.String(), maxBytes)
	}

	oldLines := splitNormalizedLines(prev)
	newLines := splitNormalizedLines(curr)

	// Trim identical leading and trailing lines to keep diffs compact and fast.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	midOld := oldLines[prefix:oldEnd]
	midNew := newLines[prefix:newEnd]

	var b strings.Builder
	if len(midOld) == 0 && len(midNew) == 0 {
		return "(content changed; normalized diff identical)", false
	}

	if len(midOld) <= maxDiffMatrixLines && len(midNew) <= maxDiffMatrixLines {
		writeLCSDiff(&b, midOld, midNew, maxBytes)
	} else {
		for _, line := range midOld {
			b.WriteString("- ")
			b.WriteString(line)
			b.WriteByte('\n')
			if b.Len() > maxBytes/2 {
				b.WriteString("... (removed lines truncated)\n")
				break
			}
		}
		for _, line := range midNew {
			b.WriteString("+ ")
			b.WriteString(line)
			b.WriteByte('\n')
			if b.Len() > maxBytes {
				break
			}
		}
	}
	return boundDiffText(b.String(), maxBytes)
}

func writeLCSDiff(b *strings.Builder, a, c []string, maxBytes int) {
	m, n := len(a), len(c)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == c[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	i, j := 0, 0
	for i < m && j < n {
		if b.Len() > maxBytes {
			return
		}
		switch {
		case a[i] == c[j]:
			b.WriteString("  ")
			b.WriteString(a[i])
			b.WriteByte('\n')
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			b.WriteString("- ")
			b.WriteString(a[i])
			b.WriteByte('\n')
			i++
		default:
			b.WriteString("+ ")
			b.WriteString(c[j])
			b.WriteByte('\n')
			j++
		}
	}
	for ; i < m && b.Len() <= maxBytes; i++ {
		b.WriteString("- ")
		b.WriteString(a[i])
		b.WriteByte('\n')
	}
	for ; j < n && b.Len() <= maxBytes; j++ {
		b.WriteString("+ ")
		b.WriteString(c[j])
		b.WriteByte('\n')
	}
}

func splitNormalizedLines(s string) []string {
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return nil
	}
	return strings.Split(norm, "\n")
}

func boundDiffText(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	const suffix = "\n...[truncated]"
	cut := maxBytes - len(suffix)
	if cut < 0 {
		cut = 0
	}
	return truncateUTF8(s, cut) + suffix, true
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) == 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// --- Secret Redaction, URL & Path Hygiene ---

var (
	reHeaderSecret   = regexp.MustCompile(`(?i)\b(authorization|proxy-authorization|cookie|set-cookie|x-bf-vk|x-api-key|x-hugo-token|x-auth-token)\b(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|([^\r\n;,"'}\]]+))`)
	reDSNSecret      = regexp.MustCompile(`\b(?:postgres|postgresql|mysql|redis|rediss|mongodb|mongodb\+srv|amqp|amqps)://[^/\s:@]+:[^/\s@]+@`)
	headerKeyInvalid = regexp.MustCompile(`[\r\n\t :]`)
	placeholderRe    = regexp.MustCompile(`\$\{[^}]+\}`)
)

func (w *Watcher) scrubWithExtras(s string, extraSecrets []string) string {
	if s == "" {
		return s
	}
	out := s
	for _, secret := range extraSecrets {
		if len(secret) < 4 {
			continue
		}
		out = strings.ReplaceAll(out, secret, telemetry.RedactedPlaceholder)
		if esc := url.QueryEscape(secret); esc != "" && esc != secret {
			out = strings.ReplaceAll(out, esc, telemetry.RedactedPlaceholder)
		}
		if esc := url.PathEscape(secret); esc != "" && esc != secret {
			out = strings.ReplaceAll(out, esc, telemetry.RedactedPlaceholder)
		}
		for _, enc := range []string{
			base64.StdEncoding.EncodeToString([]byte(secret)),
			base64.RawStdEncoding.EncodeToString([]byte(secret)),
			base64.RawURLEncoding.EncodeToString([]byte(secret)),
		} {
			if enc != "" {
				out = strings.ReplaceAll(out, enc, telemetry.RedactedPlaceholder)
			}
		}
	}
	if w.scrubFn != nil {
		out = w.scrubFn(out)
	}
	out = reDSNSecret.ReplaceAllStringFunc(out, func(match string) string {
		if idx := strings.Index(match, "://"); idx >= 0 {
			return match[:idx+3] + telemetry.RedactedPlaceholder + "@"
		}
		return telemetry.RedactedPlaceholder
	})
	out = reHeaderSecret.ReplaceAllStringFunc(out, func(match string) string {
		parts := reHeaderSecret.FindStringSubmatch(match)
		if len(parts) < 6 {
			return telemetry.RedactedPlaceholder
		}
		prefix := parts[1] + parts[2]
		switch {
		case parts[3] != "":
			return prefix + `"` + telemetry.RedactedPlaceholder + `"`
		case parts[4] != "":
			return prefix + `'` + telemetry.RedactedPlaceholder + `'`
		default:
			return prefix + telemetry.RedactedPlaceholder
		}
	})
	return telemetry.ScrubString(out, false)
}

func parseAndValidateURL(raw string, validator URLValidator) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: url is required", ports.ErrInvalidInput)
	}
	if placeholderRe.MatchString(trimmed) {
		return nil, fmt.Errorf("%w: url must not contain ${...} placeholder syntax", ports.ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid url", ports.ErrInvalidInput)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: url scheme must be http or https, got %q", ports.ErrInvalidInput, u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return nil, fmt.Errorf("%w: url must include host", ports.ErrInvalidInput)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: url must not embed credentials; use secret refs in headers", ports.ErrInvalidInput)
	}
	if validator != nil {
		if err := validator(u); err != nil {
			return nil, fmt.Errorf("%w: url blocked by validator: %v", ports.ErrInvalidInput, err)
		}
	}
	return u, nil
}

func confineBoxPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ports.BoxHomeDir, nil
	}
	if strings.ContainsRune(trimmed, '\x00') || strings.ContainsRune(trimmed, '\\') {
		return "", fmt.Errorf("%w: path contains forbidden character", ports.ErrPathEscape)
	}
	candidate := trimmed
	if !strings.HasPrefix(candidate, "/") {
		candidate = ports.BoxHomeDir + "/" + candidate
	}
	cleaned := path.Clean(candidate)
	if cleaned != ports.BoxHomeDir && !strings.HasPrefix(cleaned, ports.BoxHomeDir+"/") {
		return "", fmt.Errorf("%w: path escapes %s", ports.ErrPathEscape, ports.BoxHomeDir)
	}
	return cleaned, nil
}

func validateHeaderEntry(key, value string) error {
	if strings.TrimSpace(key) == "" || headerKeyInvalid.MatchString(key) {
		return fmt.Errorf("%w: invalid header name %q", ports.ErrInvalidInput, key)
	}
	if strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("%w: header %q must not contain CR/LF", ports.ErrInvalidInput, key)
	}
	if placeholderRe.MatchString(value) {
		return fmt.Errorf("%w: header %q must use a secret ref (keychain:/gsm:/env:), not placeholder syntax", ports.ErrInvalidInput, key)
	}
	if isSensitiveHeader(key) {
		if _, _, ok := extractHeaderSecretRef(value); !ok {
			return fmt.Errorf("%w: sensitive header %q must reference a secret (keychain:/gsm:/env:)", ports.ErrInvalidInput, key)
		}
	}
	return nil
}

func validateEnvEntry(key, value string) error {
	if strings.TrimSpace(key) == "" || key != strings.TrimSpace(key) || strings.ContainsAny(key, "= \t\r\n") {
		return fmt.Errorf("%w: invalid env key %q", ports.ErrInvalidInput, key)
	}
	if placeholderRe.MatchString(value) {
		return fmt.Errorf("%w: env %q must use a secret ref (keychain:/gsm:/env:), not placeholder syntax", ports.ErrInvalidInput, key)
	}
	if isSensitiveEnvKey(key) {
		if _, err := ports.ParseSecretRef(strings.TrimSpace(value)); err != nil {
			return fmt.Errorf("%w: sensitive env %q must reference a secret (keychain:/gsm:/env:)", ports.ErrInvalidInput, key)
		}
	}
	return nil
}

func isSensitiveEnvKey(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "authorization", "cookie", "password", "passwd", "passphrase", "secret", "token", "api_key", "apikey", "private_key", "signing_key", "credential", "credentials":
		return true
	}
	for _, sfx := range []string{"_key", "_token", "_secret", "_password", "_passwd", "_passphrase", "_credential", "_credentials", "_authorization"} {
		if strings.HasSuffix(lower, sfx) {
			return true
		}
	}
	return false
}

func isSensitiveHeader(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "x-auth-token", "x-hugo-token", "x-bf-vk":
		return true
	}
	return strings.HasSuffix(lower, "-key") ||
		strings.HasSuffix(lower, "-token") ||
		strings.HasSuffix(lower, "-secret") ||
		strings.HasSuffix(lower, "-password")
}

func extractHeaderSecretRef(raw string) (prefix, ref string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if _, err := ports.ParseSecretRef(trimmed); err == nil {
		return "", trimmed, true
	}
	if sp := strings.IndexByte(trimmed, ' '); sp > 0 && sp < len(trimmed)-1 {
		scheme := trimmed[:sp]
		rest := strings.TrimSpace(trimmed[sp+1:])
		if _, err := ports.ParseSecretRef(rest); err == nil {
			return scheme + " ", rest, true
		}
	}
	return "", "", false
}

func sanitizeSecretErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return ports.ErrNotFound
	case errors.Is(err, ports.ErrInvalidSecretRef):
		return ports.ErrInvalidSecretRef
	case errors.Is(err, ports.ErrMissingAccount):
		return ports.ErrMissingAccount
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return errors.New("secret lookup failed")
	}
}

func redactURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "[invalid-url]"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (w *Watcher) lockTrigger(key stateKey) func() {
	w.locksMu.Lock()
	entry, ok := w.locks[key]
	if !ok {
		entry = &triggerLockEntry{}
		w.locks[key] = entry
	}
	entry.refs++
	w.locksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		w.locksMu.Lock()
		entry.refs--
		if entry.refs == 0 && w.locks[key] == entry {
			delete(w.locks, key)
		}
		w.locksMu.Unlock()
	}
}

func (w *Watcher) recordFireMetric(ctx context.Context, result string) {
	// Strictly catalog attributes only (result, trigger_kind); zero entity IDs.
	w.firesCounter.Add(ctx, 1,
		attribute.String("result", result),
		attribute.String("trigger_kind", string(fire.TriggerWatch)),
	)
}

func (w *Watcher) logOutcome(ctx context.Context, accountID, botID, runID, routineID, triggerID string, source SourceKind, fireID, outcome string) {
	if w == nil || w.logger == nil {
		return
	}
	w.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", strings.TrimSpace(runID)),
		slog.String("routine_id", routineID),
		slog.String("trigger_id", triggerID),
		slog.String("source", string(source)),
		slog.String("fire_id", fireID),
		slog.String("outcome", outcome),
	)
}
