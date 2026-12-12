package stage

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultRedisDialTimeout    = 2 * time.Second
	defaultRedisIOTimeout      = 3 * time.Second
	defaultRedisMaxIdle        = 8
	defaultRedisIdleCheckAfter = 15 * time.Second
	maxRESPBulkBytes           = 16 << 20 // 16 MiB defensive cap
	maxRESPArrayLen            = 1024
	maxRESPDepth               = 8
)

// RedisBackend abstracts the minimal Redis primitives required by Store so
// production uses RESPClient over TCP/TLS and unit/conformance tests can inject
// FakeRedis with a deterministic ports.Clock.
type RedisBackend interface {
	Eval(ctx context.Context, script string, keys []string, args ...string) (any, error)
	Del(ctx context.Context, keys ...string) (int64, error)
	Ping(ctx context.Context) error
	Close() error
}

// RESPClientConfig configures a pooled stdlib RESP2 Redis client.
type RESPClientConfig struct {
	URL         string
	TLSCAFile   string
	TLSCAPEM    string
	DialTimeout time.Duration
	IOTimeout   time.Duration
	MaxIdle     int
}

type pooledConn struct {
	conn     net.Conn
	rw       *bufio.ReadWriter
	lastUsed time.Time
}

type respError struct {
	raw string
}

func (e *respError) Error() string {
	// Never echo arbitrary payload strings; keep only the Redis error prefix word.
	code, _, _ := strings.Cut(strings.TrimSpace(e.raw), " ")
	if code == "" {
		return "redis: server error"
	}
	return "redis: " + code
}

func (e *respError) isNoScript() bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(e.raw)), "NOSCRIPT")
}

// RESPClient is a thread-safe, pooled RESP2 Redis client supporting redis://
// and rediss:// endpoints, AUTH (legacy and ACL username+password), DB SELECT,
// EVALSHA with transparent NOSCRIPT->EVAL fallback, and Memorystore TLS CA
// query parameters (cacert_b64, cacert_pem, cacert, sslrootcert, sslmode,
// servername, insecure_skip_verify) without ever logging or returning URLs or
// credentials.
type RESPClient struct {
	addr        string
	username    string
	password    string
	db          int
	useTLS      bool
	tlsCfg      *tls.Config
	dialTimeout time.Duration
	ioTimeout   time.Duration
	maxIdle     int

	mu     sync.Mutex
	closed bool
	idle   []*pooledConn
}

var _ RedisBackend = (*RESPClient)(nil)

// NewRESPClient parses cfg.URL (validating scheme, host, DB index, and TLS CA
// settings) and returns a ready RESPClient. Connections are dialed lazily.
func NewRESPClient(cfg RESPClientConfig) (*RESPClient, error) {
	u, err := url.Parse(strings.TrimSpace(cfg.URL))
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: redis: invalid endpoint configuration", ports.ErrInvalidInput)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "redis" && scheme != "rediss" {
		return nil, fmt.Errorf("%w: redis: unsupported URL scheme (use redis:// or rediss://)", ports.ErrInvalidInput)
	}

	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "6379"
	}
	addr := net.JoinHostPort(host, port)

	db := 0
	trimmedPath := strings.Trim(u.Path, "/")
	if trimmedPath != "" {
		parsedDB, parseErr := strconv.Atoi(trimmedPath)
		if parseErr != nil || parsedDB < 0 {
			return nil, fmt.Errorf("%w: redis: invalid database index", ports.ErrInvalidInput)
		}
		db = parsedDB
	}

	var username, password string
	if u.User != nil {
		username = u.User.Username()
		if p, ok := u.User.Password(); ok {
			password = p
		}
	}

	var tlsCfg *tls.Config
	useTLS := scheme == "rediss"
	if useTLS {
		tlsCfg, err = buildRedisTLSConfig(host, u.Query(), cfg.TLSCAFile, cfg.TLSCAPEM)
		if err != nil {
			return nil, err
		}
	}

	dialTimeout := cfg.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultRedisDialTimeout
	}
	ioTimeout := cfg.IOTimeout
	if ioTimeout <= 0 {
		ioTimeout = defaultRedisIOTimeout
	}
	maxIdle := cfg.MaxIdle
	if maxIdle <= 0 {
		maxIdle = defaultRedisMaxIdle
	}

	return &RESPClient{
		addr:        addr,
		username:    username,
		password:    password,
		db:          db,
		useTLS:      useTLS,
		tlsCfg:      tlsCfg,
		dialTimeout: dialTimeout,
		ioTimeout:   ioTimeout,
		maxIdle:     maxIdle,
	}, nil
}

// Ping verifies connectivity to Redis with a RESP PING command.
func (c *RESPClient) Ping(ctx context.Context) error {
	reply, err := c.doCommand(ctx, true, "PING")
	if err != nil {
		return err
	}
	if s, ok := reply.(string); !ok || !strings.EqualFold(s, "PONG") {
		return errors.New("redis: unexpected ping response")
	}
	return nil
}

// Del deletes one or more keys and returns the number of keys removed.
func (c *RESPClient) Del(ctx context.Context, keys ...string) (int64, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	cmd := make([]string, 0, 1+len(keys))
	cmd = append(cmd, "DEL")
	cmd = append(cmd, keys...)
	reply, err := c.doCommand(ctx, true, cmd...)
	if err != nil {
		return 0, err
	}
	n, ok := reply.(int64)
	if !ok {
		return 0, errors.New("redis: unexpected DEL response type")
	}
	return n, nil
}

// Eval executes a Lua script via EVALSHA, falling back transparently to EVAL
// when the script is not yet cached on the Redis server (NOSCRIPT).
func (c *RESPClient) Eval(ctx context.Context, script string, keys []string, args ...string) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	sha := scriptSHA1(script)
	numKeys := strconv.Itoa(len(keys))

	evalshaCmd := make([]string, 0, 3+len(keys)+len(args))
	evalshaCmd = append(evalshaCmd, "EVALSHA", sha, numKeys)
	evalshaCmd = append(evalshaCmd, keys...)
	evalshaCmd = append(evalshaCmd, args...)

	pc, reused, err := c.acquire(ctx)
	if err != nil {
		return nil, err
	}

	reply, healthy, execErr := c.execOnConn(ctx, pc, evalshaCmd...)
	if execErr != nil && reused && !healthy && ctx.Err() == nil {
		// Stale idle connection failed before delivering a reply; discard and
		// dial a fresh connection once.
		_ = pc.conn.Close()
		pc, _, err = c.acquireFresh(ctx)
		if err != nil {
			return nil, err
		}
		reply, healthy, execErr = c.execOnConn(ctx, pc, evalshaCmd...)
	}

	var re *respError
	if execErr != nil && healthy && errors.As(execErr, &re) && re.isNoScript() {
		evalCmd := make([]string, 0, 3+len(keys)+len(args))
		evalCmd = append(evalCmd, "EVAL", script, numKeys)
		evalCmd = append(evalCmd, keys...)
		evalCmd = append(evalCmd, args...)
		reply, healthy, execErr = c.execOnConn(ctx, pc, evalCmd...)
	}

	c.release(pc, healthy)
	return reply, execErr
}

// Close closes all idle pooled connections and prevents further acquisitions.
func (c *RESPClient) Close() error {
	c.mu.Lock()
	c.closed = true
	conns := c.idle
	c.idle = nil
	c.mu.Unlock()

	var errs []error
	for _, pc := range conns {
		if err := pc.conn.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *RESPClient) doCommand(ctx context.Context, retryOnStale bool, args ...string) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	pc, reused, err := c.acquire(ctx)
	if err != nil {
		return nil, err
	}
	reply, healthy, execErr := c.execOnConn(ctx, pc, args...)
	if execErr != nil && retryOnStale && reused && !healthy && ctx.Err() == nil {
		_ = pc.conn.Close()
		pc, _, err = c.acquireFresh(ctx)
		if err != nil {
			return nil, err
		}
		reply, healthy, execErr = c.execOnConn(ctx, pc, args...)
	}
	c.release(pc, healthy)
	return reply, execErr
}

func (c *RESPClient) acquire(ctx context.Context) (*pooledConn, bool, error) {
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil, false, errors.New("redis: client closed")
		}
		n := len(c.idle)
		if n == 0 {
			c.mu.Unlock()
			return c.acquireFresh(ctx)
		}
		pc := c.idle[n-1]
		c.idle = c.idle[:n-1]
		c.mu.Unlock()

		if time.Since(pc.lastUsed) > defaultRedisIdleCheckAfter {
			reply, healthy, err := c.execOnConn(ctx, pc, "PING")
			if err != nil || !healthy {
				_ = pc.conn.Close()
				continue
			}
			if s, ok := reply.(string); !ok || !strings.EqualFold(s, "PONG") {
				_ = pc.conn.Close()
				continue
			}
		}
		return pc, true, nil
	}
}

func (c *RESPClient) acquireFresh(ctx context.Context) (*pooledConn, bool, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return nil, false, errors.New("redis: client closed")
	}

	dialCtx, cancel := context.WithTimeout(ctx, c.dialTimeout)
	defer cancel()

	dialer := &net.Dialer{Timeout: c.dialTimeout}
	var (
		conn net.Conn
		err  error
	)
	if c.useTLS {
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config:    c.tlsCfg.Clone(),
		}
		conn, err = tlsDialer.DialContext(dialCtx, "tcp", c.addr)
	} else {
		conn, err = dialer.DialContext(dialCtx, "tcp", c.addr)
	}
	if err != nil {
		return nil, false, errors.New("redis: connection failed")
	}

	pc := &pooledConn{
		conn:     conn,
		rw:       bufio.NewReadWriter(bufio.NewReaderSize(conn, 16<<10), bufio.NewWriterSize(conn, 16<<10)),
		lastUsed: time.Now(),
	}

	if c.password != "" {
		var authCmd []string
		if c.username != "" {
			authCmd = []string{"AUTH", c.username, c.password}
		} else {
			authCmd = []string{"AUTH", c.password}
		}
		reply, healthy, authErr := c.execOnConn(ctx, pc, authCmd...)
		if authErr != nil || !healthy {
			_ = conn.Close()
			return nil, false, errors.New("redis: auth rejected")
		}
		if s, ok := reply.(string); !ok || !strings.EqualFold(s, "OK") {
			_ = conn.Close()
			return nil, false, errors.New("redis: auth rejected")
		}
	}

	if c.db > 0 {
		reply, healthy, selErr := c.execOnConn(ctx, pc, "SELECT", strconv.Itoa(c.db))
		if selErr != nil || !healthy {
			_ = conn.Close()
			return nil, false, errors.New("redis: select database failed")
		}
		if s, ok := reply.(string); !ok || !strings.EqualFold(s, "OK") {
			_ = conn.Close()
			return nil, false, errors.New("redis: select database failed")
		}
	}

	return pc, false, nil
}

func (c *RESPClient) release(pc *pooledConn, healthy bool) {
	if pc == nil {
		return
	}
	if !healthy {
		_ = pc.conn.Close()
		return
	}
	pc.lastUsed = time.Now()
	c.mu.Lock()
	if c.closed || len(c.idle) >= c.maxIdle {
		c.mu.Unlock()
		_ = pc.conn.Close()
		return
	}
	c.idle = append(c.idle, pc)
	c.mu.Unlock()
}

// execOnConn writes args and reads one RESP2 reply. The boolean healthy reports
// whether the wire stream remains synchronized and reusable in the pool.
func (c *RESPClient) execOnConn(ctx context.Context, pc *pooledConn, args ...string) (any, bool, error) {
	deadline := time.Now().Add(c.ioTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := pc.conn.SetDeadline(deadline); err != nil {
		return nil, false, errors.New("redis: set deadline failed")
	}

	stopCancel := context.AfterFunc(ctx, func() {
		_ = pc.conn.SetDeadline(time.Unix(1, 0))
	})
	defer func() {
		_ = pc.conn.SetDeadline(time.Time{})
	}()

	if err := writeRESPCommand(pc.rw, args...); err != nil {
		stopCancel()
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, false, errors.New("redis: write command failed")
	}

	reply, err := readRESPReply(pc.rw.Reader, 0)
	cancelled := !stopCancel()
	if cancelled && ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if err != nil {
		var re *respError
		if errors.As(err, &re) {
			// Protocol-level Redis error leaves the TCP stream cleanly aligned.
			return nil, true, err
		}
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, false, errors.New("redis: read response failed")
	}
	return reply, true, nil
}

func scriptSHA1(script string) string {
	sum := sha1.Sum([]byte(script))
	return hex.EncodeToString(sum[:])
}

func writeRESPCommand(rw *bufio.ReadWriter, args ...string) error {
	if _, err := fmt.Fprintf(rw, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, arg := range args {
		if _, err := fmt.Fprintf(rw, "$%d\r\n%s\r\n", len(arg), arg); err != nil {
			return err
		}
	}
	return rw.Flush()
}

func readRESPReply(r *bufio.Reader, depth int) (any, error) {
	if depth > maxRESPDepth {
		return nil, errors.New("redis: response nesting too deep")
	}
	line, err := readRESPLine(r)
	if err != nil {
		return nil, err
	}
	if len(line) == 0 {
		return nil, errors.New("redis: empty response line")
	}
	prefix := line[0]
	body := line[1:]

	switch prefix {
	case '+':
		return body, nil
	case '-':
		return nil, &respError{raw: body}
	case ':':
		n, parseErr := strconv.ParseInt(body, 10, 64)
		if parseErr != nil {
			return nil, errors.New("redis: invalid integer response")
		}
		return n, nil
	case '$':
		n, parseErr := strconv.Atoi(body)
		if parseErr != nil || n < -1 || n > maxRESPBulkBytes {
			return nil, errors.New("redis: invalid bulk string length")
		}
		if n == -1 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		if _, readErr := io.ReadFull(r, buf); readErr != nil {
			return nil, readErr
		}
		if buf[n] != '\r' || buf[n+1] != '\n' {
			return nil, errors.New("redis: invalid bulk string terminator")
		}
		return string(buf[:n]), nil
	case '*':
		n, parseErr := strconv.Atoi(body)
		if parseErr != nil || n < -1 || n > maxRESPArrayLen {
			return nil, errors.New("redis: invalid array length")
		}
		if n == -1 {
			return nil, nil
		}
		out := make([]any, n)
		for i := 0; i < n; i++ {
			elem, elemErr := readRESPReply(r, depth+1)
			if elemErr != nil {
				return nil, elemErr
			}
			out[i] = elem
		}
		return out, nil
	default:
		return nil, errors.New("redis: unsupported response prefix")
	}
}

func readRESPLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	if len(line) < 2 || line[len(line)-2] != '\r' {
		return "", errors.New("redis: malformed line terminator")
	}
	return line[:len(line)-2], nil
}

// buildRedisTLSConfig constructs a *tls.Config for rediss:// connections
// supporting HUGO's Memorystore CA query parameters (cacert_b64, cacert_pem,
// cacert, sslrootcert, servername, sslmode, insecure_skip_verify) and env CA
// fallbacks, matching internal/cloud/app/config.go (D-037 / G-032).
func buildRedisTLSConfig(host string, q url.Values, defaultCAFile, defaultCAPEM string) (*tls.Config, error) {
	serverName := strings.TrimSpace(q.Get("servername"))
	if serverName == "" {
		serverName = host
	}

	tlsCfg := &tls.Config{
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
	}

	var explicitInsecureSkip bool
	if raw := strings.TrimSpace(q.Get("insecure_skip_verify")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, errors.New("redis: invalid insecure_skip_verify parameter")
		}
		explicitInsecureSkip = parsed
	}
	sslMode := strings.ToLower(strings.TrimSpace(q.Get("sslmode")))

	queryCA := strings.TrimSpace(q.Get("cacert"))
	if queryCA == "" {
		queryCA = strings.TrimSpace(q.Get("sslrootcert"))
	}
	queryCAPEM := strings.TrimSpace(q.Get("cacert_pem"))
	queryCAB64 := strings.TrimSpace(q.Get("cacert_b64"))
	envCAFile := strings.TrimSpace(defaultCAFile)
	envCAPEM := strings.TrimSpace(defaultCAPEM)

	hasCustomCA := queryCA != "" || queryCAPEM != "" || queryCAB64 != "" || envCAFile != "" || envCAPEM != ""

	var pool *x509.CertPool
	if hasCustomCA || sslMode == "verify-ca" {
		var err error
		pool, err = x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
	}

	if queryCA != "" {
		if err := appendQueryCA(pool, queryCA); err != nil {
			return nil, err
		}
	}
	if queryCAPEM != "" {
		if !pool.AppendCertsFromPEM([]byte(normalizePEM(queryCAPEM))) {
			return nil, errors.New("redis: invalid TLS CA certificate in cacert_pem")
		}
	}
	if queryCAB64 != "" {
		decoded, ok := decodeBase64PEM(queryCAB64)
		if !ok || !pool.AppendCertsFromPEM(decoded) {
			return nil, errors.New("redis: invalid TLS CA certificate in cacert_b64")
		}
	}
	if envCAFile != "" {
		pemBytes, readErr := os.ReadFile(envCAFile)
		if readErr != nil {
			return nil, errors.New("redis: failed to read TLS CA file")
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, errors.New("redis: invalid TLS CA certificate file")
		}
	}
	if envCAPEM != "" {
		if !appendInlineOrBase64PEM(pool, envCAPEM) {
			return nil, errors.New("redis: invalid TLS CA certificate PEM")
		}
	}

	if pool != nil {
		tlsCfg.RootCAs = pool
	}

	switch {
	case explicitInsecureSkip:
		tlsCfg.InsecureSkipVerify = true
	case sslMode == "require" && !hasCustomCA:
		tlsCfg.InsecureSkipVerify = true
	case sslMode == "require" || sslMode == "verify-ca":
		tlsCfg.InsecureSkipVerify = true
		tlsCfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("redis: server presented no TLS certificate")
			}
			certs := make([]*x509.Certificate, len(rawCerts))
			for i, raw := range rawCerts {
				cert, err := x509.ParseCertificate(raw)
				if err != nil {
					return errors.New("redis: invalid server TLS certificate")
				}
				certs[i] = cert
			}
			intermediates := x509.NewCertPool()
			for _, cert := range certs[1:] {
				intermediates.AddCert(cert)
			}
			_, err := certs[0].Verify(x509.VerifyOptions{
				Roots:         pool,
				Intermediates: intermediates,
				KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			})
			return err
		}
	case sslMode == "" || sslMode == "verify-full":
	default:
		return nil, errors.New("redis: unsupported sslmode parameter")
	}

	return tlsCfg, nil
}

func appendQueryCA(pool *x509.CertPool, raw string) error {
	normalized := normalizePEM(raw)
	if strings.Contains(normalized, "-----BEGIN ") {
		if !pool.AppendCertsFromPEM([]byte(normalized)) {
			return errors.New("redis: invalid inline TLS CA certificate")
		}
		return nil
	}

	if info, err := os.Stat(raw); err == nil && !info.IsDir() {
		pemBytes, readErr := os.ReadFile(raw)
		if readErr != nil {
			return errors.New("redis: failed to read TLS CA file")
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return errors.New("redis: invalid TLS CA certificate file")
		}
		return nil
	}

	if decoded, ok := decodeBase64PEM(raw); ok {
		if !pool.AppendCertsFromPEM(decoded) {
			return errors.New("redis: invalid base64 TLS CA certificate")
		}
		return nil
	}

	return errors.New("redis: failed to read TLS CA file")
}

func appendInlineOrBase64PEM(pool *x509.CertPool, raw string) bool {
	normalized := normalizePEM(raw)
	if strings.Contains(normalized, "-----BEGIN ") {
		return pool.AppendCertsFromPEM([]byte(normalized))
	}
	if decoded, ok := decodeBase64PEM(raw); ok {
		return pool.AppendCertsFromPEM(decoded)
	}
	return false
}

func normalizePEM(raw string) string {
	return strings.ReplaceAll(strings.TrimSpace(raw), `\n`, "\n")
}

func decodeBase64PEM(raw string) ([]byte, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	stripWS := func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}
	candidates := []string{strings.Map(stripWS, trimmed)}
	if strings.Contains(trimmed, " ") {
		candidates = append(candidates, strings.Map(stripWS, strings.ReplaceAll(trimmed, " ", "+")))
	}
	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	for _, cand := range candidates {
		for _, enc := range encodings {
			decoded, err := enc.DecodeString(cand)
			if err != nil || len(decoded) == 0 {
				continue
			}
			normalized := normalizePEM(string(decoded))
			if strings.Contains(normalized, "-----BEGIN ") {
				return []byte(normalized), true
			}
		}
	}
	return nil, false
}
