package httpx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// HeaderIdempotencyKey is the request header carrying a client-generated
	// idempotency token for safe mutation retries (max 128 bytes per OpenAPI).
	HeaderIdempotencyKey = "Idempotency-Key"

	// MaxIdempotencyKeyLength is the maximum permitted length of Idempotency-Key.
	MaxIdempotencyKeyLength = 128

	// DefaultIdempotencyTTL is the retention period for cached mutation responses.
	DefaultIdempotencyTTL = 24 * time.Hour

	// DefaultIdempotencyPersistTimeout bounds the detached persistence write
	// after a handler completes so a late client disconnect never drops the
	// completed idempotency record.
	DefaultIdempotencyPersistTimeout = 5 * time.Second
)

// IdempotencyRecord stores the first non-5xx HTTP response for a tenant's
// Idempotency-Key along with the SHA-256 fingerprint of the original request.
type IdempotencyRecord struct {
	ID          string              `json:"id"`
	AccountID   string              `json:"account_id"`
	Key         string              `json:"key"`
	Method      string              `json:"method"`
	Path        string              `json:"path"`
	RequestHash string              `json:"request_hash"`
	StatusCode  int                 `json:"status_code"`
	Headers     map[string][]string `json:"headers,omitempty"`
	Body        []byte              `json:"body,omitempty"`
	CreatedAt   time.Time           `json:"created_at"`
	ExpiresAt   time.Time           `json:"expires_at"`
}

// IdempotencyRecordID extracts the repository primary key from an
// IdempotencyRecord (suitable as the idOf argument to fakes.NewMemoryRepo).
func IdempotencyRecordID(rec IdempotencyRecord) string {
	return rec.ID
}

// CloneIdempotencyRecord returns a deep copy of rec so caller or test mutations
// cannot alias stored headers or body slices (suitable for fakes.WithClone).
func CloneIdempotencyRecord(rec IdempotencyRecord) IdempotencyRecord {
	if rec.Headers != nil {
		hdrs := make(map[string][]string, len(rec.Headers))
		for k, vals := range rec.Headers {
			hdrs[k] = slices.Clone(vals)
		}
		rec.Headers = hdrs
	}
	rec.Body = slices.Clone(rec.Body)
	return rec
}

// IdempotencyConfig configures the Idempotency middleware.
type IdempotencyConfig struct {
	// Repo stores tenant-scoped IdempotencyRecord values via pkg/ports.Repo.
	Repo ports.Repo[IdempotencyRecord]

	// Clock supplies wall time for TTL checks and expiry timestamps.
	// Defaults to ports.RealClock{}.
	Clock ports.Clock

	// TTL is how long completed non-5xx responses remain replayable.
	// Defaults to DefaultIdempotencyTTL (24h).
	TTL time.Duration

	// MaxBodyBytes bounds the request body buffered for hashing when no
	// upstream BodyLimit middleware is installed. Defaults to DefaultMaxBodyBytes.
	MaxBodyBytes int64

	// PersistTimeout bounds the detached repo.Put write after handler completion.
	// Defaults to DefaultIdempotencyPersistTimeout (5s).
	PersistTimeout time.Duration

	// Methods optionally restricts which HTTP methods participate in
	// idempotency. Defaults to POST, PUT, PATCH, and DELETE.
	Methods map[string]bool
}

type inflightKey struct {
	accountID string
	key       string
}

type inflightCall struct {
	done   chan struct{}
	record *IdempotencyRecord
}

// IdempotencyMiddleware enforces Idempotency-Key deduplication, replay,
// conflict detection (409 idempotency_key_reuse), 24h TTL expiry, and
// singleflight coordination for concurrent duplicate requests.
type IdempotencyMiddleware struct {
	repo           ports.Repo[IdempotencyRecord]
	clock          ports.Clock
	ttl            time.Duration
	persistTimeout time.Duration
	maxBodyBytes   int64
	methods        map[string]bool

	mu       sync.Mutex
	inflight map[inflightKey]*inflightCall
}

// NewIdempotencyMiddleware creates an IdempotencyMiddleware from cfg.
func NewIdempotencyMiddleware(cfg IdempotencyConfig) *IdempotencyMiddleware {
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = DefaultIdempotencyTTL
	}
	persistTimeout := cfg.PersistTimeout
	if persistTimeout <= 0 {
		persistTimeout = DefaultIdempotencyPersistTimeout
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}

	var methods map[string]bool
	if len(cfg.Methods) > 0 {
		methods = make(map[string]bool, len(cfg.Methods))
		for m, enabled := range cfg.Methods {
			if enabled {
				methods[strings.ToUpper(strings.TrimSpace(m))] = true
			}
		}
	} else {
		methods = map[string]bool{
			http.MethodPost:   true,
			http.MethodPut:    true,
			http.MethodPatch:  true,
			http.MethodDelete: true,
		}
	}

	return &IdempotencyMiddleware{
		repo:           cfg.Repo,
		clock:          clock,
		ttl:            ttl,
		persistTimeout: persistTimeout,
		maxBodyBytes:   maxBody,
		methods:        methods,
		inflight:       make(map[inflightKey]*inflightCall),
	}
}

// Idempotency returns a standard Chi/net/http middleware enforcing
// Idempotency-Key semantics backed by cfg.Repo.
func Idempotency(cfg IdempotencyConfig) func(http.Handler) http.Handler {
	return NewIdempotencyMiddleware(cfg).Middleware
}

// Middleware wraps next with Idempotency-Key replay and conflict detection.
func (m *IdempotencyMiddleware) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !m.methods[r.Method] {
			next.ServeHTTP(w, r)
			return
		}

		rawKey := r.Header.Get(HeaderIdempotencyKey)
		if rawKey == "" {
			next.ServeHTTP(w, r)
			return
		}

		key, valid := validateIdempotencyKey(rawKey)
		if !valid {
			ErrorContext(
				w,
				r.Context(),
				http.StatusBadRequest,
				CodeInvalidRequest,
				Problem{
					Status:  http.StatusBadRequest,
					Code:    CodeInvalidRequest,
					Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
					Pointer: "/header/Idempotency-Key",
				},
			)
			return
		}

		if m.repo == nil {
			ErrorContext(w, r.Context(), http.StatusInternalServerError, CodeInternal, nil)
			return
		}

		acct, err := ports.RequireAccount(r.Context())
		if err != nil {
			FromError(w, r, err)
			return
		}

		body, err := readAndRestoreBody(w, r, m.maxBodyBytes)
		if err != nil {
			FromError(w, r, err)
			return
		}

		reqPath := canonicalRequestPath(r.URL)
		reqHash := HashRequest(r.Method, reqPath, body)
		ikey := inflightKey{accountID: acct, key: key}

		for {
			m.mu.Lock()
			if active, ok := m.inflight[ikey]; ok {
				m.mu.Unlock()
				select {
				case <-active.done:
				case <-r.Context().Done():
					FromError(w, r, r.Context().Err())
					return
				}
				if active.record != nil {
					m.writeMatchedOrConflict(w, r, *active.record, r.Method, reqPath, reqHash)
					return
				}
				// Leader failed with a non-cacheable 5xx or panicked; retry loop.
				if err := r.Context().Err(); err != nil {
					FromError(w, r, err)
					return
				}
				continue
			}

			call := &inflightCall{done: make(chan struct{})}
			m.inflight[ikey] = call
			m.mu.Unlock()

			m.executeAsLeader(w, r, next, acct, key, reqPath, reqHash, ikey, call)
			return
		}
	})
}

func (m *IdempotencyMiddleware) executeAsLeader(
	w http.ResponseWriter,
	r *http.Request,
	next http.Handler,
	acct, key, reqPath, reqHash string,
	ikey inflightKey,
	call *inflightCall,
) {
	defer func() {
		m.mu.Lock()
		delete(m.inflight, ikey)
		m.mu.Unlock()
		close(call.done)
	}()

	ctx := r.Context()
	now := m.clock.Now().UTC()

	existing, err := m.repo.Get(ctx, key)
	if err == nil {
		if existing.AccountID == acct && !isRecordExpired(existing, now, m.ttl) {
			recCopy := CloneIdempotencyRecord(existing)
			call.record = &recCopy
			m.writeMatchedOrConflict(w, r, recCopy, r.Method, reqPath, reqHash)
			return
		}
	} else if !errors.Is(err, ports.ErrNotFound) {
		FromError(w, r, err)
		return
	}

	traceID := TraceIDFromContext(ctx)
	if traceID == "" {
		traceID = traceIDFromWriter(w)
	}
	recWriter := newBufferedResponseWriter(traceID)
	next.ServeHTTP(recWriter, r)

	status := recWriter.statusCode()
	respHeaders := filterCacheableHeaders(recWriter.header)
	respBody := slices.Clone(recWriter.body.Bytes())

	// Persist cacheable responses (excluding transient 5xx, 429, and 408 outcomes)
	// so subsequent retries replay the exact result. Always populate call.record
	// for waiting followers and detach request cancellation with a bounded
	// timeout so a late client disconnect never causes duplicate execution.
	if isCacheableIdempotencyStatus(status) {
		completedAt := m.clock.Now().UTC()
		rec := IdempotencyRecord{
			ID:          key,
			AccountID:   acct,
			Key:         key,
			Method:      r.Method,
			Path:        reqPath,
			RequestHash: reqHash,
			StatusCode:  status,
			Headers:     respHeaders,
			Body:        respBody,
			CreatedAt:   completedAt,
			ExpiresAt:   completedAt.Add(m.ttl),
		}
		recCopy := CloneIdempotencyRecord(rec)
		call.record = &recCopy

		putCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.persistTimeout)
		defer cancel()
		_ = m.repo.Put(putCtx, CloneIdempotencyRecord(rec))
	}

	writeBufferedResponse(w, status, recWriter.header, respBody)
}

func isCacheableIdempotencyStatus(status int) bool {
	if status >= http.StatusInternalServerError {
		return false
	}
	if status == http.StatusTooManyRequests || status == http.StatusRequestTimeout {
		return false
	}
	return true
}

func (m *IdempotencyMiddleware) writeMatchedOrConflict(
	w http.ResponseWriter,
	r *http.Request,
	rec IdempotencyRecord,
	method, reqPath, reqHash string,
) {
	if rec.RequestHash != reqHash || rec.Method != method || rec.Path != reqPath {
		ErrorContext(
			w,
			r.Context(),
			http.StatusConflict,
			CodeIdempotencyKeyReuse,
			Problem{
				Status: http.StatusConflict,
				Code:   CodeIdempotencyKeyReuse,
				Detail: "Idempotency-Key was previously used with a different request payload",
			},
		)
		return
	}
	replayRecord(w, rec)
}

func isRecordExpired(rec IdempotencyRecord, now time.Time, ttl time.Duration) bool {
	if !rec.ExpiresAt.IsZero() {
		return !now.Before(rec.ExpiresAt)
	}
	if !rec.CreatedAt.IsZero() {
		return !now.Before(rec.CreatedAt.Add(ttl))
	}
	return false
}

func replayRecord(w http.ResponseWriter, rec IdempotencyRecord) {
	dst := w.Header()
	for k, vals := range rec.Headers {
		dst[k] = slices.Clone(vals)
	}
	buildinfo.WriteHealthHeader(w)
	status := rec.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if len(rec.Body) > 0 {
		_, _ = w.Write(rec.Body)
	}
}

func writeBufferedResponse(w http.ResponseWriter, status int, hdrs http.Header, body []byte) {
	dst := w.Header()
	for k, vals := range hdrs {
		dst[k] = slices.Clone(vals)
	}
	w.WriteHeader(status)
	if len(body) > 0 {
		_, _ = w.Write(body)
	}
}

// HashRequest computes a deterministic lowercase hex SHA-256 digest over HTTP
// method, canonical path, and canonical request body. Valid single JSON
// documents are canonicalized with sorted keys and stripped whitespace so
// semantically identical JSON payloads produce the same hash.
func HashRequest(method, path string, body []byte) string {
	canonBody := canonicalizeBody(body)
	h := sha256.New()
	_, _ = h.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(path))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(canonBody)
	return hex.EncodeToString(h.Sum(nil))
}

func canonicalizeBody(body []byte) []byte {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return body
	}
	// Ensure there are no trailing non-whitespace tokens after the JSON value.
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return body
	}
	canon, err := json.Marshal(parsed)
	if err != nil {
		return body
	}
	return canon
}

func canonicalRequestPath(u *url.URL) string {
	if u == nil {
		return ""
	}
	if u.RawQuery == "" {
		return u.Path
	}
	return u.Path + "?" + u.Query().Encode()
}

func validateIdempotencyKey(raw string) (string, bool) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > MaxIdempotencyKeyLength {
		return "", false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c < 0x21 || c > 0x7e {
			return "", false
		}
	}
	return key, true
}

func readAndRestoreBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	if r.ContentLength > maxBytes {
		return nil, &http.MaxBytesError{Limit: maxBytes}
	}

	origBody := r.Body
	limited := http.MaxBytesReader(w, origBody, maxBytes)
	body, err := io.ReadAll(limited)
	_ = origBody.Close()
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	return body, nil
}

var uncachedResponseHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
	"X-Request-Id":        true,
}

func filterCacheableHeaders(src http.Header) map[string][]string {
	out := make(map[string][]string, len(src))
	for k, vals := range src {
		ck := http.CanonicalHeaderKey(k)
		if uncachedResponseHeaders[ck] {
			continue
		}
		out[ck] = slices.Clone(vals)
	}
	return out
}

type bufferedResponseWriter struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
	traceID     string
}

func newBufferedResponseWriter(traceID string) *bufferedResponseWriter {
	return &bufferedResponseWriter{
		header:  make(http.Header),
		traceID: traceID,
	}
}

func (b *bufferedResponseWriter) TraceID() string {
	return b.traceID
}

func (b *bufferedResponseWriter) Header() http.Header {
	return b.header
}

func (b *bufferedResponseWriter) WriteHeader(code int) {
	if b.wroteHeader {
		return
	}
	b.wroteHeader = true
	b.status = code
}

func (b *bufferedResponseWriter) Write(p []byte) (int, error) {
	if !b.wroteHeader {
		b.WriteHeader(http.StatusOK)
	}
	return b.body.Write(p)
}

func (b *bufferedResponseWriter) statusCode() int {
	if !b.wroteHeader {
		return http.StatusOK
	}
	return b.status
}
