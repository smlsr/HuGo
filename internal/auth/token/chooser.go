package token

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	chooserConsumedPrefix  = "chooser:consumed:"
	defaultRedisOpTimeout  = 3 * time.Second
	chooserReleaseTimeout  = 3 * time.Second
	minChooserRedisTTLSecs = 1
)

// ChooserStore atomically marks a chooser ticket digest as consumed across API
// replicas (for example via Redis `SET <key> 1 NX EX <ttl>`).
//
// Consume returns (true, nil) when this caller wins single-use ownership,
// (false, nil) when the ticket was already consumed, or (false, err) when the
// backing store is unreachable. Release removes a claimed marker when session
// issuance fails after claim so a transient error does not burn the ticket.
type ChooserStore interface {
	Consume(ctx context.Context, key string, expiresAt time.Time) (bool, error)
	Release(ctx context.Context, key string) error
}

// chooserConsumptionChecker is an optional read-only probe implemented by
// stores (such as RedisChooserStore) that can check whether a chooser ticket
// marker has already been consumed without claiming it.
type chooserConsumptionChecker interface {
	IsConsumed(ctx context.Context, key string) (bool, error)
}

// ChooseAccount implements `POST /api/v1/auth/choose-account` (gen.ServerInterface).
//
// It consumes a signed 5-minute EdDSA chooser ticket (from `chooser_ticket` in
// the JSON body or fallback `hugo_chooser` HttpOnly cookie), verifies its
// signature, expiry, multi-replica single-use status, and membership in the
// requested `account_id` (matching by ULID or account slug), and issues a
// 15-minute EdDSA access JWT and rotating SHA-256-hashed refresh token for that
// account. Retries carrying the same `Idempotency-Key` and identical payload
// replay the cached `200 OK` session instead of failing with `401`.
func (h *Handler) ChooseAccount(w http.ResponseWriter, r *http.Request, params gen.ChooseAccountParams) {
	writeNoStoreHeaders(w)

	if h == nil || h.sessions == nil {
		kit.WriteError(w, r, ssooidc.ErrProviderUnavailable)
		return
	}

	extraFingerprint := func(rawBody []byte) string {
		var probe struct {
			ChooserTicket *string `json:"chooser_ticket"`
		}
		if err := json.Unmarshal(rawBody, &probe); err == nil && strings.TrimSpace(derefString(probe.ChooserTicket)) != "" {
			return ""
		}
		if c, err := r.Cookie(authweb.ChooserCookieName); err == nil {
			if val := strings.TrimSpace(c.Value); val != "" {
				return "cookie:" + authweb.HashRefreshToken(val)
			}
		}
		return ""
	}

	ttlFn := func(_ int, _ []byte, _ time.Time) time.Duration {
		return authweb.DefaultChooserTTL
	}

	h.servePublicIdempotent(w, r, "choose_account", params.IdempotencyKey, ttlFn, extraFingerprint, nil, func(w http.ResponseWriter, r *http.Request) {
		h.chooseAccountOnce(w, r)
	})
}

func (h *Handler) chooseAccountOnce(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	var req gen.ChooseAccountRequest
	if !decodeJSONBody(w, r, &req, false) {
		return
	}

	targetAccount := strings.TrimSpace(derefString(req.AccountId))
	if targetAccount == "" {
		h.logEvent(ctx, slog.LevelInfo, "", "chooser_missing_account_id")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "account_id is required",
			Pointer: "/account_id",
		})
		return
	}

	rawTicket := strings.TrimSpace(derefString(req.ChooserTicket))
	if rawTicket == "" {
		if c, err := r.Cookie(authweb.ChooserCookieName); err == nil {
			rawTicket = strings.TrimSpace(c.Value)
		}
	}
	if rawTicket == "" {
		clearChooserCookie(w, r)
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_missing_ticket")
		writeUniformAuthRefusal(w, r)
		return
	}

	now := h.clock.Now().UTC()
	claims, err := authweb.VerifyChooserTicket(rawTicket, h.sessions.PublicKey(), now)
	if err != nil {
		clearChooserCookie(w, r)
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_invalid_ticket")
		writeUniformAuthRefusal(w, r)
		return
	}

	var chosen *authweb.ChooserAccountClaim
	for i := range claims.Accounts {
		cand := &claims.Accounts[i]
		if strings.EqualFold(strings.TrimSpace(cand.AccountID), targetAccount) ||
			(strings.TrimSpace(cand.AccountSlug) != "" && strings.EqualFold(strings.TrimSpace(cand.AccountSlug), targetAccount)) {
			chosen = cand
			break
		}
	}
	if chosen == nil {
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_account_not_listed")
		writeUniformAuthRefusal(w, r)
		return
	}

	acctIdent, ok, err := h.loadActiveAccountIdentity(ctx, chosen.UserID, chosen.AccountID)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, chosen.AccountID, "chooser_lookup_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to verify selected account",
		})
		return
	}
	if !ok {
		clearChooserCookie(w, r)
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_account_inactive")
		writeUniformAuthRefusal(w, r)
		return
	}

	// Atomically mark the chooser ticket consumed across API replicas before issuing
	// the session, and release the marker if IssueSession fails transiently.
	ticketExp := time.Unix(claims.Expires, 0).UTC()
	claimed, consumeErr := h.consumeChooserTicket(ctx, rawTicket, now, ticketExp)
	if consumeErr != nil {
		h.logEvent(ctx, slog.LevelError, acctIdent.AccountID, "chooser_consume_store_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to verify chooser ticket consumption",
		})
		return
	}
	if !claimed {
		clearChooserCookie(w, r)
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_ticket_replayed")
		writeUniformAuthRefusal(w, r)
		return
	}

	sess, err := h.sessions.IssueSession(ctx, acctIdent)
	if err != nil {
		h.releaseChooserTicket(ctx, rawTicket)
		h.logEvent(ctx, slog.LevelError, acctIdent.AccountID, "chooser_session_issue_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to issue session",
		})
		return
	}

	clearChooserCookie(w, r)
	setRefreshCookie(w, r, derefString(sess.RefreshToken), authweb.DefaultRefreshTTL)
	h.logEvent(ctx, slog.LevelInfo, derefString(sess.AccountId), "chooser_session_issued")
	httpx.WriteJSON(w, http.StatusOK, sess)
}

func (h *Handler) consumeChooserTicket(ctx context.Context, rawTicket string, now, expiresAt time.Time) (bool, error) {
	digest := authweb.HashRefreshToken(rawTicket)
	stateKey := chooserConsumedPrefix + digest

	if h.chooserStore != nil {
		claimed, err := h.chooserStore.Consume(ctx, stateKey, expiresAt)
		if err != nil || !claimed {
			return false, err
		}
	}

	if h.db != nil {
		claimed, err := h.consumeChooserInDB(ctx, stateKey, expiresAt)
		if err != nil {
			if h.chooserStore != nil {
				releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), chooserReleaseTimeout)
				defer cancel()
				_ = h.chooserStore.Release(releaseCtx, stateKey)
			}
			return false, err
		}
		return claimed, nil
	}

	if h.chooserStore != nil {
		return true, nil
	}

	// Unit-test fallback only when neither DB nor ChooserStore is configured.
	return h.consumeChooserLocal(digest, now, expiresAt), nil
}

// isChooserTicketConsumed reports whether rawTicket has already been consumed
// in the shared DB, ChooserStore, or local fallback.
func (h *Handler) isChooserTicketConsumed(ctx context.Context, rawTicket string, now time.Time) bool {
	digest := authweb.HashRefreshToken(rawTicket)
	stateKey := chooserConsumedPrefix + digest

	if h.db != nil {
		var row corestore.SSOState
		err := h.db.WithContext(ctx).
			Select("state").
			Where("state = ?", stateKey).
			First(&row).Error
		if err == nil {
			return true
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			// Fail safe: treat lookup errors as stale so Login mints a fresh ticket.
			return true
		}
	}

	if checker, ok := h.chooserStore.(chooserConsumptionChecker); ok && checker != nil {
		used, err := checker.IsConsumed(ctx, stateKey)
		if err != nil || used {
			return true
		}
	}

	if h.db == nil && h.chooserStore == nil {
		h.chooserMu.Lock()
		exp, exists := h.consumedChooser[digest]
		h.chooserMu.Unlock()
		if exists && exp.After(now) {
			return true
		}
	}
	return false
}

func (h *Handler) consumeChooserInDB(ctx context.Context, stateKey string, expiresAt time.Time) (bool, error) {
	row := corestore.SSOState{
		State:     stateKey,
		Pending:   []byte("1"),
		ExpiresAt: expiresAt.UTC(),
	}
	res := h.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "state"}},
			DoNothing: true,
		}).
		Create(&row)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

func (h *Handler) releaseChooserTicket(ctx context.Context, rawTicket string) {
	digest := authweb.HashRefreshToken(rawTicket)
	stateKey := chooserConsumedPrefix + digest

	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), chooserReleaseTimeout)
	defer cancel()

	if h.db != nil {
		_ = h.db.WithContext(releaseCtx).Where("state = ?", stateKey).Delete(&corestore.SSOState{}).Error
	}
	if h.chooserStore != nil {
		_ = h.chooserStore.Release(releaseCtx, stateKey)
	}
	if h.db == nil && h.chooserStore == nil {
		h.chooserMu.Lock()
		delete(h.consumedChooser, digest)
		h.chooserMu.Unlock()
	}
}

func (h *Handler) consumeChooserLocal(digest string, now, expiresAt time.Time) bool {
	h.chooserMu.Lock()
	defer h.chooserMu.Unlock()

	for k, exp := range h.consumedChooser {
		if !exp.After(now) {
			delete(h.consumedChooser, k)
		}
	}
	if _, alreadyUsed := h.consumedChooser[digest]; alreadyUsed {
		return false
	}
	if len(h.consumedChooser) >= maxConsumedChooserCount {
		var oldestKey string
		var oldestExp time.Time
		for k, exp := range h.consumedChooser {
			if oldestKey == "" || exp.Before(oldestExp) {
				oldestKey = k
				oldestExp = exp
			}
		}
		if oldestKey != "" {
			delete(h.consumedChooser, oldestKey)
		}
	}
	h.consumedChooser[digest] = expiresAt
	return true
}

// RedisChooserOption configures a RedisChooserStore.
type RedisChooserOption func(*RedisChooserStore)

// WithRedisChooserClock overrides the wall clock used for TTL computation.
func WithRedisChooserClock(clk ports.Clock) RedisChooserOption {
	return func(s *RedisChooserStore) {
		if clk != nil {
			s.clock = clk
		}
	}
}

// WithRedisChooserTLS supplies a custom *tls.Config for `rediss://` endpoints.
func WithRedisChooserTLS(cfg *tls.Config) RedisChooserOption {
	return func(s *RedisChooserStore) {
		s.tlsConfig = cfg
	}
}

// WithRedisChooserCA configures an optional root CA file or inline/base64 PEM
// for `rediss://` connections (matching `internal/cloud/app` Redis TLS config).
func WithRedisChooserCA(caFile, caPEM string) RedisChooserOption {
	return func(s *RedisChooserStore) {
		s.caFile = strings.TrimSpace(caFile)
		s.caPEM = strings.TrimSpace(caPEM)
	}
}

// WithRedisChooserTimeout overrides the per-command dial and I/O timeout.
func WithRedisChooserTimeout(d time.Duration) RedisChooserOption {
	return func(s *RedisChooserStore) {
		if d > 0 {
			s.timeout = d
		}
	}
}

// RedisChooserStore implements ChooserStore via atomic Redis `SET key 1 NX EX ttl`,
// `EXISTS key`, and `DEL key` commands over stdlib RESP (zero third-party driver
// dependencies, no connection opened at construction time, and full Memorystore
// TLS parameter parity with `internal/cloud/app`).
type RedisChooserStore struct {
	host      string
	addr      string
	useTLS    bool
	username  string
	password  string
	dbIndex   string
	query     url.Values
	clock     ports.Clock
	tlsConfig *tls.Config
	caFile    string
	caPEM     string
	timeout   time.Duration
}

// NewRedisChooserStore parses a `redis://` or `rediss://` URL (preserving TLS
// query parameters `cacert`, `sslrootcert`, `cacert_pem`, `cacert_b64`,
// `servername`, `sslmode`, and `insecure_skip_verify`) and returns a
// ChooserStore that executes atomic `SET <key> 1 NX EX <ttl>` on each Consume.
func NewRedisChooserStore(redisURL string, opts ...RedisChooserOption) (*RedisChooserStore, error) {
	u, err := url.Parse(strings.TrimSpace(redisURL))
	if err != nil {
		return nil, fmt.Errorf("auth/token: parse redis url: %w", err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "redis" && scheme != "rediss" {
		return nil, fmt.Errorf("auth/token: unsupported redis scheme %q", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("auth/token: redis host is required")
	}
	port := u.Port()
	if port == "" {
		port = "6379"
	}

	var username, password string
	if u.User != nil {
		username = u.User.Username()
		password, _ = u.User.Password()
	}
	dbIndex := strings.TrimPrefix(strings.TrimSpace(u.Path), "/")

	store := &RedisChooserStore{
		host:     host,
		addr:     net.JoinHostPort(host, port),
		useTLS:   scheme == "rediss",
		username: username,
		password: password,
		dbIndex:  dbIndex,
		query:    u.Query(),
		clock:    ports.RealClock{},
		timeout:  defaultRedisOpTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(store)
		}
	}
	return store, nil
}

// Consume executes `SET <key> 1 NX EX <ttlSeconds>` against Redis.
func (s *RedisChooserStore) Consume(ctx context.Context, key string, expiresAt time.Time) (bool, error) {
	now := s.clock.Now().UTC()
	ttlSecs := int(math.Ceil(expiresAt.Sub(now).Seconds()))
	if ttlSecs < minChooserRedisTTLSecs {
		ttlSecs = minChooserRedisTTLSecs
	}

	conn, br, err := s.dialAndAuth(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()

	if err := writeRESPCommand(conn, "SET", key, "1", "NX", "EX", strconv.Itoa(ttlSecs)); err != nil {
		return false, err
	}
	line, err := readRESPLine(br)
	if err != nil {
		return false, err
	}
	switch {
	case strings.HasPrefix(line, "+OK"):
		return true, nil
	case line == "$-1" || line == "_":
		return false, nil
	case strings.HasPrefix(line, "-"):
		return false, fmt.Errorf("auth/token: redis SET error: %s", strings.TrimPrefix(line, "-"))
	default:
		return false, fmt.Errorf("auth/token: unexpected redis SET reply %q", line)
	}
}

// IsConsumed executes `EXISTS <key>` against Redis.
func (s *RedisChooserStore) IsConsumed(ctx context.Context, key string) (bool, error) {
	conn, br, err := s.dialAndAuth(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()

	if err := writeRESPCommand(conn, "EXISTS", key); err != nil {
		return false, err
	}
	line, err := readRESPLine(br)
	if err != nil {
		return false, err
	}
	if strings.HasPrefix(line, "-") {
		return false, fmt.Errorf("auth/token: redis EXISTS error: %s", strings.TrimPrefix(line, "-"))
	}
	if strings.HasPrefix(line, ":") {
		n, parseErr := strconv.Atoi(strings.TrimPrefix(line, ":"))
		if parseErr != nil {
			return false, fmt.Errorf("auth/token: unexpected redis EXISTS reply %q", line)
		}
		return n > 0, nil
	}
	return false, fmt.Errorf("auth/token: unexpected redis EXISTS reply %q", line)
}

// Release executes `DEL <key>` against Redis.
func (s *RedisChooserStore) Release(ctx context.Context, key string) error {
	conn, br, err := s.dialAndAuth(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	if err := writeRESPCommand(conn, "DEL", key); err != nil {
		return err
	}
	line, err := readRESPLine(br)
	if err != nil {
		return err
	}
	if strings.HasPrefix(line, "-") {
		return fmt.Errorf("auth/token: redis DEL error: %s", strings.TrimPrefix(line, "-"))
	}
	return nil
}

func (s *RedisChooserStore) dialAndAuth(ctx context.Context) (net.Conn, *bufio.Reader, error) {
	deadline := time.Now().Add(s.timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}

	dialer := &net.Dialer{Timeout: s.timeout}
	var (
		conn net.Conn
		err  error
	)
	if s.useTLS {
		cfg, cfgErr := s.buildTLSConfig()
		if cfgErr != nil {
			return nil, nil, cfgErr
		}
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: cfg}).DialContext(ctx, "tcp", s.addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", s.addr)
	}
	if err != nil {
		return nil, nil, err
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}

	br := bufio.NewReader(conn)
	if s.password != "" {
		if s.username != "" {
			err = writeRESPCommand(conn, "AUTH", s.username, s.password)
		} else {
			err = writeRESPCommand(conn, "AUTH", s.password)
		}
		if err != nil {
			_ = conn.Close()
			return nil, nil, err
		}
		line, rerr := readRESPLine(br)
		if rerr != nil {
			_ = conn.Close()
			return nil, nil, rerr
		}
		if strings.HasPrefix(line, "-") {
			_ = conn.Close()
			return nil, nil, fmt.Errorf("auth/token: redis AUTH error: %s", strings.TrimPrefix(line, "-"))
		}
	}
	if s.dbIndex != "" && s.dbIndex != "0" {
		if err := writeRESPCommand(conn, "SELECT", s.dbIndex); err != nil {
			_ = conn.Close()
			return nil, nil, err
		}
		line, rerr := readRESPLine(br)
		if rerr != nil {
			_ = conn.Close()
			return nil, nil, rerr
		}
		if strings.HasPrefix(line, "-") {
			_ = conn.Close()
			return nil, nil, fmt.Errorf("auth/token: redis SELECT error: %s", strings.TrimPrefix(line, "-"))
		}
	}
	return conn, br, nil
}

// buildTLSConfig mirrors `internal/cloud/app.buildRedisTLSConfig` so cloud
// REDIS_URL query parameters (`cacert`, `sslrootcert`, `cacert_pem`,
// `cacert_b64`, `servername`, `sslmode`, `insecure_skip_verify`) and env CA
// PEM/base64 values perform identical Memorystore TLS verification.
func (s *RedisChooserStore) buildTLSConfig() (*tls.Config, error) {
	if s.tlsConfig != nil {
		return s.tlsConfig.Clone(), nil
	}

	q := s.query
	serverName := strings.TrimSpace(q.Get("servername"))
	if serverName == "" {
		serverName = s.host
	}
	if serverName == "" {
		serverName, _, _ = net.SplitHostPort(s.addr)
	}

	tlsCfg := &tls.Config{
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
	}

	var explicitInsecureSkip bool
	if raw := strings.TrimSpace(q.Get("insecure_skip_verify")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, errors.New("auth/token: invalid redis insecure_skip_verify parameter")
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
	envCAFile := strings.TrimSpace(s.caFile)
	envCAPEM := strings.TrimSpace(s.caPEM)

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
		if err := appendRedisQueryCA(pool, queryCA); err != nil {
			return nil, err
		}
	}
	if queryCAPEM != "" {
		if !pool.AppendCertsFromPEM([]byte(normalizeRedisPEM(queryCAPEM))) {
			return nil, errors.New("auth/token: invalid redis TLS CA certificate in cacert_pem")
		}
	}
	if queryCAB64 != "" {
		decoded, ok := decodeRedisBase64PEM(queryCAB64)
		if !ok || !pool.AppendCertsFromPEM(decoded) {
			return nil, errors.New("auth/token: invalid redis TLS CA certificate in cacert_b64")
		}
	}
	if envCAFile != "" {
		pemBytes, readErr := os.ReadFile(envCAFile)
		if readErr != nil {
			return nil, errors.New("auth/token: failed to read redis TLS CA file")
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, errors.New("auth/token: invalid redis TLS CA certificate file")
		}
	}
	if envCAPEM != "" {
		if !appendRedisInlineOrBase64PEM(pool, envCAPEM) {
			return nil, errors.New("auth/token: invalid redis TLS CA certificate PEM")
		}
	}

	if pool != nil {
		tlsCfg.RootCAs = pool
	}

	// `sslmode=require` with a custom CA and `sslmode=verify-ca` verify the
	// certificate chain against RootCAs without enforcing hostname matching.
	switch {
	case explicitInsecureSkip:
		tlsCfg.InsecureSkipVerify = true
	case sslMode == "require" && !hasCustomCA:
		tlsCfg.InsecureSkipVerify = true
	case sslMode == "require" || sslMode == "verify-ca":
		tlsCfg.InsecureSkipVerify = true
		tlsCfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("auth/token: redis server presented no TLS certificate")
			}
			certs := make([]*x509.Certificate, len(rawCerts))
			for i, raw := range rawCerts {
				c, err := x509.ParseCertificate(raw)
				if err != nil {
					return errors.New("auth/token: invalid redis server TLS certificate")
				}
				certs[i] = c
			}
			intermediates := x509.NewCertPool()
			for _, c := range certs[1:] {
				intermediates.AddCert(c)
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
		return nil, errors.New("auth/token: unsupported redis sslmode parameter")
	}

	return tlsCfg, nil
}

func appendRedisQueryCA(pool *x509.CertPool, raw string) error {
	normalized := normalizeRedisPEM(raw)
	if strings.Contains(normalized, "-----BEGIN ") {
		if !pool.AppendCertsFromPEM([]byte(normalized)) {
			return errors.New("auth/token: invalid inline redis TLS CA certificate")
		}
		return nil
	}

	if info, err := os.Stat(raw); err == nil && !info.IsDir() {
		pemBytes, readErr := os.ReadFile(raw)
		if readErr != nil {
			return errors.New("auth/token: failed to read redis TLS CA file")
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return errors.New("auth/token: invalid redis TLS CA certificate file")
		}
		return nil
	}

	if decoded, ok := decodeRedisBase64PEM(raw); ok {
		if !pool.AppendCertsFromPEM(decoded) {
			return errors.New("auth/token: invalid base64 redis TLS CA certificate")
		}
		return nil
	}

	return errors.New("auth/token: failed to read redis TLS CA file")
}

func appendRedisInlineOrBase64PEM(pool *x509.CertPool, raw string) bool {
	normalized := normalizeRedisPEM(raw)
	if strings.Contains(normalized, "-----BEGIN ") {
		return pool.AppendCertsFromPEM([]byte(normalized))
	}
	if decoded, ok := decodeRedisBase64PEM(raw); ok {
		return pool.AppendCertsFromPEM(decoded)
	}
	return false
}

func normalizeRedisPEM(raw string) string {
	return strings.ReplaceAll(strings.TrimSpace(raw), `\n`, "\n")
}

func decodeRedisBase64PEM(raw string) ([]byte, bool) {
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
		// Unescaped '+' in URL query strings decodes to a space.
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
			normalized := normalizeRedisPEM(string(decoded))
			if strings.Contains(normalized, "-----BEGIN ") {
				return []byte(normalized), true
			}
		}
	}
	return nil, false
}

func writeRESPCommand(w io.Writer, args ...string) error {
	var b strings.Builder
	b.WriteString("*")
	b.WriteString(strconv.Itoa(len(args)))
	b.WriteString("\r\n")
	for _, arg := range args {
		b.WriteString("$")
		b.WriteString(strconv.Itoa(len(arg)))
		b.WriteString("\r\n")
		b.WriteString(arg)
		b.WriteString("\r\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func readRESPLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
