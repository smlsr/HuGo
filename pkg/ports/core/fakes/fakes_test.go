package fakes_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type versionedItem struct {
	ID      string
	Name    string
	Tags    []string
	Version int64
}

func cloneVersionedItem(v versionedItem) versionedItem {
	cp := v
	if v.Tags != nil {
		cp.Tags = append([]string(nil), v.Tags...)
	}
	return cp
}

func TestFakeClockControlAndWaiters(t *testing.T) {
	clk := fakes.NewFakeClock(time.Time{})
	if clk.Now().IsZero() {
		t.Fatalf("zero start should fall back to non-zero UTC time")
	}

	base := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	clk.Set(base)
	if !clk.Now().Equal(base) {
		t.Fatalf("Set failed: got %v", clk.Now())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var firedOrder []string
	var mu sync.Mutex
	done := make(chan struct{}, 2)

	go func() {
		<-clk.After(30 * time.Second)
		mu.Lock()
		firedOrder = append(firedOrder, "30s")
		mu.Unlock()
		done <- struct{}{}
	}()
	go func() {
		<-clk.After(15 * time.Second)
		mu.Lock()
		firedOrder = append(firedOrder, "15s")
		mu.Unlock()
		done <- struct{}{}
	}()

	if err := clk.WaitForWaiters(ctx, 2); err != nil {
		t.Fatalf("WaitForWaiters(2): %v", err)
	}
	if clk.WaiterCount() != 2 {
		t.Fatalf("WaiterCount: want 2, got %d", clk.WaiterCount())
	}

	clk.Advance(15 * time.Second)
	<-done
	if clk.WaiterCount() != 1 {
		t.Fatalf("WaiterCount after +15s: want 1, got %d", clk.WaiterCount())
	}

	clk.Advance(15 * time.Second)
	<-done
	if clk.WaiterCount() != 0 {
		t.Fatalf("WaiterCount after +30s: want 0, got %d", clk.WaiterCount())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(firedOrder) != 2 || firedOrder[0] != "15s" || firedOrder[1] != "30s" {
		t.Fatalf("unexpected firing order: %v", firedOrder)
	}
}

func TestMemoryTxNestedSavepointPanicAndMultiRepoRollback(t *testing.T) {
	tx := fakes.NewMemoryTx()
	repoA := fakes.NewMemoryRepo(
		func(v versionedItem) string { return v.ID },
		fakes.WithTx[versionedItem](tx),
		fakes.WithVersionCheck(func(v versionedItem) int64 { return v.Version }),
		fakes.WithClone(cloneVersionedItem),
	)
	repoB := fakes.NewMemoryRepo(
		func(v versionedItem) string { return v.ID },
		fakes.WithTx[versionedItem](tx),
		fakes.WithClone(cloneVersionedItem),
	)

	ctx := ports.WithAccount(context.Background(), "acct-1")

	// Multi-repo atomic rollback when second repo write fails transaction.
	errBoom := errors.New("boom")
	err := tx.InTx(ctx, func(txCtx context.Context) error {
		if err := repoA.Put(txCtx, versionedItem{ID: "a1", Name: "alpha", Version: 1}); err != nil {
			return err
		}
		if err := repoB.Put(txCtx, versionedItem{ID: "b1", Name: "beta", Version: 1}); err != nil {
			return err
		}
		return errBoom
	})
	if !errors.Is(err, errBoom) {
		t.Fatalf("expected boom, got %v", err)
	}
	if repoA.Count("acct-1") != 0 || repoB.Count("acct-1") != 0 {
		t.Fatalf("expected both repos rolled back: A=%d B=%d", repoA.Count("acct-1"), repoB.Count("acct-1"))
	}

	// Nested savepoint: inner error rolls back inner writes while outer commits.
	err = tx.InTx(ctx, func(outerCtx context.Context) error {
		if err := repoA.Put(outerCtx, versionedItem{ID: "a1", Name: "outer", Version: 1}); err != nil {
			return err
		}
		innerErr := tx.InTx(outerCtx, func(innerCtx context.Context) error {
			if err := repoB.Put(innerCtx, versionedItem{ID: "b1", Name: "inner", Version: 1}); err != nil {
				return err
			}
			return errors.New("rollback savepoint")
		})
		if innerErr == nil {
			t.Fatalf("expected inner error")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("outer commit failed: %v", err)
	}
	if repoA.Count("acct-1") != 1 || repoB.Count("acct-1") != 0 {
		t.Fatalf("nested savepoint state wrong: A=%d B=%d", repoA.Count("acct-1"), repoB.Count("acct-1"))
	}

	// Panic inside InTx rolls back and re-panics.
	panicked := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		_ = tx.InTx(ctx, func(txCtx context.Context) error {
			_ = repoB.Put(txCtx, versionedItem{ID: "b2", Name: "panic", Version: 1})
			panic("unexpected crash")
		})
	}()
	if !panicked {
		t.Fatalf("expected panic to propagate")
	}
	if repoB.Count("acct-1") != 0 {
		t.Fatalf("panic rollback failed: repoB count=%d", repoB.Count("acct-1"))
	}

	// Optimistic concurrency via PutIfVersion and clone isolation.
	orig := versionedItem{ID: "v1", Name: "rev1", Tags: []string{"t1"}, Version: 1}
	if err := repoA.PutIfVersion(ctx, orig, 0); err != nil {
		t.Fatalf("initial PutIfVersion(base=0): %v", err)
	}
	orig.Tags[0] = "mutated-outside"
	got, err := repoA.Get(ctx, "v1")
	if err != nil || got.Tags[0] != "t1" {
		t.Fatalf("clone isolation violated: got=%+v err=%v", got, err)
	}
	if err := repoA.PutIfVersion(ctx, versionedItem{ID: "v1", Name: "stale", Version: 2}, 0); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("stale PutIfVersion: want ErrConflict, got %v", err)
	}
	if err := repoA.PutIfVersion(ctx, versionedItem{ID: "v1", Name: "rev2", Version: 2}, 1); err != nil {
		t.Fatalf("valid PutIfVersion(base=1): %v", err)
	}
	if _, err := repoA.List(ctx, ports.ListOpts{Cursor: "!!!not-base64!!!"}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("malformed cursor: want ErrInvalidInput, got %v", err)
	}
}

func TestMemorySecretsHelpersAndBlobsVerifiedUpload(t *testing.T) {
	sec := fakes.NewMemorySecrets(map[string]string{
		"env:API_KEY":   "secret-value-xyz",
		"gsm:DB_PASS":   "secret-pass-abc",
		"invalid:entry": "ignored",
	})
	keys := sec.Keys()
	if len(keys) != 2 || keys[0] != "env:API_KEY" || keys[1] != "gsm:DB_PASS" {
		t.Fatalf("unexpected Keys(): %v", keys)
	}
	sec.Delete("env:API_KEY")
	if _, err := sec.Get(context.Background(), "env:API_KEY"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after Delete, got %v", err)
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC))
	blobs := fakes.NewMemoryBlobs(clk, fakes.WithBlobBaseURL("https://gcs.fake.test/upload"))
	ctx := ports.WithAccount(context.Background(), "acct-acme")

	body := []byte("verified screenshot bytes")
	sum := sha256.Sum256(body)
	goodSHA := hex.EncodeToString(sum[:])
	wrongSHA := hex.EncodeToString(sha256.New().Sum(nil))

	if _, err := blobs.PutVerified(ctx, wrongSHA, bytes.NewReader(body), "image/png"); !errors.Is(err, ports.ErrDigestMismatch) {
		t.Fatalf("PutVerified wrong digest: want ErrDigestMismatch, got %v", err)
	}
	signed, err := blobs.SignedUploadURL(ctx, ports.SignedUploadRequest{
		SHA256:      goodSHA,
		Size:        int64(len(body)),
		ContentType: "image/png",
		TTL:         5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("SignedUploadURL: %v", err)
	}
	if !signed.ExpiresAt.Equal(clk.Now().Add(5 * time.Minute)) {
		t.Fatalf("SignedUploadURL ExpiresAt mismatch: want %v, got %v", clk.Now().Add(5*time.Minute), signed.ExpiresAt)
	}
	info, err := blobs.PutVerified(ctx, goodSHA, bytes.NewReader(body), "image/png")
	if err != nil || info.SHA256 != goodSHA {
		t.Fatalf("PutVerified good digest: info=%+v err=%v", info, err)
	}
}

func TestMemoryCommandsDrainAndFinalRejection(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
	cmds := fakes.NewMemoryCommands(clk)
	appliers := fakes.NewMemoryAppliers()

	ctx := ports.WithAccount(context.Background(), "acct-acme")

	var appliedOrder []int64
	if err := appliers.Register("bot.update", func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		appliedOrder = append(appliedOrder, cmd.CSeq)
		return ports.CommandResult{Data: json.RawMessage(`{"ok":true}`)}, nil
	}); err != nil {
		t.Fatalf("Register bot.update: %v", err)
	}
	if err := appliers.Register("routine.update", func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		appliedOrder = append(appliedOrder, cmd.CSeq)
		return ports.CommandResult{Rejected: true, Reason: "routine deleted"}, nil
	}); err != nil {
		t.Fatalf("Register routine.update: %v", err)
	}

	if _, err := cmds.Enqueue(ctx, "dev-1", "bot.update", json.RawMessage(`{"bad":`)); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("invalid JSON payload: want ErrInvalidInput, got %v", err)
	}
	_, err := cmds.Enqueue(ctx, "dev-1", "bot.update", json.RawMessage(`{"step":1}`))
	if err != nil {
		t.Fatalf("Enqueue 1: %v", err)
	}
	_, err = cmds.Enqueue(ctx, "dev-1", "routine.update", json.RawMessage(`{"routine":"deleted"}`))
	if err != nil {
		t.Fatalf("Enqueue 2: %v", err)
	}
	_, err = cmds.Enqueue(ctx, "dev-1", "bot.update", json.RawMessage(`{"step":3}`))
	if err != nil {
		t.Fatalf("Enqueue 3: %v", err)
	}

	processed, err := appliers.Drain(ctx, cmds, "dev-1")
	if err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if len(processed) != 3 {
		t.Fatalf("processed count: want 3, got %d", len(processed))
	}
	if appliedOrder[0] != 1 || appliedOrder[1] != 2 || appliedOrder[2] != 3 {
		t.Fatalf("commands applied out of CSeq order: %v", appliedOrder)
	}
	if processed[0].Status != ports.CommandStatusApplied ||
		processed[1].Status != ports.CommandStatusRejected ||
		processed[2].Status != ports.CommandStatusApplied {
		t.Fatalf("unexpected statuses: %+v", processed)
	}

	// Rejected commands are final and cannot transition again.
	if err := cmds.UpdateStatus("acct-acme", "dev-1", 2, ports.CommandStatusPending, nil); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("transitioning rejected command: want ErrConflict, got %v", err)
	}

	// Second drain does not retry applied or rejected commands.
	again, err := appliers.Drain(ctx, cmds, "dev-1")
	if err != nil || len(again) != 0 {
		t.Fatalf("second Drain should process 0 commands, got %d err=%v", len(again), err)
	}

	// Unknown command returns ErrUnknownCommand.
	if _, err := appliers.Apply(ctx, ports.Command{Type: "unknown.op"}); !errors.Is(err, ports.ErrUnknownCommand) {
		t.Fatalf("Apply unknown: want ErrUnknownCommand, got %v", err)
	}
}

func TestMemoryBusAndForwarderConcurrency(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk, fakes.WithBusBuffer(64))

	ctx := context.Background()
	const workers = 8
	const msgsPerWorker = 10

	sub, err := bus.Subscribe(ctx, "concurrent.topic")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if bus.SubscriberCount("concurrent.topic") != 1 {
		t.Fatalf("SubscriberCount: want 1, got %d", bus.SubscriberCount("concurrent.topic"))
	}

	var recvWG sync.WaitGroup
	recvWG.Add(1)
	received := 0
	go func() {
		defer recvWG.Done()
		for range sub.Messages() {
			received++
			if received == workers*msgsPerWorker {
				_ = sub.Unsubscribe()
			}
		}
	}()

	var pubWG sync.WaitGroup
	for w := 0; w < workers; w++ {
		pubWG.Add(1)
		go func(id int) {
			defer pubWG.Done()
			for i := 0; i < msgsPerWorker; i++ {
				if err := bus.Publish(ctx, "concurrent.topic", []byte(fmt.Sprintf("w%d-%d", id, i))); err != nil {
					t.Errorf("Publish: %v", err)
				}
			}
		}(w)
	}

	pubWG.Wait()
	recvWG.Wait()

	if received != workers*msgsPerWorker {
		t.Fatalf("received count: want %d, got %d", workers*msgsPerWorker, received)
	}
	if got := len(bus.Published("concurrent.topic")); got != workers*msgsPerWorker {
		t.Fatalf("Published history count: want %d, got %d", workers*msgsPerWorker, got)
	}
	if bus.SubscriberCount("concurrent.topic") != 0 {
		t.Fatalf("SubscriberCount after unsubscribe: want 0, got %d", bus.SubscriberCount("concurrent.topic"))
	}

	// FakeForwarder recording and offline toggle.
	fwd := fakes.NewFakeForwarder()
	fwd.RegisterDevice("dev-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", nil)
	req.Header.Set("X-Test", "yes")
	rec := httptest.NewRecorder()
	if err := fwd.Forward(rec, req, "dev-1"); err != nil {
		t.Fatalf("Forward dev-1: %v", err)
	}
	if len(fwd.Recorded()) != 1 || fwd.Recorded()[0].Header.Get("X-Test") != "yes" {
		t.Fatalf("unexpected Recorded(): %+v", fwd.Recorded())
	}
	fwd.UnregisterDevice("dev-1")
	if err := fwd.Forward(httptest.NewRecorder(), req, "dev-1"); !errors.Is(err, ports.ErrBotOffline) {
		t.Fatalf("Forward after UnregisterDevice: want ErrBotOffline, got %v", err)
	}
}
