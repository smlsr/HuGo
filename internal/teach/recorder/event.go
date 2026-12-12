// Package recorder implements the DOM-semantic Teach recorder over CDP
// (TCH-RECORDER, DESIGN §10.2).
//
// It injects a lightweight capture script on every new document via
// Page.addScriptToEvaluateOnNewDocument, receives events through the
// __hugoTeach CDP runtime binding, scrubs sensitive fields and secrets before
// persisting to events.jsonl, attaches pre-action screenshot frames, supports
// Protected Input mode that routes keystrokes straight to the page without
// recording them, enforces the 10-minute session limit (gracefully producing
// a draft when reached), and holds a human teach lease so the bot holds no
// control lease while recording.
package recorder

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Supported teach event kinds (DESIGN §10.2).
const (
	KindNavigate = "navigate"
	KindClick    = "click"
	KindInput    = "input"
	KindSelect   = "select"
	KindKey      = "key"
	KindScroll   = "scroll"
	KindUpload   = "upload"
	KindDownload = "download"
	KindTab      = "tab"
	KindNote     = "note"
	KindSnapshot = "snapshot"
)

const (
	maxTargetNameLen   = 256
	maxTargetTextLen   = 512
	maxTargetTestIDLen = 128
	maxTargetCSSLen    = 512
	maxTargetLabelLen  = 256
	maxTargetAncestors = 16
	maxEventValueLen   = 4096
	maxEventNoteLen    = 2048
	maxEventURLLen     = 4096
	maxEventKeyLen     = 64
	maxJSONLLineBytes  = 1024 * 1024
)

// Event represents one semantic user demonstration event stored as a single
// line in events.jsonl (DESIGN §10.2).
type Event struct {
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"` // navigate | click | input | select | key | scroll | upload | download | tab | note | snapshot
	URL       string    `json:"url,omitempty"`
	Target    *Target   `json:"target,omitempty"`
	Value     string    `json:"value,omitempty"` // "" when Sensitive
	Key       string    `json:"key,omitempty"`
	Sensitive bool      `json:"sensitive,omitempty"`
	Frame     string    `json:"frame,omitempty"` // blob key of a screenshot taken just before the action
	Note      string    `json:"note,omitempty"`  // typed or spoken narration
	X         int       `json:"x,omitempty"`     // fallback for canvas apps
	Y         int       `json:"y,omitempty"`
}

// LogValue implements slog.LogValuer so an Event never leaks typed values,
// notes, or URLs into structured logs even if logged directly.
func (e Event) LogValue() slog.Value {
	role := ""
	if e.Target != nil {
		role = e.Target.Role
	}
	return slog.GroupValue(
		slog.String("kind", e.Kind),
		slog.Bool("sensitive", e.Sensitive),
		slog.String("target_role", role),
		slog.Bool("has_frame", e.Frame != ""),
	)
}

// Target stores several ways to locate the same DOM element again, best first
// (DESIGN §10.2).
type Target struct {
	Role      string   `json:"role"`
	Name      string   `json:"name"` // accessible name
	Text      string   `json:"text,omitempty"`
	TestID    string   `json:"test_id,omitempty"`   // data-testid and similar
	CSS       string   `json:"css,omitempty"`       // shortest unique selector
	Ancestors []string `json:"ancestors,omitempty"` // role+name landmarks, e.g. "dialog 'Export leads'"
	Label     string   `json:"label,omitempty"`     // for form fields
}

// FieldMeta carries optional DOM element metadata sent alongside a raw wire
// event so Go-side sensitivity checks enforce defense-in-depth even when a
// script omits Sensitive. It is never persisted to events.jsonl.
type FieldMeta struct {
	InputType    string `json:"input_type,omitempty"`
	Name         string `json:"name,omitempty"`
	ID           string `json:"id,omitempty"`
	Autocomplete string `json:"autocomplete,omitempty"`
	Placeholder  string `json:"placeholder,omitempty"`
	AriaLabel    string `json:"aria_label,omitempty"`
}

// wireEvent is the unexported JSON envelope delivered through __hugoTeach.
type wireEvent struct {
	Nonce     string     `json:"nonce,omitempty"`
	Kind      string     `json:"kind"`
	URL       string     `json:"url,omitempty"`
	Target    *Target    `json:"target,omitempty"`
	Value     string     `json:"value,omitempty"`
	Key       string     `json:"key,omitempty"`
	Sensitive bool       `json:"sensitive,omitempty"`
	Note      string     `json:"note,omitempty"`
	X         int        `json:"x,omitempty"`
	Y         int        `json:"y,omitempty"`
	Meta      *FieldMeta `json:"meta,omitempty"`
}

// ValidEventKind reports whether kind is one of the documented Teach event kinds.
func ValidEventKind(kind string) bool {
	switch kind {
	case KindNavigate, KindClick, KindInput, KindSelect, KindKey,
		KindScroll, KindUpload, KindDownload, KindTab, KindNote, KindSnapshot:
		return true
	default:
		return false
	}
}

var (
	reSensitiveFieldTokens = regexp.MustCompile(
		`(?i)\b(?:password|passwd|passphrase|passcode|pwd|pass|otp|totp|mfa|2fa|pin|token|secret|apikey|api key|private key|access key|client secret|signing key|credential|credentials|credit card|card number|card num|cc number|cc num|cvv|cvc|cvn|csc|security code|ssn|social security|tax id|routing number|routing num|account number|account num|bank account|iban|swift|one time code|verification code|auth code)\b`,
	)
	reSSNValue       = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	reCardCandidate  = regexp.MustCompile(`(?:^|[^0-9A-Za-z])((?:\d[ -]?){13,19})(?:$|[^0-9A-Za-z])`)
	reCamelSplit     = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	reNonAlphaNumSep = regexp.MustCompile(`[_\-./]+`)
	reCollapseSpaces = regexp.MustCompile(`\s+`)
	reRawURLUserinfo = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s:@]+):([^/\s@]+)@`)
)

var sensitiveAutocompleteTokens = map[string]struct{}{
	"current-password":   {},
	"new-password":       {},
	"one-time-code":      {},
	"cc-number":          {},
	"cc-csc":             {},
	"cc-exp":             {},
	"cc-exp-month":       {},
	"cc-exp-year":        {},
	"cc-name":            {},
	"cc-given-name":      {},
	"cc-additional-name": {},
	"cc-family-name":     {},
	"cc-type":            {},
}

var sensitiveQueryParams = map[string]struct{}{
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"id_token":      {},
	"auth_token":    {},
	"api_key":       {},
	"apikey":        {},
	"key":           {},
	"secret":        {},
	"client_secret": {},
	"password":      {},
	"passwd":        {},
	"passphrase":    {},
	"pwd":           {},
	"auth":          {},
	"authorization": {},
	"code":          {},
	"otp":           {},
	"totp":          {},
	"session":       {},
	"session_id":    {},
	"sid":           {},
	"sig":           {},
	"signature":     {},
	"jwt":           {},
	"bearer":        {},
	"x-api-key":     {},
	"x_api_key":     {},
	"credential":    {},
}

// Redactor enforces HUGO's never-record-secrets invariant across captured DOM
// events, URLs, narration notes, and protected input sessions.
type Redactor struct {
	mu       sync.RWMutex
	external ports.SecretScrubber
	local    *vault.Scrubber
}

// NewRedactor constructs a Redactor layered over an optional external
// ports.SecretScrubber (for example a shared vault.Scrubber) plus an internal
// per-recording scrubber for protected input values.
func NewRedactor(external ports.SecretScrubber) *Redactor {
	return &Redactor{
		external: external,
		local:    vault.NewScrubber(),
	}
}

// RegisterSecret registers a raw secret string (e.g. typed via Protected Input
// mode) so any raw, URL-encoded, base64, or JSON-escaped appearance is
// scrubbed before entering events.jsonl or logs.
func (r *Redactor) RegisterSecret(secret string) {
	if r == nil || secret == "" {
		return
	}
	r.local.Register(secret)
}

// RegisterNamedSecret registers a secret under `[secret:<name>]`.
func (r *Redactor) RegisterNamedSecret(name, secret string) {
	if r == nil || secret == "" {
		return
	}
	r.local.RegisterNamed(name, secret)
}

// IsSensitiveField reports whether target or meta identifies a password, OTP,
// token, payment card, SSN, or other secret-bearing input field.
func (r *Redactor) IsSensitiveField(target *Target, meta *FieldMeta) bool {
	if meta != nil {
		if strings.EqualFold(strings.TrimSpace(meta.InputType), "password") {
			return true
		}
		for _, tok := range strings.Fields(strings.ToLower(meta.Autocomplete)) {
			if _, ok := sensitiveAutocompleteTokens[tok]; ok {
				return true
			}
		}
	}

	// Non-editable action triggers (buttons, links, headings, etc.) are not
	// secret-bearing input fields unless explicitly typed as password above.
	if target != nil && isNonInputTriggerRole(target.Role) {
		return false
	}

	// Cross-check against shared browser_backend sensitivity contract.
	node := ports.BrowserNode{}
	if target != nil {
		node.Role = target.Role
		node.Name = target.Name
	}
	if meta != nil {
		node.InputType = meta.InputType
	}
	if ports.IsSensitiveBrowserNode(node) {
		return true
	}

	var parts []string
	if target != nil {
		parts = append(parts, target.Name, target.Label, target.TestID, target.CSS)
	}
	if meta != nil {
		parts = append(parts, meta.Name, meta.ID, meta.Autocomplete, meta.Placeholder, meta.AriaLabel)
	}
	haystack := normalizeFieldHaystack(strings.Join(parts, " "))
	if haystack != "" && reSensitiveFieldTokens.MatchString(haystack) {
		return true
	}
	return false
}

func isNonInputTriggerRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "button", "link", "a", "heading", "tab", "menuitem", "navigation", "img":
		return true
	default:
		return false
	}
}

// LooksLikeSecretValue reports whether value matches a registered secret,
// known token/key format, Luhn-valid payment card number, or SSN.
func (r *Redactor) LooksLikeSecretValue(value string) bool {
	if value == "" {
		return false
	}
	if r != nil {
		if r.local != nil && r.local.ScrubString(value) != value {
			return true
		}
		r.mu.RLock()
		ext := r.external
		r.mu.RUnlock()
		if ext != nil && ext.ScrubString(value) != value {
			return true
		}
	}
	if telemetry.ScrubString(value, false) != value {
		return true
	}
	if reSSNValue.MatchString(value) {
		return true
	}
	if containsLuhnCard(value) {
		return true
	}
	return false
}

// ScrubText removes registered secrets, tokens, URL credentials, PEM keys,
// payment card numbers, and SSNs from freeform text.
func (r *Redactor) ScrubText(s string) string {
	if s == "" {
		return ""
	}
	out := s
	if r != nil {
		if r.local != nil {
			out = r.local.ScrubString(out)
		}
		r.mu.RLock()
		ext := r.external
		r.mu.RUnlock()
		if ext != nil {
			out = ext.ScrubString(out)
		}
	}
	out = telemetry.ScrubString(out, false)
	out = reSSNValue.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = scrubLuhnCards(out)
	return out
}

// RedactURL strips embedded credentials and sensitive query/fragment parameters
// from rawURL while preserving non-sensitive paths and filter parameters.
func (r *Redactor) RedactURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return truncateString(r.ScrubText(reRawURLUserinfo.ReplaceAllString(trimmed, "${1}"+telemetry.RedactedPlaceholder+"@")), maxEventURLLen)
	}
	if u.User != nil {
		u.User = url.User(telemetry.RedactedPlaceholder)
	}
	if u.RawQuery != "" {
		u.RawQuery = r.redactRawQuery(u.RawQuery)
	}
	if u.Fragment != "" {
		if strings.Contains(u.Fragment, "=") {
			u.Fragment = r.redactRawQuery(u.Fragment)
		} else {
			u.Fragment = r.ScrubText(u.Fragment)
		}
	}
	out := u.String()
	// url.URL.String percent-encodes brackets in User; normalize back to clean placeholder.
	out = strings.ReplaceAll(out, "%5BREDACTED%5D@", telemetry.RedactedPlaceholder+"@")
	out = strings.ReplaceAll(out, "=%5BREDACTED%5D", "="+telemetry.RedactedPlaceholder)
	return truncateString(r.ScrubText(out), maxEventURLLen)
}

func (r *Redactor) redactRawQuery(raw string) string {
	pairs := strings.Split(raw, "&")
	changed := false
	for i, part := range pairs {
		if part == "" {
			continue
		}
		k, v, hasEq := strings.Cut(part, "=")
		decodedKey, err := url.QueryUnescape(k)
		if err != nil {
			decodedKey = k
		}
		normKey := strings.ToLower(strings.TrimSpace(decodedKey))
		if isSensitiveQueryParam(normKey) {
			if hasEq {
				pairs[i] = k + "=" + telemetry.RedactedPlaceholder
			} else {
				pairs[i] = k
			}
			changed = true
			continue
		}
		if hasEq && v != "" {
			decodedVal, decErr := url.QueryUnescape(v)
			if decErr != nil {
				decodedVal = v
			}
			if r.LooksLikeSecretValue(decodedVal) {
				pairs[i] = k + "=" + telemetry.RedactedPlaceholder
				changed = true
			}
		}
	}
	if !changed {
		return raw
	}
	return strings.Join(pairs, "&")
}

func isSensitiveQueryParam(normKey string) bool {
	if _, ok := sensitiveQueryParams[normKey]; ok {
		return true
	}
	for _, sfx := range []string{"_token", "_secret", "_password", "_passwd", "_key", "_apikey", "_auth", "_sig"} {
		if strings.HasSuffix(normKey, sfx) {
			return true
		}
	}
	return false
}

// RedactEvent returns a sanitized copy of ev with sensitive fields cleared
// (`Sensitive: true`, `Value: ""`, `Frame: ""`) and all remaining strings
// scrubbed of secrets and length-bounded.
func (r *Redactor) RedactEvent(ev Event, meta *FieldMeta) Event {
	out := ev
	out.Kind = strings.TrimSpace(ev.Kind)
	out.URL = r.RedactURL(ev.URL)
	out.Key = truncateString(strings.TrimSpace(ev.Key), maxEventKeyLen)

	if ev.Target != nil {
		cp := *ev.Target
		cp.Role = truncateString(strings.TrimSpace(cp.Role), 64)
		cp.Name = truncateString(r.ScrubText(strings.TrimSpace(cp.Name)), maxTargetNameLen)
		cp.Text = truncateString(r.ScrubText(strings.TrimSpace(cp.Text)), maxTargetTextLen)
		cp.TestID = truncateString(r.ScrubText(strings.TrimSpace(cp.TestID)), maxTargetTestIDLen)
		cp.CSS = truncateString(r.ScrubText(strings.TrimSpace(cp.CSS)), maxTargetCSSLen)
		cp.Label = truncateString(r.ScrubText(strings.TrimSpace(cp.Label)), maxTargetLabelLen)
		if len(ev.Target.Ancestors) > 0 {
			limit := len(ev.Target.Ancestors)
			if limit > maxTargetAncestors {
				limit = maxTargetAncestors
			}
			cp.Ancestors = make([]string, 0, limit)
			for i := 0; i < limit; i++ {
				cleaned := truncateString(r.ScrubText(strings.TrimSpace(ev.Target.Ancestors[i])), maxTargetNameLen)
				if cleaned != "" {
					cp.Ancestors = append(cp.Ancestors, cleaned)
				}
			}
		} else {
			cp.Ancestors = nil
		}
		out.Target = &cp
	}

	sensitive := out.Sensitive || r.IsSensitiveField(out.Target, meta)
	if !sensitive && out.Value != "" && r.LooksLikeSecretValue(out.Value) {
		sensitive = true
	}

	if sensitive {
		out.Sensitive = true
		out.Value = ""
		out.Frame = ""
		if out.Kind == KindKey && !isAllowedNavKey(out.Key) {
			out.Key = ""
		}
	} else {
		out.Value = truncateString(r.ScrubText(out.Value), maxEventValueLen)
	}

	if out.Note != "" {
		out.Note = truncateString(r.ScrubText(out.Note), maxEventNoteLen)
	}
	return out
}

func isAllowedNavKey(key string) bool {
	switch key {
	case "Enter", "Escape", "Tab":
		return true
	default:
		return false
	}
}

func normalizeFieldHaystack(s string) string {
	if s == "" {
		return ""
	}
	out := reCamelSplit.ReplaceAllString(s, "$1 $2")
	out = reNonAlphaNumSep.ReplaceAllString(out, " ")
	out = reCollapseSpaces.ReplaceAllString(out, " ")
	return strings.TrimSpace(out)
}

func containsLuhnCard(s string) bool {
	matches := reCardCandidate.FindAllStringSubmatch(s, -1)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		if passesLuhn(digitsOnly(m[1])) {
			return true
		}
	}
	return false
}

func scrubLuhnCards(s string) string {
	if !containsLuhnCard(s) {
		return s
	}
	return reCardCandidate.ReplaceAllStringFunc(s, func(match string) string {
		sub := reCardCandidate.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		digits := digitsOnly(sub[1])
		if !passesLuhn(digits) {
			return match
		}
		return strings.Replace(match, sub[1], telemetry.RedactedPlaceholder, 1)
	})
}

func digitsOnly(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func passesLuhn(digits string) bool {
	n := len(digits)
	if n < 13 || n > 19 {
		return false
	}
	sum := 0
	alt := false
	for i := n - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if d < 0 || d > 9 {
			return false
		}
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}

func truncateString(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}
	var count int
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

// MarshalEventJSONL encodes ev as a single compact JSON line terminated by '\n'.
func MarshalEventJSONL(ev Event) ([]byte, error) {
	if ev.Sensitive {
		ev.Value = ""
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("recorder: marshal event: %w", err)
	}
	out := make([]byte, len(raw)+1)
	copy(out, raw)
	out[len(raw)] = '\n'
	return out, nil
}

// WriteEventsJSONL writes events as newline-delimited JSON to w.
func WriteEventsJSONL(w io.Writer, events []Event) error {
	if w == nil {
		return fmt.Errorf("recorder: writer is nil: %w", ports.ErrInvalidInput)
	}
	for i, ev := range events {
		line, err := MarshalEventJSONL(ev)
		if err != nil {
			return fmt.Errorf("recorder: event %d: %w", i, err)
		}
		if _, err := w.Write(line); err != nil {
			return fmt.Errorf("recorder: write event %d: %w", i, err)
		}
	}
	return nil
}

// ReadEventsJSONL decodes newline-delimited Event records from r.
func ReadEventsJSONL(r io.Reader) ([]Event, error) {
	if r == nil {
		return nil, fmt.Errorf("recorder: reader is nil: %w", ports.ErrInvalidInput)
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), maxJSONLLineBytes)
	events := make([]Event, 0)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev Event
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, fmt.Errorf("recorder: parse events.jsonl line %d: %w", lineNo, err)
		}
		events = append(events, ev)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("recorder: scan events.jsonl: %w", err)
	}
	return events, nil
}

// ReadEventsFile reads and parses an events.jsonl file at path.
func ReadEventsFile(path string) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return ReadEventsJSONL(f)
}
