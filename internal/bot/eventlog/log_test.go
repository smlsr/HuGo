// Acceptance tests for RUN-EVENTS (Bot event log: append, sequence and local fan-out).
package eventlog_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J00000000000000000GLOBEX"
	botAtlas   = "01J000000000000000000ATLAS"
	botNova    = "01J0000000000000000000NOVA"
	convOne    = "01J000000000000000000CONV1"
	convTwo    = "01J000000000000000000CONV2"
	runOne     = "01J0000000000000000000RUN1"
	runTwo     = "01J0000000000000000000RUN2"
)

func openTestFileSQLite(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "eventlog.db")
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func openTestBotStore(t *testing.T) *app.SQLiteStore {
	t.Helper()
	st, err := app.OpenSQLiteStore(context.Background(), ":memory:", nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func int32Ptr(v int32) *int32 { return &v }
func int64Ptr(v int64) *int64 { return &v }
func discardLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

type unknownEvent struct{}

func (unknownEvent) Type() string { return "not.a.registered.event" }

// TestAC1_ConcurrentAppendsMonotonicGaplessSeq validates AC-1:
// Given 1,000 concurrent appends, when they finish, then seq values are 1 to 1,000
// with no gap or duplicate — plus transaction atomicity, fence stamping, and delta folding.
func TestAC1_ConcurrentAppendsMonotonicGaplessSeq(t *testing.T) {
	t.Run("1000_concurrent_appends_file_wal", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		db := openTestFileSQLite(t)
		lg, err := eventlog.New(ctx, db, eventlog.Config{DeviceID: "dev-ac1", Logger: discardLogger()})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}
		defer func() { _ = lg.Close() }()

		const total = 1000
		seqs := make([]int64, total)
		errs := make([]error, total)

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(total)
		for i := range total {
			go func(idx int) {
				defer wg.Done()
				<-start
				env, err := lg.Append(ctx, eventlog.AppendRequest{
					BotID:          botAtlas,
					ConversationID: convOne,
					Event: gen.ToolStartedEvent{
						CallID:   fmt.Sprintf("call-%04d", idx),
						Tool:     "fs_read",
						Kind:     "read",
						Summary:  "Read workspace file",
						Decision: "allow",
					},
				})
				if err != nil {
					errs[idx] = err
					return
				}
				seqs[idx] = env.Seq
			}(i)
		}
		close(start)
		wg.Wait()

		seen := make([]bool, total+1)
		for i := range total {
			if errs[i] != nil {
				t.Fatalf("append[%d] failed: %v", i, errs[i])
			}
			s := seqs[i]
			if s < 1 || s > total {
				t.Fatalf("append[%d] seq=%d out of [1,%d]", i, s, total)
			}
			if seen[s] {
				t.Fatalf("duplicate seq %d detected", s)
			}
			seen[s] = true
		}
		for s := 1; s <= total; s++ {
			if !seen[s] {
				t.Fatalf("missing seq %d (gap detected)", s)
			}
		}

		// Verify persisted order in SQLite matches 1..1000 cleanly.
		listed, err := lg.ListAfter(ctx, eventlog.ListFilter{SinceSeq: 0, Limit: total + 50})
		if err != nil {
			t.Fatalf("ListAfter: %v", err)
		}
		if len(listed) != total {
			t.Fatalf("persisted count=%d want %d", len(listed), total)
		}
		for i, env := range listed {
			want := int64(i + 1)
			if env.Seq != want {
				t.Fatalf("listed[%d].Seq=%d want %d", i, env.Seq, want)
			}
			if env.DeviceID != "dev-ac1" || env.AccountID != acctAcme {
				t.Fatalf("unexpected envelope identity: %+v", env)
			}
		}
	})

	t.Run("1000_concurrent_appends_hugod_sqlite_store", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		st := openTestBotStore(t)
		lg, err := eventlog.New(ctx, st.DB(), eventlog.Config{DeviceID: "dev-mem", Logger: discardLogger()})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}
		defer func() { _ = lg.Close() }()

		const total = 1000
		seen := make(map[int64]struct{}, total)
		var mu sync.Mutex
		var wg sync.WaitGroup
		wg.Add(total)
		for i := range total {
			go func(idx int) {
				defer wg.Done()
				env, err := lg.Append(ctx, eventlog.AppendRequest{
					BotID: botAtlas,
					Event: gen.MemoryChangedEvent{
						Path: "notes.md",
						Rev:  int64(idx + 1),
					},
				})
				if err != nil {
					t.Errorf("append[%d]: %v", idx, err)
					return
				}
				mu.Lock()
				seen[env.Seq] = struct{}{}
				mu.Unlock()
			}(i)
		}
		wg.Wait()

		if len(seen) != total {
			t.Fatalf("unique seqs=%d want %d", len(seen), total)
		}
		for s := int64(1); s <= total; s++ {
			if _, ok := seen[s]; !ok {
				t.Fatalf("missing seq %d", s)
			}
		}
	})

	t.Run("tx_rollback_leaves_no_seq_gap_and_no_phantom_fanout", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		st := openTestBotStore(t)
		lg, err := eventlog.New(ctx, st.DB(), eventlog.Config{DeviceID: "dev-tx"})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}
		defer func() { _ = lg.Close() }()

		sub, err := lg.Subscribe(ctx, eventlog.Filter{BotID: botAtlas, SinceSeq: 0})
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		defer func() { _ = sub.Close() }()

		e1, err := lg.Append(ctx, eventlog.AppendRequest{
			BotID: botAtlas,
			Event: gen.RunStartedEvent{RunID: runOne, Status: "running"},
		})
		if err != nil || e1.Seq != 1 {
			t.Fatalf("first append: env=%+v err=%v", e1, err)
		}

		// Failing transaction must roll back seq allocation and suppress fan-out.
		boom := errors.New("simulated tx failure")
		err = lg.InTx(ctx, func(txCtx context.Context) error {
			eRolled, aerr := lg.Append(txCtx, eventlog.AppendRequest{
				BotID: botAtlas,
				Event: gen.RunFailedEvent{RunID: runOne, Status: "failed", ErrorCode: "x", ErrorMessage: "y"},
			})
			if aerr != nil {
				return aerr
			}
			if eRolled.Seq != 2 {
				t.Errorf("uncommitted seq=%d want 2", eRolled.Seq)
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("InTx err=%v want %v", err, boom)
		}

		// Nested InTx rollback inside a committed outer InTx must also keep seq gapless.
		err = lg.InTx(ctx, func(outerCtx context.Context) error {
			if _, aerr := lg.Append(outerCtx, eventlog.AppendRequest{
				BotID: botAtlas,
				Event: gen.RunFinishedEvent{
					RunID:  runOne,
					Status: "done",
					Usage:  gen.EventRunUsage{InputTokens: 10, OutputTokens: 5},
				},
			}); aerr != nil {
				return aerr
			}
			innerErr := lg.InTx(outerCtx, func(innerCtx context.Context) error {
				if _, aerr := lg.Append(innerCtx, eventlog.AppendRequest{
					BotID: botAtlas,
					Event: gen.RunCancelledEvent{RunID: runTwo, Status: "cancelled"},
				}); aerr != nil {
					return aerr
				}
				return boom
			})
			if !errors.Is(innerErr, boom) {
				t.Errorf("inner InTx err=%v want boom", innerErr)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("outer InTx failed: %v", err)
		}

		e3, err := lg.Append(ctx, eventlog.AppendRequest{
			BotID: botAtlas,
			Event: gen.RunStartedEvent{RunID: runTwo, Status: "running"},
		})
		if err != nil {
			t.Fatalf("append after nested rollback: %v", err)
		}
		if e3.Seq != 3 {
			t.Fatalf("post-rollback seq=%d want 3 (gapless)", e3.Seq)
		}

		// Subscriber must see exactly seq 1, 2, 3 (no phantom rolled-back events).
		for want := int64(1); want <= 3; want++ {
			select {
			case got := <-sub.Events():
				if got.Seq != want {
					t.Fatalf("sub got seq=%d want %d (type=%s)", got.Seq, want, got.Type)
				}
				if got.Type == string(gen.EventTypeRunFailed) || got.Type == string(gen.EventTypeRunCancelled) {
					t.Fatalf("received rolled-back phantom event: %+v", got)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for seq %d", want)
			}
		}
	})

	t.Run("external_sql_tx_with_post_commit_flush", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		db := openTestFileSQLite(t)
		lg, err := eventlog.New(ctx, db, eventlog.Config{DeviceID: "dev-ext"})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}
		defer func() { _ = lg.Close() }()

		sub, err := lg.Subscribe(ctx, eventlog.Filter{BotID: botAtlas, SinceSeq: 0})
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		defer func() { _ = sub.Close() }()

		sqlTx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("BeginTx: %v", err)
		}
		txCtx, flush := eventlog.WithTx(ctx, sqlTx)
		env, err := lg.Append(txCtx, eventlog.AppendRequest{
			BotID: botAtlas,
			Event: gen.RunStartedEvent{RunID: runOne, Status: "running"},
		})
		if err != nil {
			_ = sqlTx.Rollback()
			t.Fatalf("Append inside external tx: %v", err)
		}
		if env.Seq != 1 {
			t.Fatalf("external tx seq=%d want 1", env.Seq)
		}

		// Fan-out must not fire before Commit + flush.
		select {
		case got := <-sub.Events():
			t.Fatalf("unexpected pre-commit fan-out event: %+v", got)
		case <-time.After(50 * time.Millisecond):
		}

		if err := sqlTx.Commit(); err != nil {
			t.Fatalf("sqlTx.Commit: %v", err)
		}
		flush()

		select {
		case got := <-sub.Events():
			if got.Seq != 1 {
				t.Fatalf("post-commit seq=%d want 1", got.Seq)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for flushed external tx event")
		}
	})

	t.Run("fence_stamping_and_stale_fence_rejection", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		st := openTestBotStore(t)
		lg, err := eventlog.New(ctx, st.DB(), eventlog.Config{DeviceID: "dev-fence", DefaultFence: 1})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}
		defer func() { _ = lg.Close() }()

		env1, err := lg.Append(ctx, eventlog.AppendRequest{
			BotID: botAtlas,
			Event: gen.RunStartedEvent{RunID: runOne, Status: "running"},
		})
		if err != nil {
			t.Fatalf("Append default fence: %v", err)
		}
		if env1.Fence != 1 {
			t.Fatalf("env1.Fence=%d want 1", env1.Fence)
		}

		if err := lg.SetFence(ctx, botAtlas, 4); err != nil {
			t.Fatalf("SetFence(4): %v", err)
		}
		cur, err := lg.CurrentFence(ctx, botAtlas)
		if err != nil || cur != 4 {
			t.Fatalf("CurrentFence=%d err=%v want 4", cur, err)
		}

		env2, err := lg.Append(ctx, eventlog.AppendRequest{
			BotID: botAtlas,
			Event: gen.RunFinishedEvent{
				RunID:  runOne,
				Status: "done",
				Usage:  gen.EventRunUsage{InputTokens: 1, OutputTokens: 1},
			},
		})
		if err != nil {
			t.Fatalf("Append stamped fence 4: %v", err)
		}
		if env2.Fence != 4 {
			t.Fatalf("env2.Fence=%d want 4", env2.Fence)
		}

		// Stale explicit fence must fail with ErrStaleFence (wrapping ports.ErrConflict).
		_, err = lg.Append(ctx, eventlog.AppendRequest{
			BotID: botAtlas,
			Fence: int64Ptr(3),
			Event: gen.RunStartedEvent{RunID: runTwo, Status: "running"},
		})
		if !errors.Is(err, eventlog.ErrStaleFence) || !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("stale explicit fence err=%v want ErrStaleFence/ErrConflict", err)
		}

		// Regressing SetFence must fail with ErrStaleFence; negative fence returns ErrInvalidInput.
		if err := lg.SetFence(ctx, botAtlas, 2); !errors.Is(err, eventlog.ErrStaleFence) {
			t.Fatalf("regress SetFence err=%v want ErrStaleFence", err)
		}
		if err := lg.SetFence(ctx, botAtlas, -1); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("negative SetFence err=%v want ErrInvalidInput", err)
		}
	})

	t.Run("delta_folding_into_final_message", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		st := openTestBotStore(t)
		lg, err := eventlog.New(ctx, st.DB(), eventlog.Config{DeviceID: "dev-fold"})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}
		defer func() { _ = lg.Close() }()

		deltas := []gen.RunDeltaEvent{
			{RunID: runOne, Status: "running", Kind: "thinking", BlockIndex: int32Ptr(0), Text: "Plan: "},
			{RunID: runOne, Status: "running", Kind: "thinking", BlockIndex: int32Ptr(0), Text: "export CSV."},
			{RunID: runOne, Status: "running", Kind: "text", BlockIndex: int32Ptr(1), Text: "Exported "},
			{RunID: runOne, Status: "running", Kind: "text", BlockIndex: int32Ptr(1), Text: "report."},
			{RunID: runOne, Status: "running", Kind: "tool_call_start", BlockIndex: int32Ptr(2), ToolCallID: "call-01", ToolName: "crm_export"},
			{RunID: runOne, Status: "running", Kind: "tool_call_args", BlockIndex: int32Ptr(2), ToolCallID: "call-01", ArgumentsDelta: `{"api_key":"sk-live-secret-99999"}`},
			{RunID: runOne, Status: "running", Kind: "tool_call_end", BlockIndex: int32Ptr(2), ToolCallID: "call-01"},
			{RunID: runOne, Status: "running", Kind: "usage", Usage: &gen.EventRunUsage{InputTokens: 100, OutputTokens: 20}},
		}
		for _, d := range deltas {
			if _, err := lg.Append(ctx, eventlog.AppendRequest{
				BotID:          botAtlas,
				ConversationID: convOne,
				Event:          d,
			}); err != nil {
				t.Fatalf("append delta: %v", err)
			}
		}

		// A user message must NOT consume the assistant's pending deltas.
		if _, err := lg.Append(ctx, eventlog.AppendRequest{
			BotID:          botAtlas,
			ConversationID: convOne,
			RunID:          runOne,
			Event: gen.MessageCreatedEvent{
				ID:     "msg-user-1",
				Role:   "user",
				Blocks: []gen.EventMessageBlock{{Kind: "text", Text: "Go ahead"}},
			},
		}); err != nil {
			t.Fatalf("append user message: %v", err)
		}

		// Assistant message.created with empty Blocks folds all un-folded run.delta rows.
		finalEnv, err := lg.Append(ctx, eventlog.AppendRequest{
			BotID:          botAtlas,
			ConversationID: convOne,
			RunID:          runOne,
			Event: gen.MessageCreatedEvent{
				ID:   "msg-asst-1",
				Role: "assistant",
			},
		})
		if err != nil {
			t.Fatalf("append assistant message: %v", err)
		}
		if finalEnv.Seq != 10 {
			t.Fatalf("final message seq=%d want 10 (gapless)", finalEnv.Seq)
		}

		decoded, err := finalEnv.DecodeData()
		if err != nil {
			t.Fatalf("DecodeData: %v", err)
		}
		msg, ok := decoded.(*gen.MessageCreatedEvent)
		if !ok {
			t.Fatalf("decoded type=%T want *gen.MessageCreatedEvent", decoded)
		}
		if len(msg.Blocks) != 3 {
			t.Fatalf("folded blocks=%+v want 3 blocks", msg.Blocks)
		}
		if msg.Blocks[0].Kind != "thinking" || msg.Blocks[0].Text != "Plan: export CSV." {
			t.Fatalf("block[0]=%+v unexpected", msg.Blocks[0])
		}
		if msg.Blocks[1].Kind != "text" || msg.Blocks[1].Text != "Exported report." {
			t.Fatalf("block[1]=%+v unexpected", msg.Blocks[1])
		}
		if msg.Blocks[2].Kind != "tool_call" || msg.Blocks[2].Ref != "call-01" || msg.Blocks[2].Text != "" {
			t.Fatalf("block[2]=%+v unexpected (must carry Ref only and never leak raw args)", msg.Blocks[2])
		}
		if strings.Contains(string(finalEnv.Data), "sk-live-secret-99999") {
			t.Fatalf("raw tool arguments leaked into finalized message payload")
		}

		// Outbox batch must exclude the 8 folded run.delta rows and return only user + final assistant messages.
		outbox, err := lg.EventsAfter(ctx, 0, 500, 1<<20)
		if err != nil {
			t.Fatalf("EventsAfter: %v", err)
		}
		if len(outbox) != 2 {
			t.Fatalf("outbox len=%d want 2 (folded deltas skipped)", len(outbox))
		}
		if outbox[0].Seq != 9 || outbox[1].Seq != 10 {
			t.Fatalf("outbox seqs=[%d,%d] want [9,10]", outbox[0].Seq, outbox[1].Seq)
		}
	})
}

// TestAC2_SubscriberCursorReplayExactOnce validates AC-2:
// Given a subscriber with cursor 500, when it connects, then it receives 501 onward
// exactly once — including concurrent live appends, filtering, tenant isolation, and slow-consumer bounds.
func TestAC2_SubscriberCursorReplayExactOnce(t *testing.T) {
	t.Run("cursor_500_with_concurrent_live_appends", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		db := openTestFileSQLite(t)
		lg, err := eventlog.New(ctx, db, eventlog.Config{DeviceID: "dev-ac2", Logger: discardLogger()})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}
		defer func() { _ = lg.Close() }()

		const (
			initialCount = 500
			totalCount   = 1000
		)
		for i := 1; i <= initialCount; i++ {
			if _, err := lg.Append(ctx, eventlog.AppendRequest{
				BotID:          botAtlas,
				ConversationID: convOne,
				Event: gen.AuditAppendedEvent{
					ID:      fmt.Sprintf("aud-%04d", i),
					Action:  "tool.dispatch",
					Outcome: "allow",
				},
			}); err != nil {
				t.Fatalf("seed append %d: %v", i, err)
			}
		}

		// Start concurrent live appends 501..1000 while subscriber connects at cursor 500.
		var writerWG sync.WaitGroup
		writerWG.Add(1)
		go func() {
			defer writerWG.Done()
			var inner sync.WaitGroup
			const workers = 10
			perWorker := (totalCount - initialCount) / workers
			inner.Add(workers)
			for w := range workers {
				go func(workerID int) {
					defer inner.Done()
					for j := range perWorker {
						if _, err := lg.Append(ctx, eventlog.AppendRequest{
							BotID:          botAtlas,
							ConversationID: convOne,
							Event: gen.AuditAppendedEvent{
								ID:      fmt.Sprintf("aud-live-%d-%d", workerID, j),
								Action:  "tool.dispatch",
								Outcome: "allow",
							},
						}); err != nil {
							t.Errorf("live append worker %d/%d: %v", workerID, j, err)
						}
					}
				}(w)
			}
			inner.Wait()
		}()

		subCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		sub, err := lg.Subscribe(subCtx, eventlog.Filter{
			BotID:          botAtlas,
			ConversationID: convOne,
			SinceSeq:       500,
		})
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		defer func() { _ = sub.Close() }()

		expected := int64(501)
		received := 0
		for expected <= totalCount {
			select {
			case env, ok := <-sub.Events():
				if !ok {
					t.Fatalf("subscription closed early at expected=%d err=%v", expected, sub.Err())
				}
				if env.Seq != expected {
					t.Fatalf("received seq=%d want %d (exact-once order violated)", env.Seq, expected)
				}
				expected++
				received++
			case <-subCtx.Done():
				t.Fatalf("timed out waiting for seq=%d (received=%d)", expected, received)
			}
		}

		writerWG.Wait()
		if received != totalCount-initialCount {
			t.Fatalf("received=%d want %d", received, totalCount-initialCount)
		}

		// Ensure no trailing duplicates arrive.
		select {
		case extra := <-sub.Events():
			t.Fatalf("unexpected duplicate/extra event after 1000: %+v", extra)
		case <-time.After(50 * time.Millisecond):
		}
	})

	t.Run("filter_by_bot_conversation_and_tenant_isolation", func(t *testing.T) {
		ctxAcme := ports.WithAccount(context.Background(), acctAcme)
		ctxGlobex := ports.WithAccount(context.Background(), acctGlobex)
		st := openTestBotStore(t)
		lg, err := eventlog.New(ctxAcme, st.DB(), eventlog.Config{DeviceID: "dev-filter"})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}
		defer func() { _ = lg.Close() }()

		// Seed mixed accounts, bots, and conversations.
		e1, _ := lg.Append(ctxAcme, eventlog.AppendRequest{
			BotID: botAtlas, ConversationID: convOne,
			Event: gen.RunStartedEvent{RunID: "r1", Status: "running"},
		})
		_, _ = lg.Append(ctxAcme, eventlog.AppendRequest{
			BotID: botNova, ConversationID: convOne,
			Event: gen.RunStartedEvent{RunID: "r2", Status: "running"},
		})
		_, _ = lg.Append(ctxAcme, eventlog.AppendRequest{
			BotID: botAtlas, ConversationID: convTwo,
			Event: gen.RunStartedEvent{RunID: "r3", Status: "running"},
		})
		e4, _ := lg.Append(ctxGlobex, eventlog.AppendRequest{
			BotID: botAtlas, ConversationID: convOne,
			Event: gen.RunStartedEvent{RunID: "r4", Status: "running"},
		})

		// Cross-tenant Get must return ErrNotFound.
		if _, err := lg.Get(ctxAcme, e4.Seq); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Get err=%v want ErrNotFound", err)
		}
		// Missing account must return ErrMissingAccount.
		if _, err := lg.Subscribe(context.Background(), eventlog.Filter{}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("missing-account Subscribe err=%v want ErrMissingAccount", err)
		}

		sub, err := lg.Subscribe(ctxAcme, eventlog.Filter{
			BotID:          botAtlas,
			ConversationID: convOne,
			SinceSeq:       0,
		})
		if err != nil {
			t.Fatalf("Subscribe filtered: %v", err)
		}
		defer func() { _ = sub.Close() }()

		// Append one matching live event and one non-matching (other tenant).
		_, _ = lg.Append(ctxGlobex, eventlog.AppendRequest{
			BotID: botAtlas, ConversationID: convOne,
			Event: gen.RunStartedEvent{RunID: "r5", Status: "running"},
		})
		e6, _ := lg.Append(ctxAcme, eventlog.AppendRequest{
			BotID: botAtlas, ConversationID: convOne,
			Event: gen.RunStartedEvent{RunID: "r6", Status: "running"},
		})

		got1 := <-sub.Events()
		got2 := <-sub.Events()
		if got1.Seq != e1.Seq || got2.Seq != e6.Seq {
			t.Fatalf("filtered subscriber got seqs [%d,%d] want [%d,%d]", got1.Seq, got2.Seq, e1.Seq, e6.Seq)
		}
	})

	t.Run("slow_consumer_terminates_without_blocking_append", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		st := openTestBotStore(t)
		lg, err := eventlog.New(ctx, st.DB(), eventlog.Config{DeviceID: "dev-slow"})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}
		defer func() { _ = lg.Close() }()

		sub, err := lg.Subscribe(ctx, eventlog.Filter{
			BotID:        botAtlas,
			SinceSeq:     0,
			BufferSize:   1,
			MaxQueueSize: 4,
		})
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		defer func() { _ = sub.Close() }()

		// Append 40 events without reading from sub; Append must never block.
		for i := range 40 {
			if _, err := lg.Append(ctx, eventlog.AppendRequest{
				BotID: botAtlas,
				Event: gen.AuditAppendedEvent{ID: fmt.Sprintf("slow-%d", i), Action: "a", Outcome: "allow"},
			}); err != nil {
				t.Fatalf("Append %d: %v", i, err)
			}
		}

		// Drain until channel closes and verify ErrSlowConsumer is reported.
		deadline := time.After(2 * time.Second)
	drainLoop:
		for {
			select {
			case _, ok := <-sub.Events():
				if !ok {
					break drainLoop
				}
			case <-deadline:
				t.Fatal("slow consumer channel did not close")
			}
		}
		if !errors.Is(sub.Err(), eventlog.ErrSlowConsumer) {
			t.Fatalf("slow consumer Err()=%v want ErrSlowConsumer", sub.Err())
		}
	})
}

// TestAC3_OtelSyncLagSecondsGauge validates AC-3:
// hugo.sync.lag_seconds (gauge, s) is emitted with service.version equal to
// buildinfo.FullVersion() and zero forbidden entity-ID attributes, and
// run.run_events logs omit message content and secrets.
func TestAC3_OtelSyncLagSecondsGauge(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	manualReader := sdkmetric.NewManualReader()
	var logBuf bytes.Buffer

	providers, err := telemetry.Setup(
		ctx,
		app.ServiceName,
		telemetry.WithMetricReader(manualReader),
		telemetry.WithLogWriter(&logBuf),
		telemetry.WithSetGlobal(false),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	defer func() { _ = providers.Shutdown(context.Background()) }()

	t0 := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(t0)

	st := openTestBotStore(t)
	lg, err := eventlog.New(ctx, st.DB(), eventlog.Config{
		DeviceID:  "dev-otel",
		Clock:     clk,
		Telemetry: providers,
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	defer func() { _ = lg.Close() }()

	// Append event 1 at t0; lag is 0s.
	if _, err := lg.Append(ctx, eventlog.AppendRequest{
		BotID:          botAtlas,
		ConversationID: convOne,
		RunID:          runOne,
		Event: gen.MessageCreatedEvent{
			ID:     "msg-secret-check",
			Role:   "assistant",
			Blocks: []gen.EventMessageBlock{{Kind: "text", Text: "TOP_SECRET_MESSAGE_BODY_DO_NOT_LOG"}},
		},
	}); err != nil {
		t.Fatalf("Append 1: %v", err)
	}

	// Advance clock by 12.5s and append event 2; oldest unacked event is 12.5s old.
	clk.Advance(12500 * time.Millisecond)
	if _, err := lg.Append(ctx, eventlog.AppendRequest{
		BotID:          botAtlas,
		ConversationID: convOne,
		RunID:          runOne,
		Event:          gen.RunFinishedEvent{RunID: runOne, Status: "done", Usage: gen.EventRunUsage{InputTokens: 1, OutputTokens: 2}},
	}); err != nil {
		t.Fatalf("Append 2: %v", err)
	}

	collectSyncLag := func() (float64, string, string) {
		var rm metricdata.ResourceMetrics
		if err := manualReader.Collect(ctx, &rm); err != nil {
			t.Fatalf("manualReader.Collect: %v", err)
		}
		var svcName, svcVer string
		for _, kv := range rm.Resource.Attributes() {
			switch kv.Key {
			case attribute.Key("service.name"):
				svcName = kv.Value.AsString()
			case attribute.Key("service.version"):
				svcVer = kv.Value.AsString()
			}
		}
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != telemetry.MetricSyncLagSeconds {
					continue
				}
				if m.Unit != "s" {
					t.Fatalf("hugo.sync.lag_seconds unit=%q want %q", m.Unit, "s")
				}
				gauge, ok := m.Data.(metricdata.Gauge[float64])
				if !ok {
					t.Fatalf("hugo.sync.lag_seconds data=%T want metricdata.Gauge[float64]", m.Data)
				}
				if len(gauge.DataPoints) == 0 {
					t.Fatal("hugo.sync.lag_seconds has zero datapoints")
				}
				dp := gauge.DataPoints[len(gauge.DataPoints)-1]
				for _, kv := range dp.Attributes.ToSlice() {
					if telemetry.IsForbiddenMetricAttrKey(string(kv.Key)) {
						t.Fatalf("forbidden ID attribute %q on hugo.sync.lag_seconds", kv.Key)
					}
					t.Fatalf("unexpected datapoint attribute %q on hugo.sync.lag_seconds (OBSERVABILITY.md allows none)", kv.Key)
				}
				return dp.Value, svcName, svcVer
			}
		}
		t.Fatalf("instrument %q not found in collected ResourceMetrics", telemetry.MetricSyncLagSeconds)
		return 0, "", ""
	}

	val, svcName, svcVer := collectSyncLag()
	if svcName != app.ServiceName {
		t.Fatalf("resource service.name=%q want %q", svcName, app.ServiceName)
	}
	if svcVer != buildinfo.FullVersion() {
		t.Fatalf("resource service.version=%q want %q", svcVer, buildinfo.FullVersion())
	}
	if val != 12.5 {
		t.Fatalf("hugo.sync.lag_seconds=%v want 12.5", val)
	}

	// Acknowledge both events; lag must drop back to 0.0.
	if err := lg.MarkAcked(ctx, 2); err != nil {
		t.Fatalf("MarkAcked(2): %v", err)
	}
	valAfterAck, _, _ := collectSyncLag()
	if valAfterAck != 0.0 {
		t.Fatalf("hugo.sync.lag_seconds after MarkAcked=%v want 0.0", valAfterAck)
	}

	// Append a third event, advance 4s, then MarkAcked inside InTx -> lag drops to 0.0 post-commit.
	e3, err := lg.Append(ctx, eventlog.AppendRequest{
		BotID: botAtlas,
		Event: gen.RunStartedEvent{RunID: runTwo, Status: "running"},
	})
	if err != nil {
		t.Fatalf("Append 3: %v", err)
	}
	clk.Advance(4 * time.Second)
	if err := lg.InTx(ctx, func(txCtx context.Context) error {
		return lg.MarkAcked(txCtx, e3.Seq)
	}); err != nil {
		t.Fatalf("InTx MarkAcked(%d): %v", e3.Seq, err)
	}
	valAfterTxAck, _, _ := collectSyncLag()
	if valAfterTxAck != 0.0 {
		t.Fatalf("hugo.sync.lag_seconds after InTx MarkAcked=%v want 0.0", valAfterTxAck)
	}

	// Inspect structured run.run_events logs: required fields present, message content never logged.
	logText := logBuf.String()
	if strings.Contains(logText, "TOP_SECRET_MESSAGE_BODY_DO_NOT_LOG") {
		t.Fatalf("message content leaked into structured logs: %s", logText)
	}
	foundRunEvents := false
	for _, line := range strings.Split(strings.TrimSpace(logText), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		if rec["msg"] != "run.run_events" {
			continue
		}
		foundRunEvents = true
		for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"} {
			if _, exists := rec[field]; !exists {
				t.Fatalf("run.run_events log missing required field %q: %v", field, rec)
			}
		}
	}
	if !foundRunEvents {
		t.Fatalf("expected run.run_events structured log line, got: %s", logText)
	}
}

// TestAC4_OutboxBatchingValidationAndWireContract validates AC-4:
// clean-checkout package contract covering SYNC-OUTBOX batching/ack, input validation,
// unknown event rejection, and hugod Wire/FromApp lifecycle.
func TestAC4_OutboxBatchingValidationAndWireContract(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	st := openTestBotStore(t)
	lg, err := eventlog.New(ctx, st.DB(), eventlog.Config{DeviceID: "dev-ac4", Logger: discardLogger()})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	defer func() { _ = lg.Close() }()

	// Input validation (including typed-nil HugoEvent pointer and empty SetFence botID).
	if _, err := lg.Append(context.Background(), eventlog.AppendRequest{
		Event: gen.RunStartedEvent{RunID: runOne, Status: "running"},
	}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("missing account err=%v want ErrMissingAccount", err)
	}
	if _, err := lg.Append(ctx, eventlog.AppendRequest{}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("nil event err=%v want ErrInvalidInput", err)
	}
	var typedNil *gen.MessageCreatedEvent
	if _, err := lg.Append(ctx, eventlog.AppendRequest{Event: typedNil}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("typed-nil event err=%v want ErrInvalidInput", err)
	}
	if _, err := lg.Append(ctx, eventlog.AppendRequest{Event: unknownEvent{}}); !errors.Is(err, gen.ErrUnknownEvent) {
		t.Fatalf("unknown event err=%v want ErrUnknownEvent", err)
	}
	if err := lg.SetFence(ctx, "   ", 1); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("empty botID SetFence err=%v want ErrInvalidInput", err)
	}

	// Outbox batching: 1,200 events -> 3 batches of (500, 500, 200) and AckedSeq == 1200.
	const total = 1200
	for i := 1; i <= total; i++ {
		if _, err := lg.Append(ctx, eventlog.AppendRequest{
			BotID: botAtlas,
			Event: gen.AuditAppendedEvent{
				ID:      fmt.Sprintf("outbox-%04d", i),
				Action:  "tool.dispatch",
				Outcome: "allow",
			},
		}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	var (
		afterSeq int64
		batches  int
	)
	for {
		batch, err := lg.EventsAfter(ctx, afterSeq, 500, 1<<20)
		if err != nil {
			t.Fatalf("EventsAfter(%d): %v", afterSeq, err)
		}
		if len(batch) == 0 {
			break
		}
		batches++
		afterSeq = batch[len(batch)-1].Seq
		if err := lg.MarkAcked(ctx, afterSeq); err != nil {
			t.Fatalf("MarkAcked(%d): %v", afterSeq, err)
		}
	}
	if batches != 3 {
		t.Fatalf("outbox batches=%d want 3", batches)
	}
	acked, err := lg.AckedSeq(ctx)
	if err != nil || acked != total {
		t.Fatalf("AckedSeq=%d err=%v want %d", acked, err, total)
	}

	// Byte-limit splitting (tiny maxBytes forces 1-event batches without stalling).
	eNext, err := lg.Append(ctx, eventlog.AppendRequest{
		BotID: botAtlas,
		Event: gen.AuditAppendedEvent{ID: "big-1", Action: "tool.dispatch", Outcome: "allow"},
	})
	if err != nil {
		t.Fatalf("append big-1: %v", err)
	}
	_, err = lg.Append(ctx, eventlog.AppendRequest{
		BotID: botAtlas,
		Event: gen.AuditAppendedEvent{ID: "big-2", Action: "tool.dispatch", Outcome: "allow"},
	})
	if err != nil {
		t.Fatalf("append big-2: %v", err)
	}
	tinyBatch, err := lg.EventsAfter(ctx, acked, 500, 10)
	if err != nil {
		t.Fatalf("EventsAfter tiny maxBytes: %v", err)
	}
	if len(tinyBatch) != 1 || tinyBatch[0].Seq != eNext.Seq {
		t.Fatalf("tiny maxBytes batch=%+v want single event seq %d", tinyBatch, eNext.Seq)
	}

	// hugod App Wire + FromApp + clean Close lifecycle.
	a, err := app.New(context.Background(), app.Config{
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Registrars:       []func(*app.App) error{eventlog.Wire},
	})
	if err != nil {
		t.Fatalf("app.New with eventlog.Wire: %v", err)
	}
	wired := eventlog.FromApp(a)
	if wired == nil {
		t.Fatal("eventlog.FromApp returned nil after Wire")
	}
	env, err := wired.Append(ctx, eventlog.AppendRequest{
		BotID: botAtlas,
		Event: gen.RunStartedEvent{RunID: "wired-run", Status: "running"},
	})
	if err != nil || env.Seq != 1 {
		t.Fatalf("wired Append env=%+v err=%v want seq 1", env, err)
	}
	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("app.Close: %v", err)
	}
	if eventlog.FromApp(a) != nil {
		t.Fatal("eventlog.FromApp non-nil after app.Close")
	}
	if _, err := wired.Append(ctx, eventlog.AppendRequest{
		BotID: botAtlas,
		Event: gen.RunStartedEvent{RunID: "closed-run", Status: "running"},
	}); !errors.Is(err, eventlog.ErrClosed) {
		t.Fatalf("Append after Close err=%v want ErrClosed", err)
	}
}
