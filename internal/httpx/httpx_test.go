package httpx_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) httpx.Problem {
	t.Helper()
	if got := rec.Header().Get("Content-Type"); got != httpx.ContentTypeProblemJSON {
		t.Fatalf("Content-Type = %q, want %q", got, httpx.ContentTypeProblemJSON)
	}
	if got := rec.Header().Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Fatalf("%s = %q, want %q", buildinfo.HeaderVersion, got, buildinfo.FullVersion())
	}
	if got := rec.Header().Get(buildinfo.HeaderCommit); got != buildinfo.ShortHash() {
		t.Fatalf("%s = %q, want %q", buildinfo.HeaderCommit, got, buildinfo.ShortHash())
	}
	var p httpx.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("failed to decode Problem JSON (%q): %v", rec.Body.String(), err)
	}
	if p.Type == "" || p.Title == "" || p.Status == 0 || p.Code == "" {
		t.Fatalf("Problem missing required OpenAPI fields: %+v", p)
	}
	if p.Status != rec.Code {
		t.Fatalf("Problem.Status = %d, HTTP status = %d", p.Status, rec.Code)
	}
	return p
}

func newIdempotencyRepo() *fakes.MemoryRepo[httpx.IdempotencyRecord] {
	return fakes.NewMemoryRepo(
		httpx.IdempotencyRecordID,
		fakes.WithClone(httpx.CloneIdempotencyRecord),
	)
}

// --- AC-1: Idempotency replay with same key and body ---

func TestAC1_IdempotencyReplaySameKeyAndBody(t *testing.T) {
	t.Parallel()

	repo := newIdempotencyRepo()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))

	var calls atomic.Int32
	baseHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		w.Header().Set("Location", fmt.Sprintf("/api/v1/bots/bot-%d", n))
		w.Header().Set("X-Bot-Run", fmt.Sprintf("call-%d", n))
		_ = httpx.WriteJSON(w, http.StatusCreated, map[string]any{
			"id":      fmt.Sprintf("bot-%d", n),
			"payload": json.RawMessage(body),
		})
	})

	h := httpx.RequestID(httpx.VersionHeaders(httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  repo,
		Clock: clock,
	})(baseHandler)))

	// First POST.
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas","role":"ops"}`))
	req1 = req1.WithContext(ports.WithAccount(req1.Context(), "acme"))
	req1.Header.Set(httpx.HeaderIdempotencyKey, "idem-ac1-key")
	req1.Header.Set(httpx.HeaderRequestID, "req-first")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusCreated {
		t.Fatalf("first POST status = %d, want %d; body=%s", rec1.Code, http.StatusCreated, rec1.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls after first POST = %d, want 1", calls.Load())
	}

	// Second POST within 24h with semantically identical JSON body (different key order/whitespace).
	clock.Advance(23*time.Hour + 59*time.Minute)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{ "role" : "ops", "name" : "atlas" }`))
	req2 = req2.WithContext(ports.WithAccount(req2.Context(), "acme"))
	req2.Header.Set(httpx.HeaderIdempotencyKey, "idem-ac1-key")
	req2.Header.Set(httpx.HeaderRequestID, "req-second")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)

	if calls.Load() != 1 {
		t.Fatalf("handler calls after replay = %d, want 1", calls.Load())
	}
	if rec2.Code != rec1.Code {
		t.Fatalf("replay status = %d, want %d", rec2.Code, rec1.Code)
	}
	if rec2.Body.String() != rec1.Body.String() {
		t.Fatalf("replay body = %q, want %q", rec2.Body.String(), rec1.Body.String())
	}
	if rec2.Header().Get("Location") != rec1.Header().Get("Location") {
		t.Fatalf("replay Location = %q, want %q", rec2.Header().Get("Location"), rec1.Header().Get("Location"))
	}
	if rec2.Header().Get("X-Bot-Run") != rec1.Header().Get("X-Bot-Run") {
		t.Fatalf("replay X-Bot-Run = %q, want %q", rec2.Header().Get("X-Bot-Run"), rec1.Header().Get("X-Bot-Run"))
	}
	if rec2.Header().Get("Content-Type") != rec1.Header().Get("Content-Type") {
		t.Fatalf("replay Content-Type = %q, want %q", rec2.Header().Get("Content-Type"), rec1.Header().Get("Content-Type"))
	}
	if rec2.Header().Get(httpx.HeaderRequestID) != "req-second" {
		t.Fatalf("replay X-Request-Id = %q, want %q", rec2.Header().Get(httpx.HeaderRequestID), "req-second")
	}
	if rec2.Header().Get(buildinfo.HeaderVersion) != buildinfo.FullVersion() {
		t.Fatalf("replay %s = %q, want %q", buildinfo.HeaderVersion, rec2.Header().Get(buildinfo.HeaderVersion), buildinfo.FullVersion())
	}
}

// --- AC-2: Idempotency conflict on same key with different body ---

func TestAC2_IdempotencyConflictDifferentBody(t *testing.T) {
	t.Parallel()

	repo := newIdempotencyRepo()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))

	var calls atomic.Int32
	baseHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = httpx.WriteJSON(w, http.StatusCreated, map[string]string{"status": "created"})
	})

	h := httpx.RequestID(httpx.VersionHeaders(httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  repo,
		Clock: clock,
	})(baseHandler)))

	// First request succeeds.
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`))
	req1 = req1.WithContext(ports.WithAccount(req1.Context(), "acme"))
	req1.Header.Set(httpx.HeaderIdempotencyKey, "idem-ac2-key")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("first POST status = %d, want 201", rec1.Code)
	}

	// Second request: same key, different body -> 409 idempotency_key_reuse.
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"hermes"}`))
	req2 = req2.WithContext(ports.WithAccount(req2.Context(), "acme"))
	req2.Header.Set(httpx.HeaderIdempotencyKey, "idem-ac2-key")
	req2.Header.Set(httpx.HeaderRequestID, "req-conflict-body")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusConflict {
		t.Fatalf("different body status = %d, want 409", rec2.Code)
	}
	p := decodeProblem(t, rec2)
	if p.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("problem code = %q, want %q", p.Code, httpx.CodeIdempotencyKeyReuse)
	}
	if p.TraceID != "req-conflict-body" {
		t.Fatalf("problem trace_id = %q, want %q", p.TraceID, "req-conflict-body")
	}

	// Third request: same key & body, different path -> 409 idempotency_key_reuse.
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/channels", strings.NewReader(`{"name":"atlas"}`))
	req3 = req3.WithContext(ports.WithAccount(req3.Context(), "acme"))
	req3.Header.Set(httpx.HeaderIdempotencyKey, "idem-ac2-key")
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusConflict {
		t.Fatalf("different path status = %d, want 409", rec3.Code)
	}
	p3 := decodeProblem(t, rec3)
	if p3.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("different path problem code = %q, want %q", p3.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// Fourth request: same key & body & path, different method -> 409 idempotency_key_reuse.
	req4 := httptest.NewRequest(http.MethodPut, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`))
	req4 = req4.WithContext(ports.WithAccount(req4.Context(), "acme"))
	req4.Header.Set(httpx.HeaderIdempotencyKey, "idem-ac2-key")
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusConflict {
		t.Fatalf("different method status = %d, want 409", rec4.Code)
	}
	p4 := decodeProblem(t, rec4)
	if p4.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("different method problem code = %q, want %q", p4.Code, httpx.CodeIdempotencyKeyReuse)
	}

	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
}

// --- AC-3: End-to-end HTTP conventions middleware composition ---

func TestAC3_HTTPConventionsEndToEnd(t *testing.T) {
	t.Parallel()

	clock := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	idemRepo := newIdempotencyRepo()

	type bot struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	botRepo := fakes.NewMemoryRepo(func(b bot) string { return b.ID })
	acctCtx := ports.WithAccount(context.Background(), "acme")
	for i := 1; i <= 5; i++ {
		if err := botRepo.Put(acctCtx, bot{ID: fmt.Sprintf("bot-%02d", i), Name: fmt.Sprintf("Bot %d", i)}); err != nil {
			t.Fatalf("seed bot: %v", err)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/bots", func(w http.ResponseWriter, r *http.Request) {
		params, err := httpx.ParsePageParams(r)
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		page, err := botRepo.List(r.Context(), params.ListOpts(nil))
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		httpx.WriteNextLink(w, r, page.NextCursor)
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"items":       page.Items,
			"next_cursor": page.NextCursor,
		})
	})
	mux.HandleFunc("GET /api/v1/panic", func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	})

	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	stack := httpx.RequestID(
		httpx.VersionHeaders(
			httpx.RecoverWithLogger(discardLogger)(
				httpx.BodyLimit(1024)(
					httpx.RateLimit(httpx.RateLimitConfig{
						Requests: 5,
						Window:   time.Minute,
						Clock:    clock,
					})(
						httpx.Idempotency(httpx.IdempotencyConfig{
							Repo:  idemRepo,
							Clock: clock,
						})(mux),
					),
				),
			),
		),
	)

	// 1. Paginated list returns Link header and version/request-id headers.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots?limit=2", nil)
	req = req.WithContext(ports.WithAccount(req.Context(), "acme"))
	rec := httptest.NewRecorder()
	stack.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/bots status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get(httpx.HeaderRequestID) == "" {
		t.Fatalf("expected generated X-Request-Id header")
	}
	if rec.Header().Get(buildinfo.HeaderVersion) != buildinfo.FullVersion() {
		t.Fatalf("missing version header")
	}
	link := rec.Header().Get(httpx.HeaderLink)
	if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "cursor=") {
		t.Fatalf("unexpected Link header: %q", link)
	}

	// 2. Panic recovers to 500 problem+json with trace_id and version headers.
	panicReq := httptest.NewRequest(http.MethodGet, "/api/v1/panic", nil)
	panicReq = panicReq.WithContext(ports.WithAccount(panicReq.Context(), "acme"))
	panicReq.Header.Set(httpx.HeaderRequestID, "req-ac3-panic")
	panicRec := httptest.NewRecorder()
	stack.ServeHTTP(panicRec, panicReq)
	if panicRec.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", panicRec.Code)
	}
	pp := decodeProblem(t, panicRec)
	if pp.Code != httpx.CodeInternal || pp.TraceID != "req-ac3-panic" {
		t.Fatalf("unexpected panic problem: %+v", pp)
	}
	if strings.Contains(pp.Detail, "boom") {
		t.Fatalf("panic detail leaked internal panic string: %q", pp.Detail)
	}
}

// --- problem.go tests ---

func TestProblem_PortsErrorMappingAndNo5xxLeak(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		err            error
		wantStatus     int
		wantCode       string
		wantPointer    string
		forbidInDetail string
	}{
		{
			name:       "not found",
			err:        fmt.Errorf("bot lookup: %w", ports.ErrNotFound),
			wantStatus: http.StatusNotFound,
			wantCode:   httpx.CodeNotFound,
		},
		{
			name:       "conflict",
			err:        fmt.Errorf("version mismatch: %w", ports.ErrConflict),
			wantStatus: http.StatusConflict,
			wantCode:   httpx.CodeConflict,
		},
		{
			name:       "invalid input",
			err:        fmt.Errorf("bad slug: %w", ports.ErrInvalidInput),
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   httpx.CodeValidationFailed,
		},
		{
			name:       "invalid secret ref wraps invalid input",
			err:        ports.ErrInvalidSecretRef,
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   httpx.CodeValidationFailed,
		},
		{
			name:       "digest mismatch wraps invalid input",
			err:        ports.ErrDigestMismatch,
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   httpx.CodeValidationFailed,
		},
		{
			name:        "field error with pointer",
			err:         &httpx.FieldError{Field: "/name", Message: "name must not be empty"},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/name",
		},
		{
			name:       "insufficient balance",
			err:        ports.ErrInsufficientBalance,
			wantStatus: http.StatusPaymentRequired,
			wantCode:   httpx.CodeInsufficientCredit,
		},
		{
			name:       "missing account",
			err:        ports.ErrMissingAccount,
			wantStatus: http.StatusUnauthorized,
			wantCode:   httpx.CodeInvalidCredentials,
		},
		{
			name:       "bad signature",
			err:        ports.ErrBadSignature,
			wantStatus: http.StatusUnauthorized,
			wantCode:   httpx.CodeBadSignature,
		},
		{
			name:       "bot offline",
			err:        ports.ErrBotOffline,
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   httpx.CodeBotOffline,
		},
		{
			name:       "upstream unavailable",
			err:        ports.ErrUpstreamUnavailable,
			wantStatus: http.StatusBadGateway,
			wantCode:   httpx.CodeUpstreamUnavailable,
		},
		{
			name:       "mcp session closed",
			err:        ports.ErrMCPSessionClosed,
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   httpx.CodeUnavailable,
		},
		{
			name:       "unknown tool",
			err:        ports.ErrUnknownTool,
			wantStatus: http.StatusNotFound,
			wantCode:   httpx.CodeNotFound,
		},
		{
			name:       "unknown resource",
			err:        ports.ErrUnknownResource,
			wantStatus: http.StatusNotFound,
			wantCode:   httpx.CodeNotFound,
		},
		{
			name:       "unknown command",
			err:        ports.ErrUnknownCommand,
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   httpx.CodeValidationFailed,
		},
		{
			name:       "path escape",
			err:        ports.ErrPathEscape,
			wantStatus: http.StatusBadRequest,
			wantCode:   httpx.CodePathEscape,
		},
		{
			name:       "computer not found",
			err:        ports.ErrComputerNotFound,
			wantStatus: http.StatusNotFound,
			wantCode:   httpx.CodeNotFound,
		},
		{
			name:       "computer not running",
			err:        ports.ErrComputerNotRunning,
			wantStatus: http.StatusConflict,
			wantCode:   httpx.CodeComputerNotRunning,
		},
		{
			name:       "provider unavailable",
			err:        ports.ErrProviderUnavailable,
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   httpx.CodeUpstreamUnavailable,
		},
		{
			name:       "provider rate limited",
			err:        ports.ErrProviderRateLimited,
			wantStatus: http.StatusTooManyRequests,
			wantCode:   httpx.CodeRateLimited,
		},
		{
			name:       "box lease lost",
			err:        ports.ErrBoxLeaseLost,
			wantStatus: http.StatusConflict,
			wantCode:   httpx.CodeLeaseLost,
		},
		{
			name:       "box forbidden",
			err:        ports.ErrBoxForbidden,
			wantStatus: http.StatusForbidden,
			wantCode:   httpx.CodeForbidden,
		},
		{
			name:       "box key changed",
			err:        ports.ErrBoxKeyChanged,
			wantStatus: http.StatusConflict,
			wantCode:   httpx.CodeBoxKeyChanged,
		},
		{
			name:       "box file not found",
			err:        ports.ErrBoxFileNotFound,
			wantStatus: http.StatusNotFound,
			wantCode:   httpx.CodeNotFound,
		},
		{
			name:       "box file too large",
			err:        ports.ErrBoxFileTooLarge,
			wantStatus: http.StatusRequestEntityTooLarge,
			wantCode:   httpx.CodePayloadTooLarge,
		},
		{
			name:       "box dir not empty",
			err:        ports.ErrBoxDirNotEmpty,
			wantStatus: http.StatusConflict,
			wantCode:   httpx.CodeConflict,
		},
		{
			name:       "box is dir",
			err:        ports.ErrBoxIsDir,
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   httpx.CodeValidationFailed,
		},
		{
			name:       "box not dir",
			err:        ports.ErrBoxNotDir,
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   httpx.CodeValidationFailed,
		},
		{
			name:       "approval not found",
			err:        ports.ErrApprovalNotFound,
			wantStatus: http.StatusNotFound,
			wantCode:   httpx.CodeNotFound,
		},
		{
			name:       "approval already answered",
			err:        ports.ErrApprovalAlreadyAnswered,
			wantStatus: http.StatusConflict,
			wantCode:   httpx.CodeApprovalAlreadyAnswered,
		},
		{
			name:       "approval duplicate id",
			err:        ports.ErrApprovalDuplicateID,
			wantStatus: http.StatusConflict,
			wantCode:   httpx.CodeConflict,
		},
		{
			name:       "push token unregistered",
			err:        ports.ErrPushTokenUnregistered,
			wantStatus: http.StatusGone,
			wantCode:   httpx.CodePushTokenUnregistered,
		},
		{
			name:       "engine auth failed",
			err:        engine.ErrAuth,
			wantStatus: http.StatusBadGateway,
			wantCode:   httpx.CodeEngineAuthFailed,
		},
		{
			name:       "engine rate limited sentinel",
			err:        engine.ErrRateLimited,
			wantStatus: http.StatusTooManyRequests,
			wantCode:   httpx.CodeRateLimited,
		},
		{
			name:       "engine structured rate limit error",
			err:        &engine.RateLimitError{RetryAfter: 12 * time.Second, Message: "quota"},
			wantStatus: http.StatusTooManyRequests,
			wantCode:   httpx.CodeRateLimited,
		},
		{
			name:       "engine no tool support",
			err:        engine.ErrNoToolSupport,
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   httpx.CodeNoToolSupport,
		},
		{
			name:       "engine no credit",
			err:        engine.ErrNoCredit,
			wantStatus: http.StatusPaymentRequired,
			wantCode:   httpx.CodeInsufficientCredit,
		},
		{
			name:       "engine disabled",
			err:        engine.ErrDisabled,
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   httpx.CodeEngineDisabled,
		},
		{
			name:       "max bytes error",
			err:        &http.MaxBytesError{Limit: 1024},
			wantStatus: http.StatusRequestEntityTooLarge,
			wantCode:   httpx.CodePayloadTooLarge,
		},
		{
			name:        "invalid cursor",
			err:         httpx.ErrInvalidCursor,
			wantStatus:  http.StatusBadRequest,
			wantCode:    httpx.CodeInvalidCursor,
			wantPointer: "/query/cursor",
		},
		{
			name:        "invalid limit",
			err:         httpx.ErrInvalidLimit,
			wantStatus:  http.StatusBadRequest,
			wantCode:    httpx.CodeInvalidLimit,
			wantPointer: "/query/limit",
		},
		{
			name:       "deadline exceeded",
			err:        context.DeadlineExceeded,
			wantStatus: http.StatusGatewayTimeout,
			wantCode:   httpx.CodeGatewayTimeout,
		},
		{
			name:       "context canceled",
			err:        context.Canceled,
			wantStatus: http.StatusRequestTimeout,
			wantCode:   httpx.CodeRequestCanceled,
		},
		{
			name:           "raw internal db error never leaked",
			err:            errors.New(`pq: relation "secret_keys" failed on host 10.2.3.4 password=supersecret`),
			wantStatus:     http.StatusInternalServerError,
			wantCode:       httpx.CodeInternal,
			forbidInDetail: "supersecret",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
			req = req.WithContext(httpx.WithTraceID(req.Context(), "trace-abc-123"))
			rec := httptest.NewRecorder()
			httpx.FromError(rec, req, tc.err)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			p := decodeProblem(t, rec)
			if p.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q", p.Code, tc.wantCode)
			}
			if p.TraceID != "trace-abc-123" {
				t.Fatalf("trace_id = %q, want %q", p.TraceID, "trace-abc-123")
			}
			if tc.wantPointer != "" && p.Pointer != tc.wantPointer {
				t.Fatalf("pointer = %q, want %q", p.Pointer, tc.wantPointer)
			}
			if tc.forbidInDetail != "" && strings.Contains(rec.Body.String(), tc.forbidInDetail) {
				t.Fatalf("response leaked sensitive string %q: %s", tc.forbidInDetail, rec.Body.String())
			}
		})
	}
}

func TestProblem_DirectErrorSignatureAndNo5xxLeak(t *testing.T) {
	t.Parallel()

	// 4-arg Error(w, status, code, err) must pick up trace_id from RequestID middleware
	// and never leak raw DB error strings on 5xx.
	dbErr := errors.New("dial tcp 10.0.0.9:5432: pg_hba.conf rejects user hugo_admin")
	h := httpx.RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.Error(w, http.StatusInternalServerError, httpx.CodeInternal, dbErr)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	req.Header.Set(httpx.HeaderRequestID, "req-direct-500")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	p := decodeProblem(t, rec)
	if p.TraceID != "req-direct-500" {
		t.Fatalf("trace_id = %q, want %q", p.TraceID, "req-direct-500")
	}
	if strings.Contains(rec.Body.String(), "pg_hba.conf") || strings.Contains(rec.Body.String(), "10.0.0.9") {
		t.Fatalf("5xx response leaked raw internal error: %s", rec.Body.String())
	}

	// Error with status=0 auto-maps ports errors.
	rec2 := httptest.NewRecorder()
	httpx.ErrorWithTrace(rec2, "explicit-trace", 0, "", ports.ErrNotFound)
	p2 := decodeProblem(t, rec2)
	if p2.Status != http.StatusNotFound || p2.Code != httpx.CodeNotFound || p2.TraceID != "explicit-trace" {
		t.Fatalf("unexpected auto-mapped problem: %+v", p2)
	}

	// Error with 400 + *http.MaxBytesError upgrades to 413.
	rec3 := httptest.NewRecorder()
	httpx.Error(rec3, http.StatusBadRequest, httpx.CodeInvalidRequest, &http.MaxBytesError{Limit: 10})
	p3 := decodeProblem(t, rec3)
	if p3.Status != http.StatusRequestEntityTooLarge || p3.Code != httpx.CodePayloadTooLarge {
		t.Fatalf("expected 413 upgrade, got: %+v", p3)
	}
}

// --- middleware.go tests ---

func TestMiddleware_RequestIDAndTraceparent(t *testing.T) {
	t.Parallel()

	var gotReqID, gotTraceID string
	h := httpx.RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReqID = httpx.RequestIDFromContext(r.Context())
		gotTraceID = httpx.TraceIDFromContext(r.Context())
		httpx.Error(w, http.StatusNotFound, httpx.CodeNotFound, nil)
	}))

	// 1. Generates ID when absent.
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/test", nil))
	if gotReqID == "" || len(gotReqID) != 32 {
		t.Fatalf("generated request id = %q, want 32-char hex", gotReqID)
	}
	if rec1.Header().Get(httpx.HeaderRequestID) != gotReqID {
		t.Fatalf("response header = %q, ctx = %q", rec1.Header().Get(httpx.HeaderRequestID), gotReqID)
	}
	p1 := decodeProblem(t, rec1)
	if p1.TraceID != gotReqID {
		t.Fatalf("problem trace_id = %q, want %q", p1.TraceID, gotReqID)
	}

	// 2. Propagates valid incoming X-Request-Id and W3C traceparent.
	req2 := httptest.NewRequest(http.MethodGet, "/test", nil)
	req2.Header.Set(httpx.HeaderRequestID, "client-req_01.abc:9")
	req2.Header.Set(httpx.HeaderTraceparent, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if gotReqID != "client-req_01.abc:9" {
		t.Fatalf("propagated reqID = %q", gotReqID)
	}
	if gotTraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("traceparent traceID = %q", gotTraceID)
	}
	p2 := decodeProblem(t, rec2)
	if p2.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("problem trace_id = %q, want traceparent trace id", p2.TraceID)
	}

	// 3. Rejects invalid incoming X-Request-Id (injection / over-length) and all-zero traceparent.
	req3 := httptest.NewRequest(http.MethodGet, "/test", nil)
	req3.Header.Set(httpx.HeaderRequestID, "bad\r\nid")
	req3.Header.Set(httpx.HeaderTraceparent, "00-00000000000000000000000000000000-00f067aa0ba902b7-01")
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if gotReqID == "bad\r\nid" || len(gotReqID) != 32 {
		t.Fatalf("expected fresh generated ID for invalid header, got %q", gotReqID)
	}
	if gotTraceID != gotReqID {
		t.Fatalf("all-zero traceparent should fall back to request id; got %q vs %q", gotTraceID, gotReqID)
	}
}

func TestMiddleware_Recover(t *testing.T) {
	t.Parallel()

	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	// 1. Recovers ordinary panic into 500 problem+json.
	h := httpx.RequestID(httpx.RecoverWithLogger(discardLogger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("secret database token xyz")
	})))
	req := httptest.NewRequest(http.MethodGet, "/boom", nil)
	req.Header.Set(httpx.HeaderRequestID, "req-recover-1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	p := decodeProblem(t, rec)
	if p.Code != httpx.CodeInternal || p.TraceID != "req-recover-1" {
		t.Fatalf("unexpected problem: %+v", p)
	}
	if strings.Contains(rec.Body.String(), "secret database token") {
		t.Fatalf("panic value leaked into response: %s", rec.Body.String())
	}

	// 2. Does NOT swallow http.ErrAbortHandler.
	abortHandler := httpx.RecoverWithLogger(discardLogger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	var panicked any
	func() {
		defer func() { panicked = recover() }()
		abortHandler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/abort", nil))
	}()
	if panicked != http.ErrAbortHandler {
		t.Fatalf("panicked = %v, want http.ErrAbortHandler", panicked)
	}

	// 3. Does not corrupt already-started response when handler panics after WriteHeader.
	partialHandler := httpx.RecoverWithLogger(discardLogger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("partial"))
		panic("late panic")
	}))
	recPartial := httptest.NewRecorder()
	partialHandler.ServeHTTP(recPartial, httptest.NewRequest(http.MethodGet, "/partial", nil))
	if recPartial.Code != http.StatusAccepted || recPartial.Body.String() != "partial" {
		t.Fatalf("partial response corrupted: code=%d body=%q", recPartial.Code, recPartial.Body.String())
	}
}

func TestMiddleware_VersionHeaders(t *testing.T) {
	t.Parallel()

	// Even if a downstream handler deletes headers before WriteHeader, VersionHeaders restores them.
	h := httpx.VersionHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Del(buildinfo.HeaderVersion)
		w.Header().Del(buildinfo.HeaderCommit)
		w.WriteHeader(http.StatusNoContent)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/bots/1", nil))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Fatalf("%s = %q, want %q", buildinfo.HeaderVersion, got, buildinfo.FullVersion())
	}
	if got := rec.Header().Get(buildinfo.HeaderCommit); got != buildinfo.ShortHash() {
		t.Fatalf("%s = %q, want %q", buildinfo.HeaderCommit, got, buildinfo.ShortHash())
	}
}

func TestMiddleware_BodyLimit(t *testing.T) {
	t.Parallel()

	// 1. Declared Content-Length > max rejects immediately without invoking handler.
	var called atomic.Int32
	h := httpx.RequestID(httpx.BodyLimit(16)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Add(1)
		_, err := io.ReadAll(r.Body)
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusOK)
	})))

	reqBig := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(strings.Repeat("a", 32)))
	recBig := httptest.NewRecorder()
	h.ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("declared oversized status = %d, want 413", recBig.Code)
	}
	p := decodeProblem(t, recBig)
	if p.Code != httpx.CodePayloadTooLarge {
		t.Fatalf("code = %q, want %q", p.Code, httpx.CodePayloadTooLarge)
	}
	if called.Load() != 0 {
		t.Fatalf("handler should not run when Content-Length exceeds limit; calls=%d", called.Load())
	}

	// 2. Unknown ContentLength (-1) exceeding limit maps *http.MaxBytesError to 413.
	reqStream := httptest.NewRequest(http.MethodPost, "/upload", io.NopCloser(strings.NewReader(strings.Repeat("b", 32))))
	reqStream.ContentLength = -1
	recStream := httptest.NewRecorder()
	h.ServeHTTP(recStream, reqStream)
	if recStream.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("streamed oversized status = %d, want 413", recStream.Code)
	}
	p2 := decodeProblem(t, recStream)
	if p2.Code != httpx.CodePayloadTooLarge {
		t.Fatalf("streamed code = %q, want %q", p2.Code, httpx.CodePayloadTooLarge)
	}

	// 3. Handler that returns without writing on MaxBytesError still produces 413.
	silentHandler := httpx.BodyLimit(8)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	reqSilent := httptest.NewRequest(http.MethodPost, "/upload", io.NopCloser(strings.NewReader("0123456789")))
	reqSilent.ContentLength = -1
	recSilent := httptest.NewRecorder()
	silentHandler.ServeHTTP(recSilent, reqSilent)
	if recSilent.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("silent handler oversized status = %d, want 413", recSilent.Code)
	}
	_ = decodeProblem(t, recSilent)

	// 4. Body within limit succeeds.
	reqOK := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader("0123456789abcdef"))
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("exact-limit status = %d, want 200", recOK.Code)
	}
}

func TestMiddleware_RateLimit(t *testing.T) {
	t.Parallel()

	clock := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	h := httpx.RequestID(httpx.RateLimit(httpx.RateLimitConfig{
		Rate:       0.5, // 1 token every 2 seconds
		Burst:      2,
		Clock:      clock,
		MaxBuckets: 3,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	doReq := func(acct, remoteAddr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
		req.RemoteAddr = remoteAddr
		if acct != "" {
			req = req.WithContext(ports.WithAccount(req.Context(), acct))
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// First two requests for acme consume the burst of 2.
	r1 := doReq("acme", "1.2.3.4:1000")
	if r1.Code != http.StatusOK || r1.Header().Get(httpx.HeaderRateLimitRemaining) != "1" {
		t.Fatalf("req1: status=%d remaining=%q", r1.Code, r1.Header().Get(httpx.HeaderRateLimitRemaining))
	}
	r2 := doReq("acme", "1.2.3.4:1001")
	if r2.Code != http.StatusOK || r2.Header().Get(httpx.HeaderRateLimitRemaining) != "0" {
		t.Fatalf("req2: status=%d remaining=%q", r2.Code, r2.Header().Get(httpx.HeaderRateLimitRemaining))
	}

	// Third immediate request for acme -> 429 with integer Retry-After >= 2.
	r3 := doReq("acme", "1.2.3.4:1002")
	if r3.Code != http.StatusTooManyRequests {
		t.Fatalf("req3 status = %d, want 429", r3.Code)
	}
	p := decodeProblem(t, r3)
	if p.Code != httpx.CodeRateLimited {
		t.Fatalf("429 code = %q, want %q", p.Code, httpx.CodeRateLimited)
	}
	retryAfter, err := strconv.Atoi(r3.Header().Get(httpx.HeaderRetryAfter))
	if err != nil || retryAfter < 2 {
		t.Fatalf("Retry-After = %q (err=%v), want integer >= 2", r3.Header().Get(httpx.HeaderRetryAfter), err)
	}
	if r3.Header().Get(httpx.HeaderRateLimitRemaining) != "0" {
		t.Fatalf("429 remaining = %q, want 0", r3.Header().Get(httpx.HeaderRateLimitRemaining))
	}

	// Another tenant (globex) is unaffected by acme's exhaustion.
	rGlobex := doReq("globex", "1.2.3.4:1003")
	if rGlobex.Code != http.StatusOK {
		t.Fatalf("globex status = %d, want 200", rGlobex.Code)
	}

	// Unauthenticated requests fall back to client IP.
	rIP := doReq("", "5.6.7.8:2222")
	if rIP.Code != http.StatusOK {
		t.Fatalf("ip request status = %d, want 200", rIP.Code)
	}

	// Advancing clock by 2s refills 1 token for acme.
	clock.Advance(2 * time.Second)
	r4 := doReq("acme", "1.2.3.4:1004")
	if r4.Code != http.StatusOK {
		t.Fatalf("req4 after refill status = %d, want 200", r4.Code)
	}
}

func TestMiddleware_RateLimitConcurrent(t *testing.T) {
	t.Parallel()

	clock := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	h := httpx.RateLimit(httpx.RateLimitConfig{
		Requests: 10,
		Window:   time.Minute,
		Clock:    clock,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	const total = 30
	var okCount, limitedCount atomic.Int32
	var wg sync.WaitGroup
	wg.Add(total)
	for i := 0; i < total; i++ {
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
			req.RemoteAddr = "203.0.113.10:5000"
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			switch rec.Code {
			case http.StatusOK:
				okCount.Add(1)
			case http.StatusTooManyRequests:
				limitedCount.Add(1)
			default:
				t.Errorf("unexpected status %d", rec.Code)
			}
		}()
	}
	wg.Wait()

	if okCount.Load() != 10 || limitedCount.Load() != 20 {
		t.Fatalf("ok=%d limited=%d, want 10 and 20", okCount.Load(), limitedCount.Load())
	}
}

// --- idempotency.go additional edge-case & concurrency tests ---

func TestIdempotency_TTLExpiryAnd5xxNotCached(t *testing.T) {
	t.Parallel()

	repo := newIdempotencyRepo()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))

	var calls atomic.Int32
	var failNext atomic.Bool
	failNext.Store(true)

	h := httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  repo,
		Clock: clock,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if failNext.Load() {
			httpx.Error(w, http.StatusServiceUnavailable, httpx.CodeBotOffline, nil)
			return
		}
		_ = httpx.WriteJSON(w, http.StatusCreated, map[string]int32{"attempt": n})
	}))

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(body))
		req = req.WithContext(ports.WithAccount(req.Context(), "acme"))
		req.Header.Set(httpx.HeaderIdempotencyKey, "key-retry")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. First attempt returns 503 -> NOT cached.
	r1 := post(`{"name":"atlas"}`)
	if r1.Code != http.StatusServiceUnavailable {
		t.Fatalf("r1 status = %d, want 503", r1.Code)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}

	// 2. Retry succeeds -> cached.
	failNext.Store(false)
	r2 := post(`{"name":"atlas"}`)
	if r2.Code != http.StatusCreated {
		t.Fatalf("r2 status = %d, want 201", r2.Code)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}

	// 3. Replay within 24h returns attempt 2 without executing handler.
	clock.Advance(12 * time.Hour)
	r3 := post(`{"name":"atlas"}`)
	if r3.Code != http.StatusCreated || r3.Body.String() != r2.Body.String() || calls.Load() != 2 {
		t.Fatalf("r3 replay mismatch: code=%d body=%q calls=%d", r3.Code, r3.Body.String(), calls.Load())
	}

	// 4. Advance past 24h TTL -> expired, allows fresh execution (even with new payload).
	clock.Advance(12*time.Hour + time.Second)
	r4 := post(`{"name":"atlas-v2"}`)
	if r4.Code != http.StatusCreated {
		t.Fatalf("r4 after expiry status = %d, want 201; body=%s", r4.Code, r4.Body.String())
	}
	if calls.Load() != 3 {
		t.Fatalf("calls after expiry = %d, want 3", calls.Load())
	}
	if !strings.Contains(r4.Body.String(), `"attempt":3`) {
		t.Fatalf("expected fresh attempt 3 body, got %q", r4.Body.String())
	}
}

func TestIdempotency_TenantIsolationAndValidation(t *testing.T) {
	t.Parallel()

	repo := newIdempotencyRepo()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))

	var calls atomic.Int32
	h := httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  repo,
		Clock: clock,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		acct, _ := ports.AccountFromContext(r.Context())
		n := calls.Add(1)
		_ = httpx.WriteJSON(w, http.StatusCreated, map[string]any{"account": acct, "call": n})
	}))

	// Tenant acme executes with key "shared-key" and body A.
	reqAcme := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"acme-bot"}`))
	reqAcme = reqAcme.WithContext(ports.WithAccount(reqAcme.Context(), "acme"))
	reqAcme.Header.Set(httpx.HeaderIdempotencyKey, "shared-key")
	recAcme := httptest.NewRecorder()
	h.ServeHTTP(recAcme, reqAcme)
	if recAcme.Code != http.StatusCreated {
		t.Fatalf("acme status = %d, want 201", recAcme.Code)
	}

	// Tenant globex executes with the SAME key "shared-key" and DIFFERENT body B -> succeeds independently!
	reqGlobex := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"globex-bot"}`))
	reqGlobex = reqGlobex.WithContext(ports.WithAccount(reqGlobex.Context(), "globex"))
	reqGlobex.Header.Set(httpx.HeaderIdempotencyKey, "shared-key")
	recGlobex := httptest.NewRecorder()
	h.ServeHTTP(recGlobex, reqGlobex)
	if recGlobex.Code != http.StatusCreated {
		t.Fatalf("globex status = %d, want 201; body=%s", recGlobex.Code, recGlobex.Body.String())
	}
	if !strings.Contains(recGlobex.Body.String(), `"account":"globex"`) {
		t.Fatalf("globex got wrong body: %s", recGlobex.Body.String())
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2 (one per tenant)", calls.Load())
	}

	// Missing account in context fails closed with 401 without calling handler.
	reqNoAcct := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"anon"}`))
	reqNoAcct.Header.Set(httpx.HeaderIdempotencyKey, "shared-key")
	recNoAcct := httptest.NewRecorder()
	h.ServeHTTP(recNoAcct, reqNoAcct)
	if recNoAcct.Code != http.StatusUnauthorized {
		t.Fatalf("no-account status = %d, want 401", recNoAcct.Code)
	}
	_ = decodeProblem(t, recNoAcct)

	// Oversized Idempotency-Key (> 128 chars) returns 400.
	reqLongKey := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{}`))
	reqLongKey = reqLongKey.WithContext(ports.WithAccount(reqLongKey.Context(), "acme"))
	reqLongKey.Header.Set(httpx.HeaderIdempotencyKey, strings.Repeat("k", httpx.MaxIdempotencyKeyLength+1))
	recLongKey := httptest.NewRecorder()
	h.ServeHTTP(recLongKey, reqLongKey)
	if recLongKey.Code != http.StatusBadRequest {
		t.Fatalf("long key status = %d, want 400", recLongKey.Code)
	}
	_ = decodeProblem(t, recLongKey)

	if calls.Load() != 2 {
		t.Fatalf("invalid requests should not invoke handler; calls=%d", calls.Load())
	}
}

func TestIdempotency_ConcurrentInFlightDedupAndConflict(t *testing.T) {
	t.Parallel()

	repo := newIdempotencyRepo()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))

	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	h := httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  repo,
		Clock: clock,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			close(entered)
			<-release
		}
		w.Header().Set("X-Created-Seq", strconv.Itoa(int(n)))
		_ = httpx.WriteJSON(w, http.StatusCreated, map[string]int32{"seq": n})
	}))

	// Launch leader request and wait until it is inside the handler.
	var wg sync.WaitGroup
	const identicalFollowers = 12
	results := make([]*httptest.ResponseRecorder, identicalFollowers+2)

	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`))
		req = req.WithContext(ports.WithAccount(req.Context(), "acme"))
		req.Header.Set(httpx.HeaderIdempotencyKey, "race-key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		results[0] = rec
	}()

	<-entered

	// Launch identical racing followers and one conflicting follower while leader is in flight.
	for i := 1; i <= identicalFollowers; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`))
			req = req.WithContext(ports.WithAccount(req.Context(), "acme"))
			req.Header.Set(httpx.HeaderIdempotencyKey, "race-key")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			results[idx] = rec
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"different"}`))
		req = req.WithContext(ports.WithAccount(req.Context(), "acme"))
		req.Header.Set(httpx.HeaderIdempotencyKey, "race-key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		results[identicalFollowers+1] = rec
	}()

	// Let followers queue on the inflight call before releasing the leader.
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("handler ran %d times under concurrent load, want strictly 1", calls.Load())
	}

	leader := results[0]
	if leader.Code != http.StatusCreated {
		t.Fatalf("leader status = %d, want 201", leader.Code)
	}
	for i := 1; i <= identicalFollowers; i++ {
		if results[i].Code != http.StatusCreated {
			t.Fatalf("follower %d status = %d, want 201", i, results[i].Code)
		}
		if results[i].Body.String() != leader.Body.String() {
			t.Fatalf("follower %d body = %q, want %q", i, results[i].Body.String(), leader.Body.String())
		}
		if results[i].Header().Get("X-Created-Seq") != "1" {
			t.Fatalf("follower %d X-Created-Seq = %q, want 1", i, results[i].Header().Get("X-Created-Seq"))
		}
	}

	conflictRec := results[identicalFollowers+1]
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("conflicting follower status = %d, want 409", conflictRec.Code)
	}
	cp := decodeProblem(t, conflictRec)
	if cp.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("conflicting follower code = %q, want %q", cp.Code, httpx.CodeIdempotencyKeyReuse)
	}
}

func TestIdempotency_ConcurrentInFlight5xxRetry(t *testing.T) {
	t.Parallel()

	repo := newIdempotencyRepo()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))

	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	h := httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  repo,
		Clock: clock,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			close(entered)
			<-release
			httpx.Error(w, http.StatusInternalServerError, httpx.CodeInternal, nil)
			return
		}
		_ = httpx.WriteJSON(w, http.StatusCreated, map[string]int32{"seq": n})
	}))

	var wg sync.WaitGroup
	var leaderRec, followerRec *httptest.ResponseRecorder

	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`))
		req = req.WithContext(ports.WithAccount(req.Context(), "acme"))
		req.Header.Set(httpx.HeaderIdempotencyKey, "retry-race")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		leaderRec = rec
	}()

	<-entered

	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`))
		req = req.WithContext(ports.WithAccount(req.Context(), "acme"))
		req.Header.Set(httpx.HeaderIdempotencyKey, "retry-race")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		followerRec = rec
	}()

	time.Sleep(10 * time.Millisecond)
	close(release)
	wg.Wait()

	if leaderRec.Code != http.StatusInternalServerError {
		t.Fatalf("leader status = %d, want 500", leaderRec.Code)
	}
	if followerRec.Code != http.StatusCreated {
		t.Fatalf("follower status = %d, want 201 after leader 5xx", followerRec.Code)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

// --- page.go tests ---

func TestPage_CursorEncodeDecodeAndValidation(t *testing.T) {
	t.Parallel()

	if got := httpx.EncodeCursor(""); got != "" {
		t.Fatalf("EncodeCursor(\"\") = %q, want empty", got)
	}

	tok := httpx.EncodeCursor("01JABCDEFGHJKMNPQRSTVWXYZ0")
	decoded, err := httpx.DecodeCursor(tok)
	if err != nil {
		t.Fatalf("DecodeCursor(%q) unexpected error: %v", tok, err)
	}
	if decoded != "01JABCDEFGHJKMNPQRSTVWXYZ0" {
		t.Fatalf("decoded = %q, want original ULID", decoded)
	}

	// JSON structured cursor round-trip.
	type keyset struct {
		CreatedAt string `json:"created_at"`
		ID        string `json:"id"`
	}
	in := keyset{CreatedAt: "2026-12-10T12:00:00Z", ID: "01J123"}
	jtok, err := httpx.EncodeCursorJSON(in)
	if err != nil {
		t.Fatalf("EncodeCursorJSON error: %v", err)
	}
	out, err := httpx.DecodeCursorJSON[keyset](jtok)
	if err != nil {
		t.Fatalf("DecodeCursorJSON error: %v", err)
	}
	if out != in {
		t.Fatalf("DecodeCursorJSON = %+v, want %+v", out, in)
	}

	// Reject malformed cursors.
	badCursors := []string{
		"",
		"not valid base64!!!",
		base64.StdEncoding.EncodeToString([]byte("padded==")), // contains '=' padding
		base64.RawURLEncoding.EncodeToString([]byte{0xff, 0xfe, 0xfd}),
		strings.Repeat("a", httpx.MaxCursorLength+1),
	}
	for _, bad := range badCursors {
		if _, err := httpx.DecodeCursor(bad); !errors.Is(err, httpx.ErrInvalidCursor) || !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("DecodeCursor(%q) err = %v, want ErrInvalidCursor wrapping ErrInvalidInput", bad, err)
		}
	}

	// DecodeCursorJSON rejects unknown fields and trailing data.
	unknownTok := base64.RawURLEncoding.EncodeToString([]byte(`{"created_at":"x","id":"y","extra":1}`))
	if _, err := httpx.DecodeCursorJSON[keyset](unknownTok); !errors.Is(err, httpx.ErrInvalidCursor) {
		t.Fatalf("expected ErrInvalidCursor for unknown JSON field, got %v", err)
	}
	trailingTok := base64.RawURLEncoding.EncodeToString([]byte(`{"created_at":"x","id":"y"}{"id":"z"}`))
	if _, err := httpx.DecodeCursorJSON[keyset](trailingTok); !errors.Is(err, httpx.ErrInvalidCursor) {
		t.Fatalf("expected ErrInvalidCursor for trailing JSON token, got %v", err)
	}
}

func TestPage_LimitClampingParseAndNextLink(t *testing.T) {
	t.Parallel()

	if got := httpx.NormalizeLimit(0); got != httpx.DefaultLimit {
		t.Fatalf("NormalizeLimit(0) = %d, want %d", got, httpx.DefaultLimit)
	}
	if got := httpx.NormalizeLimit(-10); got != httpx.DefaultLimit {
		t.Fatalf("NormalizeLimit(-10) = %d, want %d", got, httpx.DefaultLimit)
	}
	if got := httpx.NormalizeLimit(25); got != 25 {
		t.Fatalf("NormalizeLimit(25) = %d, want 25", got)
	}
	if got := httpx.NormalizeLimit(999); got != httpx.MaxLimit {
		t.Fatalf("NormalizeLimit(999) = %d, want %d", got, httpx.MaxLimit)
	}

	// Parse defaults, clamping, valid cursor, and invalid inputs.
	pDefault, err := httpx.ParsePageParams(httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil))
	if err != nil || pDefault.Limit != 50 || pDefault.Cursor != "" {
		t.Fatalf("default parse = %+v, err=%v", pDefault, err)
	}

	validCursor := httpx.EncodeCursor("bot-02")
	pClamped, err := httpx.ParsePageParams(httptest.NewRequest(http.MethodGet, "/api/v1/bots?limit=500&cursor="+validCursor, nil))
	if err != nil || pClamped.Limit != 200 || pClamped.Cursor != validCursor {
		t.Fatalf("clamped parse = %+v, err=%v", pClamped, err)
	}

	if _, err := httpx.ParsePageParams(httptest.NewRequest(http.MethodGet, "/api/v1/bots?limit=abc", nil)); !errors.Is(err, httpx.ErrInvalidLimit) {
		t.Fatalf("non-integer limit err = %v, want ErrInvalidLimit", err)
	}
	if _, err := httpx.ParsePageParams(httptest.NewRequest(http.MethodGet, "/api/v1/bots?limit=0", nil)); !errors.Is(err, httpx.ErrInvalidLimit) {
		t.Fatalf("zero limit err = %v, want ErrInvalidLimit", err)
	}
	if _, err := httpx.ParsePageParams(httptest.NewRequest(http.MethodGet, "/api/v1/bots?cursor=!!!bad!!!", nil)); !errors.Is(err, httpx.ErrInvalidCursor) {
		t.Fatalf("bad cursor err = %v, want ErrInvalidCursor", err)
	}

	// RFC 8288 Link header preserves existing query params and does not mutate r.URL.
	req := httptest.NewRequest(http.MethodGet, "https://hugo.localtest.me/api/v1/bots?status=active&limit=20&cursor="+httpx.EncodeCursor("bot-01"), nil)
	origURL := req.URL.String()
	nextTok := httpx.EncodeCursor("bot-02")

	rec := httptest.NewRecorder()
	httpx.WriteNextLink(rec, req, nextTok)
	if req.URL.String() != origURL {
		t.Fatalf("WriteNextLink mutated r.URL: got %q, want %q", req.URL.String(), origURL)
	}

	gotLink := rec.Header().Get(httpx.HeaderLink)
	if !strings.HasPrefix(gotLink, "<") || !strings.HasSuffix(gotLink, `>; rel="next"`) {
		t.Fatalf("malformed RFC 8288 Link header: %q", gotLink)
	}
	rawTarget := strings.TrimSuffix(strings.TrimPrefix(gotLink, "<"), `>; rel="next"`)
	parsedTarget, err := url.Parse(rawTarget)
	if err != nil {
		t.Fatalf("failed to parse Link target %q: %v", rawTarget, err)
	}
	if parsedTarget.Path != "/api/v1/bots" {
		t.Fatalf("Link path = %q, want /api/v1/bots", parsedTarget.Path)
	}
	if parsedTarget.Query().Get("cursor") != nextTok {
		t.Fatalf("Link cursor = %q, want %q", parsedTarget.Query().Get("cursor"), nextTok)
	}
	if parsedTarget.Query().Get("limit") != "20" || parsedTarget.Query().Get("status") != "active" {
		t.Fatalf("Link dropped query params: %s", parsedTarget.RawQuery)
	}

	// Empty nextCursor writes no Link header.
	recEmpty := httptest.NewRecorder()
	httpx.WriteNextLink(recEmpty, req, "")
	if got := recEmpty.Header().Get(httpx.HeaderLink); got != "" {
		t.Fatalf("empty nextCursor wrote Link header %q", got)
	}
}

func TestPage_MemoryRepoPaginationWalk(t *testing.T) {
	t.Parallel()

	type item struct{ ID string }
	repo := fakes.NewMemoryRepo(func(x item) string { return x.ID })
	ctx := ports.WithAccount(context.Background(), "acme")

	for i := 1; i <= 5; i++ {
		if err := repo.Put(ctx, item{ID: fmt.Sprintf("item-%02d", i)}); err != nil {
			t.Fatalf("put item: %v", err)
		}
	}

	var collected []string
	cursor := ""
	for pageNum := 0; pageNum < 10; pageNum++ {
		target := "/api/v1/items?limit=2"
		if cursor != "" {
			target += "&cursor=" + cursor
		}
		req := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
		params, err := httpx.ParsePageParams(req)
		if err != nil {
			t.Fatalf("page %d parse error: %v", pageNum, err)
		}
		page, err := repo.List(ctx, params.ListOpts(nil))
		if err != nil {
			t.Fatalf("page %d list error: %v", pageNum, err)
		}
		for _, it := range page.Items {
			collected = append(collected, it.ID)
		}
		rec := httptest.NewRecorder()
		httpx.WriteNextLink(rec, req, page.NextCursor)
		if page.NextCursor == "" {
			if rec.Header().Get(httpx.HeaderLink) != "" {
				t.Fatalf("last page should not set Link header")
			}
			break
		}
		if !strings.Contains(rec.Header().Get(httpx.HeaderLink), `rel="next"`) {
			t.Fatalf("page %d missing Link next header", pageNum)
		}
		cursor = page.NextCursor
	}

	want := []string{"item-01", "item-02", "item-03", "item-04", "item-05"}
	if !bytes.Equal([]byte(strings.Join(collected, ",")), []byte(strings.Join(want, ","))) {
		t.Fatalf("collected = %v, want %v", collected, want)
	}
}

func TestProblem_EngineRateLimitErrorSetsRetryAfter(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/inference/responses", nil)
	req = req.WithContext(httpx.WithTraceID(req.Context(), "trace-rl"))
	rec := httptest.NewRecorder()
	httpx.FromError(rec, req, &engine.RateLimitError{RetryAfter: 7500 * time.Millisecond, Message: "tpm"})

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	p := decodeProblem(t, rec)
	if p.Code != httpx.CodeRateLimited || p.TraceID != "trace-rl" {
		t.Fatalf("unexpected problem: %+v", p)
	}
	if got := rec.Header().Get(httpx.HeaderRetryAfter); got != "8" {
		t.Fatalf("Retry-After = %q, want %q", got, "8")
	}
}

type failingPutRepo struct {
	ports.Repo[httpx.IdempotencyRecord]
}

func (r failingPutRepo) Put(ctx context.Context, item httpx.IdempotencyRecord) error {
	return errors.New("transient store write failure")
}

func TestIdempotency_CanceledContextStillPersistsRecord(t *testing.T) {
	t.Parallel()

	repo := newIdempotencyRepo()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))

	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	h := httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  repo,
		Clock: clock,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			close(entered)
			<-release
		}
		_ = httpx.WriteJSON(w, http.StatusCreated, map[string]int32{"seq": n})
	}))

	leaderCtx, cancelLeader := context.WithCancel(ports.WithAccount(context.Background(), "acme"))
	var wg sync.WaitGroup
	var followerRec *httptest.ResponseRecorder

	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`)).WithContext(leaderCtx)
		req.Header.Set(httpx.HeaderIdempotencyKey, "disconnect-key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}()

	<-entered

	// Launch a concurrent follower while leader is in flight.
	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`))
		req = req.WithContext(ports.WithAccount(req.Context(), "acme"))
		req.Header.Set(httpx.HeaderIdempotencyKey, "disconnect-key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		followerRec = rec
	}()

	time.Sleep(15 * time.Millisecond)
	// Simulate client disconnecting right as the mutation completes.
	cancelLeader()
	close(release)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("handler calls after leader disconnect + follower = %d, want 1", calls.Load())
	}
	if followerRec.Code != http.StatusCreated || !strings.Contains(followerRec.Body.String(), `"seq":1`) {
		t.Fatalf("follower did not replay completed record: code=%d body=%q", followerRec.Code, followerRec.Body.String())
	}

	// Subsequent retry must also hit the persisted record in repo without re-running handler.
	retryReq := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`))
	retryReq = retryReq.WithContext(ports.WithAccount(retryReq.Context(), "acme"))
	retryReq.Header.Set(httpx.HeaderIdempotencyKey, "disconnect-key")
	retryRec := httptest.NewRecorder()
	h.ServeHTTP(retryRec, retryReq)

	if calls.Load() != 1 {
		t.Fatalf("handler re-ran on subsequent retry after disconnect; calls=%d", calls.Load())
	}
	if retryRec.Code != http.StatusCreated || !strings.Contains(retryRec.Body.String(), `"seq":1`) {
		t.Fatalf("retry did not replay persisted record: code=%d body=%q", retryRec.Code, retryRec.Body.String())
	}

	// Even when repo.Put fails, concurrent in-flight followers still receive call.record without double execution.
	baseRepo := newIdempotencyRepo()
	entered2 := make(chan struct{})
	release2 := make(chan struct{})
	var calls2 atomic.Int32
	hFailPut := httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  failingPutRepo{Repo: baseRepo},
		Clock: clock,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls2.Add(1)
		if n == 1 {
			close(entered2)
			<-release2
		}
		_ = httpx.WriteJSON(w, http.StatusCreated, map[string]int32{"seq": n})
	}))

	var wg2 sync.WaitGroup
	var f2Rec *httptest.ResponseRecorder
	wg2.Add(2)
	go func() {
		defer wg2.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`))
		req = req.WithContext(ports.WithAccount(req.Context(), "acme"))
		req.Header.Set(httpx.HeaderIdempotencyKey, "put-err-key")
		hFailPut.ServeHTTP(httptest.NewRecorder(), req)
	}()
	<-entered2
	go func() {
		defer wg2.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`))
		req = req.WithContext(ports.WithAccount(req.Context(), "acme"))
		req.Header.Set(httpx.HeaderIdempotencyKey, "put-err-key")
		rec := httptest.NewRecorder()
		hFailPut.ServeHTTP(rec, req)
		f2Rec = rec
	}()
	time.Sleep(15 * time.Millisecond)
	close(release2)
	wg2.Wait()

	if calls2.Load() != 1 {
		t.Fatalf("follower re-ran handler when repo.Put failed; calls=%d", calls2.Load())
	}
	if f2Rec.Code != http.StatusCreated || !strings.Contains(f2Rec.Body.String(), `"seq":1`) {
		t.Fatalf("follower got unexpected response when repo.Put failed: code=%d body=%q", f2Rec.Code, f2Rec.Body.String())
	}
}

func TestIdempotency_Transient429And408NotCached(t *testing.T) {
	t.Parallel()

	repo := newIdempotencyRepo()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))

	statuses := []int{http.StatusTooManyRequests, http.StatusRequestTimeout, http.StatusCreated}
	var calls atomic.Int32

	h := httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  repo,
		Clock: clock,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		st := statuses[int(n)-1]
		if st == http.StatusTooManyRequests {
			w.Header().Set(httpx.HeaderRetryAfter, "2")
			httpx.Error(w, st, httpx.CodeRateLimited, nil)
			return
		}
		if st == http.StatusRequestTimeout {
			httpx.Error(w, st, httpx.CodeRequestCanceled, nil)
			return
		}
		_ = httpx.WriteJSON(w, st, map[string]int32{"attempt": n})
	}))

	post := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"atlas"}`))
		req = req.WithContext(ports.WithAccount(req.Context(), "acme"))
		req.Header.Set(httpx.HeaderIdempotencyKey, "transient-4xx-key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. 429 is NOT cached.
	r1 := post()
	if r1.Code != http.StatusTooManyRequests {
		t.Fatalf("r1 status = %d, want 429", r1.Code)
	}
	// 2. 408 is NOT cached.
	r2 := post()
	if r2.Code != http.StatusRequestTimeout {
		t.Fatalf("r2 status = %d, want 408", r2.Code)
	}
	// 3. 201 IS cached.
	r3 := post()
	if r3.Code != http.StatusCreated || !strings.Contains(r3.Body.String(), `"attempt":3`) {
		t.Fatalf("r3 = %d %q, want 201 attempt 3", r3.Code, r3.Body.String())
	}
	// 4. Replay returns cached 201 without calling handler again.
	r4 := post()
	if r4.Code != http.StatusCreated || r4.Body.String() != r3.Body.String() || calls.Load() != 3 {
		t.Fatalf("r4 = %d %q calls=%d, want replay of attempt 3", r4.Code, r4.Body.String(), calls.Load())
	}
}

type hijackableRecorder struct {
	*httptest.ResponseRecorder
	flushed  bool
	hijacked bool
	conn     net.Conn
}

func (h *hijackableRecorder) Flush() {
	h.flushed = true
	h.ResponseRecorder.Flush()
}

func (h *hijackableRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	c1, c2 := net.Pipe()
	h.conn = c2
	return c1, bufio.NewReadWriter(bufio.NewReader(c1), bufio.NewWriter(c1)), nil
}

func TestMiddleware_FlushAndHijackWrappers(t *testing.T) {
	t.Parallel()

	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	// 1. Flush() without prior WriteHeader stamps version headers AND marks headers written
	// so RecoverWithLogger does NOT write a 500 problem+json into an already-flushed stream.
	var sawVersionOnFlush, sawCommitOnFlush string
	flushStack := httpx.RequestID(
		httpx.VersionHeaders(
			httpx.RecoverWithLogger(discardLogger)(
				httpx.BodyLimit(1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Del(buildinfo.HeaderVersion)
					w.Header().Del(buildinfo.HeaderCommit)
					if err := http.NewResponseController(w).Flush(); err != nil {
						t.Errorf("Flush error: %v", err)
					}
					sawVersionOnFlush = w.Header().Get(buildinfo.HeaderVersion)
					sawCommitOnFlush = w.Header().Get(buildinfo.HeaderCommit)
					panic("stream interrupted after flush")
				})),
			),
		),
	)

	hrFlush := &hijackableRecorder{ResponseRecorder: httptest.NewRecorder()}
	flushStack.ServeHTTP(hrFlush, httptest.NewRequest(http.MethodGet, "/api/v1/events", nil))

	if !hrFlush.flushed {
		t.Fatalf("expected underlying Flusher to be called")
	}
	if sawVersionOnFlush != buildinfo.FullVersion() || sawCommitOnFlush != buildinfo.ShortHash() {
		t.Fatalf("version headers missing on Flush: version=%q commit=%q", sawVersionOnFlush, sawCommitOnFlush)
	}
	if hrFlush.Code == http.StatusInternalServerError || hrFlush.Body.Len() != 0 {
		t.Fatalf("Recover corrupted flushed stream: code=%d body=%q", hrFlush.Code, hrFlush.Body.String())
	}

	// 2. Hijack() succeeds through RequestID -> VersionHeaders -> Recover -> BodyLimit
	// (both direct http.Hijacker assertion and http.ResponseController.Hijack),
	// and a subsequent panic does not write a 500 body onto the hijacked connection.
	for _, useController := range []bool{false, true} {
		hijackStack := httpx.RequestID(
			httpx.VersionHeaders(
				httpx.RecoverWithLogger(discardLogger)(
					httpx.BodyLimit(1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						var (
							conn net.Conn
							err  error
						)
						if useController {
							conn, _, err = http.NewResponseController(w).Hijack()
						} else {
							hj, ok := w.(http.Hijacker)
							if !ok {
								t.Errorf("wrapper does not implement http.Hijacker")
								return
							}
							conn, _, err = hj.Hijack()
						}
						if err != nil {
							t.Errorf("Hijack error (controller=%v): %v", useController, err)
							return
						}
						_ = conn.Close()
						panic("post-hijack panic")
					})),
				),
			),
		)

		hr := &hijackableRecorder{ResponseRecorder: httptest.NewRecorder()}
		hijackStack.ServeHTTP(hr, httptest.NewRequest(http.MethodGet, "/api/v1/tunnel", nil))
		if hr.conn != nil {
			_ = hr.conn.Close()
		}
		if !hr.hijacked {
			t.Fatalf("expected Hijack to reach underlying ResponseWriter (controller=%v)", useController)
		}
		if hr.Body.Len() != 0 {
			t.Fatalf("Recover wrote body after Hijack (controller=%v): %q", useController, hr.Body.String())
		}
	}

	// 3. Hijack() on a non-hijackable ResponseWriter returns http.ErrNotSupported.
	noHijackStack := httpx.RequestID(httpx.VersionHeaders(httpx.RecoverWithLogger(discardLogger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _, err := http.NewResponseController(w).Hijack()
		if !errors.Is(err, http.ErrNotSupported) {
			t.Errorf("expected http.ErrNotSupported, got %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))))
	noHijackStack.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/tunnel", nil))
}

// unwrapOnlyWriter mimics a third-party middleware ResponseWriter that only
// implements Unwrap() without directly implementing http.Flusher or http.Hijacker.
type unwrapOnlyWriter struct {
	http.ResponseWriter
}

func (w *unwrapOnlyWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func unwrapOnlyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&unwrapOnlyWriter{ResponseWriter: w}, r)
	})
}

// nonFlushingWriter is a minimal http.ResponseWriter that implements neither
// http.Flusher, FlushError, nor http.Hijacker.
type nonFlushingWriter struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func newNonFlushingWriter() *nonFlushingWriter {
	return &nonFlushingWriter{header: make(http.Header)}
}

func (w *nonFlushingWriter) Header() http.Header         { return w.header }
func (w *nonFlushingWriter) WriteHeader(code int)        { w.code = code }
func (w *nonFlushingWriter) Write(p []byte) (int, error) { return w.body.Write(p) }

func TestMiddleware_MultiLayerUnwrapFlushHijackAndNonFlushingRecover(t *testing.T) {
	t.Parallel()

	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	// 1. Flush and ResponseController.Flush work across intermediate Unwrap-only middlewares.
	var sawVersion, sawCommit string
	flushStack := unwrapOnlyMiddleware(
		httpx.RequestID(
			unwrapOnlyMiddleware(
				httpx.VersionHeaders(
					unwrapOnlyMiddleware(
						httpx.RecoverWithLogger(discardLogger)(
							unwrapOnlyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
								w.Header().Del(buildinfo.HeaderVersion)
								w.Header().Del(buildinfo.HeaderCommit)
								if err := http.NewResponseController(w).Flush(); err != nil {
									t.Errorf("Flush through Unwrap-only layers failed: %v", err)
								}
								sawVersion = w.Header().Get(buildinfo.HeaderVersion)
								sawCommit = w.Header().Get(buildinfo.HeaderCommit)
								panic("post-flush panic")
							})),
						),
					),
				),
			),
		),
	)

	hrFlush := &hijackableRecorder{ResponseRecorder: httptest.NewRecorder()}
	flushStack.ServeHTTP(hrFlush, httptest.NewRequest(http.MethodGet, "/api/v1/events", nil))

	if !hrFlush.flushed {
		t.Fatalf("expected underlying Flusher to be invoked through Unwrap-only layers")
	}
	if sawVersion != buildinfo.FullVersion() || sawCommit != buildinfo.ShortHash() {
		t.Fatalf("version headers missing on multi-layer Flush: version=%q commit=%q", sawVersion, sawCommit)
	}
	if hrFlush.Code == http.StatusInternalServerError || hrFlush.Body.Len() != 0 {
		t.Fatalf("Recover wrote 500 after multi-layer Flush: code=%d body=%q", hrFlush.Code, hrFlush.Body.String())
	}

	// 2. Hijack and ResponseController.Hijack work across intermediate Unwrap-only middlewares.
	hijackStack := unwrapOnlyMiddleware(
		httpx.RequestID(
			unwrapOnlyMiddleware(
				httpx.VersionHeaders(
					unwrapOnlyMiddleware(
						httpx.RecoverWithLogger(discardLogger)(
							unwrapOnlyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
								conn, _, err := http.NewResponseController(w).Hijack()
								if err != nil {
									t.Errorf("Hijack through Unwrap-only layers failed: %v", err)
									return
								}
								_ = conn.Close()
								panic("post-hijack panic")
							})),
						),
					),
				),
			),
		),
	)

	hrHijack := &hijackableRecorder{ResponseRecorder: httptest.NewRecorder()}
	hijackStack.ServeHTTP(hrHijack, httptest.NewRequest(http.MethodGet, "/api/v1/tunnel", nil))
	if hrHijack.conn != nil {
		_ = hrHijack.conn.Close()
	}
	if !hrHijack.hijacked {
		t.Fatalf("expected Hijack to succeed through Unwrap-only layers")
	}
	if hrHijack.Body.Len() != 0 {
		t.Fatalf("Recover wrote body after multi-layer Hijack: %q", hrHijack.Body.String())
	}

	// 3. On a non-flushing base ResponseWriter, ResponseController.Flush() returns
	// http.ErrNotSupported WITHOUT marking wroteHeader = true, so a subsequent panic
	// is still recovered cleanly into a 500 application/problem+json response!
	var flushErr error
	nonFlushStack := httpx.RequestID(
		httpx.VersionHeaders(
			httpx.RecoverWithLogger(discardLogger)(
				httpx.BodyLimit(1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					flushErr = http.NewResponseController(w).Flush()
					panic("panic after unsupported flush")
				})),
			),
		),
	)

	nfw := newNonFlushingWriter()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/non-flushing", nil)
	req.Header.Set(httpx.HeaderRequestID, "req-non-flush")
	nonFlushStack.ServeHTTP(nfw, req)

	if !errors.Is(flushErr, http.ErrNotSupported) {
		t.Fatalf("Flush on non-flushing writer err = %v, want http.ErrNotSupported", flushErr)
	}
	if nfw.code != http.StatusInternalServerError {
		t.Fatalf("Recover status after unsupported Flush = %d, want 500; body=%s", nfw.code, nfw.body.String())
	}
	if got := nfw.header.Get("Content-Type"); got != httpx.ContentTypeProblemJSON {
		t.Fatalf("Content-Type = %q, want %q", got, httpx.ContentTypeProblemJSON)
	}
	var p httpx.Problem
	if err := json.Unmarshal(nfw.body.Bytes(), &p); err != nil {
		t.Fatalf("failed to decode 500 Problem after unsupported Flush: %v", err)
	}
	if p.Status != http.StatusInternalServerError || p.Code != httpx.CodeInternal || p.TraceID != "req-non-flush" {
		t.Fatalf("unexpected Problem after unsupported Flush: %+v", p)
	}
}
