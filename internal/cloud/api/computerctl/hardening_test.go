package computerctl_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/api/computerctl"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/httpx"
	policycel "github.com/hugo-ai/hugo/internal/policy/cel"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/pkg/ports"
	computerfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
)

// strictCapBox wraps a ports.Box and enforces strict session capability checks
// (mirroring real companion box behavior where Input against a view-only
// SessionID fails with ErrBoxForbidden) while recording Open/Revoke/AcquireLease calls.
type strictCapBox struct {
	ports.Box

	mu             sync.Mutex
	sessionCaps    map[string]ports.ScreenCapability
	revokedIDs     []string
	acquireLeases  int
	lastLeaseFence uint64
}

func newStrictCapBox(inner ports.Box) *strictCapBox {
	return &strictCapBox{
		Box:         inner,
		sessionCaps: make(map[string]ports.ScreenCapability),
	}
}

func (b *strictCapBox) Screen() ports.BoxScreen {
	return &strictCapScreen{BoxScreen: b.Box.Screen(), parent: b}
}

func (b *strictCapBox) Input(ctx context.Context, req ports.InputRequest) (*ports.InputResult, error) {
	b.mu.Lock()
	capFound, ok := b.sessionCaps[req.SessionID]
	b.mu.Unlock()
	if !ok || capFound != ports.ScreenCapabilityControl {
		return nil, ports.ErrBoxForbidden
	}
	return b.Box.Input(ctx, req)
}

func (b *strictCapBox) acquireCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.acquireLeases
}

func (b *strictCapBox) revoked() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.revokedIDs...)
}

type strictCapScreen struct {
	ports.BoxScreen
	parent *strictCapBox
}

func (s *strictCapScreen) Open(ctx context.Context, req ports.ScreenOpenRequest) (*ports.ScreenSession, error) {
	sess, err := s.BoxScreen.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	s.parent.mu.Lock()
	s.parent.sessionCaps[sess.SessionID] = req.Capability
	s.parent.mu.Unlock()
	return sess, nil
}

func (s *strictCapScreen) AcquireLease(ctx context.Context, req ports.ScreenLeaseRequest) (*ports.ScreenLease, error) {
	lease, err := s.BoxScreen.AcquireLease(ctx, req)
	if err != nil {
		return nil, err
	}
	s.parent.mu.Lock()
	s.parent.acquireLeases++
	if lease != nil {
		s.parent.lastLeaseFence = lease.Fence
	}
	s.parent.mu.Unlock()
	return lease, nil
}

func (s *strictCapScreen) Revoke(ctx context.Context, req ports.ScreenRevokeRequest) error {
	s.parent.mu.Lock()
	s.parent.revokedIDs = append(s.parent.revokedIDs, req.SessionID)
	delete(s.parent.sessionCaps, req.SessionID)
	s.parent.mu.Unlock()
	return s.BoxScreen.Revoke(ctx, req)
}

type stubPolicy struct {
	mu      sync.Mutex
	outcome ports.PolicyOutcome
	reason  string
	err     error
	calls   []ports.PolicyRequest
}

func (p *stubPolicy) Decide(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, req)
	if p.err != nil {
		return ports.PolicyDecision{}, p.err
	}
	return ports.PolicyDecision{Outcome: p.outcome, Reason: p.reason}, nil
}

type blockingTerminalProvider struct {
	closeCalled atomic.Int32
	secretChunk []byte
}

func (p *blockingTerminalProvider) OpenTerminal(_ context.Context, _ computerctl.TerminalOpenRequest) (computerctl.TerminalSession, error) {
	return &blockingTerminalSession{
		id:          "01J00000000000000000000999",
		closed:      make(chan struct{}),
		closeCalled: &p.closeCalled,
		secretChunk: p.secretChunk,
	}, nil
}

type blockingTerminalSession struct {
	id          string
	closed      chan struct{}
	closeOnce   sync.Once
	closeCalled *atomic.Int32
	secretChunk []byte
	emitted     atomic.Bool
}

func (s *blockingTerminalSession) ID() string { return s.id }

// Read intentionally blocks on s.closed (ignoring ctx) to verify OpenComputerTerminal
// calls sess.Close BEFORE wg.Wait() so goroutines never hang or leak.
func (s *blockingTerminalSession) Read(_ context.Context) ([]byte, error) {
	if len(s.secretChunk) > 0 && s.emitted.CompareAndSwap(false, true) {
		return s.secretChunk, nil
	}
	<-s.closed
	return nil, io.EOF
}

func (s *blockingTerminalSession) Write(_ context.Context, _ []byte) error { return nil }
func (s *blockingTerminalSession) Resize(_ context.Context, _, _ uint16) error {
	return nil
}
func (s *blockingTerminalSession) Close(_ context.Context) error {
	s.closeOnce.Do(func() {
		s.closeCalled.Add(1)
		close(s.closed)
	})
	return nil
}
func (s *blockingTerminalSession) ExitCode() (int, bool) { return 0, true }

func dialWSWithHeaders(ctx context.Context, wsEndpoint, bearer string, extra map[string]string) (*websocket.Conn, *http.Response, error) {
	hdr := http.Header{}
	if bearer != "" {
		hdr.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range extra {
		hdr.Set(k, v)
	}
	return websocket.Dial(ctx, wsEndpoint, &websocket.DialOptions{HTTPHeader: hdr})
}

func readUntilScreenType(t *testing.T, ctx context.Context, conn *websocket.Conn, wantType string) computerctl.ScreenWSMessage {
	t.Helper()
	for {
		var msg computerctl.ScreenWSMessage
		if err := wsjson.Read(ctx, conn, &msg); err != nil {
			t.Fatalf("read screen msg waiting for %q: %v", wantType, err)
		}
		if msg.Type == wantType {
			return msg
		}
	}
}

func TestRound1BugbotHardening(t *testing.T) {
	t.Run("screen_takeover_upgrades_view_only_session_and_is_idempotent", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		strictBox := newStrictCapBox(env.box)
		env.boxes.Set(acmeCompCompID, strictBox)

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Connect explicitly as view-only first.
		conn, resp, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=view&bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial view screen: %v (resp=%v)", err, resp)
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

		var ready computerctl.ScreenWSMessage
		if err := wsjson.Read(ctx, conn, &ready); err != nil {
			t.Fatalf("read ready: %v", err)
		}
		if ready.Type != "ready" || ready.Capability != "view" || ready.SessionID == "" {
			t.Fatalf("unexpected ready msg: %+v", ready)
		}
		oldSessionID := ready.SessionID

		// In-socket takeover escalates view-only session -> new control-capable box session.
		if err := wsjson.Write(ctx, conn, map[string]any{"type": "takeover"}); err != nil {
			t.Fatalf("write takeover: %v", err)
		}
		tkAck := readUntilScreenType(t, ctx, conn, "takeover_ack")
		if tkAck.SessionID == "" || tkAck.SessionID == oldSessionID {
			t.Fatalf("takeover did not upgrade view-only session: old=%q new=%q", oldSessionID, tkAck.SessionID)
		}
		// Verify old view-only session was revoked cleanly.
		var foundRevoked bool
		for _, rid := range strictBox.revoked() {
			if rid == oldSessionID {
				foundRevoked = true
				break
			}
		}
		if !foundRevoked {
			t.Fatalf("old view-only session %q was not revoked; revoked=%v", oldSessionID, strictBox.revoked())
		}

		// Subsequent input MUST succeed against strictCapBox (proving control-capable SessionID).
		if err := wsjson.Write(ctx, conn, map[string]any{"type": "input", "kind": "mouse_click", "x": 100, "y": 100, "button": "left"}); err != nil {
			t.Fatalf("write input: %v", err)
		}
		ack := readUntilScreenType(t, ctx, conn, "input_ack")
		if !ack.Accepted {
			t.Fatalf("input after upgraded takeover not accepted: %+v", ack)
		}

		// Repeat takeover by current holder is idempotent without releasing lease or changing fence.
		firstFence := tkAck.Fence
		if err := wsjson.Write(ctx, conn, map[string]any{"type": "takeover"}); err != nil {
			t.Fatalf("write repeat takeover: %v", err)
		}
		tkAck2 := readUntilScreenType(t, ctx, conn, "takeover_ack")
		if tkAck2.Fence != firstFence || tkAck2.SessionID != tkAck.SessionID {
			t.Fatalf("repeat takeover not idempotent: first=(sess=%s fence=%d) second=(sess=%s fence=%d)", tkAck.SessionID, firstFence, tkAck2.SessionID, tkAck2.Fence)
		}
	})

	t.Run("screen_lease_renewal_refreshes_both_cloud_and_companion_leases", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		strictBox := newStrictCapBox(env.box)
		env.boxes.Set(acmeCompCompID, strictBox)

		customHandler := computerctl.NewHandler(computerctl.Config{
			Computers:          env.compStore.Computers(),
			Bots:               env.botStore.Bots(),
			Boxes:              env.boxes,
			Leases:             env.leases,
			LeaseRenewInterval: 25 * time.Millisecond,
			Enforcer:           env.enforcer,
			RefusalEnforcer:    env.enforcer,
			AuthzAuditor:       env.auditor,
			Audit:              computerctl.NewAuditChainWriter(env.auditChain),
			Clock:              env.clock,
			Logger:             env.logger,
		})
		mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
			Authenticator: env.authenticator,
			Enforcer:      env.enforcer,
			Auditor:       env.auditor,
			Logger:        env.logger,
		})
		if err != nil {
			t.Fatalf("NewMiddleware: %v", err)
		}
		r := chi.NewRouter()
		r.Use(mw.Handler)
		gen.HandlerFromMux(computerctl.WrapServer(nil, customHandler), r)
		srv := httptest.NewServer(r)
		defer srv.Close()

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, _, err := dialWS(t, ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=control&bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial screen: %v", err)
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

		_ = readUntilScreenType(t, ctx, conn, "ready")

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if strictBox.acquireCount() >= 2 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if strictBox.acquireCount() < 2 {
			t.Fatalf("expected companion AcquireLease to be refreshed in renewal loop; count=%d", strictBox.acquireCount())
		}
	})

	t.Run("audit_failure_never_preempts_active_bot_lease", func(t *testing.T) {
		env := setupTestEnv(t, failingAuditWriter{})
		ctx := ports.WithAccount(context.Background(), acmeAccountID)

		// Acquire an active bot lease before the failing control connect.
		botLease, err := env.leases.Acquire(ctx, lifecycle.LeaseRequest{
			ComputerID: acmeCompCompID,
			BotID:      acmeBotAtlasID,
			Holder:     "bot:" + acmeBotAtlasID,
			Kind:       lifecycle.LeaseKindBot,
			TTL:        time.Minute,
		})
		if err != nil {
			t.Fatalf("seed bot lease: %v", err)
		}

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		wsCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		// Direct control connect must fail with 503 BEFORE preempting botLease.
		_, resp, err := dialWS(t, wsCtx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=control&bot_id="+acmeBotAtlasID), ownerTok)
		if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on failing audit, got resp=%v err=%v", resp, err)
		}
		// Bot lease MUST still be valid and untouched!
		if _, err := env.leases.Validate(ctx, acmeCompCompID, acmeBotAtlasID, botLease.Fence); err != nil {
			t.Fatalf("bot lease was unexpectedly preempted despite audit failure: %v", err)
		}

		// In-socket takeover from view mode must ALSO fail without preempting botLease.
		conn, _, err := dialWS(t, wsCtx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=view&bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial view screen: %v", err)
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()
		_ = readUntilScreenType(t, wsCtx, conn, "ready")

		if err := wsjson.Write(wsCtx, conn, map[string]any{"type": "takeover"}); err != nil {
			t.Fatalf("write takeover: %v", err)
		}
		errMsg := readUntilScreenType(t, wsCtx, conn, "error")
		if errMsg.Code != httpx.CodeUnavailable {
			t.Fatalf("takeover error code = %q, want %q", errMsg.Code, httpx.CodeUnavailable)
		}
		if _, err := env.leases.Validate(ctx, acmeCompCompID, acmeBotAtlasID, botLease.Fence); err != nil {
			t.Fatalf("bot lease was preempted by failed in-socket takeover: %v", err)
		}
	})

	t.Run("live_casbin_revocation_stops_active_screen_and_terminal_immediately", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Open BOTH screen control WS and terminal WS while owner has role:owner.
		screenConn, _, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=control&bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial screen: %v", err)
		}
		defer func() { _ = screenConn.Close(websocket.StatusNormalClosure, "done") }()
		_ = readUntilScreenType(t, ctx, screenConn, "ready")

		termConn, _, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial terminal: %v", err)
		}
		defer func() { _ = termConn.Close(websocket.StatusNormalClosure, "done") }()
		var started computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, termConn, &started); err != nil || started.Type != "started" {
			t.Fatalf("read terminal started: msg=%+v err=%v", started, err)
		}

		// Revoke owner's role:owner in Casbin while BOTH WebSockets remain open!
		if _, err := env.enforcer.RemoveGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
			t.Fatalf("RemoveGroupingPolicy: %v", err)
		}

		// Active screen input must be immediately refused with forbidden!
		if err := wsjson.Write(ctx, screenConn, map[string]any{"type": "input", "kind": "mouse_click", "x": 10, "y": 10, "button": "left"}); err != nil {
			t.Fatalf("write screen input: %v", err)
		}
		screenErr := readUntilScreenType(t, ctx, screenConn, "error")
		if screenErr.Code != httpx.CodeForbidden {
			t.Fatalf("revoked screen input code = %q, want %q", screenErr.Code, httpx.CodeForbidden)
		}

		// Active terminal input must be immediately refused with forbidden!
		if err := wsjson.Write(ctx, termConn, map[string]any{"type": "input", "data": "whoami\n"}); err != nil {
			t.Fatalf("write terminal input: %v", err)
		}
		var termErr computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, termConn, &termErr); err != nil {
			t.Fatalf("read terminal error: %v", err)
		}
		if termErr.Type != "error" || termErr.Code != httpx.CodeForbidden {
			t.Fatalf("revoked terminal input = %+v, want error/forbidden", termErr)
		}

		// Re-grant, open a second terminal, revoke again, and verify resize frame is also refused!
		if _, err := env.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
			t.Fatalf("re-grant owner: %v", err)
		}
		termConn2, _, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial terminal 2: %v", err)
		}
		defer func() { _ = termConn2.Close(websocket.StatusNormalClosure, "done") }()
		var started2 computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, termConn2, &started2); err != nil || started2.Type != "started" {
			t.Fatalf("read terminal2 started: %+v err=%v", started2, err)
		}
		if _, err := env.enforcer.RemoveGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
			t.Fatalf("RemoveGroupingPolicy 2: %v", err)
		}
		if err := wsjson.Write(ctx, termConn2, map[string]any{"type": "resize", "cols": 100, "rows": 40}); err != nil {
			t.Fatalf("write terminal resize: %v", err)
		}
		var resizeErr computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, termConn2, &resizeErr); err != nil {
			t.Fatalf("read resize error: %v", err)
		}
		if resizeErr.Type != "error" || resizeErr.Code != httpx.CodeForbidden {
			t.Fatalf("revoked terminal resize = %+v, want error/forbidden", resizeErr)
		}
	})

	t.Run("f2_policy_decide_denies_all_mutating_endpoints_fail_closed", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		pol := &stubPolicy{outcome: ports.PolicyOutcomeDeny, reason: "blocked by F2 policy"}

		customHandler := computerctl.NewHandler(computerctl.Config{
			Computers:       env.compStore.Computers(),
			Bots:            env.botStore.Bots(),
			Boxes:           env.boxes,
			Leases:          env.leases,
			Policy:          pol,
			Enforcer:        env.enforcer,
			RefusalEnforcer: env.enforcer,
			AuthzAuditor:    env.auditor,
			Audit:           computerctl.NewAuditChainWriter(env.auditChain),
			Idempotency:     env.idemRepo,
			Clock:           env.clock,
			Logger:          env.logger,
		})
		mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
			Authenticator: env.authenticator,
			Enforcer:      env.enforcer,
			Auditor:       env.auditor,
			Logger:        env.logger,
		})
		if err != nil {
			t.Fatalf("NewMiddleware: %v", err)
		}
		r := chi.NewRouter()
		r.Use(mw.Handler)
		gen.HandlerFromMux(computerctl.WrapServer(nil, customHandler), r)
		srv := httptest.NewServer(r)
		defer srv.Close()

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		base := srv.URL + "/api/v1/computers/" + acmeCompCompID

		// 1. RestartComputerBrowser -> 403
		resp, _ := doJSON(t, srv.Client(), http.MethodPost, base+"/restart-browser", ownerTok, nil, map[string]any{"bot_id": acmeBotAtlasID})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("F2 denied restart-browser status = %d, want 403", resp.StatusCode)
		}
		// 2. WriteComputerFile -> 403 and no file written
		resp, _ = doJSON(t, srv.Client(), http.MethodPut, base+"/files/content", ownerTok, nil, map[string]any{"path": "f2-blocked.txt", "content": "nope"})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("F2 denied write-file status = %d, want 403", resp.StatusCode)
		}
		if _, err := env.box.Files().Read(context.Background(), ports.FileReadRequest{Path: "/home/hugo/f2-blocked.txt"}); err == nil {
			t.Fatal("F2 denied write-file wrote to box")
		}
		// 3. KillComputerProcess -> 403
		resp, _ = doJSON(t, srv.Client(), http.MethodPost, base+"/processes/555/kill", ownerTok, nil, map[string]any{"signal": "TERM"})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("F2 denied kill-process status = %d, want 403", resp.StatusCode)
		}
		// 4. OpenComputerScreen control -> 403
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, wsResp, err := dialWS(t, ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=control&bot_id="+acmeBotAtlasID), ownerTok)
		if err == nil || wsResp == nil || wsResp.StatusCode != http.StatusForbidden {
			t.Fatalf("F2 denied screen control expected 403, got resp=%v err=%v", wsResp, err)
		}
		// 5. OpenComputerTerminal -> 403
		_, wsResp, err = dialWS(t, ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?bot_id="+acmeBotAtlasID), ownerTok)
		if err == nil || wsResp == nil || wsResp.StatusCode != http.StatusForbidden {
			t.Fatalf("F2 denied terminal open expected 403, got resp=%v err=%v", wsResp, err)
		}

		// 6. Policy allow for open, then deny during boxExecTerminalSession.Write.
		pol.mu.Lock()
		pol.outcome = ports.PolicyOutcomeAllow
		pol.mu.Unlock()
		termConn, _, err := dialWS(t, ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial terminal with allow policy: %v", err)
		}
		defer func() { _ = termConn.Close(websocket.StatusNormalClosure, "done") }()
		var started computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, termConn, &started); err != nil || started.Type != "started" {
			t.Fatalf("read started: %+v err=%v", started, err)
		}
		pol.mu.Lock()
		pol.outcome = ports.PolicyOutcomeDeny
		pol.mu.Unlock()
		if err := wsjson.Write(ctx, termConn, map[string]any{"type": "input", "data": "whoami\n"}); err != nil {
			t.Fatalf("write input: %v", err)
		}
		var errMsg computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, termConn, &errMsg); err != nil {
			t.Fatalf("read policy deny msg: %v", err)
		}
		if errMsg.Type != "error" || errMsg.Code != httpx.CodeForbidden {
			t.Fatalf("expected forbidden on denied terminal exec, got %+v", errMsg)
		}
	})

	t.Run("non_human_principal_rejected_on_open_terminal", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		cases := []struct {
			name      string
			principal enforcer.Principal
		}{
			{
				name: "bot_principal",
				principal: enforcer.Principal{
					Subject:    "bot:" + acmeBotAtlasID,
					AccountID:  acmeAccountID,
					AuthMethod: "bot_token",
				},
			},
			{
				name: "api_key_user_subject",
				principal: enforcer.Principal{
					Subject:    enforcer.SubjectForUser(acmeOwnerID),
					UserID:     acmeOwnerID,
					AccountID:  acmeAccountID,
					AuthMethod: "api_key",
				},
			},
			{
				name: "device_principal",
				principal: enforcer.Principal{
					Subject:    "device:" + acmeCompDevID,
					AccountID:  acmeAccountID,
					AuthMethod: "device_token",
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if tc.principal.Subject != enforcer.SubjectForUser(acmeOwnerID) {
					_, _ = env.enforcer.AddGroupingPolicy(context.Background(), tc.principal.Subject, "role:owner", enforcer.DomainForAccount(acmeAccountID))
				}
				mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
					Authenticator: staticAuthenticator{principal: tc.principal},
					Enforcer:      env.enforcer,
					Auditor:       env.auditor,
					Logger:        env.logger,
				})
				if err != nil {
					t.Fatalf("NewMiddleware: %v", err)
				}
				r := chi.NewRouter()
				r.Use(mw.Handler)
				gen.HandlerFromMux(computerctl.WrapServer(nil, env.handler), r)
				srv := httptest.NewServer(r)
				defer srv.Close()

				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_, resp, err := dialWS(t, ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal"), "unused")
				if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
					t.Fatalf("%s expected 403 on terminal, got resp=%v err=%v", tc.name, resp, err)
				}
			})
		}
	})

	t.Run("bot_id_validation_422_invalid_ulid_and_404_cross_tenant", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Invalid ULID -> 422 on terminal, screen, and restart-browser.
		_, resp, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?bot_id=not-a-ulid"), ownerTok)
		if err == nil || resp == nil || resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("terminal invalid bot_id expected 422, got resp=%v err=%v", resp, err)
		}
		_, resp, err = dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?bot_id=not-a-ulid"), ownerTok)
		if err == nil || resp == nil || resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("screen invalid bot_id expected 422, got resp=%v err=%v", resp, err)
		}
		httpResp, _ := doJSON(t, env.server.Client(), http.MethodPost, env.server.URL+"/api/v1/computers/"+acmeCompCompID+"/restart-browser", ownerTok, nil, map[string]any{"bot_id": "not-a-ulid"})
		if httpResp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("restart-browser invalid bot_id status=%d, want 422", httpResp.StatusCode)
		}

		// Cross-tenant bot_id (globexBotID) -> 404 on terminal, screen, and restart-browser.
		_, resp, err = dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?bot_id="+globexBotID), ownerTok)
		if err == nil || resp == nil || resp.StatusCode != http.StatusNotFound {
			t.Fatalf("terminal cross-tenant bot_id expected 404, got resp=%v err=%v", resp, err)
		}
		_, resp, err = dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?bot_id="+globexBotID), ownerTok)
		if err == nil || resp == nil || resp.StatusCode != http.StatusNotFound {
			t.Fatalf("screen cross-tenant bot_id expected 404, got resp=%v err=%v", resp, err)
		}
		httpResp, _ = doJSON(t, env.server.Client(), http.MethodPost, env.server.URL+"/api/v1/computers/"+acmeCompCompID+"/restart-browser", ownerTok, nil, map[string]any{"bot_id": globexBotID})
		if httpResp.StatusCode != http.StatusNotFound {
			t.Fatalf("restart-browser cross-tenant bot_id status=%d, want 404", httpResp.StatusCode)
		}
	})

	t.Run("websocket_origin_validation_blocks_cross_origin_csrf", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		customHandler := computerctl.NewHandler(computerctl.Config{
			Computers:       env.compStore.Computers(),
			Bots:            env.botStore.Bots(),
			Boxes:           env.boxes,
			Leases:          env.leases,
			Enforcer:        env.enforcer,
			RefusalEnforcer: env.enforcer,
			AuthzAuditor:    env.auditor,
			Audit:           computerctl.NewAuditChainWriter(env.auditChain),
			AllowedOrigins:  []string{"https://hugo.localtest.me"},
			Clock:           env.clock,
			Logger:          env.logger,
		})
		mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
			Authenticator: env.authenticator,
			Enforcer:      env.enforcer,
			Auditor:       env.auditor,
			Logger:        env.logger,
		})
		if err != nil {
			t.Fatalf("NewMiddleware: %v", err)
		}
		r := chi.NewRouter()
		r.Use(mw.Handler)
		gen.HandlerFromMux(computerctl.WrapServer(nil, customHandler), r)
		srv := httptest.NewServer(r)
		defer srv.Close()

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Cross-origin attacker rejected on BOTH /screen and /terminal with 403.
		for _, p := range []string{"/screen", "/terminal"} {
			_, resp, err := dialWSWithHeaders(ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+p), ownerTok, map[string]string{
				"Origin": "https://evil.attacker.example",
			})
			if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
				t.Fatalf("cross-origin %s expected 403, got resp=%v err=%v", p, resp, err)
			}
		}

		// Explicitly allowed Origin succeeds.
		conn, _, err := dialWSWithHeaders(ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal"), ownerTok, map[string]string{
			"Origin": "https://hugo.localtest.me",
		})
		if err != nil {
			t.Fatalf("allowed Origin failed: %v", err)
		}
		_ = conn.Close(websocket.StatusNormalClosure, "ok")

		// Same-host Origin succeeds.
		conn2, _, err := dialWSWithHeaders(ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/screen"), ownerTok, map[string]string{
			"Origin": srv.URL,
		})
		if err != nil {
			t.Fatalf("same-host Origin failed: %v", err)
		}
		_ = conn2.Close(websocket.StatusNormalClosure, "ok")
	})

	t.Run("terminal_output_scrubbed_and_blocking_read_closes_cleanly_with_end_audit", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		prov := &blockingTerminalProvider{
			secretChunk: []byte("token=hugo_secret_tty_12345 Authorization: Bearer ttySecret999\n"),
		}
		customHandler := computerctl.NewHandler(computerctl.Config{
			Computers:       env.compStore.Computers(),
			Bots:            env.botStore.Bots(),
			Boxes:           env.boxes,
			Terminals:       prov,
			Enforcer:        env.enforcer,
			RefusalEnforcer: env.enforcer,
			AuthzAuditor:    env.auditor,
			Audit:           computerctl.NewAuditChainWriter(env.auditChain),
			Clock:           env.clock,
			Logger:          env.logger,
		})
		mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
			Authenticator: env.authenticator,
			Enforcer:      env.enforcer,
			Auditor:       env.auditor,
			Logger:        env.logger,
		})
		if err != nil {
			t.Fatalf("NewMiddleware: %v", err)
		}
		r := chi.NewRouter()
		r.Use(mw.Handler)
		gen.HandlerFromMux(computerctl.WrapServer(nil, customHandler), r)
		srv := httptest.NewServer(r)
		defer srv.Close()

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		conn, _, err := dialWS(t, ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial terminal: %v", err)
		}

		var started computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, conn, &started); err != nil || started.Type != "started" {
			t.Fatalf("read started: %+v err=%v", started, err)
		}
		var outMsg computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, conn, &outMsg); err != nil || outMsg.Type != "output" {
			t.Fatalf("read output: %+v err=%v", outMsg, err)
		}
		if strings.Contains(outMsg.Data, "hugo_secret_tty_12345") || strings.Contains(outMsg.Data, "ttySecret999") {
			t.Fatalf("PTY output leaked secrets: %q", outMsg.Data)
		}

		// Close client WS: server MUST call sess.Close BEFORE wg.Wait() so blocking Read exits and pty.session.end is audited.
		_ = conn.Close(websocket.StatusNormalClosure, "bye")

		deadline := time.Now().Add(2 * time.Second)
		var sawEnd bool
		for time.Now().Before(deadline) {
			if prov.closeCalled.Load() >= 1 {
				for _, ev := range listAuditEventsForAccount(t, env.store, acmeAccountID) {
					if ev.Action == "pty.session.end" {
						sawEnd = true
						break
					}
				}
			}
			if sawEnd {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if prov.closeCalled.Load() == 0 {
			t.Fatal("sess.Close was not called on terminal shutdown")
		}
		if !sawEnd {
			t.Fatal("expected pty.session.end audit row after blocking terminal close")
		}
	})

	t.Run("shared_idempotency_middleware_scopes_per_principal_and_path", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		// Grant approver computer:control temporarily so we have two distinct principals in acme.
		_, err := env.enforcer.AddGroupingPolicy(context.Background(), enforcer.SubjectForUser(acmeApproverID), "role:owner", enforcer.DomainForAccount(acmeAccountID))
		if err != nil {
			t.Fatalf("grant second principal: %v", err)
		}

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		secondTok := mintToken(t, "approver@acme.test", "acme")

		base := env.server.URL + "/api/v1/computers/" + acmeCompCompID
		hdr := map[string]string{"Idempotency-Key": "shared-key-001"}

		// Principal 1 writes file A with shared-key-001.
		r1, _ := doJSON(t, env.server.Client(), http.MethodPut, base+"/files/content", ownerTok, hdr, map[string]any{
			"path": "idem-p1.txt", "content": "one",
		})
		if r1.StatusCode != http.StatusOK {
			t.Fatalf("principal 1 write status = %d, want 200", r1.StatusCode)
		}

		// Principal 2 uses the SAME Idempotency-Key with a DIFFERENT payload -> MUST succeed (isolated per principal, not 409).
		r2, _ := doJSON(t, env.server.Client(), http.MethodPut, base+"/files/content", secondTok, hdr, map[string]any{
			"path": "idem-p2.txt", "content": "two",
		})
		if r2.StatusCode != http.StatusOK {
			t.Fatalf("principal 2 write with same key status = %d, want 200 (scoped per principal)", r2.StatusCode)
		}

		// Same principal uses the SAME Idempotency-Key on a DIFFERENT path (/restart-browser) -> MUST succeed (scoped per method+path).
		r3, _ := doJSON(t, env.server.Client(), http.MethodPost, base+"/restart-browser", ownerTok, hdr, map[string]any{"reason": "different-path"})
		if r3.StatusCode != http.StatusOK {
			t.Fatalf("same principal different path with same key status = %d, want 200", r3.StatusCode)
		}
	})

	t.Run("process_list_redacts_quoted_flags_headers_and_tokens", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		freshBox := computerfake.NewBox(computerfake.WithBoxClock(computerfake.NewClock(env.clock.Now())))
		psLine := ` 777    1 hugo S 0.1 1024 curl -H "Authorization: Bearer quoted header secret" -H 'X-API-Key: single quoted key' --token="flag secret 1" --password 'flag secret 2' https://u:pass999@example.com hugo_tok_777 ghs_1234567890abcdef` + "\n"
		freshBox.ScriptExec(
			func(req ports.ExecRequest) bool {
				return len(req.Argv) > 0 && req.Argv[0] == "ps"
			},
			computerfake.ScriptedExec{
				Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte(psLine)}},
				ExitCode: 0,
			},
		)
		env.boxes.Set(acmeCompCompID, freshBox)

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		resp, raw := doJSON(t, env.server.Client(), http.MethodGet, env.server.URL+"/api/v1/computers/"+acmeCompCompID+"/processes", ownerTok, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET processes status=%d body=%s", resp.StatusCode, string(raw))
		}
		var out struct {
			Items []gen.ComputerProcess `json:"items"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode processes: %v", err)
		}
		if len(out.Items) != 1 {
			t.Fatalf("expected 1 process, got %d", len(out.Items))
		}
		cmd := out.Items[0].Command
		for _, leak := range []string{"quoted header secret", "single quoted key", "flag secret 1", "flag secret 2", "pass999", "hugo_tok_777", "ghs_1234567890abcdef"} {
			if strings.Contains(cmd, leak) {
				t.Fatalf("process command leaked %q in %q", leak, cmd)
			}
		}
	})
}

// strictFenceBox enforces exact companion lease fence matching on Input and
// tracks active companion takeover leases to detect any race or orphan leak.
type strictFenceBox struct {
	ports.Box

	mu            sync.Mutex
	activeFence   uint64
	leaseActive   bool
	acquireCount  int
	inputCount    int
	fenceMismatch int
}

func newStrictFenceBox(inner ports.Box) *strictFenceBox {
	return &strictFenceBox{Box: inner}
}

func (b *strictFenceBox) Screen() ports.BoxScreen {
	return &strictFenceScreen{BoxScreen: b.Box.Screen(), parent: b}
}

func (b *strictFenceBox) Input(ctx context.Context, req ports.InputRequest) (*ports.InputResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inputCount++
	if !b.leaseActive || req.Fence != b.activeFence {
		b.fenceMismatch++
		return nil, ports.ErrBoxLeaseLost
	}
	return &ports.InputResult{Accepted: true, Fence: b.activeFence}, nil
}

type strictFenceScreen struct {
	ports.BoxScreen
	parent *strictFenceBox
}

func (s *strictFenceScreen) AcquireLease(ctx context.Context, req ports.ScreenLeaseRequest) (*ports.ScreenLease, error) {
	// Slight delay magnifies any unsynchronized renewal vs Input/handback race.
	time.Sleep(2 * time.Millisecond)
	s.parent.mu.Lock()
	defer s.parent.mu.Unlock()
	s.parent.activeFence++
	s.parent.leaseActive = true
	s.parent.acquireCount++
	return &ports.ScreenLease{
		BotID:  req.BotID,
		Holder: req.Holder,
		Fence:  s.parent.activeFence,
	}, nil
}

func (s *strictFenceScreen) ReleaseLease(_ context.Context, req ports.ScreenReleaseLeaseRequest) error {
	s.parent.mu.Lock()
	defer s.parent.mu.Unlock()
	if s.parent.leaseActive && (req.Fence == 0 || req.Fence == s.parent.activeFence) {
		s.parent.leaseActive = false
	}
	return nil
}

func TestRound2BugbotHardening(t *testing.T) {
	t.Run("real_policy_engine_allows_human_mutations_by_default_and_enforces_explicit_deny_rules", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		// 1. Default real policyengine.Engine (no deny rules) MUST allow human computerctl mutations.
		defaultEngine := policyengine.New()

		buildServer := func(pol ports.Policy) *httptest.Server {
			h := computerctl.NewHandler(computerctl.Config{
				Computers:       env.compStore.Computers(),
				Bots:            env.botStore.Bots(),
				Boxes:           env.boxes,
				Leases:          env.leases,
				Policy:          pol,
				Enforcer:        env.enforcer,
				RefusalEnforcer: env.enforcer,
				AuthzAuditor:    env.auditor,
				Audit:           computerctl.NewAuditChainWriter(env.auditChain),
				Idempotency:     env.idemRepo,
				Clock:           env.clock,
				Logger:          env.logger,
			})
			mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
				Authenticator: env.authenticator,
				Enforcer:      env.enforcer,
				Auditor:       env.auditor,
				Logger:        env.logger,
			})
			if err != nil {
				t.Fatalf("NewMiddleware: %v", err)
			}
			r := chi.NewRouter()
			r.Use(mw.Handler)
			gen.HandlerFromMux(computerctl.WrapServer(nil, h), r)
			srv := httptest.NewServer(r)
			t.Cleanup(srv.Close)
			return srv
		}

		srvDefault := buildServer(defaultEngine)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		base := srvDefault.URL + "/api/v1/computers/" + acmeCompCompID

		if resp, raw := doJSON(t, srvDefault.Client(), http.MethodPost, base+"/restart-browser", ownerTok, nil, map[string]any{"bot_id": acmeBotAtlasID}); resp.StatusCode != http.StatusOK {
			t.Fatalf("real engine default restart-browser status=%d body=%s", resp.StatusCode, string(raw))
		}
		if resp, raw := doJSON(t, srvDefault.Client(), http.MethodPut, base+"/files/content", ownerTok, nil, map[string]any{"path": "real-pol-ok.txt", "content": "ok"}); resp.StatusCode != http.StatusOK {
			t.Fatalf("real engine default write-file status=%d body=%s", resp.StatusCode, string(raw))
		}
		if resp, raw := doJSON(t, srvDefault.Client(), http.MethodPost, base+"/processes/404/kill", ownerTok, nil, map[string]any{"signal": "TERM"}); resp.StatusCode != http.StatusOK {
			t.Fatalf("real engine default kill-process status=%d body=%s", resp.StatusCode, string(raw))
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		scrConn, _, err := dialWS(t, ctx, wsURL(srvDefault.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=control&bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("real engine default screen control dial: %v", err)
		}
		_ = readUntilScreenType(t, ctx, scrConn, "ready")
		_ = scrConn.Close(websocket.StatusNormalClosure, "done")

		termConn, _, err := dialWS(t, ctx, wsURL(srvDefault.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("real engine default terminal dial: %v", err)
		}
		var started computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, termConn, &started); err != nil || started.Type != "started" {
			t.Fatalf("read started: %+v err=%v", started, err)
		}
		if err := wsjson.Write(ctx, termConn, map[string]any{"type": "input", "data": "whoami\n"}); err != nil {
			t.Fatalf("write whoami: %v", err)
		}
		var outMsg computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, termConn, &outMsg); err != nil || outMsg.Type != "output" || strings.TrimSpace(outMsg.Data) != "hugo" {
			t.Fatalf("real engine default terminal output = %+v err=%v, want hugo", outMsg, err)
		}
		_ = termConn.Close(websocket.StatusNormalClosure, "done")

		// 2. Real policyengine.Engine with explicit CEL deny rules blocks matching actions with 403.
		rs, err := policycel.Compile([]policycel.RuleSpec{
			{
				ID:     "deny-process-kill",
				Scope:  policycel.ScopeOrg,
				When:   `action.tool == "computer.process.kill"`,
				Then:   ports.PolicyOutcomeDeny,
				Reason: "process kill blocked by org policy",
			},
			{
				ID:     "deny-terminal-exec",
				Scope:  policycel.ScopeOrg,
				When:   `action.tool == "computer.terminal.exec"`,
				Then:   ports.PolicyOutcomeDeny,
				Reason: "terminal exec blocked by org policy",
			},
		})
		if err != nil {
			t.Fatalf("policycel.Compile: %v", err)
		}
		denyEngine := policyengine.New(policyengine.WithRuleSet(rs))
		srvDeny := buildServer(denyEngine)
		denyBase := srvDeny.URL + "/api/v1/computers/" + acmeCompCompID

		// Denied by CEL rule -> 403.
		if resp, raw := doJSON(t, srvDeny.Client(), http.MethodPost, denyBase+"/processes/303/kill", ownerTok, nil, map[string]any{"signal": "TERM"}); resp.StatusCode != http.StatusForbidden {
			t.Fatalf("real engine explicit deny kill-process status=%d body=%s, want 403", resp.StatusCode, string(raw))
		}
		// Unmatched action -> still allowed (200).
		if resp, raw := doJSON(t, srvDeny.Client(), http.MethodPut, denyBase+"/files/content", ownerTok, nil, map[string]any{"path": "real-pol-allowed.txt", "content": "ok"}); resp.StatusCode != http.StatusOK {
			t.Fatalf("real engine non-denied write-file status=%d body=%s, want 200", resp.StatusCode, string(raw))
		}
		// Denied computer.terminal.exec inside open terminal -> forbidden error frame.
		termDenyConn, _, err := dialWS(t, ctx, wsURL(srvDeny.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial terminal with exec deny rule: %v", err)
		}
		defer func() { _ = termDenyConn.Close(websocket.StatusNormalClosure, "done") }()
		var started2 computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, termDenyConn, &started2); err != nil || started2.Type != "started" {
			t.Fatalf("read started2: %+v err=%v", started2, err)
		}
		if err := wsjson.Write(ctx, termDenyConn, map[string]any{"type": "input", "data": "whoami\n"}); err != nil {
			t.Fatalf("write denied whoami: %v", err)
		}
		var denyMsg computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, termDenyConn, &denyMsg); err != nil {
			t.Fatalf("read denyMsg: %v", err)
		}
		if denyMsg.Type != "error" || denyMsg.Code != httpx.CodeForbidden {
			t.Fatalf("expected error/forbidden from real policy deny rule, got %+v", denyMsg)
		}
	})

	t.Run("screen_companion_lease_renewal_serialized_with_input_handback_and_teardown", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		fenceBox := newStrictFenceBox(env.box)
		env.boxes.Set(acmeCompCompID, fenceBox)

		customHandler := computerctl.NewHandler(computerctl.Config{
			Computers:          env.compStore.Computers(),
			Bots:               env.botStore.Bots(),
			Boxes:              env.boxes,
			Leases:             env.leases,
			LeaseRenewInterval: 5 * time.Millisecond,
			Enforcer:           env.enforcer,
			RefusalEnforcer:    env.enforcer,
			AuthzAuditor:       env.auditor,
			Audit:              computerctl.NewAuditChainWriter(env.auditChain),
			Clock:              env.clock,
			Logger:             env.logger,
		})
		mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
			Authenticator: env.authenticator,
			Enforcer:      env.enforcer,
			Auditor:       env.auditor,
			Logger:        env.logger,
		})
		if err != nil {
			t.Fatalf("NewMiddleware: %v", err)
		}
		r := chi.NewRouter()
		r.Use(mw.Handler)
		gen.HandlerFromMux(computerctl.WrapServer(nil, customHandler), r)
		srv := httptest.NewServer(r)
		defer srv.Close()

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, _, err := dialWS(t, ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=control&bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial screen: %v", err)
		}
		_ = readUntilScreenType(t, ctx, conn, "ready")

		// Rapidly send 25 inputs while 5ms background renewals concurrently bump companion fence.
		for i := 0; i < 25; i++ {
			if err := wsjson.Write(ctx, conn, map[string]any{"type": "input", "kind": "mouse_click", "x": i, "y": i, "button": "left"}); err != nil {
				t.Fatalf("write input %d: %v", i, err)
			}
			for {
				var msg computerctl.ScreenWSMessage
				if err := wsjson.Read(ctx, conn, &msg); err != nil {
					t.Fatalf("read input_ack %d: %v", i, err)
				}
				if msg.Type == "frame" {
					continue
				}
				if msg.Type != "input_ack" || !msg.Accepted {
					t.Fatalf("input %d raced with renewal: got %+v", i, msg)
				}
				break
			}
			time.Sleep(2 * time.Millisecond)
		}

		// Handback cleanly releases companion lease with zero orphan leak.
		if err := wsjson.Write(ctx, conn, map[string]any{"type": "handback"}); err != nil {
			t.Fatalf("write handback: %v", err)
		}
		_ = readUntilScreenType(t, ctx, conn, "handback_ack")
		_ = conn.Close(websocket.StatusNormalClosure, "done")

		// Wait briefly for any in-flight renewal tick to finish and verify zero orphan lease.
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			fenceBox.mu.Lock()
			leaked := fenceBox.leaseActive
			fenceBox.mu.Unlock()
			if !leaked {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		fenceBox.mu.Lock()
		defer fenceBox.mu.Unlock()
		if fenceBox.acquireCount < 2 {
			t.Fatalf("expected >=2 companion AcquireLease calls during concurrent input test, got %d", fenceBox.acquireCount)
		}
		if fenceBox.fenceMismatch != 0 {
			t.Fatalf("detected %d companion fence mismatches during concurrent renewal/input", fenceBox.fenceMismatch)
		}
		if fenceBox.leaseActive {
			t.Fatal("companion takeover lease leaked (still active) after handback and disconnect")
		}
	})

	t.Run("terminal_start_ws_and_end_audit_correlate_exact_session_id", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		prov := &blockingTerminalProvider{}
		customHandler := computerctl.NewHandler(computerctl.Config{
			Computers:       env.compStore.Computers(),
			Bots:            env.botStore.Bots(),
			Boxes:           env.boxes,
			Terminals:       prov,
			Enforcer:        env.enforcer,
			RefusalEnforcer: env.enforcer,
			AuthzAuditor:    env.auditor,
			Audit:           computerctl.NewAuditChainWriter(env.auditChain),
			Clock:           env.clock,
			Logger:          env.logger,
		})
		mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
			Authenticator: env.authenticator,
			Enforcer:      env.enforcer,
			Auditor:       env.auditor,
			Logger:        env.logger,
		})
		if err != nil {
			t.Fatalf("NewMiddleware: %v", err)
		}
		r := chi.NewRouter()
		r.Use(mw.Handler)
		gen.HandlerFromMux(computerctl.WrapServer(nil, customHandler), r)
		srv := httptest.NewServer(r)
		defer srv.Close()

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, _, err := dialWS(t, ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial terminal: %v", err)
		}
		var started computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, conn, &started); err != nil || started.Type != "started" {
			t.Fatalf("read started: %+v err=%v", started, err)
		}
		if started.SessionID != "01J00000000000000000000999" {
			t.Fatalf("started.SessionID = %q, want provider ID", started.SessionID)
		}
		_ = conn.Close(websocket.StatusNormalClosure, "done")

		wantTarget := "computer:" + acmeCompCompID + "/terminal:01J00000000000000000000999"
		deadline := time.Now().Add(2 * time.Second)
		var sawStart, sawEnd bool
		for time.Now().Before(deadline) {
			sawStart, sawEnd = false, false
			for _, ev := range listAuditEventsForAccount(t, env.store, acmeAccountID) {
				target := ""
				if ev.Target != nil {
					target = *ev.Target
				}
				if ev.Action == "pty.session.start" && target == wantTarget {
					sawStart = true
				}
				if ev.Action == "pty.session.end" && target == wantTarget {
					sawEnd = true
				}
			}
			if sawStart && sawEnd {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if !sawStart || !sawEnd {
			t.Fatalf("expected correlated start/end target %q; sawStart=%v sawEnd=%v", wantTarget, sawStart, sawEnd)
		}
	})

	t.Run("failed_takeover_writes_compensating_end_audit_and_successful_takeover_correlates_session_id", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Seed a competing human takeover lease so non-forced takeover fails on h.leases.Acquire.
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		otherLease, err := env.leases.Acquire(acmeCtx, lifecycle.LeaseRequest{
			ComputerID: acmeCompCompID,
			BotID:      acmeBotAtlasID,
			Holder:     "user:other-human",
			Kind:       lifecycle.LeaseKindTakeover,
			TTL:        time.Minute,
		})
		if err != nil {
			t.Fatalf("seed competing human lease: %v", err)
		}

		conn, _, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=view&bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial view screen: %v", err)
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()
		_ = readUntilScreenType(t, ctx, conn, "ready")

		// Attempt takeover without force -> fails with lease_held and MUST write compensating takeover.end.
		if err := wsjson.Write(ctx, conn, map[string]any{"type": "takeover", "force": false}); err != nil {
			t.Fatalf("write failing takeover: %v", err)
		}
		errMsg := readUntilScreenType(t, ctx, conn, "error")
		if errMsg.Code != "lease_held" {
			t.Fatalf("failing takeover code = %q, want lease_held", errMsg.Code)
		}

		var failedStartTarget, failedEndTarget string
		for _, ev := range listAuditEventsForAccount(t, env.store, acmeAccountID) {
			target := ""
			if ev.Target != nil {
				target = *ev.Target
			}
			if ev.Action == "computer.screen.takeover.start" {
				failedStartTarget = target
			}
			if ev.Action == "computer.screen.takeover.end" && ev.Outcome == "failed" {
				failedEndTarget = target
			}
		}
		if failedStartTarget == "" || failedStartTarget != failedEndTarget {
			t.Fatalf("compensating takeover.end mismatch: start=%q end=%q", failedStartTarget, failedEndTarget)
		}

		// Release competing lease, retry takeover (now succeeds with upgraded SessionID), then handback.
		_ = env.leases.Release(acmeCtx, acmeCompCompID, acmeBotAtlasID, otherLease.Fence)
		if err := wsjson.Write(ctx, conn, map[string]any{"type": "takeover"}); err != nil {
			t.Fatalf("write succeeding takeover: %v", err)
		}
		tkAck := readUntilScreenType(t, ctx, conn, "takeover_ack")
		if err := wsjson.Write(ctx, conn, map[string]any{"type": "handback"}); err != nil {
			t.Fatalf("write handback: %v", err)
		}
		_ = readUntilScreenType(t, ctx, conn, "handback_ack")

		wantNewTarget := "computer:" + acmeCompCompID + "/screen:" + tkAck.SessionID
		var sawNewStart, sawNewEnd bool
		for _, ev := range listAuditEventsForAccount(t, env.store, acmeAccountID) {
			target := ""
			if ev.Target != nil {
				target = *ev.Target
			}
			if ev.Action == "computer.screen.takeover.start" && target == wantNewTarget {
				sawNewStart = true
			}
			if ev.Action == "computer.screen.takeover.end" && ev.Outcome == "handback" && target == wantNewTarget {
				sawNewEnd = true
			}
		}
		if !sawNewStart || !sawNewEnd {
			t.Fatalf("expected correlated takeover start/end on upgraded session %q; start=%v end=%v", wantNewTarget, sawNewStart, sawNewEnd)
		}
	})

	t.Run("terminal_binary_frames_handle_overflow_and_policy_deny_without_killing_session", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		pol := &stubPolicy{outcome: ports.PolicyOutcomeAllow}

		customHandler := computerctl.NewHandler(computerctl.Config{
			Computers:       env.compStore.Computers(),
			Bots:            env.botStore.Bots(),
			Boxes:           env.boxes,
			Policy:          pol,
			Enforcer:        env.enforcer,
			RefusalEnforcer: env.enforcer,
			AuthzAuditor:    env.auditor,
			Audit:           computerctl.NewAuditChainWriter(env.auditChain),
			Clock:           env.clock,
			Logger:          env.logger,
		})
		mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
			Authenticator: env.authenticator,
			Enforcer:      env.enforcer,
			Auditor:       env.auditor,
			Logger:        env.logger,
		})
		if err != nil {
			t.Fatalf("NewMiddleware: %v", err)
		}
		r := chi.NewRouter()
		r.Use(mw.Handler)
		gen.HandlerFromMux(computerctl.WrapServer(nil, customHandler), r)
		srv := httptest.NewServer(r)
		defer srv.Close()

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		conn, _, err := dialWS(t, ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?bot_id="+acmeBotAtlasID), ownerTok)
		if err != nil {
			t.Fatalf("dial terminal: %v", err)
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()
		var started computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, conn, &started); err != nil || started.Type != "started" {
			t.Fatalf("read started: %+v err=%v", started, err)
		}

		// 1. Oversized binary frame -> invalid_request, session stays alive and buffer resets!
		oversized := make([]byte, (64<<10)+1)
		for i := range oversized {
			oversized[i] = 'x'
		}
		if err := conn.Write(ctx, websocket.MessageBinary, oversized); err != nil {
			t.Fatalf("write oversized binary: %v", err)
		}
		var ovErr computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, conn, &ovErr); err != nil {
			t.Fatalf("read overflow error: %v", err)
		}
		if ovErr.Type != "error" || ovErr.Code != httpx.CodeInvalidRequest {
			t.Fatalf("oversized binary error = %+v, want error/invalid_request", ovErr)
		}

		// Follow-up valid binary command succeeds (proving buffer reset AND session stayed open).
		if err := conn.Write(ctx, websocket.MessageBinary, []byte("whoami\n")); err != nil {
			t.Fatalf("write valid binary after overflow: %v", err)
		}
		var outMsg computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, conn, &outMsg); err != nil {
			t.Fatalf("read output after binary recovery: %v", err)
		}
		if outMsg.Type != "output" || strings.TrimSpace(outMsg.Data) != "hugo" {
			t.Fatalf("binary recovery output = %+v, want hugo", outMsg)
		}

		// 2. Policy deny on binary frame -> forbidden, session still stays open!
		pol.mu.Lock()
		pol.outcome = ports.PolicyOutcomeDeny
		pol.mu.Unlock()
		if err := conn.Write(ctx, websocket.MessageBinary, []byte("whoami\n")); err != nil {
			t.Fatalf("write denied binary: %v", err)
		}
		var polErr computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, conn, &polErr); err != nil {
			t.Fatalf("read policy deny binary error: %v", err)
		}
		if polErr.Type != "error" || polErr.Code != httpx.CodeForbidden {
			t.Fatalf("denied binary error = %+v, want error/forbidden", polErr)
		}
		// Session still answers ping!
		if err := wsjson.Write(ctx, conn, map[string]any{"type": "ping"}); err != nil {
			t.Fatalf("write ping after denied binary: %v", err)
		}
		var pong computerctl.TerminalWSMessage
		if err := wsjson.Read(ctx, conn, &pong); err != nil || pong.Type != "pong" {
			t.Fatalf("expected pong after denied binary, got %+v err=%v", pong, err)
		}
	})

	t.Run("idempotency_key_rejects_spaces_and_blank_headers_with_400", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		base := env.server.URL + "/api/v1/computers/" + acmeCompCompID

		for _, badKey := range []string{"   ", "bad key with spaces", "tab\there"} {
			resp, raw := doJSON(t, env.server.Client(), http.MethodPut, base+"/files/content", ownerTok, map[string]string{
				"Idempotency-Key": badKey,
			}, map[string]any{"path": "bad-idem.txt", "content": "nope"})
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("Idempotency-Key %q status=%d body=%s, want 400", badKey, resp.StatusCode, string(raw))
			}
		}

		// Trimmed key normalizes identically with and without surrounding whitespace.
		r1, raw1 := doJSON(t, env.server.Client(), http.MethodPut, base+"/files/content", ownerTok, map[string]string{
			"Idempotency-Key": "  trim-idem-001  ",
		}, map[string]any{"path": "trim-idem.txt", "content": "v1"})
		if r1.StatusCode != http.StatusOK {
			t.Fatalf("trimmed key write status=%d body=%s", r1.StatusCode, string(raw1))
		}
		r2, raw2 := doJSON(t, env.server.Client(), http.MethodPut, base+"/files/content", ownerTok, map[string]string{
			"Idempotency-Key": "trim-idem-001",
		}, map[string]any{"path": "trim-idem.txt", "content": "v1"})
		if r2.StatusCode != http.StatusOK || string(raw2) != string(raw1) {
			t.Fatalf("trimmed key replay mismatch: status=%d body=%s want=%s", r2.StatusCode, string(raw2), string(raw1))
		}
	})
}

var _ = computerfake.NewBox
var _ = errors.New
