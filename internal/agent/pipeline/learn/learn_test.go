package learn_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/internal/agent/pipeline/learn"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/sidecall"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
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
