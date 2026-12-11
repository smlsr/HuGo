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
	"sync/atomic"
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

	// Applied and rejected commands are both final and cannot transition again.
	if err := cmds.UpdateStatus("acct-acme", "dev-1", 1, ports.CommandStatusPending, nil); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("transitioning applied command: want ErrConflict, got %v", err)
	}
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

func TestMemoryRepoMultiTenantSameIDIsolation(t *testing.T) {
	tx := fakes.NewMemoryTx()
	repo := fakes.NewMemoryRepo(
		func(v versionedItem) string { return v.ID },
		fakes.WithTx[versionedItem](tx),
		fakes.WithVersionCheck(func(v versionedItem) int64 { return v.Version }),
		fakes.WithClone(cloneVersionedItem),
	)

	acmeCtx := ports.WithAccount(context.Background(), "acct-acme")
	globexCtx := ports.WithAccount(context.Background(), "acct-globex")

	// Natural per-account keys (e.g. plugin slug, blob sha, credit balance key)
	// must never collide or leak across tenants.
	const naturalKey = "plugin/github"

	if err := repo.Put(acmeCtx, versionedItem{ID: naturalKey, Name: "acme-plugin", Version: 1}); err != nil {
		t.Fatalf("acme Put: %v", err)
	}
	if err := repo.Put(globexCtx, versionedItem{ID: naturalKey, Name: "globex-plugin", Version: 1}); err != nil {
		t.Fatalf("globex Put with identical key should succeed: %v", err)
	}

	// PutIfVersion(baseVersion=0) on a second tenant with an existing first-tenant ID must succeed.
	const casKey = "credit/default"
	if err := repo.PutIfVersion(acmeCtx, versionedItem{ID: casKey, Name: "acme-v1", Version: 1}, 0); err != nil {
		t.Fatalf("acme PutIfVersion(0): %v", err)
	}
	if err := repo.PutIfVersion(globexCtx, versionedItem{ID: casKey, Name: "globex-v1", Version: 1}, 0); err != nil {
		t.Fatalf("globex PutIfVersion(0) with identical key should succeed: %v", err)
	}
	if err := repo.PutIfVersion(globexCtx, versionedItem{ID: casKey, Name: "globex-v2", Version: 2}, 1); err != nil {
		t.Fatalf("globex PutIfVersion(1): %v", err)
	}

	gotAcme, err := repo.Get(acmeCtx, casKey)
	if err != nil || gotAcme.Name != "acme-v1" || gotAcme.Version != 1 {
		t.Fatalf("acme Get corrupted: got=%+v err=%v", gotAcme, err)
	}
	gotGlobex, err := repo.Get(globexCtx, casKey)
	if err != nil || gotGlobex.Name != "globex-v2" || gotGlobex.Version != 2 {
		t.Fatalf("globex Get mismatch: got=%+v err=%v", gotGlobex, err)
	}

	acmePage, err := repo.List(acmeCtx, ports.ListOpts{})
	if err != nil || len(acmePage.Items) != 2 {
		t.Fatalf("acme List count: want 2, got %d err=%v", len(acmePage.Items), err)
	}
	globexPage, err := repo.List(globexCtx, ports.ListOpts{})
	if err != nil || len(globexPage.Items) != 2 {
		t.Fatalf("globex List count: want 2, got %d err=%v", len(globexPage.Items), err)
	}

	// Deleting globex's copy must leave acme's copy untouched.
	if err := repo.Delete(globexCtx, naturalKey); err != nil {
		t.Fatalf("globex Delete: %v", err)
	}
	if _, err := repo.Get(globexCtx, naturalKey); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get after Delete: want ErrNotFound, got %v", err)
	}
	stillAcme, err := repo.Get(acmeCtx, naturalKey)
	if err != nil || stillAcme.Name != "acme-plugin" {
		t.Fatalf("acme row affected by globex Delete: got=%+v err=%v", stillAcme, err)
	}
	if repo.Count("acct-acme") != 2 || repo.Count("acct-globex") != 1 {
		t.Fatalf("unexpected counts: acme=%d globex=%d", repo.Count("acct-acme"), repo.Count("acct-globex"))
	}
}

func TestMemoryFireClaimerAndBalanceLedgerTxRollback(t *testing.T) {
	tx := fakes.NewMemoryTx()
	claimer := fakes.NewMemoryFireClaimer(
		func(v versionedItem) string { return v.ID },
		fakes.WithFireTx[versionedItem](tx),
		fakes.WithFireClone(cloneVersionedItem),
	)
	ledger := fakes.NewMemoryBalanceLedger(
		fakes.WithLedgerTx(tx),
		fakes.WithInitialBalances(map[string]int64{"acct-acme": 1000}),
	)

	ctx := ports.WithAccount(context.Background(), "acct-acme")

	// Combined panic rollback across both FireClaimer and BalanceLedger.
	panicked := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		_ = tx.InTx(ctx, func(txCtx context.Context) error {
			won, err := claimer.ClaimFire(txCtx, versionedItem{ID: "fire-panic", Name: "run-1"})
			if err != nil || !won {
				t.Errorf("ClaimFire inside tx failed: won=%v err=%v", won, err)
			}
			if err := ledger.Reserve(txCtx, 400); err != nil {
				t.Errorf("Reserve inside tx failed: %v", err)
			}
			panic("crash mid-tx")
		})
	}()
	if !panicked {
		t.Fatalf("expected panic propagation")
	}
	if _, ok := claimer.Get("acct-acme", "fire-panic"); ok {
		t.Fatalf("fire claim leaked after panic rollback")
	}
	if claimer.Count("acct-acme") != 0 {
		t.Fatalf("claimer Count: want 0, got %d", claimer.Count("acct-acme"))
	}
	bal, res, avail := ledger.Balance("acct-acme")
	if bal != 1000 || res != 0 || avail != 1000 {
		t.Fatalf("ledger balance leaked after panic rollback: bal=%d res=%d avail=%d", bal, res, avail)
	}

	// Credit and successful claim commit together.
	if err := tx.InTx(ctx, func(txCtx context.Context) error {
		if err := ledger.Credit(txCtx, 500); err != nil {
			return err
		}
		won, err := claimer.ClaimFire(txCtx, versionedItem{ID: "fire-ok", Name: "run-ok"})
		if err != nil || !won {
			return errors.New("expected claim win")
		}
		return nil
	}); err != nil {
		t.Fatalf("commit tx: %v", err)
	}
	if got, ok := claimer.Get("acct-acme", "fire-ok"); !ok || got.Name != "run-ok" {
		t.Fatalf("committed fire claim missing: got=%+v ok=%v", got, ok)
	}
	bal, res, avail = ledger.Balance("acct-acme")
	if bal != 1500 || res != 0 || avail != 1500 {
		t.Fatalf("unexpected ledger balance after Credit: bal=%d res=%d avail=%d", bal, res, avail)
	}
}

func TestMemoryAppliersConcurrentDrainAndTerminalStatus(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	cmds := fakes.NewMemoryCommands(clk)
	appliers := fakes.NewMemoryAppliers()

	ctx := ports.WithAccount(context.Background(), "acct-acme")
	const totalCmds = 20

	var mu sync.Mutex
	var execOrder []int64
	execCounts := make(map[int64]int)
	var transientFailOnce atomic.Bool
	transientFailOnce.Store(true)

	if err := appliers.Register("bot.step", func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		// Simulate work so concurrent Drain callers contend heavily on the same device.
		time.Sleep(time.Millisecond)
		if cmd.CSeq == 5 && transientFailOnce.CompareAndSwap(true, false) {
			return ports.CommandResult{}, errors.New("transient failure on cseq 5")
		}
		mu.Lock()
		execOrder = append(execOrder, cmd.CSeq)
		execCounts[cmd.CSeq]++
		mu.Unlock()
		if cmd.CSeq%7 == 0 {
			return ports.CommandResult{Rejected: true, Reason: "business rule"}, nil
		}
		return ports.CommandResult{Data: json.RawMessage(`{"applied":true}`)}, nil
	}); err != nil {
		t.Fatalf("Register bot.step: %v", err)
	}

	for i := 1; i <= totalCmds; i++ {
		if _, err := cmds.Enqueue(ctx, "dev-race", "bot.step", json.RawMessage(fmt.Sprintf(`{"n":%d}`, i))); err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
	}

	const drainers = 8
	start := make(chan struct{})
	var totalProcessed atomic.Int32
	var wg sync.WaitGroup
	wg.Add(drainers)
	for i := 0; i < drainers; i++ {
		go func() {
			defer wg.Done()
			<-start
			// Retry once if this goroutine hit the single injected transient error on CSeq 5.
			for attempt := 0; attempt < 2; attempt++ {
				processed, err := appliers.Drain(ctx, cmds, "dev-race")
				totalProcessed.Add(int32(len(processed)))
				if err == nil {
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()

	// Drain once more to ensure all commands finished cleanly.
	extra, err := appliers.Drain(ctx, cmds, "dev-race")
	if err != nil {
		t.Fatalf("final Drain: %v", err)
	}
	totalProcessed.Add(int32(len(extra)))

	if totalProcessed.Load() != totalCmds {
		t.Fatalf("total processed commands across concurrent drainers: want %d, got %d", totalCmds, totalProcessed.Load())
	}

	mu.Lock()
	if len(execOrder) != totalCmds {
		t.Fatalf("execution count: want %d, got %d", totalCmds, len(execOrder))
	}
	for i := int64(1); i <= totalCmds; i++ {
		if execCounts[i] != 1 {
			t.Fatalf("CSeq %d executed %d times (want exactly 1)", i, execCounts[i])
		}
		if execOrder[i-1] != i {
			t.Fatalf("strict CSeq order violated at index %d: got %d (order=%v)", i-1, execOrder[i-1], execOrder)
		}
	}
	mu.Unlock()

	// Verify all commands reached terminal state and cannot be reverted.
	for _, cmd := range cmds.List("acct-acme", "dev-race") {
		wantStatus := ports.CommandStatusApplied
		if cmd.CSeq%7 == 0 {
			wantStatus = ports.CommandStatusRejected
		}
		if cmd.Status != wantStatus {
			t.Fatalf("CSeq %d final status: want %q, got %q", cmd.CSeq, wantStatus, cmd.Status)
		}
		if err := cmds.UpdateStatus("acct-acme", "dev-race", cmd.CSeq, ports.CommandStatusPending, nil); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("reverting terminal CSeq %d (%q): want ErrConflict, got %v", cmd.CSeq, cmd.Status, err)
		}
	}
}
