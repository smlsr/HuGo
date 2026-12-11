package httpx

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// HeaderRequestID carries the per-request correlation identifier.
	HeaderRequestID = "X-Request-Id"

	// HeaderTraceparent carries W3C Trace Context propagation metadata.
	HeaderTraceparent = "Traceparent"

	// HeaderRetryAfter carries integer seconds until a rate-limited caller may retry.
	HeaderRetryAfter = "Retry-After"

	// HeaderRateLimitRemaining carries the remaining token count for the current window.
	HeaderRateLimitRemaining = "X-RateLimit-Remaining"

	// DefaultMaxBodyBytes is the default HTTP request body limit (16 MiB).
	DefaultMaxBodyBytes int64 = 16 << 20

	// MaxRequestIDLength caps accepted inbound X-Request-Id header values.
	MaxRequestIDLength = 128

	defaultMaxRateLimitBuckets = 10000
)

type (
	requestIDContextKey struct{}
	traceIDContextKey   struct{}
)

// WithRequestID returns a derived context carrying id as the request ID.
func WithRequestID(ctx context.Context, id string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestIDContextKey{}, strings.TrimSpace(id))
}

// RequestIDFromContext extracts the request ID from ctx, or "" if absent.
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(requestIDContextKey{}).(string)
	return id
}

// WithTraceID returns a derived context carrying traceID.
func WithTraceID(ctx context.Context, traceID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, traceIDContextKey{}, strings.TrimSpace(traceID))
}

// TraceIDFromContext extracts the trace ID from ctx, falling back to the
// request ID when no explicit trace ID is present.
func TraceIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id, ok := ctx.Value(traceIDContextKey{}).(string); ok && id != "" {
		return id
	}
	return RequestIDFromContext(ctx)
}

// RequestID propagates a valid incoming X-Request-Id header or generates a new
// random 128-bit hex identifier, stores both request ID and trace ID (from W3C
// traceparent if valid, else request ID) in the request context, and sets
// X-Request-Id on the response.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := sanitizeRequestID(r.Header.Get(HeaderRequestID))
		if reqID == "" {
			reqID = generateRequestID()
		}

		traceID := parseTraceparentTraceID(r.Header.Get(HeaderTraceparent))
		if traceID == "" {
			traceID = reqID
		}

		ctx := WithRequestID(r.Context(), reqID)
		ctx = WithTraceID(ctx, traceID)

		w.Header().Set(HeaderRequestID, reqID)
		tw := &traceResponseWriter{
			ResponseWriter: w,
			traceID:        traceID,
		}
		next.ServeHTTP(tw, r.WithContext(ctx))
	})
}

type unwrapFlusherCheck interface {
	canFlush() bool
}

// supportsFlush walks Unwrap() chains to report whether rw (or an underlying
// ResponseWriter) supports flushing via FlushError or http.Flusher. Wrappers in
// this package implement unwrapFlusherCheck so nested httpx middlewares inspect
// the real underlying writer rather than short-circuiting on each other.
func supportsFlush(rw http.ResponseWriter) bool {
	for cur := rw; cur != nil; {
		if c, ok := cur.(unwrapFlusherCheck); ok {
			return c.canFlush()
		}
		if _, ok := cur.(interface{ FlushError() error }); ok {
			return true
		}
		if _, ok := cur.(http.Flusher); ok {
			return true
		}
		if u, ok := cur.(interface{ Unwrap() http.ResponseWriter }); ok {
			next := u.Unwrap()
			if next == cur {
				break
			}
			cur = next
			continue
		}
		break
	}
	return false
}

type traceResponseWriter struct {
	http.ResponseWriter
	traceID string
}

func (w *traceResponseWriter) TraceID() string {
	return w.traceID
}

func (w *traceResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *traceResponseWriter) canFlush() bool {
	return supportsFlush(w.ResponseWriter)
}

func (w *traceResponseWriter) FlushError() error {
	if !supportsFlush(w.ResponseWriter) {
		return http.ErrNotSupported
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *traceResponseWriter) Flush() {
	_ = w.FlushError()
}

func (w *traceResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

func sanitizeRequestID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > MaxRequestIDLength {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		isAllowedPunct := c == '-' || c == '_' || c == '.' || c == ':'
		if !isAlphaNum && !isAllowedPunct {
			return ""
		}
	}
	return s
}

func generateRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UTC().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// parseTraceparentTraceID extracts the 32-char lowercase hex trace-id from a
// W3C traceparent header ("00-<32hex>-<16hex>-<2hex>"), rejecting all-zero IDs.
func parseTraceparentTraceID(raw string) string {
	parts := strings.Split(strings.TrimSpace(raw), "-")
	if len(parts) < 4 {
		return ""
	}
	tid := strings.ToLower(parts[1])
	if len(tid) != 32 {
		return ""
	}
	allZero := true
	for i := 0; i < len(tid); i++ {
		c := tid[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return ""
		}
		if c != '0' {
			allZero = false
		}
	}
	if allZero {
		return ""
	}
	return tid
}

// Recover catches panics from downstream handlers and responds with a 500
// application/problem+json body if headers have not yet been written. Panics
// carrying http.ErrAbortHandler are re-panicked per net/http conventions.
func Recover(next http.Handler) http.Handler {
	return RecoverWithLogger(nil)(next)
}

// RecoverWithLogger behaves like Recover and logs recovered panics to logger
// (defaulting to slog.Default() when nil) with required build metadata fields
// and without logging secrets or request payloads.
func RecoverWithLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tw := &statusTrackingWriter{ResponseWriter: w}
			defer func() {
				rec := recover()
				if rec == nil {
					return
				}
				if rec == http.ErrAbortHandler {
					panic(http.ErrAbortHandler)
				}

				log := logger
				if log == nil {
					log = slog.Default()
				}
				log.ErrorContext(
					r.Context(),
					"http handler panic recovered",
					"version", buildinfo.FullVersion(),
					"commit", buildinfo.ShortHash(),
					"trace_id", TraceIDFromContext(r.Context()),
					"method", r.Method,
					"path", r.URL.Path,
				)

				if !tw.wroteHeader {
					ErrorContext(w, r.Context(), http.StatusInternalServerError, CodeInternal, nil)
				}
			}()

			next.ServeHTTP(tw, r)
		})
	}
}

type statusTrackingWriter struct {
	http.ResponseWriter
	wroteHeader bool
	status      int
}

func (w *statusTrackingWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusTrackingWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.wroteHeader = true
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusTrackingWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *statusTrackingWriter) canFlush() bool {
	return supportsFlush(w.ResponseWriter)
}

func (w *statusTrackingWriter) FlushError() error {
	if !supportsFlush(w.ResponseWriter) {
		return http.ErrNotSupported
	}
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) && !w.wroteHeader {
		w.wroteHeader = true
		w.status = http.StatusOK
	}
	return err
}

func (w *statusTrackingWriter) Flush() {
	_ = w.FlushError()
}

func (w *statusTrackingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil || conn != nil {
		w.wroteHeader = true
	}
	return conn, rw, err
}

// VersionHeaders stamps X-Hugo-Version and X-Hugo-Commit via
// buildinfo.WriteHealthHeader on every HTTP response before headers are sent.
func VersionHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buildinfo.WriteHealthHeader(w)
		vw := &versionResponseWriter{ResponseWriter: w}
		next.ServeHTTP(vw, r)
	})
}

type versionResponseWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *versionResponseWriter) ensureHeaders() {
	if !w.wroteHeader {
		buildinfo.WriteHealthHeader(w.ResponseWriter)
	}
}

func (w *versionResponseWriter) WriteHeader(code int) {
	w.ensureHeaders()
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *versionResponseWriter) Write(b []byte) (int, error) {
	w.ensureHeaders()
	w.wroteHeader = true
	return w.ResponseWriter.Write(b)
}

func (w *versionResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *versionResponseWriter) canFlush() bool {
	return supportsFlush(w.ResponseWriter)
}

func (w *versionResponseWriter) FlushError() error {
	if !supportsFlush(w.ResponseWriter) {
		return http.ErrNotSupported
	}
	w.ensureHeaders()
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		w.wroteHeader = true
	}
	return err
}

func (w *versionResponseWriter) Flush() {
	_ = w.FlushError()
}

func (w *versionResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil || conn != nil {
		w.wroteHeader = true
	}
	return conn, rw, err
}

// IsBodyTooLarge reports whether err is or wraps *http.MaxBytesError.
func IsBodyTooLarge(err error) bool {
	if err == nil {
		return false
	}
	var mbe *http.MaxBytesError
	return errors.As(err, &mbe)
}

// BodyLimit enforces a maximum request body size of maxBytes (defaulting to
// DefaultMaxBodyBytes when maxBytes <= 0). Requests declaring Content-Length >
// maxBytes are immediately rejected with 413 application/problem+json; streamed
// bodies are wrapped with http.MaxBytesReader so exceeding maxBytes produces a
// *http.MaxBytesError mapped to 413 application/problem+json.
func BodyLimit(maxBytes int64) func(http.Handler) http.Handler {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBodyBytes
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > maxBytes {
				ErrorContext(
					w,
					r.Context(),
					http.StatusRequestEntityTooLarge,
					CodePayloadTooLarge,
					&http.MaxBytesError{Limit: maxBytes},
				)
				return
			}

			var reader *maxBytesTrackingReader
			if r.Body != nil {
				reader = &maxBytesTrackingReader{
					ReadCloser: http.MaxBytesReader(w, r.Body, maxBytes),
					limit:      maxBytes,
				}
				r.Body = reader
			}

			tw := &statusTrackingWriter{ResponseWriter: w}
			next.ServeHTTP(tw, r)

			if reader != nil && reader.exceeded && !tw.wroteHeader {
				ErrorContext(
					w,
					r.Context(),
					http.StatusRequestEntityTooLarge,
					CodePayloadTooLarge,
					&http.MaxBytesError{Limit: maxBytes},
				)
			}
		})
	}
}

type maxBytesTrackingReader struct {
	io.ReadCloser
	limit    int64
	exceeded bool
}

func (r *maxBytesTrackingReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if IsBodyTooLarge(err) {
		r.exceeded = true
	}
	return n, err
}

// RateLimitConfig configures token-bucket rate limiting per tenant or client IP.
type RateLimitConfig struct {
	// Rate is the token refill rate in requests per second. If <= 0, Rate is
	// computed from Requests / Window.Seconds().
	Rate float64

	// Burst is the maximum bucket capacity. When <= 0, defaults to Requests
	// (if Requests > 0) or max(1, ceil(Rate)).
	Burst int

	// Requests and Window provide an ergonomic alternative to Rate, e.g.
	// Requests: 60, Window: time.Minute.
	Requests int
	Window   time.Duration

	// Clock supplies time for deterministic token refill. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// KeyFunc derives the rate-limit bucket key for each request. Defaults to
	// DefaultRateLimitKey (tenant account ID when present, else client IP).
	KeyFunc func(*http.Request) string

	// MaxBuckets caps tracked buckets to bound memory under key/IP churn.
	// Defaults to 10000 when <= 0.
	MaxBuckets int
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

// RateLimiter enforces per-key token-bucket rate limiting using an injectable
// ports.Clock.
type RateLimiter struct {
	mu         sync.Mutex
	rate       float64
	burst      int
	clock      ports.Clock
	keyFunc    func(*http.Request) string
	maxBuckets int
	buckets    map[string]*tokenBucket
}

// NewRateLimiter constructs a RateLimiter from cfg.
func NewRateLimiter(cfg RateLimitConfig) *RateLimiter {
	rate := cfg.Rate
	burst := cfg.Burst

	if rate <= 0 && cfg.Requests > 0 && cfg.Window > 0 {
		rate = float64(cfg.Requests) / cfg.Window.Seconds()
		if burst <= 0 {
			burst = cfg.Requests
		}
	}
	if rate <= 0 {
		rate = 1.0
	}
	if burst <= 0 {
		burst = max(1, int(math.Ceil(rate)))
	}

	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	keyFunc := cfg.KeyFunc
	if keyFunc == nil {
		keyFunc = DefaultRateLimitKey
	}
	maxBuckets := cfg.MaxBuckets
	if maxBuckets <= 0 {
		maxBuckets = defaultMaxRateLimitBuckets
	}

	return &RateLimiter{
		rate:       rate,
		burst:      burst,
		clock:      clock,
		keyFunc:    keyFunc,
		maxBuckets: maxBuckets,
		buckets:    make(map[string]*tokenBucket),
	}
}

// Allow consumes one token for key if available. When denied, retryAfter is
// the duration until the next whole token becomes available (at least 1s when
// formatted as HTTP Retry-After seconds).
func (rl *RateLimiter) Allow(key string) (allowed bool, remaining int, retryAfter time.Duration) {
	if key == "" {
		key = "unknown"
	}

	now := rl.clock.Now().UTC()

	rl.mu.Lock()
	defer rl.mu.Unlock()

	b, ok := rl.buckets[key]
	if !ok {
		if len(rl.buckets) >= rl.maxBuckets {
			rl.evictStaleLocked(now)
		}
		b = &tokenBucket{
			tokens: float64(rl.burst),
			last:   now,
		}
		rl.buckets[key] = b
	} else {
		elapsed := now.Sub(b.last).Seconds()
		if elapsed > 0 {
			b.tokens = math.Min(float64(rl.burst), b.tokens+elapsed*rl.rate)
			b.last = now
		}
	}

	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		rem := int(math.Floor(b.tokens))
		if rem < 0 {
			rem = 0
		}
		return true, rem, 0
	}

	deficit := 1.0 - b.tokens
	waitSec := deficit / rl.rate
	waitDur := time.Duration(math.Ceil(waitSec * float64(time.Second)))
	if waitDur < time.Second {
		waitDur = time.Second
	}
	return false, 0, waitDur
}

func (rl *RateLimiter) evictStaleLocked(now time.Time) {
	fullWindow := float64(rl.burst) / rl.rate
	for k, b := range rl.buckets {
		if now.Sub(b.last).Seconds() >= fullWindow {
			delete(rl.buckets, k)
		}
	}
	if len(rl.buckets) < rl.maxBuckets {
		return
	}
	// If still at capacity, evict the oldest bucket so memory stays bounded.
	var oldestKey string
	var oldestTime time.Time
	first := true
	for k, b := range rl.buckets {
		if first || b.last.Before(oldestTime) {
			oldestKey = k
			oldestTime = b.last
			first = false
		}
	}
	if !first {
		delete(rl.buckets, oldestKey)
	}
}

// Middleware returns an http.Handler middleware that enforces rl and sets
// X-RateLimit-Remaining on responses. Rejected requests receive 429
// application/problem+json (code RATE_LIMITED) with an integer Retry-After
// header in seconds.
func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := rl.keyFunc(r)
		allowed, remaining, retryAfter := rl.Allow(key)
		w.Header().Set(HeaderRateLimitRemaining, strconv.Itoa(remaining))
		if !allowed {
			retrySeconds := int(math.Ceil(retryAfter.Seconds()))
			if retrySeconds < 1 {
				retrySeconds = 1
			}
			w.Header().Set(HeaderRetryAfter, strconv.Itoa(retrySeconds))
			ErrorContext(
				w,
				r.Context(),
				http.StatusTooManyRequests,
				CodeRateLimited,
				Problem{
					Status: http.StatusTooManyRequests,
					Code:   CodeRateLimited,
					Detail: "rate limit exceeded; retry after " + strconv.Itoa(retrySeconds) + "s",
				},
			)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RateLimit constructs a token-bucket rate-limiting middleware from cfg.
func RateLimit(cfg RateLimitConfig) func(http.Handler) http.Handler {
	return NewRateLimiter(cfg).Middleware
}

// DefaultRateLimitKey keys rate limits by tenant account ID when attached to
// the request context via ports.WithAccount, otherwise by the caller's IP.
func DefaultRateLimitKey(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	if acct, ok := ports.AccountFromContext(r.Context()); ok {
		return "acct:" + acct
	}
	return "ip:" + ClientIP(r)
}

// ClientIP extracts the client IP host from r.RemoteAddr (stripping any port).
func ClientIP(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	addr := strings.TrimSpace(r.RemoteAddr)
	if addr == "" {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(addr)
	if err == nil && host != "" {
		return host
	}
	return addr
}
