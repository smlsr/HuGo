package upstream

import (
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
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcmeAccountID   = "01J0000000000000000000ACME"
	testGlobexAccountID = "01J00000000000000000GL0BEX"
	testAdminKey        = "bifrost-super-secret-admin-key-9f8e7d6c"
	testKMSKeyHex       = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// fakeBifrostServer mimics maximhq/bifrost:v2.9.0's exact governance API
// (/api/governance/virtual-keys with Basic Auth + budgets[]) and OpenAI-compatible
// inference endpoint (/v1/chat/completions with configurable virtual-key header).
type fakeBifrostServer struct {
	mu             sync.Mutex
	adminKey       string
	vkHeader       string
	seq            int
	pageSize       int
	keysByID       map[string]*fakeBifrostKey
	keysByVal      map[string]*fakeBifrostKey
	keysByName     map[string]*fakeBifrostKey
	listCalls      int
	createCalls    int
	budgetCalls    int
	revokeCalls    int
	infCalls       int
	unauthInfCalls int
	forceInfStatus int
	lastModel      string
	lastVKUsed     string
	lastHeaders    http.Header
	forceStatus    int
	srv            *httptest.Server
}

type fakeBifrostKey struct {
	ID              string
	Name            string
	Value           string
	IsActive        bool
	AllowAll        bool
	ProviderConfigs []bifrostProviderConfig
	Budgets         []bifrostBudget
	CreatedAt       time.Time
}

func newFakeBifrostServer(t *testing.T, adminKey, vkHeader string) *fakeBifrostServer {
	t.Helper()
	if vkHeader == "" {
		vkHeader = DefaultVKHeader
	}
	fb := &fakeBifrostServer{
		adminKey:   adminKey,
		vkHeader:   vkHeader,
		keysByID:   make(map[string]*fakeBifrostKey),
		keysByVal:  make(map[string]*fakeBifrostKey),
		keysByName: make(map[string]*fakeBifrostKey),
	}
	fb.srv = httptest.NewServer(http.HandlerFunc(fb.serveHTTP))
	t.Cleanup(fb.srv.Close)
	return fb
}

func (f *fakeBifrostServer) URL() string { return f.srv.URL }

func (f *fakeBifrostServer) resetKeys() {
	f.mu.Lock()
	f.keysByID = make(map[string]*fakeBifrostKey)
	f.keysByVal = make(map[string]*fakeBifrostKey)
	f.keysByName = make(map[string]*fakeBifrostKey)
	f.mu.Unlock()
}

func (f *fakeBifrostServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	forced := f.forceStatus
	f.mu.Unlock()
	if forced != 0 {
		w.WriteHeader(forced)
		_, _ = w.Write([]byte(`{"error":"forced upstream failure"}`))
		return
	}

	switch {
	case r.URL.Path == "/api/governance/virtual-keys":
		f.handleGovCollection(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/governance/virtual-keys/"):
		f.handleGovItem(w, r)
	case strings.HasPrefix(r.URL.Path, "/v1/"):
		f.handleInference(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeBifrostServer) checkAdminAuth(r *http.Request) bool {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:"+f.adminKey))
	return r.Header.Get("Authorization") == want
}

func (f *fakeBifrostServer) handleGovCollection(w http.ResponseWriter, r *http.Request) {
	if !f.checkAdminAuth(r) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case http.MethodGet:
		f.mu.Lock()
		f.listCalls++
		items := make([]bifrostVKObject, 0, len(f.keysByID))
		for _, k := range f.keysByID {
			items = append(items, k.toWire())
		}
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
		pageSize := f.pageSize
		f.mu.Unlock()

		resp := bifrostListVKResponse{VirtualKeys: items, Count: len(items), TotalCount: len(items)}
		if pageSize > 0 {
			limit := pageSize
			if rawLim := r.URL.Query().Get("limit"); rawLim != "" {
				if parsed, err := strconv.Atoi(rawLim); err == nil && parsed > 0 {
					limit = parsed
				}
			}
			offset := 0
			if rawOff := r.URL.Query().Get("offset"); rawOff != "" {
				if parsed, err := strconv.Atoi(rawOff); err == nil && parsed >= 0 {
					offset = parsed
				}
			}
			end := offset + limit
			if offset > len(items) {
				offset = len(items)
			}
			if end > len(items) {
				end = len(items)
			}
			page := items[offset:end]
			resp = bifrostListVKResponse{
				VirtualKeys: page,
				Count:       len(page),
				TotalCount:  len(items),
				Limit:       limit,
				Offset:      offset,
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)

	case http.MethodPost:
		var req bifrostCreateVKPayload
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, b := range req.Budgets {
			if strings.TrimSpace(b.ResetDuration) == "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"Invalid reset duration (must be a positive duration): "}}`))
				return
			}
		}

		f.mu.Lock()
		if _, exists := f.keysByName[req.Name]; exists {
			f.mu.Unlock()
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"status_code":409,"error":{"message":"A virtual key with this name already exists"}}`))
			return
		}
		f.createCalls++
		f.seq++
		now := time.Now().UTC()
		budgets := make([]bifrostBudget, 0, len(req.Budgets))
		for i, b := range req.Budgets {
			budgets = append(budgets, bifrostBudget{
				ID:            fmt.Sprintf("bgt-%d-%d", f.seq, i+1),
				MaxLimit:      b.MaxLimit,
				ResetDuration: b.ResetDuration,
			})
		}
		k := &fakeBifrostKey{
			ID:              fmt.Sprintf("vk-id-%d", f.seq),
			Name:            req.Name,
			Value:           fmt.Sprintf("sk-bf-secret-token-%d-do-not-log", f.seq),
			IsActive:        req.IsActive,
			AllowAll:        req.AllowAllProviders,
			ProviderConfigs: req.ProviderConfigs,
			Budgets:         budgets,
			CreatedAt:       now,
		}
		f.keysByID[k.ID] = k
		f.keysByVal[k.Value] = k
		f.keysByName[k.Name] = k
		wire := k.toWire()
		f.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"virtual_key": wire})

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeBifrostServer) handleGovItem(w http.ResponseWriter, r *http.Request) {
	if !f.checkAdminAuth(r) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/governance/virtual-keys/")
	if r.Method != http.MethodPut {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req bifrostUpdateVKPayload
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for _, b := range req.Budgets {
		if strings.TrimSpace(b.ResetDuration) == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}

	f.mu.Lock()
	k, ok := f.keysByID[id]
	if !ok {
		f.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if req.IsActive != nil {
		k.IsActive = *req.IsActive
		if !*req.IsActive {
			f.revokeCalls++
		}
	}
	if len(req.Budgets) > 0 {
		f.budgetCalls++
		budgets := make([]bifrostBudget, 0, len(req.Budgets))
		for i, b := range req.Budgets {
			budgets = append(budgets, bifrostBudget{
				ID:            fmt.Sprintf("bgt-upd-%d", i+1),
				MaxLimit:      b.MaxLimit,
				ResetDuration: b.ResetDuration,
			})
		}
		k.Budgets = budgets
	}
	wire := k.toWire()
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"virtual_key": wire})
}

func (f *fakeBifrostServer) handleInference(w http.ResponseWriter, r *http.Request) {
	vk := r.Header.Get(f.vkHeader)
	if vk == "" {
		f.mu.Lock()
		f.unauthInfCalls++
		f.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"virtual_key_required"}}`))
		return
	}
	f.mu.Lock()
	k, ok := f.keysByVal[vk]
	active := ok && k.IsActive
	forcedInf := f.forceInfStatus
	if !active || forcedInf == http.StatusUnauthorized {
		f.unauthInfCalls++
	}
	f.mu.Unlock()
	if !active {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_virtual_key"}}`))
		return
	}
	if forcedInf != 0 {
		w.WriteHeader(forcedInf)
		_, _ = w.Write([]byte(`{"error":{"code":"forced_inference_status"}}`))
		return
	}

	rawBody, _ := io.ReadAll(r.Body)
	var payload struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	_ = json.Unmarshal(rawBody, &payload)

	f.mu.Lock()
	f.infCalls++
	f.lastModel = payload.Model
	f.lastVKUsed = vk
	f.lastHeaders = r.Header.Clone()
	callNum := f.infCalls
	f.mu.Unlock()

	upID := fmt.Sprintf("bf-req-%d", callNum)
	w.Header().Set("X-Bifrost-Request-Id", upID)

	if payload.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"model\":%q,\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n", upID, payload.Model)
		_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"model\":%q,\"choices\":[],\"usage\":{\"prompt_tokens\":14,\"completion_tokens\":9,\"total_tokens\":23}}\n\n", upID, payload.Model)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":     upID,
		"object": "chat.completion",
		"model":  payload.Model,
		"choices": []map[string]any{
			{
				"index":         0,
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "Hello from fake Bifrost for " + payload.Model,
				},
			},
		},
		"usage": map[string]any{
			"prompt_tokens":     18,
			"completion_tokens": 11,
			"total_tokens":      29,
		},
	})
}

func (k *fakeBifrostKey) toWire() bifrostVKObject {
	return bifrostVKObject{
		ID:        k.ID,
		Name:      k.Name,
		Value:     k.Value,
		IsActive:  k.IsActive,
		Budgets:   k.Budgets,
		CreatedAt: k.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
}

func openTestBillingStore(t *testing.T) *billing.Store {
	t.Helper()
	st, err := billing.Open(context.Background(), billing.DialectSQLite, ":memory:")
	if err != nil {
		t.Fatalf("billing.Open(sqlite): %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.MigrateSQLite(context.Background()); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	return st
}

func newTestSecretsAndCipher(t *testing.T) (*corefakes.MemorySecrets, EnvelopeCipher) {
	t.Helper()
	sec := corefakes.NewMemorySecrets()
	_ = sec.Put(context.Background(), DefaultAdminKeySecretRef, testAdminKey)
	_ = sec.Put(context.Background(), DefaultKMSKeySecretRef, testKMSKeyHex)
	wrapper, err := NewSecretKMSWrapper(sec, DefaultKMSKeySecretRef)
	if err != nil {
		t.Fatalf("NewSecretKMSWrapper: %v", err)
	}
	ciph, err := NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	return sec, ciph
}

// TestAC1_NewAccountLazyVirtualKeyEncryptedAtRestAndCallSucceeds verifies AC-1:
// Given a new account, when its first inference call arrives, then a virtual key
// exists encrypted at rest and the call succeeds. Also tests concurrent lazy
// minting, budget sync, key rotation, and optional live Bifrost integration.
func TestAC1_NewAccountLazyVirtualKeyEncryptedAtRestAndCallSucceeds(t *testing.T) {
	ctx := context.Background()
	fb := newFakeBifrostServer(t, testAdminKey, DefaultVKHeader)
	store := openTestBillingStore(t)
	secrets, ciph := newTestSecretsAndCipher(t)

	client, err := NewBifrostClient(Config{
		BaseURL:     fb.URL(),
		VKHeader:    DefaultVKHeader,
		Secrets:     secrets,
		AdminKeyRef: DefaultAdminKeySecretRef,
	})
	if err != nil {
		t.Fatalf("NewBifrostClient: %v", err)
	}

	mgr, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
		Upstream:            client,
		Repo:                store.VirtualKeys(),
		Cipher:              ciph,
		DefaultBudgetMicros: 50_000_000,
	})
	if err != nil {
		t.Fatalf("NewVirtualKeyManager: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, testAcmeAccountID)
	// Confirm the new account has no virtual key row before the first call.
	if _, err := store.VirtualKeys().Get(acmeCtx, testAcmeAccountID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound before first call, got %v", err)
	}

	// Fire 5 concurrent first inference calls for the new account; only 1 key must be minted.
	const workers = 5
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, callErr := mgr.DoForAccount(acmeCtx, ports.InferenceRequest{
				AccountID: testAcmeAccountID,
				Path:      "/v1/chat/completions",
				Model:     "openai/fake-fast",
				Body:      []byte(`{"model":"openai/fake-fast","messages":[{"role":"user","content":"hello"}]}`),
			})
			if callErr != nil {
				errs <- callErr
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errs <- fmt.Errorf("unexpected status %d", resp.StatusCode)
				return
			}
			if resp.Usage == nil || resp.Usage.InputTokens != 18 || resp.Usage.OutputTokens != 11 || resp.Usage.TotalTokens != 29 {
				errs <- fmt.Errorf("unexpected usage: %+v", resp.Usage)
				return
			}
			if resp.UpstreamRequestID == "" {
				errs <- errors.New("missing UpstreamRequestID")
				return
			}
			bodyBytes, _ := io.ReadAll(resp.Body)
			if !strings.Contains(string(bodyBytes), "Hello from fake Bifrost for openai/fake-fast") {
				errs <- fmt.Errorf("unexpected body: %s", bodyBytes)
				return
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent first inference call failed: %v", err)
	}

	fb.mu.Lock()
	createCalls := fb.createCalls
	usedSecret := fb.lastVKUsed
	fb.mu.Unlock()
	if createCalls != 1 {
		t.Fatalf("expected exactly 1 Bifrost CreateVirtualKey call across concurrent first requests, got %d", createCalls)
	}

	// Verify the virtual key exists encrypted at rest in virtual_keys and cannot
	// be read in plaintext or decrypted under a different account's AAD.
	row, err := store.VirtualKeys().Get(acmeCtx, testAcmeAccountID)
	if err != nil {
		t.Fatalf("VirtualKeys.Get after first call: %v", err)
	}
	if row.BifrostKeyID == "" {
		t.Fatal("expected non-empty BifrostKeyID persisted in virtual_keys")
	}
	if bytes.Contains(row.Ciphertext, []byte(usedSecret)) || bytes.Contains(row.Ciphertext, []byte("sk-bf-")) {
		t.Fatal("virtual_keys.ciphertext contains plaintext virtual key material")
	}
	decrypted, err := ciph.Open(acmeCtx, testAcmeAccountID, row.Ciphertext)
	if err != nil {
		t.Fatalf("ciph.Open(acme): %v", err)
	}
	if string(decrypted) != usedSecret {
		t.Fatalf("decrypted virtual key mismatch")
	}
	if _, err := ciph.Open(ctx, testGlobexAccountID, row.Ciphertext); err == nil {
		t.Fatal("expected AAD decryption failure when opening acme ciphertext under globex account")
	}

	// SyncBudget updates the virtual key's budget via PUT /api/governance/virtual-keys/{id}.
	if err := mgr.SyncBudget(acmeCtx, testAcmeAccountID, 75_500_000, "30d"); err != nil {
		t.Fatalf("SyncBudget: %v", err)
	}
	fb.mu.Lock()
	budgetCalls := fb.budgetCalls
	updatedBudget := fb.keysByID[row.BifrostKeyID].Budgets
	fb.mu.Unlock()
	if budgetCalls != 1 || len(updatedBudget) != 1 || updatedBudget[0].MaxLimit != 75.5 || updatedBudget[0].ResetDuration != "30d" {
		t.Fatalf("unexpected budget update state: calls=%d budgets=%+v", budgetCalls, updatedBudget)
	}

	// Rotate mints a fresh virtual key, overwrites encrypted virtual_keys, and
	// deactivates the old key in Bifrost.
	rotated, err := mgr.Rotate(acmeCtx, testAcmeAccountID, 80_000_000)
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if rotated.BifrostKeyID == row.BifrostKeyID || rotated.Secret == usedSecret {
		t.Fatal("expected Rotate to mint a new Bifrost virtual key")
	}
	fb.mu.Lock()
	oldActive := fb.keysByID[row.BifrostKeyID].IsActive
	revokeCalls := fb.revokeCalls
	fb.mu.Unlock()
	if oldActive || revokeCalls != 1 {
		t.Fatalf("expected old key deactivated on rotate: oldActive=%v revokeCalls=%d", oldActive, revokeCalls)
	}

	// Subsequent call succeeds with the rotated virtual key.
	resp2, err := mgr.DoForAccount(acmeCtx, ports.InferenceRequest{
		AccountID: testAcmeAccountID,
		Path:      "/v1/chat/completions",
		Model:     "openai/fake-fast",
		Body:      []byte(`{"model":"openai/fake-fast","messages":[{"role":"user","content":"after-rotate"}]}`),
	})
	if err != nil {
		t.Fatalf("DoForAccount after rotate: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("status after rotate = %d, want 200", resp2.StatusCode)
	}

	// Optional live Bifrost smoke test when BIFROST_TEST_URL + BIFROST_ADMIN_KEY are supplied.
	if liveURL := strings.TrimSpace(os.Getenv("BIFROST_TEST_URL")); liveURL != "" {
		t.Run("LiveBifrostStack", func(t *testing.T) {
			adminKey := strings.TrimSpace(os.Getenv("BIFROST_ADMIN_KEY"))
			if adminKey == "" {
				t.Fatal("BIFROST_ADMIN_KEY must be set when BIFROST_TEST_URL is set")
			}
			liveClient, err := NewBifrostClient(Config{
				BaseURL:  liveURL,
				VKHeader: DefaultVKHeader,
				AdminKey: adminKey,
			})
			if err != nil {
				t.Fatalf("NewBifrostClient(live): %v", err)
			}
			liveStore := openTestBillingStore(t)
			liveMgr, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
				Upstream:            liveClient,
				Repo:                liveStore.VirtualKeys(),
				Cipher:              ciph,
				DefaultBudgetMicros: 10_000_000,
			})
			if err != nil {
				t.Fatalf("NewVirtualKeyManager(live): %v", err)
			}
			liveAcct := billing.NewULID(time.Now().UTC())
			liveCtx := ports.WithAccount(ctx, liveAcct)
			resp, err := liveMgr.DoForAccount(liveCtx, ports.InferenceRequest{
				AccountID: liveAcct,
				Path:      "/v1/chat/completions",
				Model:     "openai/fake-fast",
				Body:      []byte(`{"model":"openai/fake-fast","messages":[{"role":"user","content":"hello"}]}`),
			})
			if err != nil {
				t.Fatalf("live DoForAccount: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("live status = %d, want 200", resp.StatusCode)
			}
			// Verify live SetBudget and Rotate against Bifrost v2.9.0.
			if err := liveMgr.SyncBudget(liveCtx, liveAcct, 25_000_000, DefaultBudgetResetPeriod); err != nil {
				t.Fatalf("live SyncBudget: %v", err)
			}
			rotatedLive, err := liveMgr.Rotate(liveCtx, liveAcct, 30_000_000)
			if err != nil {
				t.Fatalf("live Rotate: %v", err)
			}
			respAfterRot, err := liveMgr.DoForAccount(liveCtx, ports.InferenceRequest{
				AccountID: liveAcct,
				Path:      "/v1/chat/completions",
				Model:     "openai/fake-fast",
				Body:      []byte(`{"model":"openai/fake-fast","messages":[{"role":"user","content":"after rotate"}]}`),
			})
			if err != nil {
				t.Fatalf("live DoForAccount after Rotate: %v", err)
			}
			_ = respAfterRot.Body.Close()
			if respAfterRot.StatusCode != http.StatusOK {
				t.Fatalf("live status after Rotate = %d, want 200", respAfterRot.StatusCode)
			}
			_ = liveClient.RevokeVirtualKey(liveCtx, liveAcct, rotatedLive.BifrostKeyID)
		})
	}
}

// TestAC2_BifrostDownReturns502UpstreamUnavailableAndReleasesReservation verifies AC-2:
// Given Bifrost is down, when a call arrives, then the response is 502
// `upstream_unavailable` and the reservation is released.
func TestAC2_BifrostDownReturns502UpstreamUnavailableAndReleasesReservation(t *testing.T) {
	ctx := context.Background()
	store := openTestBillingStore(t)
	secrets, ciph := newTestSecretsAndCipher(t)
	acmeCtx := ports.WithAccount(ctx, testAcmeAccountID)

	// Seed 10 USD (10_000_000 micros) balance for acme.
	if err := store.BalanceLedger().Credit(acmeCtx, 10_000_000); err != nil {
		t.Fatalf("BalanceLedger.Credit: %v", err)
	}

	// Subcase 1: Bifrost TCP port closed (connection refused) with pre-provisioned key.
	t.Run("ConnectionRefused_WithExistingKey", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen: %v", err)
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()

		// Pre-store an encrypted virtual key so DoWithReservation reaches BifrostClient.Do directly.
		ct, err := ciph.Seal(acmeCtx, testAcmeAccountID, []byte("sk-bf-existing-key"))
		if err != nil {
			t.Fatalf("ciph.Seal: %v", err)
		}
		if err := store.VirtualKeys().Put(acmeCtx, billing.VirtualKey{
			AccountID:    testAcmeAccountID,
			Ciphertext:   ct,
			BifrostKeyID: "vk-existing-1",
			CreatedAt:    time.Now().UTC(),
		}); err != nil {
			t.Fatalf("VirtualKeys.Put: %v", err)
		}

		downClient, err := NewBifrostClient(Config{
			BaseURL:     "http://" + closedAddr,
			VKHeader:    DefaultVKHeader,
			Secrets:     secrets,
			AdminKeyRef: DefaultAdminKeySecretRef,
		})
		if err != nil {
			t.Fatalf("NewBifrostClient: %v", err)
		}
		mgr, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
			Upstream: downClient,
			Repo:     store.VirtualKeys(),
			Cipher:   ciph,
		})
		if err != nil {
			t.Fatalf("NewVirtualKeyManager: %v", err)
		}

		_, err = mgr.DoWithReservation(acmeCtx, store.BalanceLedger(), 2_500_000, ports.InferenceRequest{
			AccountID: testAcmeAccountID,
			Path:      "/v1/chat/completions",
			Model:     "xai/grok-4",
			Body:      []byte(`{"model":"xai/grok-4","messages":[{"role":"user","content":"ping"}]}`),
		})
		if !errors.Is(err, ports.ErrUpstreamUnavailable) {
			t.Fatalf("expected ErrUpstreamUnavailable, got %v", err)
		}

		// Verify canonical RFC 9457 HTTP 502 upstream_unavailable via httpx.FromError.
		rec := httptest.NewRecorder()
		httpReq := httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", nil)
		httpx.FromError(rec, httpReq, err)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("HTTP status = %d, want 502", rec.Code)
		}
		if ctHdr := rec.Header().Get("Content-Type"); ctHdr != httpx.ContentTypeProblemJSON {
			t.Fatalf("Content-Type = %q, want %q", ctHdr, httpx.ContentTypeProblemJSON)
		}
		var prob httpx.Problem
		if decErr := json.Unmarshal(rec.Body.Bytes(), &prob); decErr != nil {
			t.Fatalf("decode problem json: %v", decErr)
		}
		if prob.Status != http.StatusBadGateway || prob.Code != httpx.CodeUpstreamUnavailable {
			t.Fatalf("problem = %+v, want status=502 code=upstream_unavailable", prob)
		}

		// Verify the reservation was completely released.
		bal, err := store.BalanceLedger().GetBalance(acmeCtx)
		if err != nil {
			t.Fatalf("GetBalance: %v", err)
		}
		if bal.ReservedMicros != 0 || bal.BalanceMicros != 10_000_000 {
			t.Fatalf("expected reservation released (balance=10000000 reserved=0), got balance=%d reserved=%d",
				bal.BalanceMicros, bal.ReservedMicros)
		}
	})

	// Subcase 2: Bifrost returns HTTP 502/503 during inference AND during lazy key minting.
	t.Run("HTTP502_AndLazyMintDown_ReleasesReservation", func(t *testing.T) {
		fb := newFakeBifrostServer(t, testAdminKey, DefaultVKHeader)
		fb.mu.Lock()
		fb.forceStatus = http.StatusBadGateway
		fb.mu.Unlock()

		// Delete existing key so lazy minting itself hits the 502 gateway.
		_ = store.VirtualKeys().Delete(acmeCtx, testAcmeAccountID)

		client, err := NewBifrostClient(Config{
			BaseURL:     fb.URL(),
			VKHeader:    DefaultVKHeader,
			Secrets:     secrets,
			AdminKeyRef: DefaultAdminKeySecretRef,
		})
		if err != nil {
			t.Fatalf("NewBifrostClient: %v", err)
		}
		mgr, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
			Upstream: client,
			Repo:     store.VirtualKeys(),
			Cipher:   ciph,
		})
		if err != nil {
			t.Fatalf("NewVirtualKeyManager: %v", err)
		}

		_, err = mgr.DoWithReservation(acmeCtx, store.BalanceLedger(), 3_000_000, ports.InferenceRequest{
			AccountID: testAcmeAccountID,
			Path:      "/v1/chat/completions",
			Model:     "xai/grok-4",
			Body:      []byte(`{"model":"xai/grok-4","messages":[{"role":"user","content":"ping"}]}`),
		})
		if !errors.Is(err, ports.ErrUpstreamUnavailable) {
			t.Fatalf("expected ErrUpstreamUnavailable on 502 lazy mint, got %v", err)
		}

		prob := httpx.MapError(err)
		if prob.Status != http.StatusBadGateway || prob.Code != httpx.CodeUpstreamUnavailable {
			t.Fatalf("MapError = %+v, want 502 upstream_unavailable", prob)
		}

		bal, err := store.BalanceLedger().GetBalance(acmeCtx)
		if err != nil {
			t.Fatalf("GetBalance: %v", err)
		}
		if bal.ReservedMicros != 0 || bal.BalanceMicros != 10_000_000 {
			t.Fatalf("expected reservation released on 502 lazy mint, got balance=%d reserved=%d",
				bal.BalanceMicros, bal.ReservedMicros)
		}
	})
}

// TestAC3_CleanCheckoutContractsXAIProviderAndNoSecretLeakage verifies AC-3:
// clean-checkout contract compliance, CR-008 xAI Grok (`xai/grok-4`) provider
// forwarding and AllowedModels provider_configs, idempotent 409 CreateVirtualKey
// retry, SSE zero-buffer passthrough, SSRF path rejection, structured
// `infer.infer_bifrost` logging, and zero secret leakage.
func TestAC3_CleanCheckoutContractsXAIProviderAndNoSecretLeakage(t *testing.T) {
	ctx := context.Background()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	const customVKHeader = "x-custom-vk"
	fb := newFakeBifrostServer(t, testAdminKey, customVKHeader)
	store := openTestBillingStore(t)
	secrets, ciph := newTestSecretsAndCipher(t)

	client, err := NewBifrostClient(Config{
		BaseURL:     fb.URL(),
		VKHeader:    customVKHeader,
		Secrets:     secrets,
		AdminKeyRef: DefaultAdminKeySecretRef,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("NewBifrostClient: %v", err)
	}

	// Verify CR-008 xAI provider support alongside OpenAI, Anthropic, and Google/Vertex.
	for _, provider := range []string{"openai", "anthropic", "google", "vertex", "xai"} {
		if !IsSupportedProvider(provider) {
			t.Fatalf("expected provider %q to be supported", provider)
		}
	}
	prov, mod, ok := ParseUpstreamModel("xai/grok-4")
	if !ok || prov != "xai" || mod != "grok-4" {
		t.Fatalf("ParseUpstreamModel(xai/grok-4) = (%q, %q, %v), want (xai, grok-4, true)", prov, mod, ok)
	}

	// Provision key with AllowedModels spanning xai, openai, anthropic, and vertex,
	// then repeat CreateVirtualKey with the same name to verify 409 idempotency.
	vk1, err := client.CreateVirtualKey(ctx, ports.VirtualKeyCreateRequest{
		AccountID:     testAcmeAccountID,
		Name:          "hugo-acct-xai-test",
		BudgetMicros:  25_000_000,
		AllowedModels: []string{"xai/grok-4", "xai/grok-3-mini", "openai/fake-fast", "vertex/gemini-2.5-pro"},
	})
	if err != nil {
		t.Fatalf("CreateVirtualKey: %v", err)
	}
	vk2, err := client.CreateVirtualKey(ctx, ports.VirtualKeyCreateRequest{
		AccountID:     testAcmeAccountID,
		Name:          "hugo-acct-xai-test",
		BudgetMicros:  25_000_000,
		AllowedModels: []string{"xai/grok-4", "xai/grok-3-mini", "openai/fake-fast", "vertex/gemini-2.5-pro"},
	})
	if err != nil {
		t.Fatalf("idempotent CreateVirtualKey retry on 409 failed: %v", err)
	}
	if vk1.ID != vk2.ID || vk1.Secret != vk2.Secret {
		t.Fatalf("expected 409 retry to return existing virtual key, got %q vs %q", vk1.ID, vk2.ID)
	}

	fb.mu.Lock()
	storedKey := fb.keysByID[vk1.ID]
	fb.mu.Unlock()
	if storedKey.AllowAll || len(storedKey.ProviderConfigs) != 3 {
		t.Fatalf("expected 3 provider_configs (xai, openai, vertex), got allowAll=%v configs=%+v",
			storedKey.AllowAll, storedKey.ProviderConfigs)
	}

	// Forward xai/grok-4 with custom VK header and verify inbound Authorization /
	// spoofed VK header are stripped before forwarding.
	inboundHeaders := make(http.Header)
	inboundHeaders.Set("Authorization", "Bearer customer-hugo-session-jwt-secret")
	inboundHeaders.Set(customVKHeader, "sk-bf-spoofed-by-client")
	inboundHeaders.Set("X-Hugo-Run", "01J000000000000000000RUN01")
	inboundHeaders.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")

	resp, err := client.Do(ctx, ports.InferenceRequest{
		AccountID:  testAcmeAccountID,
		VirtualKey: vk1.Secret,
		Path:       "/v1/chat/completions",
		Model:      "xai/grok-4",
		Headers:    inboundHeaders,
		Body:       []byte(`{"model":"xai/grok-4","messages":[{"role":"user","content":"explain grok"}]}`),
	})
	if err != nil {
		t.Fatalf("Do(xai/grok-4): %v", err)
	}
	rawResp, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(rawResp), "Hello from fake Bifrost for xai/grok-4") {
		t.Fatalf("unexpected xai/grok-4 response: status=%d body=%s", resp.StatusCode, rawResp)
	}

	fb.mu.Lock()
	gotAuth := fb.lastHeaders.Get("Authorization")
	gotVK := fb.lastHeaders.Get(customVKHeader)
	gotTrace := fb.lastHeaders.Get("Traceparent")
	gotModel := fb.lastModel
	fb.mu.Unlock()
	if gotAuth != "" {
		t.Fatalf("inbound Authorization header leaked to Bifrost: %q", gotAuth)
	}
	if gotVK != vk1.Secret {
		t.Fatalf("expected account virtual key in %s, got spoofed/wrong value", customVKHeader)
	}
	if gotTrace != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01" {
		t.Fatalf("traceparent not propagated: %q", gotTrace)
	}
	if gotModel != "xai/grok-4" {
		t.Fatalf("lastModel = %q, want xai/grok-4", gotModel)
	}

	// Verify SSE streaming passthrough works without buffering.
	streamResp, err := client.Do(ctx, ports.InferenceRequest{
		AccountID:  testAcmeAccountID,
		VirtualKey: vk1.Secret,
		Path:       "/v1/chat/completions",
		Model:      "xai/grok-4",
		Stream:     true,
		Body:       []byte(`{"model":"xai/grok-4","stream":true,"messages":[{"role":"user","content":"stream"}]}`),
	})
	if err != nil {
		t.Fatalf("Do(stream): %v", err)
	}
	streamBytes, _ := io.ReadAll(streamResp.Body)
	_ = streamResp.Body.Close()
	if !strings.Contains(string(streamBytes), "data: [DONE]") {
		t.Fatalf("expected SSE [DONE] marker, got: %s", streamBytes)
	}

	// Reject path traversal / absolute URL injection.
	for _, badPath := range []string{"https://evil.example/v1/chat/completions", "//evil.example/v1/chat", "/api/governance/virtual-keys", "/v1/../api/config"} {
		if _, err := client.Do(ctx, ports.InferenceRequest{
			AccountID:  testAcmeAccountID,
			VirtualKey: vk1.Secret,
			Path:       badPath,
		}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Do(%q) err = %v, want ErrInvalidInput", badPath, err)
		}
	}

	// Verify Provision on account creation via VirtualKeyManager is idempotent.
	mgr, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
		Upstream: client,
		Repo:     store.VirtualKeys(),
		Cipher:   ciph,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("NewVirtualKeyManager: %v", err)
	}
	p1, err := mgr.Provision(ctx, testGlobexAccountID, 15_000_000)
	if err != nil {
		t.Fatalf("Provision(globex) 1: %v", err)
	}
	p2, err := mgr.Provision(ctx, testGlobexAccountID, 15_000_000)
	if err != nil {
		t.Fatalf("Provision(globex) 2: %v", err)
	}
	if p1.BifrostKeyID != p2.BifrostKeyID || p1.Secret != p2.Secret {
		t.Fatalf("expected idempotent Provision, got %q vs %q", p1.BifrostKeyID, p2.BifrostKeyID)
	}

	// Reject malformed AllowedModels entries.
	if _, err := client.CreateVirtualKey(ctx, ports.VirtualKeyCreateRequest{
		AccountID:     testAcmeAccountID,
		AllowedModels: []string{"grok-4-missing-provider"},
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("CreateVirtualKey(malformed model) err = %v, want ErrInvalidInput", err)
	}

	// Reject cross-tenant context vs explicit AccountID mismatch.
	if _, err := mgr.EnsureKey(ports.WithAccount(ctx, testAcmeAccountID), testGlobexAccountID); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("EnsureKey(ctx=acme, explicit=globex) err = %v, want ErrConflict", err)
	}

	// Reject unreplaced __GENERATE*__ secret placeholders in KMS wrapper and admin key.
	placeholderSecrets := corefakes.NewMemorySecrets()
	_ = placeholderSecrets.Put(ctx, DefaultKMSKeySecretRef, "__GENERATE_HEX32__")
	_ = placeholderSecrets.Put(ctx, DefaultAdminKeySecretRef, "__GENERATE_HEX32__")
	badWrapper, err := NewSecretKMSWrapper(placeholderSecrets, DefaultKMSKeySecretRef)
	if err != nil {
		t.Fatalf("NewSecretKMSWrapper(placeholder): %v", err)
	}
	if _, err := badWrapper.WrapDEK(ctx, testAcmeAccountID, []byte("0123456789abcdef0123456789abcdef")); err == nil {
		t.Fatal("expected placeholder KMS key to be rejected")
	}
	badClient, err := NewBifrostClient(Config{
		BaseURL:     fb.URL(),
		Secrets:     placeholderSecrets,
		AdminKeyRef: DefaultAdminKeySecretRef,
	})
	if err != nil {
		t.Fatalf("NewBifrostClient(placeholder): %v", err)
	}
	if _, err := badClient.CreateVirtualKey(ctx, ports.VirtualKeyCreateRequest{AccountID: testAcmeAccountID}); !errors.Is(err, ports.ErrUpstreamUnavailable) {
		t.Fatalf("CreateVirtualKey(placeholder admin key) err = %v, want ErrUpstreamUnavailable", err)
	}

	// Verify structured logging matches infer.infer_bifrost with buildinfo and
	// ZERO secret leakage (no admin key, no virtual keys, no KMS key).
	logs := logBuf.String()
	for _, secret := range []string{testAdminKey, testKMSKeyHex, vk1.Secret, p1.Secret, "customer-hugo-session-jwt-secret"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("structured logs leaked secret %q", secret)
		}
	}
	lines := strings.Split(strings.TrimSpace(logs), "\n")
	if len(lines) == 0 {
		t.Fatal("expected structured log records")
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatalf("unmarshal log line: %v", err)
	}
	if rec["msg"] != "infer.infer_bifrost" {
		t.Fatalf("log msg = %v, want infer.infer_bifrost", rec["msg"])
	}
	if rec["version"] != buildinfo.FullVersion() || rec["commit"] != buildinfo.ShortHash() {
		t.Fatalf("log buildinfo mismatch: version=%v commit=%v", rec["version"], rec["commit"])
	}
}

type stepClock struct {
	mu  sync.Mutex
	now time.Time
}

func newStepClock(t time.Time) *stepClock { return &stepClock{now: t.UTC()} }

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) After(d time.Duration) <-chan time.Time {
	return time.After(d)
}

func (c *stepClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncLogBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

// TestCR047_ReconcilesStaleVirtualKeyAfterBifrostPodRolloutWithZero401sAndZeroWarnLogs
// verifies CR-047: after a hugo-bifrost pod rollout clears ephemeral sqlite VKs
// while Cloud SQL virtual_keys still holds the previous encrypted VK, cold-pod
// VirtualKeyManager reconciles via GET /api/governance/virtual-keys (200 OK),
// re-mints once across concurrent callers, updates virtual_keys, and completes
// inference with ZERO 401 responses to /v1/chat/completions and ZERO WARN logs.
func TestCR047_ReconcilesStaleVirtualKeyAfterBifrostPodRolloutWithZero401sAndZeroWarnLogs(t *testing.T) {
	ctx := context.Background()
	fb := newFakeBifrostServer(t, testAdminKey, DefaultVKHeader)
	store := openTestBillingStore(t)
	secrets, ciph := newTestSecretsAndCipher(t)
	logBuf := &syncLogBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	client, err := NewBifrostClient(Config{
		BaseURL:     fb.URL(),
		VKHeader:    DefaultVKHeader,
		Secrets:     secrets,
		AdminKeyRef: DefaultAdminKeySecretRef,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("NewBifrostClient: %v", err)
	}
	mgr1, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
		Upstream:            client,
		Repo:                store.VirtualKeys(),
		Cipher:              ciph,
		DefaultBudgetMicros: 50_000_000,
		Logger:              logger,
	})
	if err != nil {
		t.Fatalf("NewVirtualKeyManager 1: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, testAcmeAccountID)
	resp1, err := mgr1.DoForAccount(acmeCtx, ports.InferenceRequest{
		AccountID: testAcmeAccountID,
		Path:      "/v1/chat/completions",
		Model:     "vertex/gemini-3-flash-preview",
		Body:      []byte(`{"model":"vertex/gemini-3-flash-preview","messages":[{"role":"user","content":"before rollout"}]}`),
	})
	if err != nil {
		t.Fatalf("initial DoForAccount: %v", err)
	}
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("initial status = %d, want 200", resp1.StatusCode)
	}
	staleRow, err := store.VirtualKeys().Get(acmeCtx, testAcmeAccountID)
	if err != nil {
		t.Fatalf("VirtualKeys.Get before rollout: %v", err)
	}

	// Simulate hugo-bifrost pod rollout (ephemeral sqlite wiped to 0 VKs) + fresh
	// hugo-cloud-api pod (new VirtualKeyManager sharing the persisted virtual_keys table).
	fb.resetKeys()
	logBuf.Reset()

	mgr2, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
		Upstream:            client,
		Repo:                store.VirtualKeys(),
		Cipher:              ciph,
		DefaultBudgetMicros: 50_000_000,
		Logger:              logger,
	})
	if err != nil {
		t.Fatalf("NewVirtualKeyManager 2: %v", err)
	}

	const workers = 5
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, callErr := mgr2.DoForAccount(acmeCtx, ports.InferenceRequest{
				AccountID: testAcmeAccountID,
				Path:      "/v1/chat/completions",
				Model:     "vertex/gemini-3-flash-preview",
				Body:      []byte(`{"model":"vertex/gemini-3-flash-preview","messages":[{"role":"user","content":"after rollout"}]}`),
			})
			if callErr != nil {
				errs <- callErr
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errs <- fmt.Errorf("post-rollout status = %d, want 200", resp.StatusCode)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("post-rollout concurrent DoForAccount failed: %v", err)
	}

	fb.mu.Lock()
	unauthCalls := fb.unauthInfCalls
	createCalls := fb.createCalls
	listCalls := fb.listCalls
	usedSecret := fb.lastVKUsed
	fb.mu.Unlock()

	if unauthCalls != 0 {
		t.Fatalf("expected ZERO 401 unauthorized inference requests on Bifrost, got %d", unauthCalls)
	}
	if createCalls != 2 {
		t.Fatalf("expected exactly 2 CreateVirtualKey calls total (1 initial + 1 post-rollout re-mint), got %d", createCalls)
	}
	if listCalls < 1 {
		t.Fatalf("expected at least 1 GET /api/governance/virtual-keys reconciliation call, got %d", listCalls)
	}

	freshRow, err := store.VirtualKeys().Get(acmeCtx, testAcmeAccountID)
	if err != nil {
		t.Fatalf("VirtualKeys.Get after rollout: %v", err)
	}
	if freshRow.BifrostKeyID == staleRow.BifrostKeyID {
		t.Fatalf("expected virtual_keys row to be replaced with new BifrostKeyID, still %q", freshRow.BifrostKeyID)
	}

	// Verify ZERO WARN/ERROR logs, INFO vk_reconciled_reminted recorded, and ZERO secret leakage.
	logs := logBuf.String()
	if strings.Contains(logs, usedSecret) || strings.Contains(logs, testAdminKey) {
		t.Fatalf("logs leaked secret material")
	}
	foundReminted := false
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal log line %q: %v", line, err)
		}
		if lvl, _ := rec["level"].(string); lvl == "WARN" || lvl == "ERROR" {
			t.Fatalf("unexpected %s log during post-rollout VK reconciliation: %s", lvl, line)
		}
		if rec["outcome"] == "vk_reconciled_reminted" {
			foundReminted = true
		}
	}
	if !foundReminted {
		t.Fatalf("expected INFO outcome=vk_reconciled_reminted in logs:\n%s", logs)
	}
}

// TestCR047_AdoptsLiveSiblingKeyAndHandlesInactiveDefaultNameCollision verifies
// that reconciliation adopts an active key already minted for the account (e.g.
// by a sibling replica) without creating a duplicate, and avoids 409 Conflict
// by using a -sync- suffix when an inactive key holds the default account name.
func TestCR047_AdoptsLiveSiblingKeyAndHandlesInactiveDefaultNameCollision(t *testing.T) {
	ctx := context.Background()
	secrets, ciph := newTestSecretsAndCipher(t)
	acmeCtx := ports.WithAccount(ctx, testAcmeAccountID)

	t.Run("AdoptsLiveSiblingKey", func(t *testing.T) {
		fb := newFakeBifrostServer(t, testAdminKey, DefaultVKHeader)
		store := openTestBillingStore(t)
		logBuf := &syncLogBuffer{}
		logger := slog.New(slog.NewJSONHandler(logBuf, nil))

		// Seed stale DB row pointing to a key Bifrost no longer has.
		staleCT, err := ciph.Seal(acmeCtx, testAcmeAccountID, []byte("sk-bf-stale-db-secret"))
		if err != nil {
			t.Fatalf("ciph.Seal: %v", err)
		}
		if err := store.VirtualKeys().Put(acmeCtx, billing.VirtualKey{
			AccountID:    testAcmeAccountID,
			Ciphertext:   staleCT,
			BifrostKeyID: "vk-stale-0",
			CreatedAt:    time.Now().UTC().Add(-time.Hour),
		}); err != nil {
			t.Fatalf("VirtualKeys.Put stale: %v", err)
		}

		// Seed live active key in Bifrost as if minted by a sibling cloud-api replica.
		fb.mu.Lock()
		sib := &fakeBifrostKey{
			ID:        "vk-sibling-99",
			Name:      defaultVirtualKeyName(testAcmeAccountID),
			Value:     "sk-bf-sibling-live-secret",
			IsActive:  true,
			AllowAll:  true,
			CreatedAt: time.Now().UTC(),
		}
		fb.keysByID[sib.ID] = sib
		fb.keysByVal[sib.Value] = sib
		fb.keysByName[sib.Name] = sib
		fb.mu.Unlock()

		client, err := NewBifrostClient(Config{
			BaseURL:     fb.URL(),
			VKHeader:    DefaultVKHeader,
			Secrets:     secrets,
			AdminKeyRef: DefaultAdminKeySecretRef,
			Logger:      logger,
		})
		if err != nil {
			t.Fatalf("NewBifrostClient: %v", err)
		}
		mgr, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
			Upstream: client,
			Repo:     store.VirtualKeys(),
			Cipher:   ciph,
			Logger:   logger,
		})
		if err != nil {
			t.Fatalf("NewVirtualKeyManager: %v", err)
		}

		resp, err := mgr.DoForAccount(acmeCtx, ports.InferenceRequest{
			AccountID: testAcmeAccountID,
			Path:      "/v1/chat/completions",
			Model:     "vertex/gemini-3-flash-preview",
			Body:      []byte(`{"model":"vertex/gemini-3-flash-preview","messages":[{"role":"user","content":"adopt"}]}`),
		})
		if err != nil {
			t.Fatalf("DoForAccount adopt: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		fb.mu.Lock()
		creates, unauths, usedVK := fb.createCalls, fb.unauthInfCalls, fb.lastVKUsed
		fb.mu.Unlock()
		if creates != 0 {
			t.Fatalf("expected 0 CreateVirtualKey calls when adopting live sibling key, got %d", creates)
		}
		if unauths != 0 {
			t.Fatalf("expected 0 401s on inference, got %d", unauths)
		}
		if usedVK != "sk-bf-sibling-live-secret" {
			t.Fatalf("used wrong VK secret")
		}
		row, err := store.VirtualKeys().Get(acmeCtx, testAcmeAccountID)
		if err != nil || row.BifrostKeyID != "vk-sibling-99" {
			t.Fatalf("virtual_keys row = (%+v, %v), want BifrostKeyID=vk-sibling-99", row, err)
		}
		if !strings.Contains(logBuf.String(), "vk_reconciled_existing") {
			t.Fatalf("expected vk_reconciled_existing INFO log, got:\n%s", logBuf.String())
		}
	})

	t.Run("InactiveDefaultNameMintsSyncKey", func(t *testing.T) {
		fb := newFakeBifrostServer(t, testAdminKey, DefaultVKHeader)
		store := openTestBillingStore(t)

		// DB holds a key whose exact default name exists in Bifrost but is deactivated.
		inactiveCT, err := ciph.Seal(acmeCtx, testAcmeAccountID, []byte("sk-bf-inactive-secret"))
		if err != nil {
			t.Fatalf("ciph.Seal: %v", err)
		}
		if err := store.VirtualKeys().Put(acmeCtx, billing.VirtualKey{
			AccountID:    testAcmeAccountID,
			Ciphertext:   inactiveCT,
			BifrostKeyID: "vk-inactive-1",
			CreatedAt:    time.Now().UTC().Add(-time.Hour),
		}); err != nil {
			t.Fatalf("VirtualKeys.Put: %v", err)
		}
		fb.mu.Lock()
		inactive := &fakeBifrostKey{
			ID:        "vk-inactive-1",
			Name:      defaultVirtualKeyName(testAcmeAccountID),
			Value:     "sk-bf-inactive-secret",
			IsActive:  false,
			AllowAll:  true,
			CreatedAt: time.Now().UTC().Add(-time.Hour),
		}
		fb.keysByID[inactive.ID] = inactive
		fb.keysByVal[inactive.Value] = inactive
		fb.keysByName[inactive.Name] = inactive
		fb.mu.Unlock()

		client, err := NewBifrostClient(Config{
			BaseURL:     fb.URL(),
			VKHeader:    DefaultVKHeader,
			Secrets:     secrets,
			AdminKeyRef: DefaultAdminKeySecretRef,
		})
		if err != nil {
			t.Fatalf("NewBifrostClient: %v", err)
		}
		mgr, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
			Upstream: client,
			Repo:     store.VirtualKeys(),
			Cipher:   ciph,
		})
		if err != nil {
			t.Fatalf("NewVirtualKeyManager: %v", err)
		}

		resp, err := mgr.DoForAccount(acmeCtx, ports.InferenceRequest{
			AccountID: testAcmeAccountID,
			Path:      "/v1/chat/completions",
			Model:     "vertex/gemini-3-flash-preview",
			Body:      []byte(`{"model":"vertex/gemini-3-flash-preview","messages":[{"role":"user","content":"sync"}]}`),
		})
		if err != nil {
			t.Fatalf("DoForAccount after inactive default key: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		row, err := store.VirtualKeys().Get(acmeCtx, testAcmeAccountID)
		if err != nil {
			t.Fatalf("VirtualKeys.Get: %v", err)
		}
		fb.mu.Lock()
		newKey := fb.keysByID[row.BifrostKeyID]
		unauths := fb.unauthInfCalls
		fb.mu.Unlock()
		if unauths != 0 {
			t.Fatalf("expected 0 401 inference requests, got %d", unauths)
		}
		if newKey == nil || !newKey.IsActive || !strings.HasPrefix(newKey.Name, defaultVirtualKeyName(testAcmeAccountID)+"-sync-") {
			t.Fatalf("expected active -sync- key minted, got %+v", newKey)
		}
	})
}

// TestCR047_MidTTLRestart401SelfHealsAndGenuine401DoesNotRetry verifies both
// TTL expiry proactive reconciliation, single-retry recovery on mid-TTL Bifrost
// pod restart, and non-retry behavior when Bifrost still considers the VK valid
// (preventing retry storms on genuine upstream 401s).
func TestCR047_MidTTLRestart401SelfHealsAndGenuine401DoesNotRetry(t *testing.T) {
	ctx := context.Background()
	clk := newStepClock(time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC))
	fb := newFakeBifrostServer(t, testAdminKey, DefaultVKHeader)
	store := openTestBillingStore(t)
	secrets, ciph := newTestSecretsAndCipher(t)
	acmeCtx := ports.WithAccount(ctx, testAcmeAccountID)

	client, err := NewBifrostClient(Config{
		BaseURL:     fb.URL(),
		VKHeader:    DefaultVKHeader,
		Secrets:     secrets,
		AdminKeyRef: DefaultAdminKeySecretRef,
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("NewBifrostClient: %v", err)
	}
	mgr, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
		Upstream:  client,
		Repo:      store.VirtualKeys(),
		Cipher:    ciph,
		VerifyTTL: 30 * time.Second,
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("NewVirtualKeyManager: %v", err)
	}

	callChat := func(tag string) (ports.InferenceResponse, error) {
		return mgr.DoForAccount(acmeCtx, ports.InferenceRequest{
			AccountID: testAcmeAccountID,
			Path:      "/v1/chat/completions",
			Model:     "vertex/gemini-3-flash-preview",
			Body:      []byte(fmt.Sprintf(`{"model":"vertex/gemini-3-flash-preview","messages":[{"role":"user","content":%q}]}`, tag)),
		})
	}

	// 1. Initial call lazily mints and caches verification at t0.
	r1, err := callChat("t0")
	if err != nil {
		t.Fatalf("t0 call: %v", err)
	}
	_ = r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("t0 status = %d, want 200", r1.StatusCode)
	}

	// 2. Mid-TTL Bifrost restart at t0+5s: DoForAccount catches 401, invalidates,
	// reconciles, re-mints, and retries once transparently -> 200 OK.
	clk.Advance(5 * time.Second)
	fb.resetKeys()
	r2, err := callChat("mid-ttl")
	if err != nil {
		t.Fatalf("mid-ttl call: %v", err)
	}
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("mid-ttl status = %d, want 200", r2.StatusCode)
	}
	fb.mu.Lock()
	unauthAfterMidTTL := fb.unauthInfCalls
	fb.mu.Unlock()
	if unauthAfterMidTTL != 1 {
		t.Fatalf("expected exactly 1 401 before mid-TTL self-heal retry, got %d", unauthAfterMidTTL)
	}

	// 3. After VerifyTTL expires (t0+40s), another Bifrost restart is detected
	// proactively via GET /api/governance/virtual-keys -> ZERO new 401s.
	clk.Advance(35 * time.Second)
	fb.resetKeys()
	r3, err := callChat("post-ttl")
	if err != nil {
		t.Fatalf("post-ttl call: %v", err)
	}
	_ = r3.Body.Close()
	if r3.StatusCode != http.StatusOK {
		t.Fatalf("post-ttl status = %d, want 200", r3.StatusCode)
	}
	fb.mu.Lock()
	unauthAfterPostTTL := fb.unauthInfCalls
	fb.mu.Unlock()
	if unauthAfterPostTTL != unauthAfterMidTTL {
		t.Fatalf("expected ZERO new 401s after VerifyTTL expiry, got %d new", unauthAfterPostTTL-unauthAfterMidTTL)
	}

	// 4. Genuine upstream 401 while the VK is still active in Bifrost: must NOT
	// re-mint or retry /v1/chat/completions a second time.
	fb.mu.Lock()
	fb.forceInfStatus = http.StatusUnauthorized
	createsBefore := fb.createCalls
	unauthBefore := fb.unauthInfCalls
	fb.mu.Unlock()

	r4, err := callChat("genuine-401")
	if err != nil {
		t.Fatalf("genuine-401 call error: %v", err)
	}
	_ = r4.Body.Close()
	if r4.StatusCode != http.StatusUnauthorized {
		t.Fatalf("genuine-401 status = %d, want 401", r4.StatusCode)
	}
	fb.mu.Lock()
	createsAfter := fb.createCalls
	unauthAfter := fb.unauthInfCalls
	fb.forceInfStatus = 0
	fb.mu.Unlock()
	if createsAfter != createsBefore {
		t.Fatalf("genuine upstream 401 must not re-mint active VK: creates %d -> %d", createsBefore, createsAfter)
	}
	if unauthAfter-unauthBefore != 1 {
		t.Fatalf("genuine upstream 401 must not retry /v1/chat/completions: got %d calls, want 1", unauthAfter-unauthBefore)
	}
}

// TestCR047_SyncBudgetSelfHealsAfterBifrostRestart verifies SyncBudget handles
// both cold-pod unverified stale keys and mid-TTL 404 responses after a Bifrost
// pod restart without failing.
func TestCR047_SyncBudgetSelfHealsAfterBifrostRestart(t *testing.T) {
	ctx := context.Background()
	fb := newFakeBifrostServer(t, testAdminKey, DefaultVKHeader)
	store := openTestBillingStore(t)
	secrets, ciph := newTestSecretsAndCipher(t)
	acmeCtx := ports.WithAccount(ctx, testAcmeAccountID)

	client, err := NewBifrostClient(Config{
		BaseURL:     fb.URL(),
		VKHeader:    DefaultVKHeader,
		Secrets:     secrets,
		AdminKeyRef: DefaultAdminKeySecretRef,
	})
	if err != nil {
		t.Fatalf("NewBifrostClient: %v", err)
	}
	mgr1, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
		Upstream: client,
		Repo:     store.VirtualKeys(),
		Cipher:   ciph,
	})
	if err != nil {
		t.Fatalf("NewVirtualKeyManager 1: %v", err)
	}
	if _, err := mgr1.Provision(acmeCtx, testAcmeAccountID, 10_000_000); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	// Cold-pod restart: SyncBudget reconciles proactively before PUT.
	fb.resetKeys()
	mgr2, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
		Upstream: client,
		Repo:     store.VirtualKeys(),
		Cipher:   ciph,
	})
	if err != nil {
		t.Fatalf("NewVirtualKeyManager 2: %v", err)
	}
	if err := mgr2.SyncBudget(acmeCtx, testAcmeAccountID, 42_000_000, DefaultBudgetResetPeriod); err != nil {
		t.Fatalf("cold-pod SyncBudget after Bifrost restart: %v", err)
	}
	rowAfterCold, err := store.VirtualKeys().Get(acmeCtx, testAcmeAccountID)
	if err != nil {
		t.Fatalf("Get after cold SyncBudget: %v", err)
	}
	fb.mu.Lock()
	coldKey := fb.keysByID[rowAfterCold.BifrostKeyID]
	fb.mu.Unlock()
	if coldKey == nil || len(coldKey.Budgets) != 1 || coldKey.Budgets[0].MaxLimit != 42.0 {
		t.Fatalf("unexpected key/budget after cold SyncBudget: %+v", coldKey)
	}

	// Mid-TTL restart: PUT hits 404, SyncBudget invalidates, re-mints, and updates custom reset period.
	fb.resetKeys()
	if err := mgr2.SyncBudget(acmeCtx, testAcmeAccountID, 99_500_000, "7d"); err != nil {
		t.Fatalf("mid-TTL SyncBudget after Bifrost restart: %v", err)
	}
	rowAfterMid, err := store.VirtualKeys().Get(acmeCtx, testAcmeAccountID)
	if err != nil {
		t.Fatalf("Get after mid-TTL SyncBudget: %v", err)
	}
	fb.mu.Lock()
	midKey := fb.keysByID[rowAfterMid.BifrostKeyID]
	fb.mu.Unlock()
	if midKey == nil || len(midKey.Budgets) != 1 || midKey.Budgets[0].MaxLimit != 99.5 || midKey.Budgets[0].ResetDuration != "7d" {
		t.Fatalf("unexpected key/budget after mid-TTL SyncBudget: %+v", midKey)
	}
}

// TestCR047_ListVirtualKeysPaginationAndGSMAdminKeyFallback verifies paginated
// GET /api/governance/virtual-keys traversal plus BifrostClient's transparent
// gsm:BIFROST_ADMIN_KEY fallback and placeholder rejection.
func TestCR047_ListVirtualKeysPaginationAndGSMAdminKeyFallback(t *testing.T) {
	ctx := context.Background()
	fb := newFakeBifrostServer(t, testAdminKey, DefaultVKHeader)
	fb.mu.Lock()
	fb.pageSize = 2
	for i := 1; i <= 5; i++ {
		k := &fakeBifrostKey{
			ID:        fmt.Sprintf("vk-page-%d", i),
			Name:      fmt.Sprintf("hugo-acct-page-%d", i),
			Value:     fmt.Sprintf("sk-bf-page-%d", i),
			IsActive:  true,
			CreatedAt: time.Now().UTC(),
		}
		fb.keysByID[k.ID] = k
		fb.keysByVal[k.Value] = k
		fb.keysByName[k.Name] = k
	}
	fb.mu.Unlock()

	// 1. Default env:BIFROST_ADMIN_KEY missing -> transparent fallback to gsm:BIFROST_ADMIN_KEY.
	gsmOnly := corefakes.NewMemorySecrets()
	_ = gsmOnly.Put(ctx, "gsm:BIFROST_ADMIN_KEY", testAdminKey)
	client, err := NewBifrostClient(Config{
		BaseURL:     fb.URL(),
		Secrets:     gsmOnly,
		AdminKeyRef: DefaultAdminKeySecretRef,
	})
	if err != nil {
		t.Fatalf("NewBifrostClient(gsm fallback): %v", err)
	}
	keys, err := client.ListVirtualKeys(ctx)
	if err != nil {
		t.Fatalf("ListVirtualKeys(paginated, gsm fallback): %v", err)
	}
	if len(keys) != 5 {
		t.Fatalf("ListVirtualKeys returned %d keys, want 5", len(keys))
	}
	fb.mu.Lock()
	pages := fb.listCalls
	fb.mu.Unlock()
	if pages != 3 {
		t.Fatalf("expected 3 paginated GET calls for 5 keys @ pageSize=2, got %d", pages)
	}

	// 2. Explicit gsm: indirection stored in env:BIFROST_ADMIN_KEY.
	indirect := corefakes.NewMemorySecrets()
	_ = indirect.Put(ctx, DefaultAdminKeySecretRef, "gsm:dev-hugo-bifrost-admin-key")
	_ = indirect.Put(ctx, "gsm:dev-hugo-bifrost-admin-key", testAdminKey)
	indirectClient, err := NewBifrostClient(Config{
		BaseURL:     fb.URL(),
		Secrets:     indirect,
		AdminKeyRef: DefaultAdminKeySecretRef,
	})
	if err != nil {
		t.Fatalf("NewBifrostClient(gsm indirection): %v", err)
	}
	if got, err := indirectClient.ListVirtualKeys(ctx); err != nil || len(got) != 5 {
		t.Fatalf("ListVirtualKeys(gsm indirection) = (%d, %v), want (5, nil)", len(got), err)
	}

	// 3. Reject __GENERATE*__ placeholder in gsm:BIFROST_ADMIN_KEY.
	badGSM := corefakes.NewMemorySecrets()
	_ = badGSM.Put(ctx, "gsm:BIFROST_ADMIN_KEY", "__GENERATE_HEX32__")
	badClient, err := NewBifrostClient(Config{
		BaseURL:     fb.URL(),
		Secrets:     badGSM,
		AdminKeyRef: DefaultAdminKeySecretRef,
	})
	if err != nil {
		t.Fatalf("NewBifrostClient(bad gsm): %v", err)
	}
	if _, err := badClient.ListVirtualKeys(ctx); !errors.Is(err, ports.ErrUpstreamUnavailable) {
		t.Fatalf("ListVirtualKeys(placeholder gsm) err = %v, want ErrUpstreamUnavailable", err)
	}
}

type strictSchemeSecrets struct {
	vals map[string]string
}

func (s strictSchemeSecrets) Get(_ context.Context, ref string) (string, error) {
	if _, err := ports.ParseSecretRef(ref); err != nil {
		return "", err
	}
	if v, ok := s.vals[ref]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (s strictSchemeSecrets) Put(_ context.Context, ref, value string) error {
	if _, err := ports.ParseSecretRef(ref); err != nil {
		return err
	}
	s.vals[ref] = value
	return nil
}

// TestCR047_BugbotR1_TruncatedPaginationSyncBudget409AndUppercaseGSM verifies
// all three Round 1 Bugbot findings:
//  1. ListVirtualKeys fails closed with ports.ErrUpstreamUnavailable instead of
//     returning truncated partial results when total_count > len(all).
//  2. SyncBudget enforces the requested spending cap via SetBudget even when
//     CreateVirtualKey hits 409 Conflict and reuses a concurrently minted key
//     carrying a different budget.
//  3. resolveAdminKey normalizes uppercase/mixed-case GSM: secret indirection
//     before calling secrets.Get (which enforces lowercase ports.ParseSecretRef).
func TestCR047_BugbotR1_TruncatedPaginationSyncBudget409AndUppercaseGSM(t *testing.T) {
	ctx := context.Background()

	t.Run("TruncatedPaginationFailsClosed", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			resp bifrostListVKResponse
		}{
			{
				name: "missing_limit_with_more_items",
				resp: bifrostListVKResponse{
					VirtualKeys: []bifrostVKObject{{ID: "vk-1", Name: "n1", Value: "v1", IsActive: true}},
					Count:       1,
					TotalCount:  5,
					Limit:       0,
				},
			},
			{
				name: "duplicate_page_ignores_offset",
				resp: bifrostListVKResponse{
					VirtualKeys: []bifrostVKObject{{ID: "vk-1", Name: "n1", Value: "v1", IsActive: true}},
					Count:       1,
					TotalCount:  5,
					Limit:       1,
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(tc.resp)
				}))
				defer srv.Close()

				client, err := NewBifrostClient(Config{
					BaseURL:  srv.URL,
					AdminKey: testAdminKey,
				})
				if err != nil {
					t.Fatalf("NewBifrostClient: %v", err)
				}
				if _, err := client.ListVirtualKeys(ctx); !errors.Is(err, ports.ErrUpstreamUnavailable) {
					t.Fatalf("ListVirtualKeys(%s) err = %v, want ErrUpstreamUnavailable", tc.name, err)
				}
			})
		}
	})

	t.Run("SyncBudgetEnforcesCapOn409ConcurrentReuse", func(t *testing.T) {
		fb := newFakeBifrostServer(t, testAdminKey, DefaultVKHeader)
		store := openTestBillingStore(t)
		secrets, ciph := newTestSecretsAndCipher(t)
		acmeCtx := ports.WithAccount(ctx, testAcmeAccountID)

		// Pre-create a key in Bifrost with a $100 budget while local virtual_keys
		// has no row yet, simulating a concurrent replica minting the default name
		// so Provision's CreateVirtualKey hits 409 Conflict and reuses it.
		fb.mu.Lock()
		concurrent := &fakeBifrostKey{
			ID:        "vk-concurrent-100",
			Name:      defaultVirtualKeyName(testAcmeAccountID),
			Value:     "sk-bf-concurrent-100",
			IsActive:  true,
			AllowAll:  true,
			Budgets:   []bifrostBudget{{ID: "bgt-orig", MaxLimit: 100.0, ResetDuration: "1M"}},
			CreatedAt: time.Now().UTC(),
		}
		fb.keysByID[concurrent.ID] = concurrent
		fb.keysByVal[concurrent.Value] = concurrent
		fb.keysByName[concurrent.Name] = concurrent
		fb.mu.Unlock()

		client, err := NewBifrostClient(Config{
			BaseURL:     fb.URL(),
			VKHeader:    DefaultVKHeader,
			Secrets:     secrets,
			AdminKeyRef: DefaultAdminKeySecretRef,
		})
		if err != nil {
			t.Fatalf("NewBifrostClient: %v", err)
		}
		mgr, err := NewVirtualKeyManager(VirtualKeyManagerConfig{
			Upstream: client,
			Repo:     store.VirtualKeys(),
			Cipher:   ciph,
		})
		if err != nil {
			t.Fatalf("NewVirtualKeyManager: %v", err)
		}

		// Request $25 cap with default reset period: SyncBudget MUST call SetBudget
		// even though CreateVirtualKey reused vk-concurrent-100 on 409.
		if err := mgr.SyncBudget(acmeCtx, testAcmeAccountID, 25_000_000, DefaultBudgetResetPeriod); err != nil {
			t.Fatalf("SyncBudget on 409 concurrent key: %v", err)
		}
		fb.mu.Lock()
		gotBudgets := fb.keysByID["vk-concurrent-100"].Budgets
		gotBudgetCalls := fb.budgetCalls
		fb.mu.Unlock()
		if gotBudgetCalls != 1 || len(gotBudgets) != 1 || gotBudgets[0].MaxLimit != 25.0 || gotBudgets[0].ResetDuration != DefaultBudgetResetPeriod {
			t.Fatalf("expected SetBudget to enforce $25/1M on reused key: calls=%d budgets=%+v", gotBudgetCalls, gotBudgets)
		}
	})

	t.Run("ResolveAdminKeyNormalizesUppercaseGSMScheme", func(t *testing.T) {
		fb := newFakeBifrostServer(t, testAdminKey, DefaultVKHeader)
		strictSec := strictSchemeSecrets{
			vals: map[string]string{
				DefaultAdminKeySecretRef:         "GSM:dev-hugo-bifrost-admin-key",
				"gsm:dev-hugo-bifrost-admin-key": testAdminKey,
			},
		}
		client, err := NewBifrostClient(Config{
			BaseURL:     fb.URL(),
			Secrets:     strictSec,
			AdminKeyRef: DefaultAdminKeySecretRef,
		})
		if err != nil {
			t.Fatalf("NewBifrostClient: %v", err)
		}
		if _, err := client.ListVirtualKeys(ctx); err != nil {
			t.Fatalf("ListVirtualKeys with uppercase GSM: indirection failed: %v", err)
		}
	})
}
