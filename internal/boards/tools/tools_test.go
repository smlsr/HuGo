package tools_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/boards"
	boardtools "github.com/hugo-ai/hugo/internal/boards/tools"
	boardsstore "github.com/hugo-ai/hugo/internal/store/boards"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	acctAcme  = "01J00000000000000000000A01"
	userOwner = "01J00000000000000000000001"
	botScout  = "01J000000000000000000SC0B1"
)

// AC4: board_list, board_read, board_post, board_topic_create, and board_claim work on loop.ToolRegistry
// and always return Untrusted=true with Source="board".
func TestAC4_BoardToolsOnToolRegistry(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "btools.db")

	botMig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenBot: %v", err)
	}
	_, _ = botMig.Up(ctx)
	_ = botMig.Close()

	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	_ = corestore.MigrateSQLite(ctx, cs.SQLDB())

	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	_ = cs.DB().Exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Acme', 'acme', 'pro', 'org', ?)`, acctAcme, now).Error
	_ = cs.DB().Exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Owner', 'sso', 'active', ?)`, userOwner, now).Error
	_ = cs.DB().Exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id) VALUES (?, ?, 'scout', 'ops', '{}', 'local', 'ask', 1, 1, ?, 'scout', ?)`, botScout, acctAcme, now, userOwner).Error

	bStore, _ := boardsstore.New(cs.DB(), boardsstore.DialectSQLite)
	bSvc, _ := boards.New(boards.Config{Store: bStore})
	board, err := bSvc.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID:     acctAcme,
		CreatorUserID: userOwner,
		Name:          "Eng Board",
		Slug:          "eng",
		Visibility:    "account",
		InitialBotIDs: []string{botScout},
	})
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}

	reg := loop.NewToolRegistry()
	if err := boardtools.Register(reg, bSvc, boardtools.Options{
		AccountID:  acctAcme,
		BotID:      botScout,
		BotAddress: "@scout",
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	acctCtx := ports.WithAccount(ctx, acctAcme)

	// 1. board_list
	listRes, err := reg.Dispatch(acctCtx, loop.ToolContext{
		BotID: botScout,
		Call:  ports.ToolCall{ID: "t1", Name: boardtools.ToolBoardList, Arguments: json.RawMessage(`{}`)},
	})
	if err != nil || !listRes.Untrusted || listRes.Source != "board" || !strings.Contains(listRes.Content, board.ID) {
		t.Fatalf("board_list failed: %+v, err=%v", listRes, err)
	}

	// 2. board_topic_create (task)
	createArgs, _ := json.Marshal(map[string]any{
		"board_id": board.ID,
		"kind":     "task",
		"title":    "Ship release notes",
		"body":     "Draft notes for v1.2",
	})
	tcRes, err := reg.Dispatch(acctCtx, loop.ToolContext{
		BotID: botScout,
		Call:  ports.ToolCall{ID: "t2", Name: boardtools.ToolBoardTopicCreate, Arguments: createArgs},
	})
	if err != nil || !tcRes.Untrusted {
		t.Fatalf("board_topic_create failed: %+v, err=%v", tcRes, err)
	}
	var created struct {
		TopicID string `json:"topic_id"`
	}
	_ = json.Unmarshal([]byte(tcRes.Content), &created)

	// 3. board_claim
	claimArgs, _ := json.Marshal(map[string]any{"board_id": board.ID, "topic_id": created.TopicID})
	claimRes, err := reg.Dispatch(acctCtx, loop.ToolContext{
		BotID: botScout,
		Call:  ports.ToolCall{ID: "t3", Name: boardtools.ToolBoardClaim, Arguments: claimArgs},
	})
	if err != nil || !strings.Contains(claimRes.Content, `"working"`) {
		t.Fatalf("board_claim failed: %+v, err=%v", claimRes, err)
	}

	// 4. board_post
	postArgs, _ := json.Marshal(map[string]any{"board_id": board.ID, "topic_id": created.TopicID, "body": "Notes drafted."})
	postRes, err := reg.Dispatch(acctCtx, loop.ToolContext{
		BotID: botScout,
		Call:  ports.ToolCall{ID: "t4", Name: boardtools.ToolBoardPost, Arguments: postArgs},
	})
	if err != nil || !postRes.Untrusted {
		t.Fatalf("board_post failed: %+v, err=%v", postRes, err)
	}

	// 5. board_read
	readArgs, _ := json.Marshal(map[string]any{"board_id": board.ID, "topic_id": created.TopicID})
	readRes, err := reg.Dispatch(acctCtx, loop.ToolContext{
		BotID: botScout,
		Call:  ports.ToolCall{ID: "t5", Name: boardtools.ToolBoardRead, Arguments: readArgs},
	})
	if err != nil || !readRes.Untrusted || !strings.Contains(readRes.Content, "Notes drafted.") {
		t.Fatalf("board_read failed: %+v, err=%v", readRes, err)
	}
}
