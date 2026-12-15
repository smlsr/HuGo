package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// PipelineStage enumerates the structured stages of HuGo's multi-step agent
// execution pipeline (CR-048, D-109, docs/spec/DOMAIN-FLOWS.md F1).
type PipelineStage string

const (
	StagePreAI    PipelineStage = "pre_ai"
	StagePlan     PipelineStage = "plan"
	StageResearch PipelineStage = "research"
	StageDecide   PipelineStage = "decide"
	StageExecute  PipelineStage = "execute"
	StageFollowUp PipelineStage = "followup"
	StageEvaluate PipelineStage = "evaluate"
	StageConclude PipelineStage = "conclude"
)

// PipelineConclusionReason describes why a pipeline run concluded.
const (
	ConcludedBySingleStep      = "single_step"
	ConcludedByThresholdMet    = "threshold_met"
	ConcludedByMaxStepsReached = "max_steps_reached"
	ConcludedByTimeBudget      = "time_budget"
)

// MultiStepMode controls when the runner activates multi-step planning and
// iterative self-assessment.
type MultiStepMode string

const (
	// MultiStepAuto activates multi-step planning automatically for realistic
	// multi-part, research/analysis, decision/trade-off, calculation, or
	// follow-up re-evaluation prompts while keeping trivial prompts single-step.
	MultiStepAuto MultiStepMode = ""
	// MultiStepEnabled forces the multi-step planning & evaluation loop.
	MultiStepEnabled MultiStepMode = "enabled"
	// MultiStepDisabled forces single-step execution.
	MultiStepDisabled MultiStepMode = "disabled"
)

const (
	DefaultMaxPipelineSteps = 3
	MaxAllowedPipelineSteps = 6
	DefaultTargetConfidence = 85
	DefaultMinStepBudget    = 8 * time.Second

	assessmentOpenTag  = "<hugo_assessment>"
	assessmentCloseTag = "</hugo_assessment>"
)

// MultiStepConfig bounds and configures the CR-048 multi-step execution pipeline.
type MultiStepConfig struct {
	Mode             MultiStepMode
	MaxPipelineSteps int
	TargetConfidence int
	MinStepBudget    time.Duration
}

// Normalized returns a bounded copy of c with defaults applied.
func (c MultiStepConfig) Normalized(runMaxSteps int) MultiStepConfig {
	out := c
	if out.MaxPipelineSteps <= 0 {
		out.MaxPipelineSteps = DefaultMaxPipelineSteps
	}
	if out.MaxPipelineSteps > MaxAllowedPipelineSteps {
		out.MaxPipelineSteps = MaxAllowedPipelineSteps
	}
	if runMaxSteps > 0 && out.MaxPipelineSteps > runMaxSteps {
		out.MaxPipelineSteps = runMaxSteps
	}
	if out.MaxPipelineSteps < 1 {
		out.MaxPipelineSteps = 1
	}
	if out.TargetConfidence <= 0 {
		out.TargetConfidence = DefaultTargetConfidence
	}
	if out.TargetConfidence > 100 {
		out.TargetConfidence = 100
	}
	if out.MinStepBudget <= 0 {
		out.MinStepBudget = DefaultMinStepBudget
	}
	return out
}

// PlannedStep describes one planned stage in a multi-step task plan.
type PlannedStep struct {
	Index      int           `json:"index"`
	Stage      PipelineStage `json:"stage"`
	Objective  string        `json:"objective"`
	NextAction string        `json:"next_action"`
}

// TaskPlan holds the explicit ordered stage plan constructed in StagePlan.
type TaskPlan struct {
	MultiStep  bool          `json:"multi_step"`
	IsFollowUp bool          `json:"is_followup"`
	Steps      []PlannedStep `json:"steps"`
}

// StepForIndex returns the 1-based PlannedStep for stepIdx, clamping safely to
// the concluding execute step if stepIdx exceeds the planned sequence.
func (p TaskPlan) StepForIndex(stepIdx int) PlannedStep {
	if len(p.Steps) == 0 {
		return PlannedStep{
			Index:      max(1, stepIdx),
			Stage:      StageExecute,
			Objective:  "Produce the complete, verified final response.",
			NextAction: "conclude",
		}
	}
	if stepIdx < 1 {
		return p.Steps[0]
	}
	if stepIdx <= len(p.Steps) {
		return p.Steps[stepIdx-1]
	}
	last := p.Steps[len(p.Steps)-1]
	last.Index = stepIdx
	return last
}

// StepAssessment captures the structured completion and confidence evaluation
// produced after each pipeline step.
type StepAssessment struct {
	PercentComplete int           `json:"percent_complete"`
	ConfidencePct   int           `json:"confidence_pct"`
	NextAction      string        `json:"next_action"`
	Stage           PipelineStage `json:"stage"`
	Parsed          bool          `json:"parsed"`
}

// StepTrace records one evaluated step in PipelineSummary.
type StepTrace struct {
	StepIndex        int           `json:"step_index"`
	Stage            PipelineStage `json:"stage"`
	PercentComplete  int           `json:"percent_complete"`
	ConfidencePct    int           `json:"confidence_pct"`
	NextAction       string        `json:"next_action"`
	DurationMs       float64       `json:"duration_ms"`
	Outcome          string        `json:"outcome"`
	AssessmentParsed bool          `json:"assessment_parsed"`
}

// PipelineSummary is attached to RunResult and persisted in CloudExecutor's
// Run.usage["pipeline"] for run inspection and E2E verification.
type PipelineSummary struct {
	MultiStep            bool           `json:"multi_step"`
	IsFollowUp           bool           `json:"is_followup"`
	StepsTaken           int            `json:"steps_taken"`
	MaxSteps             int            `json:"max_steps"`
	TargetConfidence     int            `json:"target_confidence"`
	StageHits            map[string]int `json:"stage_hits"`
	Stages               []StepTrace    `json:"stages"`
	FinalPercentComplete int            `json:"final_percent_complete"`
	FinalConfidencePct   int            `json:"final_confidence_pct"`
	ConcludedBy          string         `json:"concluded_by"`
}

// Clone returns a deep copy of s.
func (s *PipelineSummary) Clone() *PipelineSummary {
	if s == nil {
		return nil
	}
	cp := *s
	if s.StageHits != nil {
		cp.StageHits = make(map[string]int, len(s.StageHits))
		for k, v := range s.StageHits {
			cp.StageHits[k] = v
		}
	}
	if len(s.Stages) > 0 {
		cp.Stages = append([]StepTrace(nil), s.Stages...)
	}
	return &cp
}

// SummaryMap converts s into a JSON-friendly map for Run.usage["pipeline"].
func (s *PipelineSummary) SummaryMap() map[string]any {
	if s == nil {
		return nil
	}
	hits := make(map[string]int, len(s.StageHits))
	for k, v := range s.StageHits {
		hits[k] = v
	}
	traces := make([]map[string]any, 0, len(s.Stages))
	for _, st := range s.Stages {
		traces = append(traces, map[string]any{
			"step_index":        st.StepIndex,
			"stage":             string(st.Stage),
			"percent_complete":  st.PercentComplete,
			"confidence_pct":    st.ConfidencePct,
			"next_action":       st.NextAction,
			"duration_ms":       st.DurationMs,
			"outcome":           st.Outcome,
			"assessment_parsed": st.AssessmentParsed,
		})
	}
	return map[string]any{
		"multi_step":             s.MultiStep,
		"is_followup":            s.IsFollowUp,
		"steps_taken":            s.StepsTaken,
		"max_steps":              s.MaxSteps,
		"target_confidence":      s.TargetConfidence,
		"stage_hits":             hits,
		"stages":                 traces,
		"final_percent_complete": s.FinalPercentComplete,
		"final_confidence_pct":   s.FinalConfidencePct,
		"concluded_by":           s.ConcludedBy,
	}
}

// DetectFollowUp reports whether conversation history already contains at least
// one prior assistant turn before the current request.
func DetectFollowUp(history []ports.Message) bool {
	for _, msg := range history {
		if msg.Role == ports.RoleAssistant {
			return true
		}
	}
	return false
}

var trustedPromptSources = map[string]struct{}{
	"":          {},
	"user":      {},
	"owner":     {},
	"system":    {},
	"assistant": {},
}

func blockIsUntrustedForPlanning(blk ports.ContentBlock) bool {
	if blk.Untrusted {
		return true
	}
	_, trusted := trustedPromptSources[strings.ToLower(strings.TrimSpace(blk.Source))]
	return !trusted
}

// ExtractLatestUserPrompt extracts concatenated trusted text blocks from the
// most recent user message in history. Untrusted blocks (marked Untrusted:true
// or carrying an untrusted Source such as web/email/mcp/browser/attachment) are
// excluded so untrusted text can never change execution mode
// (docs/spec/DOMAIN-FLOWS.md F2). If the latest user message contains no
// trusted text blocks, it returns "" rather than falling back to stale turns.
func ExtractLatestUserPrompt(history []ports.Message) string {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role != ports.RoleUser {
			continue
		}
		var parts []string
		for _, blk := range history[i].Blocks {
			if blockIsUntrustedForPlanning(blk) {
				continue
			}
			if blk.Kind == ports.BlockKindText && strings.TrimSpace(blk.Text) != "" {
				parts = append(parts, strings.TrimSpace(blk.Text))
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

var (
	numberedItemRe = regexp.MustCompile(`(?m)(?:^|\s)(?:\(?\d+[.)]\s+|step\s+\d+\b)`)
	bulletItemRe   = regexp.MustCompile(`(?m)^\s*[-*]\s+\S`)
	assessTagRe    = regexp.MustCompile(`(?is)<hugo_assessment>\s*(.*?)\s*</hugo_assessment>`)
	assessOpenRe   = regexp.MustCompile(`(?is)<hugo_assessment>[\s\S]*$`)
	actionSafeRe   = regexp.MustCompile(`[^a-z0-9_]+`)
)

var (
	researchSignals = []string{
		"research", "analyze", "analyse", "investigate", "audit",
		"inspect", "summarize", "summarise", "verify", "baseline",
		"workspace", "configuration", "metrics", "identity", "gather",
	}
	decideSignals = []string{
		"decide", "choose", "select", "recommend", "qualif",
		"versus", " vs ", "compare", "evaluate", "option",
		"plan ", "trade-off", "tradeoff", "criteria", "constraint",
		"budget", "threshold", "rule", "disqualif", "winning",
	}
	executeSignals = []string{
		"calculate", "compute", "rollout", "checklist", "projection",
		"re-evaluate", "reevaluate", "recalculate", "capacity", "margin",
		"headroom", "delta", "figures", "exact ", "step-by-step",
		"breakdown", "deliverable",
	}
)

func containsAnySignal(lower string, signals []string) bool {
	for _, s := range signals {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}

// ShouldRunMultiStep determines whether the current run should execute the
// explicit multi-step planning, iterative execution, and self-assessment loop.
func ShouldRunMultiStep(userPrompt string, isFollowUp bool, cfg MultiStepConfig) bool {
	switch cfg.Mode {
	case MultiStepDisabled:
		return false
	case MultiStepEnabled:
		return true
	}

	trimmed := strings.TrimSpace(userPrompt)
	if len(trimmed) < 60 {
		return false
	}
	lower := strings.ToLower(trimmed)

	hasStructuredParts := len(numberedItemRe.FindAllString(trimmed, 3)) >= 2 ||
		len(bulletItemRe.FindAllString(trimmed, 3)) >= 2 ||
		(len(trimmed) >= 120 && strings.Count(trimmed, "\n") >= 2)
	hasResearch := containsAnySignal(lower, researchSignals)
	hasDecide := containsAnySignal(lower, decideSignals)
	hasExecute := containsAnySignal(lower, executeSignals)

	score := 0
	if hasStructuredParts {
		score++
	}
	if hasResearch {
		score++
	}
	if hasDecide {
		score++
	}
	if hasExecute {
		score++
	}
	if score >= 2 {
		return true
	}
	if isFollowUp && len(trimmed) >= 80 && (hasDecide || hasExecute || hasResearch || hasStructuredParts) {
		return true
	}
	return false
}

// BuildTaskPlan constructs a deterministic, bounded multi-step stage plan for
// a task (research -> decide -> execute, or followup -> [decide] -> execute).
func BuildTaskPlan(userPrompt string, isFollowUp bool, maxPipelineSteps int) TaskPlan {
	if maxPipelineSteps < 1 {
		maxPipelineSteps = 1
	}
	lower := strings.ToLower(userPrompt)
	hasDecisionCompare := containsAnySignal(lower, []string{
		"decide", "choose", "select", "versus", " vs ", "compare", "qualif", "option",
		"trade-off", "tradeoff", "constraint", "budget", "criteria", "criterion",
	})

	if maxPipelineSteps == 1 {
		return TaskPlan{
			MultiStep:  true,
			IsFollowUp: isFollowUp,
			Steps: []PlannedStep{
				{
					Index:      1,
					Stage:      StageExecute,
					Objective:  "Verify all facts, make any required decision, compute exact figures, and write the complete final answer.",
					NextAction: "conclude",
				},
			},
		}
	}

	if isFollowUp {
		if maxPipelineSteps >= 3 && hasDecisionCompare {
			return TaskPlan{
				MultiStep:  true,
				IsFollowUp: true,
				Steps: []PlannedStep{
					{
						Index:      1,
						Stage:      StageFollowUp,
						Objective:  "Recall the prior conversation's winning plan, parameters, and conclusions, and map the new follow-up constraints.",
						NextAction: "decide_updated_option",
					},
					{
						Index:      2,
						Stage:      StageDecide,
						Objective:  "Re-evaluate candidate options against the updated constraints and confirm the resulting decision.",
						NextAction: "execute_updated_deliverable",
					},
					{
						Index:      3,
						Stage:      StageExecute,
						Objective:  "Compute every updated figure accurately and produce the complete, self-contained final follow-up response.",
						NextAction: "conclude",
					},
				},
			}
		}
		return TaskPlan{
			MultiStep:  true,
			IsFollowUp: true,
			Steps: []PlannedStep{
				{
					Index:      1,
					Stage:      StageFollowUp,
					Objective:  "Recall the prior conversation's winning plan and retained parameters, verify how the new follow-up constraints apply, and outline the required recalculations.",
					NextAction: "execute_updated_deliverable",
				},
				{
					Index:      2,
					Stage:      StageExecute,
					Objective:  "Compute every updated figure accurately using the prior plan parameters and new constraints, and produce the complete, self-contained final answer.",
					NextAction: "conclude",
				},
			},
		}
	}

	if maxPipelineSteps >= 3 && hasDecisionCompare {
		return TaskPlan{
			MultiStep:  true,
			IsFollowUp: false,
			Steps: []PlannedStep{
				{
					Index:      1,
					Stage:      StageResearch,
					Objective:  "Gather and verify all facts, bot identity details, workspace configuration/metrics, candidate options, and hard constraints from the prompt and system context.",
					NextAction: "decide_winning_option",
				},
				{
					Index:      2,
					Stage:      StageDecide,
					Objective:  "Evaluate each candidate option strictly against every constraint, disqualify non-qualifying options, and select the winning option with exact justification.",
					NextAction: "execute_final_deliverable",
				},
				{
					Index:      3,
					Stage:      StageExecute,
					Objective:  "Compute every requested figure accurately, double-check all arithmetic, and write the complete, self-contained final answer satisfying every part of the user's request.",
					NextAction: "conclude",
				},
			},
		}
	}

	return TaskPlan{
		MultiStep:  true,
		IsFollowUp: false,
		Steps: []PlannedStep{
			{
				Index:      1,
				Stage:      StageResearch,
				Objective:  "Gather and verify all relevant facts, constraints, and inputs required to solve the user's request.",
				NextAction: "execute_final_deliverable",
			},
			{
				Index:      2,
				Stage:      StageExecute,
				Objective:  "Synthesize all verified facts, double-check calculations, and write the complete, self-contained final response.",
				NextAction: "conclude",
			},
		},
	}
}

// BuildStepSystemDirective returns the leading-system-prompt addendum for a
// multi-step pipeline stage. Placing directives in req.System (rather than
// mid-thread system messages) keeps requests valid across Vertex Gemini,
// OpenAI, Anthropic, and xAI.
func BuildStepSystemDirective(plan TaskPlan, stepIdx, maxPipelineSteps int, prev *StepAssessment) string {
	planned := plan.StepForIndex(stepIdx)
	totalPlanned := len(plan.Steps)
	if totalPlanned < 1 {
		totalPlanned = maxPipelineSteps
	}
	isConcludingStep := stepIdx >= totalPlanned || stepIdx >= maxPipelineSteps || planned.Stage == StageExecute

	var b strings.Builder
	b.WriteString("\n\n## Multi-Step Execution Pipeline (CR-048)\n")
	fmt.Fprintf(&b, "- Active step: %d of %d (hard cap %d), stage: `%s`.\n", stepIdx, totalPlanned, maxPipelineSteps, planned.Stage)
	fmt.Fprintf(&b, "- Stage objective: %s\n", planned.Objective)
	if prev != nil {
		fmt.Fprintf(&b, "- Prior step self-assessment: percent_complete=%d, confidence_pct=%d, next_action=%q.\n",
			prev.PercentComplete, prev.ConfidencePct, prev.NextAction)
	}
	if isConcludingStep {
		b.WriteString("- This is the CONCLUDING step: only THIS response is shown to the user. Produce the complete, polished, self-contained final answer satisfying EVERY requirement of the user's original request (including exact bot display name if requested, winning decision, exact verified numbers, and required markdown structure). Do not tell the user to see an earlier scratchpad step.\n")
		fmt.Fprintf(&b, "- End your response with one trailing assessment tag (stripped before display): %s{\"percent_complete\":100,\"confidence_pct\":95,\"next_action\":\"conclude\",\"stage\":\"%s\"}%s\n",
			assessmentOpenTag, planned.Stage, assessmentCloseTag)
	} else {
		suggestedPct := (stepIdx * 100) / (totalPlanned + 1)
		if suggestedPct < 30 {
			suggestedPct = 35
		}
		if suggestedPct > 80 {
			suggestedPct = 75
		}
		b.WriteString("- This is an INTERMEDIATE working step (not yet the final user reply). Focus cleanly on completing this stage's objective accurately and concisely so the next step can build on it.\n")
		fmt.Fprintf(&b, "- End your response with one trailing assessment tag: %s{\"percent_complete\":%d,\"confidence_pct\":80,\"next_action\":\"%s\",\"stage\":\"%s\"}%s (use honest integers 0..100; set percent_complete < 100 and next_action=%q so the next planned stage runs).\n",
			assessmentOpenTag, suggestedPct, planned.NextAction, planned.Stage, assessmentCloseTag, planned.NextAction)
	}
	return b.String()
}

// BuildStepContinuationPrompt constructs the alternating user-role prompt that
// advances the multi-step working context from step k to step k+1.
func BuildStepContinuationPrompt(plan TaskPlan, nextStepIdx, maxPipelineSteps int, prev StepAssessment) string {
	nextPlanned := plan.StepForIndex(nextStepIdx)
	totalPlanned := len(plan.Steps)
	if totalPlanned < 1 {
		totalPlanned = maxPipelineSteps
	}
	isConcluding := nextStepIdx >= totalPlanned || nextStepIdx >= maxPipelineSteps || nextPlanned.Stage == StageExecute
	if isConcluding {
		return fmt.Sprintf(
			"Pipeline evaluation after Step %d: percent_complete=%d%%, confidence_pct=%d%%, next_action=%q. Proceed to concluding Step %d (`%s`): %s Write the complete, self-contained final answer to the user's original request, and append the `<hugo_assessment>` JSON block.",
			nextStepIdx-1, prev.PercentComplete, prev.ConfidencePct, prev.NextAction, nextStepIdx, nextPlanned.Stage, nextPlanned.Objective,
		)
	}
	return fmt.Sprintf(
		"Pipeline evaluation after Step %d: percent_complete=%d%%, confidence_pct=%d%%, next_action=%q. Proceed to Step %d (`%s`): %s Append the `<hugo_assessment>` JSON block at the end.",
		nextStepIdx-1, prev.PercentComplete, prev.ConfidencePct, prev.NextAction, nextStepIdx, nextPlanned.Stage, nextPlanned.Objective,
	)
}

type rawAssessmentPayload struct {
	PercentComplete *float64 `json:"percent_complete"`
	ConfidencePct   *float64 `json:"confidence_pct"`
	NextAction      string   `json:"next_action"`
	Stage           string   `json:"stage"`
}

func clampPct(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func normalizeNextAction(raw, fallback string) string {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	cleaned = strings.ReplaceAll(cleaned, "-", "_")
	cleaned = strings.ReplaceAll(cleaned, " ", "_")
	cleaned = actionSafeRe.ReplaceAllString(cleaned, "_")
	cleaned = strings.Trim(cleaned, "_")
	if len(cleaned) > 64 {
		cleaned = strings.Trim(cleaned[:64], "_")
	}
	if cleaned == "" {
		return fallback
	}
	return cleaned
}

func normalizeStageName(raw string, fallback PipelineStage) PipelineStage {
	switch PipelineStage(strings.ToLower(strings.TrimSpace(raw))) {
	case StagePreAI, StagePlan, StageResearch, StageDecide, StageExecute, StageFollowUp, StageEvaluate, StageConclude:
		return PipelineStage(strings.ToLower(strings.TrimSpace(raw)))
	default:
		return fallback
	}
}

// StripAssessmentBlock removes any <hugo_assessment>...</hugo_assessment> (or
// truncated trailing <hugo_assessment>...) tag from model output so internal
// pipeline metadata never leaks into user-visible transcripts.
func StripAssessmentBlock(raw string) string {
	if raw == "" {
		return ""
	}
	cleaned := assessTagRe.ReplaceAllString(raw, "")
	cleaned = assessOpenRe.ReplaceAllString(cleaned, "")
	return strings.TrimSpace(cleaned)
}

// ParseStepAssessment deterministically extracts StepAssessment from raw model
// output and returns both the assessment and the stripped user-facing text.
// If the model omits or emits malformed JSON inside <hugo_assessment>, it
// applies a fail-closed deterministic fallback without erroring or warning.
func ParseStepAssessment(
	raw string,
	stepIdx int,
	plannedSteps int,
	maxPipelineSteps int,
	currentStage PipelineStage,
	nextPlannedAction string,
	multiStep bool,
) (StepAssessment, string) {
	cleanText := StripAssessmentBlock(raw)

	fallbackAction := nextPlannedAction
	if fallbackAction == "" {
		fallbackAction = "conclude"
	}

	if matches := assessTagRe.FindAllStringSubmatch(raw, -1); len(matches) > 0 {
		lastInner := strings.TrimSpace(matches[len(matches)-1][1])
		// Strip optional markdown code fences inside the tag.
		lastInner = strings.TrimPrefix(lastInner, "```json")
		lastInner = strings.TrimPrefix(lastInner, "```")
		lastInner = strings.TrimSuffix(lastInner, "```")
		lastInner = strings.TrimSpace(lastInner)

		var payload rawAssessmentPayload
		if err := json.Unmarshal([]byte(lastInner), &payload); err == nil &&
			(payload.PercentComplete != nil || payload.ConfidencePct != nil || strings.TrimSpace(payload.NextAction) != "") {
			pct := 100
			if payload.PercentComplete != nil {
				pct = clampPct(int(math.Round(*payload.PercentComplete)))
			} else if multiStep && stepIdx < plannedSteps && stepIdx < maxPipelineSteps {
				pct = fallbackIntermediatePercent(stepIdx, plannedSteps)
			}

			conf := DefaultTargetConfidence
			if payload.ConfidencePct != nil {
				conf = clampPct(int(math.Round(*payload.ConfidencePct)))
			} else if multiStep && stepIdx < plannedSteps && stepIdx < maxPipelineSteps {
				conf = 75
			} else {
				conf = 90
			}

			act := normalizeNextAction(payload.NextAction, fallbackAction)
			if pct >= 100 && payload.NextAction == "" {
				act = "conclude"
			}
			st := normalizeStageName(payload.Stage, currentStage)

			return StepAssessment{
				PercentComplete: pct,
				ConfidencePct:   conf,
				NextAction:      act,
				Stage:           st,
				Parsed:          true,
			}, cleanText
		}
	}

	// Fail-closed deterministic fallback (INFO-only, never WARN/ERROR).
	if !multiStep {
		pct, conf := 100, 90
		if cleanText == "" {
			pct, conf = 0, 0
		}
		return StepAssessment{
			PercentComplete: pct,
			ConfidencePct:   conf,
			NextAction:      "conclude",
			Stage:           currentStage,
			Parsed:          false,
		}, cleanText
	}

	if stepIdx < plannedSteps && stepIdx < maxPipelineSteps {
		return StepAssessment{
			PercentComplete: fallbackIntermediatePercent(stepIdx, plannedSteps),
			ConfidencePct:   clampPct(65 + stepIdx*10),
			NextAction:      normalizeNextAction(nextPlannedAction, "execute_final_deliverable"),
			Stage:           currentStage,
			Parsed:          false,
		}, cleanText
	}

	pct, conf := 100, 88
	if cleanText == "" {
		pct, conf = 50, 50
	}
	return StepAssessment{
		PercentComplete: pct,
		ConfidencePct:   conf,
		NextAction:      "conclude",
		Stage:           currentStage,
		Parsed:          false,
	}, cleanText
}

func fallbackIntermediatePercent(stepIdx, plannedSteps int) int {
	if plannedSteps <= 1 {
		return 50
	}
	pct := (stepIdx * 100) / (plannedSteps + 1)
	if pct < 35 {
		pct = 35
	}
	if pct > 80 {
		pct = 80
	}
	return pct
}

// ShouldContinuePipeline decides whether the multi-step loop should execute
// another stage based on (percent_complete, confidence_pct, next_action) and
// bounded step / deadline guards.
func ShouldContinuePipeline(
	ctx context.Context,
	now time.Time,
	assessment StepAssessment,
	stepIdx int,
	maxPipelineSteps int,
	turnsUsed int,
	maxTurns int,
	cfg MultiStepConfig,
) (cont bool, concludedBy string) {
	satisfied := assessment.PercentComplete >= 100 &&
		assessment.ConfidencePct >= cfg.TargetConfidence &&
		(assessment.NextAction == "" || assessment.NextAction == "conclude")
	if satisfied {
		return false, ConcludedByThresholdMet
	}
	if stepIdx >= maxPipelineSteps || turnsUsed >= maxTurns {
		return false, ConcludedByMaxStepsReached
	}
	if dl, ok := ctx.Deadline(); ok {
		remaining := dl.Sub(now)
		if remaining < cfg.MinStepBudget {
			return false, ConcludedByTimeBudget
		}
	}
	return true, ""
}

// extractAssistantText returns concatenated text blocks from msg.
func extractAssistantText(msg *ports.Message) string {
	if msg == nil {
		return ""
	}
	var parts []string
	for _, blk := range msg.Blocks {
		if blk.Kind == ports.BlockKindText && blk.Text != "" {
			parts = append(parts, blk.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// messageContainsAssessmentTag reports whether any text or thinking block in
// msg contains an <hugo_assessment> opening tag (case-insensitive ASCII).
func messageContainsAssessmentTag(msg *ports.Message) bool {
	if msg == nil {
		return false
	}
	for _, blk := range msg.Blocks {
		if blk.Kind != ports.BlockKindText && blk.Kind != ports.BlockKindThinking {
			continue
		}
		if asciiIndexFold(blk.Text, assessmentOpenTag) >= 0 {
			return true
		}
	}
	return false
}

// stripAssessmentFromMessage clones msg with all <hugo_assessment> blocks
// removed from both text and thinking blocks while preserving other block
// types, usage metadata, and at least one block when msg had blocks.
func stripAssessmentFromMessage(msg *ports.Message) *ports.Message {
	if msg == nil {
		return nil
	}
	cp := *msg
	cp.Blocks = make([]ports.ContentBlock, 0, len(msg.Blocks))
	for _, blk := range msg.Blocks {
		if blk.Kind == ports.BlockKindText || blk.Kind == ports.BlockKindThinking {
			cleaned := StripAssessmentBlock(blk.Text)
			if cleaned == "" && len(msg.Blocks) > 1 {
				continue
			}
			blk.Text = cleaned
		}
		cp.Blocks = append(cp.Blocks, blk)
	}
	if len(cp.Blocks) == 0 && len(msg.Blocks) > 0 {
		cp.Blocks = append(cp.Blocks, ports.ContentBlock{Kind: ports.BlockKindText, Text: ""})
	}
	return &cp
}

// asciiLowerByte folds ASCII uppercase letters 'A'..'Z' to 'a'..'z' without
// altering any other byte (including all multi-byte UTF-8 continuation/leading
// bytes >= 0x80), preserving exact 1:1 byte indices against the original string.
func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// asciiIndexFold finds the first byte offset in s matching lowercase ASCII
// needle case-insensitively, or -1 if absent. Indices are exact offsets into s.
func asciiIndexFold(s, lowerNeedle string) int {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return 0
	}
	if len(s) < nLen {
		return -1
	}
	limit := len(s) - nLen
	first := lowerNeedle[0]
	for i := 0; i <= limit; i++ {
		if asciiLowerByte(s[i]) != first {
			continue
		}
		matched := true
		for j := 1; j < nLen; j++ {
			if asciiLowerByte(s[i+j]) != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

// asciiSuffixPrefixLen returns the longest length n (1 <= n < len(lowerTag))
// such that the last n bytes of s match lowerTag[:n] under ASCII case folding.
// Because every matched byte is pure ASCII (< 0x80), len(s)-n is guaranteed to
// be a valid UTF-8 boundary.
func asciiSuffixPrefixLen(s, lowerTag string) int {
	maxHold := len(lowerTag) - 1
	if len(s) < maxHold {
		maxHold = len(s)
	}
	for n := maxHold; n >= 1; n-- {
		start := len(s) - n
		matched := true
		for j := 0; j < n; j++ {
			if asciiLowerByte(s[start+j]) != lowerTag[j] {
				matched = false
				break
			}
		}
		if matched {
			return n
		}
	}
	return 0
}

// assessmentStreamFilter suppresses <hugo_assessment>...</hugo_assessment> tags
// from incremental streaming text deltas so SSE subscribers never see raw
// internal assessment markup while non-tag text (including any text before or
// after a closed assessment tag and arbitrary Unicode) streams cleanly.
type assessmentStreamFilter struct {
	buf       string
	insideTag bool
}

func (f *assessmentStreamFilter) Push(chunk string) string {
	if chunk == "" {
		return ""
	}
	combined := f.buf + chunk
	f.buf = ""

	var out strings.Builder
	for len(combined) > 0 {
		if f.insideTag {
			closeIdx := asciiIndexFold(combined, assessmentCloseTag)
			if closeIdx >= 0 {
				f.insideTag = false
				combined = combined[closeIdx+len(assessmentCloseTag):]
				continue
			}
			// Keep only enough trailing bytes to detect a split </hugo_assessment>.
			keep := len(assessmentCloseTag) - 1
			if len(combined) > keep {
				f.buf = combined[len(combined)-keep:]
			} else {
				f.buf = combined
			}
			return out.String()
		}

		openIdx := asciiIndexFold(combined, assessmentOpenTag)
		if openIdx >= 0 {
			out.WriteString(combined[:openIdx])
			f.insideTag = true
			combined = combined[openIdx+len(assessmentOpenTag):]
			continue
		}

		keep := asciiSuffixPrefixLen(combined, assessmentOpenTag)
		out.WriteString(combined[:len(combined)-keep])
		f.buf = combined[len(combined)-keep:]
		return out.String()
	}
	return out.String()
}

func (f *assessmentStreamFilter) Flush() string {
	if f.insideTag || f.buf == "" {
		f.buf = ""
		return ""
	}
	out := f.buf
	f.buf = ""
	return out
}

// messageHasSerializableContent reports whether msg has at least one block that
// all LLM provider drivers serialize into assistant conversation history.
// BlockKindThinking alone is NOT sufficient because anthropic, openai,
// openaicompat, xai, and hugoinference drivers omit thinking blocks when
// serializing prior assistant turns (and google drops empty thinking blocks).
func messageHasSerializableContent(msg *ports.Message) bool {
	if msg == nil {
		return false
	}
	for _, blk := range msg.Blocks {
		switch blk.Kind {
		case ports.BlockKindText:
			if strings.TrimSpace(blk.Text) != "" {
				return true
			}
		case ports.BlockKindThinking:
			// Omitted by most provider serializers; cannot carry turn separation alone.
			continue
		case ports.BlockKindImage:
			if len(blk.Data) > 0 || strings.TrimSpace(blk.URL) != "" {
				return true
			}
		case ports.BlockKindToolCall:
			if blk.ToolCall != nil {
				return true
			}
		case ports.BlockKindToolResult:
			if blk.ToolOutput != nil {
				return true
			}
		}
	}
	return false
}

// stripTextBlocksForEvent returns a copy of blocks omitting text and thinking
// blocks while keeping tool_call / non-prose blocks intact (used when
// intermediate multi-step turns invoke tools so scratchpad prose and thinking
// traces are never emitted as user-facing messages).
func stripTextBlocksForEvent(blocks []ports.ContentBlock) []ports.ContentBlock {
	out := make([]ports.ContentBlock, 0, len(blocks))
	for _, blk := range blocks {
		if blk.Kind == ports.BlockKindText || blk.Kind == ports.BlockKindThinking {
			continue
		}
		out = append(out, blk)
	}
	return out
}
