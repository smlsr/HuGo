// Package live_test verifies Ticket: BRW-LIVE (screencast relay at <=10 fps,
// fenced takeover and input rejection without lease, OTel hugo.browser.frames
// emission with service.version, and CR-007 multi-backend ports.LiveViewHandoff).
package live_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/coder/websocket"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/browsermcp"
	"github.com/hugo-ai/hugo/internal/box/chrome"
	"github.com/hugo-ai/hugo/internal/browser/live"
	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	browserfake "github.com/hugo-ai/hugo/pkg/ports/browser/fake"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// TestAC1_ScreencastRelayDeliversFrameOnNavigationWithin1s verifies BRW-LIVE
// AC-1: given a viewer, when the bot navigates, at least one new frame arrives
// within 1 s, Page.startScreencast / Page.screencastFrameAck /
// Page.stopScreencast are issued, and fan-out reaches multiple viewers.
func TestAC1_ScreencastRelayDeliversFrameOnNavigationWithin1s(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	acctCtx := ports.WithAccount(ctx, "acme")

	cdpSrv := newMockLiveCDPServer(t)
	mgr, err := session.NewManager(session.Config{
		BoxDialer: session.BoxDialerFromBrowser(cdpSrv),
	})
	if err != nil {
		t.Fatalf("session.NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	sess, err := mgr.Open(acctCtx, session.OpenRequest{
		AccountID:  "acme",
		BotID:      "atlas",
		RunID:      "run-ac1",
		ComputerID: "comp-1",
		Headless:   true,
	})
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	relay, err := live.NewScreencastRelayFromSession(sess, live.ScreencastConfig{
		MaxFPS: 10,
		Format: "jpeg",
	})
	if err != nil {
		t.Fatalf("NewScreencastRelayFromSession: %v", err)
	}

	viewer1Ch, unsub1, err := relay.Subscribe(acctCtx)
	if err != nil {
		t.Fatalf("Subscribe viewer1: %v", err)
	}
	defer unsub1()

	viewer2Ch, unsub2, err := relay.Subscribe(acctCtx)
	if err != nil {
		t.Fatalf("Subscribe viewer2: %v", err)
	}
	defer unsub2()

	if err := relay.Start(acctCtx); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}

	// Navigating triggers a fresh CDP Page.screencastFrame on the mock browser.
	navStart := time.Now()
	targetURL := "https://portal.acme.test/dashboard"
	if err := sess.RunContext(acctCtx, chromedp.Navigate(targetURL)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	waitFrame := func(name string, ch <-chan ports.ScreenFrame) ports.ScreenFrame {
		t.Helper()
		deadline := time.NewTimer(1 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case f, ok := <-ch:
				if !ok {
					t.Fatalf("%s channel closed before navigation frame arrived", name)
				}
				if strings.Contains(string(f.Data), targetURL) {
					return f
				}
			case <-deadline.C:
				t.Fatalf("%s did not receive post-navigation frame within 1s", name)
			}
		}
	}

	f1 := waitFrame("viewer1", viewer1Ch)
	elapsed := time.Since(navStart)
	f2 := waitFrame("viewer2", viewer2Ch)

	if elapsed > time.Second {
		t.Fatalf("frame latency %v exceeded 1s SLA", elapsed)
	}
	if f1.Format != "jpeg" || f1.Width != 1280 || f1.Height != 720 {
		t.Fatalf("unexpected frame metadata: format=%q width=%d height=%d", f1.Format, f1.Width, f1.Height)
	}
	if f1.Seq == 0 || f1.Seq != f2.Seq {
		t.Fatalf("expected matching non-zero sequence across viewers, got %d vs %d", f1.Seq, f2.Seq)
	}
	if !bytes.Equal(f1.Data, f2.Data) {
		t.Fatalf("fan-out frames differed between viewers")
	}

	// Verify LatestFrame and BrowserFrameSource adapter.
	latest, ok := relay.LatestFrame()
	if !ok || !bytes.Equal(latest.Data, f1.Data) {
		t.Fatalf("LatestFrame mismatch: ok=%v", ok)
	}
	srcFn := relay.BrowserFrameSource()
	rawBytes, format, w, h, err := srcFn(acctCtx, "atlas")
	if err != nil || format != "jpeg" || w != 1280 || h != 720 || !bytes.Equal(rawBytes, f1.Data) {
		t.Fatalf("BrowserFrameSource mismatch: err=%v format=%q %dx%d", err, format, w, h)
	}
	if _, _, _, _, err := srcFn(acctCtx, "other-bot"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for wrong bot on BrowserFrameSource, got %v", err)
	}

	// Verify CDP screencast lifecycle: startScreencast and screencastFrameAck.
	if cdpSrv.startScreencastCalls.Load() != 1 {
		t.Fatalf("expected 1 Page.startScreencast call, got %d", cdpSrv.startScreencastCalls.Load())
	}
	if cdpSrv.ackCalls.Load() == 0 {
		t.Fatalf("expected Page.screencastFrameAck calls > 0, got 0")
	}

	if err := relay.Stop(acctCtx); err != nil {
		t.Fatalf("relay.Stop: %v", err)
	}
	if cdpSrv.stopScreencastCalls.Load() != 1 {
		t.Fatalf("expected 1 Page.stopScreencast call, got %d", cdpSrv.stopScreencastCalls.Load())
	}
	// Subscriber channels close cleanly on Stop.
	select {
	case _, stillOpen := <-viewer1Ch:
		if stillOpen {
			// Drain any buffered frame then expect close.
			for range viewer1Ch {
			}
		}
	case <-time.After(time.Second):
		t.Fatalf("viewer1Ch did not close after Stop")
	}
}

// TestAC1_ScreencastFrameRateCapAtMost10FPS verifies the 10 fps hard cap,
// immediate CDP acking of coalesced frames, trailing-edge delivery of the
// newest frame, slow-subscriber isolation, and tenant scoping.
func TestAC1_ScreencastFrameRateCapAtMost10FPS(t *testing.T) {
	clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	src := newScriptedScreencastSource()

	relay, err := live.NewScreencastRelay(src, live.ScreencastConfig{
		SessionID:        "sess-cap",
		AccountID:        "acme",
		BotID:            "atlas",
		RunID:            "run-cap",
		MaxFPS:           60, // Must clamp to MaxAllowedFPS (10).
		SubscriberBuffer: 2,
		Clock:            clock,
	})
	if err != nil {
		t.Fatalf("NewScreencastRelay: %v", err)
	}
	if got := relay.MaxFPS(); got != live.MaxAllowedFPS {
		t.Fatalf("expected MaxFPS clamped to %d, got %d", live.MaxAllowedFPS, got)
	}

	ctx := ports.WithAccount(context.Background(), "acme")

	// Cross-tenant and unauthenticated Subscribe calls must be rejected.
	if _, _, err := relay.Subscribe(context.Background()); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("expected ErrMissingAccount, got %v", err)
	}
	if _, _, err := relay.Subscribe(ports.WithAccount(context.Background(), "evil-org")); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant viewer, got %v", err)
	}

	fastCh, unsubFast, err := relay.Subscribe(ctx)
	if err != nil {
		t.Fatalf("Subscribe fast: %v", err)
	}
	defer unsubFast()

	// Slow viewer never reads while burst runs; must not stall relay or fastCh.
	slowCh, unsubSlow, err := relay.Subscribe(ctx)
	if err != nil {
		t.Fatalf("Subscribe slow: %v", err)
	}
	defer unsubSlow()

	if err := relay.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = relay.Stop(ctx) }()

	var (
		receivedMu sync.Mutex
		received   []ports.ScreenFrame
		readerDone = make(chan struct{})
	)
	go func() {
		defer close(readerDone)
		for f := range fastCh {
			receivedMu.Lock()
			received = append(received, f)
			receivedMu.Unlock()
		}
	}()

	// Emit 60 frames over 944ms (~60 fps, every 16ms).
	const totalFrames = 60
	for i := 1; i <= totalFrames; i++ {
		if i > 1 {
			clock.Advance(16 * time.Millisecond)
		}
		src.push(live.RawFrame{
			Data:      []byte(fmt.Sprintf("frame-%02d", i)),
			Format:    "jpeg",
			Width:     1280,
			Height:    720,
			SessionID: int64(i),
			At:        clock.Now(),
		})
		// Wait until the relay acks this frame so fake-clock progression is deterministic.
		src.waitAck(t, int64(i))
	}

	// Advance past the final 100ms trailing-edge window so the newest frame flushes.
	clock.Advance(120 * time.Millisecond)
	waitCondition(t, 2*time.Second, func() bool {
		receivedMu.Lock()
		defer receivedMu.Unlock()
		return len(received) > 0 && string(received[len(received)-1].Data) == "frame-60"
	})

	if err := relay.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	<-readerDone

	receivedMu.Lock()
	frames := append([]ports.ScreenFrame(nil), received...)
	receivedMu.Unlock()

	if len(frames) == 0 {
		t.Fatalf("expected relayed frames, got 0")
	}
	if string(frames[0].Data) != "frame-01" {
		t.Fatalf("expected leading frame-01 immediately, got %q", string(frames[0].Data))
	}
	if string(frames[len(frames)-1].Data) != "frame-60" {
		t.Fatalf("expected trailing frame-60 flushed, got %q", string(frames[len(frames)-1].Data))
	}

	// Verify strict <= 10 fps cap: every pair is >= 100ms apart, and no 1-second
	// half-open window [t, t+1s) ever contains more than 10 frames.
	for i := 1; i < len(frames); i++ {
		gap := frames[i].At.Sub(frames[i-1].At)
		if gap < 100*time.Millisecond {
			t.Fatalf("frame gap %v between seq %d and %d violated 10 fps cap (100ms min)", gap, frames[i-1].Seq, frames[i].Seq)
		}
	}
	for i := range frames {
		windowEnd := frames[i].At.Add(time.Second)
		count := 0
		for j := i; j < len(frames) && frames[j].At.Before(windowEnd); j++ {
			count++
		}
		if count > 10 {
			t.Fatalf("window starting at %v contained %d frames (> 10 fps cap)", frames[i].At, count)
		}
	}

	stats := relay.Stats()
	if stats.FramesReceived != totalFrames {
		t.Fatalf("expected %d frames received, got %d", totalFrames, stats.FramesReceived)
	}
	if stats.FramesDropped == 0 {
		t.Fatalf("expected coalesced dropped frames > 0 at 60 fps input")
	}
	if src.ackCount() != totalFrames {
		t.Fatalf("expected all %d CDP frames acked so Chrome never stalls, got %d", totalFrames, src.ackCount())
	}

	// Slow subscriber buffer should contain the most recent frame(s), never wedging.
	var slowFrames []ports.ScreenFrame
	for f := range slowCh {
		slowFrames = append(slowFrames, f)
	}
	if len(slowFrames) == 0 || string(slowFrames[len(slowFrames)-1].Data) != "frame-60" {
		t.Fatalf("expected slow viewer to receive latest frame-60, got %d frames", len(slowFrames))
	}
}

// TestAC2_InputRejectedWithoutTakeoverLoggedOnceAndForwardedWithLease verifies
// BRW-LIVE AC-2: without an active takeover lease, viewer input is dropped and
// logged once without leaking typed secrets; acquiring takeover forwards
// pointer and keyboard events over CDP; hand-back releases the lease so
// subsequent input is rejected again.
func TestAC2_InputRejectedWithoutTakeoverLoggedOnceAndForwardedWithLease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	acctCtx := ports.WithAccount(ctx, "acme")
	otherTenantCtx := ports.WithAccount(ctx, "other-org")

	clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
	leaseMgr := lifecycle.NewLeaseManager(lifecycle.LeaseConfig{
		Clock:      clock,
		DefaultTTL: 2 * time.Minute,
	})

	cdpSrv := newMockLiveCDPServer(t)
	mgr, err := session.NewManager(session.Config{
		BoxDialer: session.BoxDialerFromBrowser(cdpSrv),
	})
	if err != nil {
		t.Fatalf("session.NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	sess, err := mgr.Open(acctCtx, session.OpenRequest{
		AccountID:  "acme",
		BotID:      "atlas",
		RunID:      "run-ac2",
		ComputerID: "comp-1",
		Headless:   true,
	})
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	var logBuf safeBuffer
	logger := telemetry.NewLogger(
		"hugo-cloud",
		telemetry.WithLogOutput(&logBuf),
		telemetry.WithDisableOTelLogBridge(),
	)

	ctrl, err := live.NewTakeoverControllerFromSession(sess, live.TakeoverConfig{
		Leases: live.NewLifecycleLeaseAdapter(leaseMgr),
		Clock:  clock,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("NewTakeoverControllerFromSession: %v", err)
	}

	// Bot holds an autonomous lease — there is still NO human takeover.
	botLease, err := leaseMgr.Acquire(acctCtx, lifecycle.LeaseRequest{
		ComputerID: "comp-1",
		BotID:      "atlas",
		Holder:     "bot-atlas",
		Kind:       lifecycle.LeaseKindBot,
	})
	if err != nil {
		t.Fatalf("bot Acquire: %v", err)
	}

	// Phase 1: Viewer sends multiple pointer & keyboard events without takeover.
	secretBeforeTakeover := "super-secret-password-before-takeover-991"
	rejectedInputs := []ports.InputRequest{
		{Kind: ports.InputKindMouseMove, X: 100, Y: 200},
		{Kind: ports.InputKindClick, X: 100, Y: 200, Button: "left"},
		{Kind: ports.InputKindWheel, X: 100, Y: 200, DeltaY: 120},
		{Kind: ports.InputKindKeyDown, Key: "Enter"},
		{Kind: ports.InputKindType, Text: secretBeforeTakeover},
	}
	for i, req := range rejectedInputs {
		res, err := ctrl.SendInput(acctCtx, "owner@acme.test", botLease.Fence, req)
		if !errors.Is(err, live.ErrNoTakeover) || !errors.Is(err, ports.ErrBoxLeaseLost) {
			t.Fatalf("input[%d] (%s): expected ErrNoTakeover/ErrBoxLeaseLost, got res=%+v err=%v", i, req.Kind, res, err)
		}
		if res != nil {
			t.Fatalf("input[%d]: expected nil result when dropped", i)
		}
	}

	if got := cdpSrv.inputEvents(); len(got) != 0 {
		t.Fatalf("expected 0 CDP input events forwarded without takeover, got %d", len(got))
	}

	dropLogs := parseLogEvents(t, logBuf.String(), live.LogEvent, "input_dropped_no_takeover")
	if len(dropLogs) != 1 {
		t.Fatalf("AC-2 violated: expected dropped input logged ONCE, got %d log lines:\n%s", len(dropLogs), logBuf.String())
	}
	if dropLogs[0]["account_id"] != "acme" || dropLogs[0]["bot_id"] != "atlas" || dropLogs[0]["run_id"] != "run-ac2" {
		t.Fatalf("missing required correlation fields in drop log: %+v", dropLogs[0])
	}
	if strings.Contains(logBuf.String(), secretBeforeTakeover) {
		t.Fatalf("typed secret leaked into logs")
	}

	// Cross-tenant takeover must fail with 404 (ports.ErrNotFound).
	if _, err := ctrl.Takeover(otherTenantCtx, "intruder@other.test"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant Takeover, got %v", err)
	}

	// Phase 2: Viewer acquires takeover lease, preempting the bot.
	lease, err := ctrl.Takeover(acctCtx, "owner@acme.test")
	if err != nil {
		t.Fatalf("Takeover: %v", err)
	}
	if lease.Fence <= botLease.Fence || lease.Holder != "owner@acme.test" {
		t.Fatalf("unexpected takeover lease: %+v (bot fence %d)", lease, botLease.Fence)
	}
	if _, err := leaseMgr.ValidateForBot(acctCtx, "comp-1", "atlas", botLease.Fence); !errors.Is(err, lifecycle.ErrLeaseHeld) {
		t.Fatalf("expected bot lease preempted (ErrLeaseHeld) after takeover, got %v", err)
	}

	// Stale fence and non-holder are still rejected and logged once.
	for range 3 {
		if _, err := ctrl.SendInput(acctCtx, "other-viewer@acme.test", lease.Fence, ports.InputRequest{Kind: ports.InputKindClick, X: 10, Y: 10}); !errors.Is(err, live.ErrLeaseNotHeld) {
			t.Fatalf("expected ErrLeaseNotHeld for non-holder, got %v", err)
		}
		if _, err := ctrl.SendInput(acctCtx, "owner@acme.test", lease.Fence-1, ports.InputRequest{Kind: ports.InputKindClick, X: 10, Y: 10}); !errors.Is(err, live.ErrLeaseNotHeld) {
			t.Fatalf("expected ErrLeaseNotHeld for stale fence, got %v", err)
		}
	}

	// Active takeover holder forwards all pointer & keyboard event kinds over CDP.
	secretDuringTakeover := "typed-during-takeover-secret-773"
	forwarded := []ports.InputRequest{
		{Kind: ports.InputKindMouseMove, X: 50, Y: 60},
		{Kind: ports.InputKindMouseDown, X: 50, Y: 60, Button: "right"},
		{Kind: ports.InputKindMouseUp, X: 50, Y: 60, Button: "right"},
		{Kind: ports.InputKindClick, X: 120, Y: 240, Button: "left", Modifiers: []string{"shift"}},
		{Kind: ports.InputKindWheel, X: 120, Y: 240, DeltaX: 0, DeltaY: -80},
		{Kind: ports.InputKindKeyDown, Key: "Enter"},
		{Kind: ports.InputKindKeyUp, Key: "Enter"},
		{Kind: ports.InputKindKeyDown, Key: "ArrowUp"},
		{Kind: ports.InputKindKeyDown, Key: "a", Modifiers: []string{"ctrl"}},
		{Kind: ports.InputKindType, Text: secretDuringTakeover},
	}
	for i, req := range forwarded {
		res, err := ctrl.SendInput(acctCtx, "owner@acme.test", lease.Fence, req)
		if err != nil {
			t.Fatalf("forwarded[%d] (%s) failed: %v", i, req.Kind, err)
		}
		if res == nil || !res.Accepted || res.Fence != lease.Fence {
			t.Fatalf("forwarded[%d]: unexpected result %+v", i, res)
		}
	}

	events := cdpSrv.inputEvents()
	// 1 move + 1 down + 1 up + 3 click (move+down+up) + 1 wheel + 4 keys + 1 insertText = 12 CDP commands.
	if len(events) != 12 {
		t.Fatalf("expected 12 CDP input events, got %d: %+v", len(events), events)
	}
	if events[len(events)-1].Method != "Input.insertText" || !strings.Contains(events[len(events)-1].Params, secretDuringTakeover) {
		t.Fatalf("expected final CDP command Input.insertText with typed text, got %+v", events[len(events)-1])
	}
	if strings.Contains(logBuf.String(), secretDuringTakeover) {
		t.Fatalf("typed text during takeover leaked into logs")
	}

	// Renew extends expiry cleanly.
	clock.Advance(30 * time.Second)
	renewed, err := ctrl.Renew(acctCtx, "owner@acme.test", lease.Fence)
	if err != nil || !renewed.ExpiresAt.After(lease.ExpiresAt) {
		t.Fatalf("Renew failed: renewed=%+v err=%v", renewed, err)
	}

	// Phase 3: Hand-back releases the takeover lease; subsequent input is dropped and logged once.
	if err := ctrl.HandBack(acctCtx, "owner@acme.test", lease.Fence); err != nil {
		t.Fatalf("HandBack: %v", err)
	}
	if _, ok, err := ctrl.ActiveLease(acctCtx); err != nil || ok {
		t.Fatalf("expected no active takeover lease after HandBack, got ok=%v err=%v", ok, err)
	}

	beforeCount := len(cdpSrv.inputEvents())
	for range 4 {
		if _, err := ctrl.SendInput(acctCtx, "owner@acme.test", lease.Fence, ports.InputRequest{Kind: ports.InputKindClick, X: 1, Y: 1}); !errors.Is(err, live.ErrNoTakeover) {
			t.Fatalf("expected ErrNoTakeover after HandBack, got %v", err)
		}
	}
	if len(cdpSrv.inputEvents()) != beforeCount {
		t.Fatalf("expected zero CDP commands after HandBack")
	}
	postHandbackDropLogs := parseLogEvents(t, logBuf.String(), live.LogEvent, "input_dropped_no_takeover")
	if len(postHandbackDropLogs) != 2 {
		t.Fatalf("expected exactly 1 drop log before takeover + 1 after handback = 2, got %d", len(postHandbackDropLogs))
	}
}

// TestAC3_BrowserFramesMetricEmittedWithServiceVersion verifies BRW-LIVE AC-3:
// running one pass of the screencast relay emits hugo.browser.frames via OTel
// with zero entity-ID attributes and service.version equal to make version
// (buildinfo.FullVersion()), validated both in-process and against
// scripts/stack/otel_assert.py.
func TestAC3_BrowserFramesMetricEmittedWithServiceVersion(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acme")

	reader := sdkmetric.NewManualReader()
	spanRecorder := tracetest.NewSpanRecorder()
	providers, err := telemetry.Setup(ctx, "hugo-cloud",
		telemetry.WithSetGlobal(false),
		telemetry.WithMetricReader(reader),
		telemetry.WithSpanProcessor(spanRecorder),
		telemetry.WithDisableRetry(),
		telemetry.WithLogWriter(io.Discard),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	defer func() { _ = providers.Shutdown(ctx) }()

	clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))
	src := newScriptedScreencastSource()

	relay, err := live.NewScreencastRelay(src, live.ScreencastConfig{
		SessionID: "sess-ac3",
		AccountID: "acme",
		BotID:     "atlas",
		RunID:     "run-ac3",
		MaxFPS:    10,
		Clock:     clock,
		Meter:     providers.MeterProvider.Meter("hugo.browser.live"),
		Tracer:    providers.TracerProvider.Tracer("hugo.browser.live"),
	})
	if err != nil {
		t.Fatalf("NewScreencastRelay: %v", err)
	}

	ch, unsub, err := relay.Subscribe(ctx)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer unsub()

	if err := relay.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	const wantFrames = 3
	for i := 1; i <= wantFrames; i++ {
		if i > 1 {
			clock.Advance(150 * time.Millisecond)
		}
		src.push(live.RawFrame{
			Data:      []byte(fmt.Sprintf("otel-frame-%d", i)),
			Format:    "jpeg",
			Width:     1280,
			Height:    720,
			SessionID: int64(i),
			At:        clock.Now(),
		})
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for frame %d", i)
		}
	}

	if err := relay.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}

	wantVersion := buildinfo.FullVersion()
	if wantVersion == "" {
		t.Fatalf("buildinfo.FullVersion() returned empty string")
	}

	gotVersion := ""
	for _, kv := range rm.Resource.Attributes() {
		if string(kv.Key) == "service.version" {
			gotVersion = kv.Value.AsString()
		}
	}
	if gotVersion != wantVersion {
		t.Fatalf("expected resource service.version=%q, got %q", wantVersion, gotVersion)
	}

	var (
		foundMetric bool
		metricTotal int64
	)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricBrowserFrames {
				continue
			}
			foundMetric = true
			if m.Unit != "1" {
				t.Fatalf("expected unit \"1\", got %q", m.Unit)
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("expected Sum[int64] for %s, got %T", m.Name, m.Data)
			}
			if !sum.IsMonotonic {
				t.Fatalf("expected monotonic counter for %s", m.Name)
			}
			for _, dp := range sum.DataPoints {
				if dp.Attributes.Len() != 0 {
					t.Fatalf("hugo.browser.frames must have zero attributes (no entity IDs), got %v", dp.Attributes)
				}
				metricTotal += dp.Value
			}
		}
	}
	if !foundMetric {
		t.Fatalf("metric %s not found in collected OTel metrics", telemetry.MetricBrowserFrames)
	}
	if metricTotal != wantFrames {
		t.Fatalf("expected %s count %d, got %d", telemetry.MetricBrowserFrames, wantFrames, metricTotal)
	}

	// Verify collector file-exporter assertion via scripts/stack/otel_assert.py.
	repoRoot := findRepoRoot(t)
	assertScript := filepath.Join(repoRoot, "scripts", "stack", "otel_assert.py")
	if _, err := os.Stat(assertScript); err == nil {
		if py, perr := exec.LookPath("python3"); perr == nil {
			tmpDir := t.TempDir()
			writeOTLPFixtureFiles(t, tmpDir, rm, spanRecorder.Ended())
			cmd := exec.CommandContext(ctx, py, assertScript,
				"--dir", tmpDir,
				"--expected-version", wantVersion,
				"--require", telemetry.MetricBrowserFrames,
			)
			cmd.Dir = repoRoot
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("otel_assert.py failed: %v\n%s", runErr, string(out))
			}
		}
	}
}

// TestAC4_CleanPackageConcurrencyBoxScreenAndValidation covers BRW-LIVE AC-4:
// concurrent subscriber churn under -race, BoxScreenSource & BoxInputDispatcher
// integration, lease rollback on BoxScreen failure, and input validation.
func TestAC4_CleanPackageConcurrencyBoxScreenAndValidation(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acme")

	// 1. BoxScreenSource + ScreencastRelay streaming & concurrent viewers under -race.
	boxScreen := newMockBoxScreen()
	boxSrc, err := live.NewBoxScreenSource(boxScreen, "box-sess-1")
	if err != nil {
		t.Fatalf("NewBoxScreenSource: %v", err)
	}
	relay, err := live.NewScreencastRelay(boxSrc, live.ScreencastConfig{
		SessionID: "box-sess-1",
		AccountID: "acme",
		BotID:     "atlas",
		MaxFPS:    10,
	})
	if err != nil {
		t.Fatalf("NewScreencastRelay: %v", err)
	}
	if err := relay.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			subCtx, subCancel := context.WithCancel(ctx)
			defer subCancel()
			ch, unsub, serr := relay.Subscribe(subCtx)
			if serr != nil {
				return
			}
			defer unsub()
			select {
			case <-ch:
			case <-time.After(50 * time.Millisecond):
			}
			_, _ = relay.LatestFrame()
			_ = relay.Stats()
		}(i)
	}
	boxScreen.emit(ports.ScreenFrame{
		SessionID: "box-sess-1",
		Format:    "png",
		Width:     800,
		Height:    600,
		Data:      []byte("box-png-1"),
		Seq:       1,
		At:        time.Now().UTC(),
	})
	wg.Wait()

	if err := relay.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := relay.Stop(ctx); err != nil {
		t.Fatalf("idempotent second Stop failed: %v", err)
	}
	if _, _, err := relay.Subscribe(ctx); !errors.Is(err, live.ErrRelayClosed) {
		t.Fatalf("expected ErrRelayClosed after Stop, got %v", err)
	}

	// 2. BoxInputDispatcher + BoxScreen lease synchronization and rollback.
	mockBox := &mockBoxPort{}
	boxDisp, err := live.NewBoxInputDispatcher(mockBox)
	if err != nil {
		t.Fatalf("NewBoxInputDispatcher: %v", err)
	}

	ctrl, err := live.NewTakeoverController(live.TakeoverConfig{
		AccountID:    "acme",
		BotID:        "atlas",
		ComputerID:   "comp-box-1",
		Dispatcher:   boxDisp,
		BoxScreen:    boxScreen,
		BoxSessionID: "box-sess-1",
	})
	if err != nil {
		t.Fatalf("NewTakeoverController: %v", err)
	}

	// Simulate BoxScreen.AcquireLease failure -> must roll back lifecycle takeover lease!
	boxScreen.failNextAcquire = true
	if _, err := ctrl.Takeover(ctx, "owner@acme.test"); err == nil {
		t.Fatalf("expected Takeover failure when BoxScreen.AcquireLease fails")
	}
	if _, active, err := ctrl.ActiveLease(ctx); err != nil || active {
		t.Fatalf("expected lifecycle takeover lease rolled back on BoxScreen failure, active=%v err=%v", active, err)
	}

	// Succeeds when BoxScreen is healthy.
	boxScreen.failNextAcquire = false
	lease, err := ctrl.Takeover(ctx, "owner@acme.test")
	if err != nil {
		t.Fatalf("Takeover: %v", err)
	}
	if _, err := ctrl.SendInput(ctx, "owner@acme.test", lease.Fence, ports.InputRequest{
		Kind: ports.InputKindClick, X: 42, Y: 84, Button: "left",
	}); err != nil {
		t.Fatalf("SendInput over BoxInputDispatcher: %v", err)
	}
	if mockBox.count.Load() != 1 {
		t.Fatalf("expected 1 Box.Input call, got %d", mockBox.count.Load())
	}

	// Validation errors reject invalid inputs before touching the dispatcher.
	invalidReqs := []ports.InputRequest{
		{Kind: ports.InputKindClick, X: -1, Y: 10},
		{Kind: ports.InputKindKeyDown, Key: ""},
		{Kind: ports.InputKindType, Text: ""},
		{Kind: ports.InputKind("unknown_kind")},
	}
	for _, bad := range invalidReqs {
		if _, err := ctrl.SendInput(ctx, "owner@acme.test", lease.Fence, bad); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %+v, got %v", bad, err)
		}
	}

	if err := ctrl.HandBack(ctx, "owner@acme.test", lease.Fence); err != nil {
		t.Fatalf("HandBack: %v", err)
	}
	if boxScreen.releaseCalls.Load() != 1 {
		t.Fatalf("expected BoxScreen.ReleaseLease called once on HandBack, got %d", boxScreen.releaseCalls.Load())
	}
}

// TestAC5_CR007_LiveViewHandoffAcrossAllThreeModesAndHugoFakes verifies the
// CR-007 amendment for BRW-LIVE:
//   - browserbase-mcp and kernel-mcp against hugo-fakes return
//     handoff_mode: provider_live_view pointing to /fake/browser-mcp/live-view/{token}
//     with valid expiry and zero leaked credentials
//   - expiry check & refresh hook automatically mint a fresh signed URL
//   - credential leaks are rejected and roll back acquired leases
//   - box_screencast and local_host_window handoffs work across Tier 1 & Tier 2
func TestAC5_CR007_LiveViewHandoffAcrossAllThreeModesAndHugoFakes(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acme")
	clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))

	fakeHandler := browsermcp.NewHandlerWithConfig(browsermcp.Config{
		MountPrefix: "/fake/browser-mcp",
		LiveViewTTL: 15 * time.Minute,
		Now:         clock.Now,
	})
	mux := http.NewServeMux()
	mux.Handle("/fake/browser-mcp/", fakeHandler)
	mux.Handle("/fake/browser-mcp", fakeHandler)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	providers := []struct {
		name        string
		kind        ports.BrowserBackendKind
		pathPrefix  string
		apiKey      string
		authHeader  string
		authValueFn func(string) string
	}{
		{
			name:        "browserbase_mcp",
			kind:        ports.BrowserBackendBrowserbaseMCP,
			pathPrefix:  "/fake/browser-mcp/browserbase",
			apiKey:      "bb_secret_api_key_do_not_leak_98765",
			authHeader:  "X-BB-API-Key",
			authValueFn: func(k string) string { return k },
		},
		{
			name:        "kernel_mcp",
			kind:        ports.BrowserBackendKernelMCP,
			pathPrefix:  "/fake/browser-mcp/kernel",
			apiKey:      "krn_secret_api_key_do_not_leak_54321",
			authHeader:  "Authorization",
			authValueFn: func(k string) string { return "Bearer " + k },
		},
	}

	for _, tc := range providers {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf safeBuffer
			logger := telemetry.NewLogger(
				"hugo-cloud",
				telemetry.WithLogOutput(&logBuf),
				telemetry.WithDisableOTelLogBridge(),
			)

			// 1. Create active session on hugo-fakes browser-mcp double.
			createReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
				srv.URL+tc.pathPrefix+"/v1/sessions",
				strings.NewReader(`{"bot_id":"atlas","site_origin":"https://portal.strict-partner.test"}`),
			)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			createReq.Header.Set("Content-Type", "application/json")
			createReq.Header.Set(tc.authHeader, tc.authValueFn(tc.apiKey))

			resp, err := srv.Client().Do(createReq)
			if err != nil {
				t.Fatalf("create cloud session: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusCreated {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("create session status=%d body=%s", resp.StatusCode, string(body))
			}
			var created struct {
				SessionID string `json:"session_id"`
				ContextID string `json:"context_id"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
				t.Fatalf("decode created session: %v", err)
			}
			if created.SessionID == "" {
				t.Fatalf("expected non-empty cloud session_id")
			}

			// 2. Wire CloudLiveViewFetcher + TakeoverController.
			fetcher, err := live.NewCloudLiveViewFetcher(live.CloudLiveViewConfig{
				BackendKind: tc.kind,
				EndpointURL: srv.URL + tc.pathPrefix,
				APIKey:      tc.apiKey,
				HTTPClient:  srv.Client(),
				Clock:       clock,
			})
			if err != nil {
				t.Fatalf("NewCloudLiveViewFetcher: %v", err)
			}

			ctrl, err := live.NewTakeoverController(live.TakeoverConfig{
				AccountID:        "acme",
				BotID:            "atlas",
				RunID:            "run-cr007-" + tc.name,
				ComputerID:       "comp-cloud-" + tc.name,
				Clock:            clock,
				Logger:           logger,
				ForbiddenSecrets: []string{tc.apiKey},
			})
			if err != nil {
				t.Fatalf("NewTakeoverController: %v", err)
			}

			res, err := ctrl.CreateHandoff(ctx, live.HandoffRequest{
				HolderID:        "owner@acme.test",
				BackendKind:     tc.kind,
				RemoteSessionID: created.SessionID,
				RemoteContextID: created.ContextID,
				Refresh:         fetcher.RefreshFunc(created.SessionID),
			})
			if err != nil {
				t.Fatalf("CreateHandoff: %v", err)
			}

			if res.HandoffMode != ports.LiveViewModeProviderLiveView {
				t.Fatalf("expected handoff_mode=%q, got %q", ports.LiveViewModeProviderLiveView, res.HandoffMode)
			}
			if res.Handoff.Mode != ports.LiveViewModeProviderLiveView {
				t.Fatalf("expected Handoff.Mode=%q, got %q", ports.LiveViewModeProviderLiveView, res.Handoff.Mode)
			}
			if res.Handoff.BackendKind != tc.kind {
				t.Fatalf("expected backend_kind=%q, got %q", tc.kind, res.Handoff.BackendKind)
			}
			if !strings.Contains(res.Handoff.URL, "/fake/browser-mcp/live-view/") {
				t.Fatalf("expected signed URL pointing to /fake/browser-mcp/live-view/{token}, got %q", res.Handoff.URL)
			}
			token := strings.TrimPrefix(res.Handoff.URL[strings.Index(res.Handoff.URL, "/fake/browser-mcp/live-view/"):], "/fake/browser-mcp/live-view/")
			if strings.TrimSpace(token) == "" {
				t.Fatalf("expected non-empty signed token in URL %q", res.Handoff.URL)
			}
			if !res.Handoff.ExpiresAt.After(clock.Now()) {
				t.Fatalf("expected valid future expiry, got %v (now=%v)", res.Handoff.ExpiresAt, clock.Now())
			}
			if res.Lease == nil || res.Lease.Fence == 0 {
				t.Fatalf("expected takeover lease acquired for handoff, got %+v", res.Lease)
			}

			// Verify JSON representation carries handoff_mode: provider_live_view and zero leaked credentials.
			rawJSON, err := json.Marshal(res)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			if !strings.Contains(string(rawJSON), `"handoff_mode":"provider_live_view"`) {
				t.Fatalf("expected handoff_mode: provider_live_view in JSON: %s", string(rawJSON))
			}
			if strings.Contains(string(rawJSON), tc.apiKey) {
				t.Fatalf("API key leaked into HandoffResult JSON")
			}
			if strings.Contains(logBuf.String(), tc.apiKey) || strings.Contains(logBuf.String(), token) {
				t.Fatalf("API key or signed live-view token leaked into logs:\n%s", logBuf.String())
			}

			// Verify the signed Live View URL is live on hugo-fakes (HTTP 200).
			lvResp, err := srv.Client().Get(res.Handoff.URL)
			if err != nil {
				t.Fatalf("GET live-view URL: %v", err)
			}
			_ = lvResp.Body.Close()
			if lvResp.StatusCode != http.StatusOK {
				t.Fatalf("expected HTTP 200 on signed live-view URL, got %d", lvResp.StatusCode)
			}

			// 3. Advance clock past expiry skew -> EnsureFreshHandoff automatically refreshes.
			clock.Advance(14*time.Minute + 45*time.Second)
			refreshed, didRefresh, err := ctrl.EnsureFreshHandoff(ctx, res.Handoff, fetcher.RefreshFunc(created.SessionID))
			if err != nil {
				t.Fatalf("EnsureFreshHandoff: %v", err)
			}
			if !didRefresh {
				t.Fatalf("expected refresh hook invoked near expiry")
			}
			if refreshed.URL == res.Handoff.URL {
				t.Fatalf("expected freshly minted live-view token URL on refresh")
			}
			if !refreshed.ExpiresAt.After(res.Handoff.ExpiresAt) {
				t.Fatalf("expected extended expiry after refresh: old=%v new=%v", res.Handoff.ExpiresAt, refreshed.ExpiresAt)
			}
		})
	}

	t.Run("expiry_and_credential_leak_guards_rollback_lease", func(t *testing.T) {
		ctrl, err := live.NewTakeoverController(live.TakeoverConfig{
			AccountID:        "acme",
			BotID:            "atlas",
			ComputerID:       "comp-guard",
			Clock:            clock,
			ForbiddenSecrets: []string{"secret-token-xyz"},
		})
		if err != nil {
			t.Fatalf("NewTakeoverController: %v", err)
		}

		// Expired handoff even after refresh fails with ErrHandoffExpired and rolls back lease.
		_, err = ctrl.CreateHandoff(ctx, live.HandoffRequest{
			HolderID:    "owner@acme.test",
			BackendKind: ports.BrowserBackendBrowserbaseMCP,
			Refresh: func(context.Context) (ports.LiveViewHandoff, error) {
				return ports.LiveViewHandoff{
					Mode:        ports.LiveViewModeProviderLiveView,
					BackendKind: ports.BrowserBackendBrowserbaseMCP,
					URL:         "https://live.provider.test/fake/browser-mcp/live-view/tok1",
					ExpiresAt:   clock.Now().Add(-1 * time.Minute),
				}, nil
			},
		})
		if !errors.Is(err, live.ErrHandoffExpired) {
			t.Fatalf("expected ErrHandoffExpired, got %v", err)
		}
		if _, active, _ := ctrl.ActiveLease(ctx); active {
			t.Fatalf("expected takeover lease rolled back on expired handoff")
		}

		// Credential leak variants all fail with ErrCredentialLeak and roll back lease.
		leakyURLs := []string{
			"https://user:pass@live.provider.test/lv/tok",
			"https://live.provider.test/lv/tok?api_key=abc123",
			"https://live.provider.test/lv/tok#access_token=abc123",
			"https://live.provider.test/devtools/browser/cap-token",
			"https://live.provider.test/lv/secret-token-xyz",
		}
		for _, badURL := range leakyURLs {
			_, err = ctrl.CreateHandoff(ctx, live.HandoffRequest{
				HolderID:    "owner@acme.test",
				BackendKind: ports.BrowserBackendBrowserbaseMCP,
				InitialHandoff: &ports.LiveViewHandoff{
					Mode:        ports.LiveViewModeProviderLiveView,
					BackendKind: ports.BrowserBackendBrowserbaseMCP,
					URL:         badURL,
					ExpiresAt:   clock.Now().Add(10 * time.Minute),
				},
			})
			if !errors.Is(err, live.ErrCredentialLeak) {
				t.Fatalf("URL %q: expected ErrCredentialLeak, got %v", badURL, err)
			}
			if _, active, _ := ctrl.ActiveLease(ctx); active {
				t.Fatalf("URL %q: expected lease rolled back", badURL)
			}
		}
	})

	t.Run("box_screencast_and_local_host_window_modes", func(t *testing.T) {
		var prompted []live.LocalHostPrompt
		ctrl, err := live.NewTakeoverController(live.TakeoverConfig{
			AccountID:        "acme",
			BotID:            "atlas",
			ComputerID:       "comp-modes",
			Clock:            clock,
			BoxScreencastURL: "/v1/computers/comp-modes/live",
			HostName:         "macbook-alice",
			LocalHostPromptFunc: func(_ context.Context, p live.LocalHostPrompt) error {
				prompted = append(prompted, p)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("NewTakeoverController: %v", err)
		}

		// Mode 1: box_screencast (box-chromedp / hugo-boxd).
		boxRes, err := ctrl.CreateHandoff(ctx, live.HandoffRequest{
			HolderID:        "owner@acme.test",
			BackendKind:     ports.BrowserBackendBoxChromeDP,
			RemoteSessionID: "box-cdp-1",
		})
		if err != nil {
			t.Fatalf("box_screencast CreateHandoff: %v", err)
		}
		if boxRes.HandoffMode != ports.LiveViewModeBoxScreencast || boxRes.Handoff.URL != "/v1/computers/comp-modes/live" {
			t.Fatalf("unexpected box_screencast result: %+v", boxRes)
		}
		if err := ctrl.HandBack(ctx, "owner@acme.test", boxRes.Lease.Fence); err != nil {
			t.Fatalf("HandBack: %v", err)
		}

		// Mode 2: local_host_window via fake ports.BrowserSession (paired hugod prompt).
		fb := browserfake.NewBackend(
			ports.BrowserBackendChromeDevToolsMCP,
			browserfake.WithEnabled(true),
			browserfake.WithNowFunc(clock.Now),
		)
		localSess, err := fb.Open(ctx, ports.BrowserOpenRequest{
			AccountID:         "acme",
			BotID:             "atlas",
			LocalOptInEnabled: true,
		})
		if err != nil {
			t.Fatalf("fake local backend Open: %v", err)
		}
		defer func() { _ = localSess.Close() }()

		localRes, err := ctrl.CreateHandoff(ctx, live.HandoffRequest{
			HolderID: "owner@acme.test",
			Session:  localSess,
		})
		if err != nil {
			t.Fatalf("local_host_window CreateHandoff: %v", err)
		}
		if localRes.HandoffMode != ports.LiveViewModeLocalHostWindow || localRes.Handoff.URL != "" {
			t.Fatalf("unexpected local_host_window result: %+v", localRes)
		}
		if localRes.LocalPrompt == nil || localRes.LocalPrompt.HostName != "macbook-alice" {
			t.Fatalf("expected paired hugod LocalHostPrompt, got %+v", localRes.LocalPrompt)
		}
		if len(prompted) != 1 || !strings.Contains(prompted[0].Message, "macbook-alice") {
			t.Fatalf("expected LocalHostPromptFunc called once with host name, got %+v", prompted)
		}
	})
}

// TestAC1_RealChromeScreencastAndTakeoverInput exercises real Page.startScreencast
// JPEG streaming and real CDP pointer+keyboard input forwarding against headless
// Chromium when a Chrome binary is installed on the host.
func TestAC1_RealChromeScreencastAndTakeoverInput(t *testing.T) {
	chromeBin := findChromeBinary()
	if chromeBin == "" {
		t.Skip("no chrome/chromium binary installed; covered by mock CDP tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	acctCtx := ports.WithAccount(ctx, "acme")

	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><html><body style="margin:0;background:#1a4;">
			<h1 style="margin:0;padding:12px;color:#fff;">HUGO Live View Fixture</h1>
			<input id="entry" type="text" style="position:fixed;left:20px;top:80px;width:300px;height:40px;" />
		</body></html>`)
	}))
	defer pageSrv.Close()

	chromeMgr, err := chrome.NewManager(chrome.Config{
		HomeDir:    t.TempDir(),
		ComputerID: "comp-real-live",
		ChromeBin:  chromeBin,
	})
	if err != nil {
		t.Fatalf("chrome.NewManager: %v", err)
	}
	defer func() { _ = chromeMgr.Close() }()

	sessMgr, err := session.NewManager(session.Config{
		BoxDialer: session.BoxDialerFromBrowser(chromeMgr),
	})
	if err != nil {
		t.Fatalf("session.NewManager: %v", err)
	}
	defer func() { _ = sessMgr.Close() }()

	sess, err := sessMgr.Open(acctCtx, session.OpenRequest{
		AccountID:  "acme",
		BotID:      "atlas",
		RunID:      "run-real-chrome",
		ComputerID: "comp-real-live",
		Headless:   true,
	})
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	relay, err := live.NewScreencastRelayFromSession(sess, live.ScreencastConfig{
		MaxFPS: 10,
		Format: "jpeg",
	})
	if err != nil {
		t.Fatalf("NewScreencastRelayFromSession: %v", err)
	}
	frameCh, unsub, err := relay.Subscribe(acctCtx)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer unsub()

	if err := relay.Start(acctCtx); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer func() { _ = relay.Stop(acctCtx) }()

	// Drain any initial about:blank paint frame, then navigate and assert a new JPEG frame within 1s.
	select {
	case <-frameCh:
	case <-time.After(200 * time.Millisecond):
	}

	navStart := time.Now()
	if err := sess.RunContext(acctCtx, chromedp.Navigate(pageSrv.URL)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	var gotFrame ports.ScreenFrame
	select {
	case gotFrame = <-frameCh:
	case <-time.After(1 * time.Second):
		t.Fatalf("no new JPEG frame arrived from real Chrome within 1s after navigation")
	}
	if time.Since(navStart) > time.Second {
		t.Fatalf("real Chrome screencast frame took %v (> 1s)", time.Since(navStart))
	}
	// JPEG SOI magic bytes: 0xFF 0xD8.
	if len(gotFrame.Data) < 2 || gotFrame.Data[0] != 0xFF || gotFrame.Data[1] != 0xD8 {
		t.Fatalf("expected valid JPEG frame (0xFF 0xD8), got %d bytes prefix=%x", len(gotFrame.Data), gotFrame.Data[:min(4, len(gotFrame.Data))])
	}

	// Verify real CDP click + type forwarding through TakeoverController.
	ctrl, err := live.NewTakeoverControllerFromSession(sess, live.TakeoverConfig{})
	if err != nil {
		t.Fatalf("NewTakeoverControllerFromSession: %v", err)
	}
	if _, err := ctrl.SendInput(acctCtx, "owner@acme.test", 0, ports.InputRequest{
		Kind: ports.InputKindClick, X: 60, Y: 100, Button: "left",
	}); !errors.Is(err, live.ErrNoTakeover) {
		t.Fatalf("expected ErrNoTakeover before Takeover, got %v", err)
	}

	lease, err := ctrl.Takeover(acctCtx, "owner@acme.test")
	if err != nil {
		t.Fatalf("Takeover: %v", err)
	}
	if _, err := ctrl.SendInput(acctCtx, "owner@acme.test", lease.Fence, ports.InputRequest{
		Kind: ports.InputKindClick, X: 60, Y: 100, Button: "left",
	}); err != nil {
		t.Fatalf("SendInput click: %v", err)
	}
	if _, err := ctrl.SendInput(acctCtx, "owner@acme.test", lease.Fence, ports.InputRequest{
		Kind: ports.InputKindType, Text: "hugo-live-takeover",
	}); err != nil {
		t.Fatalf("SendInput type: %v", err)
	}

	val, err := session.RunAction(acctCtx, sess, chromedp.Value("#entry"))
	if err != nil {
		t.Fatalf("read input value: %v", err)
	}
	if val != "hugo-live-takeover" {
		t.Fatalf("expected input #entry value %q after takeover click+type, got %q", "hugo-live-takeover", val)
	}

	if err := ctrl.HandBack(acctCtx, "owner@acme.test", lease.Fence); err != nil {
		t.Fatalf("HandBack: %v", err)
	}
}

func findChromeBinary() string {
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// --- Test doubles & helpers ---

type recordedInputEvent struct {
	Method string
	Params string
}

type mockLiveCDPServer struct {
	t      *testing.T
	server *httptest.Server
	wsURL  string

	startScreencastCalls atomic.Int64
	stopScreencastCalls  atomic.Int64
	ackCalls             atomic.Int64

	mu             sync.Mutex
	nextID         int64
	frameSeq       int64
	tabs           map[string]*mockCDPTab
	sessions       map[string]string
	screencasting  map[string]bool
	receivedInputs []recordedInputEvent
}

type mockCDPTab struct {
	id        string
	sessionID string
	mainFrame string
	url       string
}

type mockWSConn struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (c *mockWSConn) sendJSON(ctx context.Context, msg any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn.Write(ctx, websocket.MessageText, b)
}

func newMockLiveCDPServer(t *testing.T) *mockLiveCDPServer {
	t.Helper()
	m := &mockLiveCDPServer{
		t:             t,
		tabs:          make(map[string]*mockCDPTab),
		sessions:      make(map[string]string),
		screencasting: make(map[string]bool),
	}
	m.tabs["target-initial"] = &mockCDPTab{
		id:        "target-initial",
		mainFrame: "frame-initial",
		url:       "about:blank",
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/devtools/browser/live-test", m.handleWS)
	m.server = httptest.NewServer(mux)
	t.Cleanup(m.server.Close)
	m.wsURL = "ws" + strings.TrimPrefix(m.server.URL, "http") + "/devtools/browser/live-test"
	return m
}

func (m *mockLiveCDPServer) Ensure(_ context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
	return &ports.BrowserSessionInfo{
		BotID:       req.BotID,
		ProfileDir:  "/home/hugo/.hugo/profiles/" + req.BotID,
		CDPEndpoint: m.wsURL,
		PID:         4242,
		Alive:       true,
		StartedAt:   time.Now().UTC(),
	}, nil
}

func (m *mockLiveCDPServer) Restart(_ context.Context, req ports.BrowserRestartRequest) (*ports.BrowserRestartResult, error) {
	return &ports.BrowserRestartResult{
		Session: ports.BrowserSessionInfo{
			BotID:       req.BotID,
			CDPEndpoint: m.wsURL,
			PID:         4242,
			Alive:       true,
			StartedAt:   time.Now().UTC(),
		},
		Restarted: true,
	}, nil
}

func (m *mockLiveCDPServer) Status(_ context.Context, req ports.BrowserStatusRequest) (*ports.BrowserSessionInfo, error) {
	return &ports.BrowserSessionInfo{
		BotID:       req.BotID,
		CDPEndpoint: m.wsURL,
		PID:         4242,
		Alive:       true,
		StartedAt:   time.Now().UTC(),
	}, nil
}

func (m *mockLiveCDPServer) inputEvents() []recordedInputEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]recordedInputEvent(nil), m.receivedInputs...)
}

func (m *mockLiveCDPServer) handleWS(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()

	conn := &mockWSConn{conn: ws}
	ctx := r.Context()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var req struct {
			ID        int64           `json:"id"`
			SessionID string          `json:"sessionId"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			continue
		}
		m.dispatch(ctx, conn, req.ID, req.SessionID, req.Method, req.Params)
	}
}

func (m *mockLiveCDPServer) dispatch(ctx context.Context, conn *mockWSConn, id int64, sessionID, method string, params json.RawMessage) {
	reply := func(result any) {
		if result == nil {
			result = map[string]any{}
		}
		msg := map[string]any{"id": id, "result": result}
		if sessionID != "" {
			msg["sessionId"] = sessionID
		}
		_ = conn.sendJSON(ctx, msg)
	}

	switch method {
	case "Target.getTargets":
		m.mu.Lock()
		infos := make([]map[string]any, 0, len(m.tabs))
		for _, tab := range m.tabs {
			infos = append(infos, map[string]any{
				"targetId": tab.id,
				"type":     "page",
				"title":    "",
				"url":      tab.url,
				"attached": tab.sessionID != "",
			})
		}
		m.mu.Unlock()
		reply(map[string]any{"targetInfos": infos})

	case "Target.createTarget":
		var p struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(params, &p)
		if p.URL == "" {
			p.URL = "about:blank"
		}
		m.mu.Lock()
		m.nextID++
		tid := fmt.Sprintf("target-%d", m.nextID)
		fid := fmt.Sprintf("frame-%d", m.nextID)
		m.tabs[tid] = &mockCDPTab{id: tid, mainFrame: fid, url: p.URL}
		m.mu.Unlock()
		_ = conn.sendJSON(ctx, map[string]any{
			"method": "Target.targetCreated",
			"params": map[string]any{
				"targetInfo": map[string]any{
					"targetId": tid, "type": "page", "title": "", "url": p.URL, "attached": false,
				},
			},
		})
		reply(map[string]any{"targetId": tid})

	case "Target.attachToTarget":
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		m.mu.Lock()
		tab := m.tabs[p.TargetID]
		if tab == nil {
			m.mu.Unlock()
			reply(map[string]any{})
			return
		}
		m.nextID++
		sid := fmt.Sprintf("sid-%d", m.nextID)
		tab.sessionID = sid
		m.sessions[sid] = tab.id
		m.mu.Unlock()
		_ = conn.sendJSON(ctx, map[string]any{
			"method": "Target.attachedToTarget",
			"params": map[string]any{
				"sessionId": sid,
				"targetInfo": map[string]any{
					"targetId": tab.id, "type": "page", "title": "", "url": tab.url, "attached": true,
				},
				"waitingForDebugger": false,
			},
		})
		reply(map[string]any{"sessionId": sid})

	case "Page.getFrameTree":
		m.mu.Lock()
		tab := m.tabs[m.sessions[sessionID]]
		m.mu.Unlock()
		fid, u := "frame-1", "about:blank"
		if tab != nil {
			fid, u = tab.mainFrame, tab.url
		}
		reply(map[string]any{
			"frameTree": map[string]any{
				"frame": map[string]any{
					"id": fid, "loaderId": "loader-1", "url": u, "securityOrigin": u, "mimeType": "text/html",
				},
			},
		})

	case "Page.startScreencast":
		m.startScreencastCalls.Add(1)
		m.mu.Lock()
		m.screencasting[sessionID] = true
		m.frameSeq++
		fseq := m.frameSeq
		m.mu.Unlock()
		reply(map[string]any{})
		// Emit initial screencast paint frame.
		m.sendScreencastFrame(ctx, conn, sessionID, fseq, []byte("initial-jpeg-frame"))

	case "Page.screencastFrameAck":
		m.ackCalls.Add(1)
		reply(map[string]any{})

	case "Page.stopScreencast":
		m.stopScreencastCalls.Add(1)
		m.mu.Lock()
		delete(m.screencasting, sessionID)
		m.mu.Unlock()
		reply(map[string]any{})

	case "Page.navigate":
		var p struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(params, &p)
		m.mu.Lock()
		tab := m.tabs[m.sessions[sessionID]]
		fid := "frame-1"
		if tab != nil {
			tab.url = p.URL
			fid = tab.mainFrame
		}
		active := m.screencasting[sessionID]
		var fseq int64
		if active {
			m.frameSeq++
			fseq = m.frameSeq
		}
		m.mu.Unlock()

		_ = conn.sendJSON(ctx, map[string]any{
			"sessionId": sessionID,
			"method":    "Page.frameNavigated",
			"params": map[string]any{
				"frame": map[string]any{
					"id": fid, "loaderId": "loader-nav", "url": p.URL, "securityOrigin": p.URL, "mimeType": "text/html",
				},
			},
		})
		_ = conn.sendJSON(ctx, map[string]any{
			"sessionId": sessionID,
			"method":    "Page.lifecycleEvent",
			"params": map[string]any{
				"frameId":   fid,
				"loaderId":  "loader-nav",
				"name":      "init",
				"timestamp": 1.0,
			},
		})
		reply(map[string]any{"frameId": fid, "loaderId": "loader-nav"})
		_ = conn.sendJSON(ctx, map[string]any{
			"sessionId": sessionID,
			"method":    "Page.loadEventFired",
			"params":    map[string]any{"timestamp": 2.0},
		})
		_ = conn.sendJSON(ctx, map[string]any{
			"sessionId": sessionID,
			"method":    "Page.frameStoppedLoading",
			"params":    map[string]any{"frameId": fid},
		})
		if active {
			m.sendScreencastFrame(ctx, conn, sessionID, fseq, []byte("nav-jpeg:"+p.URL))
		}

	case "Runtime.evaluate":
		reply(map[string]any{
			"result": map[string]any{
				"type":      "object",
				"className": "Window",
				"value":     "",
			},
		})

	case "Input.dispatchMouseEvent", "Input.dispatchKeyEvent", "Input.insertText":
		m.mu.Lock()
		m.receivedInputs = append(m.receivedInputs, recordedInputEvent{
			Method: method,
			Params: string(params),
		})
		m.mu.Unlock()
		reply(map[string]any{})

	default:
		reply(map[string]any{})
	}
}

func (m *mockLiveCDPServer) sendScreencastFrame(ctx context.Context, conn *mockWSConn, sessionID string, frameSessionID int64, payload []byte) {
	_ = conn.sendJSON(ctx, map[string]any{
		"sessionId": sessionID,
		"method":    "Page.screencastFrame",
		"params": map[string]any{
			"data": base64.StdEncoding.EncodeToString(payload),
			"metadata": map[string]any{
				"deviceWidth":     1280,
				"deviceHeight":    720,
				"pageScaleFactor": 1,
			},
			"sessionId": frameSessionID,
		},
	})
}

type scriptedScreencastSource struct {
	mu     sync.Mutex
	ch     chan live.RawFrame
	acked  map[int64]bool
	ackCh  chan int64
	closed bool
}

func newScriptedScreencastSource() *scriptedScreencastSource {
	return &scriptedScreencastSource{
		ch:    make(chan live.RawFrame, 64),
		acked: make(map[int64]bool),
		ackCh: make(chan int64, 128),
	}
}

func (s *scriptedScreencastSource) Start(_ context.Context, _ live.ScreencastParams) (<-chan live.RawFrame, error) {
	return s.ch, nil
}

func (s *scriptedScreencastSource) Ack(_ context.Context, id int64) error {
	s.mu.Lock()
	s.acked[id] = true
	s.mu.Unlock()
	select {
	case s.ackCh <- id:
	default:
	}
	return nil
}

func (s *scriptedScreencastSource) Stop(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.ch)
	}
	return nil
}

func (s *scriptedScreencastSource) push(rf live.RawFrame) {
	s.ch <- rf
}

func (s *scriptedScreencastSource) waitAck(t *testing.T, id int64) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		ok := s.acked[id]
		s.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-s.ackCh:
		case <-deadline.C:
			t.Fatalf("timed out waiting for CDP ack of frame %d", id)
		}
	}
}

func (s *scriptedScreencastSource) ackCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.acked)
}

type mockBoxScreen struct {
	mu              sync.Mutex
	ch              chan ports.ScreenFrame
	fence           uint64
	failNextAcquire bool
	releaseCalls    atomic.Int64
}

func newMockBoxScreen() *mockBoxScreen {
	return &mockBoxScreen{ch: make(chan ports.ScreenFrame, 16)}
}

func (m *mockBoxScreen) Open(_ context.Context, req ports.ScreenOpenRequest) (*ports.ScreenSession, error) {
	return &ports.ScreenSession{SessionID: "box-sess-1", BotID: req.BotID}, nil
}

func (m *mockBoxScreen) Frames(ctx context.Context, _ string, out chan<- ports.ScreenFrame) error {
	defer close(out)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case f, ok := <-m.ch:
			if !ok {
				return nil
			}
			select {
			case out <- f:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

func (m *mockBoxScreen) AcquireLease(_ context.Context, req ports.ScreenLeaseRequest) (*ports.ScreenLease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failNextAcquire {
		return nil, ports.ErrBackendUnavailable
	}
	m.fence++
	return &ports.ScreenLease{
		BotID:     req.BotID,
		Holder:    req.Holder,
		Kind:      req.Kind,
		Fence:     m.fence,
		ExpiresAt: time.Now().UTC().Add(2 * time.Minute),
	}, nil
}

func (m *mockBoxScreen) ReleaseLease(_ context.Context, _ ports.ScreenReleaseLeaseRequest) error {
	m.releaseCalls.Add(1)
	return nil
}

func (m *mockBoxScreen) Revoke(_ context.Context, _ ports.ScreenRevokeRequest) error { return nil }

func (m *mockBoxScreen) emit(f ports.ScreenFrame) { m.ch <- f }

type mockBoxPort struct {
	count atomic.Int64
}

func (m *mockBoxPort) Exec(_ context.Context, _ ports.ExecRequest, out chan<- ports.ExecChunk) (*ports.ExecResult, error) {
	if out != nil {
		close(out)
	}
	return &ports.ExecResult{}, nil
}
func (m *mockBoxPort) Files() ports.BoxFiles     { return nil }
func (m *mockBoxPort) Browser() ports.BoxBrowser { return nil }
func (m *mockBoxPort) Screen() ports.BoxScreen   { return nil }
func (m *mockBoxPort) Input(_ context.Context, req ports.InputRequest) (*ports.InputResult, error) {
	m.count.Add(1)
	return &ports.InputResult{Accepted: true, Fence: req.Fence}, nil
}
func (m *mockBoxPort) Health(context.Context) (*ports.BoxHealth, error) {
	return &ports.BoxHealth{}, nil
}

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func parseLogEvents(t *testing.T, raw, msgFilter, outcomeFilter string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		if msgFilter != "" && rec["msg"] != msgFilter {
			continue
		}
		if outcomeFilter != "" && rec["outcome"] != outcomeFilter {
			continue
		}
		out = append(out, rec)
	}
	return out
}

func waitCondition(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "..", "..", ".."))
}

// writeOTLPFixtureFiles serializes collected OTel SDK metrics and spans into
// OTLP JSONL matching the OpenTelemetry collector file exporter format consumed
// by scripts/stack/otel_assert.py.
func writeOTLPFixtureFiles(t *testing.T, dir string, rm metricdata.ResourceMetrics, spans []sdktrace.ReadOnlySpan) {
	t.Helper()

	resAttrs := make([]map[string]any, 0, rm.Resource.Len())
	for _, kv := range rm.Resource.Attributes() {
		resAttrs = append(resAttrs, map[string]any{
			"key":   string(kv.Key),
			"value": map[string]any{"stringValue": kv.Value.AsString()},
		})
	}

	var scopeMetrics []map[string]any
	for _, sm := range rm.ScopeMetrics {
		var metrics []map[string]any
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			dps := make([]map[string]any, 0, len(sum.DataPoints))
			for _, dp := range sum.DataPoints {
				dps = append(dps, map[string]any{
					"asInt": fmt.Sprintf("%d", dp.Value),
				})
			}
			metrics = append(metrics, map[string]any{
				"name": m.Name,
				"unit": m.Unit,
				"sum": map[string]any{
					"isMonotonic": sum.IsMonotonic,
					"dataPoints":  dps,
				},
			})
		}
		scopeMetrics = append(scopeMetrics, map[string]any{
			"scope":   map[string]any{"name": sm.Scope.Name},
			"metrics": metrics,
		})
	}

	metricsPayload, err := json.Marshal(map[string]any{
		"resourceMetrics": []map[string]any{
			{
				"resource":     map[string]any{"attributes": resAttrs},
				"scopeMetrics": scopeMetrics,
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal metrics jsonl: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "metrics.jsonl"), append(metricsPayload, '\n'), 0o600); err != nil {
		t.Fatalf("write metrics.jsonl: %v", err)
	}

	var otlpSpans []map[string]any
	for _, sp := range spans {
		otlpSpans = append(otlpSpans, map[string]any{
			"traceId": sp.SpanContext().TraceID().String(),
			"spanId":  sp.SpanContext().SpanID().String(),
			"name":    sp.Name(),
		})
	}
	tracesPayload, err := json.Marshal(map[string]any{
		"resourceSpans": []map[string]any{
			{
				"resource": map[string]any{"attributes": resAttrs},
				"scopeSpans": []map[string]any{
					{
						"scope": map[string]any{"name": "hugo.browser.live"},
						"spans": otlpSpans,
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal traces jsonl: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "traces.jsonl"), append(tracesPayload, '\n'), 0o600); err != nil {
		t.Fatalf("write traces.jsonl: %v", err)
	}

	logsPayload, err := json.Marshal(map[string]any{
		"resourceLogs": []map[string]any{
			{
				"resource": map[string]any{"attributes": resAttrs},
				"scopeLogs": []map[string]any{
					{
						"scope": map[string]any{"name": "hugo.browser.live"},
						"logRecords": []map[string]any{
							{"body": map[string]any{"stringValue": live.LogEvent}},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal logs jsonl: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logs.jsonl"), append(logsPayload, '\n'), 0o600); err != nil {
		t.Fatalf("write logs.jsonl: %v", err)
	}
}
