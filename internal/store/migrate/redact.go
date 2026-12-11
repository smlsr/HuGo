package migrate

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	redactedValue         = "REDACTED"
	redactedDSN           = "[REDACTED-DSN]"
	redactedSQLiteFileDSN = "file:[REDACTED-DSN]"
	sqliteMemory          = ":memory:"
)

const (
	userTokenExtra     = "._~@+-"
	databaseTokenExtra = "._~+-"
)

// sqlitePathRe admits only paths with no colon, '@', '%', whitespace or query
// syntax, so a path can never carry a credential or a parser differential.
var (
	sqlitePathRe = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	sqlStateRe   = regexp.MustCompile(`^[0-9A-Z]{5}$`)
)

var sqliteSafeQueryKeys = map[string]bool{
	"mode": true, "cache": true, "_pragma": true, "_txlock": true,
	"_busy_timeout": true, "_journal_mode": true, "_foreign_keys": true, "_synchronous": true,
}

var sqliteSafePragmas = map[string]bool{
	"busy_timeout": true, "foreign_keys": true, "journal_mode": true,
	"synchronous": true, "cache_size": true, "temp_store": true,
}

// RedactDSN returns a display form of dsn, of either dialect, that cannot
// contain its password. Postgres URLs and keyword/value DSNs are rebuilt from
// the fields pgconn.ParseConfig parsed. Input is treated as SQLite only when it
// is ":memory:", a file: URI, or an unmistakable path (contains '/' or ends in
// .db, .sqlite or .sqlite3) made of [A-Za-z0-9._/-] before any '?'. Anything
// else fails closed to "[REDACTED-DSN]". Open labels DSNs by dialect instead.
func RedactDSN(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	switch {
	case trimmed == "":
		return ""
	case isPostgresURL(trimmed):
		return redactPostgresDSN(trimmed)
	case trimmed == sqliteMemory, hasFileScheme(trimmed), looksLikeSQLitePath(trimmed):
		return redactSQLiteDSN(trimmed)
	case strings.Contains(trimmed, "="):
		return redactPostgresDSN(trimmed)
	default:
		return redactedDSN
	}
}

func isPostgresURL(s string) bool {
	return strings.HasPrefix(s, "postgres://") || strings.HasPrefix(s, "postgresql://")
}

func hasFileScheme(s string) bool {
	return len(s) >= 5 && strings.EqualFold(s[:5], "file:")
}

func looksLikeSQLitePath(s string) bool {
	path, _, _ := strings.Cut(s, "?")
	if !sqlitePathRe.MatchString(path) {
		return false
	}
	lower := strings.ToLower(path)
	return strings.Contains(path, "/") ||
		strings.HasSuffix(lower, ".db") || strings.HasSuffix(lower, ".sqlite") || strings.HasSuffix(lower, ".sqlite3")
}

// redactPostgresDSN is the display form of a Postgres DSN: rebuilt from parsed
// fields, or "[REDACTED-DSN]" when pgconn cannot parse it.
func redactPostgresDSN(dsn string) string {
	cfg, err := pgconn.ParseConfig(strings.TrimSpace(dsn))
	if err != nil {
		return redactedDSN
	}
	return canonicalPostgresDSN(cfg)
}

// canonicalPostgresDSN builds a new URL from parsed fields. Each echoed field
// must be a plain token; anything else is shown as REDACTED, so even a value
// a parser differential moved into the user, host or database is never shown.
func canonicalPostgresDSN(cfg *pgconn.Config) string {
	u := url.URL{Scheme: "postgres"}
	user := ""
	if cfg.User != "" {
		user = tokenOrRedacted(cfg.User, userTokenExtra, 128)
	}
	switch {
	case cfg.Password != "":
		u.User = url.UserPassword(user, redactedValue)
	case user != "":
		u.User = url.User(user)
	}

	type endpoint struct {
		host string
		port uint16
		tls  bool
	}
	endpoints := []endpoint{{cfg.Host, cfg.Port, cfg.TLSConfig != nil}}
	for _, fb := range cfg.Fallbacks {
		endpoints = append(endpoints, endpoint{fb.Host, fb.Port, fb.TLSConfig != nil})
	}
	var tcp, sockets []string
	seen := make(map[string]bool)
	anyTLS := false
	for _, ep := range endpoints {
		anyTLS = anyTLS || ep.tls
		host := ep.host
		if !isDisplayableHost(host) {
			host = redactedValue
		}
		display := host
		if !strings.HasPrefix(ep.host, "/") {
			display = net.JoinHostPort(host, strconv.Itoa(int(ep.port)))
		}
		if seen[display] {
			continue
		}
		seen[display] = true
		if strings.HasPrefix(ep.host, "/") {
			sockets = append(sockets, display)
		} else {
			tcp = append(tcp, display)
		}
	}
	u.Host = strings.Join(tcp, ",")
	if cfg.Database != "" {
		u.Path = "/" + tokenOrRedacted(cfg.Database, databaseTokenExtra, 128)
	}

	q := url.Values{}
	if len(sockets) > 0 {
		q.Set("host", strings.Join(sockets, ","))
		q.Set("port", strconv.Itoa(int(cfg.Port)))
	} else if !anyTLS {
		q.Set("sslmode", "disable")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// redactSQLiteDSN is the display form of a SQLite DSN: its canonical form when
// it passes validSQLiteDSN, otherwise a fixed marker.
func redactSQLiteDSN(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	if canonical, ok := validSQLiteDSN(trimmed); ok {
		return canonical
	}
	if hasFileScheme(trimmed) {
		return redactedSQLiteFileDSN
	}
	return redactedDSN
}

// validSQLiteDSN accepts ":memory:", a plain path, or a file: URI (no userinfo,
// host empty or localhost, no fragment) whose name is ":memory:" or a plain
// path, each with only allowlisted query keys, plain-token values and
// allowlisted pragmas. It returns the canonical display form.
func validSQLiteDSN(dsn string) (string, bool) {
	if dsn == sqliteMemory {
		return dsn, true
	}
	if hasFileScheme(dsn) {
		u, err := url.Parse(dsn)
		if err != nil || u.User != nil || u.Fragment != "" || u.RawPath != "" || (u.Host != "" && u.Host != "localhost") {
			return "", false
		}
		name := u.Opaque
		if name == "" {
			name = u.Path
		}
		if name != sqliteMemory && !sqlitePathRe.MatchString(name) {
			return "", false
		}
		query, ok := validSQLiteQuery(u.RawQuery)
		if !ok {
			return "", false
		}
		rebuilt := url.URL{Scheme: "file", Opaque: u.Opaque, Host: u.Host, Path: u.Path, RawQuery: query}
		return rebuilt.String(), true
	}
	path, rawQuery, _ := strings.Cut(dsn, "?")
	if !sqlitePathRe.MatchString(path) {
		return "", false
	}
	query, ok := validSQLiteQuery(rawQuery)
	if !ok {
		return "", false
	}
	cleaned := filepath.Clean(path)
	if query == "" {
		return cleaned, true
	}
	return cleaned + "?" + query, true
}

func validSQLiteQuery(rawQuery string) (string, bool) {
	if rawQuery == "" {
		return "", true
	}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", false
	}
	for key, values := range vals {
		if !sqliteSafeQueryKeys[key] {
			return "", false
		}
		for _, v := range values {
			if !isPlainToken(v, "_(),.-", 64) {
				return "", false
			}
			if key == "_pragma" {
				name, _, _ := strings.Cut(v, "(")
				if !sqliteSafePragmas[strings.ToLower(name)] {
					return "", false
				}
			}
		}
	}
	return vals.Encode(), true
}

func isPlainToken(s, extra string, maxLen int) bool {
	if s == "" || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.IndexByte(extra, c) >= 0 {
			continue
		}
		return false
	}
	return true
}

// isDisplayableHost reports whether a parsed host (TCP name or address, or a
// unix socket directory) is a plain token safe to echo.
func isDisplayableHost(h string) bool {
	if strings.HasPrefix(h, "/") {
		return isPlainToken(h, "._/-", 255)
	}
	return isPlainToken(h, "._-:", 253)
}

func tokenOrRedacted(s, extra string, maxLen int) string {
	if isPlainToken(s, extra, maxLen) {
		return s
	}
	return redactedValue
}

// connError carries a fixed description. Only the context sentinels, whose
// text is constant, are reachable through Unwrap.
type connError struct {
	msg      string
	sentinel error
}

func (e *connError) Error() string { return e.msg }
func (e *connError) Unwrap() error { return e.sentinel }

// sanitizeConnError classifies an open, connect or ping error into a fixed
// description. It never reads err.Error(): driver errors (pgconn connect
// errors, server messages, net/url and SQLite errors) can echo the DSN,
// runtime parameters or file names.
func sanitizeConnError(err error) error {
	if err == nil {
		return nil
	}
	var (
		pgErr  *pgconn.PgError
		dnsErr *net.DNSError
		opErr  *net.OpError
	)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &connError{msg: "connection timed out", sentinel: context.DeadlineExceeded}
	case errors.Is(err, context.Canceled):
		return &connError{msg: "connection canceled", sentinel: context.Canceled}
	case errors.As(err, &pgErr):
		return &connError{msg: "postgres server error (SQLSTATE " + safeSQLState(pgErr.Code) + ")"}
	case errors.As(err, &dnsErr):
		return &connError{msg: "dns lookup failed"}
	case errors.As(err, &opErr):
		switch {
		case errors.Is(opErr, syscall.ECONNREFUSED):
			return &connError{msg: "connection refused"}
		case opErr.Timeout():
			return &connError{msg: "network i/o timeout"}
		default:
			return &connError{msg: "network error"}
		}
	case errors.Is(err, fs.ErrNotExist):
		return &connError{msg: "database path does not exist"}
	case errors.Is(err, fs.ErrPermission):
		return &connError{msg: "permission denied"}
	default:
		return &connError{msg: "invalid configuration or driver error"}
	}
}

func safeSQLState(code string) string {
	if sqlStateRe.MatchString(code) {
		return code
	}
	return "unknown"
}
