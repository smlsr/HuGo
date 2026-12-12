package token

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// publicIdemAccountScope is the internal synthetic tenant bucket used to
	// store pre-session Login / ChooseAccount idempotency records inside
	// ports.Repo[httpx.IdempotencyRecord] (which requires a tenant context).
	// Entries are always guarded by the full SHA-256 request fingerprint
	// (including the caller's token/chooser ticket), so callers cannot collide
	// with or read another caller's cached response.
	publicIdemAccountScope = "00000000000000000000000000"

	publicIdemPersistTimeout = 5 * time.Second
)

type publicInflightCall struct {
	done   chan struct{}
	record *httpx.IdempotencyRecord
}

var uncachedPublicHeaders = map[string]bool{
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

// resolveIdempotencyKey extracts and validates an optional Idempotency-Key from
// params or the HTTP header. It returns (cleanKey, present, ok). When present
// and invalid, it writes the 400 Problem response and returns ok=false.
func resolveIdempotencyKey(w http.ResponseWriter, r *http.Request, paramsKey *gen.IdempotencyKey) (string, bool, bool) {
	var (
		raw     string
		present bool
	)
	if paramsKey != nil {
		raw = string(*paramsKey)
		present = true
	} else if r != nil {
		vals := r.Header.Values(httpx.HeaderIdempotencyKey)
		if len(vals) > 0 {
			raw = vals[0]
			present = true
		}
	}
	if !present {
		return "", false, true
	}

	clean, valid := validateIdempotencyKeyString(raw)
	if !valid {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
			Pointer: "/header/Idempotency-Key",
		})
		return "", true, false
	}
	return clean, true, true
}

func validateIdempotencyKeyString(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > httpx.MaxIdempotencyKeyLength {
		return "", false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x21 || trimmed[i] > 0x7e {
			return "", false
		}
	}
	return trimmed, true
}

func canonicalAuthPath(u *url.URL) string {
	if u == nil {
		return "/"
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if u.RawQuery == "" {
		return p
	}
	return p + "?" + u.Query().Encode()
}

func buildScopedIdemKey(prefix, scopeA, scopeB, method, path, key string) string {
	sum := sha256.New()
	_, _ = sum.Write([]byte(prefix))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(scopeA))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(scopeB))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(path))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(key))
	return prefix + ":" + hex.EncodeToString(sum.Sum(nil))
}

func computePublicRequestHash(method, path string, body []byte, extraFingerprint string) string {
	baseHash := httpx.HashRequest(method, path, body)
	if extraFingerprint == "" {
		return baseHash
	}
	sum := sha256.New()
	_, _ = sum.Write([]byte(baseHash))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(extraFingerprint))
	return hex.EncodeToString(sum.Sum(nil))
}

func readAndRestoreAuthBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, nil
	}
	if r.ContentLength > maxAuthBodySize {
		return nil, &http.MaxBytesError{Limit: maxAuthBodySize}
	}
	orig := r.Body
	limited := http.MaxBytesReader(w, orig, maxAuthBodySize)
	body, err := io.ReadAll(limited)
	_ = orig.Close()
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	return body, nil
}

// servePrincipalIdempotent executes fn through httpx.IdempotencyMiddleware
// scoped strictly to `(principal.AccountID, principal.Subject, method, path, key)`.
func (h *Handler) servePrincipalIdempotent(
	w http.ResponseWriter,
	r *http.Request,
	principal enforcer.Principal,
	paramsKey *gen.IdempotencyKey,
	fn http.HandlerFunc,
) {
	cleanKey, present, ok := resolveIdempotencyKey(w, r, paramsKey)
	if !ok {
		return
	}
	if !present || h == nil || h.logoutIdem == nil {
		fn(w, r)
		return
	}

	rawHeader := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawHeader == "" && paramsKey != nil {
		rawHeader = string(*paramsKey)
	}

	scopedCtx := r.Context()
	if _, err := ports.RequireAccount(scopedCtx); err != nil {
		scopedCtx = ports.WithAccount(scopedCtx, principal.AccountID)
	}

	scopedKey := buildScopedIdemKey(
		"tokidem",
		principal.AccountID,
		principal.Subject,
		r.Method,
		canonicalAuthPath(r.URL),
		cleanKey,
	)

	scopedReq := r.Clone(scopedCtx)
	scopedReq.Header = r.Header.Clone()
	scopedReq.Header.Set(httpx.HeaderIdempotencyKey, scopedKey)

	h.logoutIdem.Middleware(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		restored := req.Clone(req.Context())
		restored.Header = req.Header.Clone()
		if rawHeader != "" {
			restored.Header.Set(httpx.HeaderIdempotencyKey, rawHeader)
		}
		fn(rw, restored)
	})).ServeHTTP(w, scopedReq)
}

// servePublicIdempotent provides Idempotency-Key deduplication, cached 2xx
// response replay, singleflight coordination, and 409 request-fingerprint
// conflict detection for public auth endpoints (`login`, `chooseAccount`).
func (h *Handler) servePublicIdempotent(
	w http.ResponseWriter,
	r *http.Request,
	opName string,
	paramsKey *gen.IdempotencyKey,
	ttl time.Duration,
	extraFingerprintFn func(rawBody []byte) string,
	fn http.HandlerFunc,
) {
	cleanKey, present, ok := resolveIdempotencyKey(w, r, paramsKey)
	if !ok {
		return
	}
	if !present || h == nil || h.idemRepo == nil {
		fn(w, r)
		return
	}

	rawBody, err := readAndRestoreAuthBody(w, r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	extra := ""
	if extraFingerprintFn != nil {
		extra = extraFingerprintFn(rawBody)
	}

	reqPath := canonicalAuthPath(r.URL)
	reqHash := computePublicRequestHash(r.Method, reqPath, rawBody, extra)
	scopedKey := buildScopedIdemKey("pubidem", opName, "", r.Method, reqPath, cleanKey)

	for {
		h.pubIdemMu.Lock()
		if active, exists := h.pubInflight[scopedKey]; exists {
			h.pubIdemMu.Unlock()
			select {
			case <-active.done:
			case <-r.Context().Done():
				httpx.FromError(w, r, r.Context().Err())
				return
			}
			if active.record != nil {
				writePublicMatchedOrConflict(w, r, *active.record, r.Method, reqPath, reqHash)
				return
			}
			if ctxErr := r.Context().Err(); ctxErr != nil {
				httpx.FromError(w, r, ctxErr)
				return
			}
			continue
		}

		call := &publicInflightCall{done: make(chan struct{})}
		h.pubInflight[scopedKey] = call
		h.pubIdemMu.Unlock()

		h.executePublicIdempotentLeader(w, r, scopedKey, reqPath, reqHash, ttl, call, fn)
		return
	}
}

func (h *Handler) executePublicIdempotentLeader(
	w http.ResponseWriter,
	r *http.Request,
	scopedKey, reqPath, reqHash string,
	ttl time.Duration,
	call *publicInflightCall,
	fn http.HandlerFunc,
) {
	defer func() {
		h.pubIdemMu.Lock()
		delete(h.pubInflight, scopedKey)
		h.pubIdemMu.Unlock()
		close(call.done)
	}()

	ctx := r.Context()
	repoCtx := ports.WithAccount(ctx, publicIdemAccountScope)
	now := h.clock.Now().UTC()

	existing, err := h.idemRepo.Get(repoCtx, scopedKey)
	if err == nil {
		if existing.AccountID == publicIdemAccountScope && !isPublicIdemExpired(existing, now, ttl) {
			recCopy := httpx.CloneIdempotencyRecord(existing)
			call.record = &recCopy
			writePublicMatchedOrConflict(w, r, recCopy, r.Method, reqPath, reqHash)
			return
		}
	} else if !errors.Is(err, ports.ErrNotFound) {
		httpx.FromError(w, r, err)
		return
	}

	bw := newBufferedAuthResponseWriter(httpx.TraceIDFromContext(ctx))
	fn(bw, r)

	status := bw.statusCode()
	respHeaders := filterPublicCacheableHeaders(bw.header)
	respBody := slices.Clone(bw.body.Bytes())

	// Only cache successful 2xx auth outcomes (200 Session / 202 ChooserChallenge)
	// so failed credentials or transient errors never poison an Idempotency-Key.
	if status >= http.StatusOK && status < http.StatusMultipleChoices {
		completedAt := h.clock.Now().UTC()
		if ttl <= 0 {
			ttl = httpx.DefaultIdempotencyTTL
		}
		rec := httpx.IdempotencyRecord{
			ID:          scopedKey,
			AccountID:   publicIdemAccountScope,
			Key:         scopedKey,
			Method:      r.Method,
			Path:        reqPath,
			RequestHash: reqHash,
			StatusCode:  status,
			Headers:     respHeaders,
			Body:        respBody,
			CreatedAt:   completedAt,
			ExpiresAt:   completedAt.Add(ttl),
		}
		recCopy := httpx.CloneIdempotencyRecord(rec)
		call.record = &recCopy

		putCtx, cancel := context.WithTimeout(
			ports.WithAccount(context.WithoutCancel(ctx), publicIdemAccountScope),
			publicIdemPersistTimeout,
		)
		defer cancel()
		_ = h.idemRepo.Put(putCtx, httpx.CloneIdempotencyRecord(rec))
	}

	writeBufferedAuthResponse(w, status, bw.header, respBody)
}

func isPublicIdemExpired(rec httpx.IdempotencyRecord, now time.Time, fallbackTTL time.Duration) bool {
	if !rec.ExpiresAt.IsZero() {
		return !now.Before(rec.ExpiresAt)
	}
	if !rec.CreatedAt.IsZero() && fallbackTTL > 0 {
		return !now.Before(rec.CreatedAt.Add(fallbackTTL))
	}
	return false
}

func writePublicMatchedOrConflict(
	w http.ResponseWriter,
	r *http.Request,
	rec httpx.IdempotencyRecord,
	method, reqPath, reqHash string,
) {
	if rec.RequestHash != reqHash || rec.Method != method || rec.Path != reqPath {
		httpx.ErrorContext(
			w,
			r.Context(),
			http.StatusConflict,
			httpx.CodeIdempotencyKeyReuse,
			httpx.Problem{
				Status: http.StatusConflict,
				Code:   httpx.CodeIdempotencyKeyReuse,
				Detail: "Idempotency-Key was previously used with a different request payload",
			},
		)
		return
	}
	dst := w.Header()
	for k, vals := range rec.Headers {
		dst[k] = slices.Clone(vals)
	}
	writeNoStoreHeaders(w)
	status := rec.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if len(rec.Body) > 0 {
		_, _ = w.Write(rec.Body)
	}
}

func filterPublicCacheableHeaders(src http.Header) map[string][]string {
	out := make(map[string][]string, len(src))
	for k, vals := range src {
		ck := http.CanonicalHeaderKey(k)
		if uncachedPublicHeaders[ck] {
			continue
		}
		out[ck] = slices.Clone(vals)
	}
	return out
}

func writeBufferedAuthResponse(w http.ResponseWriter, status int, hdrs http.Header, body []byte) {
	dst := w.Header()
	for k, vals := range hdrs {
		dst[k] = slices.Clone(vals)
	}
	w.WriteHeader(status)
	if len(body) > 0 {
		_, _ = w.Write(body)
	}
}

type bufferedAuthResponseWriter struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
	traceID     string
}

func newBufferedAuthResponseWriter(traceID string) *bufferedAuthResponseWriter {
	return &bufferedAuthResponseWriter{
		header:  make(http.Header),
		traceID: traceID,
	}
}

func (b *bufferedAuthResponseWriter) TraceID() string {
	return b.traceID
}

func (b *bufferedAuthResponseWriter) Header() http.Header {
	return b.header
}

func (b *bufferedAuthResponseWriter) WriteHeader(code int) {
	if b.wroteHeader {
		return
	}
	b.wroteHeader = true
	b.status = code
}

func (b *bufferedAuthResponseWriter) Write(p []byte) (int, error) {
	if !b.wroteHeader {
		b.WriteHeader(http.StatusOK)
	}
	return b.body.Write(p)
}

func (b *bufferedAuthResponseWriter) statusCode() int {
	if !b.wroteHeader {
		return http.StatusOK
	}
	return b.status
}
