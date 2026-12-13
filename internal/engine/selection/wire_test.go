package selection

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	policycards "github.com/hugo-ai/hugo/internal/policy/cards"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func TestCanonicalTargetFromPolicyRequest_MatchesCreateCardExtraction(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		req  ports.PolicyRequest
		want string
	}{
		{
			name: "array to recipients in tool args",
			req: ports.PolicyRequest{
				Call: ports.ToolCall{
					Name:      "email.send",
					Arguments: json.RawMessage(`{"to":["Bob@ACME.test","alice@acme.test"]}`),
				},
			},
			want: "alice@acme.test,bob@acme.test",
		},
		{
			name: "array recipients key in tool args",
			req: ports.PolicyRequest{
				Call: ports.ToolCall{
					Name:      "email.send",
					Arguments: json.RawMessage(`{"recipients":["Carol@ACME.test","alice@acme.test"]}`),
				},
			},
			want: "alice@acme.test,carol@acme.test",
		},
		{
			name: "comma-separated plural recipients string in tool args",
			req: ports.PolicyRequest{
				Call: ports.ToolCall{
					Name:      "email.send",
					Arguments: json.RawMessage(`{"recipients":"Bob@ACME.test, alice@acme.test"}`),
				},
			},
			want: "alice@acme.test,bob@acme.test",
		},
		{
			name: "array cc recipients in tool args",
			req: ports.PolicyRequest{
				Call: ports.ToolCall{
					Name:      "email.send",
					Arguments: json.RawMessage(`{"cc":["Carol@ACME.test","bob@acme.test"]}`),
				},
			},
			want: "bob@acme.test,carol@acme.test",
		},
		{
			name: "combined array to and cc recipients in tool args",
			req: ports.PolicyRequest{
				Call: ports.ToolCall{
					Name:      "email.send",
					Arguments: json.RawMessage(`{"to":["Bob@ACME.test"],"cc":["alice@acme.test","bob@acme.test"]}`),
				},
			},
			want: "alice@acme.test,bob@acme.test",
		},
		{
			name: "metadata target overrides args and normalizes mixed-case URL",
			req: ports.PolicyRequest{
				Call: ports.ToolCall{
					Name:      "webhook.send",
					Arguments: json.RawMessage(`{"url":"https://ignored.example.com/v1"}`),
				},
				Metadata: map[string]string{
					"target": "HTTPS://API.Example.COM/v1/Hooks/",
				},
			},
			want: "api.example.com/v1/Hooks",
		},
		{
			name: "metadata site when args have no target or url",
			req: ports.PolicyRequest{
				Call: ports.ToolCall{
					Name:      "browser.click",
					Arguments: json.RawMessage(`{"selector":"#submit"}`),
				},
				Metadata: map[string]string{
					"site": "HTTPS://Docs.Example.COM:443/page",
				},
			},
			want: "docs.example.com",
		},
		{
			name: "metadata url fallback derives site host",
			req: ports.PolicyRequest{
				Call: ports.ToolCall{
					Name:      "browser.click",
					Arguments: json.RawMessage(`{"selector":"#submit"}`),
				},
				Metadata: map[string]string{
					"url": "HTTPS://Status.Example.COM:8443/v2/ping",
				},
			},
			want: "status.example.com",
		},
		{
			name: "metadata recipients fallback when args have none",
			req: ports.PolicyRequest{
				Call: ports.ToolCall{
					Name:      "email.send",
					Arguments: json.RawMessage(`{"subject":"Hi"}`),
				},
				Metadata: map[string]string{
					"recipients": "Bob@ACME.test, alice@acme.test",
				},
			},
			want: "alice@acme.test,bob@acme.test",
		},
		{
			name: "whitespace-only req.Recipients falls back to args recipients",
			req: ports.PolicyRequest{
				Recipients: []string{"  ", ""},
				Call: ports.ToolCall{
					Name:      "email.send",
					Arguments: json.RawMessage(`{"recipients":["Bob@ACME.test","alice@acme.test"]}`),
				},
			},
			want: "alice@acme.test,bob@acme.test",
		},
		{
			name: "explicit req.Target takes precedence over metadata target",
			req: ports.PolicyRequest{
				Target: "HTTPS://Direct.Example.COM/Path/",
				Call: ports.ToolCall{
					Name:      "webhook.send",
					Arguments: json.RawMessage(`{}`),
				},
				Metadata: map[string]string{
					"target": "https://other.example.com/ignored",
				},
			},
			want: "direct.example.com/Path",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := canonicalTargetFromPolicyRequest(tc.req)
			if got != tc.want {
				t.Fatalf("canonicalTargetFromPolicyRequest() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSQLiteRuleProvider_AllowAlwaysMatchesCreateCardRecipientsAndMetadata(t *testing.T) {
	t.Parallel()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC))
	tmpDir := t.TempDir()
	a, err := app.New(context.Background(), app.Config{
		DataDir:    tmpDir,
		SQLiteDSN:  filepath.Join(tmpDir, "hugod-r4-wire.db"),
		ListenAddr: "127.0.0.1:0",
		SocketPath: "none",
		Env:        "test",
		Secrets:    corefakes.NewMemorySecrets(),
		Clock:      clk,
		Registrars: []func(*app.App) error{
			eventlog.Wire,
			modelprofiles.WireBot,
			Wire,
		},
	})
	if err != nil {
		t.Fatalf("app.New with selection.Wire: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	apStore := ApprovalsStoreFromApp(a)
	pol := PolicyFromApp(a)
	if apStore == nil || pol == nil {
		t.Fatalf("expected wired ApprovalsStore and Policy, got store=%v policy=%v", apStore, pol)
	}

	cardSvc, err := policycards.NewService(
		apStore.Approvals(),
		policycards.WithPolicyRules(apStore.PolicyRules()),
		policycards.WithTx(apStore),
		policycards.WithClock(clk),
	)
	if err != nil {
		t.Fatalf("policycards.NewService: %v", err)
	}

	const (
		accountID = "acct_acme"
		botID     = "bot_atlas"
	)
	ctx := ports.WithAccount(context.Background(), accountID)

	if err := a.Repos.Bots.Put(ctx, app.BotRecord{
		ID:           botID,
		AccountID:    accountID,
		Name:         "Atlas",
		ModelsJSON:   `{}`,
		Placement:    "local",
		ApprovalMode: "ask",
		Version:      1,
		CreatedAt:    clk.Now().UTC(),
	}); err != nil {
		t.Fatalf("Bots.Put: %v", err)
	}

	grantAlways := func(t *testing.T, runID string, kind ports.ActionKind, call ports.ToolCall, meta map[string]string) string {
		t.Helper()
		if err := a.Repos.Runs.Put(ctx, app.RunRecord{
			ID:        runID,
			AccountID: accountID,
			BotID:     botID,
			Origin:    "user",
			Status:    "waiting_approval",
			UsageJSON: `{}`,
			StartedAt: clk.Now().UTC(),
		}); err != nil {
			t.Fatalf("Runs.Put(%s): %v", runID, err)
		}
		card, err := cardSvc.CreateCard(ctx, ports.ApprovalRequest{
			AccountID: accountID,
			BotID:     botID,
			RunID:     runID,
			Call:      call,
			Decision: ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    kind,
				Reason:  string(kind),
			},
			Metadata: meta,
		})
		if err != nil {
			t.Fatalf("CreateCard(%s): %v", runID, err)
		}
		if err := cardSvc.Answer(ctx, card.Approval.ID, ports.ApprovalAnswer{
			Kind:       ports.ApprovalAllowAlways,
			AnsweredBy: "owner@acme.test",
			AnsweredAt: clk.Now().UTC(),
		}); err != nil {
			t.Fatalf("Answer(AllowAlways, %s): %v", runID, err)
		}
		return "approval:" + card.Approval.ID
	}

	cases := []struct {
		name         string
		runID        string
		kind         ports.ActionKind
		grantCall    ports.ToolCall
		grantMeta    map[string]string
		matchCall    ports.ToolCall
		matchMeta    map[string]string
		nonMatchCall ports.ToolCall
		nonMatchMeta map[string]string
	}{
		{
			name:  "array to recipients",
			runID: "run_r4_arr_to",
			kind:  ports.ActionKindSend,
			grantCall: ports.ToolCall{
				ID:        "tc_grant_to",
				Name:      "email.send",
				Arguments: json.RawMessage(`{"to":["alice@acme.test","bob@acme.test"]}`),
			},
			matchCall: ports.ToolCall{
				ID:        "tc_match_to",
				Name:      "email.send",
				Arguments: json.RawMessage(`{"to":["Bob@ACME.test","alice@acme.test"]}`),
			},
			nonMatchCall: ports.ToolCall{
				ID:        "tc_nomatch_to",
				Name:      "email.send",
				Arguments: json.RawMessage(`{"to":["alice@acme.test","eve@external.test"]}`),
			},
		},
		{
			name:  "plural array recipients and cc",
			runID: "run_r4_rcpt_cc",
			kind:  ports.ActionKindSend,
			grantCall: ports.ToolCall{
				ID:        "tc_grant_rcpt",
				Name:      "mail.dispatch",
				Arguments: json.RawMessage(`{"recipients":["alice@acme.test"],"cc":["carol@acme.test"]}`),
			},
			matchCall: ports.ToolCall{
				ID:        "tc_match_rcpt",
				Name:      "mail.dispatch",
				Arguments: json.RawMessage(`{"recipients":["Carol@ACME.test"],"cc":["alice@acme.test"]}`),
			},
			nonMatchCall: ports.ToolCall{
				ID:        "tc_nomatch_rcpt",
				Name:      "mail.dispatch",
				Arguments: json.RawMessage(`{"recipients":["alice@acme.test"],"cc":["dave@acme.test"]}`),
			},
		},
		{
			name:  "metadata target URL",
			runID: "run_r4_meta_target",
			kind:  ports.ActionKindChange,
			grantCall: ports.ToolCall{
				ID:        "tc_grant_meta_target",
				Name:      "crm.update",
				Arguments: json.RawMessage(`{"field":"status"}`),
			},
			grantMeta: map[string]string{
				"target": "https://crm.example.com/v1/Deals/",
			},
			matchCall: ports.ToolCall{
				ID:        "tc_match_meta_target",
				Name:      "crm.update",
				Arguments: json.RawMessage(`{"field":"owner"}`),
			},
			matchMeta: map[string]string{
				"target": "HTTPS://CRM.Example.COM/v1/Deals/",
			},
			nonMatchCall: ports.ToolCall{
				ID:        "tc_nomatch_meta_target",
				Name:      "crm.update",
				Arguments: json.RawMessage(`{"field":"owner"}`),
			},
			nonMatchMeta: map[string]string{
				"target": "https://crm.example.com/v1/Accounts",
			},
		},
		{
			name:  "metadata url-derived site",
			runID: "run_r4_meta_url",
			kind:  ports.ActionKindChange,
			grantCall: ports.ToolCall{
				ID:        "tc_grant_meta_url",
				Name:      "browser.submit",
				Arguments: json.RawMessage(`{"selector":"#save"}`),
			},
			grantMeta: map[string]string{
				"url": "https://portal.example.com/projects/alpha",
			},
			matchCall: ports.ToolCall{
				ID:        "tc_match_meta_url",
				Name:      "browser.submit",
				Arguments: json.RawMessage(`{"selector":"#save"}`),
			},
			matchMeta: map[string]string{
				"url": "HTTPS://Portal.Example.COM:443/projects/beta",
			},
			nonMatchCall: ports.ToolCall{
				ID:        "tc_nomatch_meta_url",
				Name:      "browser.submit",
				Arguments: json.RawMessage(`{"selector":"#save"}`),
			},
			nonMatchMeta: map[string]string{
				"url": "https://other.example.com/projects/alpha",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantRuleID := grantAlways(t, tc.runID, tc.kind, tc.grantCall, tc.grantMeta)

			// PolicyRequest mirrors loop.Runner / park.Manager: Target, Site, and
			// Recipients are unset while Call.Arguments and Metadata carry context.
			decMatch, err := pol.Decide(ctx, ports.PolicyRequest{
				AccountID: accountID,
				BotID:     botID,
				RunID:     tc.runID + "_m",
				Mode:      ports.PolicyModeAsk,
				Origin:    "user",
				Kind:      tc.kind,
				Call:      tc.matchCall,
				Metadata:  tc.matchMeta,
			})
			if err != nil {
				t.Fatalf("pol.Decide(match): %v", err)
			}
			if decMatch.Outcome != ports.PolicyOutcomeAllow || decMatch.RuleID != wantRuleID {
				t.Fatalf("match decision = %+v, want allow with rule_id=%q", decMatch, wantRuleID)
			}

			decOther, err := pol.Decide(ctx, ports.PolicyRequest{
				AccountID: accountID,
				BotID:     botID,
				RunID:     tc.runID + "_x",
				Mode:      ports.PolicyModeAsk,
				Origin:    "user",
				Kind:      tc.kind,
				Call:      tc.nonMatchCall,
				Metadata:  tc.nonMatchMeta,
			})
			if err != nil {
				t.Fatalf("pol.Decide(non-match): %v", err)
			}
			if decOther.Outcome != ports.PolicyOutcomeAsk {
				t.Fatalf("non-match decision = %+v, want ask (must not over-match %q)", decOther, wantRuleID)
			}
		})
	}
}
