// Acceptance tests for BOX-SCREEN (AC-1, AC-2, AC-3).
package screen_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hugo-ai/hugo/internal/box/screen"
	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// fakeClock provides deterministic time progression for lease expiration tests.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	return time.After(d)
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// lockedBuffer is a thread-safe bytes.Buffer for capturing structured logs under -race.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// fakeBackend is a deterministic in-memory screen.Backend for hermetic tests.
type fakeBackend struct {
	mu           sync.Mutex
	nextDisplay  int
	displays     map[string]screen.DisplayHandle
	startCount   map[string]int
	inputs       []ports.InputRequest
	vncAddrByBot map[string]string
	frameSeq     atomic.Uint64
	pngBytes     []byte
	closed       bool
}

func newFakeBackend(t *testing.T) *fakeBackend {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 12, G: 180, B: 240, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode fake png: %v", err)
	}
	return &fakeBackend{
		nextDisplay:  20,
		displays:     make(map[string]screen.DisplayHandle),
		startCount:   make(map[string]int),
		vncAddrByBot: make(map[string]string),
		pngBytes:     buf.Bytes(),
	}
}

func (f *fakeBackend) SetVNCAddr(botID, addr string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vncAddrByBot[botID] = addr
	if h, ok := f.displays[botID]; ok {
		h.VNCAddr = addr
		f.displays[botID] = h
	}
}

func (f *fakeBackend) EnsureDisplay(_ context.Context, botID string, width, height int, _ bool) (screen.DisplayHandle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if h, ok := f.displays[botID]; ok {
		return h, nil
	}
	disp := fmt.Sprintf(":%d", f.nextDisplay)
	f.nextDisplay++
	h := screen.DisplayHandle{
		BotID:   botID,
		Display: disp,
		Width:   width,
		Height:  height,
		VNCAddr: f.vncAddrByBot[botID],
	}
	f.displays[botID] = h
	f.startCount[botID]++
	return h, nil
}

func (f *fakeBackend) StopDisplay(botID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.displays, botID)
	return nil
}

func (f *fakeBackend) CaptureFrame(_ context.Context, h screen.DisplayHandle, _ ports.ScreenMode) ([]byte, string, int, int, error) {
	f.frameSeq.Add(1)
	cp := append([]byte(nil), f.pngBytes...)
	return cp, "png", h.Width, h.Height, nil
}

func (f *fakeBackend) DispatchInput(_ context.Context, _ screen.DisplayHandle, req ports.InputRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inputs = append(f.inputs, req)
	return nil
}

func (f *fakeBackend) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	f.displays = make(map[string]screen.DisplayHandle)
	return nil
}

func (f *fakeBackend) Inputs() []ports.InputRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ports.InputRequest, len(f.inputs))
	copy(out, f.inputs)
	return out
}

func (f *fakeBackend) StartCount(botID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.startCount[botID]
}

// startBoxHarness starts a real boxproto WebSocket+yamux+JSON-RPC 2.0 server with
// screen.Service registered and returns a connected ports.Box client.
func startBoxHarness(t *testing.T, svc *screen.Service) (ports.Box, func()) {
	t.Helper()
	const boxToken = "box_tok_screen_test_991122"

	srv, err := boxproto.NewServer(boxproto.ServerConfig{
		Token: boxToken,
	})
	if err != nil {
		t.Fatalf("boxproto.NewServer: %v", err)
	}
	svc.Register(srv)

	httpSrv := httptest.NewServer(srv.Handler())
	wsURL := "ws" + strings.TrimPrefix(httpSrv.URL, "http") + "/box"

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-screen-test",
		Endpoint:   ports.Endpoint{URL: wsURL},
		Token:      boxToken,
		PinStore:   boxproto.NewMemoryPinStore(),
	})
	if err != nil {
		httpSrv.Close()
		_ = srv.Close()
		t.Fatalf("boxproto.Dial: %v", err)
	}

	cleanup := func() {
		_ = client.Close()
		_ = srv.Close()
		httpSrv.Close()
	}
	return client, cleanup
}

// fakeRFBServer speaks RFC 6143 RFB 3.8 over loopback TCP so tests can exercise
// CaptureRFBFrame and the /screen/{id}/vnc gateway proxy deterministically.
type fakeRFBServer struct {
	ln          net.Listener
	width       int
	height      int
	fill        color.RGBA
	inputCount  atomic.Int64
	updateCount atomic.Int64
	wg          sync.WaitGroup
	stopOnce    sync.Once
}

func startFakeRFBServer(t *testing.T, width, height int, fill color.RGBA) *fakeRFBServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake rfb: %v", err)
	}
	s := &fakeRFBServer{
		ln:     ln,
		width:  width,
		height: height,
		fill:   fill,
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s
}

func (s *fakeRFBServer) Addr() string { return s.ln.Addr().String() }

func (s *fakeRFBServer) Close() {
	s.stopOnce.Do(func() {
		_ = s.ln.Close()
	})
	s.wg.Wait()
}

func (s *fakeRFBServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer c.Close()
			s.serveConn(c)
		}(conn)
	}
}

func (s *fakeRFBServer) serveConn(c net.Conn) {
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	// 1. Version
	if _, err := c.Write([]byte("RFB 003.008\n")); err != nil {
		return
	}
	var cliVer [12]byte
	if _, err := io.ReadFull(c, cliVer[:]); err != nil {
		return
	}
	// 2. Security: 1 type (None=1)
	if _, err := c.Write([]byte{1, 1}); err != nil {
		return
	}
	var secSel [1]byte
	if _, err := io.ReadFull(c, secSel[:]); err != nil || secSel[0] != 1 {
		return
	}
	// SecurityResult = OK (0)
	if _, err := c.Write([]byte{0, 0, 0, 0}); err != nil {
		return
	}
	// 3. ClientInit
	var clientInit [1]byte
	if _, err := io.ReadFull(c, clientInit[:]); err != nil {
		return
	}
	// 4. ServerInit
	name := []byte("hugo-fake-rfb")
	initBuf := make([]byte, 24+len(name))
	binary.BigEndian.PutUint16(initBuf[0:2], uint16(s.width))
	binary.BigEndian.PutUint16(initBuf[2:4], uint16(s.height))
	initBuf[4] = 32
	initBuf[5] = 24
	initBuf[7] = 1
	binary.BigEndian.PutUint16(initBuf[8:10], 255)
	binary.BigEndian.PutUint16(initBuf[10:12], 255)
	binary.BigEndian.PutUint16(initBuf[12:14], 255)
	initBuf[14] = 0
	initBuf[15] = 8
	initBuf[16] = 16
	binary.BigEndian.PutUint32(initBuf[20:24], uint32(len(name)))
	copy(initBuf[24:], name)
	if _, err := c.Write(initBuf); err != nil {
		return
	}

	for {
		var msgType [1]byte
		if _, err := io.ReadFull(c, msgType[:]); err != nil {
			return
		}
		switch msgType[0] {
		case 0: // SetPixelFormat (19 remaining bytes)
			var rest [19]byte
			if _, err := io.ReadFull(c, rest[:]); err != nil {
				return
			}
		case 2: // SetEncodings
			var hdr [3]byte
			if _, err := io.ReadFull(c, hdr[:]); err != nil {
				return
			}
			cnt := int(binary.BigEndian.Uint16(hdr[1:3]))
			if _, err := io.CopyN(io.Discard, c, int64(cnt*4)); err != nil {
				return
			}
		case 3: // FramebufferUpdateRequest (9 remaining bytes)
			var rest [9]byte
			if _, err := io.ReadFull(c, rest[:]); err != nil {
				return
			}
			s.updateCount.Add(1)
			// Reply with 1 Raw rectangle covering the whole framebuffer.
			payloadLen := s.width * s.height * 4
			resp := make([]byte, 4+12+payloadLen)
			resp[0] = 0 // FramebufferUpdate
			binary.BigEndian.PutUint16(resp[2:4], 1)
			binary.BigEndian.PutUint16(resp[4:6], 0)
			binary.BigEndian.PutUint16(resp[6:8], 0)
			binary.BigEndian.PutUint16(resp[8:10], uint16(s.width))
			binary.BigEndian.PutUint16(resp[10:12], uint16(s.height))
			binary.BigEndian.PutUint32(resp[12:16], 0) // Raw encoding
			for off := 16; off < len(resp); off += 4 {
				resp[off] = s.fill.R
				resp[off+1] = s.fill.G
				resp[off+2] = s.fill.B
				resp[off+3] = 0
			}
			if _, err := c.Write(resp); err != nil {
				return
			}
		case 4: // KeyEvent (7 remaining bytes)
			var rest [7]byte
			if _, err := io.ReadFull(c, rest[:]); err != nil {
				return
			}
			s.inputCount.Add(1)
		case 5: // PointerEvent (5 remaining bytes)
			var rest [5]byte
			if _, err := io.ReadFull(c, rest[:]); err != nil {
				return
			}
			s.inputCount.Add(1)
		case 6: // ClientCutText
			var hdr [7]byte
			if _, err := io.ReadFull(c, hdr[:]); err != nil {
				return
			}
			cutLen := int64(binary.BigEndian.Uint32(hdr[3:7]))
			if _, err := io.CopyN(io.Discard, c, cutLen); err != nil {
				return
			}
			s.inputCount.Add(1)
		default:
			return
		}
	}
}

// TestAC1_ViewCapabilityStreamsFramesAndRejectsInput verifies AC-1:
// Given a view capability, when a client connects, then frames arrive and input events are rejected.
func TestAC1_ViewCapabilityStreamsFramesAndRejectsInput(t *testing.T) {
	rfbSrv := startFakeRFBServer(t, 4, 4, color.RGBA{R: 50, G: 100, B: 150, A: 255})
	defer rfbSrv.Close()

	fb := newFakeBackend(t)
	fb.SetVNCAddr("bot-atlas", rfbSrv.Addr())

	svc, err := screen.NewService(screen.Config{
		Backend:    fb,
		DefaultFPS: 25,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	box, cleanup := startBoxHarness(t, svc)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Open a view-only capability session over boxproto RPC.
	sess, err := box.Screen().Open(ctx, ports.ScreenOpenRequest{
		BotID:      "bot-atlas",
		Mode:       ports.ScreenModeDesktop,
		Capability: ports.ScreenCapabilityView,
		MaxFPS:     25,
	})
	if err != nil {
		t.Fatalf("Screen.Open(view): %v", err)
	}
	if sess.Capability != ports.ScreenCapabilityView {
		t.Fatalf("Capability = %q, want %q", sess.Capability, ports.ScreenCapabilityView)
	}
	if sess.Token == "" || sess.StreamURL == "" {
		t.Fatalf("expected non-empty capability token and StreamURL, got token=%q url=%q", sess.Token, sess.StreamURL)
	}

	// Acquire a real active lease so we prove view capability STILL rejects input even with a valid fence.
	lease, err := box.Screen().AcquireLease(ctx, ports.ScreenLeaseRequest{
		BotID:  "bot-atlas",
		Holder: "owner@acme.test",
		Kind:   "takeover",
	})
	if err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}

	// 2. Connect to RPC Screen.Frames and assert frames arrive with valid PNG bytes and monotonic Seq.
	frameCtx, frameCancel := context.WithCancel(ctx)
	defer frameCancel()
	out := make(chan ports.ScreenFrame, 8)
	frameDone := make(chan error, 1)
	go func() {
		frameDone <- box.Screen().Frames(frameCtx, sess.SessionID, out)
	}()

	var received []ports.ScreenFrame
	for f := range out {
		received = append(received, f)
		if len(received) >= 2 {
			frameCancel()
		}
	}
	<-frameDone
	if len(received) < 2 {
		t.Fatalf("received %d frames over RPC, want >= 2", len(received))
	}
	if received[0].Seq == 0 || received[1].Seq <= received[0].Seq {
		t.Fatalf("non-monotonic frame seq: %d -> %d", received[0].Seq, received[1].Seq)
	}
	if _, err := png.Decode(bytes.NewReader(received[0].Data)); err != nil {
		t.Fatalf("RPC frame 0 is not valid PNG: %v", err)
	}

	// 3. Reject input over boxproto RPC when using the view session ID (even with valid fence).
	if _, err := box.Input(ctx, ports.InputRequest{
		BotID:     "bot-atlas",
		SessionID: sess.SessionID,
		Fence:     lease.Fence,
		Kind:      ports.InputKindClick,
		X:         100,
		Y:         120,
		Button:    "left",
	}); !errors.Is(err, ports.ErrBoxForbidden) {
		t.Fatalf("box.Input with view SessionID error = %v, want %v", err, ports.ErrBoxForbidden)
	}

	// 4. Connect to the token-protected WebSocket gateway with the view token:
	//    frames must arrive and input events sent on the socket must be rejected.
	headers := http.Header{"Authorization": []string{"Bearer " + sess.Token}}
	ws, resp, err := websocket.Dial(ctx, sess.StreamURL, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatalf("gateway websocket.Dial: %v (resp=%v)", err, resp)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")

	// Read first frame from gateway WebSocket.
	_, rawFrameMsg, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("gateway ws.Read frame: %v", err)
	}
	var gm screen.GatewayMessage
	if err := json.Unmarshal(rawFrameMsg, &gm); err != nil {
		t.Fatalf("unmarshal gateway frame msg: %v", err)
	}
	if gm.Type != "frame" || gm.Frame == nil || len(gm.Frame.Data) == 0 {
		t.Fatalf("unexpected first gateway message: %+v", gm)
	}

	// Send an input event over the view WebSocket -> must get "forbidden" error message.
	inPayload, _ := json.Marshal(ports.InputRequest{
		BotID:  "bot-atlas",
		Fence:  lease.Fence,
		Kind:   ports.InputKindClick,
		X:      50,
		Y:      60,
		Button: "left",
	})
	if err := ws.Write(ctx, websocket.MessageText, inPayload); err != nil {
		t.Fatalf("gateway ws.Write input: %v", err)
	}

	gotForbidden := false
	readDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(readDeadline) {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("gateway ws.Read waiting for forbidden error: %v", err)
		}
		var msg screen.GatewayMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal gateway msg: %v", err)
		}
		if msg.Type == "error" && msg.Code == httpx.CodeForbidden {
			gotForbidden = true
			break
		}
	}
	if !gotForbidden {
		t.Fatal("did not receive forbidden error on view WebSocket input attempt")
	}

	// 5. Reject input via HTTP POST /screen/{session_id}/input with view token (403).
	httpBase := "http://" + svc.GatewayAddr()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, httpBase+"/screen/"+sess.SessionID+"/input", bytes.NewReader(inPayload))
	req.Header.Set("Authorization", "Bearer "+sess.Token)
	httpResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST gateway input: %v", err)
	}
	_ = httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST /input with view token status = %d, want 403", httpResp.StatusCode)
	}

	// 6. Reject missing/wrong token on gateway with 401.
	badReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, httpBase+"/screen/"+sess.SessionID+"/input", bytes.NewReader(inPayload))
	badReq.Header.Set("Authorization", "Bearer wrong_token_value")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("POST gateway input (bad token): %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST /input with wrong token status = %d, want 401", badResp.StatusCode)
	}

	// 7. Raw VNC proxy (/screen/{session_id}/vnc) with view token streams RFB ServerInit
	//    and blocks RFB KeyEvent/PointerEvent from ever reaching the loopback RFB server.
	vncWS, _, err := websocket.Dial(ctx, sess.StreamURL+"/vnc", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatalf("dial /vnc with view token: %v", err)
	}
	vncNet := websocket.NetConn(ctx, vncWS, websocket.MessageBinary)
	var srvBanner [12]byte
	if _, err := io.ReadFull(vncNet, srvBanner[:]); err != nil {
		t.Fatalf("read rfb banner through view proxy: %v", err)
	}
	if string(srvBanner[:]) != "RFB 003.008\n" {
		t.Fatalf("rfb banner = %q, want RFB 003.008\\n", string(srvBanner[:]))
	}
	_, _ = vncNet.Write([]byte("RFB 003.008\n"))
	var secOffer [2]byte
	_, _ = io.ReadFull(vncNet, secOffer[:])
	_, _ = vncNet.Write([]byte{1}) // SecurityType None
	var secRes [4]byte
	_, _ = io.ReadFull(vncNet, secRes[:])
	_, _ = vncNet.Write([]byte{1}) // ClientInit shared=1
	var srvInit [24]byte
	if _, err := io.ReadFull(vncNet, srvInit[:]); err != nil {
		t.Fatalf("read rfb ServerInit through view proxy: %v", err)
	}
	nameLen := binary.BigEndian.Uint32(srvInit[20:24])
	_, _ = io.CopyN(io.Discard, vncNet, int64(nameLen))

	// Request a framebuffer update (allowed on view) and verify it arrives.
	var fbuReq [10]byte
	fbuReq[0] = 3
	binary.BigEndian.PutUint16(fbuReq[6:8], 4)
	binary.BigEndian.PutUint16(fbuReq[8:10], 4)
	if _, err := vncNet.Write(fbuReq[:]); err != nil {
		t.Fatalf("write rfb FBU request on view proxy: %v", err)
	}
	var fbuHdr [4 + 12 + 4*4*4]byte
	if _, err := io.ReadFull(vncNet, fbuHdr[:]); err != nil {
		t.Fatalf("read rfb FBU response on view proxy: %v", err)
	}
	if fbuHdr[0] != 0 {
		t.Fatalf("rfb message type = %d, want 0 (FramebufferUpdate)", fbuHdr[0])
	}

	// Attempt to send an RFB KeyEvent (type 4) on view proxy -> proxy must close and NOT forward to RFB server.
	keyEv := [8]byte{4, 1, 0, 0, 0, 0, 0, 'a'}
	_, _ = vncNet.Write(keyEv[:])
	var drain [1]byte
	_, readAfterErr := vncNet.Read(drain[:])
	_ = vncNet.Close()
	if readAfterErr == nil {
		t.Fatal("expected view VNC proxy to terminate connection after RFB KeyEvent")
	}
	if rfbSrv.inputCount.Load() != 0 {
		t.Fatalf("RFB server received %d input events from view session, want 0", rfbSrv.inputCount.Load())
	}

	// Confirm zero xdotool inputs were dispatched across all view attempts.
	if got := len(fb.Inputs()); got != 0 {
		t.Fatalf("backend received %d inputs from view session, want 0", got)
	}
}

// TestAC2_StaleControlLeaseRejectedWithLeaseLost verifies AC-2:
// Given a stale control lease, when input is sent, then it is rejected with `lease_lost`.
func TestAC2_StaleControlLeaseRejectedWithLeaseLost(t *testing.T) {
	clk := newFakeClock()
	rfbSrv := startFakeRFBServer(t, 4, 4, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	defer rfbSrv.Close()

	fb := newFakeBackend(t)
	fb.SetVNCAddr("bot-atlas", rfbSrv.Addr())

	svc, err := screen.NewService(screen.Config{
		Backend:         fb,
		Clock:           clk,
		DefaultLeaseTTL: 60 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	box, cleanup := startBoxHarness(t, svc)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	assertLeaseLost := func(t *testing.T, label string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected lease_lost error, got nil", label)
		}
		if !errors.Is(err, ports.ErrBoxLeaseLost) {
			t.Fatalf("%s: error = %v, want errors.Is(_, ports.ErrBoxLeaseLost)", label, err)
		}
		if !strings.Contains(err.Error(), httpx.CodeLeaseLost) {
			t.Fatalf("%s: error text %q does not contain %q", label, err.Error(), httpx.CodeLeaseLost)
		}
		if prob := httpx.MapError(err); prob.Code != httpx.CodeLeaseLost {
			t.Fatalf("%s: httpx.MapError().Code = %q, want %q", label, prob.Code, httpx.CodeLeaseLost)
		}
	}

	ctrlSess, err := box.Screen().Open(ctx, ports.ScreenOpenRequest{
		BotID:      "bot-atlas",
		Mode:       ports.ScreenModeDesktop,
		Capability: ports.ScreenCapabilityControl,
	})
	if err != nil {
		t.Fatalf("Screen.Open(control): %v", err)
	}

	// 1. No lease acquired yet -> lease_lost.
	_, err = box.Input(ctx, ports.InputRequest{
		BotID:     "bot-atlas",
		SessionID: ctrlSess.SessionID,
		Fence:     1,
		Kind:      ports.InputKindClick,
		X:         10,
		Y:         20,
	})
	assertLeaseLost(t, "no lease yet", err)

	// 2. Acquire initial bot lease (fence 1) -> input accepted.
	botLease, err := box.Screen().AcquireLease(ctx, ports.ScreenLeaseRequest{
		BotID:      "bot-atlas",
		Holder:     "bot-atlas",
		Kind:       "bot",
		TTLSeconds: 60,
	})
	if err != nil {
		t.Fatalf("AcquireLease(bot): %v", err)
	}
	res, err := box.Input(ctx, ports.InputRequest{
		BotID:     "bot-atlas",
		SessionID: ctrlSess.SessionID,
		Fence:     botLease.Fence,
		Kind:      ports.InputKindClick,
		X:         10,
		Y:         20,
	})
	if err != nil || !res.Accepted || res.Fence != botLease.Fence {
		t.Fatalf("valid fence 1 input = (%+v, %v), want accepted", res, err)
	}

	// 3. Zero fence -> lease_lost.
	_, err = box.Input(ctx, ports.InputRequest{
		BotID:     "bot-atlas",
		SessionID: ctrlSess.SessionID,
		Fence:     0,
		Kind:      ports.InputKindClick,
		X:         10,
		Y:         20,
	})
	assertLeaseLost(t, "zero fence", err)

	// 4. Takeover acquires fence 2 -> stale fence 1 MUST be rejected with lease_lost
	//    across RPC, gateway HTTP POST /input, gateway WebSocket, and VNC upgrade.
	humanLease, err := box.Screen().AcquireLease(ctx, ports.ScreenLeaseRequest{
		BotID:      "bot-atlas",
		Holder:     "owner@acme.test",
		Kind:       "takeover",
		TTLSeconds: 60,
	})
	if err != nil {
		t.Fatalf("AcquireLease(takeover): %v", err)
	}
	if humanLease.Fence <= botLease.Fence {
		t.Fatalf("takeover fence %d did not advance past bot fence %d", humanLease.Fence, botLease.Fence)
	}

	// 4a. RPC stale fence.
	_, err = box.Input(ctx, ports.InputRequest{
		BotID:     "bot-atlas",
		SessionID: ctrlSess.SessionID,
		Fence:     botLease.Fence,
		Kind:      ports.InputKindClick,
		X:         40,
		Y:         50,
	})
	assertLeaseLost(t, "superseded fence over RPC", err)

	// 4b. Gateway HTTP POST /input with stale fence -> 409 Problem JSON with code="lease_lost".
	staleBody, _ := json.Marshal(ports.InputRequest{
		BotID: "bot-atlas",
		Fence: botLease.Fence,
		Kind:  ports.InputKindClick,
		X:     40,
		Y:     50,
	})
	httpBase := "http://" + svc.GatewayAddr()
	httpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, httpBase+"/screen/"+ctrlSess.SessionID+"/input", bytes.NewReader(staleBody))
	httpReq.Header.Set("Authorization", "Bearer "+ctrlSess.Token)
	httpResp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("POST /input stale fence: %v", err)
	}
	var prob httpx.Problem
	_ = json.NewDecoder(httpResp.Body).Decode(&prob)
	_ = httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusConflict || prob.Code != httpx.CodeLeaseLost {
		t.Fatalf("POST /input stale fence = (HTTP %d, code=%q), want (409, %q)", httpResp.StatusCode, prob.Code, httpx.CodeLeaseLost)
	}

	// 4c. Gateway WebSocket input with stale fence -> error message with code="lease_lost".
	headers := http.Header{"Authorization": []string{"Bearer " + ctrlSess.Token}}
	ws, _, err := websocket.Dial(ctx, ctrlSess.StreamURL, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatalf("gateway WS dial(control): %v", err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	if err := ws.Write(ctx, websocket.MessageText, staleBody); err != nil {
		t.Fatalf("gateway WS write stale input: %v", err)
	}
	gotWSLeaseLost := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("gateway WS read: %v", err)
		}
		var msg screen.GatewayMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal ws msg: %v", err)
		}
		if msg.Type == "error" && msg.Code == httpx.CodeLeaseLost {
			gotWSLeaseLost = true
			break
		}
	}
	if !gotWSLeaseLost {
		t.Fatal("gateway WS did not return lease_lost for stale fence")
	}

	// 4d. Raw VNC upgrade with stale fence -> HTTP 409 lease_lost.
	staleVNCHeaders := http.Header{
		"Authorization":          []string{"Bearer " + ctrlSess.Token},
		screen.HeaderScreenFence: []string{strconv.FormatUint(botLease.Fence, 10)},
	}
	_, vncResp, vncErr := websocket.Dial(ctx, ctrlSess.StreamURL+"/vnc", &websocket.DialOptions{HTTPHeader: staleVNCHeaders})
	if vncErr == nil || vncResp == nil || vncResp.StatusCode != http.StatusConflict {
		t.Fatalf("VNC dial with stale fence = (resp=%v, err=%v), want HTTP 409", vncResp, vncErr)
	}

	// 4e. Current fence 2 still works!
	res2, err := box.Input(ctx, ports.InputRequest{
		BotID:     "bot-atlas",
		SessionID: ctrlSess.SessionID,
		Fence:     humanLease.Fence,
		Kind:      ports.InputKindType,
		Text:      "hello",
	})
	if err != nil || !res2.Accepted || res2.Fence != humanLease.Fence {
		t.Fatalf("valid fence 2 input = (%+v, %v), want accepted", res2, err)
	}

	// 5. Lease expiration via deterministic clock -> lease_lost.
	clk.Advance(61 * time.Second)
	_, err = box.Input(ctx, ports.InputRequest{
		BotID:     "bot-atlas",
		SessionID: ctrlSess.SessionID,
		Fence:     humanLease.Fence,
		Kind:      ports.InputKindClick,
		X:         1,
		Y:         2,
	})
	assertLeaseLost(t, "expired lease", err)

	// 6. Explicit release -> subsequent input and duplicate release both fail with lease_lost.
	lease3, err := box.Screen().AcquireLease(ctx, ports.ScreenLeaseRequest{
		BotID:      "bot-atlas",
		Holder:     "owner@acme.test",
		Kind:       "teach",
		TTLSeconds: 60,
	})
	if err != nil {
		t.Fatalf("AcquireLease(teach): %v", err)
	}
	if err := box.Screen().ReleaseLease(ctx, ports.ScreenReleaseLeaseRequest{
		BotID: "bot-atlas",
		Fence: lease3.Fence,
	}); err != nil {
		t.Fatalf("ReleaseLease: %v", err)
	}
	_, err = box.Input(ctx, ports.InputRequest{
		BotID:     "bot-atlas",
		SessionID: ctrlSess.SessionID,
		Fence:     lease3.Fence,
		Kind:      ports.InputKindClick,
		X:         5,
		Y:         5,
	})
	assertLeaseLost(t, "released lease input", err)
	assertLeaseLost(t, "duplicate release", box.Screen().ReleaseLease(ctx, ports.ScreenReleaseLeaseRequest{
		BotID: "bot-atlas",
		Fence: lease3.Fence,
	}))

	// Exactly 2 inputs were valid (fence 1 before takeover, fence 2 before expiry).
	if got := len(fb.Inputs()); got != 2 {
		t.Fatalf("backend recorded %d inputs, want 2", got)
	}
}

// TestAC3_LazyXvfbRevocationRFBAndXdotoolContract verifies AC-3 and core NFRs:
// lazy per-bot displays, capability revocation isolation, pure-Go RFB capture,
// safe xdotool argument construction, secret/content log scrubbing, concurrency
// under -race, and live Xvfb+xdotool execution when present in the environment.
func TestAC3_LazyXvfbRevocationRFBAndXdotoolContract(t *testing.T) {
	t.Run("lazy_per_bot_displays_and_revocation_isolation", func(t *testing.T) {
		var logBuf lockedBuffer
		logger := telemetry.NewLogger(
			"hugo-boxd",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)
		fb := newFakeBackend(t)
		svc, err := screen.NewService(screen.Config{
			Backend:    fb,
			Logger:     logger,
			DefaultFPS: 25,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		defer svc.Close()

		// Lazy guarantee: zero displays and no gateway bound until first Open.
		if svc.ActiveDisplays() != 0 || svc.GatewayAddr() != "" {
			t.Fatalf("expected lazy init (0 displays, empty gateway), got displays=%d gw=%q", svc.ActiveDisplays(), svc.GatewayAddr())
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		viewAtlas, err := svc.Open(ctx, ports.ScreenOpenRequest{
			BotID:      "bot-atlas",
			Mode:       ports.ScreenModeDesktop,
			Capability: ports.ScreenCapabilityView,
		})
		if err != nil {
			t.Fatalf("Open(bot-atlas view): %v", err)
		}
		ctrlAtlas, err := svc.Open(ctx, ports.ScreenOpenRequest{
			BotID:      "bot-atlas",
			Mode:       ports.ScreenModeDesktop,
			Capability: ports.ScreenCapabilityControl,
		})
		if err != nil {
			t.Fatalf("Open(bot-atlas control): %v", err)
		}
		viewNova, err := svc.Open(ctx, ports.ScreenOpenRequest{
			BotID:      "bot-nova",
			Mode:       ports.ScreenModeBrowser,
			Capability: ports.ScreenCapabilityView,
		})
		if err != nil {
			t.Fatalf("Open(bot-nova view): %v", err)
		}

		// bot-atlas sessions share one display; bot-nova gets a distinct display.
		if viewAtlas.Display != ctrlAtlas.Display {
			t.Fatalf("same bot sessions got different displays: %q vs %q", viewAtlas.Display, ctrlAtlas.Display)
		}
		if viewAtlas.Display == viewNova.Display {
			t.Fatalf("different bots collided on display %q", viewAtlas.Display)
		}
		if fb.StartCount("bot-atlas") != 1 || fb.StartCount("bot-nova") != 1 {
			t.Fatalf("unexpected display start counts: atlas=%d nova=%d", fb.StartCount("bot-atlas"), fb.StartCount("bot-nova"))
		}

		// Open a live gateway WebSocket on ctrlAtlas, then revoke ONLY ctrlAtlas.
		ctrlWS, _, err := websocket.Dial(ctx, ctrlAtlas.StreamURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer " + ctrlAtlas.Token}},
		})
		if err != nil {
			t.Fatalf("dial ctrl WS: %v", err)
		}
		defer ctrlWS.Close(websocket.StatusNormalClosure, "")

		// Start RPC/Go frame stream on viewAtlas to verify it survives ctrlAtlas revocation.
		viewCtx, viewCancel := context.WithCancel(ctx)
		defer viewCancel()
		viewFrames := make(chan ports.ScreenFrame, 16)
		viewDone := make(chan error, 1)
		go func() {
			viewDone <- svc.Frames(viewCtx, viewAtlas.SessionID, viewFrames)
		}()
		<-viewFrames // confirm initial frame

		// Revoke ctrlAtlas: live WS closes, reconnect returns 401, viewAtlas keeps streaming.
		if err := svc.Revoke(ctx, ports.ScreenRevokeRequest{SessionID: ctrlAtlas.SessionID}); err != nil {
			t.Fatalf("Revoke(ctrlAtlas): %v", err)
		}

		// ctrlWS read must terminate promptly after revocation.
		revokedClosed := false
		for i := 0; i < 16; i++ {
			_, _, err := ctrlWS.Read(ctx)
			if err != nil {
				revokedClosed = true
				break
			}
		}
		if !revokedClosed {
			t.Fatal("revoked control WebSocket stayed open")
		}

		// Reconnect with revoked token must return 401.
		_, resp, err := websocket.Dial(ctx, ctrlAtlas.StreamURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer " + ctrlAtlas.Token}},
		})
		if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("reconnect with revoked token = (resp=%v, err=%v), want HTTP 401", resp, err)
		}

		// viewAtlas still delivers new frames after ctrlAtlas was revoked.
		select {
		case f, ok := <-viewFrames:
			if !ok || len(f.Data) == 0 {
				t.Fatal("viewAtlas stream closed when sibling ctrlAtlas was revoked")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for next frame on unrevoked viewAtlas")
		}
		viewCancel()
		for range viewFrames {
		}
		<-viewDone

		// Type a secret sentinel via a fresh control session and assert neither token
		// nor typed text ever appears in structured box.box_screen logs.
		const secretTypedText = "super_secret_typed_password_884422"
		ctrl2, err := svc.Open(ctx, ports.ScreenOpenRequest{
			BotID:      "bot-atlas",
			Mode:       ports.ScreenModeDesktop,
			Capability: ports.ScreenCapabilityControl,
		})
		if err != nil {
			t.Fatalf("Open(ctrl2): %v", err)
		}
		lease, err := svc.AcquireLease(ctx, ports.ScreenLeaseRequest{
			BotID:  "bot-atlas",
			Holder: "owner@acme.test",
			Kind:   "takeover",
		})
		if err != nil {
			t.Fatalf("AcquireLease: %v", err)
		}
		if _, err := svc.Input(ctx, ports.InputRequest{
			BotID:     "bot-atlas",
			SessionID: ctrl2.SessionID,
			Fence:     lease.Fence,
			Kind:      ports.InputKindType,
			Text:      secretTypedText,
		}); err != nil {
			t.Fatalf("Input(type): %v", err)
		}

		logs := logBuf.String()
		if !strings.Contains(logs, "box.box_screen") {
			t.Fatalf("expected box.box_screen structured log event, got: %s", logs)
		}
		for _, secret := range []string{viewAtlas.Token, ctrlAtlas.Token, ctrl2.Token, secretTypedText} {
			if strings.Contains(logs, secret) {
				t.Fatalf("structured logs leaked sensitive value %q", secret)
			}
		}
	})

	t.Run("rfb_capture_decodes_real_pixels", func(t *testing.T) {
		want := color.RGBA{R: 201, G: 77, B: 42, A: 255}
		rfbSrv := startFakeRFBServer(t, 6, 4, want)
		defer rfbSrv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		pngBytes, w, h, err := screen.CaptureRFBFrame(ctx, rfbSrv.Addr())
		if err != nil {
			t.Fatalf("CaptureRFBFrame: %v", err)
		}
		if w != 6 || h != 4 {
			t.Fatalf("dimensions = %dx%d, want 6x4", w, h)
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("png.Decode: %v", err)
		}
		got := color.RGBAModel.Convert(img.At(3, 2)).(color.RGBA)
		if got != want {
			t.Fatalf("pixel(3,2) = %+v, want %+v", got, want)
		}
	})

	t.Run("xdotool_arg_builder_and_injection_guards", func(t *testing.T) {
		validCases := []struct {
			name string
			req  ports.InputRequest
			want []string
		}{
			{
				name: "mouse_move",
				req:  ports.InputRequest{Kind: ports.InputKindMouseMove, X: 100, Y: 200},
				want: []string{"mousemove", "--sync", "--", "100", "200"},
			},
			{
				name: "click_right_with_ctrl",
				req:  ports.InputRequest{Kind: ports.InputKindClick, X: 10, Y: 20, Button: "right", Modifiers: []string{"ctrl"}},
				want: []string{"keydown", "--", "Control_L", "mousemove", "--sync", "--", "10", "20", "click", "3", "keyup", "--", "Control_L"},
			},
			{
				name: "mouse_down_up",
				req:  ports.InputRequest{Kind: ports.InputKindMouseDown, X: 5, Y: 6, Button: "middle"},
				want: []string{"mousemove", "--sync", "--", "5", "6", "mousedown", "2"},
			},
			{
				name: "wheel_vertical_and_horizontal",
				req:  ports.InputRequest{Kind: ports.InputKindWheel, X: 10, Y: 10, DeltaX: -2, DeltaY: 3},
				want: []string{"mousemove", "--sync", "--", "10", "10", "click", "--repeat", "3", "5", "click", "--repeat", "2", "6"},
			},
			{
				name: "key_down",
				req:  ports.InputRequest{Kind: ports.InputKindKeyDown, Key: "Return"},
				want: []string{"keydown", "--", "Return"},
			},
			{
				name: "type_flag_like_text_protected_by_double_dash",
				req:  ports.InputRequest{Kind: ports.InputKindType, Text: "--version -e rm"},
				want: []string{"type", "--clearmodifiers", "--delay", "0", "--", "--version -e rm"},
			},
		}
		for _, tc := range validCases {
			got, err := screen.BuildXdotoolArgs(tc.req)
			if err != nil {
				t.Fatalf("%s: unexpected error: %v", tc.name, err)
			}
			if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Fatalf("%s: args = %q, want %q", tc.name, got, tc.want)
			}
		}

		invalidCases := []ports.InputRequest{
			{Kind: ports.InputKindMouseMove, X: -1, Y: 10},
			{Kind: ports.InputKindClick, X: 0, Y: 0, Button: "extra"},
			{Kind: ports.InputKindClick, X: 0, Y: 0, Modifiers: []string{"evil"}},
			{Kind: ports.InputKindWheel, X: 0, Y: 0, DeltaX: 0, DeltaY: 0},
			{Kind: ports.InputKindKeyDown, Key: "--clearmodifiers"},
			{Kind: ports.InputKindKeyUp, Key: "a; rm -rf /"},
			{Kind: ports.InputKindType, Text: ""},
			{Kind: ports.InputKindType, Text: "bad\x00byte"},
			{Kind: ports.InputKind("unknown")},
		}
		for i, req := range invalidCases {
			if _, err := screen.BuildXdotoolArgs(req); !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("invalid case %d (%+v): error = %v, want %v", i, req, err, ports.ErrInvalidInput)
			}
		}
	})

	t.Run("concurrent_sessions_leases_and_close_race_free", func(t *testing.T) {
		fb := newFakeBackend(t)
		svc, err := screen.NewService(screen.Config{Backend: fb, DefaultFPS: 30})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		ctx := context.Background()
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			botID := fmt.Sprintf("bot-%d", i%3)
			wg.Add(1)
			go func(b string) {
				defer wg.Done()
				sess, err := svc.Open(ctx, ports.ScreenOpenRequest{
					BotID:      b,
					Mode:       ports.ScreenModeDesktop,
					Capability: ports.ScreenCapabilityControl,
				})
				if err != nil {
					return
				}
				lease, err := svc.AcquireLease(ctx, ports.ScreenLeaseRequest{
					BotID:  b,
					Holder: "worker",
					Kind:   "takeover",
				})
				if err == nil {
					_, _ = svc.Input(ctx, ports.InputRequest{
						BotID:     b,
						SessionID: sess.SessionID,
						Fence:     lease.Fence,
						Kind:      ports.InputKindMouseMove,
						X:         10,
						Y:         20,
					})
				}
				_ = svc.Revoke(ctx, ports.ScreenRevokeRequest{SessionID: sess.SessionID})
			}(botID)
		}
		wg.Wait()
		if err := svc.Close(); err != nil {
			t.Fatalf("svc.Close: %v", err)
		}
	})

	t.Run("real_xvfb_and_xdotool_when_installed", func(t *testing.T) {
		if _, err := exec.LookPath("Xvfb"); err != nil {
			return
		}
		if _, err := exec.LookPath("xdotool"); err != nil {
			return
		}

		osBackend := screen.NewOSBackend(screen.OSBackendConfig{
			DisplayBase: 55,
		})
		svc, err := screen.NewService(screen.Config{
			Backend:        osBackend,
			DisableGateway: true,
		})
		if err != nil {
			t.Fatalf("NewService(OSBackend): %v", err)
		}
		defer svc.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		lease, err := svc.AcquireLease(ctx, ports.ScreenLeaseRequest{
			BotID:  "bot-live-x11",
			Holder: "owner@acme.test",
			Kind:   "takeover",
		})
		if err != nil {
			t.Fatalf("AcquireLease: %v", err)
		}

		// Lazily starts real Xvfb for bot-live-x11 and moves pointer via real xdotool.
		res, err := svc.Input(ctx, ports.InputRequest{
			BotID: "bot-live-x11",
			Fence: lease.Fence,
			Kind:  ports.InputKindMouseMove,
			X:     321,
			Y:     234,
		})
		if err != nil || !res.Accepted {
			t.Fatalf("live Xvfb+xdotool Input(mouse_move) = (%+v, %v)", res, err)
		}

		disp, ok := svc.DisplayForBot("bot-live-x11")
		if !ok || !strings.HasPrefix(disp, ":") {
			t.Fatalf("DisplayForBot = (%q, %v), want :N", disp, ok)
		}

		// Verify actual cursor position on the real Xvfb display via xdotool getmouselocation.
		probe := exec.CommandContext(ctx, "xdotool", "getmouselocation", "--shell")
		probe.Env = []string{"DISPLAY=" + disp, "PATH=/usr/local/bin:/usr/bin:/bin"}
		out, err := probe.CombinedOutput()
		if err != nil {
			t.Fatalf("xdotool getmouselocation on %s failed: %v (%s)", disp, err, string(out))
		}
		if !strings.Contains(string(out), "X=321") || !strings.Contains(string(out), "Y=234") {
			t.Fatalf("real Xvfb pointer location = %q, want X=321 and Y=234", string(out))
		}

		// If x11vnc is also installed (e.g., inside the computer image), verify live
		// x11vnc + RFB PNG frame capture end-to-end as well!
		if _, err := exec.LookPath("x11vnc"); err == nil {
			sess, err := svc.Open(ctx, ports.ScreenOpenRequest{
				BotID:      "bot-live-x11",
				Mode:       ports.ScreenModeDesktop,
				Capability: ports.ScreenCapabilityView,
			})
			if err != nil {
				t.Fatalf("live Open(x11vnc): %v", err)
			}
			fCtx, fCancel := context.WithCancel(ctx)
			ch := make(chan ports.ScreenFrame, 4)
			done := make(chan error, 1)
			go func() {
				done <- svc.Frames(fCtx, sess.SessionID, ch)
			}()
			frame, ok := <-ch
			fCancel()
			for range ch {
			}
			<-done
			if !ok || len(frame.Data) == 0 {
				t.Fatal("live Xvfb+x11vnc stream produced no frame")
			}
			if _, err := png.Decode(bytes.NewReader(frame.Data)); err != nil {
				t.Fatalf("live Xvfb+x11vnc frame is not valid PNG: %v", err)
			}
		}

		if err := svc.Close(); err != nil {
			t.Fatalf("svc.Close(OSBackend): %v", err)
		}
	})
}
