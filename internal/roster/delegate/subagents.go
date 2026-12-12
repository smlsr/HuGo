package delegate

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// MaxSubagents is the maximum number of parallel short-lived copies of a bot
// that spawn_subagents may launch in one call.
const MaxSubagents = 5

// SubagentDeniedTools lists privileged or recursive tools that a short-lived
// subagent copy is never permitted to hold in its narrowed tool set.
var SubagentDeniedTools = map[string]bool{
	ToolDelegate:        true,
	ToolMessageBot:      true,
	ToolSpawnSubagents:  true,
	"approval_answer":   true,
	"approval_respond":  true,
	"approval_mode_set": true,
	"policy_rule_write": true,
	"policy_rule_add":   true,
	"plugin_install":    true,
}

// SubagentTask defines one parallel short-lived task for a copy of the same bot.
type SubagentTask struct {
	// ID optionally labels the task for correlation (auto-assigned if empty).
	ID string `json:"id,omitempty"`
	// Brief is the task instructions for this subagent copy.
	Brief string `json:"brief"`
	// Payload is optional structured JSON input for this subagent copy.
	Payload json.RawMessage `json:"payload,omitempty"`
	// ArtifactRefs are optional content-addressed blob refs.
	ArtifactRefs []ArtifactRef `json:"artifact_refs,omitempty"`
	// AllowedTools optionally narrows this task's tool set further than the batch allowlist.
	AllowedTools []string `json:"allowed_tools,omitempty"`
	// Timeout optionally bounds this individual subagent's execution.
	Timeout time.Duration `json:"timeout,omitempty"`
}

// SpawnSubagentsRequest launches 1..5 parallel short-lived copies of the same
// bot with a narrowed tool set, returning summaries and attributing all token
// and cost usage to the root run.
type SpawnSubagentsRequest struct {
	ParentAssignmentID   string
	RootID               string
	RootRunID            string
	Origin               Origin
	StartingApprovalMode ports.PolicyMode
	BotID                string
	Requester            Party
	// ParentTools lists the tools held by the parent run. Subagents cannot request
	// any tool outside ParentTools (when ParentTools is provided).
	ParentTools []string
	// AllowedTools is the batch-level narrowed tool allowlist for all subagents.
	AllowedTools     []string
	Tasks            []SubagentTask
	ActorSubject     string
	RequesterTainted bool
	IdempotencyKey   string
}

// SubagentResult captures one short-lived subagent's summary and attributed usage.
type SubagentResult struct {
	TaskID        string           `json:"task_id"`
	AssignmentID  string           `json:"assignment_id"`
	RunID         string           `json:"run_id,omitempty"`
	Status        AssignmentStatus `json:"status"`
	Summary       string           `json:"summary"`
	ResultData    json.RawMessage  `json:"result_data,omitempty"`
	NarrowedTools []string         `json:"narrowed_tools"`
	Usage         *UsageRecord     `json:"usage,omitempty"`
	Error         string           `json:"error,omitempty"`
	Untrusted     bool             `json:"untrusted"`
	Source        string           `json:"source"`
}

// SpawnSubagentsResult aggregates the ordered summaries and root-attributed
// token/cost usage of all spawned subagents.
type SpawnSubagentsResult struct {
	AccountID       string           `json:"account_id"`
	RootID          string           `json:"root_id"`
	RootRunID       string           `json:"root_run_id"`
	BotID           string           `json:"bot_id"`
	Depth           int              `json:"depth"`
	Origin          Origin           `json:"origin"`
	PolicyMode      ports.PolicyMode `json:"policy_mode"`
	NarrowedTools   []string         `json:"narrowed_tools"`
	Results         []SubagentResult `json:"results"`
	CombinedSummary string           `json:"combined_summary"`
	TotalTokens     ports.TokenUsage `json:"total_tokens"`
	TotalCostMicros int64            `json:"total_cost_micros"`
	Untrusted       bool             `json:"untrusted"`
}

// NarrowTools computes the strictly narrowed tool allowlist for a subagent.
// It rejects any tool in SubagentDeniedTools and (when parentTools is non-empty)
// rejects any tool not present in parentTools so subagents can never widen
// permissions.
func NarrowTools(parentTools, requestedTools []string) ([]string, error) {
	parentSet := make(map[string]bool, len(parentTools))
	for _, t := range parentTools {
		name := strings.TrimSpace(t)
		if name != "" {
			parentSet[name] = true
		}
	}

	seen := make(map[string]bool)
	var out []string

	if len(requestedTools) > 0 {
		for _, raw := range requestedTools {
			name := strings.TrimSpace(raw)
			if name == "" {
				continue
			}
			if SubagentDeniedTools[name] {
				return nil, fmt.Errorf("%w: tool %q is forbidden for subagents", ErrToolWideningNotAllowed, name)
			}
			if len(parentSet) > 0 && !parentSet[name] {
				return nil, fmt.Errorf("%w: tool %q is not in parent tool set", ErrToolWideningNotAllowed, name)
			}
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	} else {
		for name := range parentSet {
			if SubagentDeniedTools[name] {
				continue
			}
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}

	sort.Strings(out)
	return out, nil
}

// FilterToolRegistry creates a new loop.ToolRegistry containing only the tools
// from parent whose names appear in allowed (and never any tool in SubagentDeniedTools).
func FilterToolRegistry(parent *loop.ToolRegistry, allowed []string) *loop.ToolRegistry {
	filtered := loop.NewToolRegistry()
	if parent == nil || len(allowed) == 0 {
		return filtered
	}
	allowSet := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		n := strings.TrimSpace(name)
		if n != "" && !SubagentDeniedTools[n] {
			allowSet[n] = true
		}
	}
	for _, name := range parent.Names() {
		if !allowSet[name] {
			continue
		}
		reg, ok := parent.Lookup(name)
		if !ok {
			continue
		}
		var opts []loop.ToolOption
		if reg.Description != "" {
			opts = append(opts, loop.WithDescription(reg.Description))
		}
		if len(reg.InputSchema) > 0 {
			opts = append(opts, loop.WithInputSchema(reg.InputSchema))
		}
		opts = append(opts, loop.WithClass(reg.Class))
		if reg.ActionKind != "" {
			opts = append(opts, loop.WithActionKind(reg.ActionKind))
		}
		if reg.Untrusted {
			opts = append(opts, loop.WithUntrusted(reg.Source))
		}
		_ = filtered.Register(name, reg.Handler, reg.Annotations, opts...)
	}
	return filtered
}

func filterToolSpecs(specs []ports.ToolSpec, allowed []string) []ports.ToolSpec {
	if len(specs) == 0 || len(allowed) == 0 {
		return specs
	}
	allowSet := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		n := strings.TrimSpace(name)
		if n != "" && !SubagentDeniedTools[n] {
			allowSet[n] = true
		}
	}
	out := make([]ports.ToolSpec, 0, len(allowed))
	for _, sp := range specs {
		if allowSet[sp.Name] {
			out = append(out, sp)
		}
	}
	return out
}

// SpawnSubagents runs up to 5 parallel short-lived copies of the same bot with
// a narrowed tool set, returning ordered untrusted summaries and attributing
// every subagent's token and cost usage to the root run.
func (s *Service) SpawnSubagents(ctx context.Context, req SpawnSubagentsRequest) (*SpawnSubagentsResult, error) {
	return s.spawnSubagentsInternal(ctx, req, false)
}

func (s *Service) spawnSubagentsInternal(ctx context.Context, req SpawnSubagentsRequest, preApproved bool) (*SpawnSubagentsResult, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	ctx, span := s.tracer.Start(ctx, "roster.subagents.spawn")
	defer span.End()

	if len(req.Tasks) == 0 {
		return nil, fmt.Errorf("%w: at least one subagent task is required", ports.ErrInvalidInput)
	}
	if len(req.Tasks) > MaxSubagents {
		return nil, fmt.Errorf("%w: requested %d tasks", ErrTooManySubagents, len(req.Tasks))
	}
	for i, t := range req.Tasks {
		if strings.TrimSpace(t.Brief) == "" {
			return nil, fmt.Errorf("%w: tasks[%d].brief is required", ports.ErrInvalidInput, i)
		}
		if err := ValidateArtifactRefs(t.ArtifactRefs); err != nil {
			return nil, err
		}
		if len(t.Payload) > 0 && !json.Valid(t.Payload) {
			return nil, fmt.Errorf("%w: tasks[%d].payload must be valid json", ports.ErrInvalidInput, i)
		}
	}
	if s.runner == nil {
		return nil, fmt.Errorf("%w: assignee runner is required for spawn_subagents", ports.ErrInvalidInput)
	}

	idemKey, idemHash, cached, err := s.checkIdempotency(accountID, "spawn_subagents", req.IdempotencyKey, req)
	if err != nil {
		return nil, err
	}
	if cached != nil {
		return cached.(*SpawnSubagentsResult), nil
	}

	botID := firstNonEmpty(req.BotID, req.Requester.BotID, req.Requester.ID)
	bot, err := s.loadTenantBot(ctx, accountID, botID)
	if err != nil {
		s.logOutcome(ctx, accountID, botID, req.Requester.RunID, "not_found")
		return nil, err
	}

	authority, parentID, err := s.resolveChildAuthority(ctx, accountID, req.ParentAssignmentID, req.RootID, req.RootRunID, req.Origin, req.StartingApprovalMode, req.Requester, &bot, bot)
	if err != nil {
		s.logOutcome(ctx, accountID, botID, req.Requester.RunID, outcomeTag(err))
		return nil, err
	}
	if authority.Depth > MaxDelegationDepth {
		s.logOutcome(ctx, accountID, botID, req.Requester.RunID, "depth_limit_exceeded")
		return nil, fmt.Errorf("%w: depth %d exceeds max %d", ErrDepthLimitExceeded, authority.Depth, MaxDelegationDepth)
	}

	actorSub := resolveActorSubject(req.ActorSubject, authority.DelegatedByUserID, req.Requester)
	if err := s.authorizeCasbin(ctx, accountID, actorSub, "bot", "delegate"); err != nil {
		s.logOutcome(ctx, accountID, botID, req.Requester.RunID, "authz_denied")
		return nil, err
	}
	if err := s.authorizeCasbin(ctx, accountID, actorSub, "assignment", "write"); err != nil {
		s.logOutcome(ctx, accountID, botID, req.Requester.RunID, "authz_denied")
		return nil, err
	}

	// Compute batch narrowed tool set and per-task narrowed tool sets (never widening).
	batchTools, err := NarrowTools(req.ParentTools, req.AllowedTools)
	if err != nil {
		s.logOutcome(ctx, accountID, botID, req.Requester.RunID, "tool_widening_denied")
		return nil, err
	}
	taskTools := make([][]string, len(req.Tasks))
	for i, task := range req.Tasks {
		base := batchTools
		if len(base) == 0 {
			base = req.ParentTools
		}
		narrowed, err := NarrowTools(base, task.AllowedTools)
		if err != nil {
			s.logOutcome(ctx, accountID, botID, req.Requester.RunID, "tool_widening_denied")
			return nil, err
		}
		taskTools[i] = narrowed
	}

	if authority.RootID == "" {
		authority.RootID = firstNonEmpty(req.Requester.RunID, bots.NewULID(s.clock))
	}
	if authority.RootRunID == "" {
		authority.RootRunID = authority.RootID
	}

	callID := bots.NewULID(s.clock)
	if err := s.enforcePolicyAndAudit(ctx, policyGateInput{
		AccountID:      accountID,
		BotID:          bot.ID,
		ConversationID: req.Requester.ConversationID,
		RunID:          req.Requester.RunID,
		ToolName:       ToolSpawnSubagents,
		CallID:         callID,
		Target:         "subagents:" + bot.ID,
		TargetBotID:    bot.ID,
		Origin:         authority.Origin,
		ApprovalMode:   authority.ApprovalMode,
		Tainted:        req.RequesterTainted || authority.Depth > 1,
		Depth:          authority.Depth,
		Mode:           ModeWork,
		SubagentCount:  len(req.Tasks),
		NarrowedTools:  batchTools,
		PreApproved:    preApproved,
	}); err != nil {
		s.logOutcome(ctx, accountID, bot.ID, req.Requester.RunID, outcomeTag(err))
		return nil, err
	}

	secrets := s.secrets()

	// Pre-create all subagent assignment rows before launching goroutines so ULIDs
	// and persistence order are deterministic.
	type preparedTask struct {
		idx        int
		taskID     string
		assignment Assignment
		tools      []string
		timeout    time.Duration
	}
	prepared := make([]preparedTask, len(req.Tasks))
	for i, task := range req.Tasks {
		taskID := strings.TrimSpace(task.ID)
		if taskID == "" {
			taskID = fmt.Sprintf("subagent-%d", i+1)
		}
		cleanBrief := ScrubText(task.Brief, secrets)
		cleanPayload, err := ScrubJSON(task.Payload, secrets)
		if err != nil {
			return nil, err
		}
		assignID := bots.NewULID(s.clock)
		reqParty := req.Requester
		if reqParty.Kind == "" {
			reqParty.Kind = PartyKindBot
		}
		if reqParty.BotID == "" {
			reqParty.BotID = bot.ID
		}
		if reqParty.ID == "" {
			reqParty.ID = bot.ID
		}
		reqParty.ApprovalMode = authority.ApprovalMode
		reqParty.DelegatedByUser = authority.DelegatedByUserID
		reqParty.Payload = cleanPayload
		reqParty.ArtifactRefs = cloneArtifactRefs(task.ArtifactRefs)

		a := Assignment{
			ID:        assignID,
			AccountID: accountID,
			RootID:    authority.RootID,
			ParentID:  parentID,
			Depth:     authority.Depth,
			Origin:    authority.Origin,
			Requester: reqParty,
			Assignee: Party{
				Kind:            PartyKindBot,
				ID:              bot.ID,
				BotID:           bot.ID,
				ApprovalMode:    authority.ApprovalMode,
				DelegatedByUser: authority.DelegatedByUserID,
				SubagentTaskID:  taskID,
				NarrowedTools:   append([]string(nil), taskTools[i]...),
			},
			Brief:      cleanBrief,
			Mode:       ModeWork,
			Status:     StatusWorking,
			Tainted:    true,
			RootRunID:  authority.RootRunID,
			PolicyMode: authority.ApprovalMode,
		}
		model, err := assignmentToModel(a)
		if err != nil {
			return nil, err
		}
		if err := s.inTx(ctx, func(txCtx context.Context) error {
			return s.assignments.Put(txCtx, model)
		}); err != nil {
			return nil, fmt.Errorf("create subagent assignment %s: %w", taskID, err)
		}
		prepared[i] = preparedTask{
			idx:        i,
			taskID:     taskID,
			assignment: a,
			tools:      taskTools[i],
			timeout:    task.Timeout,
		}
	}

	// Execute up to 5 short-lived subagent copies in parallel, collecting
	// outcomes in-memory first so persistence and root usage attribution run
	// deterministically without concurrent write contention.
	type completedSubagent struct {
		assignment Assignment
		result     SubagentResult
		usage      *UsageRecord
	}
	completed := make([]completedSubagent, len(prepared))
	var (
		wg          sync.WaitGroup
		usageMu     sync.Mutex
		totalTokens ports.TokenUsage
		totalCost   int64
	)

	for _, pt := range prepared {
		pt := pt
		wg.Add(1)
		go func() {
			defer wg.Done()

			subCtx := ctx
			var cancel context.CancelFunc
			if pt.timeout > 0 {
				subCtx, cancel = context.WithTimeout(ctx, pt.timeout)
				defer cancel()
			}

			subRunID := bots.NewULID(s.clock)
			source := "subagent:" + bot.ID
			turnIn := AssigneeTurnInput{
				AccountID:      accountID,
				Assignment:     pt.assignment,
				Bot:            bot,
				RunID:          subRunID,
				ConversationID: "subagent:" + pt.assignment.ID,
				RootID:         authority.RootID,
				RootRunID:      authority.RootRunID,
				ParentRunID:    req.Requester.RunID,
				Origin:         authority.Origin,
				PolicyMode:     authority.ApprovalMode,
				Tainted:        true,
				Brief:          pt.assignment.Brief,
				Payload:        pt.assignment.Requester.Payload,
				ArtifactRefs:   cloneArtifactRefs(pt.assignment.Requester.ArtifactRefs),
				AllowedTools:   append([]string(nil), pt.tools...),
				History: []ports.Message{
					{
						Role: ports.RoleUser,
						Blocks: []ports.ContentBlock{
							{
								Kind:      ports.BlockKindText,
								Text:      formatDelegatedBrief(pt.assignment),
								Untrusted: true,
								Source:    source,
							},
						},
					},
				},
				Metadata: map[string]string{
					"assignment_id":    pt.assignment.ID,
					"subagent_task_id": pt.taskID,
					"root_id":          authority.RootID,
					"root_run_id":      authority.RootRunID,
					"delegation_depth": strconv.Itoa(authority.Depth),
					"origin":           string(authority.Origin),
					"policy_mode":      string(authority.ApprovalMode),
					"narrowed_tools":   strings.Join(pt.tools, ","),
				},
			}

			out, runErr := s.runSubagentSafely(subCtx, turnIn)

			now := s.clock.Now().UTC()
			finalRunID := firstNonEmpty(out.RunID, subRunID)
			finalStatus := StatusDone
			summaryText := ScrubText(out.Result, secrets)
			errMsg := ""
			if runErr != nil {
				if subCtx.Err() != nil {
					finalStatus = StatusCancelled
				} else {
					finalStatus = StatusFailed
				}
				errMsg = ScrubText(runErr.Error(), secrets)
				if summaryText == "" {
					summaryText = errMsg
				}
			} else if out.Status == loop.StatusFailed {
				finalStatus = StatusFailed
				errMsg = firstNonEmpty(summaryText, "subagent failed")
			} else if out.Status == loop.StatusCancelled {
				finalStatus = StatusCancelled
				errMsg = firstNonEmpty(summaryText, "subagent cancelled")
			} else if out.Status == loop.StatusWaitingApproval || out.Status == loop.StatusWaitingUser {
				finalStatus = StatusWaiting
			}

			cleanData, _ := ScrubJSON(out.ResultData, secrets)
			var usageRec *UsageRecord
			if hasUsage(out.Usage, out.CostMicros) {
				norm := normalizeTokenUsage(out.Usage)
				usageRec = &UsageRecord{
					AccountID:    accountID,
					RootID:       authority.RootID,
					RootRunID:    authority.RootRunID,
					AssignmentID: pt.assignment.ID,
					RunID:        finalRunID,
					BotID:        bot.ID,
					Depth:        authority.Depth,
					Model:        out.Model,
					Tokens:       norm,
					CostMicros:   out.CostMicros,
					RecordedAt:   now,
				}
				usageMu.Lock()
				totalTokens = addTokenUsage(totalTokens, norm)
				totalCost += out.CostMicros
				usageMu.Unlock()
			}

			updated := pt.assignment
			updated.Assignee.RunID = finalRunID
			updated.Assignee.ResultData = cleanData
			updated.Assignee.Usage = usageRec
			updated.Status = finalStatus
			updated.Result = summaryText

			completed[pt.idx] = completedSubagent{
				assignment: updated,
				usage:      usageRec,
				result: SubagentResult{
					TaskID:        pt.taskID,
					AssignmentID:  pt.assignment.ID,
					RunID:         finalRunID,
					Status:        finalStatus,
					Summary:       summaryText,
					ResultData:    cleanData,
					NarrowedTools: append([]string(nil), pt.tools...),
					Usage:         usageRec,
					Error:         errMsg,
					Untrusted:     true,
					Source:        source,
				},
			}
		}()
	}

	wg.Wait()

	// Persist all subagent assignment outcomes and attribute usage to the root run atomically.
	// Use WithoutCancel so cancelled subagent runs still record their terminal status and usage.
	persistCtx := context.WithoutCancel(ctx)
	results := make([]SubagentResult, len(completed))
	if err := s.inTx(persistCtx, func(txCtx context.Context) error {
		for i, c := range completed {
			results[i] = c.result
			model, err := assignmentToModel(c.assignment)
			if err != nil {
				return err
			}
			if err := s.assignments.Put(txCtx, model); err != nil {
				return fmt.Errorf("update subagent assignment %s: %w", c.result.TaskID, err)
			}
			if c.usage != nil {
				if err := s.attributeUsageToRootRunTx(txCtx, *c.usage); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("persist subagent outcomes: %w", err)
	}
	if s.usageSink != nil {
		for _, c := range completed {
			if c.usage != nil {
				if err := s.usageSink.RecordDelegatedUsage(persistCtx, *c.usage); err != nil {
					return nil, fmt.Errorf("record subagent usage: %w", err)
				}
			}
		}
	}

	var combined strings.Builder
	for i, r := range results {
		if i > 0 {
			combined.WriteString("\n\n")
		}
		combined.WriteString("[")
		combined.WriteString(r.TaskID)
		combined.WriteString(" | ")
		combined.WriteString(string(r.Status))
		combined.WriteString("]\n")
		combined.WriteString(r.Summary)
	}

	res := &SpawnSubagentsResult{
		AccountID:       accountID,
		RootID:          authority.RootID,
		RootRunID:       authority.RootRunID,
		BotID:           bot.ID,
		Depth:           authority.Depth,
		Origin:          authority.Origin,
		PolicyMode:      authority.ApprovalMode,
		NarrowedTools:   batchTools,
		Results:         results,
		CombinedSummary: combined.String(),
		TotalTokens:     totalTokens,
		TotalCostMicros: totalCost,
		Untrusted:       true,
	}

	s.storeIdempotency(idemKey, idemHash, res)
	span.SetAttributes(
		attribute.Int("delegation.subagent_count", len(results)),
		attribute.Int("delegation.depth", authority.Depth),
		attribute.String("delegation.policy_mode", string(authority.ApprovalMode)),
	)
	span.SetStatus(codes.Ok, "")
	s.logOutcome(ctx, accountID, bot.ID, req.Requester.RunID, "subagents_completed")
	return res, nil
}

func (s *Service) runSubagentSafely(ctx context.Context, in AssigneeTurnInput) (out AssigneeTurnOutput, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("subagent panic: %v", r)
		}
	}()
	return s.runner.RunAssignment(ctx, in)
}
