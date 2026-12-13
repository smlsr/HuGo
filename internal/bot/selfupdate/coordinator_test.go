package selfupdate_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/selfupdate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

func signReleaseManifest(t *testing.T, priv ed25519.PrivateKey, keyID string, m selfupdate.ReleaseManifest) selfupdate.SignedManifest {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	sig := ed25519.Sign(priv, raw)
	return selfupdate.SignedManifest{
		KeyID:        keyID,
		ManifestJSON: raw,
		Signature:    base64.StdEncoding.EncodeToString(sig),
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TestAC1_PollerEmitsClientUpdateRequired verifies hugod's policy poller
// fetches GET /api/v1/client/version-policy?platform=hugod with
// X-Hugo-Client-Version and X-Hugo-Platform, emits client.update.required on
// ports.Bus when outdated (and on HTTP 426), and deduplicates unchanged polls.
func TestAC1_PollerEmitsClientUpdateRequired(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk)

	var (
		mu             sync.Mutex
		policyStatus   = http.StatusOK
		minVersion     = "0.1.0"
		recVersion     = "0.1.0"
		forceUpdate    = false
		seenVerHeader  string
		seenPlatHeader string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		st := policyStatus
		minV := minVersion
		recV := recVersion
		fu := forceUpdate
		seenVerHeader = r.Header.Get(selfupdate.HeaderClientVersion)
		seenPlatHeader = r.Header.Get(selfupdate.HeaderClientPlatform)
		mu.Unlock()

		if r.URL.Path != "/api/v1/client/version-policy" || r.URL.Query().Get("platform") != "hugod" {
			http.NotFound(w, r)
			return
		}
		if st == http.StatusUpgradeRequired {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUpgradeRequired)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":                  "HUGO_FORCE_UPDATE_REQUIRED",
				"min_supported_version": minV,
				"recommended_version":   recV,
				"update_url":            "https://hugo.localtest.me/update/hugod",
				"message":               "HTTP 426 forced update",
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(prodcap.ClientVersionPolicy{
			Platform:            prodcap.PlatformHugod,
			MinSupportedVersion: minV,
			RecommendedVersion:  recV,
			ForceUpdate:         fu,
			UpdateURL:           "https://hugo.localtest.me/update/hugod",
			ReleaseNotesURL:     "https://hugo.localtest.me/releases/" + recV,
			Message:             "Mandatory hugod update",
			UpdatedBy:           "operator@hugo.test",
			UpdatedAt:           clk.Now(),
		})
	}))
	defer srv.Close()

	sub, err := bus.Subscribe(ctx, selfupdate.EventTypeClientUpdateRequired)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	var callbackCount atomic.Int32
	coord := selfupdate.New(selfupdate.Config{
		CurrentVersion: "0.1.0.5.abcdef123",
		Platform:       prodcap.PlatformHugod,
		StagingDir:     t.TempDir(),
		PolicyFetcher:  &selfupdate.HTTPPolicyFetcher{BaseURL: srv.URL},
		Bus:            bus,
		Clock:          clk,
		OnUpdateRequired: func(_ context.Context, _ selfupdate.ClientUpdateRequiredEvent) {
			callbackCount.Add(1)
		},
	})

	// 1. Initial poll: compliant -> no event emitted.
	res, err := coord.PollOnce(ctx)
	if err != nil {
		t.Fatalf("PollOnce(compliant): %v", err)
	}
	if res.Evaluation.Status != prodcap.VersionOK || res.EventEmitted {
		t.Fatalf("compliant poll = %+v, want VersionOK & EventEmitted=false", res)
	}
	mu.Lock()
	gotVer, gotPlat := seenVerHeader, seenPlatHeader
	mu.Unlock()
	if gotVer != "0.1.0.5.abcdef123" || gotPlat != "hugod" {
		t.Fatalf("headers = (%q, %q), want (0.1.0.5.abcdef123, hugod)", gotVer, gotPlat)
	}

	// 2. Operator raises min_supported_version to 0.2.0 -> emits client.update.required.
	mu.Lock()
	minVersion = "0.2.0"
	recVersion = "0.2.1"
	forceUpdate = true
	mu.Unlock()

	res, err = coord.PollOnce(ctx)
	if err != nil {
		t.Fatalf("PollOnce(outdated): %v", err)
	}
	if !res.EventEmitted || res.Evaluation.Status != prodcap.VersionUpdateRequired {
		t.Fatalf("outdated poll = %+v, want VersionUpdateRequired & EventEmitted=true", res)
	}
	if callbackCount.Load() != 1 {
		t.Fatalf("OnUpdateRequired count = %d, want 1", callbackCount.Load())
	}

	select {
	case msg := <-sub.Messages():
		var evt selfupdate.ClientUpdateRequiredEvent
		if err := json.Unmarshal(msg.Payload, &evt); err != nil {
			t.Fatalf("unmarshal event: %v", err)
		}
		if evt.Type != selfupdate.EventTypeClientUpdateRequired ||
			evt.Data.Platform != prodcap.PlatformHugod ||
			evt.Data.CurrentVersion != "0.1.0.5.abcdef123" ||
			evt.Data.MinSupportedVersion != "0.2.1" {
			t.Fatalf("unexpected client.update.required payload: %+v", evt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for client.update.required bus message")
	}

	// 3. Repeat poll with identical policy deduplicates event emission.
	res, err = coord.PollOnce(ctx)
	if err != nil {
		t.Fatalf("PollOnce(repeat): %v", err)
	}
	if res.EventEmitted {
		t.Fatal("expected repeat poll with identical policy to deduplicate client.update.required")
	}

	// 4. Direct HTTP 426 from policy endpoint with higher min version emits again.
	mu.Lock()
	policyStatus = http.StatusUpgradeRequired
	minVersion = "0.3.0"
	recVersion = "0.3.0"
	mu.Unlock()

	res, err = coord.PollOnce(ctx)
	if err != nil {
		t.Fatalf("PollOnce(426): %v", err)
	}
	if !res.EventEmitted || res.Evaluation.MinSupportedVersion != "0.3.0" {
		t.Fatalf("426 poll = %+v, want EventEmitted=true min=0.3.0", res)
	}
}

// TestAC2_BackgroundLoopWithFakeClock verifies Coordinator.Run polls
// periodically using ports.Clock and stops cleanly on context cancellation.
func TestAC2_BackgroundLoopWithFakeClock(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	var polls atomic.Int32
	fetcher := policyFetcherFunc(func(_ context.Context, plat prodcap.Platform, _ string) (prodcap.ClientVersionPolicy, error) {
		polls.Add(1)
		return prodcap.ClientVersionPolicy{
			Platform:            plat,
			MinSupportedVersion: "0.1.0",
			RecommendedVersion:  "0.1.0",
			UpdateURL:           "https://hugo.localtest.me/update/hugod",
		}, nil
	})

	coord := selfupdate.New(selfupdate.Config{
		CurrentVersion: "0.1.0",
		PollInterval:   30 * time.Second,
		PolicyFetcher:  fetcher,
		Clock:          clk,
	})

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- coord.Run(runCtx)
	}()

	waitForCount(t, &polls, 1, 2*time.Second)
	clk.Advance(30 * time.Second)
	waitForCount(t, &polls, 2, 2*time.Second)
	clk.Advance(30 * time.Second)
	waitForCount(t, &polls, 3, 2*time.Second)

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit promptly after context cancel")
	}
}

// TestAC3_AtomicSignedStagingAndTamperRejection verifies Ed25519 signature
// verification, SHA-256 verification, size bounds, URL security, atomic
// staging on disk, and rejection of tampered/oversized/insecure inputs.
func TestAC3_AtomicSignedStagingAndTamperRejection(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	_, wrongPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey(wrong): %v", err)
	}

	payload := []byte("#!/bin/sh\necho hugod-0.2.0\n")
	payloadHash := sha256Hex(payload)

	artifactSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hugod-0.2.0":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		case "/hugod-corrupt":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("corrupted-bytes"))
		case "/hugod-huge":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("A"), 2048))
		default:
			http.NotFound(w, r)
		}
	}))
	defer artifactSrv.Close()

	stagingDir := t.TempDir()
	stagedSub, err := bus.Subscribe(ctx, selfupdate.BusTopicUpdateStaged)
	if err != nil {
		t.Fatalf("subscribe staged: %v", err)
	}
	defer func() { _ = stagedSub.Unsubscribe() }()

	coord := selfupdate.New(selfupdate.Config{
		CurrentVersion:    "0.1.0",
		StagingDir:        stagingDir,
		MaxArtifactBytes:  1024,
		AllowLoopbackHTTP: true,
		ArtifactFetcher:   &selfupdate.HTTPArtifactFetcher{AllowLoopbackHTTP: true},
		Verifier:          selfupdate.Ed25519Verifier{Keys: map[string]ed25519.PublicKey{"rel-k1": pub}},
		Bus:               bus,
		Clock:             clk,
	})

	// 1. Tampered / wrong signing key rejected BEFORE download.
	badSig := signReleaseManifest(t, wrongPriv, "rel-k1", selfupdate.ReleaseManifest{
		Platform:  prodcap.PlatformHugod,
		Version:   "0.2.0",
		URL:       artifactSrv.URL + "/hugod-0.2.0",
		SHA256:    payloadHash,
		SizeBytes: int64(len(payload)),
	})
	if _, err := coord.StageUpdate(ctx, badSig); !errors.Is(err, selfupdate.ErrInvalidSignature) {
		t.Fatalf("wrong key err = %v, want ErrInvalidSignature", err)
	}

	// 2. SHA-256 mismatch rejected and temp file cleaned up.
	corruptSigned := signReleaseManifest(t, priv, "rel-k1", selfupdate.ReleaseManifest{
		Platform: prodcap.PlatformHugod,
		Version:  "0.2.0",
		URL:      artifactSrv.URL + "/hugod-corrupt",
		SHA256:   payloadHash,
	})
	if _, err := coord.StageUpdate(ctx, corruptSigned); !errors.Is(err, selfupdate.ErrChecksumMismatch) {
		t.Fatalf("corrupt checksum err = %v, want ErrChecksumMismatch", err)
	}
	tmpEntries, _ := os.ReadDir(filepath.Join(stagingDir, ".tmp"))
	if len(tmpEntries) != 0 {
		t.Fatalf("expected .tmp to be empty after checksum failure, found %d files", len(tmpEntries))
	}

	// 3. Oversized artifact rejected.
	hugeSigned := signReleaseManifest(t, priv, "rel-k1", selfupdate.ReleaseManifest{
		Platform: prodcap.PlatformHugod,
		Version:  "0.2.0",
		URL:      artifactSrv.URL + "/hugod-huge",
		SHA256:   sha256Hex(bytes.Repeat([]byte("A"), 2048)),
	})
	if _, err := coord.StageUpdate(ctx, hugeSigned); !errors.Is(err, selfupdate.ErrArtifactTooLarge) {
		t.Fatalf("oversized artifact err = %v, want ErrArtifactTooLarge", err)
	}

	// 4. Path traversal version rejected.
	travSigned := signReleaseManifest(t, priv, "rel-k1", selfupdate.ReleaseManifest{
		Platform: prodcap.PlatformHugod,
		Version:  "../0.2.0",
		URL:      artifactSrv.URL + "/hugod-0.2.0",
		SHA256:   payloadHash,
	})
	if _, err := coord.StageUpdate(ctx, travSigned); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("traversal version err = %v, want ErrInvalidInput", err)
	}

	// 5. Non-HTTPS remote URL rejected even when AllowLoopbackHTTP is true.
	httpRemoteSigned := signReleaseManifest(t, priv, "rel-k1", selfupdate.ReleaseManifest{
		Platform: prodcap.PlatformHugod,
		Version:  "0.2.0",
		URL:      "http://downloads.example.test/hugod-0.2.0",
		SHA256:   payloadHash,
	})
	if _, err := coord.StageUpdate(ctx, httpRemoteSigned); !errors.Is(err, selfupdate.ErrUnsafeArtifactURL) {
		t.Fatalf("insecure remote URL err = %v, want ErrUnsafeArtifactURL", err)
	}

	// 6. Valid signed manifest stages atomically and notifies Desktop on Bus.
	goodSigned := signReleaseManifest(t, priv, "rel-k1", selfupdate.ReleaseManifest{
		Platform:  prodcap.PlatformHugod,
		Version:   "0.2.0",
		URL:       artifactSrv.URL + "/hugod-0.2.0",
		SHA256:    payloadHash,
		SizeBytes: int64(len(payload)),
	})
	staged, err := coord.StageUpdate(ctx, goodSigned)
	if err != nil {
		t.Fatalf("StageUpdate(valid): %v", err)
	}
	if staged.Version != "0.2.0" || staged.SHA256 != payloadHash {
		t.Fatalf("unexpected staged update: %+v", staged)
	}
	gotBytes, err := os.ReadFile(staged.BinaryPath)
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("staged binary content mismatch: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(stagingDir, "current.json")); err != nil {
		t.Fatalf("missing current.json pointer: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stagingDir, "lockstep.json")); err != nil {
		t.Fatalf("missing lockstep.json state: %v", err)
	}
	if st := coord.Status(); st.State != selfupdate.StateStagedAwaitingDesktop {
		t.Fatalf("coordinator state = %q, want %q", st.State, selfupdate.StateStagedAwaitingDesktop)
	}
	select {
	case msg := <-stagedSub.Messages():
		var s selfupdate.StagedUpdate
		if err := json.Unmarshal(msg.Payload, &s); err != nil || s.Version != "0.2.0" {
			t.Fatalf("unexpected selfupdate.staged bus payload: %s (%v)", string(msg.Payload), err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for selfupdate.staged bus event")
	}
}

// TestAC4_DesktopLockstepHandoffAndRollback verifies Desktop + hugod lockstep
// version parity, TOCTOU on-disk SHA-256 re-verification, handoff token
// validation, restart hook invocation, and rollback.
func TestAC4_DesktopLockstepHandoffAndRollback(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	payload := []byte("hugod-binary-0.2.0")
	payloadHash := sha256Hex(payload)

	artifactSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer artifactSrv.Close()

	var restartedVersion string
	coord := selfupdate.New(selfupdate.Config{
		CurrentVersion:    "0.1.0",
		StagingDir:        t.TempDir(),
		AllowLoopbackHTTP: true,
		ArtifactFetcher:   &selfupdate.HTTPArtifactFetcher{AllowLoopbackHTTP: true},
		Verifier:          selfupdate.Ed25519Verifier{Keys: map[string]ed25519.PublicKey{"k1": pub}},
		Clock:             clk,
		OnRestartRequested: func(_ context.Context, staged selfupdate.StagedUpdate) error {
			restartedVersion = staged.Version
			return nil
		},
	})

	// No staged update yet -> ErrNoStagedUpdate.
	if _, err := coord.PrepareDesktopLockstep(ctx, selfupdate.LockstepHandoffRequest{DesktopTargetVersion: "0.2.0"}); !errors.Is(err, selfupdate.ErrNoStagedUpdate) {
		t.Fatalf("handoff before staging err = %v, want ErrNoStagedUpdate", err)
	}

	// Stage 0.2.0.
	staged, err := coord.StageUpdate(ctx, signReleaseManifest(t, priv, "k1", selfupdate.ReleaseManifest{
		Platform:  prodcap.PlatformHugod,
		Version:   "0.2.0",
		URL:       artifactSrv.URL + "/bin",
		SHA256:    payloadHash,
		SizeBytes: int64(len(payload)),
	}))
	if err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}

	// Desktop version mismatch -> ErrVersionMismatch.
	if _, err := coord.PrepareDesktopLockstep(ctx, selfupdate.LockstepHandoffRequest{DesktopTargetVersion: "0.2.1"}); !errors.Is(err, selfupdate.ErrVersionMismatch) {
		t.Fatalf("mismatched desktop version err = %v, want ErrVersionMismatch", err)
	}

	// Matching Desktop target version (including 5-part HUGO build version matching 0.2.0.0) -> succeeds.
	receipt, err := coord.PrepareDesktopLockstep(ctx, selfupdate.LockstepHandoffRequest{DesktopTargetVersion: "0.2.0.0.abcdef123"})
	if err != nil {
		t.Fatalf("PrepareDesktopLockstep: %v", err)
	}
	if receipt.TargetVersion != "0.2.0" || receipt.SHA256 != payloadHash || receipt.HandoffToken == "" {
		t.Fatalf("unexpected lockstep receipt: %+v", receipt)
	}
	if st := coord.Status(); st.State != selfupdate.StateHandoffReady {
		t.Fatalf("state = %q, want %q", st.State, selfupdate.StateHandoffReady)
	}

	// Invalid handoff token rejected.
	if err := coord.ConfirmLockstepApply(ctx, "wrong-token"); !errors.Is(err, selfupdate.ErrInvalidHandoffToken) {
		t.Fatalf("bad handoff token err = %v, want ErrInvalidHandoffToken", err)
	}

	// Valid handoff token triggers OnRestartRequested and transitions to StateRestarting.
	if err := coord.ConfirmLockstepApply(ctx, receipt.HandoffToken); err != nil {
		t.Fatalf("ConfirmLockstepApply: %v", err)
	}
	if restartedVersion != "0.2.0" {
		t.Fatalf("restartedVersion = %q, want 0.2.0", restartedVersion)
	}
	if st := coord.Status(); st.State != selfupdate.StateRestarting {
		t.Fatalf("state after apply = %q, want %q", st.State, selfupdate.StateRestarting)
	}

	// Rollback restores rolled_back cleanly.
	if err := coord.Rollback(ctx, "desktop_installer_canceled"); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if st := coord.Status(); st.State != selfupdate.StateRolledBack {
		t.Fatalf("state after rollback = %q, want %q", st.State, selfupdate.StateRolledBack)
	}

	// TOCTOU defense: tamper with staged binary on disk -> PrepareDesktopLockstep rejects with ErrChecksumMismatch!
	if err := os.WriteFile(staged.BinaryPath, []byte("tampered"), 0o700); err != nil {
		t.Fatalf("tamper file: %v", err)
	}
	if _, err := coord.PrepareDesktopLockstep(ctx, selfupdate.LockstepHandoffRequest{DesktopTargetVersion: "0.2.0"}); !errors.Is(err, selfupdate.ErrChecksumMismatch) {
		t.Fatalf("tampered staged binary err = %v, want ErrChecksumMismatch", err)
	}
}

// TestAC4_WireHugodLifecycle verifies selfupdate.Wire integrates cleanly with
// internal/bot/app.App, polls on startup, emits client.update.required, and
// shuts down cleanly via App.Close without leaking goroutines.
func TestAC4_WireHugodLifecycle(t *testing.T) {
	ctx := context.Background()
	bus := fakes.NewMemoryBus(ports.RealClock{})
	sub, err := bus.Subscribe(ctx, selfupdate.EventTypeClientUpdateRequired)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(prodcap.ClientVersionPolicy{
			Platform:            prodcap.PlatformHugod,
			MinSupportedVersion: "9.9.9",
			RecommendedVersion:  "9.9.9",
			ForceUpdate:         true,
			UpdateURL:           "https://hugo.localtest.me/update/hugod",
			Message:             "Wire test update required",
			UpdatedBy:           "operator@hugo.test",
			UpdatedAt:           time.Now().UTC(),
		})
	}))
	defer srv.Close()

	secrets := fakes.NewMemorySecrets(map[string]string{
		"env:HUGO_SELFUPDATE_URL":           srv.URL,
		"env:HUGO_SELFUPDATE_POLL_INTERVAL": "1h",
	})

	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SkipSQLite:       true,
		DisableTelemetry: true,
		InstallToken:     "test-install-token",
		Env:              "local",
		Secrets:          secrets,
		Bus:              bus,
		Registrars:       []func(*botapp.App) error{selfupdate.Wire},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}

	select {
	case msg := <-sub.Messages():
		var evt selfupdate.ClientUpdateRequiredEvent
		if err := json.Unmarshal(msg.Payload, &evt); err != nil {
			t.Fatalf("unmarshal event: %v", err)
		}
		if evt.Data.Platform != prodcap.PlatformHugod || evt.Data.MinSupportedVersion != "9.9.9" {
			t.Fatalf("unexpected event: %+v", evt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for wired hugod poller to emit client.update.required")
	}

	closeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := a.Close(closeCtx); err != nil {
		t.Fatalf("botapp.Close: %v", err)
	}
}

type policyFetcherFunc func(ctx context.Context, platform prodcap.Platform, currentVersion string) (prodcap.ClientVersionPolicy, error)

func (f policyFetcherFunc) FetchPolicy(ctx context.Context, platform prodcap.Platform, currentVersion string) (prodcap.ClientVersionPolicy, error) {
	return f(ctx, platform, currentVersion)
}

func waitForCount(t *testing.T, counter *atomic.Int32, want int32, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if counter.Load() >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("counter = %d, want >= %d after %v", counter.Load(), want, timeout)
}

// TestRegression_ForceUpdateHigherRecommendedReportsEffectiveTargetVersion
// covers Bugbot Round 1 Finding 2 (MEDIUM) on hugod: when ForceUpdate is true
// and RecommendedVersion > MinSupportedVersion, LockstepState.TargetVersion and
// client.update.required must report max(MinSupportedVersion, RecommendedVersion).
func TestRegression_ForceUpdateHigherRecommendedReportsEffectiveTargetVersion(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 10, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk)

	sub, err := bus.Subscribe(ctx, selfupdate.EventTypeClientUpdateRequired)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	coord := selfupdate.New(selfupdate.Config{
		CurrentVersion: "0.2.5.0.dev",
		Platform:       prodcap.PlatformHugod,
		StagingDir:     t.TempDir(),
		Bus:            bus,
		Clock:          clk,
		PolicyFetcher: policyFetcherFunc(func(_ context.Context, p prodcap.Platform, _ string) (prodcap.ClientVersionPolicy, error) {
			return prodcap.ClientVersionPolicy{
				Platform:            p,
				MinSupportedVersion: "0.2.0",
				RecommendedVersion:  "0.3.0",
				ForceUpdate:         true,
				UpdateURL:           "https://hugo.localtest.me/update/hugod",
				Message:             "Mandatory upgrade to 0.3.0",
				UpdatedAt:           clk.Now(),
			}, nil
		}),
	})

	res, err := coord.PollOnce(ctx)
	if err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	if !res.EventEmitted {
		t.Fatal("expected client.update.required event emitted")
	}
	if res.Evaluation.MinSupportedVersion != "0.3.0" {
		t.Fatalf("PollResult.Evaluation.MinSupportedVersion = %q, want 0.3.0", res.Evaluation.MinSupportedVersion)
	}
	if st := coord.Status(); st.Lockstep.TargetVersion != "0.3.0" {
		t.Fatalf("Lockstep.TargetVersion = %q, want 0.3.0", st.Lockstep.TargetVersion)
	}

	select {
	case msg := <-sub.Messages():
		var evt selfupdate.ClientUpdateRequiredEvent
		if err := json.Unmarshal(msg.Payload, &evt); err != nil {
			t.Fatalf("unmarshal event: %v", err)
		}
		if evt.Data.MinSupportedVersion != "0.3.0" || evt.Data.RecommendedVersion != "0.3.0" {
			t.Fatalf("event min/rec = %q/%q, want 0.3.0/0.3.0", evt.Data.MinSupportedVersion, evt.Data.RecommendedVersion)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for client.update.required event")
	}

	// Contrast case: ForceUpdate=false with 0.1.0 < min 0.2.0 < rec 0.3.0 must
	// keep TargetVersion = 0.2.0.
	coordNoForce := selfupdate.New(selfupdate.Config{
		CurrentVersion: "0.1.0.0.dev",
		Platform:       prodcap.PlatformHugod,
		StagingDir:     t.TempDir(),
		Clock:          clk,
		PolicyFetcher: policyFetcherFunc(func(_ context.Context, p prodcap.Platform, _ string) (prodcap.ClientVersionPolicy, error) {
			return prodcap.ClientVersionPolicy{
				Platform:            p,
				MinSupportedVersion: "0.2.0",
				RecommendedVersion:  "0.3.0",
				ForceUpdate:         false,
				UpdateURL:           "https://hugo.localtest.me/update/hugod",
				UpdatedAt:           clk.Now(),
			}, nil
		}),
	})
	if _, err := coordNoForce.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce(ForceUpdate=false): %v", err)
	}
	if st := coordNoForce.Status(); st.Lockstep.TargetVersion != "0.2.0" {
		t.Fatalf("ForceUpdate=false TargetVersion = %q, want 0.2.0", st.Lockstep.TargetVersion)
	}
}

// TestRegression_RehydratePersistedLockstepAndPreserveAcrossPolls covers Bugbot
// Round 1 Finding 3 (MEDIUM): New must rehydrate persisted lockstep.json and
// current.json from StagingDir before Wire's initial PollOnce runs, and polls
// must preserve active staged/handoff state when the staged version satisfies
// the policy target.
func TestRegression_RehydratePersistedLockstepAndPreserveAcrossPolls(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 20, 0, 0, time.UTC))
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	payload := []byte("hugod-0.2.0-rehydrate-payload")
	artSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer artSrv.Close()

	stagingDir := t.TempDir()
	coord1 := selfupdate.New(selfupdate.Config{
		CurrentVersion:    "0.1.0",
		Platform:          prodcap.PlatformHugod,
		StagingDir:        stagingDir,
		AllowLoopbackHTTP: true,
		ArtifactFetcher:   &selfupdate.HTTPArtifactFetcher{AllowLoopbackHTTP: true},
		Verifier:          selfupdate.Ed25519Verifier{Keys: map[string]ed25519.PublicKey{"k1": pub}},
		Clock:             clk,
	})

	manifest := selfupdate.ReleaseManifest{
		Platform:  prodcap.PlatformHugod,
		Version:   "0.2.0",
		URL:       artSrv.URL + "/hugod-0.2.0",
		SHA256:    sha256Hex(payload),
		SizeBytes: int64(len(payload)),
	}
	if _, err := coord1.StageUpdate(ctx, signReleaseManifest(t, priv, "k1", manifest)); err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}
	receipt, err := coord1.PrepareDesktopLockstep(ctx, selfupdate.LockstepHandoffRequest{
		DesktopTargetVersion: "0.2.0",
	})
	if err != nil {
		t.Fatalf("PrepareDesktopLockstep: %v", err)
	}

	// Simulate hugod process restart BEFORE the upgrade is applied.
	var (
		polMu      sync.Mutex
		minVersion = "0.2.0"
	)
	var restartApplied atomic.Int32
	coord2 := selfupdate.New(selfupdate.Config{
		CurrentVersion: "0.1.0",
		Platform:       prodcap.PlatformHugod,
		StagingDir:     stagingDir,
		Clock:          clk,
		PolicyFetcher: policyFetcherFunc(func(_ context.Context, p prodcap.Platform, _ string) (prodcap.ClientVersionPolicy, error) {
			polMu.Lock()
			mv := minVersion
			polMu.Unlock()
			return prodcap.ClientVersionPolicy{
				Platform:            p,
				MinSupportedVersion: mv,
				RecommendedVersion:  mv,
				ForceUpdate:         true,
				UpdateURL:           "https://hugo.localtest.me/update/hugod",
				UpdatedAt:           clk.Now(),
			}, nil
		}),
		OnRestartRequested: func(_ context.Context, staged selfupdate.StagedUpdate) error {
			if staged.Version != "0.2.0" {
				t.Errorf("OnRestartRequested version = %q, want 0.2.0", staged.Version)
			}
			restartApplied.Add(1)
			return nil
		},
	})

	// Immediately after New, persisted StateHandoffReady + staged + token hash must be loaded.
	st := coord2.Status()
	if st.State != selfupdate.StateHandoffReady {
		t.Fatalf("rehydrated state = %q, want %q", st.State, selfupdate.StateHandoffReady)
	}
	if st.Staged == nil || st.Staged.Version != "0.2.0" {
		t.Fatalf("rehydrated staged = %+v, want version 0.2.0", st.Staged)
	}
	if st.Lockstep.DesktopTargetVersion != "0.2.0" || st.Lockstep.HandoffTokenHash == "" {
		t.Fatalf("rehydrated lockstep = %+v, want desktop_target=0.2.0 and non-empty token hash", st.Lockstep)
	}

	// Initial startup PollOnce for the same target (0.2.0) MUST preserve StateHandoffReady
	// and NOT clobber lockstep.json or handoffTokenHash!
	if _, err := coord2.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce after rehydrate: %v", err)
	}
	if st := coord2.Status(); st.State != selfupdate.StateHandoffReady || st.Lockstep.HandoffTokenHash == "" {
		t.Fatalf("state after matching PollOnce = %+v, want preserved StateHandoffReady with token hash", st)
	}

	// Pre-restart handoff token must still work after restart + initial poll!
	if err := coord2.ConfirmLockstepApply(ctx, receipt.HandoffToken); err != nil {
		t.Fatalf("ConfirmLockstepApply with pre-restart token: %v", err)
	}
	if restartApplied.Load() != 1 {
		t.Fatalf("restartApplied = %d, want 1", restartApplied.Load())
	}

	// If operator later raises policy strictly above staged 0.2.0 -> 0.3.0 while
	// awaiting Desktop in StateStagedAwaitingDesktop, PollOnce must transition to
	// StateUpdateRequired with TargetVersion=0.3.0 so stale staged binary isn't used.
	stagingDir2 := t.TempDir()
	coord3 := selfupdate.New(selfupdate.Config{
		CurrentVersion:    "0.1.0",
		Platform:          prodcap.PlatformHugod,
		StagingDir:        stagingDir2,
		AllowLoopbackHTTP: true,
		ArtifactFetcher:   &selfupdate.HTTPArtifactFetcher{AllowLoopbackHTTP: true},
		Verifier:          selfupdate.Ed25519Verifier{Keys: map[string]ed25519.PublicKey{"k1": pub}},
		Clock:             clk,
	})
	if _, err := coord3.StageUpdate(ctx, signReleaseManifest(t, priv, "k1", manifest)); err != nil {
		t.Fatalf("StageUpdate(coord3): %v", err)
	}
	// Remove lockstep.json to also exercise current.json-only rehydration.
	if err := os.Remove(filepath.Join(stagingDir2, "lockstep.json")); err != nil {
		t.Fatalf("remove lockstep.json: %v", err)
	}
	coord4 := selfupdate.New(selfupdate.Config{
		CurrentVersion: "0.1.0",
		Platform:       prodcap.PlatformHugod,
		StagingDir:     stagingDir2,
		Clock:          clk,
		PolicyFetcher: policyFetcherFunc(func(_ context.Context, p prodcap.Platform, _ string) (prodcap.ClientVersionPolicy, error) {
			return prodcap.ClientVersionPolicy{
				Platform:            p,
				MinSupportedVersion: "0.3.0",
				RecommendedVersion:  "0.3.0",
				ForceUpdate:         true,
				UpdatedAt:           clk.Now(),
			}, nil
		}),
	})
	if st := coord4.Status(); st.State != selfupdate.StateStagedAwaitingDesktop || st.Staged == nil || st.Staged.Version != "0.2.0" {
		t.Fatalf("current.json-only rehydrate = %+v, want StateStagedAwaitingDesktop v0.2.0", st)
	}
	if _, err := coord4.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce(0.3.0 superseding 0.2.0): %v", err)
	}
	if st := coord4.Status(); st.State != selfupdate.StateUpdateRequired || st.Lockstep.TargetVersion != "0.3.0" {
		t.Fatalf("superseded staged state = %+v, want StateUpdateRequired target=0.3.0", st)
	}

	// Once hugod actually restarts as 0.2.0, New starts cleanly in StateIdle!
	coordUpgraded := selfupdate.New(selfupdate.Config{
		CurrentVersion: "0.2.0",
		Platform:       prodcap.PlatformHugod,
		StagingDir:     stagingDir,
		Clock:          clk,
	})
	if st := coordUpgraded.Status(); st.State != selfupdate.StateIdle {
		t.Fatalf("upgraded hugod state = %q, want %q", st.State, selfupdate.StateIdle)
	}
}

// TestRegression_FailedRestartCallbackRollsBackHandoffStateAndToken covers
// Bugbot Round 1 Finding 4 (MEDIUM): when OnRestartRequested fails transiently,
// ConfirmLockstepApply must roll back state, lockstep.json, and handoffTokenHash
// to StateHandoffReady so retrying with the same token succeeds instead of
// wedging in StateRestarting.
func TestRegression_FailedRestartCallbackRollsBackHandoffStateAndToken(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 30, 0, 0, time.UTC))
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	payload := []byte("hugod-0.2.0-restart-rollback")
	artSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer artSrv.Close()

	var (
		failRestart atomic.Bool
		hookCalls   atomic.Int32
	)
	failRestart.Store(true)
	errDrainBusy := errors.New("drain busy: active bot run in progress")

	stagingDir := t.TempDir()
	coord := selfupdate.New(selfupdate.Config{
		CurrentVersion:    "0.1.0",
		Platform:          prodcap.PlatformHugod,
		StagingDir:        stagingDir,
		AllowLoopbackHTTP: true,
		ArtifactFetcher:   &selfupdate.HTTPArtifactFetcher{AllowLoopbackHTTP: true},
		Verifier:          selfupdate.Ed25519Verifier{Keys: map[string]ed25519.PublicKey{"k1": pub}},
		Clock:             clk,
		OnRestartRequested: func(_ context.Context, _ selfupdate.StagedUpdate) error {
			hookCalls.Add(1)
			if failRestart.Load() {
				return errDrainBusy
			}
			return nil
		},
	})

	manifest := selfupdate.ReleaseManifest{
		Platform:  prodcap.PlatformHugod,
		Version:   "0.2.0",
		URL:       artSrv.URL + "/hugod-0.2.0",
		SHA256:    sha256Hex(payload),
		SizeBytes: int64(len(payload)),
	}
	if _, err := coord.StageUpdate(ctx, signReleaseManifest(t, priv, "k1", manifest)); err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}
	receipt, err := coord.PrepareDesktopLockstep(ctx, selfupdate.LockstepHandoffRequest{
		DesktopTargetVersion: "0.2.0",
	})
	if err != nil {
		t.Fatalf("PrepareDesktopLockstep: %v", err)
	}
	initialTokenHash := coord.Status().Lockstep.HandoffTokenHash
	if initialTokenHash == "" {
		t.Fatal("expected non-empty initial HandoffTokenHash")
	}

	// First ConfirmLockstepApply fails inside OnRestartRequested.
	if err := coord.ConfirmLockstepApply(ctx, receipt.HandoffToken); !errors.Is(err, errDrainBusy) {
		t.Fatalf("first ConfirmLockstepApply err = %v, want %v", err, errDrainBusy)
	}

	// In-memory state AND persisted lockstep.json must be rolled back to StateHandoffReady
	// with the handoff token hash intact!
	st := coord.Status()
	if st.State != selfupdate.StateHandoffReady {
		t.Fatalf("state after failed restart hook = %q, want %q", st.State, selfupdate.StateHandoffReady)
	}
	if st.Lockstep.State != selfupdate.StateHandoffReady || st.Lockstep.HandoffTokenHash != initialTokenHash {
		t.Fatalf("lockstep after failed restart = %+v, want state=handoff_ready with intact token hash", st.Lockstep)
	}

	rawLockstep, err := os.ReadFile(filepath.Join(stagingDir, "lockstep.json"))
	if err != nil {
		t.Fatalf("read lockstep.json after rollback: %v", err)
	}
	var diskLockstep selfupdate.LockstepState
	if err := json.Unmarshal(rawLockstep, &diskLockstep); err != nil {
		t.Fatalf("unmarshal lockstep.json: %v", err)
	}
	if diskLockstep.State != selfupdate.StateHandoffReady || diskLockstep.HandoffTokenHash != initialTokenHash {
		t.Fatalf("disk lockstep.json = %+v, want state=handoff_ready with intact token hash", diskLockstep)
	}

	// Retry concurrently with the SAME token once the transient drain issue clears:
	// exactly one goroutine must succeed and consume the one-time token!
	failRestart.Store(false)
	const workers = 4
	var (
		wg        sync.WaitGroup
		succeeded atomic.Int32
		invalid   atomic.Int32
	)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			err := coord.ConfirmLockstepApply(ctx, receipt.HandoffToken)
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, selfupdate.ErrInvalidHandoffToken):
				invalid.Add(1)
			default:
				t.Errorf("unexpected concurrent ConfirmLockstepApply err: %v", err)
			}
		}()
	}
	wg.Wait()

	if succeeded.Load() != 1 || invalid.Load() != workers-1 {
		t.Fatalf("concurrent retry results: succeeded=%d invalid=%d, want 1 and %d", succeeded.Load(), invalid.Load(), workers-1)
	}
	if hookCalls.Load() != 2 {
		t.Fatalf("hookCalls = %d, want 2 (1 failed + 1 retry)", hookCalls.Load())
	}
	if st := coord.Status(); st.State != selfupdate.StateRestarting || st.Lockstep.HandoffTokenHash != "" {
		t.Fatalf("final state after successful retry = %+v, want StateRestarting with consumed token", st)
	}
}

// TestRegression_IncompleteRestartRecoversInsteadOfWedgingPolls covers Bugbot
// Round 2 Finding 3 (MEDIUM): when hugod restarts in persisted StateRestarting
// while CurrentVersion < TargetVersion (OS/supervisor restart did not switch to
// the target binary), New must recover cleanly to StateUpdateRequired instead of
// wedging across subsequent policy polls; and live StateRestarting must also
// recover if a newer mandatory version supersedes the staged binary.
func TestRegression_IncompleteRestartRecoversInsteadOfWedgingPolls(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 20, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk)

	// Case 1: Persisted StateRestarting on disk, process restarts STILL running 0.1.0.
	stagingDir := t.TempDir()
	persisted := selfupdate.LockstepState{
		State:          selfupdate.StateRestarting,
		CurrentVersion: "0.1.0",
		TargetVersion:  "0.2.0",
		UpdatedAt:      clk.Now().UTC(),
	}
	raw, err := json.Marshal(persisted)
	if err != nil {
		t.Fatalf("marshal lockstep: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stagingDir, "lockstep.json"), raw, 0o600); err != nil {
		t.Fatalf("write lockstep.json: %v", err)
	}

	coord := selfupdate.New(selfupdate.Config{
		CurrentVersion: "0.1.0",
		Platform:       prodcap.PlatformHugod,
		StagingDir:     stagingDir,
		Bus:            bus,
		Clock:          clk,
		PolicyFetcher: policyFetcherFunc(func(_ context.Context, p prodcap.Platform, _ string) (prodcap.ClientVersionPolicy, error) {
			return prodcap.ClientVersionPolicy{
				Platform:            p,
				MinSupportedVersion: "0.3.0",
				RecommendedVersion:  "", // also verify omitted recommended version!
				ForceUpdate:         true,
				UpdateURL:           "https://hugo.localtest.me/update/hugod",
				UpdatedAt:           clk.Now(),
			}, nil
		}),
	})

	st := coord.Status()
	if st.State != selfupdate.StateUpdateRequired {
		t.Fatalf("rehydrated incomplete restart state = %q, want %q", st.State, selfupdate.StateUpdateRequired)
	}
	if st.Lockstep.LastError != "incomplete_restart" || st.Lockstep.TargetVersion != "0.2.0" {
		t.Fatalf("rehydrated incomplete restart lockstep = %+v, want last_error=incomplete_restart target=0.2.0", st.Lockstep)
	}

	// Verify disk lockstep.json was updated out of StateRestarting.
	diskRaw, err := os.ReadFile(filepath.Join(stagingDir, "lockstep.json"))
	if err != nil {
		t.Fatalf("read recovered lockstep.json: %v", err)
	}
	var diskState selfupdate.LockstepState
	if err := json.Unmarshal(diskRaw, &diskState); err != nil {
		t.Fatalf("unmarshal recovered lockstep.json: %v", err)
	}
	if diskState.State != selfupdate.StateUpdateRequired {
		t.Fatalf("disk recovered state = %q, want %q", diskState.State, selfupdate.StateUpdateRequired)
	}

	// Subsequent PollOnce raising target to 0.3.0 must advance TargetVersion cleanly.
	res, err := coord.PollOnce(ctx)
	if err != nil {
		t.Fatalf("PollOnce after incomplete restart recovery: %v", err)
	}
	if !res.EventEmitted {
		t.Fatal("expected client.update.required event after recovery poll")
	}
	if st := coord.Status(); st.State != selfupdate.StateUpdateRequired || st.Lockstep.TargetVersion != "0.3.0" {
		t.Fatalf("post-poll state = %+v, want StateUpdateRequired target=0.3.0", st)
	}

	// Case 2: Live in-process StateRestarting superseded by a newer mandatory 0.4.0 policy.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	payload := []byte("hugod-0.2.0-live-restarting")
	artSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer artSrv.Close()

	liveCoord := selfupdate.New(selfupdate.Config{
		CurrentVersion:    "0.1.0",
		Platform:          prodcap.PlatformHugod,
		StagingDir:        t.TempDir(),
		AllowLoopbackHTTP: true,
		ArtifactFetcher:   &selfupdate.HTTPArtifactFetcher{AllowLoopbackHTTP: true},
		Verifier:          selfupdate.Ed25519Verifier{Keys: map[string]ed25519.PublicKey{"k1": pub}},
		Clock:             clk,
		PolicyFetcher: policyFetcherFunc(func(_ context.Context, p prodcap.Platform, _ string) (prodcap.ClientVersionPolicy, error) {
			return prodcap.ClientVersionPolicy{
				Platform:            p,
				MinSupportedVersion: "0.4.0",
				RecommendedVersion:  "0.4.0",
				ForceUpdate:         true,
				UpdatedAt:           clk.Now(),
			}, nil
		}),
	})
	manifest := selfupdate.ReleaseManifest{
		Platform:  prodcap.PlatformHugod,
		Version:   "0.2.0",
		URL:       artSrv.URL + "/hugod-0.2.0",
		SHA256:    sha256Hex(payload),
		SizeBytes: int64(len(payload)),
	}
	if _, err := liveCoord.StageUpdate(ctx, signReleaseManifest(t, priv, "k1", manifest)); err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}
	receipt, err := liveCoord.PrepareDesktopLockstep(ctx, selfupdate.LockstepHandoffRequest{DesktopTargetVersion: "0.2.0"})
	if err != nil {
		t.Fatalf("PrepareDesktopLockstep: %v", err)
	}
	if err := liveCoord.ConfirmLockstepApply(ctx, receipt.HandoffToken); err != nil {
		t.Fatalf("ConfirmLockstepApply: %v", err)
	}
	if st := liveCoord.Status(); st.State != selfupdate.StateRestarting {
		t.Fatalf("pre-poll live state = %q, want StateRestarting", st.State)
	}
	if _, err := liveCoord.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce(0.4.0) during live StateRestarting: %v", err)
	}
	if st := liveCoord.Status(); st.State != selfupdate.StateUpdateRequired || st.Lockstep.TargetVersion != "0.4.0" {
		t.Fatalf("live StateRestarting after newer 0.4.0 poll = %+v, want StateUpdateRequired target=0.4.0", st)
	}
}

// TestRegression_StaleCurrentJSONNeverDiscardsNewerLockstepState covers Bugbot
// Round 2 Finding 4 (MEDIUM): an already-installed current.json left behind from
// a previous upgrade must be cleaned up/ignored and must NEVER discard newer
// lockstep.json state, target version, or rollback/error history when
// persisted.Staged == nil.
func TestRegression_StaleCurrentJSONNeverDiscardsNewerLockstepState(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 30, 0, 0, time.UTC))

	writeStagedArtifact := func(t *testing.T, stagingDir, ver string) selfupdate.StagedUpdate {
		t.Helper()
		binDir := filepath.Join(stagingDir, "staged", ver)
		if err := os.MkdirAll(binDir, 0o700); err != nil {
			t.Fatalf("mkdir staged: %v", err)
		}
		binPath := filepath.Join(binDir, "hugod")
		data := []byte("hugod-bin-" + ver)
		if err := os.WriteFile(binPath, data, 0o700); err != nil {
			t.Fatalf("write staged bin: %v", err)
		}
		staged := selfupdate.StagedUpdate{
			Platform:   prodcap.PlatformHugod,
			Version:    ver,
			BinaryPath: binPath,
			SHA256:     sha256Hex(data),
			SizeBytes:  int64(len(data)),
			StagedAt:   clk.Now().UTC(),
		}
		raw, _ := json.Marshal(staged)
		if err := os.WriteFile(filepath.Join(stagingDir, "current.json"), raw, 0o600); err != nil {
			t.Fatalf("write current.json: %v", err)
		}
		return staged
	}

	// Subtest 1: Already upgraded to 0.2.0, stale current.json (0.2.0) lingers
	// on disk while lockstep.json records StateUpdateRequired for 0.3.0.
	t.Run("AlreadyInstalledCurrentJSONCleanedUpAndPreservesUpdateRequired", func(t *testing.T) {
		stagingDir := t.TempDir()
		writeStagedArtifact(t, stagingDir, "0.2.0")

		ls := selfupdate.LockstepState{
			State:          selfupdate.StateUpdateRequired,
			CurrentVersion: "0.2.0",
			TargetVersion:  "0.3.0",
			UpdatedAt:      clk.Now().UTC(),
		}
		rawLS, _ := json.Marshal(ls)
		if err := os.WriteFile(filepath.Join(stagingDir, "lockstep.json"), rawLS, 0o600); err != nil {
			t.Fatalf("write lockstep.json: %v", err)
		}

		coord := selfupdate.New(selfupdate.Config{
			CurrentVersion: "0.2.0",
			Platform:       prodcap.PlatformHugod,
			StagingDir:     stagingDir,
			Clock:          clk,
		})
		st := coord.Status()
		if st.State != selfupdate.StateUpdateRequired || st.Lockstep.TargetVersion != "0.3.0" || st.Staged != nil {
			t.Fatalf("rehydrated state = %+v, want StateUpdateRequired target=0.3.0 staged=nil", st)
		}
		if _, err := os.Stat(filepath.Join(stagingDir, "current.json")); !os.IsNotExist(err) {
			t.Fatalf("expected stale current.json to be cleaned up, stat err=%v", err)
		}
	})

	// Subtest 2: Already upgraded to 0.2.0, stale current.json (0.2.0) lingers
	// while lockstep.json records StateRolledBack + LastError for target 0.3.0.
	t.Run("AlreadyInstalledCurrentJSONPreservesRollbackHistory", func(t *testing.T) {
		stagingDir := t.TempDir()
		writeStagedArtifact(t, stagingDir, "0.2.0")

		ls := selfupdate.LockstepState{
			State:          selfupdate.StateRolledBack,
			CurrentVersion: "0.2.0",
			TargetVersion:  "0.3.0",
			LastError:      "desktop_installer_canceled",
			UpdatedAt:      clk.Now().UTC(),
		}
		rawLS, _ := json.Marshal(ls)
		if err := os.WriteFile(filepath.Join(stagingDir, "lockstep.json"), rawLS, 0o600); err != nil {
			t.Fatalf("write lockstep.json: %v", err)
		}

		coord := selfupdate.New(selfupdate.Config{
			CurrentVersion: "0.2.0",
			Platform:       prodcap.PlatformHugod,
			StagingDir:     stagingDir,
			Clock:          clk,
		})
		st := coord.Status()
		if st.State != selfupdate.StateRolledBack || st.Lockstep.TargetVersion != "0.3.0" || st.Lockstep.LastError != "desktop_installer_canceled" {
			t.Fatalf("rehydrated rollback state = %+v, want StateRolledBack target=0.3.0 error=desktop_installer_canceled", st)
		}
	})

	// Subtest 3: Running 0.1.0 with an older current.json (0.2.0) while
	// lockstep.json explicitly recorded StateFailed for target 0.3.0 (Staged: nil).
	t.Run("OlderCurrentJSONDoesNotOverwriteFailedLockstepStateWhenPersistedStagedNil", func(t *testing.T) {
		stagingDir := t.TempDir()
		writeStagedArtifact(t, stagingDir, "0.2.0")

		ls := selfupdate.LockstepState{
			State:          selfupdate.StateFailed,
			CurrentVersion: "0.1.0",
			TargetVersion:  "0.3.0",
			LastError:      "checksum_mismatch",
			Staged:         nil,
			UpdatedAt:      clk.Now().UTC(),
		}
		rawLS, _ := json.Marshal(ls)
		if err := os.WriteFile(filepath.Join(stagingDir, "lockstep.json"), rawLS, 0o600); err != nil {
			t.Fatalf("write lockstep.json: %v", err)
		}

		coord := selfupdate.New(selfupdate.Config{
			CurrentVersion: "0.1.0",
			Platform:       prodcap.PlatformHugod,
			StagingDir:     stagingDir,
			Clock:          clk,
		})
		st := coord.Status()
		if st.State != selfupdate.StateFailed || st.Lockstep.TargetVersion != "0.3.0" || st.Lockstep.LastError != "checksum_mismatch" || st.Staged != nil {
			t.Fatalf("rehydrated failed state = %+v, want StateFailed target=0.3.0 error=checksum_mismatch staged=nil", st)
		}
	})
}
