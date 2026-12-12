package token

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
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

	h.servePublicIdempotent(w, r, "choose_account", params.IdempotencyKey, authweb.DefaultChooserTTL, extraFingerprint, func(w http.ResponseWriter, r *http.Request) {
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
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_missing_account_id")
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

// WithRedisChooserCA configures an optional root CA file or inline PEM for
// `rediss://` connections.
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

// RedisChooserStore implements ChooserStore via atomic Redis `SET key 1 NX EX ttl`
// and `DEL key` commands over stdlib RESP (zero third-party driver dependencies,
// no connection opened at construction time).
type RedisChooserStore struct {
	addr      string
	useTLS    bool
	username  string
	password  string
	dbIndex   string
	clock     ports.Clock
	tlsConfig *tls.Config
	caFile    string
	caPEM     string
	timeout   time.Duration
}

// NewRedisChooserStore parses a `redis://` or `rediss://` URL and returns a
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
		addr:     net.JoinHostPort(host, port),
		useTLS:   scheme == "rediss",
		username: username,
		password: password,
		dbIndex:  dbIndex,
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

func (s *RedisChooserStore) buildTLSConfig() (*tls.Config, error) {
	if s.tlsConfig != nil {
		return s.tlsConfig.Clone(), nil
	}
	host, _, _ := net.SplitHostPort(s.addr)
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if s.caFile == "" && s.caPEM == "" {
		return cfg, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	var pemBytes []byte
	if s.caPEM != "" {
		pemBytes = []byte(s.caPEM)
	} else {
		pemBytes, err = os.ReadFile(s.caFile)
		if err != nil {
			return nil, fmt.Errorf("auth/token: read redis TLS CA: %w", err)
		}
	}
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, errors.New("auth/token: invalid redis TLS CA PEM")
	}
	cfg.RootCAs = pool
	return cfg, nil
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
