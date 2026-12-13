// Package learn implements Stage 9 (`learn`) of the HUGO run pipeline
// (CAP-AGENT-PIPELINE-06, docs/spec/PROMPTS.md S14): an async, cancellable
// post-run learning loop that runs after Stage 8 (`deliver`), triggers every
// `HUGO_PIPELINE_LEARN_INTERVAL_TURNS` (default 10) user turns, calls
// `learning.post_run.memory` and `learning.post_run.skill` through
// `sidecall.Executor` (one `repair.json` retry, then fail-closed drop),
// creates `proposed` knowledge entries or disabled skill drafts for human
// review (marking tainted runs `requires_review`, never auto-accepted), emits
// `run.learning.proposed`, and renders accepted lasting rules via
// `learning.lasting_rules` into `system_stable`.
package learn

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/pipeline/sidecall"
	"github.com/hugo-ai/hugo/internal/agent/prompts"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
	"github.com/hugo-ai/hugo/internal/knowledge"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	// EnvLearnIntervalTurns configures how many completed user turns trigger
	// Stage 9 post-run learning (default 10).
	EnvLearnIntervalTurns = "HUGO_PIPELINE_LEARN_INTERVAL_TURNS"

	// DefaultIntervalTurns is the default post-run learning cadence.
	DefaultIntervalTurns = 10

	// EventRunLearningProposed is emitted for every created learning proposal.
	EventRunLearningProposed = "run.learning.proposed"
)

// IntervalTurnsFromEnv reads HUGO_PIPELINE_LEARN_INTERVAL_TURNS or returns DefaultIntervalTurns.
func IntervalTurnsFromEnv() int {
	raw := strings.TrimSpace(os.Getenv(EnvLearnIntervalTurns))
	if raw == "" {
		return DefaultIntervalTurns
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return DefaultIntervalTurns
	}
	return n
}

// MemoryProposal is one proposed knowledge entry queued for human review.
type MemoryProposal struct {
	Key            string `json:"key"`
	Title          string `json:"title"`
	Summary        string `json:"summary"`
	Content        string `json:"content"`
	LastingRule    bool   `json:"lasting_rule"`
	Status         string `json:"status"` // always "proposed"
	Tainted        bool   `json:"tainted"`
	RequiresReview bool   `json:"requires_review"`
	EntryID        string `json:"entry_id,omitempty"`
}

// SkillProposal is one disabled skill draft queued for human review.
type SkillProposal struct {
	Name           string `json:"name"`
	Summary        string `json:"summary"`
	SkillMD        string `json:"skill_md"`
	Enabled        bool   `json:"enabled"` // always false until human accepts
	Tainted        bool   `json:"tainted"`
	RequiresReview bool   `json:"requires_review"`
	SkillID        string `json:"skill_id,omitempty"`
}

// ProposalEvent is emitted on EventSink as `run.learning.proposed`.
type ProposalEvent struct {
	Type           string    `json:"type"`
	AccountID      string    `json:"account_id"`
	BotID          string    `json:"bot_id"`
	RunID          string    `json:"run_id"`
	Kind           string    `json:"kind"` // "memory" or "skill"
	TargetID       string    `json:"target_id"`
	KeyOrName      string    `json:"key_or_name"`
	Status         string    `json:"status"`
	Tainted        bool      `json:"tainted"`
	RequiresReview bool      `json:"requires_review"`
	Timestamp      time.Time `json:"timestamp"`
}

// EventSink receives `run.learning.proposed` events.
type EventSink interface {
	EmitLearningEvent(ctx context.Context, ev ProposalEvent)
}

// EventSinkFunc adapts a function to EventSink.
type EventSinkFunc func(ctx context.Context, ev ProposalEvent)

// EmitLearningEvent invokes f.
func (f EventSinkFunc) EmitLearningEvent(ctx context.Context, ev ProposalEvent) {
	if f != nil {
		f(ctx, ev)
	}
}

// KnowledgeProposer persists a `proposed` knowledge entry (never auto-accepted).
type KnowledgeProposer interface {
	ProposeMemory(ctx context.Context, accountID, botID, runID string, prop MemoryProposal) (string, error)
}

// SkillProposer persists a disabled skill draft (Enabled=false) for human review.
type SkillProposer interface {
	ProposeSkill(ctx context.Context, accountID, botID, runID string, prop SkillProposal) (string, error)
}

// ErrProposalNeedsApproval signals that a tainted memory proposal hit the
// knowledge policy gate (ErrTaintedRequiresPolicy) and remains queued for
// human review without dropping the proposal from Stage 9 results (D-091).
var ErrProposalNeedsApproval = errors.New("learn: tainted proposal requires approval")

// KnowledgeServiceAdapter bridges *knowledge.Service to KnowledgeProposer.
type KnowledgeServiceAdapter struct {
	Service *knowledge.Service
}

// ProposeMemory calls Service.Propose with layer=agent_knowledge and status=proposed.
func (a KnowledgeServiceAdapter) ProposeMemory(ctx context.Context, accountID, botID, runID string, prop MemoryProposal) (string, error) {
	if a.Service == nil {
		return "", errors.New("learn: knowledge service is nil")
	}
	if accountID != "" {
		ctx = ports.WithAccount(ctx, accountID)
	}
	rationale := prop.Summary
	if prop.Tainted {
		rationale = "[tainted-run: requires human review] " + rationale
	}
	res, err := a.Service.Propose(ctx, knowledge.ProposeRequest{
		Layer:     ports.KnowledgeLayerAgent,
		ScopeID:   botID,
		Key:       prop.Key,
		Title:     prop.Title,
		Content:   prop.Content,
		Rationale: rationale,
		Actor: knowledge.Actor{
			Kind:    "bot",
			ID:      botID,
			RunID:   runID,
			Tainted: prop.Tainted,
		},
		IdempotencyKey: fmt.Sprintf("learn:%s:%s", runID, prop.Key),
	})
	if err != nil {
		var apprErr *knowledge.ApprovalRequiredError
		if errors.Is(err, knowledge.ErrTaintedRequiresPolicy) || (prop.Tainted && errors.As(err, &apprErr)) {
			return "", fmt.Errorf("%w: %v", ErrProposalNeedsApproval, err)
		}
		return "", err
	}
	return res.Entry.ID, nil
}

// Request carries the completed run transcript and metadata for Stage 9 `learn`.
type Request struct {
	AccountID          string
	BotID              string
	RunID              string
	Scope              collab.PromptScope
	CompletedUserTurns int
	Force              bool
	Tainted            bool
	ExistingMemory     string
	ExistingSkills     string
	Transcript         string
	EvaluateSkillDraft bool
	Secrets            []render.NamedSecret
}

// Result summarizes what Stage 9 `learn` proposed or dropped.
type Result struct {
	Triggered       bool
	Dropped         bool
	DropReason      string
	MemoryProposals []MemoryProposal
	SkillProposal   *SkillProposal
}

// Config configures a Stage 9 Learner.
type Config struct {
	SideCalls     *sidecall.Executor
	Resolver      collab.PromptResolver
	Knowledge     KnowledgeProposer
	Skills        SkillProposer
	Events        EventSink
	IntervalTurns int
	Clock         ports.Clock
}

// Learner executes post-run Stage 9 self-learning asynchronously after deliver.
type Learner struct {
	sideCalls     *sidecall.Executor
	resolver      collab.PromptResolver
	knowledge     KnowledgeProposer
	skills        SkillProposer
	events        EventSink
	intervalTurns int
	clock         ports.Clock
}

// New constructs a Learner from cfg.
func New(cfg Config) *Learner {
	res := cfg.Resolver
	if res == nil {
		res = prompts.NewDefaultResolver()
	}
	interval := cfg.IntervalTurns
	if interval <= 0 {
		interval = IntervalTurnsFromEnv()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &Learner{
		sideCalls:     cfg.SideCalls,
		resolver:      res,
		knowledge:     cfg.Knowledge,
		skills:        cfg.Skills,
		events:        cfg.Events,
		intervalTurns: interval,
		clock:         clk,
	}
}

// ShouldTrigger reports whether completedUserTurns hits the learning cadence.
func (l *Learner) ShouldTrigger(completedUserTurns int) bool {
	if l == nil || completedUserTurns <= 0 || l.intervalTurns <= 0 {
		return false
	}
	return completedUserTurns%l.intervalTurns == 0
}

// RunAsync spawns Stage 9 learning in a background goroutine with its own
// cancellable context so it never blocks or fails the already-delivered run.
func (l *Learner) RunAsync(parent context.Context, req Request) (<-chan Result, context.CancelFunc) {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(parent))
	done := make(chan Result, 1)
	go func() {
		defer close(done)
		defer cancel()
		done <- l.Run(runCtx, req)
	}()
	return done, cancel
}

type memorySideCallResp struct {
	Proposals []struct {
		Key         string `json:"key"`
		Title       string `json:"title"`
		Summary     string `json:"summary"`
		Content     string `json:"content"`
		LastingRule bool   `json:"lasting_rule"`
	} `json:"proposals"`
}

type skillSideCallResp struct {
	Propose bool   `json:"propose"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
	SkillMD string `json:"skill_md"`
}

// Run executes Stage 9 post-run learning synchronously (used by RunAsync and tests).
// It NEVER returns a fatal error: side-call double failures fail closed by
// dropping proposals cleanly so the completed run is unaffected (AC3).
func (l *Learner) Run(ctx context.Context, req Request) Result {
	if l == nil {
		return Result{Dropped: true, DropReason: "learner_nil"}
	}
	if !req.Force && !l.ShouldTrigger(req.CompletedUserTurns) {
		return Result{Triggered: false}
	}
	if err := ctx.Err(); err != nil {
		return Result{Triggered: true, Dropped: true, DropReason: "cancelled"}
	}
	if l.sideCalls == nil {
		return Result{Triggered: true, Dropped: true, DropReason: "sidecall_unavailable"}
	}
	defer l.sideCalls.ReleaseRun(req.RunID)

	out := Result{Triggered: true}

	// 1. Memory proposals via `learning.post_run.memory`.
	memRes := sidecall.Execute(
		ctx,
		l.sideCalls,
		sidecall.Request{
			RunID:      req.RunID,
			Caller:     sidecall.CallerLearning,
			Scope:      req.Scope,
			SystemSlot: "learning.post_run.memory",
			SystemVars: map[string]any{
				"Memory":     req.ExistingMemory,
				"Transcript": render.Untrusted{Source: "run_transcript", Value: req.Transcript},
			},
			UserText: "Extract durable non-secret memory proposals as JSON.",
			Secrets:  req.Secrets,
		},
		func(resp memorySideCallResp) error {
			for i, p := range resp.Proposals {
				if strings.TrimSpace(p.Key) == "" || strings.TrimSpace(p.Content) == "" {
					return fmt.Errorf("proposal[%d] requires key and content", i)
				}
			}
			return nil
		},
		memorySideCallResp{},
	)

	if memRes.FailClosed {
		out.Dropped = true
		out.DropReason = "memory_sidecall_failed_closed"
	} else {
		for _, raw := range memRes.Value.Proposals {
			if containsSecret(raw.Key) || containsSecret(raw.Title) || containsSecret(raw.Summary) || containsSecret(raw.Content) {
				continue
			}
			prop := MemoryProposal{
				Key:            strings.TrimSpace(raw.Key),
				Title:          firstNonEmpty(strings.TrimSpace(raw.Title), strings.TrimSpace(raw.Key)),
				Summary:        strings.TrimSpace(raw.Summary),
				Content:        strings.TrimSpace(raw.Content),
				LastingRule:    raw.LastingRule,
				Status:         "proposed", // NEVER auto-accepted
				Tainted:        req.Tainted,
				RequiresReview: true, // Always requires human review; explicitly flagged when tainted
			}
			if l.knowledge != nil {
				entryID, err := l.knowledge.ProposeMemory(ctx, req.AccountID, req.BotID, req.RunID, prop)
				if err != nil {
					if errors.Is(err, ErrProposalNeedsApproval) {
						prop.Status = "proposed"
						prop.EntryID = ""
						prop.Tainted = true
						prop.RequiresReview = true
					} else {
						continue
					}
				} else {
					prop.EntryID = entryID
				}
			}
			out.MemoryProposals = append(out.MemoryProposals, prop)
			l.emitProposal(ctx, req, "memory", prop.EntryID, prop.Key, prop.Status, prop.Tainted, prop.RequiresReview)
		}
	}

	// 2. Optional skill draft proposal via `learning.post_run.skill`.
	if req.EvaluateSkillDraft && l.skills != nil {
		skRes := sidecall.Execute(
			ctx,
			l.sideCalls,
			sidecall.Request{
				RunID:      req.RunID,
				Caller:     sidecall.CallerLearning,
				Scope:      req.Scope,
				SystemSlot: "learning.post_run.skill",
				SystemVars: map[string]any{
					"ExistingSkills": req.ExistingSkills,
					"Transcript":     render.Untrusted{Source: "run_transcript", Value: req.Transcript},
				},
				UserText: "Propose a disabled reusable skill draft if warranted as JSON.",
				Secrets:  req.Secrets,
			},
			func(resp skillSideCallResp) error {
				if resp.Propose && (strings.TrimSpace(resp.Name) == "" || strings.TrimSpace(resp.SkillMD) == "") {
					return errors.New("propose=true requires name and skill_md")
				}
				return nil
			},
			skillSideCallResp{},
		)
		if !skRes.FailClosed && skRes.Value.Propose &&
			!containsSecret(skRes.Value.Name) && !containsSecret(skRes.Value.Summary) && !containsSecret(skRes.Value.SkillMD) {
			prop := SkillProposal{
				Name:           strings.TrimSpace(skRes.Value.Name),
				Summary:        strings.TrimSpace(skRes.Value.Summary),
				SkillMD:        strings.TrimSpace(skRes.Value.SkillMD),
				Enabled:        false, // Disabled until human review accepts
				Tainted:        req.Tainted,
				RequiresReview: true,
			}
			if skillID, err := l.skills.ProposeSkill(ctx, req.AccountID, req.BotID, req.RunID, prop); err == nil {
				prop.SkillID = skillID
				out.SkillProposal = &prop
				l.emitProposal(ctx, req, "skill", skillID, prop.Name, "proposed_disabled", prop.Tainted, prop.RequiresReview)
			}
		}
	}

	return out
}

// RenderLastingRules renders human-accepted lasting rules into `learning.lasting_rules`
// (`placement = system_stable`).
func (l *Learner) RenderLastingRules(ctx context.Context, scope collab.PromptScope, acceptedRules []string) (collab.RenderedSlot, error) {
	return l.resolver.Render(ctx, scope, "learning.lasting_rules", map[string]any{
		"Rules": acceptedRules,
	})
}

func (l *Learner) emitProposal(ctx context.Context, req Request, kind, targetID, keyOrName, status string, tainted, requiresReview bool) {
	if l.events == nil {
		return
	}
	l.events.EmitLearningEvent(ctx, ProposalEvent{
		Type:           EventRunLearningProposed,
		AccountID:      req.AccountID,
		BotID:          req.BotID,
		RunID:          req.RunID,
		Kind:           kind,
		TargetID:       targetID,
		KeyOrName:      keyOrName,
		Status:         status,
		Tainted:        tainted,
		RequiresReview: requiresReview,
		Timestamp:      l.clock.Now().UTC(),
	})
}

func containsSecret(s string) bool {
	ok, _ := render.ContainsSecret(s)
	return ok
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
