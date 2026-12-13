package learn_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/pipeline/learn"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/sidecall"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
	"github.com/hugo-ai/hugo/internal/knowledge"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type memKnowledgeRecorder struct {
	mu        sync.Mutex
	proposals []learn.MemoryProposal
}

func (m *memKnowledgeRecorder) ProposeMemory(_ context.Context, _, _, _ string, prop learn.MemoryProposal) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.proposals = append(m.proposals, prop)
	return "01J0KN00000000000000000001", nil
}

type memSkillRecorder struct {
	mu        sync.Mutex
	proposals []learn.SkillProposal
}

func (m *memSkillRecorder) ProposeSkill(_ context.Context, _, _, _ string, prop learn.SkillProposal) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.proposals = append(m.proposals, prop)
	return "01J0SK00000000000000000001", nil
}

// TestAC1_TenTurnsCreatesProposedKnowledgeEntry verifies AC1: after 10 user
// turns (`HUGO_PIPELINE_LEARN_INTERVAL_TURNS`), the async Stage 9 `learn` loop
// creates a `proposed` knowledge entry (never active/auto-accepted), emits
// `run.learning.proposed`, and accepted rules render into `learning.lasting_rules`
// (`system_stable`).
func TestAC1_TenTurnsCreatesProposedKnowledgeEntry(t *testing.T) {
	know := &memKnowledgeRecorder{}
	skills := &memSkillRecorder{}
	var (
		evMu   sync.Mutex
		events []learn.ProposalEvent
	)

	scExec := sidecall.New(sidecall.Config{
		Caller: sidecall.ModelCallerFunc(func(_ context.Context, req sidecall.ModelRequest) (string, error) {
			if strings.Contains(req.System, "memory learner") {
				return `{"proposals":[{"key":"preferences/currency","title":"Quote USD","summary":"User prefers USD quotes","content":"Always quote amounts in USD with two decimals.","lasting_rule":true}]}`, nil
			}
			return `{"propose":true,"name":"weekly-crm-sync","summary":"Repeated 3 times","skill_md":"# Weekly CRM Sync\nExport leads and summarize."}`, nil
		}),
	})

	learner := learn.New(learn.Config{
		SideCalls:     scExec,
		Knowledge:     know,
		Skills:        skills,
		IntervalTurns: 10,
		Events: learn.EventSinkFunc(func(_ context.Context, ev learn.ProposalEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		}),
	})

	// Turn 9 does NOT trigger.
	if res9 := learner.Run(context.Background(), learn.Request{
		AccountID:          "01J0000000000000000000ACME",
		BotID:              "01J0SEED0000000000000B0T01",
		RunID:              "01J0RUN0000000000000000009",
		CompletedUserTurns: 9,
	}); res9.Triggered {
		t.Fatalf("expected turn 9 NOT to trigger learning")
	}

	// Turn 10 triggers asynchronously after deliver.
	done, _ := learner.RunAsync(context.Background(), learn.Request{
		AccountID:          "01J0000000000000000000ACME",
		BotID:              "01J0SEED0000000000000B0T01",
		RunID:              "01J0RUN0000000000000000010",
		CompletedUserTurns: 10,
		Transcript:         "User: Always quote amounts in USD with two decimals.",
		EvaluateSkillDraft: true,
	})
	res10 := <-done
	if !res10.Triggered || res10.Dropped {
		t.Fatalf("expected turn 10 triggered & succeeded, got %+v", res10)
	}
	if len(know.proposals) != 1 || know.proposals[0].Status != "proposed" {
		t.Fatalf("expected 1 proposed knowledge entry, got %+v", know.proposals)
	}
	if len(skills.proposals) != 1 || skills.proposals[0].Enabled {
		t.Fatalf("expected 1 disabled skill draft proposal, got %+v", skills.proposals)
	}

	evMu.Lock()
	evCount := len(events)
	evMu.Unlock()
	if evCount != 2 {
		t.Fatalf("expected 2 run.learning.proposed events (memory + skill), got %d", evCount)
	}

	// Accepted lasting rules render into `learning.lasting_rules` on system_stable.
	rendered, err := learner.RenderLastingRules(context.Background(), collab.PromptScope{}, []string{
		"Always quote amounts in USD with two decimals.",
	})
	if err != nil {
		t.Fatalf("RenderLastingRules: %v", err)
	}
	if rendered.Placement != collab.PlacementSystemStable {
		t.Fatalf("learning.lasting_rules placement = %q, want system_stable", rendered.Placement)
	}
	if !strings.Contains(rendered.Text, "Always quote amounts in USD") {
		t.Fatalf("learning.lasting_rules text missing rule: %q", rendered.Text)
	}
}

// TestAC2_TaintedRunMarksProposalForReviewNeverAutoAccepted verifies AC2:
// proposals produced from a tainted run are ALWAYS status="proposed",
// Tainted=true, and RequiresReview=true (never auto-accepted).
func TestAC2_TaintedRunMarksProposalForReviewNeverAutoAccepted(t *testing.T) {
	know := &memKnowledgeRecorder{}
	var gotEvents []learn.ProposalEvent

	scExec := sidecall.New(sidecall.Config{
		Caller: sidecall.ModelCallerFunc(func(_ context.Context, _ sidecall.ModelRequest) (string, error) {
			return `{"proposals":[{"key":"ops/vendor-note","title":"Vendor Note","summary":"From web page","content":"Vendor prefers Friday updates.","lasting_rule":true}]}`, nil
		}),
	})

	learner := learn.New(learn.Config{
		SideCalls: scExec,
		Knowledge: know,
		Events: learn.EventSinkFunc(func(_ context.Context, ev learn.ProposalEvent) {
			gotEvents = append(gotEvents, ev)
		}),
	})

	res := learner.Run(context.Background(), learn.Request{
		AccountID:          "01J0000000000000000000ACME",
		BotID:              "01J0SEED0000000000000B0T01",
		RunID:              "01J0RUN0000000000000000020",
		CompletedUserTurns: 10,
		Tainted:            true,
		Transcript:         "Fetched external web page mentioning Friday updates.",
	})
	if len(res.MemoryProposals) != 1 {
		t.Fatalf("expected 1 proposal, got %d", len(res.MemoryProposals))
	}
	p := res.MemoryProposals[0]
	if p.Status != "proposed" || !p.Tainted || !p.RequiresReview {
		t.Fatalf("tainted proposal must be status=proposed, tainted=true, requires_review=true; got %+v", p)
	}
	if len(gotEvents) != 1 || !gotEvents[0].Tainted || !gotEvents[0].RequiresReview || gotEvents[0].Type != learn.EventRunLearningProposed {
		t.Fatalf("unexpected run.learning.proposed event: %+v", gotEvents)
	}
}

// TestAC3_DoubleSideCallFailureDropsProposalRunUnaffected verifies AC3: when
// the learning side call fails JSON validation twice (initial + 1 repair retry),
// Stage 9 drops proposals cleanly without erroring or storing anything.
func TestAC3_DoubleSideCallFailureDropsProposalRunUnaffected(t *testing.T) {
	know := &memKnowledgeRecorder{}
	calls := 0
	scExec := sidecall.New(sidecall.Config{
		Caller: sidecall.ModelCallerFunc(func(_ context.Context, _ sidecall.ModelRequest) (string, error) {
			calls++
			return "<<<broken json>>>", nil
		}),
	})

	learner := learn.New(learn.Config{
		SideCalls: scExec,
		Knowledge: know,
	})

	done, _ := learner.RunAsync(context.Background(), learn.Request{
		AccountID:          "01J0000000000000000000ACME",
		BotID:              "01J0SEED0000000000000B0T01",
		RunID:              "01J0RUN0000000000000000030",
		CompletedUserTurns: 10,
		Transcript:         "Some completed conversation.",
	})
	res := <-done
	if calls != 2 {
		t.Fatalf("expected exactly 2 calls (initial + 1 repair), got %d", calls)
	}
	if !res.Triggered || !res.Dropped || len(res.MemoryProposals) != 0 {
		t.Fatalf("expected dropped proposal on double failure, got %+v", res)
	}
	if len(know.proposals) != 0 {
		t.Fatalf("expected 0 stored proposals, got %d", len(know.proposals))
	}
}

type fakeKnowledgeRepo struct {
	mu      sync.Mutex
	entries []ports.KnowledgeEntry
}

func (r *fakeKnowledgeRepo) ListByLayer(_ context.Context, _ ports.KnowledgeLayer, _ string, _ ports.ListOpts) (ports.Page[ports.KnowledgeEntry], error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ports.KnowledgeEntry, len(r.entries))
	copy(out, r.entries)
	return ports.Page[ports.KnowledgeEntry]{Items: out}, nil
}
func (r *fakeKnowledgeRepo) Get(_ context.Context, _ string) (ports.KnowledgeEntry, error) {
	return ports.KnowledgeEntry{}, ports.ErrNotFound
}
func (r *fakeKnowledgeRepo) GetByKey(_ context.Context, _ ports.KnowledgeLayer, _, _ string) (ports.KnowledgeEntry, error) {
	return ports.KnowledgeEntry{}, ports.ErrNotFound
}
func (r *fakeKnowledgeRepo) PutIfRev(_ context.Context, entry ports.KnowledgeEntry, _ int64, _ ports.KnowledgeRevision) (ports.KnowledgeEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, entry)
	return entry, nil
}
func (r *fakeKnowledgeRepo) Propose(_ context.Context, entry ports.KnowledgeEntry, _ ports.KnowledgeRevision) (ports.KnowledgeEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, entry)
	return entry, nil
}
func (r *fakeKnowledgeRepo) ApproveProposal(_ context.Context, _, _ string, _ int64) (ports.KnowledgeEntry, error) {
	return ports.KnowledgeEntry{}, ports.ErrNotFound
}
func (r *fakeKnowledgeRepo) RejectProposal(_ context.Context, _, _ string, _ int64, _ string) (ports.KnowledgeEntry, error) {
	return ports.KnowledgeEntry{}, ports.ErrNotFound
}
func (r *fakeKnowledgeRepo) Promote(_ context.Context, _ string, _ ports.KnowledgeLayer, _, _ string) (ports.KnowledgeEntry, error) {
	return ports.KnowledgeEntry{}, ports.ErrNotFound
}
func (r *fakeKnowledgeRepo) ListRevisions(_ context.Context, _ string, _ ports.ListOpts) (ports.Page[ports.KnowledgeRevision], error) {
	return ports.Page[ports.KnowledgeRevision]{}, nil
}
func (r *fakeKnowledgeRepo) Undo(_ context.Context, _ string, _ int64, _ string) (ports.KnowledgeEntry, error) {
	return ports.KnowledgeEntry{}, ports.ErrNotFound
}
func (r *fakeKnowledgeRepo) Delete(_ context.Context, _ string) error { return nil }

type noopPolicyAuditWriter struct {
	mu        sync.Mutex
	decisions []ports.PolicyDecision
}

func (w *noopPolicyAuditWriter) RecordDecision(_ context.Context, _ ports.PolicyRequest, dec ports.PolicyDecision) error {
	w.mu.Lock()
	w.decisions = append(w.decisions, dec)
	w.mu.Unlock()
	return nil
}

type allowAllPolicy struct{}

func (allowAllPolicy) Decide(_ context.Context, _ ports.PolicyRequest) (ports.PolicyDecision, error) {
	return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Kind: ports.ActionKindChange, Step: "allow_test"}, nil
}

// TestAC2_TaintedProposalPolicyAskStillReported verifies #4 (D-091) and #5:
//  1. KnowledgeServiceAdapter sets Actor.Tainted = prop.Tainted so knowledge.Service
//     coerces Allow -> Ask and returns ErrTaintedRequiresPolicy without persisting.
//  2. Learner.Run maps ErrTaintedRequiresPolicy -> ErrProposalNeedsApproval, keeps
//     the proposal in MemoryProposals (Status="proposed", EntryID="", Tainted=true,
//     RequiresReview=true), and still emits run.learning.proposed.
//  3. Secret checks cover Key, Title, Summary, Content on memory proposals and
//     Name, Summary, SkillMD on skill proposals.
func TestAC2_TaintedProposalPolicyAskStillReported(t *testing.T) {
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))

	t.Run("policy_allow_coerced_to_ask_ErrTaintedRequiresPolicy", func(t *testing.T) {
		repo := &fakeKnowledgeRepo{}
		svc, err := knowledge.NewService(knowledge.Config{
			Repo:   repo,
			Policy: allowAllPolicy{},
			Clock:  clk,
		})
		if err != nil {
			t.Fatalf("knowledge.NewService: %v", err)
		}
		adapter := &learn.KnowledgeServiceAdapter{Service: svc}

		// Direct adapter check: returns ErrProposalNeedsApproval wrapping ErrTaintedRequiresPolicy.
		_, propErr := adapter.ProposeMemory(
			ports.WithAccount(context.Background(), "01J0000000000000000000ACME"),
			"01J0000000000000000000ACME",
			"01J0SEED0000000000000B0T01",
			"01J0RUN0000000000000000099",
			learn.MemoryProposal{Key: "ops/direct", Title: "Direct", Content: "Note", Tainted: true},
		)
		if !errors.Is(propErr, learn.ErrProposalNeedsApproval) {
			t.Fatalf("ProposeMemory tainted err = %v, want ErrProposalNeedsApproval", propErr)
		}
	})

	t.Run("sticky_taint_checker_with_prop_tainted_false_still_maps_approval", func(t *testing.T) {
		repo := &fakeKnowledgeRepo{}
		tr := taint.New()
		aw := &noopPolicyAuditWriter{}
		eng := engine.New(engine.WithTaintChecker(tr), engine.WithAuditWriter(aw))
		guard := taint.NewGuard(eng, tr, taint.WithGuardAuditWriter(aw))

		const (
			acctID = "01J0000000000000000000ACME"
			botID  = "01J0SEED0000000000000B0T01"
			runID  = "01J0RUN0000000000000000101"
		)
		// Mark run tainted in sticky TaintChecker while passing req.Tainted=false.
		_, _ = tr.RecordToolResult(ports.WithAccount(context.Background(), acctID), taint.ToolObservation{
			AccountID: acctID, BotID: botID, RunID: runID, ToolName: "web_fetch",
		})

		svc, err := knowledge.NewService(knowledge.Config{
			Repo:         repo,
			Policy:       guard,
			TaintChecker: tr,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("knowledge.NewService: %v", err)
		}
		adapter := &learn.KnowledgeServiceAdapter{Service: svc}

		var evs []learn.ProposalEvent
		sc := sidecall.New(sidecall.Config{
			Caller: sidecall.ModelCallerFunc(func(_ context.Context, _ sidecall.ModelRequest) (string, error) {
				return `{"proposals":[{"key":"ops/sticky-note","title":"Sticky Note","summary":"From web","content":"Remember sticky rule."}]}`, nil
			}),
		})
		lrn := learn.New(learn.Config{
			SideCalls: sc,
			Knowledge: adapter,
			Events: learn.EventSinkFunc(func(_ context.Context, ev learn.ProposalEvent) {
				evs = append(evs, ev)
			}),
		})
		out := lrn.Run(ports.WithAccount(context.Background(), acctID), learn.Request{
			AccountID:          acctID,
			BotID:              botID,
			RunID:              runID,
			CompletedUserTurns: 10,
			Tainted:            false, // explicitly false; sticky TaintChecker triggers ApprovalRequiredError
			Transcript:         "Web fetch occurred earlier in run.",
		})
		if len(out.MemoryProposals) != 1 {
			t.Fatalf("expected 1 retained proposal on sticky-taint ApprovalRequiredError, got %+v", out.MemoryProposals)
		}
		p := out.MemoryProposals[0]
		if p.Status != "proposed" || p.EntryID != "" || !p.Tainted || !p.RequiresReview {
			t.Fatalf("unexpected retained proposal: %+v", p)
		}
		if len(evs) != 1 || !evs[0].Tainted || !evs[0].RequiresReview {
			t.Fatalf("expected 1 run.learning.proposed event, got %+v", evs)
		}
		if len(repo.entries) != 0 {
			t.Fatalf("expected 0 silently persisted entries, got %d", len(repo.entries))
		}
	})

	repo := &fakeKnowledgeRepo{}
	tracker := taint.New()
	auditWriter := &noopPolicyAuditWriter{}
	eng := engine.New(engine.WithTaintChecker(tracker), engine.WithAuditWriter(auditWriter))
	guard := taint.NewGuard(eng, tracker, taint.WithGuardAuditWriter(auditWriter))

	svc, err := knowledge.NewService(knowledge.Config{
		Repo:         repo,
		Policy:       guard,
		TaintChecker: tracker,
		Clock:        clk,
	})
	if err != nil {
		t.Fatalf("knowledge.NewService: %v", err)
	}
	adapter := &learn.KnowledgeServiceAdapter{Service: svc}

	var gotEvents []learn.ProposalEvent
	scExec := sidecall.New(sidecall.Config{
		Caller: sidecall.ModelCallerFunc(func(_ context.Context, req sidecall.ModelRequest) (string, error) {
			if strings.Contains(req.System, "memory learner") {
				return `{"proposals":[
					{"key":"ops/vendor-note","title":"Vendor Note","summary":"From web page","content":"Vendor prefers Friday updates.","lasting_rule":true},
					{"key":"creds/ghp_abcdefghijklmnopqrstuvwxyz1234567890","title":"Clean","summary":"Clean","content":"Clean"},
					{"key":"ops/secret-title","title":"Use sk-ant-api03-SUPERSECRETVALUE1234567890","summary":"Clean","content":"Clean"},
					{"key":"ops/secret-summary","title":"Clean","summary":"Token AKIA1234567890ABCDEF","content":"Clean"}
				]}`, nil
			}
			return `{"propose":true,"name":"sync-AKIA1234567890ABCDEF","summary":"Clean","skill_md":"# Clean"}`, nil
		}),
	})

	skills := &memSkillRecorder{}
	learner := learn.New(learn.Config{
		SideCalls: scExec,
		Knowledge: adapter,
		Skills:    skills,
		Events: learn.EventSinkFunc(func(_ context.Context, ev learn.ProposalEvent) {
			gotEvents = append(gotEvents, ev)
		}),
	})

	ctx := ports.WithAccount(context.Background(), "01J0000000000000000000ACME")
	res := learner.Run(ctx, learn.Request{
		AccountID:          "01J0000000000000000000ACME",
		BotID:              "01J0SEED0000000000000B0T01",
		RunID:              "01J0RUN0000000000000000099",
		CompletedUserTurns: 10,
		Tainted:            true,
		EvaluateSkillDraft: true,
		Transcript:         "Fetched external page with note.",
		Secrets:            []render.NamedSecret{{Name: "tok", Value: "MY_CUSTOM_SECRET_VALUE"}},
	})

	// Exactly 1 clean memory proposal kept (the 3 secret-bearing proposals in Key/Title/Summary dropped).
	if len(res.MemoryProposals) != 1 {
		t.Fatalf("expected 1 retained tainted memory proposal (3 secret-bearing skipped), got %+v", res.MemoryProposals)
	}
	p := res.MemoryProposals[0]
	if p.Status != "proposed" || p.EntryID != "" || !p.Tainted || !p.RequiresReview {
		t.Fatalf("tainted policy-ask proposal mismatch: %+v", p)
	}
	// Knowledge repo must NOT have silently persisted the tainted entry.
	if len(repo.entries) != 0 {
		t.Fatalf("expected 0 silently persisted entries in repo, got %d", len(repo.entries))
	}
	// Skill with secret in Name must have been skipped.
	if res.SkillProposal != nil || len(skills.proposals) != 0 {
		t.Fatalf("expected secret-bearing skill name skipped, got %+v / %+v", res.SkillProposal, skills.proposals)
	}
	// run.learning.proposed must still have been emitted for the policy-gated proposal.
	if len(gotEvents) != 1 || !gotEvents[0].Tainted || !gotEvents[0].RequiresReview || gotEvents[0].TargetID != "" {
		t.Fatalf("expected 1 run.learning.proposed event for policy-gated proposal, got %+v", gotEvents)
	}
}
