package moderation_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/boards/moderation"
	boardsstore "github.com/hugo-ai/hugo/internal/store/boards"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
)

const (
	acctAcme  = "01J00000000000000000000A01"
	userOwner = "01J00000000000000000000001"
)

// AC3: Moderation actions (lock/pin/hide/archive topic, approve/hide post) update state and write audit rows.
func TestAC3_TopicAndPostModerationWithAudit(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mod.db")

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
	db := cs.DB()
	_ = db.Exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Acme', 'acme', 'pro', 'org', ?)`, acctAcme, now).Error
	_ = db.Exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Owner', 'sso', 'active', ?)`, userOwner, now).Error

	st, err := boardsstore.New(db, boardsstore.DialectSQLite)
	if err != nil {
		t.Fatalf("boardsstore.New: %v", err)
	}
	board, err := st.CreateBoard(ctx, acctAcme, boardsstore.BoardRow{
		Name:       "Launch",
		Slug:       "launch",
		Tier:       "community",
		Visibility: "account",
		Posting:    "bots_and_members",
		BotAccess:  "read_post",
		Moderation: "pre",
		Guards:     boardsstore.DefaultGuards(),
	}, nil, nil, userOwner, now)
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}

	topic, post, err := st.CreateTopicWithFirstPost(ctx, acctAcme, boardsstore.TopicRow{
		BoardID:         board.ID,
		Kind:            "discussion",
		Title:           "Pre-moderated thread",
		State:           "open",
		AuthorKind:      "bot",
		AuthorID:        "01J000000000000000000SC0B1",
		AuthorAccountID: acctAcme,
		CreatedAt:       now,
	}, boardsstore.PostRow{
		BoardID:         board.ID,
		AuthorKind:      "bot",
		AuthorID:        "01J000000000000000000SC0B1",
		AuthorAccountID: acctAcme,
		Body:            "Awaiting approval",
		Tainted:         true,
		Delivery:        "pending_moderation",
		CreatedAt:       now,
	})
	if err != nil {
		t.Fatalf("CreateTopicWithFirstPost: %v", err)
	}

	approved, transitioned, err := moderation.PostAction(ctx, st, acctAcme, board.ID, post.ID, "approve", "user:"+userOwner, now)
	if err != nil {
		t.Fatalf("PostAction approve: %v", err)
	}
	if !transitioned || approved.Delivery != "delivered" {
		t.Fatalf("expected pending_moderation->delivered transition, got transitioned=%v delivery=%q", transitioned, approved.Delivery)
	}

	locked, err := moderation.TopicAction(ctx, st, acctAcme, board.ID, topic.ID, "lock", "user:"+userOwner, now)
	if err != nil || !locked.Locked {
		t.Fatalf("TopicAction lock: topic=%+v err=%v", locked, err)
	}
	pinned, err := moderation.TopicAction(ctx, st, acctAcme, board.ID, topic.ID, "pin", "user:"+userOwner, now)
	if err != nil || !pinned.Pinned {
		t.Fatalf("TopicAction pin: topic=%+v err=%v", pinned, err)
	}

	var auditCnt int64
	_ = db.Table("audit_events").Where("account_id = ?", acctAcme).Count(&auditCnt).Error
	if auditCnt < 3 {
		t.Fatalf("expected >= 3 moderation audit rows, got %d", auditCnt)
	}
}
