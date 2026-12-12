package boxproto_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type recordingBus struct {
	mu       sync.Mutex
	messages []ports.BusMessage
}

func (b *recordingBus) Publish(_ context.Context, topic string, payload []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.messages = append(b.messages, ports.BusMessage{
		Topic:       topic,
		Payload:     append([]byte(nil), payload...),
		PublishedAt: time.Now().UTC(),
	})
	return nil
}

func (b *recordingBus) Subscribe(_ context.Context, _ string) (ports.Subscription, error) {
	return nil, errors.New("not implemented in recordingBus")
}

func (b *recordingBus) snapshot() []ports.BusMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]ports.BusMessage, len(b.messages))
	copy(out, b.messages)
	return out
}

func startTestBoxServer(t *testing.T, cfg boxproto.ServerConfig) (*boxproto.Server, *httptest.Server) {
	t.Helper()
	srv, err := boxproto.NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		_ = srv.Close()
		ts.Close()
	})
	return srv, ts
}

// TestAC1_ConnectHealthAndPinKey covers BOX-TRANSPORT AC-1:
// Given a correct token, when hugod connects, then the Health RPC returns the
// box version and the Ed25519 identity key is pinned; wrong/missing tokens fail
// closed with HTTP 401 without leaking token material.
func TestAC1_ConnectHealthAndPinKey(t *testing.T) {
	const boxToken = "box_tok_ac1_secret_9a8b7c6d5e4f"
	var serverLogs bytes.Buffer
	srvLogger := telemetry.NewLogger(
		"hugo-boxd",
		telemetry.WithLogOutput(&serverLogs),
		telemetry.WithDisableOTelLogBridge(),
	)

	keyFile := filepath.Join(t.TempDir(), "box-identity.pem")
	srv, ts := startTestBoxServer(t, boxproto.ServerConfig{
		Token:   boxToken,
		KeyFile: keyFile,
		HomeDir: t.TempDir(),
		Logger:  srvLogger,
	})

	if runtime.GOOS != "windows" {
		info, err := os.Stat(keyFile)
		if err != nil {
			t.Fatalf("stat identity key file: %v", err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("identity key permissions = %o, want 0600", mode)
		}
	}

	ctx := context.Background()
	pinPath := filepath.Join(t.TempDir(), "pins.json")
	pinStore := boxproto.NewFilePinStore(pinPath)

	// 1. Correct token: connect, verify Health RPC version, and verify key pin.
	client, err := boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-local-1",
		Endpoint:   ports.Endpoint{URL: ts.URL},
		Token:      boxToken,
		PinStore:   pinStore,
	})
	if err != nil {
		t.Fatalf("Dial with valid token: %v", err)
	}
	defer client.Close()

	if client.ViaRelay() {
		t.Fatalf("expected direct connection, got via_relay=true")
	}

	health, err := client.Health(ctx)
	if err != nil {
		t.Fatalf("Health RPC: %v", err)
	}
	if health.Version != buildinfo.FullVersion() {
		t.Fatalf("Health.Version = %q, want %q", health.Version, buildinfo.FullVersion())
	}
	if health.Commit != buildinfo.ShortHash() {
		t.Fatalf("Health.Commit = %q, want %q", health.Commit, buildinfo.ShortHash())
	}
	if health.PublicKey != srv.PublicKey() {
		t.Fatalf("Health.PublicKey = %q, want %q", health.PublicKey, srv.PublicKey())
	}

	pinned, found, err := pinStore.GetPin(ctx, "comp-local-1")
	if err != nil {
		t.Fatalf("GetPin: %v", err)
	}
	if !found || pinned != srv.PublicKey() {
		t.Fatalf("pinned key = (%q, %v), want (%q, true)", pinned, found, srv.PublicKey())
	}

	// Reconnecting to the same server with the same pinned key succeeds.
	client2, err := boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-local-1",
		Endpoint:   ports.Endpoint{URL: ts.URL},
		Token:      boxToken,
		PinStore:   pinStore,
	})
	if err != nil {
		t.Fatalf("reconnect with matching pinned key failed: %v", err)
	}
	_ = client2.Close()

	// 2. Auth failure: wrong bearer token and missing bearer token both return 401.
	const wrongToken = "wrong_tok_sentinel_11223344"
	_, err = boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-local-1",
		Endpoint:   ports.Endpoint{URL: ts.URL},
		Token:      wrongToken,
		PinStore:   pinStore,
	})
	if err == nil {
		t.Fatalf("expected Dial with wrong token to fail")
	}
	var authErr *boxproto.AuthError
	if !errors.As(err, &authErr) || authErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token error = %T (%v), want *boxproto.AuthError(401)", err, err)
	}
	if strings.Contains(err.Error(), wrongToken) || strings.Contains(err.Error(), boxToken) {
		t.Fatalf("auth error leaked secret token: %q", err.Error())
	}

	// Direct HTTP request to /box without Authorization returns 401 JSON problem.
	resp, err := http.Get(ts.URL + "/box")
	if err != nil {
		t.Fatalf("GET /box: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /box without auth status = %d, want 401", resp.StatusCode)
	}

	// Verify server logs never contain any bearer token value.
	if strings.Contains(serverLogs.String(), boxToken) || strings.Contains(serverLogs.String(), wrongToken) {
		t.Fatalf("server logs leaked bearer token: %s", serverLogs.String())
	}
}

// TestAC2_KeyPinMismatchRefusesAndRaisesEvent covers BOX-TRANSPORT AC-2:
// Given the box presents a different Ed25519 key on reconnect, when hugod
// connects, then it refuses with box_key_changed and raises an event (both via
// OnKeyChanged callback and via ports.Bus as a canonical computer.state event).
func TestAC2_KeyPinMismatchRefusesAndRaisesEvent(t *testing.T) {
	const boxToken = "box_tok_ac2_secret_ffeeddcc"

	srv1, ts1 := startTestBoxServer(t, boxproto.ServerConfig{Token: boxToken})
	srv2, ts2 := startTestBoxServer(t, boxproto.ServerConfig{Token: boxToken})
	if srv1.PublicKey() == srv2.PublicKey() {
		t.Fatalf("expected distinct Ed25519 keys for two servers")
	}

	ctx := context.Background()
	pinStore := boxproto.NewMemoryPinStore()

	// Initial connect pins srv1's public key.
	c1, err := boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-pinned",
		Endpoint:   ports.Endpoint{URL: ts1.URL},
		Token:      boxToken,
		PinStore:   pinStore,
	})
	if err != nil {
		t.Fatalf("initial Dial: %v", err)
	}
	_ = c1.Close()

	// Reconnect against srv2 (different Ed25519 key) must fail with box_key_changed.
	bus := &recordingBus{}
	var callbackEvents []boxproto.KeyChangedEvent
	var clientLogs bytes.Buffer
	clientLogger := telemetry.NewLogger(
		"hugod",
		telemetry.WithLogOutput(&clientLogs),
		telemetry.WithDisableOTelLogBridge(),
	)

	_, err = boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-pinned",
		Endpoint:   ports.Endpoint{URL: ts2.URL},
		Token:      boxToken,
		PinStore:   pinStore,
		AccountID:  "acct-acme",
		DeviceID:   "dev-1",
		Bus:        bus,
		Logger:     clientLogger,
		OnKeyChanged: func(_ context.Context, ev boxproto.KeyChangedEvent) {
			callbackEvents = append(callbackEvents, ev)
		},
	})
	if err == nil {
		t.Fatalf("expected key mismatch Dial to fail, got nil")
	}

	if !errors.Is(err, ports.ErrBoxKeyChanged) {
		t.Fatalf("error %v does not wrap ports.ErrBoxKeyChanged", err)
	}
	var keyErr *boxproto.KeyChangedError
	if !errors.As(err, &keyErr) {
		t.Fatalf("error %T is not *boxproto.KeyChangedError", err)
	}
	if keyErr.Code() != httpx.CodeBoxKeyChanged || keyErr.Code() != "box_key_changed" {
		t.Fatalf("KeyChangedError.Code() = %q, want box_key_changed", keyErr.Code())
	}
	if keyErr.ExpectedKey != srv1.PublicKey() || keyErr.PresentedKey != srv2.PublicKey() {
		t.Fatalf("unexpected keys in KeyChangedError: %+v", keyErr)
	}

	prob := httpx.MapError(err)
	if prob.Status != http.StatusConflict || prob.Code != httpx.CodeBoxKeyChanged {
		t.Fatalf("httpx.MapError = (%d, %q), want (409, box_key_changed)", prob.Status, prob.Code)
	}

	// Verify OnKeyChanged event raised.
	if len(callbackEvents) != 1 {
		t.Fatalf("callback event count = %d, want 1", len(callbackEvents))
	}
	if callbackEvents[0].ComputerID != "comp-pinned" || callbackEvents[0].PresentedKey != srv2.PublicKey() {
		t.Fatalf("unexpected callback event: %+v", callbackEvents[0])
	}

	// Verify canonical AsyncAPI EventEnvelope published to ports.Bus.
	msgs := bus.snapshot()
	if len(msgs) != 1 {
		t.Fatalf("bus message count = %d, want 1", len(msgs))
	}
	if msgs[0].Topic != string(gen.EventTypeComputerState) {
		t.Fatalf("bus topic = %q, want %q", msgs[0].Topic, gen.EventTypeComputerState)
	}
	env, ev, err := gen.DecodeEventEnvelope(msgs[0].Payload)
	if err != nil {
		t.Fatalf("DecodeEventEnvelope: %v", err)
	}
	if env.Type != string(gen.EventTypeComputerState) || env.AccountID != "acct-acme" {
		t.Fatalf("unexpected event envelope: %+v", env)
	}
	stateEv, ok := ev.(*gen.ComputerStateEvent)
	if !ok {
		t.Fatalf("event payload type = %T, want *gen.ComputerStateEvent", ev)
	}
	if stateEv.ComputerID != "comp-pinned" || stateEv.State != "error" || stateEv.Reason != "box_key_changed" {
		t.Fatalf("unexpected ComputerStateEvent: %+v", stateEv)
	}

	// Verify original pinned key was NOT overwritten.
	pinned, found, _ := pinStore.GetPin(ctx, "comp-pinned")
	if !found || pinned != srv1.PublicKey() {
		t.Fatalf("pin store mutated on mismatch: got (%q, %v), want %q", pinned, found, srv1.PublicKey())
	}

	// Verify client logs recorded box_key_changed and leaked no token.
	if !strings.Contains(clientLogs.String(), "box_key_changed") {
		t.Fatalf("expected box_key_changed in structured logs, got: %s", clientLogs.String())
	}
	if strings.Contains(clientLogs.String(), boxToken) {
		t.Fatalf("client logs leaked bearer token")
	}

	// Also verify a forged/corrupted handshake signature is rejected before pinning.
	badSigServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols:       []string{boxproto.Subprotocol},
			InsecureSkipVerify: true,
		})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_, _, err = ws.Read(r.Context())
		if err != nil {
			return
		}
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		badSig := make([]byte, ed25519.SignatureSize)
		payload, _ := json.Marshal(boxproto.HandshakeAuth{
			Protocol:  boxproto.ProtocolVersion,
			PublicKey: boxproto.EncodePublicKey(pub),
			Signature: base64.StdEncoding.EncodeToString(badSig),
			Version:   buildinfo.FullVersion(),
		})
		_ = ws.Write(r.Context(), websocket.MessageBinary, payload)
	}))
	defer badSigServer.Close()

	_, err = boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-badsig",
		Endpoint:   ports.Endpoint{URL: badSigServer.URL},
		Token:      boxToken,
	})
	if !errors.Is(err, ports.ErrBadSignature) {
		t.Fatalf("forged signature error = %v, want errors.Is(ports.ErrBadSignature)", err)
	}
}

// TestAC3_FleetHealthRowHugoBoxdUpAndMatch covers BOX-TRANSPORT AC-3:
// Given a deploy of this build, when /api/v1/healthz (backing /health) loads,
// the fleet registry exposes the hugo-boxd row (health-row-hugo-boxd) with
// status UP and parity MATCH.
func TestAC3_FleetHealthRowHugoBoxdUpAndMatch(t *testing.T) {
	_, boxTS := startTestBoxServer(t, boxproto.ServerConfig{Token: "box_tok_ac3_fleet"})

	// Verify /healthz directly exposes X-Hugo-Version and X-Hugo-Commit.
	resp, err := http.Get(boxTS.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Fatalf("%s = %q, want %q", buildinfo.HeaderVersion, got, buildinfo.FullVersion())
	}
	if got := resp.Header.Get(buildinfo.HeaderCommit); got != buildinfo.ShortHash() {
		t.Fatalf("%s = %q, want %q", buildinfo.HeaderCommit, got, buildinfo.ShortHash())
	}

	// Default registry without FLEET_ENDPOINTS omits optional hugo-boxd cleanly.
	defaultReg, err := fleet.NewRegistry(fleet.RegistryConfig{Env: "local"})
	if err != nil {
		t.Fatalf("default NewRegistry: %v", err)
	}
	for _, tgt := range defaultReg.Targets() {
		if tgt.Service == fleet.ServiceBoxd {
			t.Fatalf("optional hugo-boxd should be omitted when no endpoint override is set")
		}
	}

	// Deploying with hugo-boxd endpoint configured includes the row in fleet health.
	stubOK := httptest.NewServer(buildinfo.Handler("stub"))
	defer stubOK.Close()

	reg, err := fleet.NewRegistry(fleet.RegistryConfig{
		Env: "local",
		EndpointOverrides: map[string]string{
			fleet.ServiceCloudHub:       stubOK.URL,
			fleet.ServiceCloudScheduler: stubOK.URL,
			fleet.ServiceCloudWorker:    stubOK.URL,
			fleet.ServiceWeb:            stubOK.URL,
			fleet.ServiceBifrost:        stubOK.URL,
			fleet.ServiceOTelCollector:  stubOK.URL,
			fleet.ServiceFakes:          stubOK.URL,
			fleet.ServiceBoxd:           boxTS.URL,
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry with hugo-boxd: %v", err)
	}

	prober := fleet.NewProber(reg)
	handler := fleet.NewHandler(fleet.HandlerConfig{
		Prober:       prober,
		PublicDetail: true,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz?all=true", nil)
	req.RemoteAddr = "198.51.100.10:12345"
	all := true
	handler.GetFleetHealth(rec, req, gen.GetFleetHealthParams{All: &all})

	if rec.Code != http.StatusOK {
		t.Fatalf("/api/v1/healthz?all=true status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	var report gen.FleetReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode FleetReport: %v", err)
	}

	var found *gen.FleetServiceRow
	for i := range report.Services {
		if report.Services[i].Service == fleet.ServiceBoxd {
			found = &report.Services[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("hugo-boxd row missing from FleetReport.Services")
	}
	// In /health (HealthPage.tsx), status=="ok" renders UP and versionMatch==true renders MATCH
	// on data-testid="health-row-hugo-boxd".
	if found.Status != fleet.StatusOK {
		t.Fatalf("health-row-hugo-boxd status = %q, want %q (UP)", found.Status, fleet.StatusOK)
	}
	if !found.VersionMatch {
		t.Fatalf("health-row-hugo-boxd versionMatch = false, want true (MATCH)")
	}
	if found.Version != buildinfo.FullVersion() {
		t.Fatalf("health-row-hugo-boxd version = %q, want %q", found.Version, buildinfo.FullVersion())
	}
	if found.Kind != fleet.KindAgent {
		t.Fatalf("health-row-hugo-boxd kind = %q, want %q", found.Kind, fleet.KindAgent)
	}
	if found.Program != "Computer" || found.Module != "BOX" {
		t.Fatalf("health-row-hugo-boxd program/module = (%q, %q), want (Computer, BOX)", found.Program, found.Module)
	}
}

// TestAC4_ComputersHealthLocalPrintsUpAndFivePartVersion covers BOX-TRANSPORT AC-4:
// Verify `hugo computers health local` helper returns UP with the 5-part version
// both authenticated over /box (WebSocket+yamux+pinning) and over /healthz.
func TestAC4_ComputersHealthLocalPrintsUpAndFivePartVersion(t *testing.T) {
	const boxToken = "box_tok_ac4_local_health"
	srv, ts := startTestBoxServer(t, boxproto.ServerConfig{Token: boxToken})

	ctx := context.Background()
	pinStore := boxproto.NewMemoryPinStore()

	// Authenticated check via /box WebSocket + yamux + key pinning.
	authReport, err := boxproto.CheckComputerHealth(ctx, boxproto.ComputerHealthOptions{
		Target:   "local",
		URL:      ts.URL,
		Token:    boxToken,
		PinStore: pinStore,
	})
	if err != nil {
		t.Fatalf("CheckComputerHealth(auth): %v", err)
	}
	if authReport.Status != "UP" {
		t.Fatalf("Status = %q, want UP", authReport.Status)
	}
	if authReport.Version != buildinfo.FullVersion() {
		t.Fatalf("Version = %q, want %q", authReport.Version, buildinfo.FullVersion())
	}
	if !authReport.Authenticated || authReport.PublicKey != srv.PublicKey() {
		t.Fatalf("unexpected authenticated report: %+v", authReport)
	}

	// Unauthenticated check via /healthz.
	httpReport, err := boxproto.CheckComputerHealth(ctx, boxproto.ComputerHealthOptions{
		Target: "local",
		URL:    ts.URL,
	})
	if err != nil {
		t.Fatalf("CheckComputerHealth(healthz): %v", err)
	}
	if httpReport.Status != "UP" || httpReport.Version != buildinfo.FullVersion() || httpReport.Authenticated {
		t.Fatalf("unexpected healthz report: %+v", httpReport)
	}
}

// TestAC5_RelayFallbackMultiplexingAndErrorMapping covers BOX-TRANSPORT AC-5:
// cloud tunnel hub relay fallback (and non-fallback on auth/key errors),
// yamux stream multiplexing, streaming RPCs, and ports sentinel error mapping.
func TestAC5_RelayFallbackMultiplexingAndErrorMapping(t *testing.T) {
	const (
		boxToken   = "box_tok_ac5_relay_secret"
		relayToken = "relay_tok_ac5_hub_secret"
	)

	srv, boxTS := startTestBoxServer(t, boxproto.ServerConfig{Token: boxToken})

	// Register sample unary and streaming handlers covering BOX RPC patterns.
	srv.RegisterStream(ports.BoxMethodExec, func(ctx context.Context, params json.RawMessage, send boxproto.StreamSender) (any, error) {
		var req ports.ExecRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, ports.ErrInvalidInput
		}
		if err := send.SendNotification("exec.chunk", ports.ExecChunk{Stream: "stdout", Data: []byte("hello\n")}); err != nil {
			return nil, err
		}
		if err := send.SendNotification("exec.chunk", ports.ExecChunk{Stream: "stderr", Data: []byte("warn\n")}); err != nil {
			return nil, err
		}
		return &ports.ExecResult{ExitCode: 0}, nil
	})
	srv.RegisterUnary(ports.BoxMethodFilesRead, func(_ context.Context, params json.RawMessage) (any, error) {
		var req ports.FileReadRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, ports.ErrInvalidInput
		}
		if strings.Contains(req.Path, "..") {
			return nil, ports.ErrPathEscape
		}
		return &ports.FileReadResult{Path: req.Path, Data: []byte("ok"), Size: 2, EOF: true}, nil
	})
	srv.RegisterUnary(ports.BoxMethodInputDispatch, func(_ context.Context, _ json.RawMessage) (any, error) {
		return nil, ports.ErrBoxLeaseLost
	})

	relayHits := 0
	var relayMu sync.Mutex
	relayHandler := boxproto.NewRelayHandler(boxproto.RelayHandlerConfig{
		RelayToken: relayToken,
		ResolveUpstream: func(_ context.Context, computerID string) (string, error) {
			relayMu.Lock()
			relayHits++
			relayMu.Unlock()
			if computerID == "comp-relayed" || computerID == "comp-auth-no-fallback" || computerID == "comp-key-no-fallback" {
				return boxTS.URL, nil
			}
			return "", errors.New("unknown computer")
		},
	})
	relayTS := httptest.NewServer(relayHandler)
	defer relayTS.Close()

	// Find a guaranteed-unreachable local port to force direct connection failure.
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen temp port: %v", err)
	}
	deadAddr := deadLn.Addr().String()
	_ = deadLn.Close()

	ctx := context.Background()
	pinStore := boxproto.NewMemoryPinStore()

	// 1. Direct unreachable -> falls back through cloud tunnel hub relay.
	relayedClient, err := boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-relayed",
		Endpoint:   ports.Endpoint{URL: "http://" + deadAddr},
		Token:      boxToken,
		Relay: &boxproto.RelayConfig{
			HubURL:     relayTS.URL,
			RelayToken: relayToken,
			ComputerID: "comp-relayed",
		},
		PinStore:      pinStore,
		DirectTimeout: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Dial with relay fallback failed: %v", err)
	}
	defer relayedClient.Close()

	if !relayedClient.ViaRelay() {
		t.Fatalf("expected ViaRelay() == true")
	}
	if relayedClient.PinnedPublicKey() != srv.PublicKey() {
		t.Fatalf("relayed PinnedPublicKey = %q, want %q", relayedClient.PinnedPublicKey(), srv.PublicKey())
	}

	// 2. Multiplexed concurrent RPCs + streaming Exec over the relayed yamux session.
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h, err := relayedClient.Health(ctx)
			if err != nil {
				errs <- err
				return
			}
			if h.Version != buildinfo.FullVersion() {
				errs <- errors.New("version mismatch")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent relayed Health RPC failed: %v", err)
	}

	chunks := make(chan ports.ExecChunk, 4)
	execRes, err := relayedClient.Exec(ctx, ports.ExecRequest{Argv: []string{"echo", "hello"}}, chunks)
	if err != nil {
		t.Fatalf("relayed Exec: %v", err)
	}
	if execRes.ExitCode != 0 {
		t.Fatalf("Exec ExitCode = %d, want 0", execRes.ExitCode)
	}
	var gotChunks []ports.ExecChunk
	for ch := range chunks {
		gotChunks = append(gotChunks, ch)
	}
	if len(gotChunks) != 2 || string(gotChunks[0].Data) != "hello\n" || string(gotChunks[1].Data) != "warn\n" {
		t.Fatalf("unexpected exec chunks: %+v", gotChunks)
	}

	// Error code mapping across yamux RPC boundary.
	_, err = relayedClient.Files().Read(ctx, ports.FileReadRequest{Path: "../etc/passwd"})
	if !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("Files.Read escape error = %v, want ports.ErrPathEscape", err)
	}
	_, err = relayedClient.Input(ctx, ports.InputRequest{BotID: "atlas", Fence: 1, Kind: ports.InputKindClick})
	if !errors.Is(err, ports.ErrBoxLeaseLost) {
		t.Fatalf("Input error = %v, want ports.ErrBoxLeaseLost", err)
	}
	fileRes, err := relayedClient.Files().Read(ctx, ports.FileReadRequest{Path: "notes.txt"})
	if err != nil || string(fileRes.Data) != "ok" {
		t.Fatalf("Files.Read valid = (%+v, %v), want ok", fileRes, err)
	}

	// 3. Direct auth failure MUST NOT fall back to relay.
	relayMu.Lock()
	hitsBeforeAuth := relayHits
	relayMu.Unlock()

	_, err = boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-auth-no-fallback",
		Endpoint:   ports.Endpoint{URL: boxTS.URL},
		Token:      "bad-token",
		Relay: &boxproto.RelayConfig{
			HubURL:     relayTS.URL,
			RelayToken: relayToken,
			ComputerID: "comp-auth-no-fallback",
		},
	})
	var authErr *boxproto.AuthError
	if !errors.As(err, &authErr) || authErr.ViaRelay {
		t.Fatalf("direct auth failure error = %v, want direct *boxproto.AuthError", err)
	}
	relayMu.Lock()
	hitsAfterAuth := relayHits
	relayMu.Unlock()
	if hitsAfterAuth != hitsBeforeAuth {
		t.Fatalf("relay was contacted after direct 401 auth failure (hits %d -> %d)", hitsBeforeAuth, hitsAfterAuth)
	}

	// 4. Direct key-pin mismatch MUST NOT fall back to relay.
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	mismatchStore := boxproto.NewMemoryPinStore()
	_ = mismatchStore.SetPin(ctx, "comp-key-no-fallback", boxproto.EncodePublicKey(otherPub))

	_, err = boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-key-no-fallback",
		Endpoint:   ports.Endpoint{URL: boxTS.URL},
		Token:      boxToken,
		Relay: &boxproto.RelayConfig{
			HubURL:     relayTS.URL,
			RelayToken: relayToken,
			ComputerID: "comp-key-no-fallback",
		},
		PinStore: mismatchStore,
	})
	if !errors.Is(err, ports.ErrBoxKeyChanged) {
		t.Fatalf("direct key mismatch error = %v, want ports.ErrBoxKeyChanged", err)
	}
	relayMu.Lock()
	hitsAfterKey := relayHits
	relayMu.Unlock()
	if hitsAfterKey != hitsAfterAuth {
		t.Fatalf("relay was contacted after direct box_key_changed (hits %d -> %d)", hitsAfterAuth, hitsAfterKey)
	}

	// 5. Relay rejects invalid X-Hugo-Relay-Token with 401.
	_, err = boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-relayed",
		Token:      boxToken,
		Relay: &boxproto.RelayConfig{
			HubURL:     relayTS.URL,
			RelayToken: "wrong-relay-token",
			ComputerID: "comp-relayed",
		},
		PinStore: pinStore,
	})
	var relayAuthErr *boxproto.AuthError
	if !errors.As(err, &relayAuthErr) || !relayAuthErr.ViaRelay || relayAuthErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong relay token error = %v, want relayed *boxproto.AuthError(401)", err)
	}
}
