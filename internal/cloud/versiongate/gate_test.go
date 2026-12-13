package versiongate_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"

	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/versiongate"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/seed"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	prodcapfake "github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
)

func boolPtr(v bool) *bool { return &v }

// countingPolicyStore wraps MemoryVersionPolicyStore to count GetPolicy calls
// and optionally inject transient errors.
type countingPolicyStore struct {
	*prodcapfake.MemoryVersionPolicyStore
	getCalls atomic.Int64
	failNext atomic.Bool
}

func (s *countingPolicyStore) GetPolicy(ctx context.Context, platform prodcap.Platform) (prodcap.ClientVersionPolicy, error) {
	s.getCalls.Add(1)
	if s.failNext.Swap(false) {
		return prodcap.ClientVersionPolicy{}, errors.New("transient db timeout")
	}
	return s.MemoryVersionPolicyStore.GetPolicy(ctx, platform)
}

// staticVerifier verifies a single device's Ed25519 signature over the tunnel
// handshake transcript (nonce || device_id || server_name).
type staticVerifier struct {
	devices map[string]struct {
		accountID string
		pub       ed25519.PublicKey
	}
}

func (v *staticVerifier) Verify(_ context.Context, nonce []byte, deviceID, serverName string, sig []byte) (authdevices.VerifiedDevice, error) {
	d, ok := v.devices[deviceID]
	if !ok {
		return authdevices.VerifiedDevice{}, ports.ErrNotFound
	}
	var transcript []byte
	transcript = append(transcript, nonce...)
	transcript = append(transcript, []byte(deviceID)...)
	transcript = append(transcript, []byte(serverName)...)
	if !ed25519.Verify(d.pub, transcript, sig) {
		return authdevices.VerifiedDevice{}, errors.New("bad signature")
	}
	return authdevices.VerifiedDevice{
		DeviceID:  deviceID,
		AccountID: d.accountID,
		Name:      "test-device",
		Kind:      "web",
	}, nil
}

func dialTunnelWS(t *testing.T, wsURL string, priv ed25519.PrivateKey, deviceID string, platform prodcap.Platform, version string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	headers := http.Header{}
	if version != "" {
		headers.Set(versiongate.HeaderClientVersion, version)
	}
	if platform != "" {
		headers.Set(versiongate.HeaderClientPlatform, string(platform))
	}

	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{tunnelhub.Subprotocol},
		HTTPHeader:   headers,
	})
	if err != nil {
		return nil, resp, err
	}

	// Read ChallengeFrame.
	_, rawChallenge, err := ws.Read(ctx)
	if err != nil {
		_ = ws.CloseNow()
		return nil, resp, err
	}
	var ch tunnelhub.ChallengeFrame
	if err := json.Unmarshal(rawChallenge, &ch); err != nil {
		_ = ws.CloseNow()
		return nil, resp, err
	}
	nonce, err := base64.StdEncoding.DecodeString(ch.Nonce)
	if err != nil {
		_ = ws.CloseNow()
		return nil, resp, err
	}

	var transcript []byte
	transcript = append(transcript, nonce...)
	transcript = append(transcript, []byte(deviceID)...)
	transcript = append(transcript, []byte(ch.ServerName)...)
	sig := ed25519.Sign(priv, transcript)

	auth := tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  deviceID,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Version:   version,
		Platform:  string(platform),
	}
	authBytes, _ := json.Marshal(auth)
	if err := ws.Write(ctx, websocket.MessageText, authBytes); err != nil {
		_ = ws.CloseNow()
		return nil, resp, err
	}

	// Read ReadyFrame (or close error if rejected).
	_, rawReady, err := ws.Read(ctx)
	if err != nil {
		_ = ws.CloseNow()
		return nil, resp, err
	}
	var ready tunnelhub.ReadyFrame
	if err := json.Unmarshal(rawReady, &ready); err != nil || ready.Type != "ready" {
		_ = ws.CloseNow()
		return nil, resp, fmt.Errorf("unexpected ready frame: %s", string(rawReady))
	}
	return ws, resp, nil
}

// TestAC1_ForceUpdate426AuthenticatedUnauthenticatedAndWS4426 proves AC-1:
// When min_supported_version for web is raised above X-Hugo-Client-Version,
// BOTH authenticated and unauthenticated API calls return HTTP 426 with
// application/problem+json and code HUGO_FORCE_UPDATE_REQUIRED, active WS
// clients immediately receive close code 4426, cache invalidates immediately
// on operator PUT (without waiting 15s TTL), and client.update.required is
// emitted on ports.Bus.
func TestAC1_ForceUpdate426AuthenticatedUnauthenticatedAndWS4426(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	store := &countingPolicyStore{MemoryVersionPolicyStore: prodcapfake.NewVersionPolicyStore(clk)}
	bus := fakes.NewMemoryBus(clk)

	if err := store.UpsertPolicy(ctx, prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformWeb,
		MinSupportedVersion: "0.1.0",
		RecommendedVersion:  "0.1.0",
		ForceUpdate:         false,
		UpdateURL:           "https://hugo.localtest.me/update/web",
		ReleaseNotesURL:     "https://hugo.localtest.me/releases/0.1.0",
		Message:             "Initial web release",
		UpdatedBy:           "seed",
		UpdatedAt:           clk.Now(),
	}); err != nil {
		t.Fatalf("seed web policy: %v", err)
	}

	// Set up a real TUN-HUB instance backed by a hub-side versiongate.Gate,
	// connected to the API-side gate over the shared ports.Bus.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	verifier := &staticVerifier{
		devices: map[string]struct {
			accountID string
			pub       ed25519.PublicKey
		}{
			"dev-web-1": {accountID: "acct-acme", pub: pub},
		},
	}

	hubGate := versiongate.New(versiongate.Config{
		Store:    store,
		Bus:      bus,
		Clock:    clk,
		CacheTTL: 15 * time.Second,
		Env:      "prod",
		Enforce:  boolPtr(true),
	})
	hub := tunnelhub.New(tunnelhub.Config{
		Verifier:    verifier,
		VersionGate: hubGate,
		Bus:         bus,
		Clock:       clk,
		ServerName:  "hugo.localtest.me",
	})
	defer func() { _ = hub.Close() }()

	// Wire hubGate's Evictor to the real hub and start its cross-replica Bus listener.
	hubGateWithEvict := versiongate.New(versiongate.Config{
		Store:    store,
		Bus:      bus,
		Evictor:  hub,
		Clock:    clk,
		CacheTTL: 15 * time.Second,
		Env:      "prod",
		Enforce:  boolPtr(true),
	})
	hub.SetVersionGate(hubGateWithEvict)

	busCtx, cancelBus := context.WithCancel(ctx)
	defer cancelBus()
	busDone := make(chan error, 1)
	go func() {
		busDone <- hubGateWithEvict.RunBusListener(busCtx)
	}()
	// Wait briefly for bus subscription to register.
	time.Sleep(25 * time.Millisecond)

	// Start real HTTP WebSocket hub server.
	hubSrv := httptest.NewServer(hub)
	defer hubSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(hubSrv.URL, "http")

	// Connect an active web WS client at 0.1.5 (currently compliant against min 0.1.0).
	ws, _, err := dialTunnelWS(t, wsURL, priv, "dev-web-1", prodcap.PlatformWeb, "0.1.5")
	if err != nil {
		t.Fatalf("dial compliant WS client: %v", err)
	}
	defer func() { _ = ws.CloseNow() }()

	// Subscribe to client.update.required events.
	updateSub, err := bus.Subscribe(ctx, versiongate.EventTypeClientUpdateRequired)
	if err != nil {
		t.Fatalf("subscribe client.update.required: %v", err)
	}
	defer func() { _ = updateSub.Unsubscribe() }()

	// Build API router with versiongate middleware running BEFORE auth middleware
	// and a real operator PUT /api/v1/admin/client-version-policies/{platform} route.
	apiGate := versiongate.New(versiongate.Config{
		Store:    store,
		Bus:      bus,
		Clock:    clk,
		CacheTTL: 15 * time.Second,
		Env:      "prod",
		Enforce:  boolPtr(true),
	})

	r := chi.NewRouter()
	r.Use(apiGate.Middleware())
	r.Put("/api/v1/admin/client-version-policies/{platform}", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			MinSupportedVersion string `json:"min_supported_version"`
			RecommendedVersion  string `json:"recommended_version"`
			ForceUpdate         bool   `json:"force_update"`
			UpdateURL           string `json:"update_url"`
			Message             string `json:"message"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		plat := prodcap.Platform(chi.URLParam(req, "platform"))
		if err := store.UpsertPolicy(req.Context(), prodcap.ClientVersionPolicy{
			Platform:            plat,
			MinSupportedVersion: body.MinSupportedVersion,
			RecommendedVersion:  body.RecommendedVersion,
			ForceUpdate:         body.ForceUpdate,
			UpdateURL:           body.UpdateURL,
			Message:             body.Message,
			UpdatedBy:           "operator@hugo.test",
			UpdatedAt:           clk.Now(),
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	// Authenticated route (would return 401 without Authorization header if versiongate didn't run first).
	r.Get("/api/v1/bots", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") == "" {
			httpx.ErrorContext(w, req.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("auth required"))
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	// Unauthenticated public route (not exempt from version gate).
	r.Get("/api/v1/registry/plugins", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Warm cache: 0.1.5 currently passes (min is 0.1.0).
	reqWarm := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqWarm.Header.Set("Authorization", "Bearer valid")
	reqWarm.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqWarm.Header.Set(versiongate.HeaderClientVersion, "0.1.5")
	recWarm := httptest.NewRecorder()
	r.ServeHTTP(recWarm, reqWarm)
	if recWarm.Code != http.StatusOK {
		t.Fatalf("warm compliant request status = %d, want 200", recWarm.Code)
	}

	// Operator raises min_supported_version for web to 0.2.0 via PUT (clock does NOT advance!).
	putPayload := `{"min_supported_version":"0.2.0","recommended_version":"0.2.1","force_update":true,"update_url":"https://hugo.localtest.me/update/web","message":"Critical security update required"}`
	reqPut := httptest.NewRequest(http.MethodPut, "/api/v1/admin/client-version-policies/web", strings.NewReader(putPayload))
	reqPut.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqPut.Header.Set(versiongate.HeaderClientVersion, "0.1.5") // even outdated operator browser succeeds!
	recPut := httptest.NewRecorder()
	r.ServeHTTP(recPut, reqPut)
	if recPut.Code != http.StatusOK {
		t.Fatalf("operator PUT status = %d, want 200", recPut.Code)
	}

	// 1. Authenticated API call with outdated 0.1.5 immediately gets HTTP 426 (no 15s wait!).
	reqAuth := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqAuth.Header.Set("Authorization", "Bearer valid")
	reqAuth.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqAuth.Header.Set(versiongate.HeaderClientVersion, "0.1.5")
	recAuth := httptest.NewRecorder()
	r.ServeHTTP(recAuth, reqAuth)
	assertForceUpdate426(t, recAuth, "0.1.5", "0.2.1", "https://hugo.localtest.me/update/web", "Critical security update required")

	// 2. Unauthenticated API call on protected endpoint with outdated 0.1.5 ALSO gets HTTP 426 (not 401!).
	reqUnauthProtected := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqUnauthProtected.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqUnauthProtected.Header.Set(versiongate.HeaderClientVersion, "0.1.5")
	recUnauthProtected := httptest.NewRecorder()
	r.ServeHTTP(recUnauthProtected, reqUnauthProtected)
	assertForceUpdate426(t, recUnauthProtected, "0.1.5", "0.2.1", "https://hugo.localtest.me/update/web", "Critical security update required")

	// 3. Unauthenticated API call on non-exempt public endpoint with outdated 0.1.5 gets HTTP 426.
	reqUnauthPublic := httptest.NewRequest(http.MethodGet, "/api/v1/registry/plugins", nil)
	reqUnauthPublic.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqUnauthPublic.Header.Set(versiongate.HeaderClientVersion, "0.1.5")
	recUnauthPublic := httptest.NewRecorder()
	r.ServeHTTP(recUnauthPublic, reqUnauthPublic)
	assertForceUpdate426(t, recUnauthPublic, "0.1.5", "0.2.1", "https://hugo.localtest.me/update/web", "Critical security update required")

	// 4. Active WS client at 0.1.5 immediately receives close code 4426 via Bus fan-out.
	readCtx, cancelRead := context.WithTimeout(ctx, 3*time.Second)
	defer cancelRead()
	_, _, wsErr := ws.Read(readCtx)
	if wsErr == nil {
		t.Fatalf("expected active WS client to be closed with 4426")
	}
	if got := websocket.CloseStatus(wsErr); got != versiongate.CloseCodeForceUpdate {
		t.Fatalf("active WS close code = %d, want 4426 (err=%v)", got, wsErr)
	}

	// 5. Verify client.update.required events were emitted on ports.Bus for both HTTP and WS.
	var sawHTTP, sawWS bool
	deadline := time.After(2 * time.Second)
	for !(sawHTTP && sawWS) {
		select {
		case msg := <-updateSub.Messages():
			var evt versiongate.ClientUpdateRequiredEvent
			if err := json.Unmarshal(msg.Payload, &evt); err != nil {
				t.Fatalf("decode client.update.required: %v", err)
			}
			if evt.Type != versiongate.EventTypeClientUpdateRequired {
				t.Fatalf("event type = %q, want %q", evt.Type, versiongate.EventTypeClientUpdateRequired)
			}
			if evt.Data.Platform == prodcap.PlatformWeb && evt.Data.MinSupportedVersion == "0.2.1" {
				if evt.Data.Transport == "http" {
					sawHTTP = true
				}
				if evt.Data.Transport == "ws" {
					sawWS = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for client.update.required events (sawHTTP=%v sawWS=%v)", sawHTTP, sawWS)
		}
	}

	cancelBus()
	if err := <-busDone; err != nil {
		t.Fatalf("RunBusListener returned error: %v", err)
	}
}

func assertForceUpdate426(t *testing.T, rec *httptest.ResponseRecorder, wantCurrent, wantMin, wantURL, wantMsg string) {
	t.Helper()
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("status = %d, want 426 (body=%s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
		t.Fatalf("Content-Type = %q, want %q", ct, httpx.ContentTypeProblemJSON)
	}
	var prob versiongate.ForceUpdateProblem
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 426 problem+json: %v (body=%s)", err, rec.Body.String())
	}
	if prob.Code != versiongate.CodeForceUpdateRequired {
		t.Fatalf("problem.code = %q, want %q", prob.Code, versiongate.CodeForceUpdateRequired)
	}
	if prob.Status != http.StatusUpgradeRequired {
		t.Fatalf("problem.status = %d, want 426", prob.Status)
	}
	if prob.MinSupportedVersion != wantMin {
		t.Fatalf("problem.min_supported_version = %q, want %q", prob.MinSupportedVersion, wantMin)
	}
	if prob.CurrentVersion != wantCurrent {
		t.Fatalf("problem.current_version = %q, want %q", prob.CurrentVersion, wantCurrent)
	}
	if prob.UpdateURL != wantURL {
		t.Fatalf("problem.update_url = %q, want %q", prob.UpdateURL, wantURL)
	}
	if prob.Message != wantMsg {
		t.Fatalf("problem.message = %q, want %q", prob.Message, wantMsg)
	}
}

// TestAC2_ExemptRoutesStay200WhenOutdated proves AC-2:
// /healthz, /api/v1/healthz, /api/v1/client/version-policy, and /api/v1/auth/logout
// remain 200 even when X-Hugo-Client-Version is strictly below min_supported_version,
// while path traversal attempts targeting those prefixes are rejected with 426.
func TestAC2_ExemptRoutesStay200WhenOutdated(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	store := prodcapfake.NewVersionPolicyStore(clk)
	if err := store.UpsertPolicy(ctx, prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformWeb,
		MinSupportedVersion: "9.9.9",
		RecommendedVersion:  "9.9.9",
		ForceUpdate:         true,
		UpdateURL:           "https://hugo.localtest.me/update/web",
		Message:             "Upgrade now",
		UpdatedBy:           "operator@hugo.test",
		UpdatedAt:           clk.Now(),
	}); err != nil {
		t.Fatalf("seed policy: %v", err)
	}

	gate := versiongate.New(versiongate.Config{
		Store:   store,
		Clock:   clk,
		Env:     "prod",
		Enforce: boolPtr(true),
	})

	r := chi.NewRouter()
	r.Use(gate.Middleware())
	okHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}
	r.Get("/healthz", okHandler)
	r.Get("/api/v1/healthz", okHandler)
	r.Get("/api/v1/client/version-policy", okHandler)
	r.Post("/api/v1/auth/logout", okHandler)
	r.Get("/api/v1/bots", okHandler)

	exempt := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/healthz"},
		{http.MethodGet, "/api/v1/healthz"},
		{http.MethodGet, "/api/v1/client/version-policy?platform=web"},
		{http.MethodPost, "/api/v1/auth/logout"},
	}
	for _, tc := range exempt {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set(versiongate.HeaderClientPlatform, "web")
		req.Header.Set(versiongate.HeaderClientVersion, "0.0.1")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s with outdated client returned %d, want 200 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Path traversal attempts must NEVER be treated as exempt.
	traversalPaths := []string{
		"/healthz/../api/v1/bots",
		"/api/v1/healthz/../bots",
		"/api/v1/admin/client-version-policies/../../bots",
		"/api/v1/admin/client-version-policies/%2e%2e/plans",
		"/api/v1/admin/client-version-policies/web/extra",
	}
	for _, p := range traversalPaths {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		if versiongate.IsExemptPath(req) {
			t.Fatalf("traversal path %q must NOT be exempt", p)
		}
	}
}

// TestAC3_CompliantClientsProceedWithSubMillisecondCache proves AC-3:
// Clients sending X-Hugo-Client-Version >= min_supported_version proceed
// normally with zero overhead (< 1ms cached lookup) and 15s TTL caching.
func TestAC3_CompliantClientsProceedWithSubMillisecondCache(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	store := &countingPolicyStore{MemoryVersionPolicyStore: prodcapfake.NewVersionPolicyStore(clk)}
	if err := store.UpsertPolicy(ctx, prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformWeb,
		MinSupportedVersion: "0.2.0",
		RecommendedVersion:  "0.3.0",
		ForceUpdate:         false,
		UpdateURL:           "https://hugo.localtest.me/update/web",
		UpdatedBy:           "operator@hugo.test",
		UpdatedAt:           clk.Now(),
	}); err != nil {
		t.Fatalf("seed policy: %v", err)
	}

	gate := versiongate.New(versiongate.Config{
		Store:    store,
		Clock:    clk,
		CacheTTL: 15 * time.Second,
		Env:      "prod",
		Enforce:  boolPtr(true),
	})

	handler := gate.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Test exact min version, soft-update recommended version, higher version, and 5-part HUGO version.
	for _, ver := range []string{"0.2.0", "0.2.5", "0.3.0", "0.2.0.42.a1b2c3d4e"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
		req.Header.Set(versiongate.HeaderClientPlatform, "web")
		req.Header.Set(versiongate.HeaderClientVersion, ver)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("compliant version %q status = %d, want 200", ver, rec.Code)
		}
	}

	// Only 1 backing store lookup should have occurred across all 4 calls.
	if got := store.getCalls.Load(); got != 1 {
		t.Fatalf("store GetPolicy calls during 15s TTL = %d, want 1", got)
	}

	// Benchmark 1,000 cached lookups: average MUST be well under 1ms.
	const iterations = 1000
	start := time.Now()
	for i := 0; i < iterations; i++ {
		eval, err := gate.Evaluate(ctx, prodcap.PlatformWeb, "0.3.0")
		if err != nil || eval.Status != prodcap.VersionOK {
			t.Fatalf("cached Evaluate(%d) = (%+v, %v), want VersionOK", i, eval, err)
		}
	}
	avg := time.Since(start) / iterations
	if avg >= time.Millisecond {
		t.Fatalf("cached lookup average latency = %v, want < 1ms", avg)
	}
	if got := store.getCalls.Load(); got != 1 {
		t.Fatalf("store GetPolicy calls after 1000 cached lookups = %d, want 1", got)
	}

	// Advance fake clock past 15s TTL -> next call refreshes cache once.
	clk.Advance(16 * time.Second)
	if _, err := gate.Evaluate(ctx, prodcap.PlatformWeb, "0.3.0"); err != nil {
		t.Fatalf("post-TTL Evaluate: %v", err)
	}
	if got := store.getCalls.Load(); got != 2 {
		t.Fatalf("store GetPolicy calls after TTL expiry = %d, want 2", got)
	}

	// Transient DB error fails open without poisoning cache.
	gate.Invalidate(prodcap.PlatformWeb)
	store.failNext.Store(true)
	reqErr := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqErr.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqErr.Header.Set(versiongate.HeaderClientVersion, "0.0.1")
	recErr := httptest.NewRecorder()
	handler.ServeHTTP(recErr, reqErr)
	if recErr.Code != http.StatusOK {
		t.Fatalf("transient store error should fail open, got %d", recErr.Code)
	}
}

// TestAC6_AdminPolicyRoutesAndMissingVersionHeaderNeverBlocked proves AC-6:
// /api/v1/admin/client-version-policies/* (platform:admin) and requests
// omitting X-Hugo-Client-Version (SSO/OAuth callbacks, webhooks, S2S) are
// never blocked by 426. Also verifies 0.0.0.0.dev local-only exemption and
// malformed version fail-closed behavior.
func TestAC6_AdminPolicyRoutesAndMissingVersionHeaderNeverBlocked(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	store := prodcapfake.NewVersionPolicyStore(clk)
	if err := store.UpsertPolicy(ctx, prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformWeb,
		MinSupportedVersion: "2.0.0",
		RecommendedVersion:  "2.0.0",
		ForceUpdate:         false,
		UpdateURL:           "https://hugo.localtest.me/update/web",
		Message:             "Upgrade web",
		UpdatedBy:           "operator@hugo.test",
		UpdatedAt:           clk.Now(),
	}); err != nil {
		t.Fatalf("seed policy: %v", err)
	}

	prodGate := versiongate.New(versiongate.Config{
		Store:   store,
		Clock:   clk,
		Env:     "prod",
		Enforce: boolPtr(true),
	})

	r := chi.NewRouter()
	r.Use(prodGate.Middleware())
	okHandler := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	r.Put("/api/v1/admin/client-version-policies/{platform}", okHandler)
	r.Get("/api/v1/admin/client-version-policies", okHandler)
	r.Get("/api/v1/auth/oidc/callback", okHandler)
	r.Post("/api/v1/webhooks/inbound", okHandler)
	r.Get("/api/v1/bots", okHandler)

	// 1. Operator admin policy routes stay unblocked even with severely outdated client header.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/api/v1/admin/client-version-policies/web"},
		{http.MethodPut, "/api/v1/admin/client-version-policies/hugod"},
		{http.MethodGet, "/api/v1/admin/client-version-policies"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set(versiongate.HeaderClientPlatform, "web")
		req.Header.Set(versiongate.HeaderClientVersion, "0.0.1")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s blocked with %d, want 200", tc.method, tc.path, rec.Code)
		}
	}

	// 2. Requests omitting X-Hugo-Client-Version (SSO/OAuth callbacks, webhooks, S2S) always pass through.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/auth/oidc/callback?code=abc"},
		{http.MethodPost, "/api/v1/webhooks/inbound"},
		{http.MethodGet, "/api/v1/bots"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("missing-header %s %s returned %d, want 200", tc.method, tc.path, rec.Code)
		}
	}

	// 3. 0.0.0.0.dev is exempt ONLY when env == "local" and force_update == false (VERSIONING.md V11).
	localGate := versiongate.New(versiongate.Config{
		Store:   store,
		Clock:   clk,
		Env:     "local",
		Enforce: boolPtr(true),
	})
	evalLocal, err := localGate.Evaluate(ctx, prodcap.PlatformWeb, "0.0.0.0.dev")
	if err != nil || evalLocal.Status != prodcap.VersionOK {
		t.Fatalf("0.0.0.0.dev in local with force_update=false = (%+v, %v), want VersionOK", evalLocal, err)
	}
	evalProd, err := prodGate.Evaluate(ctx, prodcap.PlatformWeb, "0.0.0.0.dev")
	if err != nil || evalProd.Status != prodcap.VersionUpdateRequired || !evalProd.ForceUpdate {
		t.Fatalf("0.0.0.0.dev in prod = (%+v, %v), want VersionUpdateRequired", evalProd, err)
	}

	// Raise force_update=true -> 0.0.0.0.dev is no longer exempt even in local!
	if err := store.UpsertPolicy(ctx, prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformWeb,
		MinSupportedVersion: "2.0.0",
		RecommendedVersion:  "2.0.0",
		ForceUpdate:         true,
		UpdateURL:           "https://hugo.localtest.me/update/web",
		UpdatedBy:           "operator@hugo.test",
		UpdatedAt:           clk.Now(),
	}); err != nil {
		t.Fatalf("upsert force_update=true: %v", err)
	}
	localGate.Invalidate(prodcap.PlatformWeb)
	evalLocalForced, err := localGate.Evaluate(ctx, prodcap.PlatformWeb, "0.0.0.0.dev")
	if err != nil || evalLocalForced.Status != prodcap.VersionUpdateRequired || !evalLocalForced.ForceUpdate {
		t.Fatalf("0.0.0.0.dev in local with force_update=true = (%+v, %v), want VersionUpdateRequired", evalLocalForced, err)
	}

	// 4. Malformed X-Hugo-Client-Version fails closed with HTTP 426.
	reqBad := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqBad.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqBad.Header.Set(versiongate.HeaderClientVersion, "not-a-semver")
	recBad := httptest.NewRecorder()
	r.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUpgradeRequired {
		t.Fatalf("malformed X-Hugo-Client-Version status = %d, want 426", recBad.Code)
	}
}

// TestAC4_WireAppAPIAndHubIntegration verifies WireApp registration on real
// hugo-cloud RoleAPI and RoleHub containers with prepended middleware and
// tunnel.version_gate wiring.
func TestAC4_WireAppAPIAndHubIntegration(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	store := prodcapfake.NewVersionPolicyStore(clk)
	if err := store.UpsertPolicy(ctx, prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformWeb,
		MinSupportedVersion: "1.0.0",
		RecommendedVersion:  "1.0.0",
		ForceUpdate:         true,
		UpdateURL:           "https://hugo.localtest.me/update/web",
		Message:             "Wired update required",
		UpdatedBy:           "operator@hugo.test",
		UpdatedAt:           clk.Now(),
	}); err != nil {
		t.Fatalf("seed policy: %v", err)
	}

	secrets := fakes.NewMemorySecrets(map[string]string{
		"env:HUGO_ENFORCE_CLIENT_VERSION":   "true",
		"env:HUGO_VERSION_POLICY_CACHE_TTL": "15s",
	})
	noExportOpts := app.WithTelemetryOptions(
		telemetry.WithEndpoint("http://127.0.0.1:1"),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithMetricInterval(time.Hour),
		telemetry.WithLogWriter(&bytes.Buffer{}),
		telemetry.WithWarningWriter(&bytes.Buffer{}),
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
	)

	apiApp, err := app.New(ctx, app.Config{
		Role: app.RoleAPI,
		Env:  "local",
	}, noExportOpts, app.WithClock(clk), app.WithSecrets(secrets), app.WithRegistrations(
		func(a *app.App) {
			a.Repos.Register(prodcapstore.RepoNameClientVersionPolicies, store)
		},
		versiongate.WireApp,
	))
	if err != nil {
		t.Fatalf("app.New(RoleAPI): %v", err)
	}
	defer func() { _ = apiApp.Close(context.Background()) }()

	// /healthz stays 200 even with outdated X-Hugo-Client-Version.
	reqH := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reqH.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqH.Header.Set(versiongate.HeaderClientVersion, "0.1.0")
	recH := httptest.NewRecorder()
	apiApp.Router.ServeHTTP(recH, reqH)
	if recH.Code != http.StatusOK {
		t.Fatalf("RoleAPI /healthz status = %d, want 200", recH.Code)
	}

	// Non-exempt API route gets HTTP 426 before PlannedMiddleware / authz.
	reqAPI := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqAPI.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqAPI.Header.Set(versiongate.HeaderClientVersion, "0.1.0")
	recAPI := httptest.NewRecorder()
	apiApp.Router.ServeHTTP(recAPI, reqAPI)
	assertForceUpdate426(t, recAPI, "0.1.0", "1.0.0", "https://hugo.localtest.me/update/web", "Wired update required")

	// RoleHub wires tunnel.version_gate onto a.Repos and tunnelhub.Hub.
	hubApp, err := app.New(ctx, app.Config{
		Role: app.RoleHub,
		Env:  "local",
	}, noExportOpts, app.WithClock(clk), app.WithSecrets(secrets), app.WithRegistrations(
		func(a *app.App) {
			a.Repos.Register(prodcapstore.RepoNameClientVersionPolicies, store)
		},
		tunnelhub.WireApp,
		versiongate.WireApp,
	))
	if err != nil {
		t.Fatalf("app.New(RoleHub): %v", err)
	}
	defer func() { _ = hubApp.Close(context.Background()) }()

	if _, ok := hubApp.Repos.Lookup(tunnelhub.RepoNameVersionGate); !ok {
		t.Fatalf("RoleHub did not register %s on App.Repos", tunnelhub.RepoNameVersionGate)
	}
	reqTun := httptest.NewRequest(http.MethodGet, "/api/v1/tunnel", nil)
	reqTun.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqTun.Header.Set(versiongate.HeaderClientVersion, "0.1.0")
	recTun := httptest.NewRecorder()
	hubApp.Router.ServeHTTP(recTun, reqTun)
	if recTun.Code != http.StatusUpgradeRequired {
		t.Fatalf("RoleHub /api/v1/tunnel outdated pre-upgrade status = %d, want 426 (body=%s)", recTun.Code, recTun.Body.String())
	}
}

// --- Seed manifest idempotency verification for 265-client-version-policy.yaml ---

type inMemoryPolicySeedStore struct {
	mu   sync.Mutex
	rows map[string]seed.Record
}

func (s *inMemoryPolicySeedStore) InTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *inMemoryPolicySeedStore) Upsert(_ context.Context, section seed.Section, record seed.Record) (bool, error) {
	if section.Entity != "client_version_policies" {
		return false, nil
	}
	plat, _ := record["platform"].(string)
	if strings.TrimSpace(plat) == "" {
		return false, errors.New("missing platform natural key")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.rows[plat]; ok && reflect.DeepEqual(existing, record) {
		return false, nil
	}
	s.rows[plat] = maps.Clone(record)
	return true, nil
}

func (s *inMemoryPolicySeedStore) Reset(_ context.Context, entity string, _ bool) (int, error) {
	if entity != "client_version_policies" {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.rows)
	s.rows = make(map[string]seed.Record)
	return n, nil
}

// TestAC4_SeedManifest265Idempotent verifies seed/manifests/265-client-version-policy.yaml
// is registered in 000-index.yaml, covers all 7 platforms aligned to root VERSION
// with force_update: false, and is strictly idempotent (0 changes on 2nd run).
func TestAC4_SeedManifest265Idempotent(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
	versionBytes, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	rootVersion := strings.TrimSpace(string(versionBytes))

	fsys := os.DirFS(filepath.Join(root, "seed", "manifests"))
	if err := seed.ValidateDir(fsys); err != nil {
		t.Fatalf("ValidateDir(seed/manifests): %v", err)
	}
	manifests, err := seed.LoadManifests(fsys)
	if err != nil {
		t.Fatalf("LoadManifests: %v", err)
	}
	var target *seed.Manifest
	for i := range manifests {
		if manifests[i].File == "265-client-version-policy.yaml" {
			target = &manifests[i]
			break
		}
	}
	if target == nil {
		t.Fatal("265-client-version-policy.yaml not registered in seed/manifests/000-index.yaml")
	}

	rawManifest, err := os.ReadFile(filepath.Join(root, "seed", "manifests", "265-client-version-policy.yaml"))
	if err != nil {
		t.Fatalf("read 265-client-version-policy.yaml: %v", err)
	}
	policyOnlyFS := fstest.MapFS{
		"000-index.yaml": {
			Data: []byte("version: 1\nmanifests:\n  - file: 265-client-version-policy.yaml\n    owner: CAP-UPDATE-GATE\n    description: Default client version policies.\n"),
		},
		"265-client-version-policy.yaml": {Data: rawManifest},
	}

	st := &inMemoryPolicySeedStore{rows: make(map[string]seed.Record)}
	runner, err := seed.NewRunner(st, seed.WithFS(policyOnlyFS))
	if err != nil {
		t.Fatalf("seed.NewRunner: %v", err)
	}
	res1, err := runner.Run(context.Background(), seed.RunOptions{})
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if len(st.rows) != len(prodcap.AllPlatforms) {
		t.Fatalf("seeded platforms = %d, want %d", len(st.rows), len(prodcap.AllPlatforms))
	}
	for _, plat := range prodcap.AllPlatforms {
		row, exists := st.rows[string(plat)]
		if !exists {
			t.Fatalf("missing seeded policy for platform %q", plat)
		}
		if row["min_supported_version"] != rootVersion || row["recommended_version"] != rootVersion {
			t.Fatalf("platform %q versions (%v/%v) != root VERSION %q", plat, row["min_supported_version"], row["recommended_version"], rootVersion)
		}
		if fu, _ := row["force_update"].(bool); fu {
			t.Fatalf("platform %q force_update = true, want false initially", plat)
		}
	}

	res2, err := runner.Run(context.Background(), seed.RunOptions{})
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if res1.RowsChanged != len(prodcap.AllPlatforms) {
		t.Fatalf("first Run reported %d rows changed, want %d", res1.RowsChanged, len(prodcap.AllPlatforms))
	}
	if res2.RowsChanged != 0 {
		t.Fatalf("second Run reported %d rows changed, want 0 (idempotent)", res2.RowsChanged)
	}
}

// TestRegression_RoleHubEnforcesVersionGateWithoutPostgresStore covers Bugbot
// Round 1 Finding 1 (HIGH): on hugo-cloud RoleHub where UsesPostgres() is false
// and no Postgres VersionPolicyStore exists, policies pushed over ports.Bus
// (PolicyChangedMessage), fetched via RoleAPI's public version-policy endpoint,
// or bootstrapped via HUGO_VERSION_POLICIES_JSON must enforce WS 4426 handshakes
// and live session eviction even after CacheTTL elapses.
func TestRegression_RoleHubEnforcesVersionGateWithoutPostgresStore(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	verifier := &staticVerifier{
		devices: map[string]struct {
			accountID string
			pub       ed25519.PublicKey
		}{
			"dev-hub-storeless": {accountID: "acct-acme", pub: pub},
		},
	}

	noExportOpts := app.WithTelemetryOptions(
		telemetry.WithEndpoint("http://127.0.0.1:1"),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithMetricInterval(time.Hour),
		telemetry.WithLogWriter(&bytes.Buffer{}),
		telemetry.WithWarningWriter(&bytes.Buffer{}),
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
	)

	// Subtest 1: Pure storeless RoleHub (no Postgres, no HTTP policy URL) fed
	// exclusively via ports.Bus PolicyChangedMessage.
	t.Run("BusPolicyChangedEnforcesAndRetainsPastTTLWithoutStore", func(t *testing.T) {
		hubApp, err := app.New(ctx, app.Config{
			Role:        app.RoleHub,
			Env:         "prod",
			ServiceName: "hugo-cloud-hub",
		},
			app.WithClock(clk),
			noExportOpts,
			app.WithSecrets(fakes.NewMemorySecrets(map[string]string{
				"env:HUGO_ENFORCE_CLIENT_VERSION": "true",
			})),
			app.WithRegistrations(
				func(a *app.App) {
					a.Bus = bus
					// Deliberately NO core.store and NO prodcap.client_version_policies!
					a.Repos.Register("devices.verifier", verifier)
				},
				tunnelhub.WireApp,
				versiongate.WireApp,
			),
		)
		if err != nil {
			t.Fatalf("app.New(RoleHub): %v", err)
		}
		defer func() { _ = hubApp.Close(ctx) }()

		if _, hasStore := hubApp.Repos.Lookup(prodcapstore.RepoNameClientVersionPolicies); hasStore {
			t.Fatal("expected RoleHub test to run with NO Postgres VersionPolicyStore")
		}

		rawGate, ok := hubApp.Repos.Lookup(versiongate.RepoNameGate)
		if !ok {
			t.Fatal("expected versiongate.gate registered on RoleHub")
		}
		gate := rawGate.(*versiongate.Gate)

		listenerCtx, cancelListener := context.WithCancel(ctx)
		listenerDone := make(chan error, 1)
		go func() { listenerDone <- gate.RunBusListener(listenerCtx) }()
		defer func() {
			cancelListener()
			<-listenerDone
		}()

		// Give subscriber loop a moment to attach to bus.
		time.Sleep(15 * time.Millisecond)

		hubSrv := httptest.NewServer(hubApp.Router)
		defer hubSrv.Close()
		wsURL := "ws" + strings.TrimPrefix(hubSrv.URL, "http") + "/api/v1/tunnel"

		// Connect an active 0.1.0.0.dev WS session before any policy is broadcast.
		ws1, _, err := dialTunnelWS(t, wsURL, priv, "dev-hub-storeless", prodcap.PlatformHugod, "0.1.0.0.dev")
		if err != nil {
			t.Fatalf("initial WS connect on storeless RoleHub: %v", err)
		}
		defer func() { _ = ws1.CloseNow() }()

		// RoleAPI broadcasts PolicyChangedMessage on ports.Bus.
		msg := versiongate.PolicyChangedMessage{
			Platform:            prodcap.PlatformHugod,
			MinSupportedVersion: "0.2.0",
			RecommendedVersion:  "0.3.0",
			ForceUpdate:         true,
			UpdateURL:           "https://hugo.localtest.me/update/hugod",
			Message:             "Security hotfix required",
			UpdatedAt:           clk.Now().UTC(),
		}
		payload, _ := json.Marshal(msg)
		if err := bus.Publish(ctx, versiongate.BusTopicPolicyChanged, payload); err != nil {
			t.Fatalf("publish policy changed: %v", err)
		}

		// Active outdated session must receive WS close 4426.
		readCtx, cancelRead := context.WithTimeout(ctx, 2*time.Second)
		defer cancelRead()
		_, _, readErr := ws1.Read(readCtx)
		if status := websocket.CloseStatus(readErr); status != versiongate.CloseCodeForceUpdate {
			t.Fatalf("live WS close status = %v (err=%v), want %v (4426)", status, readErr, versiongate.CloseCodeForceUpdate)
		}

		// Advance clock well past DefaultCacheTTL (15s): storeless RoleHub must
		// retain the bus-pushed policy and continue blocking outdated handshakes!
		clk.Advance(2 * time.Minute)

		eval, err := gate.Evaluate(ctx, prodcap.PlatformHugod, "0.1.0.0.dev")
		if err != nil {
			t.Fatalf("storeless RoleHub Evaluate: %v", err)
		}
		if eval.Status != prodcap.VersionUpdateRequired || !eval.ForceUpdate {
			t.Fatalf("storeless RoleHub Evaluate(0.1.0.0.dev) = %+v, want VersionUpdateRequired+ForceUpdate", eval)
		}
		if eval.MinSupportedVersion != "0.3.0" {
			t.Fatalf("storeless RoleHub effective MinSupportedVersion = %q, want 0.3.0", eval.MinSupportedVersion)
		}

		// Reconnect attempt by 0.2.5.0.dev (below force_update recommended 0.3.0)
		// must be rejected on handshake!
		wsOutdated, respOutdated, err := dialTunnelWS(t, wsURL, priv, "dev-hub-storeless", prodcap.PlatformHugod, "0.2.5.0.dev")
		if err == nil {
			_ = wsOutdated.CloseNow()
			t.Fatal("expected outdated 0.2.5.0.dev WS handshake to be rejected on storeless RoleHub after TTL")
		}
		if respOutdated != nil && respOutdated.StatusCode != http.StatusUpgradeRequired {
			t.Fatalf("outdated handshake HTTP status = %d, want 426", respOutdated.StatusCode)
		}

		// Compliant 0.3.0.0.dev client must connect cleanly!
		wsCompliant, _, err := dialTunnelWS(t, wsURL, priv, "dev-hub-storeless", prodcap.PlatformHugod, "0.3.0.0.dev")
		if err != nil {
			t.Fatalf("compliant 0.3.0.0.dev WS connect on storeless RoleHub failed: %v", err)
		}
		_ = wsCompliant.CloseNow()
	})

	// Subtest 2: Cold-start storeless RoleHub fetches policy lazily via RoleAPI's
	// public GET /api/v1/client/version-policy and falls back to retained cache
	// if RoleAPI later returns an error.
	t.Run("ColdStartRoleHubFetchesFromAPIAndRetainsOnTransientFailure", func(t *testing.T) {
		var failAPI atomic.Bool
		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if failAPI.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if r.URL.Path != "/api/v1/client/version-policy" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(prodcap.ClientVersionPolicy{
				Platform:            prodcap.Platform(r.URL.Query().Get("platform")),
				MinSupportedVersion: "0.4.0",
				RecommendedVersion:  "0.4.0",
				ForceUpdate:         false,
				UpdateURL:           "https://hugo.localtest.me/update",
				UpdatedAt:           clk.Now().UTC(),
			})
		}))
		defer apiSrv.Close()

		hubApp, err := app.New(ctx, app.Config{
			Role:        app.RoleHub,
			Env:         "prod",
			ServiceName: "hugo-cloud-hub",
		},
			app.WithClock(clk),
			noExportOpts,
			app.WithSecrets(fakes.NewMemorySecrets(map[string]string{
				"env:HUGO_ENFORCE_CLIENT_VERSION": "true",
				"env:HUGO_API_BASE_URL":           apiSrv.URL,
			})),
			app.WithRegistrations(
				func(a *app.App) { a.Repos.Register("devices.verifier", verifier) },
				tunnelhub.WireApp,
				versiongate.WireApp,
			),
		)
		if err != nil {
			t.Fatalf("app.New(RoleHub): %v", err)
		}
		defer func() { _ = hubApp.Close(ctx) }()

		rawGate, _ := hubApp.Repos.Lookup(versiongate.RepoNameGate)
		gate := rawGate.(*versiongate.Gate)

		eval, err := gate.Evaluate(ctx, prodcap.PlatformHugod, "0.3.0")
		if err != nil {
			t.Fatalf("cold-start RoleHub Evaluate: %v", err)
		}
		if eval.Status != prodcap.VersionUpdateRequired || !eval.ForceUpdate {
			t.Fatalf("cold-start Evaluate(0.3.0) = %+v, want VersionUpdateRequired+ForceUpdate", eval)
		}

		// Expire TTL and fail the upstream API: retained cache must still block 0.3.0!
		failAPI.Store(true)
		clk.Advance(time.Minute)
		eval2, err := gate.Evaluate(ctx, prodcap.PlatformHugod, "0.3.0")
		if err != nil {
			t.Fatalf("fallback Evaluate during API outage returned err: %v", err)
		}
		if eval2.Status != prodcap.VersionUpdateRequired || !eval2.ForceUpdate {
			t.Fatalf("fallback Evaluate(0.3.0) = %+v, want retained VersionUpdateRequired+ForceUpdate", eval2)
		}
	})

	// Subtest 3: Bootstrap via HUGO_VERSION_POLICIES_JSON warms storeless RoleHub
	// with zero DB and zero HTTP calls.
	t.Run("BootstrapJSONWarmsStorelessRoleHub", func(t *testing.T) {
		bootstrapJSON, _ := json.Marshal([]prodcap.ClientVersionPolicy{{
			Platform:            prodcap.PlatformHugod,
			MinSupportedVersion: "0.5.0",
			RecommendedVersion:  "0.5.0",
			ForceUpdate:         false,
		}})
		hubApp, err := app.New(ctx, app.Config{
			Role:        app.RoleHub,
			Env:         "prod",
			ServiceName: "hugo-cloud-hub",
		},
			app.WithClock(clk),
			noExportOpts,
			app.WithSecrets(fakes.NewMemorySecrets(map[string]string{
				"env:HUGO_ENFORCE_CLIENT_VERSION": "true",
				"env:HUGO_VERSION_POLICIES_JSON":  string(bootstrapJSON),
			})),
			app.WithRegistrations(tunnelhub.WireApp, versiongate.WireApp),
		)
		if err != nil {
			t.Fatalf("app.New(RoleHub): %v", err)
		}
		defer func() { _ = hubApp.Close(ctx) }()

		rawGate, _ := hubApp.Repos.Lookup(versiongate.RepoNameGate)
		gate := rawGate.(*versiongate.Gate)
		eval, err := gate.Evaluate(ctx, prodcap.PlatformHugod, "0.4.9")
		if err != nil {
			t.Fatalf("bootstrapped Evaluate: %v", err)
		}
		if eval.Status != prodcap.VersionUpdateRequired || !eval.ForceUpdate || eval.MinSupportedVersion != "0.5.0" {
			t.Fatalf("bootstrapped Evaluate(0.4.9) = %+v, want VersionUpdateRequired min=0.5.0", eval)
		}
	})
}

// TestRegression_ForceUpdateHigherRecommendedVersionReportsEffectiveMinimum
// covers Bugbot Round 1 Finding 2 (MEDIUM): when ForceUpdate is true and
// RecommendedVersion > MinSupportedVersion, HTTP 426 Problem JSON,
// client.update.required events (HTTP & WS), and Gate.Evaluate must report
// max(MinSupportedVersion, RecommendedVersion) so clients do not upgrade to an
// intermediate version and loop on 426/4426.
func TestRegression_ForceUpdateHigherRecommendedVersionReportsEffectiveMinimum(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
	store := &countingPolicyStore{MemoryVersionPolicyStore: prodcapfake.NewVersionPolicyStore(clk)}
	bus := fakes.NewMemoryBus(clk)

	if err := store.UpsertPolicy(ctx, prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformWeb,
		MinSupportedVersion: "0.2.0",
		RecommendedVersion:  "0.3.0",
		ForceUpdate:         true,
		UpdateURL:           "https://hugo.localtest.me/update/web",
		Message:             "Mandatory jump to 0.3.0",
		UpdatedBy:           "operator@hugo.test",
		UpdatedAt:           clk.Now(),
	}); err != nil {
		t.Fatalf("seed web policy: %v", err)
	}
	if err := store.UpsertPolicy(ctx, prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformMacOS,
		MinSupportedVersion: "0.2.0",
		RecommendedVersion:  "0.3.0",
		ForceUpdate:         false,
		UpdateURL:           "https://hugo.localtest.me/update/macos",
		Message:             "Min 0.2.0 required, 0.3.0 recommended",
		UpdatedBy:           "operator@hugo.test",
		UpdatedAt:           clk.Now(),
	}); err != nil {
		t.Fatalf("seed macos policy: %v", err)
	}

	sub, err := bus.Subscribe(ctx, versiongate.EventTypeClientUpdateRequired)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	verifier := &staticVerifier{
		devices: map[string]struct {
			accountID string
			pub       ed25519.PublicKey
		}{
			"dev-eff-min": {accountID: "acct-acme", pub: pub},
		},
	}
	hub := tunnelhub.New(tunnelhub.Config{
		Verifier:   verifier,
		Bus:        bus,
		Clock:      clk,
		ServerName: "hugo.localtest.me",
	})
	defer func() { _ = hub.Close() }()
	gate := versiongate.New(versiongate.Config{
		Store:   store,
		Bus:     bus,
		Evictor: hub,
		Clock:   clk,
		Env:     "prod",
		Enforce: boolPtr(true),
	})
	hub.SetVersionGate(gate)

	r := chi.NewRouter()
	r.Use(gate.Middleware())
	r.Get("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// 1. ForceUpdate=true, min=0.2.0, rec=0.3.0: client at 0.2.5 must receive 426
	// reporting min_supported_version="0.3.0" (effective required version).
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	req.Header.Set(versiongate.HeaderClientPlatform, "web")
	req.Header.Set(versiongate.HeaderClientVersion, "0.2.5")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("GET /api/v1/bots (0.2.5 under force_update rec=0.3.0) status = %d, want 426", rec.Code)
	}
	var prob versiongate.ForceUpdateProblem
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("unmarshal 426: %v", err)
	}
	if prob.MinSupportedVersion != "0.3.0" || prob.RecommendedVersion != "0.3.0" {
		t.Fatalf("426 problem min/rec = %q/%q, want 0.3.0/0.3.0", prob.MinSupportedVersion, prob.RecommendedVersion)
	}

	select {
	case msg := <-sub.Messages():
		var evt versiongate.ClientUpdateRequiredEvent
		if err := json.Unmarshal(msg.Payload, &evt); err != nil {
			t.Fatalf("unmarshal HTTP event: %v", err)
		}
		if evt.Data.MinSupportedVersion != "0.3.0" {
			t.Fatalf("HTTP client.update.required min_supported_version = %q, want 0.3.0", evt.Data.MinSupportedVersion)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for HTTP client.update.required event")
	}

	// 2. Malformed version under ForceUpdate=true must also report 0.3.0.
	if eval, err := gate.Evaluate(ctx, prodcap.PlatformWeb, "not-a-version"); !errors.Is(err, ports.ErrInvalidInput) || eval.MinSupportedVersion != "0.3.0" {
		t.Fatalf("malformed Evaluate = (%+v, %v), want ErrInvalidInput with MinSupportedVersion=0.3.0", eval, err)
	}

	// 3. WS 4426 live eviction with ForceUpdate=true, min=0.2.0, rec=0.3.0 must
	// evict 0.2.5 session and emit WS client.update.required with min="0.3.0".
	hubSrv := httptest.NewServer(hub)
	defer hubSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(hubSrv.URL, "http") + "/api/v1/tunnel"

	wsConn, _, err := dialTunnelWS(t, wsURL, priv, "dev-eff-min", prodcap.PlatformHugod, "0.2.5.0.dev")
	if err != nil {
		t.Fatalf("dial WS 0.2.5: %v", err)
	}
	defer func() { _ = wsConn.CloseNow() }()

	gate.NotifyPolicyUpdated(ctx, prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformHugod,
		MinSupportedVersion: "0.2.0",
		RecommendedVersion:  "0.3.0",
		ForceUpdate:         true,
		UpdateURL:           "https://hugo.localtest.me/update/hugod",
		Message:             "Force upgrade to 0.3.0",
		UpdatedAt:           clk.Now().UTC(),
	})

	readCtx, cancelRead := context.WithTimeout(ctx, 2*time.Second)
	defer cancelRead()
	_, _, readErr := wsConn.Read(readCtx)
	if status := websocket.CloseStatus(readErr); status != versiongate.CloseCodeForceUpdate {
		t.Fatalf("WS close status = %v (err=%v), want 4426", status, readErr)
	}

	select {
	case msg := <-sub.Messages():
		var evt versiongate.ClientUpdateRequiredEvent
		if err := json.Unmarshal(msg.Payload, &evt); err != nil {
			t.Fatalf("unmarshal WS event: %v", err)
		}
		if evt.Data.Transport != "ws" || evt.Data.MinSupportedVersion != "0.3.0" || evt.Data.CurrentVersion != "<0.3.0" {
			t.Fatalf("WS client.update.required = %+v, want transport=ws min=0.3.0 current=<0.3.0", evt.Data)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for WS client.update.required event")
	}

	// 4. Contrast case: ForceUpdate=false, min=0.2.0, rec=0.3.0.
	// Client 0.1.0 is blocked and MUST be told min_supported_version="0.2.0" (not 0.3.0),
	// while client 0.2.5 proceeds with 200 OK.
	reqMacOld := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqMacOld.Header.Set(versiongate.HeaderClientPlatform, "macos")
	reqMacOld.Header.Set(versiongate.HeaderClientVersion, "0.1.0")
	recMacOld := httptest.NewRecorder()
	r.ServeHTTP(recMacOld, reqMacOld)
	if recMacOld.Code != http.StatusUpgradeRequired {
		t.Fatalf("macos 0.1.0 status = %d, want 426", recMacOld.Code)
	}
	var probMac versiongate.ForceUpdateProblem
	_ = json.Unmarshal(recMacOld.Body.Bytes(), &probMac)
	if probMac.MinSupportedVersion != "0.2.0" || probMac.RecommendedVersion != "0.3.0" {
		t.Fatalf("ForceUpdate=false 426 min/rec = %q/%q, want 0.2.0/0.3.0", probMac.MinSupportedVersion, probMac.RecommendedVersion)
	}

	reqMacOK := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqMacOK.Header.Set(versiongate.HeaderClientPlatform, "macos")
	reqMacOK.Header.Set(versiongate.HeaderClientVersion, "0.2.5")
	recMacOK := httptest.NewRecorder()
	r.ServeHTTP(recMacOK, reqMacOK)
	if recMacOK.Code != http.StatusOK {
		t.Fatalf("macos 0.2.5 (ForceUpdate=false) status = %d, want 200", recMacOK.Code)
	}
}

// badPolicyStore returns an unvalidated/malformed policy row to verify
// Gate.Evaluate distinguishes server policy misconfiguration from malformed
// client X-Hugo-Client-Version headers.
type badPolicyStore struct {
	policy prodcap.ClientVersionPolicy
}

func (s badPolicyStore) GetPolicy(_ context.Context, _ prodcap.Platform) (prodcap.ClientVersionPolicy, error) {
	return s.policy, nil
}
func (s badPolicyStore) ListPolicies(_ context.Context) ([]prodcap.ClientVersionPolicy, error) {
	return []prodcap.ClientVersionPolicy{s.policy}, nil
}
func (s badPolicyStore) UpsertPolicy(_ context.Context, _ prodcap.ClientVersionPolicy) error {
	return nil
}
func (s badPolicyStore) EvaluateClient(_ context.Context, _ prodcap.Platform, clientVersion string) (prodcap.ClientVersionEvaluation, error) {
	return prodcap.EvaluatePolicy(s.policy, clientVersion)
}

// TestRegression_UnvalidatedCachedPoliciesNeverLockOutCompliantClients covers
// Bugbot Round 2 Finding 1 (HIGH): omitted RecommendedVersion, 5-part build
// tuples, or malformed policy strings in InitialPolicies, SetPolicy,
// PolicyChangedMessage, or backing store must NEVER cause compliant clients to
// fail closed with HTTP 426.
func TestRegression_UnvalidatedCachedPoliciesNeverLockOutCompliantClients(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk)

	// 1. InitialPolicies: one omits RecommendedVersion with a 5-part build version,
	//    another carries a malformed version string (must be ignored, not cached).
	gate := versiongate.New(versiongate.Config{
		Bus:     bus,
		Clock:   clk,
		Env:     "prod",
		Enforce: boolPtr(true),
		InitialPolicies: []prodcap.ClientVersionPolicy{
			{
				Platform:            prodcap.PlatformWeb,
				MinSupportedVersion: "0.2.0.0.abc123",
				RecommendedVersion:  "", // omitted!
				ForceUpdate:         true,
				UpdateURL:           "https://hugo.localtest.me/update/web",
			},
			{
				Platform:            prodcap.PlatformMacOS,
				MinSupportedVersion: "not-a-semver",
				RecommendedVersion:  "also-bad",
				ForceUpdate:         true,
			},
		},
	})

	r := chi.NewRouter()
	r.Use(gate.Middleware())
	r.Get("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Compliant web client 0.2.0 must get 200 OK (NOT 426!).
	reqOK := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqOK.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqOK.Header.Set(versiongate.HeaderClientVersion, "0.2.0")
	recOK := httptest.NewRecorder()
	r.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("compliant web 0.2.0 with omitted RecommendedVersion status = %d, want 200 (body=%s)", recOK.Code, recOK.Body.String())
	}

	// Outdated web client 0.1.9 still gets 426 with normalized min_supported_version.
	reqOld := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqOld.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqOld.Header.Set(versiongate.HeaderClientVersion, "0.1.9")
	recOld := httptest.NewRecorder()
	r.ServeHTTP(recOld, reqOld)
	if recOld.Code != http.StatusUpgradeRequired {
		t.Fatalf("outdated web 0.1.9 status = %d, want 426", recOld.Code)
	}

	// Malformed client header still fails closed with 426 + ErrInvalidInput.
	reqBadClient := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqBadClient.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqBadClient.Header.Set(versiongate.HeaderClientVersion, "bogus-client-ver")
	recBadClient := httptest.NewRecorder()
	r.ServeHTTP(recBadClient, reqBadClient)
	if recBadClient.Code != http.StatusUpgradeRequired {
		t.Fatalf("malformed client version status = %d, want 426", recBadClient.Code)
	}

	// Malformed macos InitialPolicy was ignored -> compliant macos client passes 200 OK.
	reqMac := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqMac.Header.Set(versiongate.HeaderClientPlatform, "macos")
	reqMac.Header.Set(versiongate.HeaderClientVersion, "0.1.0")
	recMac := httptest.NewRecorder()
	r.ServeHTTP(recMac, reqMac)
	if recMac.Code != http.StatusOK {
		t.Fatalf("macos with invalid InitialPolicy status = %d, want 200", recMac.Code)
	}

	// 2. SetPolicy with omitted RecommendedVersion normalizes cleanly, and
	//    SetPolicy with malformed version does not overwrite good cached policy.
	gate.SetPolicy(prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformLinux,
		MinSupportedVersion: "0.3.0",
		RecommendedVersion:  "",
		ForceUpdate:         false,
	})
	gate.SetPolicy(prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformLinux,
		MinSupportedVersion: "corrupt",
		RecommendedVersion:  "corrupt",
		ForceUpdate:         true,
	})
	evalLinuxOK, err := gate.Evaluate(ctx, prodcap.PlatformLinux, "0.3.0")
	if err != nil || evalLinuxOK.Status != prodcap.VersionOK {
		t.Fatalf("SetPolicy linux 0.3.0 = (%+v, %v), want VersionOK", evalLinuxOK, err)
	}
	evalLinuxOld, err := gate.Evaluate(ctx, prodcap.PlatformLinux, "0.2.9")
	if err != nil || evalLinuxOld.Status != prodcap.VersionUpdateRequired || !evalLinuxOld.ForceUpdate {
		t.Fatalf("SetPolicy linux 0.2.9 = (%+v, %v), want VersionUpdateRequired", evalLinuxOld, err)
	}

	// 3. PolicyChangedMessage omitting RecommendedVersion over ports.Bus must
	//    normalize and allow compliant clients while blocking outdated clients.
	listenerCtx, cancelListener := context.WithCancel(ctx)
	listenerDone := make(chan error, 1)
	go func() { listenerDone <- gate.RunBusListener(listenerCtx) }()
	defer func() {
		cancelListener()
		<-listenerDone
	}()
	time.Sleep(15 * time.Millisecond)

	busPayload, _ := json.Marshal(versiongate.PolicyChangedMessage{
		Platform:            prodcap.PlatformWindows,
		MinSupportedVersion: "0.4.0",
		RecommendedVersion:  "", // omitted over bus!
		ForceUpdate:         true,
		UpdatedAt:           clk.Now().UTC(),
	})
	if err := bus.Publish(ctx, versiongate.BusTopicPolicyChanged, busPayload); err != nil {
		t.Fatalf("publish bus payload: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		evalWinOld, err := gate.Evaluate(ctx, prodcap.PlatformWindows, "0.3.9")
		if err == nil && evalWinOld.Status == prodcap.VersionUpdateRequired {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for bus policy without RecommendedVersion to take effect")
		}
		time.Sleep(5 * time.Millisecond)
	}
	evalWinOK, err := gate.Evaluate(ctx, prodcap.PlatformWindows, "0.4.0")
	if err != nil || evalWinOK.Status != prodcap.VersionOK {
		t.Fatalf("bus policy without RecommendedVersion for compliant windows 0.4.0 = (%+v, %v), want VersionOK", evalWinOK, err)
	}

	// 4. Malformed policy returned directly by a backing store must fail open
	//    (non-ErrInvalidInput error) rather than locking out compliant clients with 426.
	badGate := versiongate.New(versiongate.Config{
		Store: badPolicyStore{policy: prodcap.ClientVersionPolicy{
			Platform:            prodcap.PlatformWeb,
			MinSupportedVersion: "corrupt-db-min",
			RecommendedVersion:  "corrupt-db-rec",
			ForceUpdate:         true,
		}},
		Clock:   clk,
		Env:     "prod",
		Enforce: boolPtr(true),
	})
	if _, err := badGate.Evaluate(ctx, prodcap.PlatformWeb, "0.5.0"); err == nil || errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("malformed store policy Evaluate err = %v, want non-ErrInvalidInput config error", err)
	}
	rBad := chi.NewRouter()
	rBad.Use(badGate.Middleware())
	rBad.Get("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	reqFailOpen := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqFailOpen.Header.Set(versiongate.HeaderClientPlatform, "web")
	reqFailOpen.Header.Set(versiongate.HeaderClientVersion, "0.5.0")
	recFailOpen := httptest.NewRecorder()
	rBad.ServeHTTP(recFailOpen, reqFailOpen)
	if recFailOpen.Code != http.StatusOK {
		t.Fatalf("compliant client against corrupt store policy status = %d, want 200 fail-open", recFailOpen.Code)
	}
}

// TestRegression_StaleBusPolicyMessagesDoNotEvictActiveSessions covers Bugbot
// Round 2 Finding 2 (MEDIUM): an out-of-order/stale PolicyChangedMessage whose
// UpdatedAt precedes the cached policy must NOT evict compliant active WS
// tunnel sessions or revert the cached policy.
func TestRegression_StaleBusPolicyMessagesDoNotEvictActiveSessions(t *testing.T) {
	ctx := context.Background()
	t1 := time.Date(2026, 12, 12, 17, 10, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Second)
	t3 := t2.Add(10 * time.Second)
	clk := fakes.NewFakeClock(t2)
	bus := fakes.NewMemoryBus(clk)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	verifier := &staticVerifier{
		devices: map[string]struct {
			accountID string
			pub       ed25519.PublicKey
		}{
			"dev-stale-bus": {accountID: "acct-acme", pub: pub},
		},
	}

	hub := tunnelhub.New(tunnelhub.Config{
		Verifier:   verifier,
		Bus:        bus,
		Clock:      clk,
		ServerName: "hugo.localtest.me",
	})
	defer func() { _ = hub.Close() }()

	// Storeless hub gate warmed with newer relaxed policy at T2 (min=0.2.0).
	gate := versiongate.New(versiongate.Config{
		Bus:     bus,
		Evictor: hub,
		Clock:   clk,
		Env:     "prod",
		Enforce: boolPtr(true),
		InitialPolicies: []prodcap.ClientVersionPolicy{{
			Platform:            prodcap.PlatformHugod,
			MinSupportedVersion: "0.2.0",
			RecommendedVersion:  "0.2.0",
			ForceUpdate:         false,
			UpdatedAt:           t2,
		}},
	})
	hub.SetVersionGate(gate)

	updateSub, err := bus.Subscribe(ctx, versiongate.EventTypeClientUpdateRequired)
	if err != nil {
		t.Fatalf("subscribe client.update.required: %v", err)
	}
	defer func() { _ = updateSub.Unsubscribe() }()

	listenerCtx, cancelListener := context.WithCancel(ctx)
	listenerDone := make(chan error, 1)
	go func() { listenerDone <- gate.RunBusListener(listenerCtx) }()
	defer func() {
		cancelListener()
		<-listenerDone
	}()
	time.Sleep(15 * time.Millisecond)

	hubSrv := httptest.NewServer(hub)
	defer hubSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(hubSrv.URL, "http") + "/api/v1/tunnel"

	// Connect compliant 0.2.5.0.dev client under T2 policy (min=0.2.0).
	ws, _, err := dialTunnelWS(t, wsURL, priv, "dev-stale-bus", prodcap.PlatformHugod, "0.2.5.0.dev")
	if err != nil {
		t.Fatalf("dial compliant 0.2.5.0.dev: %v", err)
	}
	defer func() { _ = ws.CloseNow() }()

	if got := hub.Sessions().Count(); got != 1 {
		t.Fatalf("hub.Sessions().Count() = %d, want 1", got)
	}

	readErrCh := make(chan error, 1)
	go func() {
		_, _, err := ws.Read(ctx)
		readErrCh <- err
	}()

	// Deliver stale out-of-order PolicyChangedMessage from T1 (< T2) requiring 0.3.0.
	stalePayload, _ := json.Marshal(versiongate.PolicyChangedMessage{
		Platform:            prodcap.PlatformHugod,
		MinSupportedVersion: "0.3.0",
		RecommendedVersion:  "0.3.0",
		ForceUpdate:         true,
		UpdatedAt:           t1,
	})
	if err := bus.Publish(ctx, versiongate.BusTopicPolicyChanged, stalePayload); err != nil {
		t.Fatalf("publish stale policy: %v", err)
	}

	// Verify no WS eviction occurs, no close frame arrives, and no event fires.
	select {
	case msg := <-updateSub.Messages():
		t.Fatalf("stale T1 PolicyChangedMessage unexpectedly emitted client.update.required: %s", string(msg.Payload))
	case err := <-readErrCh:
		t.Fatalf("stale T1 PolicyChangedMessage unexpectedly closed active WS session: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	if got := hub.Sessions().Count(); got != 1 {
		t.Fatalf("hub.Sessions().Count() after stale T1 = %d, want 1", got)
	}
	eval, err := gate.Evaluate(ctx, prodcap.PlatformHugod, "0.2.5")
	if err != nil || eval.Status != prodcap.VersionOK {
		t.Fatalf("Evaluate(0.2.5) after stale T1 message = (%+v, %v), want VersionOK", eval, err)
	}

	// Now deliver a genuinely newer T3 (> T2) PolicyChangedMessage (even omitting
	// RecommendedVersion) requiring 0.3.0 -> session MUST be evicted with 4426!
	freshPayload, _ := json.Marshal(versiongate.PolicyChangedMessage{
		Platform:            prodcap.PlatformHugod,
		MinSupportedVersion: "0.3.0",
		RecommendedVersion:  "", // omitted!
		ForceUpdate:         true,
		UpdatedAt:           t3,
	})
	if err := bus.Publish(ctx, versiongate.BusTopicPolicyChanged, freshPayload); err != nil {
		t.Fatalf("publish fresh T3 policy: %v", err)
	}

	select {
	case readErr := <-readErrCh:
		if status := websocket.CloseStatus(readErr); status != versiongate.CloseCodeForceUpdate {
			t.Fatalf("WS close status after fresh T3 policy = %v (err=%v), want 4426", status, readErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WS 4426 eviction on fresh T3 policy")
	}
}
