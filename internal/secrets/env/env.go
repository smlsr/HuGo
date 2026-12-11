// Package env implements ports.Secrets backed by process environment variables
// and optional dotenv files (such as config/local.env) for local execution.
package env

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/pkg/ports"
)

var _ ports.Secrets = (*Store)(nil)

// LookupFunc resolves an environment variable name to its value, matching os.LookupEnv.
type LookupFunc func(key string) (string, bool)

// Option configures an env.Store.
type Option func(*Store)

// WithProcessEnv controls whether process environment variables (via LookupFunc,
// defaulting to os.LookupEnv) are consulted on Get. Defaults to true for New and
// NewFromFile, and false for NewMap.
func WithProcessEnv(enabled bool) Option {
	return func(s *Store) {
		s.useProcessEnv = enabled
	}
}

// WithLookupFunc overrides os.LookupEnv when reading environment variables.
// Implies WithProcessEnv(true).
func WithLookupFunc(fn LookupFunc) Option {
	return func(s *Store) {
		s.lookup = fn
		s.useProcessEnv = fn != nil
	}
}

// WithStrictScheme, when true, rejects any SecretRef whose scheme is not
// ports.SecretSchemeEnv.
func WithStrictScheme(strict bool) Option {
	return func(s *Store) {
		s.strictScheme = strict
	}
}

// WithFallbackSchemes allows Get on the named schemes (for example
// ports.SecretSchemeGSM in local development) to fall back to env/file lookup
// when no explicit override was written via Put.
func WithFallbackSchemes(schemes ...ports.SecretScheme) Option {
	return func(s *Store) {
		for _, sc := range schemes {
			s.fallbackSchemes[sc] = true
		}
	}
}

// WithDefaults merges a read-only map of dotenv-level fallback values into the
// store (lower precedence than process environment variables and Put overrides).
func WithDefaults(values map[string]string) Option {
	return func(s *Store) {
		for k, v := range values {
			if v != "" && !isPlaceholder(v) {
				s.fileValues[k] = v
			}
		}
	}
}

// Store implements ports.Secrets over environment variables, optional dotenv
// file entries, and thread-safe in-memory overrides written via Put.
//
// Resolution precedence for env:<KEY>:
//  1. Values written via Put (scoped by canonical "<scheme>:<key>").
//  2. Process environment / LookupFunc (when enabled).
//  3. Loaded dotenv file / defaults map (config/local.env).
//
// Secret values are never embedded in returned errors.
type Store struct {
	mu              sync.RWMutex
	overrides       map[string]string
	fileValues      map[string]string
	lookup          LookupFunc
	useProcessEnv   bool
	strictScheme    bool
	fallbackSchemes map[ports.SecretScheme]bool
}

// New constructs an env.Store backed by process environment variables by default.
func New(opts ...Option) *Store {
	s := &Store{
		overrides:       make(map[string]string),
		fileValues:      make(map[string]string),
		lookup:          os.LookupEnv,
		useProcessEnv:   true,
		fallbackSchemes: map[ports.SecretScheme]bool{ports.SecretSchemeEnv: true},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// NewFromFile constructs an env.Store seeded from a dotenv file such as
// config/local.env, with process environment variables taking precedence over
// file values (matching docs/spec/CONFIG-KEYS.md precedence).
func NewFromFile(path string, opts ...Option) (*Store, error) {
	parsed, err := ParseEnvFile(path)
	if err != nil {
		return nil, err
	}
	allOpts := make([]Option, 0, len(opts)+1)
	allOpts = append(allOpts, WithDefaults(parsed))
	allOpts = append(allOpts, opts...)
	return New(allOpts...), nil
}

// NewMap constructs a hermetic env.Store backed solely by the provided map and
// in-memory Put overrides (process environment lookup disabled by default).
func NewMap(values map[string]string, opts ...Option) *Store {
	allOpts := make([]Option, 0, len(opts)+2)
	allOpts = append(allOpts, WithProcessEnv(false), WithDefaults(values))
	allOpts = append(allOpts, opts...)
	return New(allOpts...)
}

// Get resolves ref from Put overrides, environment variables, or loaded dotenv
// values. Returns ports.ErrInvalidSecretRef when ref is malformed and
// ports.ErrNotFound when unset or empty.
func (s *Store) Get(ctx context.Context, ref string) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}

	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if s.strictScheme && parsed.Scheme != ports.SecretSchemeEnv {
		return "", ports.ErrInvalidSecretRef
	}

	canonical := parsed.String()

	s.mu.RLock()
	if val, ok := s.overrides[canonical]; ok {
		s.mu.RUnlock()
		return val, nil
	}
	allowEnv := s.fallbackSchemes[parsed.Scheme]
	lookup := s.lookup
	useProc := s.useProcessEnv
	s.mu.RUnlock()

	if allowEnv {
		for _, candidate := range envCandidates(parsed.Key) {
			if useProc && lookup != nil {
				if val, ok := lookup(candidate); ok && val != "" && !isPlaceholder(val) {
					return val, nil
				}
			}
			s.mu.RLock()
			val, ok := s.fileValues[candidate]
			s.mu.RUnlock()
			if ok && val != "" && !isPlaceholder(val) {
				return val, nil
			}
		}
	}

	return "", fmt.Errorf("env: secret %q: %w", parsed.Key, ports.ErrNotFound)
}

// Put stores value in the store's thread-safe in-memory override map without
// mutating process-global environment variables. Returned errors never contain value.
func (s *Store) Put(ctx context.Context, ref string, value string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	if s.strictScheme && parsed.Scheme != ports.SecretSchemeEnv {
		return ports.ErrInvalidSecretRef
	}

	s.mu.Lock()
	s.overrides[parsed.String()] = value
	s.mu.Unlock()
	return nil
}

// envCandidates returns the exact key first, followed by its D-006
// UPPER_SNAKE_CASE form if the key uses dot notation.
func envCandidates(key string) []string {
	if !strings.Contains(key, ".") {
		return []string{key}
	}
	upper := strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
	if upper == key {
		return []string{key}
	}
	return []string{key, upper}
}

func isPlaceholder(val string) bool {
	return strings.HasPrefix(val, "__GENERATE") && strings.HasSuffix(val, "__")
}

// ParseEnvFile parses a dotenv file (such as config/local.env) into a map of
// key -> unquoted value. Blank lines, comments, empty values, and unreplaced
// __GENERATE*__ placeholders are omitted.
func ParseEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("env: open %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	return ParseEnv(f)
}

// ParseEnv parses dotenv content from r into a key-value map.
func ParseEnv(r io.Reader) (map[string]string, error) {
	out := make(map[string]string)
	scanner := bufio.NewScanner(r)
	// Support large multi-KB secrets such as PEM/JWK payloads.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		key, rawVal, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("env: malformed line %d: %w", lineNum, ports.ErrInvalidInput)
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, fmt.Errorf("env: empty key on line %d: %w", lineNum, ports.ErrInvalidInput)
		}
		val, err := parseEnvValue(rawVal)
		if err != nil {
			return nil, fmt.Errorf("env: invalid value for %q on line %d: %w", key, lineNum, ports.ErrInvalidInput)
		}
		if val == "" || isPlaceholder(val) {
			delete(out, key)
			continue
		}
		out[key] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("env: read dotenv stream: %w", err)
	}
	return out, nil
}

func parseEnvValue(raw string) (string, error) {
	hasLeadingSpace := len(raw) > 0 && (raw[0] == ' ' || raw[0] == '\t')
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if hasLeadingSpace && raw[0] == '#' {
		return "", nil
	}
	switch raw[0] {
	case '\'':
		end := strings.IndexByte(raw[1:], '\'')
		if end < 0 {
			return "", ports.ErrInvalidInput
		}
		trailing := strings.TrimSpace(raw[end+2:])
		if trailing != "" && !strings.HasPrefix(trailing, "#") {
			return "", ports.ErrInvalidInput
		}
		return raw[1 : end+1], nil
	case '"':
		var b strings.Builder
		escaped := false
		for i := 1; i < len(raw); i++ {
			c := raw[i]
			if escaped {
				switch c {
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				case '\\', '"':
					b.WriteByte(c)
				default:
					b.WriteByte('\\')
					b.WriteByte(c)
				}
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				trailing := strings.TrimSpace(raw[i+1:])
				if trailing != "" && !strings.HasPrefix(trailing, "#") {
					return "", ports.ErrInvalidInput
				}
				return b.String(), nil
			}
			b.WriteByte(c)
		}
		return "", ports.ErrInvalidInput
	default:
		// Strip inline comments preceded by whitespace.
		for i := 1; i < len(raw); i++ {
			if raw[i] == '#' && (raw[i-1] == ' ' || raw[i-1] == '\t') {
				return strings.TrimSpace(raw[:i]), nil
			}
		}
		return raw, nil
	}
}
