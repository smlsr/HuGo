package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type memoryKeychainBackend struct {
	values map[string]string
	getErr error
	putErr error
}

func (m *memoryKeychainBackend) Get(_ context.Context, service, key string) (string, error) {
	if m.getErr != nil {
		return "", m.getErr
	}
	v, ok := m.values[service+"/"+key]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (m *memoryKeychainBackend) Put(_ context.Context, service, key, value string) error {
	if m.putErr != nil {
		return m.putErr
	}
	if m.values == nil {
		m.values = make(map[string]string)
	}
	m.values[service+"/"+key] = value
	return nil
}

func (m *memoryKeychainBackend) Delete(_ context.Context, service, key string) error {
	delete(m.values, service+"/"+key)
	return nil
}

type macOSLimitKeychainBackend struct {
	mem         memoryKeychainBackend
	deleteCalls int
}

func (m *macOSLimitKeychainBackend) Get(ctx context.Context, service, key string) (string, error) {
	return m.mem.Get(ctx, service, key)
}

func (m *macOSLimitKeychainBackend) Put(ctx context.Context, service, key, value string) error {
	if _, err := formatMacOSKeychainAddCommand(service, key, value); err != nil {
		return err
	}
	return m.mem.Put(ctx, service, key, value)
}

func (m *macOSLimitKeychainBackend) Delete(ctx context.Context, service, key string) error {
	m.deleteCalls++
	return m.mem.Delete(ctx, service, key)
}

func TestValidateLoopbackAddr(t *testing.T) {
	valid := []string{
		"127.0.0.1:7717",
		"127.0.0.1:0",
		"127.0.1.5:7717",
		"[::1]:7717",
		"[::1]:0",
		"localhost:7717",
	}
	for _, addr := range valid {
		if err := ValidateLoopbackAddr(addr); err != nil {
			t.Errorf("ValidateLoopbackAddr(%q) unexpected error: %v", addr, err)
		}
	}

	invalid := []string{
		"",
		":7717",
		"0.0.0.0:7717",
		"[::]:7717",
		"192.168.1.10:7717",
		"10.0.0.1:7717",
		"example.com:7717",
		"not-a-host-port",
	}
	for _, addr := range invalid {
		if err := ValidateLoopbackAddr(addr); err == nil {
			t.Errorf("ValidateLoopbackAddr(%q) expected error, got nil", addr)
		}
	}
}

func TestKeychainStoreAndEnsureInstallToken(t *testing.T) {
	ctx := context.Background()

	t.Run("OS backend stores and reloads install token idempotently", func(t *testing.T) {
		backend := &memoryKeychainBackend{}
		ks := NewKeychainStore(t.TempDir(), WithKeychainBackend(backend), WithDisableFileFallback())

		tok1, created, err := EnsureInstallToken(ctx, ks)
		if err != nil {
			t.Fatalf("EnsureInstallToken first call failed: %v", err)
		}
		if !created {
			t.Fatalf("expected created=true on first EnsureInstallToken")
		}
		if !strings.HasPrefix(tok1, InstallTokenPrefix) || len(tok1) <= len(InstallTokenPrefix)+20 {
			t.Fatalf("unexpected token format (len=%d)", len(tok1))
		}

		tok2, created2, err := EnsureInstallToken(ctx, ks)
		if err != nil {
			t.Fatalf("EnsureInstallToken second call failed: %v", err)
		}
		if created2 {
			t.Fatalf("expected created=false on second EnsureInstallToken")
		}
		if tok1 != tok2 {
			t.Fatalf("expected stable persisted token across EnsureInstallToken calls")
		}
	})

	t.Run("headless file fallback enforces 0600 permissions", func(t *testing.T) {
		dir := t.TempDir()
		failing := &memoryKeychainBackend{
			getErr: errors.New("no dbus session"),
			putErr: errors.New("no dbus session"),
		}
		ks := NewKeychainStore(dir, WithKeychainBackend(failing))

		tok1, created, err := EnsureInstallToken(ctx, ks)
		if err != nil {
			t.Fatalf("EnsureInstallToken with file fallback failed: %v", err)
		}
		if !created {
			t.Fatalf("expected created=true")
		}

		// Reload with a fresh store instance pointed at the same dataDir.
		ks2 := NewKeychainStore(dir, WithKeychainBackend(failing))
		tok2, err := ks2.Get(ctx, InstallTokenSecretRef)
		if err != nil {
			t.Fatalf("reload from file fallback failed: %v", err)
		}
		if tok1 != tok2 {
			t.Fatalf("reloaded token did not match stored token")
		}

		if runtime.GOOS != "windows" {
			entries, err := os.ReadDir(filepath.Join(dir, "keychain"))
			if err != nil {
				t.Fatalf("read keychain dir: %v", err)
			}
			if len(entries) != 1 {
				t.Fatalf("expected 1 keychain file, got %d", len(entries))
			}
			info, err := entries[0].Info()
			if err != nil {
				t.Fatalf("stat keychain file: %v", err)
			}
			if mode := info.Mode().Perm(); mode != 0o600 {
				t.Fatalf("keychain file mode = %#o, want 0600", mode)
			}
		}
	})

	t.Run("ConstantTimeTokenEqual handles empty, length mismatch, wrong, and matching tokens", func(t *testing.T) {
		expected := "hugo_local_secret_value_1234567890"
		if ConstantTimeTokenEqual("", expected) {
			t.Fatal("empty presented token must not match")
		}
		if ConstantTimeTokenEqual(expected, "") {
			t.Fatal("empty expected token must not match")
		}
		if ConstantTimeTokenEqual("", "") {
			t.Fatal("two empty tokens must not match")
		}
		if ConstantTimeTokenEqual("short", expected) {
			t.Fatal("different-length token must not match")
		}
		if ConstantTimeTokenEqual("hugo_local_secret_value_1234567891", expected) {
			t.Fatal("single-bit different token must not match")
		}
		if !ConstantTimeTokenEqual(expected, expected) {
			t.Fatal("identical token must match")
		}
	})
}

func TestAC1_AC2_RouterAuthAndPlannedResponses(t *testing.T) {
	ctx := context.Background()
	var logBuf bytes.Buffer
	logger := telemetry.NewLogger(ServiceName, telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

	plannedSpec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	if pi := plannedSpec.Paths.Find("/api/v1/platform/otel/status"); pi != nil && pi.Get != nil {
		if pi.Get.Extensions == nil {
			pi.Get.Extensions = map[string]any{}
		}
		pi.Get.Extensions["x-status"] = gen.StatusPlanned
		pi.Get.Extensions["x-ticket"] = "CR-014"
	}

	a, err := New(ctx, Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Logger:           logger,
		OpenAPISpec:      plannedSpec,
		KeychainOption: []KeychainOption{
			WithKeychainBackend(&memoryKeychainBackend{}),
		},
	})
	if err != nil {
		t.Fatalf("app.New failed: %v", err)
	}
	defer func() { _ = a.Close(ctx) }()

	token := a.InstallToken()
	if token == "" {
		t.Fatal("expected non-empty install token")
	}

	// AC1: planned route over Unix socket with install token returns 501 problem+json not_implemented.
	t.Run("AC1_SocketWithInstallTokenReturns501NotImplemented", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/platform/otel/status", nil)
		req = req.WithContext(WithTransport(req.Context(), TransportSocket))
		req.Header.Set("Authorization", "Bearer "+token)

		rec := httptest.NewRecorder()
		a.Router().ServeHTTP(rec, req)

		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("status = %d, want 501; body=%s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
			t.Fatalf("Content-Type = %q, want application/problem+json", ct)
		}
		if rec.Header().Get(buildinfo.HeaderVersion) == "" || rec.Header().Get(buildinfo.HeaderCommit) == "" {
			t.Fatalf("missing version headers: version=%q commit=%q",
				rec.Header().Get(buildinfo.HeaderVersion), rec.Header().Get(buildinfo.HeaderCommit))
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode 501 problem+json: %v", err)
		}
		if body["code"] != gen.CodeNotImplemented {
			t.Fatalf("problem code = %v, want %q", body["code"], gen.CodeNotImplemented)
		}
		if body["x-ticket"] != "CR-014" {
			t.Fatalf("problem x-ticket = %v, want CR-014 (body=%v)", body["x-ticket"], body)
		}
		if xt := rec.Header().Get("X-Ticket"); xt != "CR-014" {
			t.Fatalf("X-Ticket header = %q, want CR-014", xt)
		}
	})

	// AC2: GET /api/v1/bots on loopback with no token or wrong token returns ONE uniform 401 invalid_credentials.
	t.Run("AC2_LoopbackMissingAndWrongTokensReturnUniform401WithoutLeakage", func(t *testing.T) {
		wrongTok := "hugo_local_wrong_token_should_never_be_logged_999"
		cases := []struct {
			name      string
			transport TransportKind
			authHdr   string
			tokenHdr  string
		}{
			{name: "loopback_no_token", transport: TransportLoopback},
			{name: "loopback_wrong_bearer", transport: TransportLoopback, authHdr: "Bearer " + wrongTok},
			{name: "loopback_malformed_auth", transport: TransportLoopback, authHdr: "Basic dXNlcjpwYXNz", tokenHdr: token},
			{name: "loopback_wrong_x_hugo_token", transport: TransportLoopback, tokenHdr: wrongTok},
			{name: "socket_no_token", transport: TransportSocket},
			{name: "socket_wrong_bearer", transport: TransportSocket, authHdr: "Bearer " + wrongTok},
		}

		var baseline map[string]any
		for _, tc := range cases {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7717/api/v1/bots", nil)
			req = req.WithContext(WithTransport(req.Context(), tc.transport))
			if tc.authHdr != "" {
				req.Header.Set("Authorization", tc.authHdr)
			}
			if tc.tokenHdr != "" {
				req.Header.Set(HeaderInstallToken, tc.tokenHdr)
			}

			rec := httptest.NewRecorder()
			a.Router().ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s: status = %d, want 401; body=%s", tc.name, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
				t.Fatalf("%s: Content-Type = %q, want application/problem+json", tc.name, ct)
			}
			if wa := rec.Header().Get("WWW-Authenticate"); wa == "" {
				t.Fatalf("%s: missing WWW-Authenticate header", tc.name)
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("%s: decode 401 problem+json: %v", tc.name, err)
			}
			if body["code"] != httpx.CodeInvalidCredentials {
				t.Fatalf("%s: problem code = %v, want %q", tc.name, body["code"], httpx.CodeInvalidCredentials)
			}
			if body["detail"] != uniformAuthDetail {
				t.Fatalf("%s: problem detail = %v, want %q", tc.name, body["detail"], uniformAuthDetail)
			}
			if baseline == nil {
				baseline = body
			} else {
				for _, field := range []string{"type", "title", "status", "code", "detail"} {
					if body[field] != baseline[field] {
						t.Fatalf("%s: non-uniform 401 field %q: got %v, want %v", tc.name, field, body[field], baseline[field])
					}
				}
			}
		}

		logs := logBuf.String()
		if strings.Contains(logs, token) {
			t.Fatalf("install token leaked into structured logs")
		}
		if strings.Contains(logs, wrongTok) {
			t.Fatalf("presented wrong token leaked into structured logs")
		}
		if !strings.Contains(logs, `"outcome":"auth_refused"`) {
			t.Fatalf("expected structured auth_refused log event, got: %s", logs)
		}
	})

	t.Run("X-Hugo-Token header works on loopback and ignores spoofed X-Hugo-Actor", func(t *testing.T) {
		var captured CallerIdentity
		var capturedOK bool
		mw := InstallTokenMiddleware(token, nil)
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured, capturedOK = CallerFromContext(r.Context())
			w.WriteHeader(http.StatusNoContent)
		}))

		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7717/api/v1/bots", nil)
		req = req.WithContext(WithTransport(req.Context(), TransportLoopback))
		req.Header.Set(HeaderInstallToken, token)
		req.Header.Set("X-Hugo-Actor", "spoofed-actor@attacker.test")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", rec.Code)
		}
		if !capturedOK || !captured.IsOwner || captured.Actor != "local-owner" || captured.Transport != TransportLoopback {
			t.Fatalf("unexpected caller identity: ok=%v caller=%+v", capturedOK, captured)
		}
	})

	t.Run("Tunnel transport bypasses install-token verification", func(t *testing.T) {
		called := false
		mw := InstallTokenMiddleware(token, nil)
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusNoContent)
		}))

		req := httptest.NewRequest(http.MethodGet, "http://tunnel/api/v1/bots", nil)
		req = req.WithContext(WithTransport(req.Context(), TransportTunnel))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if !called || rec.Code != http.StatusNoContent {
			t.Fatalf("expected tunnel transport to pass through, called=%v status=%d", called, rec.Code)
		}
	})
}

func TestHealthzReadyzVersionEndpoints(t *testing.T) {
	ctx := context.Background()
	a, err := New(ctx, Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		KeychainOption:   []KeychainOption{WithKeychainBackend(&memoryKeychainBackend{})},
	})
	if err != nil {
		t.Fatalf("app.New failed: %v", err)
	}
	defer func() { _ = a.Close(ctx) }()

	// GET /healthz is unauthenticated and returns HealthMap + version headers + Cache-Control: no-store.
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	a.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("GET /healthz Cache-Control = %q, want no-store", cc)
	}
	if rec.Header().Get(buildinfo.HeaderVersion) != buildinfo.FullVersion() {
		t.Fatalf("GET /healthz X-Hugo-Version = %q, want %q", rec.Header().Get(buildinfo.HeaderVersion), buildinfo.FullVersion())
	}
	var health map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode /healthz: %v", err)
	}
	if health["service"] != ServiceName || health["status"] != "ok" {
		t.Fatalf("unexpected /healthz body: %+v", health)
	}

	// HEAD /healthz returns 200 with headers and empty body (VERSIONING.md V3).
	headReq := httptest.NewRequest(http.MethodHead, "/healthz", nil)
	headRec := httptest.NewRecorder()
	a.Router().ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK {
		t.Fatalf("HEAD /healthz status = %d, want 200", headRec.Code)
	}
	if headRec.Body.Len() != 0 {
		t.Fatalf("HEAD /healthz body should be empty, got %d bytes", headRec.Body.Len())
	}
	if headRec.Header().Get(buildinfo.HeaderVersion) != buildinfo.FullVersion() {
		t.Fatalf("HEAD /healthz missing X-Hugo-Version")
	}

	// POST /healthz returns 405 problem+json with version headers.
	postReq := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	postRec := httptest.NewRecorder()
	a.Router().ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz status = %d, want 405", postRec.Code)
	}
	if postRec.Header().Get(buildinfo.HeaderVersion) == "" {
		t.Fatalf("POST /healthz missing X-Hugo-Version header")
	}

	// GET /readyz reports schemaVersion >= 1.
	readyReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	readyRec := httptest.NewRecorder()
	a.Router().ServeHTTP(readyRec, readyReq)
	if readyRec.Code != http.StatusOK {
		t.Fatalf("GET /readyz status = %d, want 200; body=%s", readyRec.Code, readyRec.Body.String())
	}
	var ready map[string]any
	if err := json.Unmarshal(readyRec.Body.Bytes(), &ready); err != nil {
		t.Fatalf("decode /readyz: %v", err)
	}
	if sv, ok := ready["schemaVersion"].(float64); !ok || sv < 1 {
		t.Fatalf("GET /readyz schemaVersion = %v, want >= 1", ready["schemaVersion"])
	}

	// GET /version returns stamped buildinfo JSON.
	verReq := httptest.NewRequest(http.MethodGet, "/version", nil)
	verRec := httptest.NewRecorder()
	a.Router().ServeHTTP(verRec, verReq)
	if verRec.Code != http.StatusOK {
		t.Fatalf("GET /version status = %d, want 200", verRec.Code)
	}
	var ver map[string]any
	if err := json.Unmarshal(verRec.Body.Bytes(), &ver); err != nil {
		t.Fatalf("decode /version: %v", err)
	}
	if ver["version"] != buildinfo.FullVersion() {
		t.Fatalf("GET /version = %v, want %q", ver["version"], buildinfo.FullVersion())
	}
}

func TestSQLiteStoreMigrationsTxAndTenantIsolatedRepos(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "hugod.db")

	store, err := OpenSQLiteStore(ctx, dbPath, nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	sv, err := store.SchemaVersion(ctx)
	if err != nil || sv < 1 {
		t.Fatalf("SchemaVersion = (%d, %v), want >= 1", sv, err)
	}

	repos := store.Repos()
	acmeCtx := ports.WithAccount(ctx, "acct_acme")
	betaCtx := ports.WithAccount(ctx, "acct_beta")

	// Missing account in context fails closed with ErrMissingAccount.
	if _, err := repos.Bots.List(ctx, ports.ListOpts{Limit: 10}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("List without account err = %v, want ErrMissingAccount", err)
	}

	// InTx rollback discards changes.
	sentinel := errors.New("force rollback")
	err = store.InTx(acmeCtx, func(txCtx context.Context) error {
		if err := repos.Bots.Put(txCtx, BotRecord{
			ID: "bot_rolled_back", Name: "RollbackBot", Placement: "local", ApprovalMode: "balanced",
		}); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("InTx err = %v, want sentinel", err)
	}
	if _, err := repos.Bots.Get(acmeCtx, "bot_rolled_back"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("rolled-back bot err = %v, want ErrNotFound", err)
	}

	// InTx commit persists bots, conversations, messages, runs, devices, audit events.
	now := time.Now().UTC().Truncate(time.Second)
	err = store.InTx(acmeCtx, func(txCtx context.Context) error {
		for _, id := range []string{"bot_01", "bot_02", "bot_03"} {
			if err := repos.Bots.Put(txCtx, BotRecord{
				ID:           id,
				Name:         "Atlas " + id,
				Instructions: "Be helpful",
				ModelsJSON:   `{"fast":"fake-fast"}`,
				Placement:    "local",
				ApprovalMode: "balanced",
				MemoryOn:     true,
				CreatedAt:    now,
			}); err != nil {
				return err
			}
		}
		if err := repos.Conversations.Put(txCtx, ConversationRecord{
			ID:        "conv_01",
			BotID:     "bot_01",
			Kind:      "dm",
			Title:     "Hello",
			CreatedAt: now,
		}); err != nil {
			return err
		}
		if err := repos.Messages.Put(txCtx, MessageRecord{
			ID:             "msg_01",
			ConversationID: "conv_01",
			Role:           "user",
			BlocksJSON:     `[{"type":"text","text":"hi"}]`,
			CreatedAt:      now,
		}); err != nil {
			return err
		}
		if err := repos.Runs.Put(txCtx, RunRecord{
			ID:             "run_01",
			BotID:          "bot_01",
			ConversationID: "conv_01",
			Origin:         "user",
			Status:         "running",
			UsageJSON:      `{}`,
			StartedAt:      now,
		}); err != nil {
			return err
		}
		if err := repos.Devices.Put(txCtx, DeviceRecord{
			ID:         "dev_01",
			Name:       "laptop",
			Kind:       "desktop",
			PublicKey:  []byte("test-pubkey-bytes"),
			Version:    "0.1.0.1.abcdef123",
			LastSeenAt: &now,
			CreatedAt:  now,
		}); err != nil {
			return err
		}
		return repos.AuditEvents.Put(txCtx, AuditEventRecord{
			ID:       "aud_01",
			At:       now,
			Actor:    "user_owner",
			BotID:    "bot_01",
			RunID:    "run_01",
			Action:   "bot.create",
			Kind:     "bot.created",
			Target:   "bot_01",
			Outcome:  "allowed",
			HashPrev: "genesis",
			Hash:     "sha256:01",
		})
	})
	if err != nil {
		t.Fatalf("InTx commit failed: %v", err)
	}

	// Cross-tenant isolation: acct_beta sees ErrNotFound for acct_acme's rows and ErrConflict on Put collision
	// across all 6 repositories without ever overwriting acct_acme's data.
	if _, err := repos.Bots.Get(betaCtx, "bot_01"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Get err = %v, want ErrNotFound", err)
	}
	if err := repos.Bots.Put(betaCtx, BotRecord{ID: "bot_01", Name: "Hijack", Placement: "local", ApprovalMode: "balanced"}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("cross-tenant Bots.Put collision err = %v, want ErrConflict", err)
	}
	if got, err := repos.Bots.Get(acmeCtx, "bot_01"); err != nil || got.Name != "Atlas bot_01" {
		t.Fatalf("acct_acme bot_01 corrupted after cross-tenant Put: got=%+v err=%v", got, err)
	}
	if err := repos.Conversations.Put(betaCtx, ConversationRecord{ID: "conv_01", Kind: "dm", Title: "Hijack"}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("cross-tenant Conversations.Put collision err = %v, want ErrConflict", err)
	}
	if got, err := repos.Conversations.Get(acmeCtx, "conv_01"); err != nil || got.Title != "Hello" {
		t.Fatalf("acct_acme conv_01 corrupted after cross-tenant Put: got=%+v err=%v", got, err)
	}
	if err := repos.Messages.Put(betaCtx, MessageRecord{ID: "msg_01", ConversationID: "conv_01", Role: "user", BlocksJSON: `[]`}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("cross-tenant Messages.Put collision err = %v, want ErrConflict", err)
	}
	if got, err := repos.Messages.Get(acmeCtx, "msg_01"); err != nil || got.BlocksJSON != `[{"type":"text","text":"hi"}]` {
		t.Fatalf("acct_acme msg_01 corrupted after cross-tenant Put: got=%+v err=%v", got, err)
	}
	if err := repos.Runs.Put(betaCtx, RunRecord{ID: "run_01", BotID: "bot_01", ConversationID: "conv_01", Origin: "user", Status: "failed"}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("cross-tenant Runs.Put collision err = %v, want ErrConflict", err)
	}
	if got, err := repos.Runs.Get(acmeCtx, "run_01"); err != nil || got.Status != "running" {
		t.Fatalf("acct_acme run_01 corrupted after cross-tenant Put: got=%+v err=%v", got, err)
	}
	if err := repos.Devices.Put(betaCtx, DeviceRecord{ID: "dev_01", Name: "evil", Kind: "desktop", PublicKey: []byte("bad")}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("cross-tenant Devices.Put collision err = %v, want ErrConflict", err)
	}
	if got, err := repos.Devices.Get(acmeCtx, "dev_01"); err != nil || got.Name != "laptop" {
		t.Fatalf("acct_acme dev_01 corrupted after cross-tenant Put: got=%+v err=%v", got, err)
	}
	if err := repos.AuditEvents.Put(betaCtx, AuditEventRecord{ID: "aud_01", Actor: "evil", Action: "hijack", Outcome: "denied", HashPrev: "x", Hash: "y"}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("cross-tenant AuditEvents.Put collision err = %v, want ErrConflict", err)
	}
	if got, err := repos.AuditEvents.Get(acmeCtx, "aud_01"); err != nil || got.Outcome != "allowed" {
		t.Fatalf("acct_acme aud_01 corrupted after cross-tenant Put: got=%+v err=%v", got, err)
	}

	// Cursor pagination over bots.
	page1, err := repos.Bots.List(acmeCtx, ports.ListOpts{Limit: 2})
	if err != nil {
		t.Fatalf("List page1: %v", err)
	}
	if len(page1.Items) != 2 || page1.NextCursor == "" {
		t.Fatalf("page1 len=%d nextCursor=%q, want 2 items + next cursor", len(page1.Items), page1.NextCursor)
	}
	page2, err := repos.Bots.List(acmeCtx, ports.ListOpts{Limit: 2, Cursor: page1.NextCursor})
	if err != nil {
		t.Fatalf("List page2: %v", err)
	}
	if len(page2.Items) != 1 || page2.NextCursor != "" {
		t.Fatalf("page2 len=%d nextCursor=%q, want 1 item + empty cursor", len(page2.Items), page2.NextCursor)
	}

	// Verify messages, runs, devices, audit events read back cleanly.
	msgs, err := repos.Messages.List(acmeCtx, ports.ListOpts{Limit: 10})
	if err != nil || len(msgs.Items) != 1 || msgs.Items[0].ID != "msg_01" {
		t.Fatalf("Messages.List = (%+v, %v)", msgs, err)
	}
	runs, err := repos.Runs.List(acmeCtx, ports.ListOpts{Limit: 10})
	if err != nil || len(runs.Items) != 1 || runs.Items[0].ID != "run_01" {
		t.Fatalf("Runs.List = (%+v, %v)", runs, err)
	}
	devs, err := repos.Devices.List(acmeCtx, ports.ListOpts{Limit: 10})
	if err != nil || len(devs.Items) != 1 || devs.Items[0].ID != "dev_01" {
		t.Fatalf("Devices.List = (%+v, %v)", devs, err)
	}
	auds, err := repos.AuditEvents.List(acmeCtx, ports.ListOpts{Limit: 10})
	if err != nil || len(auds.Items) != 1 || auds.Items[0].ID != "aud_01" {
		t.Fatalf("AuditEvents.List = (%+v, %v)", auds, err)
	}

	// Soft-delete hides bot (including bot_01 with child conversations & runs!) from Get/List,
	// preserves the row with deleted_at set so foreign keys stay intact, and returns ErrNotFound on repeat delete.
	if err := repos.Bots.Delete(acmeCtx, "bot_01"); err != nil {
		t.Fatalf("Bots.Delete bot with children failed: %v", err)
	}
	if _, err := repos.Bots.Get(acmeCtx, "bot_01"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("soft-deleted bot_01 Get err = %v, want ErrNotFound", err)
	}
	if err := repos.Bots.Delete(acmeCtx, "bot_01"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("second Delete on already soft-deleted bot_01 err = %v, want ErrNotFound", err)
	}
	var deletedAt sql.NullString
	if err := store.DB().QueryRowContext(ctx, `SELECT deleted_at FROM bots WHERE id = 'bot_01'`).Scan(&deletedAt); err != nil {
		t.Fatalf("select deleted_at for bot_01: %v", err)
	}
	if !deletedAt.Valid || deletedAt.String == "" {
		t.Fatalf("expected bot_01 deleted_at to be populated, got %+v", deletedAt)
	}
	if err := repos.Bots.Delete(acmeCtx, "bot_03"); err != nil {
		t.Fatalf("Bots.Delete: %v", err)
	}
	if _, err := repos.Bots.Get(acmeCtx, "bot_03"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("deleted bot Get err = %v, want ErrNotFound", err)
	}

	// Refuse to open when schema version is newer than this binary (INF-MIGRATE contract).
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO goose_db_version (version_id, is_applied) VALUES (9999, 1)`); err != nil {
		t.Fatalf("insert future migration: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	_, err = OpenSQLiteStore(ctx, dbPath, nil)
	if !errors.Is(err, migrate.ErrSchemaNewer) {
		t.Fatalf("OpenSQLiteStore on newer schema err = %v, want migrate.ErrSchemaNewer", err)
	}
}

func TestSocketListenerAndDialIPC(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test runs on Unix platforms")
	}
	// Use /tmp short path to stay well under macOS/Linux 104-byte sun_path limit.
	sockDir, err := os.MkdirTemp("", "hugod-sock-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer func() { _ = os.RemoveAll(sockDir) }()
	sockPath := filepath.Join(sockDir, "hugod.sock")

	ln, cleanup, err := ListenIPC(sockPath)
	if err != nil {
		t.Fatalf("ListenIPC failed: %v", err)
	}
	defer cleanup()

	info, err := os.Stat(sockPath)
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("socket mode = %#o, want 0600", mode)
	}

	mux := http.NewServeMux()
	mux.Handle("/healthz", buildinfo.Handler(ServiceName))
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	// Refuses to steal socket while active listener is running.
	if _, _, err := ListenIPC(sockPath); err == nil {
		t.Fatal("expected ListenIPC to fail when another listener is active on the socket")
	}

	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return DialIPC(ctx, sockPath)
			},
		},
	}
	resp, err := httpClient.Get("http://hugod.local/healthz")
	if err != nil {
		t.Fatalf("GET /healthz over Unix socket failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET /healthz over socket status = %d, body = %s", resp.StatusCode, string(body))
	}
}

func TestSQLitePerConnectionPragmasAndMemoryPersistence(t *testing.T) {
	ctx := context.Background()
	store, err := OpenSQLiteStore(ctx, ":memory:", nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore(:memory:) failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	acmeCtx := ports.WithAccount(ctx, "acct_acme")
	if err := store.Repos().Bots.Put(acmeCtx, BotRecord{
		ID: "bot_mem_1", Name: "MemBot", Placement: "local", ApprovalMode: "balanced",
	}); err != nil {
		t.Fatalf("Put bot_mem_1: %v", err)
	}

	// Force database/sql to evict and close its pooled connection, then open a
	// brand-new replacement connection via sqliteConnector.Connect.
	store.DB().SetMaxIdleConns(0)
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, _ = store.DB().ExecContext(canceledCtx, `SELECT 1`)
	store.DB().SetMaxIdleConns(1)

	// Also explicitly open a fresh raw connection from the pool's connector.
	conn, err := store.DB().Conn(ctx)
	if err != nil {
		t.Fatalf("store.DB().Conn: %v", err)
	}
	var fk, busy int
	if err := conn.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		_ = conn.Close()
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&busy); err != nil {
		_ = conn.Close()
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	_ = conn.Close()

	if fk != 1 {
		t.Fatalf("PRAGMA foreign_keys = %d, want 1", fk)
	}
	if busy != 5000 {
		t.Fatalf("PRAGMA busy_timeout = %d, want 5000", busy)
	}

	got, err := store.Repos().Bots.Get(acmeCtx, "bot_mem_1")
	if err != nil || got.Name != "MemBot" {
		t.Fatalf("in-memory row lost after connection churn: got=%+v err=%v", got, err)
	}
}

func TestMacOSKeychainCodecAndStaleFallbackCleanup(t *testing.T) {
	samples := []string{
		`hugo_local_plain_0123456789abcdef`,
		`has "quotes" and \backslashes\ and 'single'`,
		"line1\nline2\r\n\ttabbed",
		"  leading and trailing spaces  ",
		"unicode-🔑-secret",
	}
	for _, sample := range samples {
		cmd, err := formatMacOSKeychainAddCommand(keychainServiceName, "hugod/install_token", sample)
		if err != nil {
			t.Fatalf("formatMacOSKeychainAddCommand(%q): %v", sample, err)
		}
		if strings.ContainsAny(cmd, `"'`+"\\") {
			t.Fatalf("security -i command must not contain quotes or backslashes: %q", cmd)
		}
		if !strings.Contains(cmd, " -X ") {
			t.Fatalf("security -i command must pass -X <hex>: %q", cmd)
		}
		if len(cmd) >= macOSSecurityMaxLineLen {
			t.Fatalf("security -i command exceeded %d-byte limit: len=%d", macOSSecurityMaxLineLen, len(cmd))
		}
		// Extract the hex argument and verify round-trip decoding.
		fields := strings.Fields(cmd)
		hexArg := fields[len(fields)-1]
		rawBytes, err := hex.DecodeString(hexArg)
		if err != nil {
			t.Fatalf("hex.DecodeString(%q): %v", hexArg, err)
		}
		if !strings.HasPrefix(string(rawBytes), macOSKeychainB64V2Prefix) {
			t.Fatalf("encoded payload missing %s header: %q", macOSKeychainB64V2Prefix, string(rawBytes))
		}
		decoded, err := decodeMacOSKeychainValue(string(rawBytes))
		if err != nil {
			t.Fatalf("decodeMacOSKeychainValue: %v", err)
		}
		if decoded != sample {
			t.Fatalf("round-trip mismatch: got %q, want %q", decoded, sample)
		}
	}

	// Truncated or corrupted b64v2 payloads must be rejected rather than silently decoded.
	validV2 := encodeMacOSKeychainValue("hugo_local_secret_with_integrity_check_0123456789")
	truncatedCases := []struct {
		name    string
		payload string
	}{
		{name: "truncated_base64_valid_len4", payload: validV2[:len(validV2)-4]},
		{name: "truncated_to_prefix", payload: "b64v2:49:0123456789abcdef:aHVn"},
		{name: "wrong_checksum", payload: "b64v2:5:0000000000000000:aGVsbG8"},
		{name: "wrong_length", payload: "b64v2:99:2cf24dba5fb0a30e:aGVsbG8"},
		{name: "missing_parts", payload: "b64v2:5:aGVsbG8"},
		{name: "short_checksum", payload: "b64v2:5:2cf24d:aGVsbG8"},
	}
	for _, tc := range truncatedCases {
		if got, err := decodeMacOSKeychainValue(tc.payload); err == nil {
			t.Fatalf("decodeMacOSKeychainValue(%s) unexpectedly succeeded with %q", tc.name, got)
		}
	}

	// Legacy b64v1 and raw (unprefixed) keychain values still decode cleanly.
	if v1, err := decodeMacOSKeychainValue("b64v1:aGVsbG8"); err != nil || v1 != "hello" {
		t.Fatalf("legacy b64v1 decode = (%q, %v), want hello", v1, err)
	}
	if legacy, err := decodeMacOSKeychainValue("hugo_local_legacy_raw\n"); err != nil || legacy != "hugo_local_legacy_raw" {
		t.Fatalf("legacy decode = (%q, %v), want hugo_local_legacy_raw", legacy, err)
	}

	// Unsafe service/key tokens with whitespace or control characters are rejected.
	if _, err := formatMacOSKeychainAddCommand(keychainServiceName, "bad\nkey", "val"); err == nil {
		t.Fatal("expected newline in key to be rejected")
	}

	// Oversized >2KB secret is rejected BEFORE invoking security -i so readline
	// never truncates at 4096 bytes, and KeychainStore cleans up any prior OS
	// keychain value when falling back to the 0600 file store so Get returns
	// the authoritative >2KB secret verbatim.
	oversized := "hugo_local_" + strings.Repeat("A1b2C3d4", 300) // 2411 bytes
	if _, err := formatMacOSKeychainAddCommand(keychainServiceName, "hugod/oversized", oversized); !errors.Is(err, errOSKeychainValueTooLarge) {
		t.Fatalf("formatMacOSKeychainAddCommand(>2KB) err = %v, want errOSKeychainValueTooLarge", err)
	}

	ctx := context.Background()
	oversizedDir := t.TempDir()
	limitBackend := &macOSLimitKeychainBackend{}
	limitStore := NewKeychainStore(oversizedDir, WithKeychainBackend(limitBackend))
	if err := limitStore.Put(ctx, "keychain:hugod/oversized", "hugo_local_small_prior_value"); err != nil {
		t.Fatalf("Put small prior secret failed: %v", err)
	}
	if err := limitStore.Put(ctx, "keychain:hugod/oversized", oversized); err != nil {
		t.Fatalf("Put >2KB secret fallback failed: %v", err)
	}
	if limitBackend.deleteCalls == 0 {
		t.Fatal("expected stale OS keychain entry to be deleted on fallback Put")
	}
	gotOversized, err := limitStore.Get(ctx, "keychain:hugod/oversized")
	if err != nil {
		t.Fatalf("Get >2KB secret failed: %v", err)
	}
	if gotOversized != oversized {
		t.Fatalf("Get >2KB secret returned len=%d (prefix=%q), want authoritative len=%d", len(gotOversized), gotOversized[:min(32, len(gotOversized))], len(oversized))
	}

	// Stale fallback file is removed when OS keychain backend Put succeeds.
	dataDir := t.TempDir()
	fallbackStore := NewKeychainStore(dataDir, WithKeychainBackend(&memoryKeychainBackend{
		getErr: errOSKeychainUnavailable,
		putErr: errOSKeychainUnavailable,
	}))
	if err := fallbackStore.Put(ctx, InstallTokenSecretRef, "hugo_local_stale_file_value"); err != nil {
		t.Fatalf("fallback Put failed: %v", err)
	}
	fallbackPath := fallbackStore.filePath("hugod/install_token")
	if _, err := os.Stat(fallbackPath); err != nil {
		t.Fatalf("expected fallback file at %s before OS Put: %v", fallbackPath, err)
	}

	memBackend := &memoryKeychainBackend{}
	osStore := NewKeychainStore(dataDir, WithKeychainBackend(memBackend))
	if err := osStore.Put(ctx, InstallTokenSecretRef, "hugo_local_fresh_os_value"); err != nil {
		t.Fatalf("OS backend Put failed: %v", err)
	}
	if _, err := os.Stat(fallbackPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale fallback file %s to be deleted after OS Put, stat err = %v", fallbackPath, err)
	}
}

func TestInMemoryAppDoesNotTouchHostKeychainOrHome(t *testing.T) {
	// Point HOME to an unwritable/nonexistent path and verify in-memory App
	// stays completely isolated without touching OS keychain or ~/.hugo.
	t.Setenv("HOME", filepath.Join(t.TempDir(), "nonexistent", "home"))
	ctx := context.Background()

	for _, tc := range []struct {
		name string
		cfg  Config
	}{
		{
			name: "memory_sqlite_dsn",
			cfg:  Config{SQLiteDSN: ":memory:", DisableTelemetry: true},
		},
		{
			name: "skip_sqlite",
			cfg:  Config{SkipSQLite: true, DisableTelemetry: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := New(ctx, tc.cfg)
			if err != nil {
				t.Fatalf("New(%s) failed: %v", tc.name, err)
			}
			defer func() { _ = a.Close(ctx) }()

			if _, ok := a.Secrets.(*memorySecrets); !ok {
				t.Fatalf("expected *memorySecrets for ephemeral %s app, got %T", tc.name, a.Secrets)
			}
			if !strings.HasPrefix(a.InstallToken(), InstallTokenPrefix) {
				t.Fatalf("expected generated install token, got %q", a.InstallToken())
			}
		})
	}
}

func TestCR042_StandaloneHugodDefaultsToNoOTLPExportWithoutCollectorWarnings(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_SDK_DISABLED", "")

	ctx := context.Background()
	a, err := New(ctx, Config{
		SQLiteDSN: ":memory:",
		Env:       "local",
	})
	if err != nil {
		t.Fatalf("New standalone hugod: %v", err)
	}
	defer func() { _ = a.Close(ctx) }()

	if a.Telemetry == nil || a.Telemetry.Instruments == nil || a.Logger == nil {
		t.Fatalf("expected initialized telemetry providers, instruments, and logger")
	}
	flushCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := a.Telemetry.ForceFlush(flushCtx); err != nil {
		t.Fatalf("ForceFlush: %v", err)
	}
	if got := a.Telemetry.DroppedExports(); got != 0 {
		t.Fatalf("DroppedExports=%d, want 0 for standalone hugod without OTLP endpoint", got)
	}
	if got := a.Telemetry.WarningsEmitted(); got != 0 {
		t.Fatalf("WarningsEmitted=%d, want 0 for standalone hugod without OTLP endpoint", got)
	}
}
