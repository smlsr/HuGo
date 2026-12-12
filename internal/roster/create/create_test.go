// Ticket: ROS-CREATE
package create_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/roster/create"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	"github.com/hugo-ai/hugo/internal/store/computers"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tools/ask"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

const (
	acctAcme  = "01ACCT0000000000000000ACME"
	acctOther = "01ACCT000000000000000OTHER"
)

type fakeHarness struct {
	svc        *create.Service
	bots       *corefakes.MemoryRepo[bots.Bot]
	grants     *corefakes.MemoryRepo[bots.BotGrant]
	memFiles   *corefakes.MemoryRepo[bots.MemoryFile]
	routines   *corefakes.MemoryRepo[storeroutines.Routine]
	triggers   *corefakes.MemoryRepo[storeroutines.RoutineTrigger]
	computers  *corefakes.MemoryRepo[computers.Computer]
	tx         *corefakes.MemoryTx
	bus        *corefakes.MemoryBus
	clock      *corefakes.FakeClock
	logBuf     *bytes.Buffer
	skillIdxMu sync.Mutex
	skillIdxs  map[string]*loader.Index
}

func newFakeHarness(t *testing.T, driver ports.Driver, knownSecrets ...string) *fakeHarness {
	t.Helper()
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)

	botRepo := corefakes.NewMemoryRepo(func(b bots.Bot) string { return b.ID })
	grantRepo := corefakes.NewMemoryRepo(
		func(g bots.BotGrant) string { return g.ID },
		corefakes.WithFilterMatch(func(g bots.BotGrant, k, v string) bool {
			return k == "bot_id" && g.BotID == v
		}),
	)
	memRepo := corefakes.NewMemoryRepo(
		func(m bots.MemoryFile) string { return m.BotID + ":" + m.Path },
		corefakes.WithFilterMatch(func(m bots.MemoryFile, k, v string) bool {
			return (k == "bot_id" && m.BotID == v) || (k == "path" && m.Path == v)
		}),
	)
	routineRepo := corefakes.NewMemoryRepo(
		func(r storeroutines.Routine) string { return r.ID },
		corefakes.WithFilterMatch(func(r storeroutines.Routine, k, v string) bool {
			return k == "bot_id" && r.BotID == v
		}),
	)
	triggerRepo := corefakes.NewMemoryRepo(
		func(tr storeroutines.RoutineTrigger) string { return tr.ID },
		corefakes.WithFilterMatch(func(tr storeroutines.RoutineTrigger, k, v string) bool {
			return k == "routine_id" && tr.RoutineID == v
		}),
	)
	computerRepo := corefakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })
	tx := corefakes.NewMemoryTx()
	bus := corefakes.NewMemoryBus(clk)

	var logBuf bytes.Buffer
	logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

	h := &fakeHarness{
		bots:      botRepo,
		grants:    grantRepo,
		memFiles:  memRepo,
		routines:  routineRepo,
		triggers:  triggerRepo,
		computers: computerRepo,
		tx:        tx,
		bus:       bus,
		clock:     clk,
		logBuf:    &logBuf,
		skillIdxs: make(map[string]*loader.Index),
	}

	svc, err := create.New(create.Config{
		Bots:        botRepo,
		Grants:      grantRepo,
		MemoryFiles: memRepo,
		Routines:    routineRepo,
		Triggers:    triggerRepo,
		Computers:   computerRepo,
		Tx:          tx,
		Bus:         bus,
		Driver:      driver,
		SkillIndexForBot: func(botID string) *loader.Index {
			h.skillIdxMu.Lock()
			defer h.skillIdxMu.Unlock()
			idx, ok := h.skillIdxs[botID]
			if !ok {
				idx = loader.NewIndex()
				h.skillIdxs[botID] = idx
			}
			return idx
		},
		DefaultTimezone: "America/New_York",
		KnownSecrets:    knownSecrets,
		Clock:           clk,
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("create.New: %v", err)
	}
	h.svc = svc
	return h
}

func acctCtx(accountID string) context.Context {
	return ports.WithAccount(context.Background(), accountID)
}

func newInboxTriageFakeDriver(t *testing.T, extraFourthQuestion bool) ports.Driver {
	t.Helper()
	const prompt = "I need a bot that triages my inbox every morning"

	steps := []enginefake.ScriptStep{
		{
			ToolCalls: []enginefake.ScriptToolCall{{
				ID:        "call_q1",
				Name:      ask.ToolAskUser,
				Arguments: json.RawMessage(`{"prompt":"Which inbox should this bot triage?","choices":["Gmail","Outlook"]}`),
			}},
		},
		{
			ToolCalls: []enginefake.ScriptToolCall{{
				ID:        "call_q2",
				Name:      ask.ToolAskUser,
				Arguments: json.RawMessage(`{"prompt":"What time every morning should triage run?","choices":["8:00 AM","9:00 AM"],"allow_free_text":true}`),
			}},
		},
		{
			ToolCalls: []enginefake.ScriptToolCall{{
				ID:        "call_q3",
				Name:      ask.ToolAskUser,
				Arguments: json.RawMessage(`{"prompt":"How should external replies be handled?","choices":["Ask before sending","Auto-draft only"]}`),
			}},
		},
	}

	if extraFourthQuestion {
		// Misbehaving model attempts to emit a 4th question card; setup flow must reject it and force propose_bot.
		steps = append(steps,
			enginefake.ScriptStep{
				ToolCalls: []enginefake.ScriptToolCall{{
					ID:        "call_q4_illegal",
					Name:      ask.ToolAskUser,
					Arguments: json.RawMessage(`{"prompt":"Wait, one more question?","choices":["Yes","No"]}`),
				}},
			},
			enginefake.ScriptStep{
				ToolCalls: []enginefake.ScriptToolCall{{
					ID:   "call_propose_after_cap",
					Name: create.ToolProposeBot,
					Arguments: json.RawMessage(`{
						"name": "Inbox Triage",
						"instructions": "Triage unread inbox threads every morning and draft concise replies for human approval.",
						"model": "hugo/smart",
						"computer": {"provider": "docker", "size": "small", "placement": "host"},
						"approval_mode": "ask",
						"memory_on": true,
						"tools": ["gmail", "memory", "routines"],
						"first_routine": {
							"name": "Morning inbox triage",
							"instruction": "Read unread messages, label urgent items, and summarize action items.",
							"schedule": "every morning",
							"tz": "America/New_York"
						},
						"summary": "Daily Gmail triage bot with morning routine."
					}`),
				}},
			},
		)
	} else {
		steps = append(steps, enginefake.ScriptStep{
			ToolCalls: []enginefake.ScriptToolCall{{
				ID:   "call_propose",
				Name: create.ToolProposeBot,
				Arguments: json.RawMessage(`{
					"name": "Inbox Triage",
					"instructions": "Triage unread Gmail threads every morning, prioritize urgent items, and draft replies for approval.",
					"models": {
						"main": {"engine": "hugo", "model": "claude-sonnet-4-6", "effort": "medium"},
						"approval": {"engine": "hugo", "model": "claude-haiku-4-5"}
					},
					"computer": {"provider": "docker", "size": "small", "placement": "host"},
					"approval_mode": "ask",
					"memory_on": true,
					"tools": {"mcp": ["gmail"], "builtin": ["memory", "routines"]},
					"first_routine": {
						"name": "Morning inbox triage",
						"instruction": "Scan unread emails from the past 24 hours, summarize priorities, and draft replies.",
						"schedule": "every morning",
						"tz": "America/New_York"
					},
					"summary": "Monitors Gmail every morning and drafts replies for your approval."
				}`),
			}},
		})
	}

	return enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
		Models: []ports.ModelInfo{{
			ID:        "claude-sonnet-4-6",
			ToolCalls: true,
		}},
		Scripts: []enginefake.Script{{
			Name:  "inbox-triage-setup",
			Match: enginefake.ScriptMatch{Prompt: prompt},
			Steps: steps,
		}},
	}))
}

// TestAC1_DescribeInboxTriageBotFlowCreatesNamedBotWithOneRoutine verifies AC-1:
// Given `I need a bot that triages my inbox every morning`, when the flow
// completes and the proposal is accepted, then a named bot with one routine exists.
func TestAC1_DescribeInboxTriageBotFlowCreatesNamedBotWithOneRoutine(t *testing.T) {
	ctx := acctCtx(acctAcme)
	drv := newInboxTriageFakeDriver(t, false)
	h := newFakeHarness(t, drv)

	// Subscribe to config.changed bus events to verify event emission on acceptance.
	configChangedTopic := (gen.ConfigChangedEvent{}).Type()
	sub, err := h.bus.Subscribe(ctx, configChangedTopic)
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	// Step 0: Start describe flow.
	sess, err := h.svc.StartDescribe(ctx, create.StartDescribeInput{
		Description: "I need a bot that triages my inbox every morning",
		Timezone:    "America/New_York",
		Actor:       "owner@acme.test",
		Origin:      "user",
	})
	if err != nil {
		t.Fatalf("StartDescribe: %v", err)
	}
	if sess.Status != create.SessionWaitingQuestion || sess.CurrentQuestion == nil {
		t.Fatalf("expected waiting_question with card, got status=%s card=%v", sess.Status, sess.CurrentQuestion)
	}
	if sess.QuestionsAsked != 0 {
		t.Fatalf("QuestionsAsked = %d, want 0 before first answer", sess.QuestionsAsked)
	}

	// F2 safety: untrusted/non-human sources cannot answer setup question cards.
	for _, tc := range []struct {
		name string
		in   create.AnswerSetupQuestionInput
	}{
		{
			name: "untrusted flag",
			in:   create.AnswerSetupQuestionInput{SessionID: sess.ID, CardID: sess.CurrentQuestion.ID, Selected: "Gmail", AnsweredBy: "owner@acme.test", Untrusted: true},
		},
		{
			name: "email origin",
			in:   create.AnswerSetupQuestionInput{SessionID: sess.ID, CardID: sess.CurrentQuestion.ID, Selected: "Gmail", AnsweredBy: "owner@acme.test", Origin: "email"},
		},
		{
			name: "bot actor prefix",
			in:   create.AnswerSetupQuestionInput{SessionID: sess.ID, CardID: sess.CurrentQuestion.ID, Selected: "Gmail", AnsweredBy: "bot:atlas", Origin: "user"},
		},
	} {
		t.Run("reject_untrusted_answer_"+tc.name, func(t *testing.T) {
			if _, err := h.svc.AnswerSetupQuestion(ctx, tc.in); !errors.Is(err, create.ErrUntrustedActor) {
				t.Fatalf("expected ErrUntrustedActor, got %v", err)
			}
		})
	}

	// Tenant isolation: another account cannot inspect or answer this setup session.
	if _, err := h.svc.GetSetupSession(acctCtx(acctOther), sess.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetSetupSession err = %v, want ErrNotFound", err)
	}

	// Answer Q1 -> Q2.
	sess, err = h.svc.AnswerSetupQuestion(ctx, create.AnswerSetupQuestionInput{
		SessionID:  sess.ID,
		CardID:     sess.CurrentQuestion.ID,
		Selected:   "Gmail",
		AnsweredBy: "owner@acme.test",
		Origin:     "user",
	})
	if err != nil {
		t.Fatalf("Answer Q1: %v", err)
	}
	if sess.Status != create.SessionWaitingQuestion || sess.QuestionsAsked != 1 || sess.CurrentQuestion == nil {
		t.Fatalf("after Q1: status=%s asked=%d card=%v", sess.Status, sess.QuestionsAsked, sess.CurrentQuestion)
	}

	// Answer Q2 -> Q3.
	sess, err = h.svc.AnswerSetupQuestion(ctx, create.AnswerSetupQuestionInput{
		SessionID:  sess.ID,
		CardID:     sess.CurrentQuestion.ID,
		Selected:   "8:00 AM",
		AnsweredBy: "owner@acme.test",
		Origin:     "user",
	})
	if err != nil {
		t.Fatalf("Answer Q2: %v", err)
	}
	if sess.Status != create.SessionWaitingQuestion || sess.QuestionsAsked != 2 || sess.CurrentQuestion == nil {
		t.Fatalf("after Q2: status=%s asked=%d card=%v", sess.Status, sess.QuestionsAsked, sess.CurrentQuestion)
	}

	// Answer Q3 -> ProposalCard.
	sess, err = h.svc.AnswerSetupQuestion(ctx, create.AnswerSetupQuestionInput{
		SessionID:  sess.ID,
		CardID:     sess.CurrentQuestion.ID,
		Selected:   "Ask before sending",
		AnsweredBy: "owner@acme.test",
		Origin:     "user",
	})
	if err != nil {
		t.Fatalf("Answer Q3: %v", err)
	}
	if sess.Status != create.SessionWaitingProposal || sess.Proposal == nil {
		t.Fatalf("after Q3: expected waiting_proposal, got status=%s proposal=%v", sess.Status, sess.Proposal)
	}
	if sess.QuestionsAsked != 3 {
		t.Fatalf("QuestionsAsked = %d, want 3", sess.QuestionsAsked)
	}
	if sess.Proposal.Name == "" || sess.Proposal.Instructions == "" || sess.Proposal.FirstRoutine == nil {
		t.Fatalf("proposal missing required fields: %+v", sess.Proposal)
	}

	// Verify human can edit the proposal card before accepting.
	editedName := "Morning Inbox Triage"
	sess, err = h.svc.EditProposal(ctx, create.EditProposalInput{
		SessionID: sess.ID,
		Patch:     create.ProposalPatch{Name: &editedName},
		EditedBy:  "owner@acme.test",
		Origin:    "user",
	})
	if err != nil {
		t.Fatalf("EditProposal: %v", err)
	}
	if sess.Proposal.Name != editedName {
		t.Fatalf("edited proposal name = %q, want %q", sess.Proposal.Name, editedName)
	}

	// F2 safety: untrusted actor cannot accept the proposal.
	if _, err := h.svc.AcceptProposal(ctx, create.AcceptProposalInput{
		SessionID:  sess.ID,
		AcceptedBy: "mcp:rogue",
		Origin:     "mcp",
		Untrusted:  true,
	}); !errors.Is(err, create.ErrUntrustedActor) {
		t.Fatalf("untrusted AcceptProposal err = %v, want ErrUntrustedActor", err)
	}

	// Accept proposal -> named bot + 1 routine persisted atomically.
	accepted, err := h.svc.AcceptProposal(ctx, create.AcceptProposalInput{
		SessionID:      sess.ID,
		AcceptedBy:     "owner@acme.test",
		Origin:         "user",
		IdempotencyKey: "accept-inbox-triage-1",
	})
	if err != nil {
		t.Fatalf("AcceptProposal: %v", err)
	}
	if accepted.Status != create.SessionAccepted || accepted.Created == nil {
		t.Fatalf("expected accepted session with Created bot, got %+v", accepted)
	}
	if accepted.Created.Bot.Name != editedName {
		t.Fatalf("created bot name = %q, want %q", accepted.Created.Bot.Name, editedName)
	}
	if len(accepted.Created.Routines) != 1 {
		t.Fatalf("created routines = %d, want 1", len(accepted.Created.Routines))
	}

	// Verify persisted records in backing repositories.
	storedBot, err := h.bots.Get(ctx, accepted.Created.Bot.ID)
	if err != nil {
		t.Fatalf("bots.Get: %v", err)
	}
	if storedBot.Name != editedName || storedBot.AccountID != acctAcme {
		t.Fatalf("stored bot mismatch: %+v", storedBot)
	}
	storedRoutines, err := h.routines.List(ctx, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("routines.List: %v", err)
	}
	if len(storedRoutines.Items) != 1 {
		t.Fatalf("persisted routine count = %d, want 1", len(storedRoutines.Items))
	}
	if storedRoutines.Items[0].BotID != storedBot.ID || !storedRoutines.Items[0].Enabled {
		t.Fatalf("persisted routine mismatch: %+v", storedRoutines.Items[0])
	}
	storedTriggers, err := h.triggers.List(ctx, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("triggers.List: %v", err)
	}
	if len(storedTriggers.Items) != 1 || storedTriggers.Items[0].Kind != string(fire.TriggerSchedule) {
		t.Fatalf("persisted triggers = %+v, want 1 schedule trigger", storedTriggers.Items)
	}
	storedSoul, err := h.memFiles.Get(ctx, storedBot.ID+":SOUL.md")
	if err != nil {
		t.Fatalf("SOUL.md not persisted: %v", err)
	}
	if storedSoul.Content != storedBot.Instructions {
		t.Fatalf("SOUL.md content mismatch")
	}

	// Idempotent retry returns the same created bot without creating duplicates.
	replayed, err := h.svc.AcceptProposal(ctx, create.AcceptProposalInput{
		SessionID:      sess.ID,
		AcceptedBy:     "owner@acme.test",
		Origin:         "user",
		IdempotencyKey: "accept-inbox-triage-1",
	})
	if err != nil {
		t.Fatalf("AcceptProposal replay: %v", err)
	}
	if replayed.Created.Bot.ID != accepted.Created.Bot.ID {
		t.Fatalf("idempotent replay returned different bot ID: %q vs %q", replayed.Created.Bot.ID, accepted.Created.Bot.ID)
	}
	allBots, _ := h.bots.List(ctx, ports.ListOpts{Limit: 20})
	if len(allBots.Items) != 1 {
		t.Fatalf("bot count after idempotent replay = %d, want 1", len(allBots.Items))
	}

	// Verify config.changed event was published on the bus.
	select {
	case msg := <-sub.Messages():
		var env gen.EventEnvelope
		if err := json.Unmarshal(msg.Payload, &env); err != nil {
			t.Fatalf("unmarshal EventEnvelope: %v", err)
		}
		if env.Type != configChangedTopic {
			t.Fatalf("event type = %q, want %q", env.Type, configChangedTopic)
		}
	default:
		t.Fatalf("expected %s event on bus, got none", configChangedTopic)
	}

	// Subtest: hard 3-question cap when model tries to ask a 4th question.
	t.Run("enforces_max_three_questions_cap", func(t *testing.T) {
		hCap := newFakeHarness(t, newInboxTriageFakeDriver(t, true))
		s, err := hCap.svc.StartDescribe(ctx, create.StartDescribeInput{
			Description: "I need a bot that triages my inbox every morning",
			Timezone:    "America/New_York",
			Actor:       "owner@acme.test",
			Origin:      "user",
		})
		if err != nil {
			t.Fatalf("StartDescribe: %v", err)
		}
		answers := []string{"Gmail", "8:00 AM", "Ask before sending"}
		for i, ans := range answers {
			if s.Status != create.SessionWaitingQuestion || s.CurrentQuestion == nil {
				t.Fatalf("step %d: expected waiting_question, got %s", i, s.Status)
			}
			s, err = hCap.svc.AnswerSetupQuestion(ctx, create.AnswerSetupQuestionInput{
				SessionID:  s.ID,
				CardID:     s.CurrentQuestion.ID,
				Selected:   ans,
				AnsweredBy: "owner@acme.test",
				Origin:     "user",
			})
			if err != nil {
				t.Fatalf("Answer %d: %v", i+1, err)
			}
		}
		if s.Status != create.SessionWaitingProposal || s.Proposal == nil {
			t.Fatalf("expected waiting_proposal after 3rd question despite illegal 4th ask_user, got status=%s", s.Status)
		}
		if s.QuestionsAsked > create.MaxSetupQuestions {
			t.Fatalf("QuestionsAsked = %d, exceeds max %d", s.QuestionsAsked, create.MaxSetupQuestions)
		}
		final, err := hCap.svc.AcceptProposal(ctx, create.AcceptProposalInput{
			SessionID:  s.ID,
			AcceptedBy: "owner@acme.test",
			Origin:     "user",
		})
		if err != nil {
			t.Fatalf("AcceptProposal: %v", err)
		}
		if final.Created.Bot.Name != "Inbox Triage" || len(final.Created.Routines) != 1 {
			t.Fatalf("unexpected created bot after cap recovery: %+v", final.Created)
		}
	})

	// Subtest: cancelling a setup session leaves zero bots persisted.
	t.Run("cancel_setup_leaves_no_bot", func(t *testing.T) {
		hCancel := newFakeHarness(t, newInboxTriageFakeDriver(t, false))
		s, err := hCancel.svc.StartDescribe(ctx, create.StartDescribeInput{
			Description: "I need a bot that triages my inbox every morning",
			Actor:       "owner@acme.test",
			Origin:      "user",
		})
		if err != nil {
			t.Fatalf("StartDescribe: %v", err)
		}
		cancelled, err := hCancel.svc.AnswerSetupQuestion(ctx, create.AnswerSetupQuestionInput{
			SessionID:  s.ID,
			CardID:     s.CurrentQuestion.ID,
			Cancelled:  true,
			AnsweredBy: "owner@acme.test",
			Origin:     "user",
		})
		if err != nil {
			t.Fatalf("cancel via AnswerSetupQuestion: %v", err)
		}
		if cancelled.Status != create.SessionCancelled {
			t.Fatalf("status = %s, want cancelled", cancelled.Status)
		}
		list, _ := hCancel.bots.List(ctx, ports.ListOpts{Limit: 10})
		if len(list.Items) != 0 {
			t.Fatalf("expected 0 bots after cancel, got %d", len(list.Items))
		}
	})
}

// TestAC2_ExportFileContainsNoSecretTokenOrConnection verifies AC-2:
// Given an export file, when inspected, then it contains no secret, token or connection.
func TestAC2_ExportFileContainsNoSecretTokenOrConnection(t *testing.T) {
	ctx := acctCtx(acctAcme)
	const (
		runtimeSecret     = "super_custom_runtime_secret_987654321"
		fakeOpenAIKey     = "sk-proj-1234567890abcdef1234567890abcdef"
		fakeGitHubToken   = "ghp_1234567890abcdef1234567890abcdef1234"
		fakeSlackToken    = "xoxb-1234567890-1234567890-abcdefghijkl"
		fakeBearerToken   = "Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signaturevalue12345"
		fakePostgresDSN   = "postgres://admin:S3cr3tPass!@db.internal.acme.test:5432/prod"
		fakeCDPConn       = "wss://user:pass@browser.internal.acme.test:9222/devtools/browser/abc"
		fakeWebhookSecret = "whsec_live_99887766554433221100aabbccdd"
		fakeBFVK          = "x-bf-vk: vk_live_secret_header_value_123456"
		fakeProviderRef   = "fly-machine-secret-ref-999"
		fakeDeviceID      = "01DEVICELIVE00000000000001"
	)

	h := newFakeHarness(t, nil, runtimeSecret)

	// Seed a computer row with live provider_ref & device_id that must NEVER appear in export.
	compID := "01COMP00000000000000000001"
	provRef := fakeProviderRef
	devID := fakeDeviceID
	if err := h.computers.Put(ctx, computers.Computer{
		ID:          compID,
		AccountID:   acctAcme,
		Name:        "primary-box",
		Provider:    "fly",
		Size:        "standard",
		State:       "running",
		Role:        "primary",
		ProviderRef: &provRef,
		DeviceID:    &devID,
		CreatedAt:   h.clock.Now(),
	}); err != nil {
		t.Fatalf("seed computer: %v", err)
	}

	// Seed a bot containing embedded secrets, tokens, DSNs, PEM keys, and connection URIs.
	botID := "01BOT000000000000000000001"
	badAvatar := "https://user:pass@cdn.acme.test/avatar.png?api_key=leak123"
	taintedInstructions := strings.Join([]string{
		"Triage inbox threads every morning.",
		"NEVER leak " + fakeOpenAIKey,
		"GitHub: " + fakeGitHubToken,
		"Slack: " + fakeSlackToken,
		"Authorization: " + fakeBearerToken,
		"DB: " + fakePostgresDSN,
		"CDP: " + fakeCDPConn,
		"Header: " + fakeBFVK,
		"Runtime: " + runtimeSecret,
		"API_KEY=inline_secret_value_abc123",
		`{"api_key":"escaped_json_secret_xyz"}`,
		"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7\n-----END PRIVATE KEY-----",
	}, "\n")
	modelsJSON := `{"main":{"engine":"hugo","model":"claude-sonnet-4-6","effort":"medium"},"approval":{"engine":"hugo","model":"claude-haiku-4-5"}}`
	if err := h.bots.Put(ctx, bots.Bot{
		ID:           botID,
		AccountID:    acctAcme,
		Name:         "Triage Bot",
		Avatar:       &badAvatar,
		Instructions: taintedInstructions,
		Models:       bots.JSON(modelsJSON),
		ComputerID:   &compID,
		Placement:    "host",
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    h.clock.Now(),
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	// Seed a mix of valid symbolic grants AND tainted/connection/secret grants.
	for _, g := range []bots.BotGrant{
		{ID: "g1", AccountID: acctAcme, BotID: botID, Kind: "mcp", Ref: "gmail"},
		{ID: "g2", AccountID: acctAcme, BotID: botID, Kind: "skill", Ref: "invoice-triage"},
		{ID: "g3", AccountID: acctAcme, BotID: botID, Kind: "builtin", Ref: "memory"},
		{ID: "g4", AccountID: acctAcme, BotID: botID, Kind: "mcp", Ref: "https://user:pass@mcp.acme.test/sse?token=abc"},
		{ID: "g5", AccountID: acctAcme, BotID: botID, Kind: "credential", Ref: fakeOpenAIKey},
		{ID: "g6", AccountID: acctAcme, BotID: botID, Kind: "credential", Ref: "${GMAIL_OAUTH_TOKEN}"},
	} {
		if err := h.grants.Put(ctx, g); err != nil {
			t.Fatalf("seed grant %s: %v", g.ID, err)
		}
	}

	// Seed a routine with both a clean schedule trigger AND a webhook trigger carrying secret_hash/token/endpoint.
	rtnID := "01RTN000000000000000000001"
	if err := h.routines.Put(ctx, storeroutines.Routine{
		ID:          rtnID,
		AccountID:   acctAcme,
		BotID:       botID,
		Name:        "Morning triage",
		Instruction: "Run triage using " + fakeOpenAIKey + " and summarize top 5 threads.",
		Enabled:     true,
		Retry:       "safe",
	}); err != nil {
		t.Fatalf("seed routine: %v", err)
	}
	if err := h.triggers.Put(ctx, storeroutines.RoutineTrigger{
		ID:        "tr1",
		AccountID: acctAcme,
		RoutineID: rtnID,
		Kind:      string(fire.TriggerSchedule),
		Spec:      storeroutines.JSONB(`{"cron":"0 8 * * 1-5","tz":"America/New_York"}`),
	}); err != nil {
		t.Fatalf("seed schedule trigger: %v", err)
	}
	if err := h.triggers.Put(ctx, storeroutines.RoutineTrigger{
		ID:        "tr2",
		AccountID: acctAcme,
		RoutineID: rtnID,
		Kind:      string(fire.TriggerWebhook),
		Spec:      storeroutines.JSONB(`{"secret_hash":"sha256:deadbeef","webhook_secret":"` + fakeWebhookSecret + `","endpoint_url":"https://hook.acme.test/in?token=xyz"}`),
	}); err != nil {
		t.Fatalf("seed webhook trigger: %v", err)
	}

	// Export the bot and inspect every byte of the resulting YAML file.
	exp, err := h.svc.ExportBot(ctx, botID, create.ExportBotOptions{})
	if err != nil {
		t.Fatalf("ExportBot: %v", err)
	}
	if err := create.InspectExport(exp.YAML, runtimeSecret); err != nil {
		t.Fatalf("InspectExport rejected freshly exported YAML: %v\nYAML:\n%s", err, string(exp.YAML))
	}

	yamlText := string(exp.YAML)
	forbiddenSubstrings := []string{
		runtimeSecret,
		fakeOpenAIKey,
		fakeGitHubToken,
		fakeSlackToken,
		"eyJhbGciOiJIUzI1NiIs",
		"S3cr3tPass!",
		"db.internal.acme.test",
		"browser.internal.acme.test",
		fakeWebhookSecret,
		"vk_live_secret_header_value",
		"inline_secret_value_abc123",
		"escaped_json_secret_xyz",
		"BEGIN PRIVATE KEY",
		fakeProviderRef,
		fakeDeviceID,
		compID,
		"secret_hash",
		"webhook_secret",
		"endpoint_url",
		"GMAIL_OAUTH_TOKEN",
		"leak123",
		"mcp.acme.test",
	}
	for _, needle := range forbiddenSubstrings {
		if strings.Contains(yamlText, needle) {
			t.Fatalf("export YAML leaked forbidden secret/token/connection %q:\n%s", needle, yamlText)
		}
	}

	// Portable non-secret metadata MUST survive cleanly.
	if exp.Template.Computer == nil || exp.Template.Computer.Provider != "fly" || exp.Template.Computer.Size != "standard" {
		t.Fatalf("portable computer fields lost: %+v", exp.Template.Computer)
	}
	if exp.Template.Grants == nil || len(exp.Template.Grants.MCP) != 1 || exp.Template.Grants.MCP[0] != "gmail" {
		t.Fatalf("expected only symbolic mcp grant [gmail], got %+v", exp.Template.Grants)
	}
	if len(exp.Template.Routines) != 1 || len(exp.Template.Routines[0].Triggers) < 1 {
		t.Fatalf("expected exported routine with schedule trigger, got %+v", exp.Template.Routines)
	}

	// Cross-tenant export must return ports.ErrNotFound (404, never leaking existence).
	if _, err := h.svc.ExportBot(acctCtx(acctOther), botID, create.ExportBotOptions{}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant ExportBot err = %v, want ErrNotFound", err)
	}

	// InspectExport & ParseTemplate must reject tampered export files carrying any secret, token, or connection.
	tamperedCases := []struct {
		name string
		yaml string
	}{
		{
			name: "forbidden_secrets_key",
			yaml: "name: Bad\ninstructions: Hi\nsecrets:\n  api_key: foo\n",
		},
		{
			name: "forbidden_connection_key",
			yaml: "name: Bad\ninstructions: Hi\nconnections:\n  gmail: oauth://token\n",
		},
		{
			name: "forbidden_byok_key",
			yaml: "name: Bad\ninstructions: Hi\nbyok_key: abcdef\n",
		},
		{
			name: "raw_openai_token_in_instructions",
			yaml: "name: Bad\ninstructions: Use " + fakeOpenAIKey + "\n",
		},
		{
			name: "postgres_dsn_in_instructions",
			yaml: "name: Bad\ninstructions: Connect to " + fakePostgresDSN + "\n",
		},
		{
			name: "env_placeholder_in_grant",
			yaml: "name: Bad\ninstructions: Hi\ngrants:\n  mcp:\n    - ${SECRET_MCP_TOKEN}\n",
		},
		{
			name: "secret_query_param_in_watch_url",
			yaml: "name: Bad\ninstructions: Hi\nroutines:\n  - name: Check\n    instruction: Watch page\n    triggers:\n      - kind: watch\n        interval_sec: 300\n        url_pattern: https://example.com/feed?api_key=abc123\n",
		},
		{
			name: "unknown_top_level_field",
			yaml: "name: Bad\ninstructions: Hi\nrandom_endpoint: https://internal.example.com\n",
		},
		{
			name: "multi_document_yaml",
			yaml: "name: Good\ninstructions: Hi\n---\nsecrets: leaked\n",
		},
	}
	for _, tc := range tamperedCases {
		t.Run("reject_tampered_"+tc.name, func(t *testing.T) {
			if err := create.InspectExport([]byte(tc.yaml), runtimeSecret); err == nil {
				t.Fatalf("InspectExport unexpectedly accepted tampered export %s", tc.name)
			}
			if _, err := create.ParseTemplate([]byte(tc.yaml), runtimeSecret); err == nil {
				t.Fatalf("ParseTemplate unexpectedly accepted tampered template %s", tc.name)
			}
		})
	}
}

// TestAC3_TemplatesRoundTripTeamImportAgentFolderAndStructuredLogs verifies AC-3:
// built-in templates, shorthand/object model refs, export->import round trip,
// multi-bot team YAML import, agent folder import (SOUL.md + MEMORY.md +
// routines/ + skills/ via SKL-LOADER & SKL-STORE without auto-approving scripts),
// security negative cases, real SQLite integration, and clean ros.ros_create logs.
func TestAC3_TemplatesRoundTripTeamImportAgentFolderAndStructuredLogs(t *testing.T) {
	ctx := acctCtx(acctAcme)

	t.Run("builtin_templates_and_shorthand_models", func(t *testing.T) {
		h := newFakeHarness(t, nil)
		listed := h.svc.Templates().List()
		if len(listed) < 4 {
			t.Fatalf("expected >= 4 built-in templates, got %d", len(listed))
		}

		// Apply named template with StartRoutinesPaused=true.
		created, err := h.svc.ApplyNamedTemplate(ctx, "inbox-triage", create.ApplyTemplateInput{
			StartRoutinesPaused: true,
			Actor:               "owner@acme.test",
			RunID:               "run_tpl_1",
		})
		if err != nil {
			t.Fatalf("ApplyNamedTemplate: %v", err)
		}
		if created.Bot.Name != "Inbox Triage" || len(created.Routines) != 1 {
			t.Fatalf("unexpected created bot from inbox-triage: %+v", created)
		}
		if created.Routines[0].Routine.Enabled {
			t.Fatalf("expected routine paused when StartRoutinesPaused=true")
		}

		// Verify PLG-BUNDLE scalar shorthand model parsing ("hugo/smart") alongside object mapping.
		shorthandYAML := []byte(`
schema_version: 1
name: Shorthand Bot
instructions: Monitor releases and report regressions.
models:
  main: hugo/smart
  approval: hugo/fast
computer:
  provider: docker
  size: small
  placement: host
approval_mode: ask
grants:
  builtin: [memory]
`)
		tpl, err := create.ParseTemplate(shorthandYAML)
		if err != nil {
			t.Fatalf("ParseTemplate shorthand model: %v", err)
		}
		if tpl.Models == nil || tpl.Models.Main == nil || tpl.Models.Main.Engine != "hugo" || tpl.Models.Main.Model != "hugo/smart" {
			t.Fatalf("unexpected shorthand model parse: %+v", tpl.Models)
		}
	})

	t.Run("export_import_round_trip", func(t *testing.T) {
		h := newFakeHarness(t, nil)
		orig, err := h.svc.ApplyNamedTemplate(ctx, "sales-ops", create.ApplyTemplateInput{
			Actor: "owner@acme.test",
		})
		if err != nil {
			t.Fatalf("ApplyNamedTemplate: %v", err)
		}
		exp, err := h.svc.ExportBot(ctx, orig.Bot.ID, create.ExportBotOptions{})
		if err != nil {
			t.Fatalf("ExportBot: %v", err)
		}

		// Write export to disk and import via ImportExportFile.
		exportPath := filepath.Join(t.TempDir(), "sales-ops.export.yaml")
		if err := os.WriteFile(exportPath, exp.YAML, 0o600); err != nil {
			t.Fatalf("write export file: %v", err)
		}
		imp, err := h.svc.ImportExportFile(ctx, exportPath, create.ImportOptions{
			NameOverride: "Sales Ops Clone",
			Actor:        "owner@acme.test",
			Origin:       "user",
		})
		if err != nil {
			t.Fatalf("ImportExportFile: %v", err)
		}
		if imp.Created.Bot.ID == orig.Bot.ID {
			t.Fatalf("imported bot must receive a new ID")
		}
		if imp.Created.Bot.Name != "Sales Ops Clone" {
			t.Fatalf("imported name = %q, want %q", imp.Created.Bot.Name, "Sales Ops Clone")
		}
		if len(imp.Created.Routines) != len(orig.Routines) {
			t.Fatalf("imported routine count = %d, want %d", len(imp.Created.Routines), len(orig.Routines))
		}
	})

	t.Run("multi_bot_team_yaml_import_and_atomic_validation", func(t *testing.T) {
		h := newFakeHarness(t, nil)
		teamYAML := []byte(`
schema_version: 1
team: Revenue Desk
agents:
  - name: Lead Qualifier
    role: Qualify inbound leads and log summary notes.
    model: hugo/smart
    tools: [crm, memory]
    schedule: every weekday at 8am
    timezone: America/New_York
  - name: Deal Reviewer
    instructions: Review pipeline deals weekly and flag risks.
    approval_mode: ask
    grants:
      mcp: [crm, slack]
      builtin: [memory]
`)
		res, err := h.svc.ImportTeamYAML(ctx, teamYAML, create.ImportTeamOptions{
			NamePrefix: "[Team]",
			Actor:      "owner@acme.test",
			Origin:     "user",
		})
		if err != nil {
			t.Fatalf("ImportTeamYAML: %v", err)
		}
		if res.TeamName != "Revenue Desk" || len(res.Bots) != 2 {
			t.Fatalf("unexpected team import result: %+v", res)
		}
		if res.Bots[0].Bot.Name != "[Team] Lead Qualifier" || len(res.Bots[0].Routines) != 1 {
			t.Fatalf("first team bot mismatch: %+v", res.Bots[0])
		}

		// Atomic validation: if bot #2 carries a secret, ZERO bots are created.
		hBad := newFakeHarness(t, nil)
		badTeamYAML := []byte(`
team: Broken Team
bots:
  - name: Good Bot
    instructions: Safe instructions.
  - name: Leaky Bot
    instructions: Use token ghp_1234567890abcdef1234567890abcdef1234
`)
		if _, err := hBad.svc.ImportTeamYAML(ctx, badTeamYAML, create.ImportTeamOptions{Actor: "owner@acme.test"}); !errors.Is(err, create.ErrSecretInTemplate) {
			t.Fatalf("expected ErrSecretInTemplate, got %v", err)
		}
		botsList, _ := hBad.bots.List(ctx, ports.ListOpts{Limit: 10})
		if len(botsList.Items) != 0 {
			t.Fatalf("expected 0 bots written when 2nd team bot fails validation, got %d", len(botsList.Items))
		}
	})

	t.Run("agent_folder_import_with_real_sqlite_skl_loader_and_skl_store", func(t *testing.T) {
		// Set up real migrated SQLite DB with PRAGMA foreign_keys = ON to verify full store compatibility.
		dbPath := filepath.Join(t.TempDir(), "ros-create.db")
		migrator, err := migrate.OpenBot(ctx, dbPath)
		if err != nil {
			t.Fatalf("migrate.OpenBot: %v", err)
		}
		if _, err := migrator.Up(ctx); err != nil {
			_ = migrator.Close()
			t.Fatalf("migrator.Up: %v", err)
		}
		_ = migrator.Close()

		sqlDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		sqlDB.SetMaxOpenConns(1)
		if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON; PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000;"); err != nil {
			_ = sqlDB.Close()
			t.Fatalf("sqlite pragmas: %v", err)
		}
		t.Cleanup(func() { _ = sqlDB.Close() })

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC))
		botStore, err := bots.NewFromSQL(sqlDB, bots.DialectSQLite, bots.WithClock(clk))
		if err != nil {
			t.Fatalf("bots.NewFromSQL: %v", err)
		}
		rtnStore, err := storeroutines.New(storeroutines.DialectSQLite, sqlDB)
		if err != nil {
			t.Fatalf("storeroutines.New: %v", err)
		}
		mcpStore, err := mcpskills.New(mcpskills.DialectSQLite, sqlDB, mcpskills.WithClock(clk))
		if err != nil {
			t.Fatalf("mcpskills.New: %v", err)
		}
		blobs := corefakes.NewMemoryBlobs(clk)
		capStore, err := capabilities.New(sqlDB, capabilities.DialectSQLite, capabilities.WithClock(clk), capabilities.WithBlobs(blobs))
		if err != nil {
			t.Fatalf("capabilities.New: %v", err)
		}

		var (
			idxMu sync.Mutex
			idxs  = make(map[string]*loader.Index)
		)
		indexForBot := func(botID string) *loader.Index {
			idxMu.Lock()
			defer idxMu.Unlock()
			idx, ok := idxs[botID]
			if !ok {
				idx = loader.NewIndex()
				idxs[botID] = idx
			}
			return idx
		}

		skStore, err := skillstore.New(skillstore.Config{
			Skills:          mcpStore.Skills(),
			Revisions:       mcpStore.SkillRevisions(),
			Blobs:           blobs,
			SkillFiles:      capStore.SkillFiles(),
			ScriptApprovals: capStore.SkillScriptApprovals(),
			Tx:              mcpStore,
			IndexForBot:     indexForBot,
			Clock:           clk,
		})
		if err != nil {
			t.Fatalf("skillstore.New: %v", err)
		}

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

		svc, err := create.New(create.Config{
			Bots:             botStore.Bots(),
			Grants:           botStore.BotGrants(),
			MemoryFiles:      botStore.MemoryFiles(),
			Routines:         rtnStore.Routines(),
			Triggers:         rtnStore.Triggers(),
			SkillStore:       skStore,
			SkillIndexForBot: indexForBot,
			DefaultTimezone:  "America/New_York",
			Clock:            clk,
			Logger:           logger,
		})
		if err != nil {
			t.Fatalf("create.New(sqlite): %v", err)
		}

		// Build a realistic portable agent folder on disk.
		folder := filepath.Join(t.TempDir(), "atlas-inbox-agent")
		writeTestFile(t, filepath.Join(folder, "SOUL.md"), `---
name: Atlas Inbox
approval_mode: ask
model: hugo/smart
tools: [gmail, memory, routines]
---
You are Atlas Inbox. Triage incoming mail carefully and draft short replies for review.
`)
		writeTestFile(t, filepath.Join(folder, "MEMORY.md"), "# Working Memory\n- Prioritize VIP customer accounts.\n")
		writeTestFile(t, filepath.Join(folder, "memory", "vip.md"), "- Acme Corp CEO\n")
		writeTestFile(t, filepath.Join(folder, "routines", "morning.yaml"), `
name: Morning inbox digest
instruction: Summarize unread high-priority threads.
schedule: every morning
tz: America/New_York
`)
		writeTestFile(t, filepath.Join(folder, "README.md"), "Human notes — intentionally unsupported.\n")

		// Add a valid SKL-LOADER skill with a script (must NOT be auto-approved per D-041).
		scriptBody := []byte("#!/usr/bin/env python3\nprint('ok')\n")
		scriptSum := sha256.Sum256(scriptBody)
		manifestJSON := `{
  "schema_version": 1,
  "name": "triage-inbox",
  "scripts": [
    {
      "path": "scripts/classify.py",
      "description": "Classify unread emails into urgency buckets.",
      "runtime": "python3",
      "sha256": "` + hex.EncodeToString(scriptSum[:]) + `",
      "timeout_sec": 30
    }
  ]
}`
		writeTestFile(t, filepath.Join(folder, "skills", "triage-inbox", "SKILL.md"), `---
name: triage-inbox
description: Classify and prioritize incoming email threads.
---
# Triage Inbox

Read unread threads and label urgent customer escalations.
`)
		writeTestFile(t, filepath.Join(folder, "skills", "triage-inbox", "manifest.json"), manifestJSON)
		writeTestFile(t, filepath.Join(folder, "skills", "triage-inbox", "scripts", "classify.py"), string(scriptBody))

		res, err := svc.ImportAgentFolder(ctx, folder, create.ImportOptions{
			Actor:  "owner@acme.test",
			Origin: "user",
			RunID:  "run_folder_1",
		})
		if err != nil {
			t.Fatalf("ImportAgentFolder: %v", err)
		}
		if res.Created.Bot.Name != "Atlas Inbox" {
			t.Fatalf("bot name = %q, want %q", res.Created.Bot.Name, "Atlas Inbox")
		}
		if len(res.Created.Routines) != 1 {
			t.Fatalf("routine count = %d, want 1", len(res.Created.Routines))
		}
		if len(res.MemoryFiles) != 2 {
			t.Fatalf("extra memory files = %v, want [MEMORY.md memory/vip.md]", res.MemoryFiles)
		}
		if len(res.Skills) != 1 || res.Skills[0].Name != "triage-inbox" || res.Skills[0].SkillID == "" {
			t.Fatalf("imported skills mismatch: %+v", res.Skills)
		}
		if len(res.UnapprovedScripts) != 1 || res.UnapprovedScripts[0] != "triage-inbox/scripts/classify.py" {
			t.Fatalf("UnapprovedScripts = %v, want [triage-inbox/scripts/classify.py]", res.UnapprovedScripts)
		}
		if len(res.Skipped) != 1 || res.Skipped[0].Path != "README.md" {
			t.Fatalf("Skipped = %+v, want [README.md]", res.Skipped)
		}

		// Verify D-041: skill_script_approvals MUST have 0 rows for the imported skill.
		var approvalCount int
		if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM skill_script_approvals WHERE skill_id = ?`, res.Skills[0].SkillID).Scan(&approvalCount); err != nil {
			t.Fatalf("query skill_script_approvals: %v", err)
		}
		if approvalCount != 0 {
			t.Fatalf("imported skill scripts must NEVER be auto-approved (D-041), found %d approval rows", approvalCount)
		}

		// Verify the skill is indexed for the new bot in loader.Index.
		botIdx := indexForBot(res.Created.Bot.ID)
		if _, err := botIdx.Use(ctx, "triage-inbox"); err != nil {
			t.Fatalf("bot skill index missing imported skill: %v", err)
		}

		// Verify ExportBot works end-to-end against the real SQLite stores and preserves grants & routine.
		exp, err := svc.ExportBot(ctx, res.Created.Bot.ID, create.ExportBotOptions{RunID: "run_folder_1"})
		if err != nil {
			t.Fatalf("ExportBot(sqlite): %v", err)
		}
		if err := create.InspectExport(exp.YAML); err != nil {
			t.Fatalf("InspectExport(sqlite): %v", err)
		}
		if len(exp.Template.Routines) != 1 || exp.Template.Grants == nil || len(exp.Template.Grants.Skills) != 1 || exp.Template.Grants.Skills[0] != "triage-inbox" {
			t.Fatalf("sqlite export missing routine or skill grant: %+v", exp.Template)
		}

		// Verify structured logging emits ros.ros_create without leaking instructions or secrets.
		logOutput := logBuf.String()
		if !strings.Contains(logOutput, create.EventRosCreate) {
			t.Fatalf("expected structured log event %q, got:\n%s", create.EventRosCreate, logOutput)
		}
		if strings.Contains(logOutput, "Triage incoming mail carefully") {
			t.Fatalf("structured logs must NOT leak bot instructions:\n%s", logOutput)
		}
		// Parse every log line as valid JSON and assert required fields on ros.ros_create rows.
		for _, line := range strings.Split(strings.TrimSpace(logOutput), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid JSON log line: %v (%q)", err, line)
			}
			if rec["msg"] == create.EventRosCreate {
				if rec["account_id"] != acctAcme || rec["bot_id"] == "" || rec["run_id"] != "run_folder_1" || rec["outcome"] == "" {
					t.Fatalf("ros.ros_create log missing required fields: %+v", rec)
				}
			}
		}
	})

	t.Run("agent_folder_security_rejections", func(t *testing.T) {
		h := newFakeHarness(t, nil)

		// 1. Secret file (.env) inside agent folder -> ErrSecretInTemplate + zero bots written.
		envDir := filepath.Join(t.TempDir(), "leaky-agent")
		writeTestFile(t, filepath.Join(envDir, "SOUL.md"), "# Safe Bot\nSafe instructions.\n")
		writeTestFile(t, filepath.Join(envDir, ".env"), "OPENAI_API_KEY=sk-test\n")
		if _, err := h.svc.ImportAgentFolder(ctx, envDir, create.ImportOptions{Actor: "owner@acme.test"}); !errors.Is(err, create.ErrSecretInTemplate) {
			t.Fatalf("folder with .env err = %v, want ErrSecretInTemplate", err)
		}

		// 2. Symlink escape outside agent folder -> ErrInvalidTemplate + zero bots written.
		outsideFile := filepath.Join(t.TempDir(), "outside.txt")
		writeTestFile(t, outsideFile, "host secret")
		symDir := filepath.Join(t.TempDir(), "symlink-agent")
		writeTestFile(t, filepath.Join(symDir, "SOUL.md"), "# Sym Bot\nSafe instructions.\n")
		if err := os.Symlink(outsideFile, filepath.Join(symDir, "MEMORY.md")); err != nil {
			t.Fatalf("os.Symlink: %v", err)
		}
		if _, err := h.svc.ImportAgentFolder(ctx, symDir, create.ImportOptions{Actor: "owner@acme.test"}); !errors.Is(err, create.ErrInvalidTemplate) {
			t.Fatalf("folder with symlink err = %v, want ErrInvalidTemplate", err)
		}

		// 3. Path traversal in in-memory ImportAgentFiles -> ErrInvalidTemplate.
		if _, err := h.svc.ImportAgentFiles(ctx, "trav", []create.AgentFile{
			{Path: "SOUL.md", Content: []byte("# Safe\nHi")},
			{Path: "../escape.md", Content: []byte("nope")},
		}, create.ImportOptions{Actor: "owner@acme.test"}); !errors.Is(err, create.ErrInvalidTemplate) {
			t.Fatalf("path traversal err = %v, want ErrInvalidTemplate", err)
		}

		// 4. Invalid SKL-LOADER skill aborts import BEFORE persisting any bot row.
		badSkillDir := filepath.Join(t.TempDir(), "bad-skill-agent")
		writeTestFile(t, filepath.Join(badSkillDir, "SOUL.md"), "# Skill Bot\nSafe instructions.\n")
		writeTestFile(t, filepath.Join(badSkillDir, "skills", "broken", "SKILL.md"), "missing front matter entirely")
		if _, err := h.svc.ImportAgentFolder(ctx, badSkillDir, create.ImportOptions{Actor: "owner@acme.test"}); !errors.Is(err, create.ErrInvalidTemplate) {
			t.Fatalf("invalid skill err = %v, want ErrInvalidTemplate", err)
		}

		// Confirm none of the rejected folders created a bot.
		list, _ := h.bots.List(ctx, ports.ListOpts{Limit: 10})
		if len(list.Items) != 0 {
			t.Fatalf("expected 0 bots after rejected imports, got %d", len(list.Items))
		}
	})

	t.Run("telemetry_hygiene_and_nfr_guards", func(t *testing.T) {
		// Verify logs never leak raw secret strings when secret rejection occurs.
		const secretVal = "my_top_secret_val_44332211"
		h := newFakeHarness(t, nil, secretVal)
		_, err := h.svc.ImportExportYAML(ctx, []byte("name: Leak\ninstructions: "+secretVal+"\n"), create.ImportOptions{
			Actor: "owner@acme.test",
			RunID: "run_leak_check",
		})
		if !errors.Is(err, create.ErrSecretInTemplate) {
			t.Fatalf("expected ErrSecretInTemplate, got %v", err)
		}
		if strings.Contains(h.logBuf.String(), secretVal) {
			t.Fatalf("structured log leaked secret value:\n%s", h.logBuf.String())
		}
		// Ensure slog record was emitted with safe metadata.
		var foundEvent bool
		for _, line := range strings.Split(strings.TrimSpace(h.logBuf.String()), "\n") {
			if line == "" {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err == nil && m["msg"] == create.EventRosCreate {
				foundEvent = true
				if m["outcome"] != "invalid_export" {
					t.Fatalf("expected outcome=invalid_export, got %v", m["outcome"])
				}
			}
		}
		if !foundEvent {
			t.Fatalf("expected %s slog record on rejection", create.EventRosCreate)
		}
	})
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
