package gsm_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/secrets/gsm"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type memoryBackend struct {
	mu          sync.RWMutex
	values      map[string]string
	accessCalls atomic.Int64
	writeCalls  atomic.Int64
	accessErr   error
	writeErr    error
	onAccess    func()
}

func newMemoryBackend() *memoryBackend {
	return &memoryBackend{values: make(map[string]string)}
}

func (b *memoryBackend) key(project, secretID string) string {
	return project + "/" + secretID
}

func (b *memoryBackend) setDirect(project, secretID, val string) {
	b.mu.Lock()
	b.values[b.key(project, secretID)] = val
	b.mu.Unlock()
}

func (b *memoryBackend) AccessLatest(_ context.Context, project, secretID string) (string, error) {
	b.accessCalls.Add(1)
	if b.onAccess != nil {
		b.onAccess()
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.accessErr != nil {
		return "", b.accessErr
	}
	val, ok := b.values[b.key(project, secretID)]
	if !ok {
		return "", ports.ErrNotFound
	}
	return val, nil
}

func (b *memoryBackend) AddVersion(_ context.Context, project, secretID, payload string) error {
	b.writeCalls.Add(1)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.writeErr != nil {
		return b.writeErr
	}
	b.values[b.key(project, secretID)] = payload
	return nil
}

// fakeGSMServer mimics the Google Cloud Secret Manager v1 REST API over httptest.
type fakeGSMServer struct {
	mu          sync.RWMutex
	shells      map[string]bool
	versions    map[string][]string
	token       string
	tamperCRC   bool
	forceStatus int
	createRace  bool
}

func newFakeGSMServer(token string) (*fakeGSMServer, *httptest.Server) {
	f := &fakeGSMServer{
		shells:   make(map[string]bool),
		versions: make(map[string][]string),
		token:    token,
	}
	crcTable := crc32.MakeTable(crc32.Castagnoli)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.token != "" && r.Header.Get("Authorization") != "Bearer "+f.token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		f.mu.RLock()
		forced := f.forceStatus
		f.mu.RUnlock()
		if forced != 0 {
			http.Error(w, "forced error", forced)
			return
		}

		// POST /v1/projects/{project}/secrets?secretId={id}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/secrets") {
			secretID := r.URL.Query().Get("secretId")
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if len(parts) != 4 || secretID == "" {
				http.Error(w, "bad path", http.StatusBadRequest)
				return
			}
			k := parts[2] + "/" + secretID
			f.mu.Lock()
			already := f.shells[k]
			race := f.createRace
			f.shells[k] = true
			f.mu.Unlock()
			if already || race {
				w.WriteHeader(http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"name":"projects/` + parts[2] + `/secrets/` + secretID + `"}`))
			return
		}

		// POST /v1/projects/{project}/secrets/{id}:addVersion
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":addVersion") {
			trimmed := strings.TrimSuffix(strings.Trim(r.URL.Path, "/"), ":addVersion")
			parts := strings.Split(trimmed, "/")
			if len(parts) != 5 {
				http.Error(w, "bad path", http.StatusBadRequest)
				return
			}
			k := parts[2] + "/" + parts[4]
			f.mu.RLock()
			exists := f.shells[k]
			f.mu.RUnlock()
			if !exists {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			var body struct {
				Payload struct {
					Data       string `json:"data"`
					DataCRC32C string `json:"dataCrc32c"`
				} `json:"payload"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			raw, err := base64.StdEncoding.DecodeString(body.Payload.Data)
			if err != nil {
				http.Error(w, "bad base64", http.StatusBadRequest)
				return
			}
			if body.Payload.DataCRC32C != "" {
				got := strconv.FormatInt(int64(crc32.Checksum(raw, crcTable)), 10)
				if got != body.Payload.DataCRC32C {
					http.Error(w, "crc mismatch", http.StatusBadRequest)
					return
				}
			}
			f.mu.Lock()
			f.versions[k] = append(f.versions[k], string(raw))
			verNum := len(f.versions[k])
			f.mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, `{"name":"projects/%s/secrets/%s/versions/%d"}`, parts[2], parts[4], verNum)
			return
		}

		// GET /v1/projects/{project}/secrets/{id}/versions/latest:access
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/versions/latest:access") {
			trimmed := strings.TrimSuffix(strings.Trim(r.URL.Path, "/"), "/versions/latest:access")
			parts := strings.Split(trimmed, "/")
			if len(parts) != 5 {
				http.Error(w, "bad path", http.StatusBadRequest)
				return
			}
			k := parts[2] + "/" + parts[4]
			f.mu.RLock()
			vers := f.versions[k]
			tamper := f.tamperCRC
			f.mu.RUnlock()
			if len(vers) == 0 {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			latest := vers[len(vers)-1]
			crc := int64(crc32.Checksum([]byte(latest), crcTable))
			if tamper {
				crc++
			}
			resp := map[string]any{
				"name": fmt.Sprintf("projects/%s/secrets/%s/versions/%d", parts[2], parts[4], len(vers)),
				"payload": map[string]any{
					"data":       base64.StdEncoding.EncodeToString([]byte(latest)),
					"dataCrc32c": strconv.FormatInt(crc, 10),
				},
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		http.Error(w, "not found", http.StatusNotFound)
	}))

	return f, srv
}

func TestAC3_GSMConformanceSuite(t *testing.T) {
	t.Run("MemoryBackend", func(t *testing.T) {
		conformance.RunSecretsSuite(t, func(t *testing.T) ports.Secrets {
			t.Helper()
			s, err := gsm.New(gsm.Config{
				Project: "hugo-test-proj",
				Backend: newMemoryBackend(),
				Clock:   fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)),
			})
			if err != nil {
				t.Fatalf("gsm.New: %v", err)
			}
			return s
		})
	})

	t.Run("HTTPBackend", func(t *testing.T) {
		conformance.RunSecretsSuite(t, func(t *testing.T) ports.Secrets {
			t.Helper()
			_, srv := newFakeGSMServer("test-bearer-token")
			t.Cleanup(srv.Close)

			hb := gsm.NewHTTPBackend(gsm.HTTPBackendConfig{
				Endpoint:   srv.URL,
				HTTPClient: srv.Client(),
				TokenSource: func(context.Context) (string, error) {
					return "test-bearer-token", nil
				},
			})
			s, err := gsm.New(gsm.Config{
				Project: "hugo-test-proj",
				Backend: hb,
				Clock:   fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)),
			})
			if err != nil {
				t.Fatalf("gsm.New: %v", err)
			}
			return s
		})
	})
}

func TestAC3_GSMCacheHitAndFiveMinuteTTLExpiry(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	backend := newMemoryBackend()
	backend.setDirect("demo-proj", "hugo-session-signing-key", "ed25519-v1")

	store, err := gsm.New(gsm.Config{
		Project: "demo-proj",
		Backend: backend,
		Clock:   clk,
		SecretIDs: map[string]string{
			"SESSION_SIGNING_KEY": "hugo-session-signing-key",
		},
	})
	if err != nil {
		t.Fatalf("gsm.New: %v", err)
	}

	// First read misses cache and hits Secret Manager once.
	got, err := store.Get(ctx, "gsm:SESSION_SIGNING_KEY")
	if err != nil || got != "ed25519-v1" {
		t.Fatalf("initial Get: got=(%q, %v), want (%q, nil)", got, err, "ed25519-v1")
	}
	if calls := backend.accessCalls.Load(); calls != 1 {
		t.Fatalf("accessCalls after first Get: got %d, want 1", calls)
	}

	// Rotate out-of-band in Secret Manager; before 5m TTL expires, cache returns v1 without calling backend.
	backend.setDirect("demo-proj", "hugo-session-signing-key", "ed25519-v2")
	clk.Advance(4*time.Minute + 59*time.Second)

	got, err = store.Get(ctx, "gsm:SESSION_SIGNING_KEY")
	if err != nil || got != "ed25519-v1" {
		t.Fatalf("cached Get at +4m59s: got=(%q, %v), want (%q, nil)", got, err, "ed25519-v1")
	}
	if calls := backend.accessCalls.Load(); calls != 1 {
		t.Fatalf("accessCalls during TTL hit: got %d, want 1", calls)
	}

	// Advance 1s to exact 5m TTL boundary: cache expires and fetches rotated v2.
	clk.Advance(1 * time.Second)
	got, err = store.Get(ctx, "gsm:SESSION_SIGNING_KEY")
	if err != nil || got != "ed25519-v2" {
		t.Fatalf("expired Get at +5m00s: got=(%q, %v), want (%q, nil)", got, err, "ed25519-v2")
	}
	if calls := backend.accessCalls.Load(); calls != 2 {
		t.Fatalf("accessCalls after TTL expiry: got %d, want 2", calls)
	}

	// Put immediately updates the cache so subsequent Get sees v3 with 0 extra backend reads.
	if err := store.Put(ctx, "gsm:SESSION_SIGNING_KEY", "ed25519-v3"); err != nil {
		t.Fatalf("Put v3: %v", err)
	}
	got, err = store.Get(ctx, "gsm:SESSION_SIGNING_KEY")
	if err != nil || got != "ed25519-v3" {
		t.Fatalf("Get after Put: got=(%q, %v), want (%q, nil)", got, err, "ed25519-v3")
	}
	if calls := backend.accessCalls.Load(); calls != 2 {
		t.Fatalf("accessCalls after Put+Get: got %d, want 2", calls)
	}

	// Invalidate forces a fresh backend read.
	backend.setDirect("demo-proj", "hugo-session-signing-key", "ed25519-v4")
	store.Invalidate("gsm:SESSION_SIGNING_KEY")
	got, err = store.Get(ctx, "gsm:SESSION_SIGNING_KEY")
	if err != nil || got != "ed25519-v4" {
		t.Fatalf("Get after Invalidate: got=(%q, %v), want (%q, nil)", got, err, "ed25519-v4")
	}
	if calls := backend.accessCalls.Load(); calls != 3 {
		t.Fatalf("accessCalls after Invalidate: got %d, want 3", calls)
	}

	// ErrNotFound must not be negatively cached.
	if _, err := store.Get(ctx, "gsm:NEW_SECRET"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get missing secret: want ErrNotFound, got %v", err)
	}
	backend.setDirect("demo-proj", "NEW_SECRET", "fresh-value")
	got, err = store.Get(ctx, "gsm:NEW_SECRET")
	if err != nil || got != "fresh-value" {
		t.Fatalf("Get after secret creation: got=(%q, %v), want (%q, nil)", got, err, "fresh-value")
	}
}

func TestGSMConcurrentGetPutAndStaleFlightProtection(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	backend := newMemoryBackend()
	backend.setDirect("demo-proj", "RACE_KEY", "stale-v1")
	backend.onAccess = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}

	store, err := gsm.New(gsm.Config{
		Project: "demo-proj",
		Backend: backend,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("gsm.New: %v", err)
	}

	// Start a slow Get that reads stale-v1 before a concurrent Put writes fresh-v2.
	getDone := make(chan string, 1)
	go func() {
		v, _ := store.Get(ctx, "gsm:RACE_KEY")
		getDone <- v
	}()

	<-entered
	if err := store.Put(ctx, "gsm:RACE_KEY", "fresh-v2"); err != nil {
		t.Fatalf("concurrent Put: %v", err)
	}
	close(release)
	<-getDone

	// Subsequent Get must return fresh-v2, never overwritten by the older in-flight Get.
	got, err := store.Get(ctx, "gsm:RACE_KEY")
	if err != nil || got != "fresh-v2" {
		t.Fatalf("Get after stale in-flight read: got=(%q, %v), want (%q, nil)", got, err, "fresh-v2")
	}

	// Parallel reader/writer stress test for -race.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ref := fmt.Sprintf("gsm:KEY_%d", id%4)
			for j := 0; j < 20; j++ {
				_ = store.Put(ctx, ref, fmt.Sprintf("val-%d-%d", id, j))
				_, _ = store.Get(ctx, ref)
			}
		}(i)
	}
	wg.Wait()
}

func TestGSMValidationStrictSchemeAndErrorSanitization(t *testing.T) {
	if _, err := gsm.New(gsm.Config{Project: ""}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("New with empty project: want ErrInvalidInput, got %v", err)
	}

	backend := newMemoryBackend()
	store, err := gsm.New(gsm.Config{
		Project:      "demo-proj",
		Backend:      backend,
		StrictScheme: true,
	})
	if err != nil {
		t.Fatalf("gsm.New: %v", err)
	}

	ctx := context.Background()
	if _, err := store.Get(ctx, "env:DATABASE_URL"); !errors.Is(err, ports.ErrInvalidSecretRef) {
		t.Fatalf("StrictScheme Get env: want ErrInvalidSecretRef, got %v", err)
	}
	if err := store.Put(ctx, "keychain:mcp/token", "top-secret-value"); !errors.Is(err, ports.ErrInvalidSecretRef) {
		t.Fatalf("StrictScheme Put keychain: want ErrInvalidSecretRef, got %v", err)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.Get(cancelCtx, "gsm:DATABASE_URL"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Get: want context.Canceled, got %v", err)
	}
	if err := store.Put(cancelCtx, "gsm:DATABASE_URL", "secret"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Put: want context.Canceled, got %v", err)
	}

	// Verify HTTPBackend never leaks secret payloads or bearer tokens on errors and verifies CRC32C.
	fakeSrv, srv := newFakeGSMServer("bearer-secret-token-xyz")
	defer srv.Close()

	var metaCalls atomic.Int64
	metaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		metaCalls.Add(1)
		if r.Header.Get("Metadata-Flavor") != "Google" {
			http.Error(w, "missing flavor", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"bearer-secret-token-xyz","expires_in":3600}`))
	}))
	defer metaSrv.Close()

	clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	hb := gsm.NewHTTPBackend(gsm.HTTPBackendConfig{
		Endpoint:         srv.URL,
		HTTPClient:       srv.Client(),
		MetadataTokenURL: metaSrv.URL,
		Clock:            clk,
	})
	httpStore, err := gsm.New(gsm.Config{
		Project: "demo-proj",
		Backend: hb,
		Clock:   clk,
		TTL:     -1, // disable cache to test HTTP round trips directly
	})
	if err != nil {
		t.Fatalf("gsm.New http: %v", err)
	}

	// Simulate create race (409 on create) and confirm Put still succeeds.
	fakeSrv.mu.Lock()
	fakeSrv.createRace = true
	fakeSrv.mu.Unlock()
	if err := httpStore.Put(ctx, "gsm:RACE_CREATE", "super-secret-payload-777"); err != nil {
		t.Fatalf("Put with 409 create race: %v", err)
	}
	got, err := httpStore.Get(ctx, "gsm:RACE_CREATE")
	if err != nil || got != "super-secret-payload-777" {
		t.Fatalf("Get after Put: got=(%q, %v)", got, err)
	}
	if metaCalls.Load() != 1 {
		t.Fatalf("metadata token should be cached: got %d calls, want 1", metaCalls.Load())
	}

	// Tampered CRC32C must fail closed.
	fakeSrv.mu.Lock()
	fakeSrv.tamperCRC = true
	fakeSrv.mu.Unlock()
	if _, err := httpStore.Get(ctx, "gsm:RACE_CREATE"); err == nil {
		t.Fatalf("expected CRC32C mismatch error")
	}

	// Server 500 on Put must never echo secret value or bearer token.
	fakeSrv.mu.Lock()
	fakeSrv.tamperCRC = false
	fakeSrv.forceStatus = http.StatusInternalServerError
	fakeSrv.mu.Unlock()
	const sentinel = "never-leak-this-secret-value-888"
	err = httpStore.Put(ctx, "gsm:FAIL_WRITE", sentinel)
	if err == nil {
		t.Fatalf("expected error on 500")
	}
	if strings.Contains(err.Error(), sentinel) || strings.Contains(err.Error(), "bearer-secret-token-xyz") {
		t.Fatalf("error leaked secret or token: %v", err)
	}
}

func TestGSMStore_ResourcePathSecretRef(t *testing.T) {
	ctx := context.Background()
	backend := newMemoryBackend()
	backend.setDirect("hugo-517401", "hugo-google-oidc-client-secret", "GOCSPX-real-test-secret")
	backend.setDirect("hugo-517401", "hugo-google-oidc-client-id", "358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com")

	store, err := gsm.New(gsm.Config{
		Project: "default-proj",
		Backend: backend,
	})
	if err != nil {
		t.Fatalf("gsm.New: %v", err)
	}

	gotSecret, err := store.Get(ctx, "gsm:projects/hugo-517401/secrets/hugo-google-oidc-client-secret/versions/latest")
	if err != nil || gotSecret != "GOCSPX-real-test-secret" {
		t.Fatalf("Get resource path secret = (%q, %v), want GOCSPX-real-test-secret", gotSecret, err)
	}

	gotID, err := store.Get(ctx, "gsm:projects/hugo-517401/secrets/hugo-google-oidc-client-id")
	if err != nil || gotID != "358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com" {
		t.Fatalf("Get resource path client_id = (%q, %v)", gotID, err)
	}
}

func TestGSMStore_PinnedVersionRejectedAndCanonicalCacheSharing(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	backend := newMemoryBackend()
	backend.setDirect("default-proj", "hugo-foo", "v1-secret")
	backend.setDirect("other-proj", "hugo-foo", "other-proj-secret")

	store, err := gsm.New(gsm.Config{
		Project: "default-proj",
		Backend: backend,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("gsm.New: %v", err)
	}

	// 1. Pinned non-latest versions and malformed resource paths must fail closed
	//    with ErrInvalidSecretRef and zero backend requests.
	badRefs := []string{
		"gsm:projects/default-proj/secrets/hugo-foo/versions/1",
		"gsm:projects/default-proj/secrets/hugo-foo/versions/42",
		"gsm:projects/default-proj/secrets/hugo-foo/versions/",
		"gsm:projects/default-proj/secrets/hugo-foo/versions",
		"gsm:projects//secrets/hugo-foo",
		"gsm:projects/default-proj/secrets/",
	}
	for _, ref := range badRefs {
		if _, err := store.Get(ctx, ref); !errors.Is(err, ports.ErrInvalidSecretRef) {
			t.Errorf("Get(%q): err=%v, want ErrInvalidSecretRef", ref, err)
		}
		if err := store.Put(ctx, ref, "should-not-write"); !errors.Is(err, ports.ErrInvalidSecretRef) {
			t.Errorf("Put(%q): err=%v, want ErrInvalidSecretRef", ref, err)
		}
	}
	if calls := backend.accessCalls.Load(); calls != 0 {
		t.Fatalf("expected 0 backend reads for invalid refs, got %d", calls)
	}
	if writes := backend.writeCalls.Load(); writes != 0 {
		t.Fatalf("expected 0 backend writes for invalid refs, got %d", writes)
	}

	// 2. Canonical cache key sharing: short ref and full /versions/latest ref for
	//    the same (project, secretID) share one cache entry across Get/Put/Invalidate.
	got, err := store.Get(ctx, "gsm:hugo-foo")
	if err != nil || got != "v1-secret" {
		t.Fatalf("Get short ref = (%q, %v), want v1-secret", got, err)
	}
	if calls := backend.accessCalls.Load(); calls != 1 {
		t.Fatalf("accessCalls after initial Get = %d, want 1", calls)
	}

	for _, alias := range []string{
		"gsm:projects/default-proj/secrets/hugo-foo",
		"gsm:projects/default-proj/secrets/hugo-foo/versions/latest",
	} {
		got, err = store.Get(ctx, alias)
		if err != nil || got != "v1-secret" {
			t.Fatalf("Get(%q) = (%q, %v), want cached v1-secret", alias, got, err)
		}
	}
	if calls := backend.accessCalls.Load(); calls != 1 {
		t.Fatalf("expected canonical cache hits across short and full refs, accessCalls = %d want 1", calls)
	}

	// Different project with same secretID must NOT collide in cache.
	gotOther, err := store.Get(ctx, "gsm:projects/other-proj/secrets/hugo-foo/versions/latest")
	if err != nil || gotOther != "other-proj-secret" {
		t.Fatalf("Get other-proj = (%q, %v), want other-proj-secret", gotOther, err)
	}
	if calls := backend.accessCalls.Load(); calls != 2 {
		t.Fatalf("accessCalls after other-proj Get = %d, want 2", calls)
	}

	// Put via full resource path updates cache observed by short ref with 0 extra reads.
	if err := store.Put(ctx, "gsm:projects/default-proj/secrets/hugo-foo/versions/latest", "v2-secret"); err != nil {
		t.Fatalf("Put full resource path: %v", err)
	}
	got, err = store.Get(ctx, "gsm:hugo-foo")
	if err != nil || got != "v2-secret" {
		t.Fatalf("Get short ref after Put via full path = (%q, %v), want v2-secret", got, err)
	}
	if calls := backend.accessCalls.Load(); calls != 2 {
		t.Fatalf("accessCalls after Put+Get = %d, want 2", calls)
	}

	// Invalidate via short ref evicts cache entry for full resource path.
	backend.setDirect("default-proj", "hugo-foo", "v3-secret")
	store.Invalidate("gsm:hugo-foo")
	got, err = store.Get(ctx, "gsm:projects/default-proj/secrets/hugo-foo/versions/latest")
	if err != nil || got != "v3-secret" {
		t.Fatalf("Get full path after Invalidate short ref = (%q, %v), want v3-secret", got, err)
	}
	if calls := backend.accessCalls.Load(); calls != 3 {
		t.Fatalf("accessCalls after Invalidate = %d, want 3", calls)
	}
}
