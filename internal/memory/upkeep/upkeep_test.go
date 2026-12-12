// Tests for MEM-UPKEEP (Memory upkeep and conversation search).
package upkeep_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/memory/store"
	"github.com/hugo-ai/hugo/internal/memory/upkeep"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

// --- Test harnesses and doubles ---

type hookDriver struct {
	mu       sync.Mutex
	calls    int
	requests []ports.TurnRequest
	fn       func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error)
}

func (d *hookDriver) Kind() ports.Kind { return ports.KindAPI }

func (d *hookDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{ID: "fake-upkeep", DisplayName: "Fake Upkeep", Kind: ports.KindAPI}
}

func (d *hookDriver) Models(_ context.Context) ([]ports.ModelInfo, error) {
	return []ports.ModelInfo{{ID: "fake-upkeep-model", DisplayName: "Fake Upkeep"}}, nil
}

func (d *hookDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	d.mu.Lock()
	d.calls++
	d.requests = append(d.requests, req)
	fn := d.fn
	d.mu.Unlock()
	if fn == nil {
		return &ports.Message{Role: ports.RoleAssistant}, nil
	}
	return fn(ctx, req)
}

func (d *hookDriver) callCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

func (d *hookDriver) lastRequest() ports.TurnRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.requests) == 0 {
		return ports.TurnRequest{}
	}
	return d.requests[len(d.requests)-1]
}

type stubSemanticProvider struct {
	mu      sync.Mutex
	calls   int
	lastReq upkeep.SemanticSearchRequest
	hits    []upkeep.SessionHit
	err     error
}

func (p *stubSemanticProvider) Search(_ context.Context, req upkeep.SemanticSearchRequest) ([]upkeep.SessionHit, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.lastReq = req
	if p.err != nil {
		return nil, p.err
	}
	out := make([]upkeep.SessionHit, len(p.hits))
	copy(out, p.hits)
	return out, nil
}

func openTestStack(
	t *testing.T,
	accountID, botID string,
	memoryOn bool,
	extraStore func(*store.Config),
) (*store.FileStore, *bots.Store, *corefakes.FakeClock) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "upkeep.sqlite")
	clk := corefakes.NewFakeClock(time.Date(2026, 4, 15, 10, 0, 0, 0, time.UTC))

	ctx := ports.WithAccount(context.Background(), accountID)
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.Up: %v", err)
	}
	_ = runner.Close()

	bs, err := bots.Open(ctx, bots.DialectSQLite, dbPath, bots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.Open: %v", err)
	}
	t.Cleanup(func() { _ = bs.Close() })

	seedBot(t, ctx, bs, accountID, botID, "Atlas", memoryOn, clk.Now())

	dataDir := filepath.Join(t.TempDir(), "data")
	scfg := store.Config{
		DataDir:      dataDir,
		MemoryFiles:  bs.MemoryFiles(),
		Journal:      bs.MemoryJournal(),
		Tx:           bs,
		MemorySwitch: store.NewBotRepoSwitchChecker(bs.Bots()),
		Clock:        clk,
		Telemetry:    &telemetry.Providers{Logger: slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))},
	}
	if extraStore != nil {
		extraStore(&scfg)
	}
	fs, err := store.New(scfg)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	return fs, bs, clk
}

func seedBot(t *testing.T, ctx context.Context, bs *bots.Store, accountID, botID, name string, memoryOn bool, now time.Time) {
	t.Helper()
	if err := bs.Bots().Put(ctx, bots.Bot{
		ID:           botID,
		AccountID:    accountID,
		Name:         name,
		Instructions: "Be concise and accurate.",
		Models:       bots.JSON(`{"default":"claude-sonnet-4-6"}`),
		Placement:    "cloud",
		ApprovalMode: "ask",
		MemoryOn:     memoryOn,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed bot %s: %v", botID, err)
	}
}

func build6KBMemory() (string, []string) {
	var b strings.Builder
	var nonEmptyLines []string
	add := func(line string) {
		b.WriteString(line)
		b.WriteByte('\n')
		if t := strings.TrimSpace(line); t != "" {
			nonEmptyLines = append(nonEmptyLines, t)
		}
	}
	add("# Atlas Memory Index")
	add("## Projects")
	for i := 1; i <= 35; i++ {
		add(fmt.Sprintf("- Project fact %02d: HUGO release milestone alpha-%02d targets deterministic sync and audit chain integrity.", i, i))
	}
	add("## Customers")
	for i := 1; i <= 35; i++ {
		add(fmt.Sprintf("- Customer note %02d: Acme account stakeholder %02d prefers weekly Go and Flutter progress digests on Mondays.", i, i))
	}
	add("## Operations")
	for i := 1; i <= 20; i++ {
		add(fmt.Sprintf("- Ops note %02d: Cloud gateway health checks verify version parity across region-%02d pods.", i, i))
	}
	return b.String(), nonEmptyLines
}

func putTextMessage(t *testing.T, ctx context.Context, bs *bots.Store, accountID, convID, msgID, role, text string, at time.Time) {
	t.Helper()
	blocks, err := json.Marshal([]ports.ContentBlock{ports.TextBlock(text)})
	if err != nil {
		t.Fatalf("marshal blocks: %v", err)
	}
	if err := bs.Messages().Put(ctx, bots.Message{
		ID:             msgID,
		AccountID:      accountID,
		ConversationID: convID,
		Role:           role,
		Blocks:         bots.JSON(blocks),
		CreatedAt:      at,
	}); err != nil {
		t.Fatalf("put message %s: %v", msgID, err)
	}
}

func collectAllLinesFromFiles(t *testing.T, fs *store.FileStore, ctx context.Context, botID string) (indexContent string, topicAndArchive map[string]struct{}) {
	t.Helper()
	files, err := fs.List(ctx, botID)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	topicAndArchive = make(map[string]struct{})
	for _, f := range files {
		if f.Path == store.PathMemoryIndex {
			indexContent = f.Content
			continue
		}
		if strings.HasPrefix(f.Path, "memory/") {
			for _, raw := range strings.Split(strings.ReplaceAll(f.Content, "\r\n", "\n"), "\n") {
				if tr := strings.TrimSpace(raw); tr != "" {
					topicAndArchive[tr] = struct{}{}
				}
			}
		}
	}
	return indexContent, topicAndArchive
}

// --- AC-1: 6 KB MEMORY.md shrinks under 4 KB and every removed line exists in a topic file or the archive ---

func TestAC1_OverLimitMemoryShrinksUnder4KBAndPreservesEveryRemovedLine(t *testing.T) {
	const (
		accountID = "acct_acme"
		botID     = "bot_atlas"
	)

	t.Run("model_driven_with_lossless_reconciliation_and_undo", func(t *testing.T) {
		fs, _, clk := openTestStack(t, accountID, botID, true, nil)
		ctx := ports.WithAccount(context.Background(), accountID)

		sixKB, originalLines := build6KBMemory()
		if len(sixKB) < 6*1024 {
			t.Fatalf("fixture should be >= 6 KB, got %d bytes", len(sixKB))
		}
		if _, err := fs.Write(ctx, botID, store.PathMemoryIndex, sixKB, 0, store.Actor{Kind: store.ActorBot, ID: botID}); err != nil {
			t.Fatalf("seed 6KB MEMORY.md: %v", err)
		}

		// Fake upkeep model returns a compact index, moves some lines to a topic file,
		// attempts an unsafe path (which must be redirected to archive, never writing SOUL.md),
		// and omits remaining lines so lossless reconciliation must preserve them in memory/archive.md.
		modelResp, _ := json.Marshal(map[string]any{
			"index": "# Atlas Memory Index\n- Project fact 01: HUGO release milestone alpha-01 targets deterministic sync and audit chain integrity.\n- See `memory/projects.md` and `memory/archive.md`.\n",
			"topics": map[string]string{
				"memory/projects.md": "## Projects\n- Project fact 02: HUGO release milestone alpha-02 targets deterministic sync and audit chain integrity.",
				"../escape.md":       "- Escaped line redirected safely to archive.",
				"SOUL.md":            "- Attempted SOUL overwrite redirected safely to archive.",
			},
			"archive": "- Customer note 01: Acme account stakeholder 01 prefers weekly Go and Flutter progress digests on Mondays.",
		})
		fe := enginefake.New(
			enginefake.WithCatalog(&enginefake.Catalog{
				Models:  []ports.ModelInfo{{ID: "fake-upkeep", DisplayName: "Fake Upkeep"}},
				Scripts: []enginefake.Script{{Name: "compact", Text: "```json\n" + string(modelResp) + "\n```"}},
			}),
			enginefake.WithScript("compact"),
		)

		upk, err := upkeep.NewUpkeeper(upkeep.Config{
			Store:        fs,
			UpkeepDriver: fe,
			UpkeepModel:  "fake-upkeep",
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewUpkeeper: %v", err)
		}

		res, err := upk.Run(ctx, botID, upkeep.RunOptions{IdempotencyKey: "upk-ac1-1"})
		if err != nil {
			t.Fatalf("Upkeeper.Run: %v", err)
		}
		if res.Outcome != upkeep.OutcomeCompacted || !res.UsedModel {
			t.Fatalf("unexpected result: %+v", res)
		}
		if res.BytesAfter >= 4*1024 {
			t.Fatalf("expected MEMORY.md under 4 KB (< 4096), got %d bytes", res.BytesAfter)
		}
		if !res.ArchiveUpdated || len(res.TopicPaths) != 1 || res.TopicPaths[0] != "memory/projects.md" {
			t.Fatalf("unexpected destination updates: topics=%v archive=%v", res.TopicPaths, res.ArchiveUpdated)
		}

		// Ensure SOUL.md was never created/touched by unsafe model output.
		if _, err := fs.Read(ctx, botID, store.PathSoul); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("SOUL.md must not be written by upkeep, err=%v", err)
		}

		// Verify AC-1: index is under 4 KB and EVERY removed line exists in a topic file or memory/archive.md.
		indexContent, destLines := collectAllLinesFromFiles(t, fs, ctx, botID)
		if len(indexContent) >= 4*1024 {
			t.Fatalf("persisted MEMORY.md is %d bytes, want < 4096", len(indexContent))
		}
		if !utf8.ValidString(indexContent) {
			t.Fatal("compacted MEMORY.md is not valid UTF-8")
		}
		indexSet := make(map[string]struct{})
		for _, raw := range strings.Split(indexContent, "\n") {
			if tr := strings.TrimSpace(raw); tr != "" {
				indexSet[tr] = struct{}{}
			}
		}
		for _, line := range originalLines {
			if _, stillInIndex := indexSet[line]; stillInIndex {
				continue
			}
			if _, preserved := destLines[line]; !preserved {
				t.Fatalf("removed line missing from topic files and archive: %q", line)
			}
		}

		// Verify idempotency key replay returns cached result without calling model again.
		replay, err := upk.Run(ctx, botID, upkeep.RunOptions{IdempotencyKey: "upk-ac1-1"})
		if err != nil {
			t.Fatalf("idempotent replay: %v", err)
		}
		if replay.Outcome != upkeep.OutcomeCompacted || len(fe.Requests()) != 1 {
			t.Fatalf("expected 1 model call on idempotent replay, got %d (%+v)", len(fe.Requests()), replay)
		}

		// Verify upkeep writes are journaled and undoable back to the original 6 KB MEMORY.md.
		journal, err := fs.ListJournal(ctx, botID, store.PathMemoryIndex, 10)
		if err != nil || len(journal) != 2 {
			t.Fatalf("expected 2 MEMORY.md journal entries, got %d err=%v", len(journal), err)
		}
		if !strings.HasPrefix(journal[0].Actor, "upkeep:") {
			t.Fatalf("expected upkeep actor in journal, got %q", journal[0].Actor)
		}
		if err := fs.Undo(ctx, botID, journal[0].ID); err != nil {
			t.Fatalf("Undo upkeep MEMORY.md change: %v", err)
		}
		restored, err := fs.Read(ctx, botID, store.PathMemoryIndex)
		if err != nil {
			t.Fatalf("Read after undo: %v", err)
		}
		if restored != sixKB {
			t.Fatalf("Undo did not restore original 6 KB MEMORY.md (got %d bytes, want %d)", len(restored), len(sixKB))
		}
	})

	t.Run("deterministic_fallback_when_no_model_or_oversized_model_output", func(t *testing.T) {
		fs, _, clk := openTestStack(t, accountID, botID, true, nil)
		ctx := ports.WithAccount(context.Background(), accountID)

		sixKB, originalLines := build6KBMemory()
		// Add multi-byte UTF-8 lines to test UTF-8 safety.
		sixKB += "- UTF-8 note: café naïve résumé — 日本語メモリ項目\n"
		originalLines = append(originalLines, "- UTF-8 note: café naïve résumé — 日本語メモリ項目")

		if _, err := fs.Write(ctx, botID, store.PathMemoryIndex, sixKB, 0, store.Actor{Kind: store.ActorBot, ID: botID}); err != nil {
			t.Fatalf("seed 6KB MEMORY.md: %v", err)
		}

		upk, err := upkeep.NewUpkeeper(upkeep.Config{
			Store: fs,
			Clock: clk,
		})
		if err != nil {
			t.Fatalf("NewUpkeeper: %v", err)
		}

		res, err := upk.Run(ctx, botID)
		if err != nil {
			t.Fatalf("Upkeeper.Run deterministic: %v", err)
		}
		if res.Outcome != upkeep.OutcomeCompacted || res.UsedModel {
			t.Fatalf("expected deterministic compacted outcome, got %+v", res)
		}
		if res.BytesAfter >= 4*1024 {
			t.Fatalf("expected < 4096 bytes, got %d", res.BytesAfter)
		}

		indexContent, destLines := collectAllLinesFromFiles(t, fs, ctx, botID)
		if len(indexContent) >= 4*1024 || !utf8.ValidString(indexContent) {
			t.Fatalf("invalid compacted index: len=%d validUTF8=%v", len(indexContent), utf8.ValidString(indexContent))
		}
		indexSet := make(map[string]struct{})
		for _, raw := range strings.Split(indexContent, "\n") {
			if tr := strings.TrimSpace(raw); tr != "" {
				indexSet[tr] = struct{}{}
			}
		}
		for _, line := range originalLines {
			if _, ok := indexSet[line]; ok {
				continue
			}
			if _, ok := destLines[line]; !ok {
				t.Fatalf("removed line missing after deterministic compaction: %q", line)
			}
		}

		// Second run is a no-op because MEMORY.md is now within limit.
		res2, err := upk.Run(ctx, botID)
		if err != nil {
			t.Fatalf("second Upkeeper.Run: %v", err)
		}
		if res2.Outcome != upkeep.OutcomeWithinLimit || !res2.Skipped {
			t.Fatalf("expected within_limit skipped on second run, got %+v", res2)
		}
	})

	t.Run("secret_scrubbing_and_daily_log_rotation", func(t *testing.T) {
		namedSecret := "upkeep-secret-token+99/abc"
		var logBuf bytes.Buffer
		fs, _, clk := openTestStack(t, accountID, botID, true, func(cfg *store.Config) {
			cfg.Secrets = []contextasm.NamedSecret{{Name: "billing_key", Value: namedSecret}}
		})
		ctx := ports.WithAccount(context.Background(), accountID)

		// Seed > 6 KB MEMORY.md with sensitive tokens mixed in.
		sixKB, _ := build6KBMemory()
		sixKB += strings.Join([]string{
			"- Key leak: sk-1234567890abcdefghij1234567890",
			"- Header leak: Cookie: session=supersecretcookie444",
			"- Header leak: x-bf-vk: vk-secret-99999",
			"- URL leak: https://svc:topsecretpass@db.internal:5432/app",
			"- Named raw: " + namedSecret,
			"- Named url: " + url.QueryEscape(namedSecret),
			"- Named b64: " + base64.StdEncoding.EncodeToString([]byte(namedSecret)),
			"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQ\n-----END PRIVATE KEY-----",
		}, "\n") + "\n"

		if _, err := fs.Write(ctx, botID, store.PathMemoryIndex, sixKB, 0, store.Actor{Kind: store.ActorBot, ID: botID}); err != nil {
			t.Fatalf("seed MEMORY.md: %v", err)
		}

		// Seed an old daily log (20 days old) and a recent daily log (1 day old).
		oldLogPath := store.DailyLogPath(clk.Now().AddDate(0, 0, -20))
		recentLogPath := store.DailyLogPath(clk.Now().AddDate(0, 0, -1))
		if _, err := fs.Write(ctx, botID, oldLogPath, "# Old Day\n- Completed quarterly audit.\n", 0, store.Actor{Kind: store.ActorBot, ID: botID}); err != nil {
			t.Fatalf("seed old log: %v", err)
		}
		if _, err := fs.Write(ctx, botID, recentLogPath, "# Yesterday\n- Active sprint task.\n", 0, store.Actor{Kind: store.ActorBot, ID: botID}); err != nil {
			t.Fatalf("seed recent log: %v", err)
		}

		drv := &hookDriver{
			fn: func(_ context.Context, _ ports.TurnRequest) (*ports.Message, error) {
				payload, _ := json.Marshal(map[string]any{
					"index":   "# Compacted\n- Echoed secret attempt: " + namedSecret + "\n",
					"archive": "- Archived secret attempt: sk-1234567890abcdefghij1234567890\n",
				})
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Blocks: []ports.ContentBlock{ports.TextBlock(string(payload))},
				}, nil
			},
		}

		upk, err := upkeep.NewUpkeeper(upkeep.Config{
			Store:                 fs,
			UpkeepDriver:          drv,
			UpkeepModel:           "fake-upkeep-model",
			DailyLogRetentionDays: 7,
			Secrets:               []contextasm.NamedSecret{{Name: "billing_key", Value: namedSecret}},
			Clock:                 clk,
			Telemetry:             &telemetry.Providers{Logger: slog.New(slog.NewJSONHandler(&logBuf, nil))},
		})
		if err != nil {
			t.Fatalf("NewUpkeeper: %v", err)
		}

		res, err := upk.Run(ctx, botID, upkeep.RunOptions{RotateLogs: true})
		if err != nil {
			t.Fatalf("Upkeeper.Run: %v", err)
		}
		if res.Outcome != upkeep.OutcomeCompacted {
			t.Fatalf("expected compacted, got %+v", res)
		}
		if len(res.RotatedLogPaths) != 1 || res.RotatedLogPaths[0] != oldLogPath {
			t.Fatalf("expected old daily log rotated, got %v", res.RotatedLogPaths)
		}

		// Verify old log content moved to archive and old log replaced with stub, while recent log is untouched.
		archiveContent, err := fs.Read(ctx, botID, store.PathArchive)
		if err != nil {
			t.Fatalf("Read archive: %v", err)
		}
		if !strings.Contains(archiveContent, "Completed quarterly audit.") {
			t.Fatalf("old daily log content missing from archive:\n%s", archiveContent)
		}
		oldStub, err := fs.Read(ctx, botID, oldLogPath)
		if err != nil || !strings.Contains(oldStub, "(archived)") {
			t.Fatalf("expected archived stub for old log, got %q err=%v", oldStub, err)
		}
		recentContent, err := fs.Read(ctx, botID, recentLogPath)
		if err != nil || !strings.Contains(recentContent, "Active sprint task.") {
			t.Fatalf("recent daily log should remain untouched, got %q err=%v", recentContent, err)
		}

		// Verify ZERO secrets leaked into model request, stored files, or logs.
		forbidden := []string{
			"sk-1234567890abcdefghij1234567890",
			"supersecretcookie444",
			"vk-secret-99999",
			"topsecretpass",
			namedSecret,
			url.QueryEscape(namedSecret),
			base64.StdEncoding.EncodeToString([]byte(namedSecret)),
			"MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQ",
		}
		var promptText strings.Builder
		for _, m := range drv.lastRequest().Messages {
			promptText.WriteString(m.Text())
		}
		files, err := fs.List(ctx, botID)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		surfaces := map[string]string{
			"model_prompt": promptText.String(),
			"logs":         logBuf.String(),
		}
		for _, f := range files {
			surfaces["file:"+f.Path] = f.Content
		}
		for name, body := range surfaces {
			for _, sec := range forbidden {
				if strings.Contains(body, sec) {
					t.Errorf("secret %q leaked into %s", sec, name)
				}
			}
		}
	})

	t.Run("concurrent_write_conflict_does_not_overwrite_memory", func(t *testing.T) {
		fs, _, clk := openTestStack(t, accountID, botID, true, nil)
		ctx := ports.WithAccount(context.Background(), accountID)

		sixKB, _ := build6KBMemory()
		if _, err := fs.Write(ctx, botID, store.PathMemoryIndex, sixKB, 0, store.Actor{Kind: store.ActorBot, ID: botID}); err != nil {
			t.Fatalf("seed MEMORY.md: %v", err)
		}

		const personEdit = "# Person Concurrent Edit\n- Do not overwrite this edit.\n"
		drv := &hookDriver{
			fn: func(callCtx context.Context, _ ports.TurnRequest) (*ports.Message, error) {
				// Simulate a person editing MEMORY.md concurrently while upkeep model runs.
				if _, err := fs.Write(callCtx, botID, store.PathMemoryIndex, personEdit, 1, store.Actor{Kind: store.ActorPerson, ID: "owner@acme.test"}); err != nil {
					return nil, err
				}
				payload, _ := json.Marshal(map[string]any{
					"index":   "# Stale Upkeep Output\n",
					"archive": "- Archived\n",
				})
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Blocks: []ports.ContentBlock{ports.TextBlock(string(payload))},
				}, nil
			},
		}

		upk, err := upkeep.NewUpkeeper(upkeep.Config{
			Store:        fs,
			UpkeepDriver: drv,
			UpkeepModel:  "fake-upkeep-model",
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewUpkeeper: %v", err)
		}

		res, err := upk.Run(ctx, botID)
		if !errors.Is(err, store.ErrConflict) || res.Outcome != upkeep.OutcomeConflict {
			t.Fatalf("expected ErrConflict + OutcomeConflict, got res=%+v err=%v", res, err)
		}
		got, err := fs.Read(ctx, botID, store.PathMemoryIndex)
		if err != nil || got != personEdit {
			t.Fatalf("concurrent person edit was overwritten: got=%q err=%v", got, err)
		}
	})
}

// --- AC-2: Given a run is active for the bot, when upkeep is due, then it waits ---

func TestAC2_UpkeepWaitsWhileRunIsActiveForBot(t *testing.T) {
	const (
		accountID = "acct_acme"
		botID     = "bot_atlas"
	)

	t.Run("defers_on_active_db_runs_and_executes_once_terminal", func(t *testing.T) {
		fs, bs, clk := openTestStack(t, accountID, botID, true, nil)
		ctx := ports.WithAccount(context.Background(), accountID)

		sixKB, _ := build6KBMemory()
		if _, err := fs.Write(ctx, botID, store.PathMemoryIndex, sixKB, 0, store.Actor{Kind: store.ActorBot, ID: botID}); err != nil {
			t.Fatalf("seed 6KB MEMORY.md: %v", err)
		}

		drv := &hookDriver{
			fn: func(_ context.Context, _ ports.TurnRequest) (*ports.Message, error) {
				payload, _ := json.Marshal(map[string]any{
					"index": "# Compacted after turn\n",
				})
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Blocks: []ports.ContentBlock{ports.TextBlock(string(payload))},
				}, nil
			},
		}

		upk, err := upkeep.NewUpkeeper(upkeep.Config{
			Store:        fs,
			UpkeepDriver: drv,
			UpkeepModel:  "fake-upkeep-model",
			ActiveRuns:   upkeep.NewRunRepoActivityChecker(bs.Runs()),
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewUpkeeper: %v", err)
		}

		// Every non-terminal run status must defer upkeep without calling model or modifying MEMORY.md.
		activeStatuses := []loop.RunStatus{
			loop.StatusQueued,
			loop.StatusRunning,
			loop.StatusWaitingApproval,
			loop.StatusWaitingUser,
		}
		for idx, st := range activeStatuses {
			runRow := bots.Run{
				ID:             fmt.Sprintf("run_active_%d", idx),
				AccountID:      accountID,
				BotID:          botID,
				ConversationID: "conv_1",
				Origin:         "user",
				Status:         string(st),
				Fence:          1,
				StartedAt:      clk.Now(),
			}
			if err := bs.Runs().Put(ctx, runRow); err != nil {
				t.Fatalf("put active run (%s): %v", st, err)
			}

			res, err := upk.Run(ctx, botID)
			if err != nil {
				t.Fatalf("Run while %s: %v", st, err)
			}
			if res.Outcome != upkeep.OutcomeDeferredActiveRun || !res.Deferred {
				t.Fatalf("status=%s expected deferred_active_run, got %+v", st, res)
			}
			if drv.callCount() != 0 {
				t.Fatalf("upkeep model must not run while status=%s (calls=%d)", st, drv.callCount())
			}

			// Mark run done before testing next status.
			ended := clk.Now().Add(time.Second)
			runRow.Status = string(loop.StatusDone)
			runRow.EndedAt = &ended
			if err := bs.Runs().Put(ctx, runRow); err != nil {
				t.Fatalf("complete run (%s): %v", st, err)
			}
		}

		// Verify MEMORY.md was untouched during all active runs.
		cur, err := fs.Read(ctx, botID, store.PathMemoryIndex)
		if err != nil || len(cur) != len(sixKB) {
			t.Fatalf("MEMORY.md mutated while runs were active: len=%d want %d err=%v", len(cur), len(sixKB), err)
		}

		// Now that all runs are terminal, upkeep runs and shrinks MEMORY.md under 4 KB.
		res, err := upk.Run(ctx, botID)
		if err != nil {
			t.Fatalf("Run after terminal: %v", err)
		}
		if res.Outcome != upkeep.OutcomeCompacted || res.BytesAfter >= 4*1024 {
			t.Fatalf("expected compacted under 4KB after runs finished, got %+v", res)
		}
	})

	t.Run("wait_and_run_blocks_until_active_turn_ends", func(t *testing.T) {
		fs, _, clk := openTestStack(t, accountID, botID, true, nil)
		ctx := ports.WithAccount(context.Background(), accountID)

		sixKB, _ := build6KBMemory()
		if _, err := fs.Write(ctx, botID, store.PathMemoryIndex, sixKB, 0, store.Actor{Kind: store.ActorBot, ID: botID}); err != nil {
			t.Fatalf("seed 6KB MEMORY.md: %v", err)
		}

		tracker := upkeep.NewActiveRunTracker()
		tracker.BeginRun(botID, "run_person_turn")

		upk, err := upkeep.NewUpkeeper(upkeep.Config{
			Store:      fs,
			ActiveRuns: tracker,
			Clock:      clk,
		})
		if err != nil {
			t.Fatalf("NewUpkeeper: %v", err)
		}

		type waitOut struct {
			res upkeep.Result
			err error
		}
		doneCh := make(chan waitOut, 1)
		go func() {
			r, e := upk.WaitAndRun(ctx, botID)
			doneCh <- waitOut{res: r, err: e}
		}()

		// Upkeep must still be waiting while the person's turn is active.
		select {
		case got := <-doneCh:
			t.Fatalf("WaitAndRun completed while active run was still in progress: %+v", got)
		case <-time.After(40 * time.Millisecond):
		}

		// Verify MEMORY.md is still 6 KB while run is active.
		stillBig, err := fs.Read(ctx, botID, store.PathMemoryIndex)
		if err != nil || len(stillBig) != len(sixKB) {
			t.Fatalf("MEMORY.md changed during active turn: len=%d want %d", len(stillBig), len(sixKB))
		}

		// End the person's turn -> WaitAndRun immediately proceeds and compacts MEMORY.md.
		tracker.EndRun(botID, "run_person_turn")

		select {
		case got := <-doneCh:
			if got.err != nil {
				t.Fatalf("WaitAndRun after EndRun failed: %v", got.err)
			}
			if got.res.Outcome != upkeep.OutcomeCompacted || got.res.BytesAfter >= 4*1024 {
				t.Fatalf("unexpected WaitAndRun result: %+v", got.res)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("WaitAndRun did not resume after EndRun")
		}
	})

	t.Run("defers_before_commit_if_turn_starts_mid_upkeep_and_respects_cancel", func(t *testing.T) {
		fs, _, clk := openTestStack(t, accountID, botID, true, nil)
		ctx := ports.WithAccount(context.Background(), accountID)

		sixKB, _ := build6KBMemory()
		if _, err := fs.Write(ctx, botID, store.PathMemoryIndex, sixKB, 0, store.Actor{Kind: store.ActorBot, ID: botID}); err != nil {
			t.Fatalf("seed 6KB MEMORY.md: %v", err)
		}

		tracker := upkeep.NewActiveRunTracker()
		drv := &hookDriver{
			fn: func(_ context.Context, _ ports.TurnRequest) (*ports.Message, error) {
				// A person's turn starts while the upkeep model is still thinking.
				tracker.BeginRun(botID, "run_started_mid_upkeep")
				payload, _ := json.Marshal(map[string]any{
					"index":   "# Should not be written during active turn\n",
					"archive": "- Should not be written\n",
				})
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Blocks: []ports.ContentBlock{ports.TextBlock(string(payload))},
				}, nil
			},
		}

		upk, err := upkeep.NewUpkeeper(upkeep.Config{
			Store:        fs,
			UpkeepDriver: drv,
			UpkeepModel:  "fake-upkeep-model",
			ActiveRuns:   tracker,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewUpkeeper: %v", err)
		}

		res, err := upk.Run(ctx, botID)
		if err != nil {
			t.Fatalf("Run mid-turn: %v", err)
		}
		if res.Outcome != upkeep.OutcomeDeferredActiveRun || !res.Deferred {
			t.Fatalf("expected deferred_active_run when turn starts before commit, got %+v", res)
		}
		// Verify neither MEMORY.md nor archive was written.
		got, err := fs.Read(ctx, botID, store.PathMemoryIndex)
		if err != nil || len(got) != len(sixKB) {
			t.Fatalf("MEMORY.md modified despite mid-upkeep active run: len=%d want %d", len(got), len(sixKB))
		}
		if _, err := fs.Read(ctx, botID, store.PathArchive); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("archive must not be created when deferred before commit, err=%v", err)
		}

		// Verify WaitAndRun honors ctx cancellation cleanly while active run persists.
		cancelCtx, cancel := context.WithTimeout(ctx, 35*time.Millisecond)
		defer cancel()
		waitRes, waitErr := upk.WaitAndRun(cancelCtx, botID)
		if !errors.Is(waitErr, context.DeadlineExceeded) || !waitRes.Deferred {
			t.Fatalf("expected DeadlineExceeded + Deferred while waiting, got res=%+v err=%v", waitRes, waitErr)
		}
	})
}

// --- AC-3: session_search hits, isolation, guest-turn scoping, memory-off exclusion, secrets, Postgres SQL, OTel/logs, race safety ---

func TestAC3_SessionSearchHitsIsolationMemorySwitchOffAndTelemetry(t *testing.T) {
	const (
		accountAcme   = "acct_acme"
		accountGlobex = "acct_globex"
		botAtlas      = "bot_atlas"
		botOther      = "bot_other"
	)

	t.Run("sqlite_fts5_search_hits_bot_tenant_and_guest_isolation", func(t *testing.T) {
		_, bs, clk := openTestStack(t, accountAcme, botAtlas, true, nil)
		acmeCtx := ports.WithAccount(context.Background(), accountAcme)
		globexCtx := ports.WithAccount(context.Background(), accountGlobex)

		// Seed second bot in acme and another bot in globex.
		botGlobex := "bot_globex_atlas"
		seedBot(t, acmeCtx, bs, accountAcme, botOther, "OtherBot", true, clk.Now())
		seedBot(t, globexCtx, bs, accountGlobex, botGlobex, "GlobexAtlas", true, clk.Now())

		// Direct conversation for bot_atlas (owner private DM).
		atlasID := botAtlas
		otherID := botOther
		titleRoadmap := "Q2 Robotics Roadmap"
		if err := bs.Conversations().Put(acmeCtx, bots.Conversation{
			ID:        "conv_atlas_dm",
			AccountID: accountAcme,
			BotID:     &atlasID,
			Kind:      "direct",
			Title:     &titleRoadmap,
			CreatedAt: clk.Now(),
		}); err != nil {
			t.Fatalf("put conv_atlas_dm: %v", err)
		}
		putTextMessage(t, acmeCtx, bs, accountAcme, "conv_atlas_dm", "msg_dm_1", "user",
			"We finalized the telemetry budget and executive board compensation plan for Q2.", clk.Now())

		// Tool result message in conv_atlas_dm must NOT be indexed (only text blocks).
		toolBlocks, _ := json.Marshal([]ports.ContentBlock{
			ports.ToolOutputBlock(ports.ToolOutput{ToolCallID: "tc1", Content: "RAW_TOOL_ONLY_SENTINEL_XYZ"}),
		})
		if err := bs.Messages().Put(acmeCtx, bots.Message{
			ID:             "msg_dm_tool",
			AccountID:      accountAcme,
			ConversationID: "conv_atlas_dm",
			Role:           "tool",
			Blocks:         bots.JSON(toolBlocks),
			CreatedAt:      clk.Now().Add(time.Second),
		}); err != nil {
			t.Fatalf("put tool message: %v", err)
		}

		// Second direct conversation for bot_atlas to test ExcludeConversationID.
		if err := bs.Conversations().Put(acmeCtx, bots.Conversation{
			ID:        "conv_atlas_current",
			AccountID: accountAcme,
			BotID:     &atlasID,
			Kind:      "direct",
			CreatedAt: clk.Now().Add(2 * time.Second),
		}); err != nil {
			t.Fatalf("put conv_atlas_current: %v", err)
		}
		putTextMessage(t, acmeCtx, bs, accountAcme, "conv_atlas_current", "msg_cur_1", "assistant",
			"Current thread also mentions telemetry budget.", clk.Now().Add(2*time.Second))

		// Channel where bot_atlas IS a member (`ch_eng`) and channel where bot_atlas is NOT (`ch_exec`).
		if err := bs.Channels().Put(acmeCtx, bots.Channel{
			ID:        "ch_eng",
			AccountID: accountAcme,
			Name:      "Engineering",
			Routing:   "auto",
			Version:   1,
		}); err != nil {
			t.Fatalf("put ch_eng: %v", err)
		}
		if err := bs.ChannelMembers().Put(acmeCtx, bots.ChannelMember{
			ChannelID:  "ch_eng",
			MemberKind: "bot",
			MemberID:   botAtlas,
			AccountID:  accountAcme,
		}); err != nil {
			t.Fatalf("put ch_eng member: %v", err)
		}
		chEng := "ch_eng"
		if err := bs.Conversations().Put(acmeCtx, bots.Conversation{
			ID:        "conv_ch_eng",
			AccountID: accountAcme,
			ChannelID: &chEng,
			Kind:      "channel",
			CreatedAt: clk.Now().Add(3 * time.Second),
		}); err != nil {
			t.Fatalf("put conv_ch_eng: %v", err)
		}
		putTextMessage(t, acmeCtx, bs, accountAcme, "conv_ch_eng", "msg_ch_1", "user",
			"Engineering board deployment schedule for telemetry collector.", clk.Now().Add(3*time.Second))

		if err := bs.Channels().Put(acmeCtx, bots.Channel{
			ID:        "ch_exec",
			AccountID: accountAcme,
			Name:      "Executive",
			Routing:   "auto",
			Version:   1,
		}); err != nil {
			t.Fatalf("put ch_exec: %v", err)
		}
		if err := bs.ChannelMembers().Put(acmeCtx, bots.ChannelMember{
			ChannelID:  "ch_exec",
			MemberKind: "bot",
			MemberID:   botOther,
			AccountID:  accountAcme,
		}); err != nil {
			t.Fatalf("put ch_exec member: %v", err)
		}
		chExec := "ch_exec"
		if err := bs.Conversations().Put(acmeCtx, bots.Conversation{
			ID:        "conv_ch_exec",
			AccountID: accountAcme,
			ChannelID: &chExec,
			Kind:      "channel",
			CreatedAt: clk.Now().Add(4 * time.Second),
		}); err != nil {
			t.Fatalf("put conv_ch_exec: %v", err)
		}
		putTextMessage(t, acmeCtx, bs, accountAcme, "conv_ch_exec", "msg_exec_1", "user",
			"Secret executive board telemetry numbers for OtherBot only.", clk.Now().Add(4*time.Second))

		// Direct conversation for bot_other (same tenant, different bot).
		if err := bs.Conversations().Put(acmeCtx, bots.Conversation{
			ID:        "conv_other_dm",
			AccountID: accountAcme,
			BotID:     &otherID,
			Kind:      "direct",
			CreatedAt: clk.Now().Add(5 * time.Second),
		}); err != nil {
			t.Fatalf("put conv_other_dm: %v", err)
		}
		putTextMessage(t, acmeCtx, bs, accountAcme, "conv_other_dm", "msg_other_1", "user",
			"OtherBot private telemetry budget details.", clk.Now().Add(5*time.Second))

		// Direct conversation for globex tenant.
		if err := bs.Conversations().Put(globexCtx, bots.Conversation{
			ID:        "conv_globex_dm",
			AccountID: accountGlobex,
			BotID:     &botGlobex,
			Kind:      "direct",
			CreatedAt: clk.Now().Add(6 * time.Second),
		}); err != nil {
			t.Fatalf("put conv_globex_dm: %v", err)
		}
		putTextMessage(t, globexCtx, bs, accountGlobex, "conv_globex_dm", "msg_globex_1", "user",
			"Globex confidential telemetry budget plan.", clk.Now().Add(6*time.Second))

		searcher, err := upkeep.NewSessionSearcher(upkeep.SearchConfig{
			Store: bs,
			Clock: clk,
		})
		if err != nil {
			t.Fatalf("NewSessionSearcher: %v", err)
		}

		// 1. Owner search for "telemetry budget" returns bot_atlas's conversations only (excluding current when asked).
		hits, err := searcher.Search(acmeCtx, botAtlas, "telemetry budget", upkeep.SearchOptions{
			ExcludeConversationID: "conv_atlas_current",
		})
		if err != nil {
			t.Fatalf("Search owner: %v", err)
		}
		if len(hits) != 1 || hits[0].ConversationID != "conv_atlas_dm" || hits[0].MessageID != "msg_dm_1" || hits[0].Source != "fts5" {
			t.Fatalf("unexpected owner search hits: %+v", hits)
		}

		// 2. Title search matches conversation title cleanly.
		titleHits, err := searcher.Search(acmeCtx, botAtlas, "Robotics Roadmap", upkeep.SearchOptions{})
		if err != nil || len(titleHits) != 1 || titleHits[0].ConversationID != "conv_atlas_dm" {
			t.Fatalf("expected title match on conv_atlas_dm, got %+v err=%v", titleHits, err)
		}

		// 3. Tool output blocks are NOT indexed.
		toolHits, err := searcher.Search(acmeCtx, botAtlas, "RAW_TOOL_ONLY_SENTINEL_XYZ", upkeep.SearchOptions{})
		if err != nil || len(toolHits) != 0 {
			t.Fatalf("tool_result block must not be indexed, got %+v err=%v", toolHits, err)
		}

		// 4. Special characters / FTS5 operators / SQL injection never cause syntax errors.
		for _, nasty := range []string{
			`telemetry-budget OR NOT (foo:bar*)`,
			`'; DROP TABLE messages; --`,
			`*** ??? """`,
		} {
			if _, err := searcher.Search(acmeCtx, botAtlas, nasty, upkeep.SearchOptions{}); err != nil {
				t.Fatalf("nasty query %q returned error: %v", nasty, err)
			}
		}

		// 5. Channel membership works for owner search: bot_atlas finds ch_eng but NEVER ch_exec, bot_other, or globex.
		boardHits, err := searcher.Search(acmeCtx, botAtlas, "board", upkeep.SearchOptions{})
		if err != nil {
			t.Fatalf("Search board: %v", err)
		}
		seenConvs := make(map[string]bool)
		for _, h := range boardHits {
			seenConvs[h.ConversationID] = true
		}
		if !seenConvs["conv_atlas_dm"] || !seenConvs["conv_ch_eng"] || len(seenConvs) != 2 {
			t.Fatalf("expected only conv_atlas_dm and conv_ch_eng, got %+v", boardHits)
		}

		// 6. Guest turn in ch_eng: returns ONLY ch_eng, NEVER owner's private DM (conv_atlas_dm).
		guestChHits, err := searcher.Search(acmeCtx, botAtlas, "board", upkeep.SearchOptions{
			GuestTurn: true,
			ChannelID: "ch_eng",
		})
		if err != nil {
			t.Fatalf("guest channel Search: %v", err)
		}
		if len(guestChHits) != 1 || guestChHits[0].ConversationID != "conv_ch_eng" {
			t.Fatalf("guest channel turn must only see conv_ch_eng, got %+v", guestChHits)
		}

		// 7. Guest turn with no channel and no conversation fails closed (0 hits).
		guestEmptyHits, err := searcher.Search(acmeCtx, botAtlas, "board", upkeep.SearchOptions{
			GuestTurn: true,
		})
		if err != nil || len(guestEmptyHits) != 0 {
			t.Fatalf("unscoped guest turn must fail closed with 0 hits, got %+v err=%v", guestEmptyHits, err)
		}

		// 8. Guest turn scoped to one conversation sees only that conversation.
		guestConvHits, err := searcher.Search(acmeCtx, botAtlas, "telemetry", upkeep.SearchOptions{
			GuestTurn:      true,
			ConversationID: "conv_ch_eng",
		})
		if err != nil || len(guestConvHits) != 1 || guestConvHits[0].ConversationID != "conv_ch_eng" {
			t.Fatalf("guest conversation-scoped search leaked outside scope: %+v err=%v", guestConvHits, err)
		}
	})

	t.Run("memory_switch_off_excludes_upkeep_and_search_and_hides_tool", func(t *testing.T) {
		fs, bs, clk := openTestStack(t, accountAcme, botAtlas, true, nil)
		ctx := ports.WithAccount(context.Background(), accountAcme)

		sixKB, _ := build6KBMemory()
		if _, err := fs.Write(ctx, botAtlas, store.PathMemoryIndex, sixKB, 0, store.Actor{Kind: store.ActorBot, ID: botAtlas}); err != nil {
			t.Fatalf("seed 6KB MEMORY.md: %v", err)
		}
		atlasID := botAtlas
		if err := bs.Conversations().Put(ctx, bots.Conversation{
			ID:        "conv_mem_off",
			AccountID: accountAcme,
			BotID:     &atlasID,
			Kind:      "direct",
			CreatedAt: clk.Now(),
		}); err != nil {
			t.Fatalf("put conversation: %v", err)
		}
		putTextMessage(t, ctx, bs, accountAcme, "conv_mem_off", "msg_off_1", "user",
			"Findable rocket telemetry launchpad note.", clk.Now())

		searcher, err := upkeep.NewSessionSearcher(upkeep.SearchConfig{Store: bs, Clock: clk})
		if err != nil {
			t.Fatalf("NewSessionSearcher: %v", err)
		}
		ts, err := upkeep.NewSearchToolset(upkeep.SearchToolsetConfig{Searcher: searcher})
		if err != nil {
			t.Fatalf("NewSearchToolset: %v", err)
		}
		upk, err := upkeep.NewUpkeeper(upkeep.Config{Store: fs, Clock: clk})
		if err != nil {
			t.Fatalf("NewUpkeeper: %v", err)
		}

		// With MemoryOn=true: tool registers and returns hits.
		reg := loop.NewToolRegistry()
		registered, err := ts.RegisterForBot(ctx, reg, botAtlas)
		if err != nil || !registered {
			t.Fatalf("RegisterForBot(MemoryOn=true) = (%v, %v)", registered, err)
		}
		toolSpec, ok := reg.Lookup(upkeep.ToolSessionSearch)
		if !ok {
			t.Fatal("session_search not registered when MemoryOn=true")
		}
		args, _ := json.Marshal(map[string]any{"query": "rocket telemetry", "limit": 5})
		toolRes, err := toolSpec.Handler(ctx, loop.ToolContext{
			AccountID: accountAcme,
			BotID:     botAtlas,
			RunID:     "run_search_on",
			Call:      ports.ToolCall{ID: "tc_s1", Name: upkeep.ToolSessionSearch, Arguments: args},
		})
		if err != nil || toolRes.IsError || !strings.Contains(toolRes.Content, "conv_mem_off") {
			t.Fatalf("session_search tool failed when MemoryOn=true: res=%+v err=%v", toolRes, err)
		}

		// Flip MemoryOn=false on the bot.
		botRow, err := bs.Bots().Get(ctx, botAtlas)
		if err != nil {
			t.Fatalf("get bot: %v", err)
		}
		botRow.MemoryOn = false
		botRow.Version++
		if err := bs.Bots().Put(ctx, botRow); err != nil {
			t.Fatalf("disable memory_on: %v", err)
		}

		// 1. Upkeep skips without touching 6 KB MEMORY.md.
		upkRes, err := upk.Run(ctx, botAtlas)
		if err != nil || upkRes.Outcome != upkeep.OutcomeMemoryDisabled || !upkRes.Skipped {
			t.Fatalf("expected memory_disabled skipped upkeep, got res=%+v err=%v", upkRes, err)
		}
		memAfter, err := fs.Read(ctx, botAtlas, store.PathMemoryIndex)
		if err != nil || len(memAfter) != len(sixKB) {
			t.Fatalf("MEMORY.md must stay intact when MemoryOn=false: len=%d want %d", len(memAfter), len(sixKB))
		}

		// 2. SessionSearcher returns empty hits.
		offHits, err := searcher.Search(ctx, botAtlas, "rocket telemetry", upkeep.SearchOptions{})
		if err != nil || len(offHits) != 0 {
			t.Fatalf("SessionSearcher must return empty when MemoryOn=false, got %+v err=%v", offHits, err)
		}

		// 3. RegisterForBot hides/unregisters session_search and direct invocation returns ErrMemoryDisabled.
		registered, err = ts.RegisterForBot(ctx, reg, botAtlas)
		if err != nil || registered {
			t.Fatalf("RegisterForBot(MemoryOn=false) = (%v, %v)", registered, err)
		}
		if _, exists := reg.Lookup(upkeep.ToolSessionSearch); exists {
			t.Fatal("session_search must be unregistered from ToolRegistry when MemoryOn=false")
		}
		if _, err := ts.SessionSearch(ctx, loop.ToolContext{
			AccountID: accountAcme,
			BotID:     botAtlas,
			RunID:     "run_search_off",
		}, upkeep.SessionSearchArgs{Query: "rocket"}); !errors.Is(err, store.ErrMemoryDisabled) {
			t.Fatalf("expected ErrMemoryDisabled on direct SessionSearch, got %v", err)
		}
	})

	t.Run("secret_scrubbing_semantic_provider_postgres_sql_and_otel_logs", func(t *testing.T) {
		namedSecret := "search-secret-token+77/xyz"
		exporter := tracetest.NewInMemoryExporter()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
		defer func() { _ = tp.Shutdown(context.Background()) }()

		var logBuf bytes.Buffer
		tel := &telemetry.Providers{
			TracerProvider: tp,
			Logger:         slog.New(slog.NewJSONHandler(&logBuf, nil)),
		}

		fs, bs, clk := openTestStack(t, accountAcme, botAtlas, true, nil)
		ctx := ports.WithAccount(context.Background(), accountAcme)
		seedBot(t, ctx, bs, accountAcme, botOther, "OtherBot", true, clk.Now())

		atlasID := botAtlas
		otherID := botOther
		if err := bs.Conversations().Put(ctx, bots.Conversation{
			ID:        "conv_sec",
			AccountID: accountAcme,
			BotID:     &atlasID,
			Kind:      "direct",
			CreatedAt: clk.Now(),
		}); err != nil {
			t.Fatalf("put conv_sec: %v", err)
		}
		if err := bs.Conversations().Put(ctx, bots.Conversation{
			ID:        "conv_other_sec",
			AccountID: accountAcme,
			BotID:     &otherID,
			Kind:      "direct",
			CreatedAt: clk.Now(),
		}); err != nil {
			t.Fatalf("put conv_other_sec: %v", err)
		}
		putTextMessage(t, ctx, bs, accountAcme, "conv_sec", "msg_sec_1", "user",
			"Deployment checklist: Bearer eyJhbGciOiJIUzI1NiJ9.payload9876543210.sig9876543210 and key sk-9876543210abcdefghij9876543210 and named "+namedSecret+" and Cookie: sid=secretcookie123 and https://admin:pgsecret99@db.local:5432/prod",
			clk.Now())

		// Optional semantic provider tries to inject a cross-bot hit + a valid hit containing a secret.
		sem := &stubSemanticProvider{
			hits: []upkeep.SessionHit{
				{
					ConversationID: "conv_other_sec",
					MessageID:      "msg_cross_bot",
					Role:           "user",
					Snippet:        "Leaked cross-bot semantic hit",
					Score:          99.0,
					CreatedAt:      clk.Now(),
				},
				{
					ConversationID: "conv_sec",
					MessageID:      "msg_sem_valid",
					Role:           "assistant",
					Snippet:        "Semantic deployment checklist note with x-bf-vk: vk-sem-secret-555 and " + namedSecret,
					Score:          5.0,
					CreatedAt:      clk.Now(),
				},
			},
		}

		searcher, err := upkeep.NewSessionSearcher(upkeep.SearchConfig{
			Store:     bs,
			Semantic:  sem,
			Secrets:   []contextasm.NamedSecret{{Name: "deploy_tok", Value: namedSecret}},
			Clock:     clk,
			Telemetry: tel,
		})
		if err != nil {
			t.Fatalf("NewSessionSearcher: %v", err)
		}
		ts, err := upkeep.NewSearchToolset(upkeep.SearchToolsetConfig{
			Searcher:  searcher,
			Telemetry: tel,
		})
		if err != nil {
			t.Fatalf("NewSearchToolset: %v", err)
		}

		// Searching for the raw secret itself returns no FTS hits (scrubbed before indexing).
		res, err := ts.SessionSearch(ctx, loop.ToolContext{
			AccountID: accountAcme,
			BotID:     botAtlas,
			RunID:     "run_otel_search",
		}, upkeep.SessionSearchArgs{Query: "Deployment checklist"})
		if err != nil {
			t.Fatalf("SessionSearch: %v", err)
		}
		if len(res.Hits) != 2 {
			t.Fatalf("expected 2 hits (1 FTS5 + 1 valid semantic; cross-bot dropped), got %+v", res.Hits)
		}
		for _, h := range res.Hits {
			if h.ConversationID == "conv_other_sec" {
				t.Fatalf("cross-bot semantic hit leaked: %+v", h)
			}
			for _, forbidden := range []string{
				"payload9876543210",
				"sk-9876543210abcdefghij9876543210",
				namedSecret,
				"secretcookie123",
				"pgsecret99",
				"vk-sem-secret-555",
			} {
				if strings.Contains(h.Snippet, forbidden) {
					t.Errorf("secret %q leaked in search hit snippet: %q", forbidden, h.Snippet)
				}
			}
		}

		// Also run upkeep with telemetry to verify spans and logs for both paths.
		sixKB, _ := build6KBMemory()
		if _, err := fs.Write(ctx, botAtlas, store.PathMemoryIndex, sixKB, 0, store.Actor{Kind: store.ActorBot, ID: botAtlas}); err != nil {
			t.Fatalf("seed MEMORY.md: %v", err)
		}
		upk, err := upkeep.NewUpkeeper(upkeep.Config{
			Store:     fs,
			Clock:     clk,
			Telemetry: tel,
		})
		if err != nil {
			t.Fatalf("NewUpkeeper: %v", err)
		}
		if _, err := upk.Run(ctx, botAtlas, upkeep.RunOptions{RunID: "run_otel_upkeep"}); err != nil {
			t.Fatalf("Upkeeper.Run: %v", err)
		}

		// Verify OTel spans recorded.
		spanNames := make(map[string]bool)
		for _, sp := range exporter.GetSpans() {
			spanNames[sp.Name] = true
		}
		for _, wantSpan := range []string{"memory.search.session", "tools.memory.session_search", "memory.upkeep.run"} {
			if !spanNames[wantSpan] {
				t.Errorf("expected OTel span %q, got %v", wantSpan, spanNames)
			}
		}

		// Verify structured logs emit mem.mem_upkeep with IDs & outcome, NEVER query, message content, or secrets.
		logs := logBuf.String()
		if !strings.Contains(logs, upkeep.EventMemUpkeep) {
			t.Fatalf("expected %q log event, got: %s", upkeep.EventMemUpkeep, logs)
		}
		for _, mustNotLog := range []string{
			"Deployment checklist",
			"Project fact 01",
			namedSecret,
			"sk-9876543210abcdefghij9876543210",
			"pgsecret99",
		} {
			if strings.Contains(logs, mustNotLog) {
				t.Errorf("structured logs must never contain content/query/secret %q:\n%s", mustNotLog, logs)
			}
		}

		// Verify Postgres full-text search SQL builder structure, tenant/bot/guest scoping, and limit clamp.
		pgSQL, pgArgs, ok := upkeep.BuildPostgresSearchQuery(accountAcme, botAtlas, "quarterly roadmap", upkeep.SearchOptions{
			Limit:     500, // clamped to MaxSearchLimit (100)
			GuestTurn: true,
			ChannelID: "ch_eng",
		})
		if !ok {
			t.Fatal("BuildPostgresSearchQuery returned ok=false for valid guest channel query")
		}
		for _, mustContain := range []string{
			"to_tsvector('english'",
			"plainto_tsquery('english'",
			"ts_rank_cd(",
			"ts_headline(",
			"m.account_id = ?",
			"c.bot_id = ?",
			"channel_members",
			"c.channel_id = ?",
			"LOWER(c.kind) <> 'direct'",
			"LIMIT ?",
		} {
			if !strings.Contains(pgSQL, mustContain) {
				t.Errorf("Postgres FTS SQL missing %q:\n%s", mustContain, pgSQL)
			}
		}
		if gotLimit, ok := pgArgs[len(pgArgs)-1].(int); !ok || gotLimit != upkeep.MaxSearchLimit {
			t.Fatalf("expected clamped limit %d, got %v", upkeep.MaxSearchLimit, pgArgs[len(pgArgs)-1])
		}
		// Unscoped guest turn must fail closed on Postgres SQL builder too.
		if _, _, ok := upkeep.BuildPostgresSearchQuery(accountAcme, botAtlas, "roadmap", upkeep.SearchOptions{GuestTurn: true}); ok {
			t.Fatal("BuildPostgresSearchQuery must fail closed on unscoped guest turn")
		}
	})

	t.Run("concurrent_upkeep_and_search_race_safe", func(t *testing.T) {
		fs, bs, clk := openTestStack(t, accountAcme, botAtlas, true, nil)
		ctx := ports.WithAccount(context.Background(), accountAcme)

		sixKB, _ := build6KBMemory()
		if _, err := fs.Write(ctx, botAtlas, store.PathMemoryIndex, sixKB, 0, store.Actor{Kind: store.ActorBot, ID: botAtlas}); err != nil {
			t.Fatalf("seed 6KB MEMORY.md: %v", err)
		}
		atlasID := botAtlas
		if err := bs.Conversations().Put(ctx, bots.Conversation{
			ID:        "conv_race",
			AccountID: accountAcme,
			BotID:     &atlasID,
			Kind:      "direct",
			CreatedAt: clk.Now(),
		}); err != nil {
			t.Fatalf("put conv_race: %v", err)
		}
		putTextMessage(t, ctx, bs, accountAcme, "conv_race", "msg_race_1", "user",
			"Concurrent search safety verification message.", clk.Now())

		upk, err := upkeep.NewUpkeeper(upkeep.Config{Store: fs, Clock: clk})
		if err != nil {
			t.Fatalf("NewUpkeeper: %v", err)
		}
		searcher, err := upkeep.NewSessionSearcher(upkeep.SearchConfig{Store: bs, Clock: clk})
		if err != nil {
			t.Fatalf("NewSessionSearcher: %v", err)
		}

		var (
			wg        sync.WaitGroup
			compacted atomic.Int32
		)
		start := make(chan struct{})
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				res, runErr := upk.Run(ctx, botAtlas)
				if runErr != nil && !errors.Is(runErr, store.ErrConflict) {
					t.Errorf("concurrent upkeep unexpected err: %v", runErr)
					return
				}
				if res.Outcome == upkeep.OutcomeCompacted {
					compacted.Add(1)
				}
			}()
		}
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				hits, sErr := searcher.Search(ctx, botAtlas, "Concurrent search safety", upkeep.SearchOptions{})
				if sErr != nil {
					t.Errorf("concurrent search err: %v", sErr)
					return
				}
				if len(hits) != 1 {
					t.Errorf("expected 1 hit, got %d", len(hits))
				}
			}()
		}
		close(start)
		wg.Wait()

		if compacted.Load() != 1 {
			t.Fatalf("expected exactly 1 compaction winner across concurrent triggers, got %d", compacted.Load())
		}
		after, err := fs.Read(ctx, botAtlas, store.PathMemoryIndex)
		if err != nil || len(after) >= 4*1024 {
			t.Fatalf("expected MEMORY.md < 4 KB after concurrent upkeep, got len=%d err=%v", len(after), err)
		}
	})
}
