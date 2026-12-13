// Acceptance and unit tests for SYNC-OUTBOX (Bot outbox: batched, idempotent event upload).
package outbox_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/sync/outbox"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcctAcme   = "01J0000000000000000000ACME"
	testAcctGlobex = "01J00000000000000000GLOBEX"
	testDeviceID   = "01J000000000000000000DEV01"
	testBotAtlas   = "01J000000000000000000ATLAS"
	testConvID     = "01J000000000000000000CONV1"
	testRunID      = "01J0000000000000000000RUN1"
)

func openTestEventLog(t *testing.T, clk ports.Clock) *eventlog.Log {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "outbox_events.db")
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	lg, err := eventlog.New(context.Background(), db, eventlog.Config{
		DeviceID: testDeviceID,
		Clock:    clk,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = lg.Close() })
	return lg
}

func appendMessagesInTx(t *testing.T, ctx context.Context, lg *eventlog.Log, count int, textFn func(i int) string) {
	t.Helper()
	err := lg.InTx(ctx, func(txCtx context.Context) error {
		for i := 1; i <= count; i++ {
			txt := fmt.Sprintf("msg-%d", i)
			if textFn != nil {
				txt = textFn(i)
			}
			_, err := lg.Append(txCtx, eventlog.AppendRequest{
				BotID:          testBotAtlas,
				ConversationID: testConvID,
				RunID:          testRunID,
				Event: gen.MessageCreatedEvent{
					ID:             fmt.Sprintf("msg_%06d", i),
					ConversationID: testConvID,
					RunID:          testRunID,
					Role:           "assistant",
					Blocks: []gen.EventMessageBlock{
						{Kind: "text", Text: txt},
					},
				},
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("appendMessagesInTx(%d): %v", count, err)
	}
}

type eventKey struct {
	deviceID string
	seq      int64
}

// fakeCloudIngest simulates the cloud-side sync stream ingest peer with
// idempotent storage keyed by (device_id, seq) and optional fault injection.
type fakeCloudIngest struct {
	mu               sync.Mutex
	stored           map[eventKey]gen.EventEnvelope
	totalReceived    int
	batchSizes       []int
	dropAfterBatch   int // 1-indexed batch number to drop after storing and BEFORE acking
	batchesObserved  int
	partialAckCap    int64 // when > 0, cap ack_seq on first batch to this value
	returnErrorFrame *outbox.SyncFrame
	overrideAckSeq   *int64
	timeline         *[]string
	timelineMu       *sync.Mutex
}

func newFakeCloudIngest() *fakeCloudIngest {
	return &fakeCloudIngest{
		stored: make(map[eventKey]gen.EventEnvelope),
	}
}

func (f *fakeCloudIngest) recordTimeline(entry string) {
	if f.timeline == nil || f.timelineMu == nil {
		return
	}
	f.timelineMu.Lock()
	*f.timeline = append(*f.timeline, entry)
	f.timelineMu.Unlock()
}

func (f *fakeCloudIngest) serveConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	dec := json.NewDecoder(conn)
	enc := json.NewEncoder(conn)

	for {
		var frame outbox.SyncFrame
		if err := dec.Decode(&frame); err != nil {
			return
		}
		if frame.Type != outbox.FrameTypeEvents {
			_ = enc.Encode(outbox.SyncFrame{Type: outbox.FrameTypeError, Code: "bad_frame", Error: "expected events"})
			return
		}

		f.mu.Lock()
		f.batchesObserved++
		batchNum := f.batchesObserved
		f.batchSizes = append(f.batchSizes, len(frame.Events))

		var maxSeq int64
		for _, ev := range frame.Events {
			f.totalReceived++
			key := eventKey{deviceID: ev.DeviceID, seq: ev.Seq}
			if _, exists := f.stored[key]; !exists {
				f.stored[key] = ev
			}
			if ev.Seq > maxSeq {
				maxSeq = ev.Seq
			}
			f.recordTimeline(fmt.Sprintf("event_sent:%d", ev.Seq))
		}

		dropNow := f.dropAfterBatch > 0 && batchNum == f.dropAfterBatch
		errFrame := f.returnErrorFrame
		overrideAck := f.overrideAckSeq
		partialCap := f.partialAckCap
		if batchNum == 1 && partialCap > 0 {
			f.partialAckCap = 0
		}
		f.mu.Unlock()

		if dropNow {
			// Crash/drop strictly after receiving & storing, BEFORE sending ack.
			return
		}
		if errFrame != nil {
			_ = enc.Encode(*errFrame)
			return
		}

		ackSeq := maxSeq
		if partialCap > 0 && ackSeq > partialCap {
			ackSeq = partialCap
		}
		if overrideAck != nil {
			ackSeq = *overrideAck
		}
		if err := enc.Encode(outbox.SyncFrame{
			Type:   outbox.FrameTypeAck,
			AckSeq: ackSeq,
		}); err != nil {
			return
		}
	}
}

func (f *fakeCloudIngest) snapshot() (uniqueStored, totalReceived int, batchSizes []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := append([]int(nil), f.batchSizes...)
	return len(f.stored), f.totalReceived, cp
}

// TestAC1_PumpBatchesAndAdvancesAckedSeq verifies AC-1:
// Given 1,200 unacked events, when the pump runs, then three batches are sent
// and the acked seq is 1,200.
func TestAC1_PumpBatchesAndAdvancesAckedSeq(t *testing.T) {
	t.Parallel()

	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	lg := openTestEventLog(t, clk)
	appendMessagesInTx(t, ctx, lg, 1200, nil)

	cloud := newFakeCloudIngest()
	clientConn, serverConn := net.Pipe()
	defer func() { _ = clientConn.Close() }()

	doneSrv := make(chan struct{})
	go func() {
		defer close(doneSrv)
		cloud.serveConn(serverConn)
	}()

	ob, err := outbox.New(outbox.Config{
		Store:     lg,
		AccountID: testAcctAcme,
		DeviceID:  testDeviceID,
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("outbox.New: %v", err)
	}

	acked, err := ob.Drain(ctx, clientConn)
	if err != nil {
		t.Fatalf("ob.Drain: %v", err)
	}
	_ = clientConn.Close()
	<-doneSrv

	if acked != 1200 {
		t.Fatalf("Drain returned acked=%d, want 1200", acked)
	}
	if ob.AckedSeq() != 1200 {
		t.Fatalf("ob.AckedSeq()=%d, want 1200", ob.AckedSeq())
	}
	if ob.BatchesSent() != 3 {
		t.Fatalf("ob.BatchesSent()=%d, want 3", ob.BatchesSent())
	}
	if ob.EventsSent() != 1200 {
		t.Fatalf("ob.EventsSent()=%d, want 1200", ob.EventsSent())
	}

	dbAcked, err := lg.AckedSeq(ctx)
	if err != nil {
		t.Fatalf("lg.AckedSeq: %v", err)
	}
	if dbAcked != 1200 {
		t.Fatalf("eventlog.AckedSeq=%d, want 1200", dbAcked)
	}

	uniqueStored, totalReceived, batchSizes := cloud.snapshot()
	if uniqueStored != 1200 || totalReceived != 1200 {
		t.Fatalf("cloud stored=%d received=%d, want 1200/1200", uniqueStored, totalReceived)
	}
	wantSizes := []int{500, 500, 200}
	if len(batchSizes) != len(wantSizes) {
		t.Fatalf("batch count=%d (%v), want %d (%v)", len(batchSizes), batchSizes, len(wantSizes), wantSizes)
	}
	for i, w := range wantSizes {
		if batchSizes[i] != w {
			t.Fatalf("batch[%d] size=%d, want %d (all=%v)", i, batchSizes[i], w, batchSizes)
		}
	}
}

// TestAC2_DropAfterSendBeforeAckResendsIdempotently verifies AC-2:
// Given the connection drops after send and before ack, when it resumes,
// then the batch is resent and the cloud stores each event once.
func TestAC2_DropAfterSendBeforeAckResendsIdempotently(t *testing.T) {
	t.Parallel()

	baseCtx := ports.WithAccount(context.Background(), testAcctAcme)
	ctx, cancel := context.WithCancel(baseCtx)
	defer cancel()

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	lg := openTestEventLog(t, clk)
	appendMessagesInTx(t, baseCtx, lg, 650, nil)

	cloud := newFakeCloudIngest()
	cloud.dropAfterBatch = 1 // drop stream 1 right after receiving & storing batch 1, before ack

	var (
		backoffCalls atomic.Int32
		srvWG        sync.WaitGroup
		streamsOpen  atomic.Int32
	)

	ob, err := outbox.New(outbox.Config{
		Store:        lg,
		AccountID:    testAcctAcme,
		DeviceID:     testDeviceID,
		Clock:        clk,
		BackoffMin:   1 * time.Second,
		BackoffMax:   60 * time.Second,
		JitterRand:   func() float64 { return 0.5 },
		PollInterval: 10 * time.Millisecond,
		OnBatchAcked: func(_ int, ackSeq int64) {
			if ackSeq == 650 {
				cancel()
			}
		},
		OnError: func(_ error, _ int, delay time.Duration) {
			backoffCalls.Add(1)
			go func() {
				time.Sleep(5 * time.Millisecond)
				clk.Advance(delay + time.Millisecond)
			}()
		},
	})
	if err != nil {
		t.Fatalf("outbox.New: %v", err)
	}

	opener := func(_ context.Context) (io.ReadWriteCloser, error) {
		streamsOpen.Add(1)
		cConn, sConn := net.Pipe()
		srvWG.Add(1)
		go func() {
			defer srvWG.Done()
			cloud.serveConn(sConn)
		}()
		return cConn, nil
	}

	runErr := ob.Run(ctx, opener)
	srvWG.Wait()
	if !errors.Is(runErr, context.Canceled) {
		t.Fatalf("ob.Run returned %v, want context.Canceled", runErr)
	}

	if streamsOpen.Load() != 2 {
		t.Fatalf("streams opened=%d, want 2 (initial + reconnect)", streamsOpen.Load())
	}
	if backoffCalls.Load() != 1 {
		t.Fatalf("backoff calls=%d, want 1", backoffCalls.Load())
	}

	dbAcked, err := lg.AckedSeq(baseCtx)
	if err != nil {
		t.Fatalf("lg.AckedSeq: %v", err)
	}
	if dbAcked != 650 {
		t.Fatalf("eventlog.AckedSeq=%d, want 650", dbAcked)
	}

	uniqueStored, totalReceived, batchSizes := cloud.snapshot()
	if uniqueStored != 650 {
		t.Fatalf("cloud unique stored=%d, want 650 (no duplicates)", uniqueStored)
	}
	// Batch 1 (500) sent & dropped -> resent (500) -> Batch 2 (150) = 1150 received total.
	if totalReceived != 1150 {
		t.Fatalf("cloud totalReceived=%d, want 1150 (500 dropped + 500 resent + 150)", totalReceived)
	}
	wantSizes := []int{500, 500, 150}
	if len(batchSizes) != len(wantSizes) {
		t.Fatalf("batchSizes=%v, want %v", batchSizes, wantSizes)
	}
	for i, w := range wantSizes {
		if batchSizes[i] != w {
			t.Fatalf("batchSizes[%d]=%d, want %d", i, batchSizes[i], w)
		}
	}
}

// TestAC3_LargeBacklogByteBudgetAndBackoff verifies AC-3 alongside large
// backlog draining, the 1 MiB byte-budget split, backoff bounds/reset, and
// secret-free tun.sync_outbox structured logging.
func TestAC3_LargeBacklogByteBudgetAndBackoff(t *testing.T) {
	t.Parallel()

	t.Run("large_backlog_2600_events", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk)
		appendMessagesInTx(t, ctx, lg, 2600, nil)

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

		cloud := newFakeCloudIngest()
		cConn, sConn := net.Pipe()
		doneSrv := make(chan struct{})
		go func() {
			defer close(doneSrv)
			cloud.serveConn(sConn)
		}()

		ob, err := outbox.New(outbox.Config{
			Store:     lg,
			AccountID: testAcctAcme,
			DeviceID:  testDeviceID,
			Clock:     clk,
			Logger:    logger,
		})
		if err != nil {
			t.Fatalf("outbox.New: %v", err)
		}
		acked, err := ob.Drain(ctx, cConn)
		_ = cConn.Close()
		<-doneSrv
		if err != nil {
			t.Fatalf("Drain: %v", err)
		}
		if acked != 2600 {
			t.Fatalf("acked=%d, want 2600", acked)
		}
		unique, total, sizes := cloud.snapshot()
		if unique != 2600 || total != 2600 || len(sizes) != 6 {
			t.Fatalf("unique=%d total=%d batches=%v, want 2600/2600/6 batches", unique, total, sizes)
		}

		// Verify tun.sync_outbox log schema and zero message-content leakage.
		lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
		if len(lines) != 6 {
			t.Fatalf("log lines=%d, want 6", len(lines))
		}
		for _, line := range lines {
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid JSON log line %q: %v", line, err)
			}
			if rec["msg"] != outbox.LogEvent {
				t.Fatalf("log msg=%v, want %q", rec["msg"], outbox.LogEvent)
			}
			for _, field := range []string{"account_id", "bot_id", "run_id", "outcome"} {
				if _, ok := rec[field]; !ok {
					t.Fatalf("log missing required field %q: %v", field, rec)
				}
			}
			if strings.Contains(line, "msg-1") {
				t.Fatalf("log leaked message content: %s", line)
			}
		}
	})

	t.Run("one_mib_byte_budget_and_oversized_single_event", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk)

		// 6 events of ~260 KiB each (~1.56 MiB total) + 1 oversized 1.1 MiB event.
		chunk260K := strings.Repeat("a", 260*1024)
		chunk1100K := strings.Repeat("b", 1100*1024)
		appendMessagesInTx(t, ctx, lg, 7, func(i int) string {
			if i == 7 {
				return chunk1100K
			}
			return chunk260K
		})

		cloud := newFakeCloudIngest()
		cConn, sConn := net.Pipe()
		doneSrv := make(chan struct{})
		go func() {
			defer close(doneSrv)
			cloud.serveConn(sConn)
		}()

		ob, err := outbox.New(outbox.Config{
			Store:     lg,
			AccountID: testAcctAcme,
			DeviceID:  testDeviceID,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("outbox.New: %v", err)
		}
		acked, err := ob.Drain(ctx, cConn)
		_ = cConn.Close()
		<-doneSrv
		if err != nil {
			t.Fatalf("Drain: %v", err)
		}
		if acked != 7 {
			t.Fatalf("acked=%d, want 7", acked)
		}
		unique, _, sizes := cloud.snapshot()
		if unique != 7 {
			t.Fatalf("unique=%d, want 7", unique)
		}
		// Must have split into >= 3 batches because 6*260KB > 1MiB and 7th is > 1MiB.
		if len(sizes) < 3 {
			t.Fatalf("expected >= 3 byte-bounded batches, got %v", sizes)
		}
		if sizes[len(sizes)-1] != 1 {
			t.Fatalf("expected final oversized event in its own single-event batch, got %v", sizes)
		}
	})

	t.Run("backoff_bounds_and_growth", func(t *testing.T) {
		t.Parallel()
		for attempt := 0; attempt < 12; attempt++ {
			for _, r := range []float64{0.0, 0.5, 0.999} {
				d := outbox.BackoffDelay(attempt, 1*time.Second, 60*time.Second, func() float64 { return r })
				if d < 1*time.Second || d > 60*time.Second {
					t.Fatalf("attempt=%d r=%v delay=%v outside [1s, 60s]", attempt, r, d)
				}
			}
		}
		d0 := outbox.BackoffDelay(0, 1*time.Second, 60*time.Second, func() float64 { return 0.5 })
		d3 := outbox.BackoffDelay(3, 1*time.Second, 60*time.Second, func() float64 { return 0.5 })
		d10 := outbox.BackoffDelay(10, 1*time.Second, 60*time.Second, func() float64 { return 0.5 })
		if !(d0 < d3 && d3 < d10 && d10 == 60*time.Second) {
			t.Fatalf("expected monotonic growth clamped at 60s, got d0=%v d3=%v d10=%v", d0, d3, d10)
		}
	})
}

type testSignedURLRequester struct {
	mu       sync.Mutex
	baseURL  string
	existing map[string]bool
	requests []ports.SignedUploadRequest
	failSHA  string
}

func (r *testSignedURLRequester) SignedUploadURL(ctx context.Context, req ports.SignedUploadRequest) (ports.SignedURL, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ports.SignedURL{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req)
	if r.failSHA != "" && req.SHA256 == r.failSHA {
		return ports.SignedURL{}, errors.New("signer unavailable")
	}
	if r.existing[req.SHA256] {
		return ports.SignedURL{Exists: true}, nil
	}
	return ports.SignedURL{
		Exists: false,
		URL:    r.baseURL + "/upload/" + req.SHA256 + "?X-Goog-Signature=secret-sig-token",
		Method: http.MethodPut,
		Headers: map[string]string{
			"X-Upload-SHA": req.SHA256,
		},
		ExpiresAt: time.Now().UTC().Add(15 * time.Minute),
	}, nil
}

// TestBlobsPreUploadBeforeEventSend verifies Deliverable 2:
// Referenced blobs are uploaded to signed URLs strictly before the event that
// cites them is sent, deduped blobs skip PUT, and blob failures abort batch send.
func TestBlobsPreUploadBeforeEventSend(t *testing.T) {
	t.Parallel()

	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	lg := openTestEventLog(t, clk)

	localBlobs := fakes.NewMemoryBlobs(clk)
	imgBytes := []byte("fake-png-screenshot-bytes")
	artBytes := []byte("fake-tool-result-artifact-bytes")
	dupBytes := []byte("already-in-cloud-blob-bytes")

	imgInfo, err := localBlobs.Put(ctx, bytes.NewReader(imgBytes), "image/png")
	if err != nil {
		t.Fatalf("Put img: %v", err)
	}
	artInfo, err := localBlobs.Put(ctx, bytes.NewReader(artBytes), "application/json")
	if err != nil {
		t.Fatalf("Put art: %v", err)
	}
	dupInfo, err := localBlobs.Put(ctx, bytes.NewReader(dupBytes), "text/plain")
	if err != nil {
		t.Fatalf("Put dup: %v", err)
	}

	var (
		timelineMu sync.Mutex
		timeline   []string
		putCount   = make(map[string]int)
		putBodies  = make(map[string][]byte)
		putHeaders = make(map[string]http.Header)
	)

	uploadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sha := strings.TrimPrefix(r.URL.Path, "/upload/")
		body, _ := io.ReadAll(r.Body)
		timelineMu.Lock()
		putCount[sha]++
		putBodies[sha] = body
		putHeaders[sha] = r.Header.Clone()
		timeline = append(timeline, "blob_put:"+sha)
		timelineMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer uploadSrv.Close()

	signer := &testSignedURLRequester{
		baseURL: uploadSrv.URL,
		existing: map[string]bool{
			dupInfo.SHA256: true,
		},
	}

	// Event 1: message.created citing imgInfo (new) and dupInfo (already exists) and a tool_call (ignored).
	if _, err := lg.Append(ctx, eventlog.AppendRequest{
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Event: gen.MessageCreatedEvent{
			ID:             "msg_blob_1",
			ConversationID: testConvID,
			RunID:          testRunID,
			Role:           "assistant",
			Blocks: []gen.EventMessageBlock{
				{Kind: "tool_call", Ref: "call_123"},
				{Kind: "image", MIMEType: "image/png", Ref: "blob://" + imgInfo.SHA256},
				{Kind: "file", MIMEType: "text/plain", Ref: "sha256:" + dupInfo.SHA256},
			},
		},
	}); err != nil {
		t.Fatalf("Append msg: %v", err)
	}

	// Event 2: tool.finished citing artInfo in ResultRef.
	if _, err := lg.Append(ctx, eventlog.AppendRequest{
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Event: gen.ToolFinishedEvent{
			CallID:    "call_123",
			Tool:      "browser_screenshot",
			Kind:      "read",
			Summary:   "captured viewport",
			Decision:  "allow",
			ResultRef: "accounts/" + testAcctAcme + "/blobs/" + artInfo.SHA256,
		},
	}); err != nil {
		t.Fatalf("Append tool.finished: %v", err)
	}

	uploader, err := outbox.NewBlobUploader(outbox.BlobUploaderConfig{
		Local:      localBlobs,
		Signer:     signer,
		HTTPClient: uploadSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewBlobUploader: %v", err)
	}

	cloud := newFakeCloudIngest()
	cloud.timeline = &timeline
	cloud.timelineMu = &timelineMu

	cConn, sConn := net.Pipe()
	doneSrv := make(chan struct{})
	go func() {
		defer close(doneSrv)
		cloud.serveConn(sConn)
	}()

	ob, err := outbox.New(outbox.Config{
		Store:        lg,
		AccountID:    testAcctAcme,
		DeviceID:     testDeviceID,
		BlobUploader: uploader,
		Clock:        clk,
	})
	if err != nil {
		t.Fatalf("outbox.New: %v", err)
	}

	acked, err := ob.Drain(ctx, cConn)
	_ = cConn.Close()
	<-doneSrv
	if err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if acked != 2 {
		t.Fatalf("acked=%d, want 2", acked)
	}

	timelineMu.Lock()
	defer timelineMu.Unlock()

	if putCount[imgInfo.SHA256] != 1 {
		t.Fatalf("img PUT count=%d, want 1", putCount[imgInfo.SHA256])
	}
	if putCount[artInfo.SHA256] != 1 {
		t.Fatalf("art PUT count=%d, want 1", putCount[artInfo.SHA256])
	}
	if putCount[dupInfo.SHA256] != 0 {
		t.Fatalf("dup PUT count=%d, want 0 (cloud exists=true)", putCount[dupInfo.SHA256])
	}
	if !bytes.Equal(putBodies[imgInfo.SHA256], imgBytes) {
		t.Fatalf("uploaded img body mismatch")
	}
	if putHeaders[imgInfo.SHA256].Get("X-Upload-SHA") != imgInfo.SHA256 {
		t.Fatalf("signed header X-Upload-SHA missing")
	}

	idxOf := func(want string) int {
		for i, v := range timeline {
			if v == want {
				return i
			}
		}
		return -1
	}
	imgPutIdx := idxOf("blob_put:" + imgInfo.SHA256)
	artPutIdx := idxOf("blob_put:" + artInfo.SHA256)
	ev1Idx := idxOf("event_sent:1")
	ev2Idx := idxOf("event_sent:2")
	if imgPutIdx < 0 || artPutIdx < 0 || ev1Idx < 0 || ev2Idx < 0 {
		t.Fatalf("incomplete timeline: %v", timeline)
	}
	if !(imgPutIdx < ev1Idx && artPutIdx < ev2Idx) {
		t.Fatalf("blobs must upload strictly BEFORE citing events; timeline=%v", timeline)
	}
}

func TestBlobFailurePreventsEventSendAndSanitizesSignedURL(t *testing.T) {
	t.Parallel()

	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	lg := openTestEventLog(t, clk)

	localBlobs := fakes.NewMemoryBlobs(clk)
	data := []byte("attachment-data")
	info, err := localBlobs.Put(ctx, bytes.NewReader(data), "application/octet-stream")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}

	uploadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer uploadSrv.Close()

	signer := &testSignedURLRequester{baseURL: uploadSrv.URL}

	if _, err := lg.Append(ctx, eventlog.AppendRequest{
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Event: gen.ToolFinishedEvent{
			CallID:    "call_fail",
			Tool:      "read_file",
			Kind:      "read",
			Summary:   "read attachment",
			Decision:  "allow",
			ResultRef: info.SHA256,
		},
	}); err != nil {
		t.Fatalf("Append: %v", err)
	}

	uploader, err := outbox.NewBlobUploader(outbox.BlobUploaderConfig{
		Local:      localBlobs,
		Signer:     signer,
		HTTPClient: uploadSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewBlobUploader: %v", err)
	}

	cloud := newFakeCloudIngest()
	cConn, sConn := net.Pipe()
	doneSrv := make(chan struct{})
	go func() {
		defer close(doneSrv)
		cloud.serveConn(sConn)
	}()

	ob, err := outbox.New(outbox.Config{
		Store:        lg,
		AccountID:    testAcctAcme,
		DeviceID:     testDeviceID,
		BlobUploader: uploader,
		Clock:        clk,
	})
	if err != nil {
		t.Fatalf("outbox.New: %v", err)
	}

	_, drainErr := ob.Drain(ctx, cConn)
	_ = cConn.Close()
	<-doneSrv

	if !errors.Is(drainErr, outbox.ErrBlobUploadFailed) {
		t.Fatalf("Drain err=%v, want ErrBlobUploadFailed", drainErr)
	}
	if strings.Contains(drainErr.Error(), "secret-sig-token") {
		t.Fatalf("error leaked signed URL token: %v", drainErr)
	}
	unique, total, _ := cloud.snapshot()
	if unique != 0 || total != 0 {
		t.Fatalf("event batch must NOT be sent when blob upload fails; got unique=%d total=%d", unique, total)
	}
	dbAcked, _ := lg.AckedSeq(ctx)
	if dbAcked != 0 {
		t.Fatalf("dbAcked=%d, want 0", dbAcked)
	}
}

func TestDirBlobSourceAndHTTPSignedURLClient(t *testing.T) {
	t.Parallel()

	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	dir := t.TempDir()
	payload := []byte("hello-dir-blob")
	sum := sha256.Sum256(payload)
	sha := hex.EncodeToString(sum[:])

	if err := os.WriteFile(filepath.Join(dir, sha), payload, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	src := outbox.NewDirBlobSource(dir)
	rc, info, err := src.Get(ctx, sha)
	if err != nil {
		t.Fatalf("DirBlobSource.Get: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, payload) || info.Size != int64(len(payload)) || info.SHA256 != sha {
		t.Fatalf("unexpected blob data/info: len=%d info=%+v", len(got), info)
	}

	// Reject path traversal / invalid sha.
	if _, _, err := src.Get(ctx, "../etc/passwd"); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("invalid sha err=%v, want ErrInvalidInput", err)
	}

	// Test HTTPSignedURLClient against mock cloud endpoint.
	var gotIdempKey, gotAuth string
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/blobs/uploads" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotIdempKey = r.Header.Get("Idempotency-Key")
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"exists":false,"upload_url":"https://storage.local/put/1","method":"PUT","headers":{"X-Test":"1"}}`))
	}))
	defer cloudSrv.Close()

	client, err := outbox.NewHTTPSignedURLClient(cloudSrv.URL, "dev-jwt-token", cloudSrv.Client())
	if err != nil {
		t.Fatalf("NewHTTPSignedURLClient: %v", err)
	}
	signed, err := client.SignedUploadURL(ctx, ports.SignedUploadRequest{
		SHA256:      sha,
		Size:        int64(len(payload)),
		ContentType: "text/plain",
	})
	if err != nil {
		t.Fatalf("SignedUploadURL: %v", err)
	}
	if signed.Exists || signed.URL != "https://storage.local/put/1" || signed.Headers["X-Test"] != "1" {
		t.Fatalf("unexpected signed response: %+v", signed)
	}
	if gotIdempKey != "blob-upload:"+sha {
		t.Fatalf("Idempotency-Key=%q, want %q", gotIdempKey, "blob-upload:"+sha)
	}
	if gotAuth != "Bearer dev-jwt-token" {
		t.Fatalf("Authorization=%q, want Bearer token", gotAuth)
	}
}

func TestProtocolErrorsAndPartialAck(t *testing.T) {
	t.Parallel()

	t.Run("partial_contiguous_ack_resumes_from_acked_seq", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk)
		appendMessagesInTx(t, ctx, lg, 10, nil)

		cloud := newFakeCloudIngest()
		cloud.partialAckCap = 4 // First batch of 10 acks only up to 4; next batch must send 5..10.

		cConn, sConn := net.Pipe()
		doneSrv := make(chan struct{})
		go func() {
			defer close(doneSrv)
			cloud.serveConn(sConn)
		}()

		type ackObs struct {
			count  int
			ackSeq int64
		}
		var (
			logBuf bytes.Buffer
			acks   []ackObs
		)
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

		ob, err := outbox.New(outbox.Config{
			Store:     lg,
			AccountID: testAcctAcme,
			DeviceID:  testDeviceID,
			Clock:     clk,
			Logger:    logger,
			OnBatchAcked: func(count int, ackSeq int64) {
				acks = append(acks, ackObs{count: count, ackSeq: ackSeq})
			},
		})
		if err != nil {
			t.Fatalf("outbox.New: %v", err)
		}
		acked, err := ob.Drain(ctx, cConn)
		_ = cConn.Close()
		<-doneSrv
		if err != nil {
			t.Fatalf("Drain: %v", err)
		}
		if acked != 10 {
			t.Fatalf("acked=%d, want 10", acked)
		}
		unique, _, sizes := cloud.snapshot()
		if unique != 10 || len(sizes) != 2 || sizes[0] != 10 || sizes[1] != 6 {
			t.Fatalf("expected [10, 6] batches for partial ack resume, got unique=%d sizes=%v", unique, sizes)
		}
		if ob.BatchesSent() != 2 {
			t.Fatalf("BatchesSent=%d, want 2", ob.BatchesSent())
		}
		if ob.EventsSent() != 10 {
			t.Fatalf("EventsSent=%d, want 10 (must not double-count unacked tail on partial ack)", ob.EventsSent())
		}
		wantAcks := []ackObs{{count: 4, ackSeq: 4}, {count: 6, ackSeq: 10}}
		if len(acks) != len(wantAcks) || acks[0] != wantAcks[0] || acks[1] != wantAcks[1] {
			t.Fatalf("OnBatchAcked observations=%+v, want %+v", acks, wantAcks)
		}
		lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("log lines=%d, want 2", len(lines))
		}
		wantBatchSizes := []float64{4, 6}
		wantSentCounts := []float64{10, 6}
		for i, line := range lines {
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid JSON log line %q: %v", line, err)
			}
			if rec["batch_size"] != wantBatchSizes[i] {
				t.Fatalf("log[%d] batch_size=%v, want %v", i, rec["batch_size"], wantBatchSizes[i])
			}
			if rec["sent_count"] != wantSentCounts[i] {
				t.Fatalf("log[%d] sent_count=%v, want %v", i, rec["sent_count"], wantSentCounts[i])
			}
		}
	})

	t.Run("invalid_ack_seq_rejected", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk)
		appendMessagesInTx(t, ctx, lg, 3, nil)

		badSeq := int64(999)
		cloud := newFakeCloudIngest()
		cloud.overrideAckSeq = &badSeq

		cConn, sConn := net.Pipe()
		doneSrv := make(chan struct{})
		go func() {
			defer close(doneSrv)
			cloud.serveConn(sConn)
		}()

		ob, _ := outbox.New(outbox.Config{Store: lg, AccountID: testAcctAcme, Clock: clk})
		_, err := ob.Drain(ctx, cConn)
		_ = cConn.Close()
		<-doneSrv
		if !errors.Is(err, outbox.ErrInvalidAck) {
			t.Fatalf("err=%v, want ErrInvalidAck", err)
		}
		if got, _ := lg.AckedSeq(ctx); got != 0 {
			t.Fatalf("db acked=%d, want 0", got)
		}
	})

	t.Run("remote_error_frame_and_account_isolation", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk)
		appendMessagesInTx(t, ctx, lg, 2, nil)

		cloud := newFakeCloudIngest()
		cloud.returnErrorFrame = &outbox.SyncFrame{
			Type:  outbox.FrameTypeError,
			Code:  "stale_fence",
			Error: "fence regressed",
		}

		cConn, sConn := net.Pipe()
		doneSrv := make(chan struct{})
		go func() {
			defer close(doneSrv)
			cloud.serveConn(sConn)
		}()

		ob, _ := outbox.New(outbox.Config{Store: lg, AccountID: testAcctAcme, Clock: clk})
		_, err := ob.Drain(ctx, cConn)
		_ = cConn.Close()
		<-doneSrv
		var sErr *outbox.StreamError
		if !errors.As(err, &sErr) || sErr.Code != "stale_fence" {
			t.Fatalf("err=%v, want *StreamError(stale_fence)", err)
		}

		// Cross-tenant context mismatch fails closed with ErrInvalidInput.
		globexCtx := ports.WithAccount(context.Background(), testAcctGlobex)
		c2, s2 := net.Pipe()
		_ = s2.Close()
		defer func() { _ = c2.Close() }()
		if _, err := ob.Drain(globexCtx, c2); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("cross-tenant Drain err=%v, want ErrInvalidInput", err)
		}
	})
}

func TestPumpWakesOnLiveAppend(t *testing.T) {
	t.Parallel()

	baseCtx := ports.WithAccount(context.Background(), testAcctAcme)
	ctx, cancel := context.WithCancel(baseCtx)
	defer cancel()

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	lg := openTestEventLog(t, clk)

	cloud := newFakeCloudIngest()
	cConn, sConn := net.Pipe()
	doneSrv := make(chan struct{})
	go func() {
		defer close(doneSrv)
		cloud.serveConn(sConn)
	}()

	ackedCh := make(chan int64, 4)
	ob, err := outbox.New(outbox.Config{
		Store:        lg,
		AccountID:    testAcctAcme,
		DeviceID:     testDeviceID,
		Clock:        clk,
		PollInterval: 10 * time.Second, // long poll proves live Subscribe wakeup works immediately
		OnBatchAcked: func(_ int, ackSeq int64) {
			ackedCh <- ackSeq
		},
	})
	if err != nil {
		t.Fatalf("outbox.New: %v", err)
	}

	pumpDone := make(chan error, 1)
	go func() {
		pumpDone <- ob.Pump(ctx, cConn)
	}()

	// Give Pump a moment to enter waitForNew, then append live events.
	time.Sleep(20 * time.Millisecond)
	appendMessagesInTx(t, baseCtx, lg, 5, nil)

	select {
	case got := <-ackedCh:
		if got != 5 {
			t.Fatalf("live ackSeq=%d, want 5", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Pump to wake on live append")
	}

	cancel()
	_ = cConn.Close()
	<-doneSrv
	if err := <-pumpDone; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("Pump exited with unexpected error: %v", err)
	}
}

type emptyDeviceIDStore struct {
	inner outbox.EventStore
}

func (s *emptyDeviceIDStore) EventsAfter(ctx context.Context, afterSeq int64, maxCount, maxBytes int) ([]gen.EventEnvelope, error) {
	evs, err := s.inner.EventsAfter(ctx, afterSeq, maxCount, maxBytes)
	if err != nil {
		return nil, err
	}
	for i := range evs {
		if i == 1 {
			evs[i].DeviceID = ""
		}
	}
	return evs, nil
}

func (s *emptyDeviceIDStore) MarkAcked(ctx context.Context, ackSeq int64) error {
	return s.inner.MarkAcked(ctx, ackSeq)
}

func (s *emptyDeviceIDStore) AckedSeq(ctx context.Context) (int64, error) {
	return s.inner.AckedSeq(ctx)
}

// TestRunOnSessionRewritesPlaceholderDeviceID verifies Bugbot Finding 2:
// RunOnSession stamps sess.Info().DeviceID onto SyncFrame.DeviceID,
// SyncFrame.BatchID, and rewrites placeholder "hugod-local" and empty
// EventEnvelope.DeviceID values before sending.
func TestRunOnSessionRewritesPlaceholderDeviceID(t *testing.T) {
	t.Parallel()

	const realDeviceID = "01J0000000000000000REALDEV"

	_, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	dbPath := filepath.Join(t.TempDir(), "placeholder_dev.db")
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	// DefaultDeviceID ("hugod-local") matches eventlog.Wire before device linking.
	lg, err := eventlog.New(context.Background(), db, eventlog.Config{
		DeviceID: eventlog.DefaultDeviceID,
		Clock:    clk,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	defer func() { _ = lg.Close() }()

	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
	appendMessagesInTx(t, acctCtx, lg, 3, nil)

	// Confirm SQLite actually holds placeholder "hugod-local".
	stored, err := lg.EventsAfter(acctCtx, 0, 10, 1<<20)
	if err != nil || len(stored) != 3 || stored[0].DeviceID != eventlog.DefaultDeviceID {
		t.Fatalf("expected stored events with %q, got len=%d err=%v dev=%q", eventlog.DefaultDeviceID, len(stored), err, stored[0].DeviceID)
	}

	var (
		frameMu  sync.Mutex
		received []outbox.SyncFrame
		gotFrame = make(chan struct{}, 1)
	)

	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{tunnelclient.Subprotocol},
		})
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()

		ctx := r.Context()
		nonce, err := devices.GenerateNonce()
		if err != nil {
			return
		}
		chPayload, _ := json.Marshal(tunnelclient.HandshakeChallenge{
			Protocol:   tunnelclient.ProtocolVersion,
			Nonce:      base64.RawURLEncoding.EncodeToString(nonce),
			ServerName: "127.0.0.1",
		})
		if err := ws.Write(ctx, websocket.MessageText, chPayload); err != nil {
			return
		}
		_, respBytes, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var chResp tunnelclient.HandshakeResponse
		if err := json.Unmarshal(respBytes, &chResp); err != nil {
			return
		}
		resBytes, _ := json.Marshal(tunnelclient.HandshakeResult{
			OK:        true,
			AccountID: testAcctAcme,
			SessionID: "sess-1",
		})
		if err := ws.Write(ctx, websocket.MessageText, resBytes); err != nil {
			return
		}

		netConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
		ycfg := yamux.DefaultConfig()
		ycfg.EnableKeepAlive = false
		ycfg.LogOutput = io.Discard
		ymx, err := yamux.Client(netConn, ycfg)
		if err != nil {
			return
		}
		defer func() { _ = ymx.Close() }()

		stream, err := ymx.Accept()
		if err != nil {
			return
		}
		defer func() { _ = stream.Close() }()

		dec := json.NewDecoder(stream)
		enc := json.NewEncoder(stream)
		for {
			var f outbox.SyncFrame
			if err := dec.Decode(&f); err != nil {
				return
			}
			frameMu.Lock()
			received = append(received, f)
			frameMu.Unlock()
			var maxSeq int64
			for _, ev := range f.Events {
				if ev.Seq > maxSeq {
					maxSeq = ev.Seq
				}
			}
			if err := enc.Encode(outbox.SyncFrame{Type: outbox.FrameTypeAck, AckSeq: maxSeq}); err != nil {
				return
			}
			select {
			case gotFrame <- struct{}{}:
			default:
			}
		}
	}))
	defer hubSrv.Close()

	// Outbox intentionally configured with placeholder DeviceID ("hugod-local")
	// and wrapped store yielding an empty DeviceID on event 2 to verify both
	// are rewritten to sess.Info().DeviceID.
	ob, err := outbox.New(outbox.Config{
		Store:        &emptyDeviceIDStore{inner: lg},
		DeviceID:     eventlog.DefaultDeviceID,
		Clock:        clk,
		PollInterval: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("outbox.New: %v", err)
	}

	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()

	tc, err := tunnelclient.New(tunnelclient.Config{
		URL:          hubSrv.URL + "/api/v1/tunnel",
		ServerName:   "127.0.0.1",
		DeviceID:     realDeviceID,
		AccountID:    testAcctAcme,
		PrivateKey:   privKey,
		LocalHandler: http.NotFoundHandler(),
		HTTPClient:   hubSrv.Client(),
		OnConnected: func(sessCtx context.Context, sess *tunnelclient.Session) {
			_ = ob.RunOnSession(sessCtx, sess)
		},
	})
	if err != nil {
		t.Fatalf("tunnelclient.New: %v", err)
	}

	tcDone := make(chan error, 1)
	go func() {
		tcDone <- tc.Run(runCtx)
	}()

	select {
	case <-gotFrame:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for RunOnSession frame")
	}

	// Wait briefly for MarkAcked to complete.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if seq, _ := lg.AckedSeq(acctCtx); seq == 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	runCancel()
	<-tcDone

	frameMu.Lock()
	defer frameMu.Unlock()
	if len(received) != 1 {
		t.Fatalf("received frames=%d, want 1", len(received))
	}
	f := received[0]
	if f.DeviceID != realDeviceID {
		t.Fatalf("SyncFrame.DeviceID=%q, want %q", f.DeviceID, realDeviceID)
	}
	wantBatchID := realDeviceID + ":1-3"
	if f.BatchID != wantBatchID {
		t.Fatalf("SyncFrame.BatchID=%q, want %q", f.BatchID, wantBatchID)
	}
	if len(f.Events) != 3 {
		t.Fatalf("SyncFrame.Events len=%d, want 3", len(f.Events))
	}
	for i, ev := range f.Events {
		if ev.DeviceID != realDeviceID {
			t.Fatalf("event[%d].DeviceID=%q, want %q (must rewrite placeholder/empty DeviceID)", i, ev.DeviceID, realDeviceID)
		}
	}
}

// TestWireUploadsLocalBlobsViaHTTPSignedURLBeforeEventSend verifies Bugbot
// Findings 1 & 2 end-to-end through hugod's real Wire composition root:
//   - a.Blobs == nil reads from <DataDir>/blobs via DirBlobSource and uploads
//     through HTTPSignedURLClient -> signed PUT URL strictly before sending events
//   - a.Blobs != nil reads from a.Blobs as LocalBlobSource and NEVER uses a.Blobs
//     as Signer, so blobs still request signed URLs from cloud and PUT before send
//   - Wired outbox rewrites eventlog.Wire's placeholder "hugod-local" DeviceID to
//     the authenticated device ID on SyncFrame and EventEnvelopes.
func TestWireUploadsLocalBlobsViaHTTPSignedURLBeforeEventSend(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		useMemoryBlobs bool
	}{
		{name: "dir_blob_source_when_app_blobs_nil", useMemoryBlobs: false},
		{name: "memory_blobs_local_source_never_used_as_signer", useMemoryBlobs: true},
	}

	for _, tcCase := range cases {
		t.Run(tcCase.name, func(t *testing.T) {
			t.Parallel()

			const (
				realDeviceID = "01J0000000000000000WIREDEV"
				deviceCred   = "test-device-bearer-token"
			)

			_, privKey, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatalf("ed25519.GenerateKey: %v", err)
			}

			blobPayload := []byte("wired-hugod-screenshot-payload-" + tcCase.name)
			sum := sha256.Sum256(blobPayload)
			blobSHA := hex.EncodeToString(sum[:])

			var (
				mu             sync.Mutex
				timeline       []string
				signReqs       int
				gotSignAuth    string
				gotSignIdemp   string
				putBody        []byte
				receivedFrames []outbox.SyncFrame
				syncedCh       = make(chan struct{}, 1)
			)

			var srvURL string
			cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/blobs/uploads":
					var reqBody struct {
						SHA256 string `json:"sha256"`
					}
					_ = json.NewDecoder(r.Body).Decode(&reqBody)
					mu.Lock()
					signReqs++
					gotSignAuth = r.Header.Get("Authorization")
					gotSignIdemp = r.Header.Get("Idempotency-Key")
					timeline = append(timeline, "sign:"+reqBody.SHA256)
					base := srvURL
					mu.Unlock()

					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"exists":     false,
						"upload_url": base + "/signed-put/" + reqBody.SHA256 + "?sig=redacted-token",
						"method":     http.MethodPut,
					})
					return

				case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/signed-put/"):
					sha := strings.TrimPrefix(r.URL.Path, "/signed-put/")
					body, _ := io.ReadAll(r.Body)
					mu.Lock()
					putBody = body
					timeline = append(timeline, "blob_put:"+sha)
					mu.Unlock()
					w.WriteHeader(http.StatusOK)
					return

				case r.URL.Path == "/api/v1/tunnel":
					ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
						Subprotocols: []string{tunnelclient.Subprotocol},
					})
					if err != nil {
						return
					}
					defer func() { _ = ws.CloseNow() }()

					ctx := r.Context()
					nonce, err := devices.GenerateNonce()
					if err != nil {
						return
					}
					chPayload, _ := json.Marshal(tunnelclient.HandshakeChallenge{
						Protocol:   tunnelclient.ProtocolVersion,
						Nonce:      base64.RawURLEncoding.EncodeToString(nonce),
						ServerName: "127.0.0.1",
					})
					if err := ws.Write(ctx, websocket.MessageText, chPayload); err != nil {
						return
					}
					_, respBytes, err := ws.Read(ctx)
					if err != nil {
						return
					}
					var chResp tunnelclient.HandshakeResponse
					if err := json.Unmarshal(respBytes, &chResp); err != nil {
						return
					}
					resBytes, _ := json.Marshal(tunnelclient.HandshakeResult{
						OK:        true,
						AccountID: testAcctAcme,
						SessionID: "wire-sess-1",
					})
					if err := ws.Write(ctx, websocket.MessageText, resBytes); err != nil {
						return
					}

					netConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
					ycfg := yamux.DefaultConfig()
					ycfg.EnableKeepAlive = false
					ycfg.LogOutput = io.Discard
					ymx, err := yamux.Client(netConn, ycfg)
					if err != nil {
						return
					}
					defer func() { _ = ymx.Close() }()

					stream, err := ymx.Accept()
					if err != nil {
						return
					}
					defer func() { _ = stream.Close() }()

					dec := json.NewDecoder(stream)
					enc := json.NewEncoder(stream)
					for {
						var f outbox.SyncFrame
						if err := dec.Decode(&f); err != nil {
							return
						}
						mu.Lock()
						receivedFrames = append(receivedFrames, f)
						var maxSeq int64
						for _, ev := range f.Events {
							timeline = append(timeline, fmt.Sprintf("event_sent:%d", ev.Seq))
							if ev.Seq > maxSeq {
								maxSeq = ev.Seq
							}
						}
						mu.Unlock()
						if err := enc.Encode(outbox.SyncFrame{Type: outbox.FrameTypeAck, AckSeq: maxSeq}); err != nil {
							return
						}
						select {
						case syncedCh <- struct{}{}:
						default:
						}
					}
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer cloudSrv.Close()
			mu.Lock()
			srvURL = cloudSrv.URL
			mu.Unlock()

			dataDir := t.TempDir()
			deviceFileBytes, err := json.Marshal(tunnelclient.DeviceFile{
				DeviceID:   realDeviceID,
				AccountID:  testAcctAcme,
				CloudURL:   cloudSrv.URL,
				ServerName: "127.0.0.1",
			})
			if err != nil {
				t.Fatalf("marshal device.json: %v", err)
			}
			if err := os.WriteFile(filepath.Join(dataDir, tunnelclient.DeviceConfigFile), deviceFileBytes, 0o600); err != nil {
				t.Fatalf("write device.json: %v", err)
			}

			acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
			var appBlobs ports.Blobs
			if tcCase.useMemoryBlobs {
				mb := fakes.NewMemoryBlobs(ports.RealClock{})
				if _, err := mb.Put(acctCtx, bytes.NewReader(blobPayload), "image/png"); err != nil {
					t.Fatalf("MemoryBlobs.Put: %v", err)
				}
				appBlobs = mb
			} else {
				blobsDir := filepath.Join(dataDir, "blobs")
				if err := os.MkdirAll(blobsDir, 0o700); err != nil {
					t.Fatalf("MkdirAll blobs: %v", err)
				}
				if err := os.WriteFile(filepath.Join(blobsDir, blobSHA), blobPayload, 0o600); err != nil {
					t.Fatalf("write local blob file: %v", err)
				}
			}

			secrets := fakes.NewMemorySecrets(map[string]string{
				tunnelclient.DevicePrivateKeySecretRef: base64.StdEncoding.EncodeToString(privKey),
				tunnelclient.DeviceCredentialSecretRef: deviceCred,
				app.InstallTokenSecretRef:              "install-token-test",
			})

			application, err := app.New(context.Background(), app.Config{
				DataDir:          dataDir,
				Env:              "local",
				DisableTelemetry: true,
				Secrets:          secrets,
				Blobs:            appBlobs,
				Logger:           slog.New(slog.DiscardHandler),
				Registrars: []func(*app.App) error{
					eventlog.Wire,
					tunnelclient.Wire,
					outbox.Wire,
				},
			})
			if err != nil {
				t.Fatalf("app.New: %v", err)
			}
			defer func() {
				shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = application.Close(shutCtx)
			}()

			lg := eventlog.FromApp(application)
			if lg == nil {
				t.Fatal("eventlog.FromApp returned nil")
			}
			if outbox.FromApp(application) == nil {
				t.Fatal("outbox.FromApp returned nil")
			}

			// Append an event citing blobSHA into hugod's local SQLite event log
			// (stamped with eventlog.DefaultDeviceID = "hugod-local").
			if _, err := lg.Append(acctCtx, eventlog.AppendRequest{
				BotID:          testBotAtlas,
				ConversationID: testConvID,
				RunID:          testRunID,
				Event: gen.MessageCreatedEvent{
					ID:             "msg_wire_blob",
					ConversationID: testConvID,
					RunID:          testRunID,
					Role:           "assistant",
					Blocks: []gen.EventMessageBlock{
						{Kind: "image", MIMEType: "image/png", Ref: "blob://" + blobSHA},
					},
				},
			}); err != nil {
				t.Fatalf("lg.Append: %v", err)
			}

			select {
			case <-syncedCh:
			case <-time.After(10 * time.Second):
				t.Fatal("timed out waiting for wired outbox to upload blob and sync event")
			}

			// Wait briefly for MarkAcked to persist in SQLite.
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				if seq, _ := lg.AckedSeq(acctCtx); seq == 1 {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if seq, err := lg.AckedSeq(acctCtx); err != nil || seq != 1 {
				t.Fatalf("local eventlog AckedSeq=%d err=%v, want 1", seq, err)
			}

			mu.Lock()
			defer mu.Unlock()
			if signReqs != 1 {
				t.Fatalf("POST /api/v1/blobs/uploads count=%d, want 1 (must use HTTPSignedURLClient, never local a.Blobs)", signReqs)
			}
			if gotSignAuth != "Bearer "+deviceCred {
				t.Fatalf("signed URL Authorization=%q, want Bearer %s", gotSignAuth, deviceCred)
			}
			if gotSignIdemp != "blob-upload:"+blobSHA {
				t.Fatalf("signed URL Idempotency-Key=%q, want blob-upload:%s", gotSignIdemp, blobSHA)
			}
			if !bytes.Equal(putBody, blobPayload) {
				t.Fatalf("uploaded blob payload mismatch: got %d bytes, want %d", len(putBody), len(blobPayload))
			}

			idxOf := func(want string) int {
				for i, v := range timeline {
					if v == want {
						return i
					}
				}
				return -1
			}
			signIdx := idxOf("sign:" + blobSHA)
			putIdx := idxOf("blob_put:" + blobSHA)
			evIdx := idxOf("event_sent:1")
			if !(signIdx >= 0 && putIdx > signIdx && evIdx > putIdx) {
				t.Fatalf("expected sign -> blob_put -> event_sent order, got timeline=%v", timeline)
			}

			if len(receivedFrames) != 1 {
				t.Fatalf("received frames=%d, want 1", len(receivedFrames))
			}
			f := receivedFrames[0]
			if f.DeviceID != realDeviceID {
				t.Fatalf("SyncFrame.DeviceID=%q, want %q", f.DeviceID, realDeviceID)
			}
			if f.BatchID != realDeviceID+":1-1" {
				t.Fatalf("SyncFrame.BatchID=%q, want %q", f.BatchID, realDeviceID+":1-1")
			}
			if len(f.Events) != 1 || f.Events[0].DeviceID != realDeviceID {
				t.Fatalf("EventEnvelope.DeviceID=%q, want %q", f.Events[0].DeviceID, realDeviceID)
			}
		})
	}
}
