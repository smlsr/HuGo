package vault

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultSecretPlaceholderName is used by anonymous Register(secret) calls
	// so every redacted value follows the `[secret:<name>]` convention (AC-3).
	DefaultSecretPlaceholderName = "redacted"
)

// NamedSecretScrubber extends ports.SecretScrubber with named secret
// registration so redacted values render as `[secret:<name>]`.
type NamedSecretScrubber interface {
	ports.SecretScrubber
	RegisterNamed(name, secret string)
}

type secretVariant struct {
	encoded     string
	placeholder string
}

// Scrubber is a concurrency-safe ports.SecretScrubber that dynamically redacts
// raw, URL-encoded (query/path, upper/lower hex, double-encoded), base64
// (Std/RawStd/URL/RawURL + URL-encoded base64), and JSON-escaped encodings of
// every resolved secret before content reaches the model, transcript, stdout,
// stderr, device_events, audit_events, or OTel logs (CAP-VAULT-CORE, D-044).
type Scrubber struct {
	mu          sync.RWMutex
	entries     map[string]string // raw secret -> placeholder ("[secret:<name>]")
	replacer    *strings.Replacer
	maxMatchLen int
	dirty       bool
}

var (
	_ ports.SecretScrubber = (*Scrubber)(nil)
	_ NamedSecretScrubber  = (*Scrubber)(nil)
)

// NewScrubber returns an initialized, concurrency-safe Scrubber.
func NewScrubber() *Scrubber {
	return &Scrubber{
		entries: make(map[string]string),
	}
}

// Register satisfies ports.SecretScrubber by registering secret under the
// default placeholder `[secret:redacted]`. Empty strings are ignored.
func (s *Scrubber) Register(secret string) {
	if s == nil || secret == "" {
		return
	}
	s.registerWithPlaceholder(secret, formatSecretPlaceholder(DefaultSecretPlaceholderName), false)
}

// RegisterNamed registers secret so all of its raw, URL-encoded, base64, and
// JSON-escaped forms are replaced with `[secret:<name>]`.
func (s *Scrubber) RegisterNamed(name, secret string) {
	if s == nil || secret == "" {
		return
	}
	s.registerWithPlaceholder(secret, formatSecretPlaceholder(name), true)
}

// RegisterPayload registers every non-empty secret value from a resolved
// credential payload. When payload has a single entry, the placeholder uses
// `[secret:<credName>]`; when multiple fields exist, each field uses
// `[secret:<credName>.<field>]`. A `"username"` field identical to usernameHint
// is skipped so public display hints are not over-redacted.
func (s *Scrubber) RegisterPayload(credName string, payload map[string]string, usernameHint *string) {
	if s == nil || len(payload) == 0 {
		return
	}
	fields := make([]string, 0, len(payload))
	for field, val := range payload {
		if val == "" {
			continue
		}
		if field == "username" && usernameHint != nil && val == *usernameHint {
			continue
		}
		fields = append(fields, field)
	}
	sort.Strings(fields)
	single := len(fields) == 1
	for _, field := range fields {
		label := credName
		if !single {
			label = credName + "." + field
		}
		s.RegisterNamed(label, payload[field])
	}
}

func (s *Scrubber) registerWithPlaceholder(secret, placeholder string, overwriteDefault bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[string]string)
	}
	if existing, ok := s.entries[secret]; ok {
		if existing == placeholder {
			return
		}
		// Keep a specific named placeholder over the generic "[secret:redacted]".
		if !overwriteDefault && existing != formatSecretPlaceholder(DefaultSecretPlaceholderName) {
			return
		}
	}
	s.entries[secret] = placeholder
	s.dirty = true
}

// ScrubString replaces every registered secret (and its encodings) in in with
// its `[secret:<name>]` placeholder.
func (s *Scrubber) ScrubString(in string) string {
	if s == nil || in == "" {
		return in
	}
	replacer, _ := s.snapshot()
	if replacer == nil {
		return in
	}
	return replacer.Replace(in)
}

// ScrubBytes replaces every registered secret (and its encodings) in in and
// returns a freshly scrubbed byte slice without mutating in.
func (s *Scrubber) ScrubBytes(in []byte) []byte {
	if s == nil || len(in) == 0 {
		if in == nil {
			return nil
		}
		return append([]byte(nil), in...)
	}
	replacer, _ := s.snapshot()
	if replacer == nil {
		return append([]byte(nil), in...)
	}
	return []byte(replacer.Replace(string(in)))
}

// ScrubJSON scrubs raw JSON bytes (such as device_events, audit_events, or
// serialized tool outputs) while preserving valid JSON formatting.
func (s *Scrubber) ScrubJSON(raw []byte) []byte {
	if s == nil || len(raw) == 0 {
		return raw
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return s.ScrubBytes(raw)
	}
	scrubbed := s.ScrubValue(v)
	out, err := json.Marshal(scrubbed)
	if err != nil {
		return s.ScrubBytes(raw)
	}
	// Run a final string pass in case a secret spanned a key or escaped boundary.
	return s.ScrubBytes(out)
}

// ScrubValue recursively scrubs strings inside arbitrary JSON-like values
// (`string`, `[]any`, `map[string]any`, `map[string]string`, `[]string`).
func (s *Scrubber) ScrubValue(v any) any {
	if s == nil || v == nil {
		return v
	}
	switch x := v.(type) {
	case string:
		return s.ScrubString(x)
	case []byte:
		return s.ScrubBytes(x)
	case []string:
		out := make([]string, len(x))
		for i, item := range x {
			out[i] = s.ScrubString(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = s.ScrubValue(item)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(x))
		for k, val := range x {
			out[s.ScrubString(k)] = s.ScrubString(val)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[s.ScrubString(k)] = s.ScrubValue(val)
		}
		return out
	default:
		return v
	}
}

// Clone returns an independent Scrubber initialized with a snapshot of all
// currently registered secrets (for deriving per-run scrubbers).
func (s *Scrubber) Clone() *Scrubber {
	clone := NewScrubber()
	if s == nil {
		return clone
	}
	s.mu.RLock()
	for secret, placeholder := range s.entries {
		clone.entries[secret] = placeholder
	}
	clone.dirty = len(clone.entries) > 0
	s.mu.RUnlock()
	return clone
}

// Clear removes all registered secrets and discards the cached replacer.
func (s *Scrubber) Clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	clear(s.entries)
	s.replacer = nil
	s.maxMatchLen = 0
	s.dirty = false
	s.mu.Unlock()
}

// MaxMatchLen returns the byte length of the longest currently compiled secret
// encoding variant.
func (s *Scrubber) MaxMatchLen() int {
	if s == nil {
		return 0
	}
	_, maxLen := s.snapshot()
	return maxLen
}

func (s *Scrubber) snapshot() (*strings.Replacer, int) {
	s.mu.RLock()
	if !s.dirty {
		rep := s.replacer
		maxLen := s.maxMatchLen
		s.mu.RUnlock()
		return rep, maxLen
	}
	s.mu.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty {
		return s.replacer, s.maxMatchLen
	}
	if len(s.entries) == 0 {
		s.replacer = nil
		s.maxMatchLen = 0
		s.dirty = false
		return nil, 0
	}

	variants := compileSecretVariants(s.entries)
	pairs := make([]string, 0, len(variants)*2)
	maxLen := 0
	for _, v := range variants {
		if len(v.encoded) > maxLen {
			maxLen = len(v.encoded)
		}
		pairs = append(pairs, v.encoded, v.placeholder)
	}
	s.replacer = strings.NewReplacer(pairs...)
	s.maxMatchLen = maxLen
	s.dirty = false
	return s.replacer, s.maxMatchLen
}

func compileSecretVariants(entries map[string]string) []secretVariant {
	// Deduplicate encoded variants; when two secrets produce the same encoding,
	// keep the first in deterministic order.
	rawSecrets := make([]string, 0, len(entries))
	for sec := range entries {
		rawSecrets = append(rawSecrets, sec)
	}
	sort.Slice(rawSecrets, func(i, j int) bool {
		if len(rawSecrets[i]) != len(rawSecrets[j]) {
			return len(rawSecrets[i]) > len(rawSecrets[j])
		}
		return rawSecrets[i] < rawSecrets[j]
	})

	byEncoded := make(map[string]string, len(rawSecrets)*8)
	add := func(enc, placeholder string) {
		if enc == "" {
			return
		}
		if _, exists := byEncoded[enc]; !exists {
			byEncoded[enc] = placeholder
		}
	}

	for _, sec := range rawSecrets {
		placeholder := entries[sec]
		add(sec, placeholder)

		// URL-encoded variants (query & path, uppercase and lowercase percent hex, double-encoded).
		qe := url.QueryEscape(sec)
		pe := url.PathEscape(sec)
		add(qe, placeholder)
		add(pe, placeholder)
		add(lowercasePercentHex(qe), placeholder)
		add(lowercasePercentHex(pe), placeholder)
		add(url.QueryEscape(qe), placeholder)

		// Base64 variants (Std, RawStd, URL, RawURL) + URL-encoded Std base64.
		rawBytes := []byte(sec)
		b64Std := base64.StdEncoding.EncodeToString(rawBytes)
		b64RawStd := base64.RawStdEncoding.EncodeToString(rawBytes)
		b64URL := base64.URLEncoding.EncodeToString(rawBytes)
		b64RawURL := base64.RawURLEncoding.EncodeToString(rawBytes)
		add(b64Std, placeholder)
		add(b64RawStd, placeholder)
		add(b64URL, placeholder)
		add(b64RawURL, placeholder)
		add(url.QueryEscape(b64Std), placeholder)
		add(lowercasePercentHex(url.QueryEscape(b64Std)), placeholder)

		// JSON-escaped variant (handles quotes, backslashes, newlines, <, >, &).
		if jb, err := json.Marshal(sec); err == nil && len(jb) >= 2 {
			add(string(jb[1:len(jb)-1]), placeholder)
		}
	}

	out := make([]secretVariant, 0, len(byEncoded))
	for enc, ph := range byEncoded {
		out = append(out, secretVariant{encoded: enc, placeholder: ph})
	}
	// Longest-first guarantees longer encodings (e.g. URL-encoded or padded base64)
	// are replaced before shorter substrings.
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].encoded) != len(out[j].encoded) {
			return len(out[i].encoded) > len(out[j].encoded)
		}
		return out[i].encoded < out[j].encoded
	})
	return out
}

func lowercasePercentHex(s string) string {
	if !strings.ContainsRune(s, '%') {
		return s
	}
	b := []byte(s)
	for i := 0; i+2 < len(b); i++ {
		if b[i] == '%' {
			b[i+1] = toLowerASCIIHex(b[i+1])
			b[i+2] = toLowerASCIIHex(b[i+2])
			i += 2
		}
	}
	return string(b)
}

func toLowerASCIIHex(c byte) byte {
	if c >= 'A' && c <= 'F' {
		return c + ('a' - 'A')
	}
	return c
}

func formatSecretPlaceholder(name string) string {
	cleaned := sanitizeSecretLabel(name)
	if cleaned == "" {
		cleaned = DefaultSecretPlaceholderName
	}
	return "[secret:" + cleaned + "]"
}

func sanitizeSecretLabel(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		switch {
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9'):
			b.WriteByte(c)
		case c == '.' || c == '_' || c == '-' || c == ':' || c == '/':
			b.WriteByte(c)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// --- Streaming ScrubWriter (handles secrets split across stdout/stderr chunks) ---

// ScrubbingWriter wraps an io.Writer (such as subprocess stdout/stderr) and
// scrubs registered secrets even when a secret spans consecutive Write calls.
// Callers MUST call Flush or Close when the stream ends so buffered tail bytes
// are scrubbed and written out.
type ScrubbingWriter struct {
	mu       sync.Mutex
	dst      io.Writer
	scrubber *Scrubber
	buf      bytes.Buffer
}

// NewScrubbingWriter creates a streaming writer that scrubs all output through s.
func (s *Scrubber) NewScrubbingWriter(dst io.Writer) *ScrubbingWriter {
	return &ScrubbingWriter{
		dst:      dst,
		scrubber: s,
	}
}

// Write appends p to the rolling window, scrubs, and flushes all bytes that
// cannot be part of a secret split across the next Write boundary.
func (w *ScrubbingWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.dst == nil {
		return 0, io.ErrClosedPipe
	}
	if w.scrubber == nil {
		return w.dst.Write(p)
	}

	w.buf.Write(p)
	maxLen := w.scrubber.MaxMatchLen()
	if maxLen <= 1 {
		scrubbed := w.scrubber.ScrubBytes(w.buf.Bytes())
		w.buf.Reset()
		if len(scrubbed) > 0 {
			if _, err := w.dst.Write(scrubbed); err != nil {
				return 0, err
			}
		}
		return len(p), nil
	}

	scrubbed := w.scrubber.ScrubBytes(w.buf.Bytes())
	keep := maxLen - 1
	if len(scrubbed) <= keep {
		w.buf.Reset()
		w.buf.Write(scrubbed)
		return len(p), nil
	}
	flushLen := len(scrubbed) - keep
	if _, err := w.dst.Write(scrubbed[:flushLen]); err != nil {
		return 0, err
	}
	w.buf.Reset()
	w.buf.Write(scrubbed[flushLen:])
	return len(p), nil
}

// Flush scrubs and writes any remaining buffered tail bytes to dst.
func (w *ScrubbingWriter) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.dst == nil || w.buf.Len() == 0 {
		return nil
	}
	data := w.buf.Bytes()
	if w.scrubber != nil {
		data = w.scrubber.ScrubBytes(data)
	}
	w.buf.Reset()
	if len(data) == 0 {
		return nil
	}
	_, err := w.dst.Write(data)
	return err
}

// Close flushes any remaining buffered bytes.
func (w *ScrubbingWriter) Close() error {
	return w.Flush()
}

// --- slog.Handler wrapper for OTel / structured log scrubbing ---

// WrapSlogHandler wraps next so every emitted log message and attribute
// (including nested groups and WithAttrs values) is dynamically scrubbed by s.
func (s *Scrubber) WrapSlogHandler(next slog.Handler) slog.Handler {
	if s == nil || next == nil {
		return next
	}
	return &scrubbingSlogHandler{
		scrubber: s,
		next:     next,
	}
}

type scrubbingSlogHandler struct {
	scrubber *Scrubber
	next     slog.Handler
}

func (h *scrubbingSlogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *scrubbingSlogHandler) Handle(ctx context.Context, rec slog.Record) error {
	clean := slog.NewRecord(rec.Time, rec.Level, h.scrubber.ScrubString(rec.Message), rec.PC)
	rec.Attrs(func(a slog.Attr) bool {
		clean.AddAttrs(h.scrubAttr(a))
		return true
	})
	return h.next.Handle(ctx, clean)
}

func (h *scrubbingSlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	scrubbed := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		scrubbed[i] = h.scrubAttr(a)
	}
	return &scrubbingSlogHandler{
		scrubber: h.scrubber,
		next:     h.next.WithAttrs(scrubbed),
	}
}

func (h *scrubbingSlogHandler) WithGroup(name string) slog.Handler {
	return &scrubbingSlogHandler{
		scrubber: h.scrubber,
		next:     h.next.WithGroup(h.scrubber.ScrubString(name)),
	}
}

func (h *scrubbingSlogHandler) scrubAttr(a slog.Attr) slog.Attr {
	val := a.Value.Resolve()
	key := h.scrubber.ScrubString(a.Key)
	switch val.Kind() {
	case slog.KindString:
		return slog.String(key, h.scrubber.ScrubString(val.String()))
	case slog.KindGroup:
		group := val.Group()
		out := make([]slog.Attr, len(group))
		for i, g := range group {
			out[i] = h.scrubAttr(g)
		}
		return slog.Attr{Key: key, Value: slog.GroupValue(out...)}
	case slog.KindAny:
		switch v := val.Any().(type) {
		case error:
			return slog.String(key, h.scrubber.ScrubString(v.Error()))
		case fmt.Stringer:
			return slog.String(key, h.scrubber.ScrubString(v.String()))
		case []byte:
			return slog.String(key, h.scrubber.ScrubString(string(v)))
		case map[string]any, map[string]string, []string, []any:
			return slog.Any(key, h.scrubber.ScrubValue(v))
		default:
			return slog.Attr{Key: key, Value: val}
		}
	default:
		return slog.Attr{Key: key, Value: val}
	}
}
