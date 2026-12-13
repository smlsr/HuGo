// Package routines implements the Cloud API handlers, bot-side command
// appliers, and local hugod handlers for HUGO's routines operations
// (API-ROUTINES + CR-009 D-055 workflow_mode / DAG steps / step runs):
//
//   - GET    /api/v1/bots/{botId}/routines                         (listRoutines)
//   - POST   /api/v1/bots/{botId}/routines                         (createRoutine)
//   - GET    /api/v1/routines/{routineId}                          (getRoutine)
//   - PATCH  /api/v1/routines/{routineId}                          (updateRoutine)
//   - DELETE /api/v1/routines/{routineId}                          (deleteRoutine)
//   - POST   /api/v1/routines/{routineId}/run                      (runRoutineNow)
//   - GET    /api/v1/routines/{routineId}/runs                     (listRoutineRuns)
//   - GET    /api/v1/routines/{routineId}/runs/{fireId}/steps      (listRoutineRunSteps)
package routines

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	cloudsched "github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebots "github.com/hugo-ai/hugo/internal/store/bots"
	storecomputers "github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// LogEvent is the canonical structured log event name for API-ROUTINES.
	LogEvent = "api.api_routines"

	// AuthzObjectRoutine is the Casbin object identifier for routine operations.
	AuthzObjectRoutine = "routine"

	// AuthzActionRead is the Casbin action for read-only routine operations.
	AuthzActionRead = "read"

	// AuthzActionWrite is the Casbin action for mutating/firing routine operations.
	AuthzActionWrite = "write"

	// CommandTypeRoutineCreate enqueues creation of a routine on the bot device.
	CommandTypeRoutineCreate = "routine.create"

	// CommandTypeRoutineUpdate enqueues an update to a routine on the bot device.
	CommandTypeRoutineUpdate = "routine.update"

	// CommandTypeRoutineDelete enqueues deletion of a routine on the bot device.
	CommandTypeRoutineDelete = "routine.delete"

	// CommandTypeRoutineFire enqueues execution of a claimed routine fire.
	CommandTypeRoutineFire = cloudsched.CommandTypeRoutineFire

	// HeaderQueued is set on 204 responses whose sync command was queued offline.
	HeaderQueued = "X-Hugo-Queued"

	maxRoutineNameLen = 200
	maxDAGSteps       = 64
	maxTriggers       = 32
)

var ulidPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// RunRepo combines ports.RoutineRunRepo and ports.FireClaimer for routine_runs.
type RunRepo interface {
	ports.RoutineRunRepo[storeroutines.RoutineRun]
	ports.FireClaimer[storeroutines.RoutineRun]
}

// BotReader verifies tenant ownership of a botId before listing or creating routines.
type BotReader interface {
	Get(ctx context.Context, id string) (storebots.Bot, error)
}

// WorkflowRepo manages CR-009 additive workflow_mode and briefing_template columns.
type WorkflowRepo interface {
	Get(ctx context.Context, routineID string) (prodcapstore.RoutineWorkflow, error)
	UpdateWorkflow(ctx context.Context, routineID string, mode portprodcap.WorkflowMode, briefingTemplate *string) error
}

// DeviceLease describes the target device holding (or last holding) a bot lease.
type DeviceLease struct {
	DeviceID string
	Fence    int64
	Online   bool
}

// LeaseResolver resolves the device associated with botID in the caller's tenant.
type LeaseResolver interface {
	ResolveLease(ctx context.Context, botID string) (DeviceLease, error)
}

// LeaseResolverFunc adapts a function to LeaseResolver.
type LeaseResolverFunc func(ctx context.Context, botID string) (DeviceLease, error)

// ResolveLease invokes f(ctx, botID).
func (f LeaseResolverFunc) ResolveLease(ctx context.Context, botID string) (DeviceLease, error) {
	if f == nil {
		return DeviceLease{}, ports.ErrNotFound
	}
	return f(ctx, botID)
}

// FireRunner executes a routine fire directly in local hugod mode or inside a
// bot-side routine.fire command applier.
type FireRunner interface {
	RunFire(ctx context.Context, cmd cloudsched.RoutineFireCommand) error
}

// FireRunnerFunc adapts a function to FireRunner.
type FireRunnerFunc func(ctx context.Context, cmd cloudsched.RoutineFireCommand) error

// RunFire invokes f(ctx, cmd).
func (f FireRunnerFunc) RunFire(ctx context.Context, cmd cloudsched.RoutineFireCommand) error {
	if f == nil {
		return nil
	}
	return f(ctx, cmd)
}

// Config configures the routines API Handler.
type Config struct {
	Routines              ports.RoutineRepo[storeroutines.Routine]
	Triggers              ports.Repo[storeroutines.RoutineTrigger]
	Runs                  RunRepo
	Items                 ports.Repo[storeroutines.RoutineItem]
	Webhooks              ports.WebhookEndpointRepo[storeroutines.WebhookEndpoint]
	Bots                  BotReader
	Workflows             WorkflowRepo
	Steps                 ports.Repo[prodcapstore.RoutineStep]
	StepRuns              ports.Repo[prodcapstore.RoutineStepRun]
	Tx                    ports.Tx
	Commands              ports.Commands
	SQLCommands           bool
	Forwarder             ports.Forwarder
	Leases                LeaseResolver
	Bus                   ports.Bus
	Enforcer              app.Enforcer
	EnforcerResolver      func() app.Enforcer
	Auditor               authzenforcer.AuditRecorder
	IdempotencyRepo       ports.Repo[httpx.IdempotencyRecord]
	IdempotencyTTL        time.Duration
	IdempotencyMaxEntries int
	FireRunner            FireRunner
	Clock                 ports.Clock
	Logger                *slog.Logger
	LocalMode             bool
}

// Handler serves all 8 OpenAPI routine operations using generated api/gen types.
type Handler struct {
	routines         ports.RoutineRepo[storeroutines.Routine]
	triggers         ports.Repo[storeroutines.RoutineTrigger]
	runs             RunRepo
	items            ports.Repo[storeroutines.RoutineItem]
	webhooks         ports.WebhookEndpointRepo[storeroutines.WebhookEndpoint]
	bots             BotReader
	workflows        WorkflowRepo
	steps            ports.Repo[prodcapstore.RoutineStep]
	stepRuns         ports.Repo[prodcapstore.RoutineStepRun]
	tx               ports.Tx
	txCoord          txCoordinator
	commands         ports.Commands
	forwarder        ports.Forwarder
	leases           LeaseResolver
	bus              ports.Bus
	enforcer         app.Enforcer
	enforcerResolver func() app.Enforcer
	auditor          authzenforcer.AuditRecorder
	idemp            *idempotencyGuard
	fireRunner       FireRunner
	clock            ports.Clock
	logger           *slog.Logger
	localMode        bool
}

// NewHandler constructs a routines API Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Routines == nil {
		return nil, fmt.Errorf("%w: routines repository is required", ports.ErrInvalidInput)
	}
	if cfg.Triggers == nil {
		return nil, fmt.Errorf("%w: routine triggers repository is required", ports.ErrInvalidInput)
	}
	if cfg.Runs == nil {
		return nil, fmt.Errorf("%w: routine runs repository is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	baseRepos := txRepos{
		routines:  cfg.Routines,
		triggers:  cfg.Triggers,
		runs:      cfg.Runs,
		items:     cfg.Items,
		webhooks:  cfg.Webhooks,
		workflows: cfg.Workflows,
		steps:     cfg.Steps,
		stepRuns:  cfg.StepRuns,
		commands:  cfg.Commands,
	}
	tc := newTxCoordinator(cfg.Tx, clk, logger, baseRepos, cfg.SQLCommands)
	return &Handler{
		routines:         cfg.Routines,
		triggers:         cfg.Triggers,
		runs:             cfg.Runs,
		items:            tc.base.items,
		webhooks:         tc.base.webhooks,
		bots:             cfg.Bots,
		workflows:        cfg.Workflows,
		steps:            cfg.Steps,
		stepRuns:         cfg.StepRuns,
		tx:               cfg.Tx,
		txCoord:          tc,
		commands:         cfg.Commands,
		forwarder:        cfg.Forwarder,
		leases:           cfg.Leases,
		bus:              cfg.Bus,
		enforcer:         cfg.Enforcer,
		enforcerResolver: cfg.EnforcerResolver,
		auditor:          cfg.Auditor,
		idemp:            newIdempotencyGuard(cfg.IdempotencyRepo, clk, cfg.IdempotencyTTL, cfg.IdempotencyMaxEntries),
		fireRunner:       cfg.FireRunner,
		clock:            clk,
		logger:           logger,
		localMode:        cfg.LocalMode,
	}, nil
}

// ListRoutines serves GET /api/v1/bots/{botId}/routines.
func (h *Handler) ListRoutines(w http.ResponseWriter, r *http.Request, botId string, _ gen.ListRoutinesParams) {
	ctx, acct, principal, ok := h.authorize(w, r, AuthzActionRead)
	if !ok {
		return
	}
	if !h.verifyBotOwned(ctx, w, r, principal, acct, botId, AuthzActionRead) {
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOutcome(ctx, acct, botId, "", "invalid_page_params")
		httpx.FromError(w, r, err)
		return
	}

	page, err := h.routines.List(ctx, pageParams.ListOpts(map[string]string{"bot_id": botId}))
	if err != nil {
		h.logOutcome(ctx, acct, botId, "", "list_error")
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.Routine, 0, len(page.Items))
	for _, row := range page.Items {
		dto, hydrateErr := h.hydrateRoutine(ctx, row)
		if hydrateErr != nil {
			h.logOutcome(ctx, acct, botId, "", "hydrate_error")
			httpx.FromError(w, r, hydrateErr)
			return
		}
		items = append(items, dto)
	}

	var body gen.ListRoutines200JSONResponse
	body.Body.Items = items
	if page.NextCursor != "" {
		nc := page.NextCursor
		body.Body.NextCursor = &nc
	}
	httpx.WriteNextLink(w, r, page.NextCursor)
	h.logOutcome(ctx, acct, botId, "", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, body.Body)
}

// CreateRoutine serves POST /api/v1/bots/{botId}/routines.
func (h *Handler) CreateRoutine(w http.ResponseWriter, r *http.Request, botId string, params gen.CreateRoutineParams) {
	ctx, acct, principal, ok := h.authorize(w, r, AuthzActionWrite)
	if !ok {
		return
	}

	rawBytes, err := readRawBody(r)
	if err != nil {
		h.logOutcome(ctx, acct, botId, "", "invalid_body")
		writeDecodeError(w, r, err)
		return
	}

	key := extractIdempotencyKey(r, params.IdempotencyKey)
	h.idemp.run(ctx, w, r, acct, idempSubject(principal, h.localMode), key, rawBytes, func(w http.ResponseWriter) {
		if !h.verifyBotOwned(ctx, w, r, principal, acct, botId, AuthzActionWrite) {
			return
		}

		rawBody, decErr := decodeJSONBytes(rawBytes)
		if decErr != nil {
			h.logOutcome(ctx, acct, botId, "", "invalid_body")
			writeDecodeError(w, r, decErr)
			return
		}

		spec, fieldErr := parseCreateRequest(rawBody)
		if fieldErr != nil {
			h.logOutcome(ctx, acct, botId, "", "validation_failed")
			writeValidationError(w, r, fieldErr)
			return
		}

		count, countErr := h.countBotRoutines(ctx, botId)
		if countErr != nil {
			h.logOutcome(ctx, acct, botId, "", "count_error")
			httpx.FromError(w, r, countErr)
			return
		}
		if count >= fire.MaxRoutinesPerBot {
			h.logOutcome(ctx, acct, botId, "", "bot_routine_limit")
			writeValidationError(w, r, &httpx.FieldError{
				Field:   "/bot_id",
				Message: fmt.Sprintf("bot already has the maximum of %d routines", fire.MaxRoutinesPerBot),
			})
			return
		}

		routineID := storeroutines.NewULID()
		now := h.clock.Now().UTC()

		routineRow := storeroutines.Routine{
			ID:            routineID,
			AccountID:     acct,
			BotID:         botId,
			Name:          spec.name,
			Instruction:   spec.instruction,
			Model:         spec.model,
			Enabled:       spec.enabled,
			RememberItems: spec.rememberItems,
			Retry:         spec.retry,
			Version:       1,
		}

		triggerRows := make([]storeroutines.RoutineTrigger, 0, len(spec.triggers))
		for _, t := range spec.triggers {
			triggerRows = append(triggerRows, storeroutines.RoutineTrigger{
				ID:        storeroutines.NewULID(),
				AccountID: acct,
				RoutineID: routineID,
				Kind:      string(t.kind),
				Spec:      t.spec,
			})
		}

		stepRows := make([]prodcapstore.RoutineStep, 0, len(spec.steps))
		for _, s := range spec.steps {
			stepRows = append(stepRows, prodcapstore.RoutineStep{
				ID:           storeroutines.NewULID(),
				AccountID:    acct,
				RoutineID:    routineID,
				StepKey:      s.stepKey,
				Title:        s.title,
				StepOrder:    s.stepOrder,
				DependsOn:    s.dependsOnJSON,
				ConditionCEL: s.conditionCEL,
				ToolOrPrompt: s.toolOrPromptJSON,
				TimeoutSec:   s.timeoutSec,
				RetryPolicy:  s.retryPolicyJSON,
				OnFailure:    string(s.onFailure),
				CreatedAt:    now,
			})
		}

		var lease DeviceLease
		var hasLease bool
		var encodedCmd json.RawMessage
		if !h.localMode && h.commands != nil {
			var leaseErr error
			lease, hasLease, leaseErr = h.resolveLease(ctx, botId)
			if leaseErr != nil {
				h.logOutcome(ctx, acct, botId, "", "lease_error")
				httpx.FromError(w, r, leaseErr)
				return
			}
			if hasLease && lease.DeviceID != "" {
				syncPayload := RoutineSyncPayload{
					Routine:          routineRow,
					WorkflowMode:     spec.workflowMode,
					BriefingTemplate: spec.briefingTemplate,
					Triggers:         triggerRows,
					Steps:            stepRows,
				}
				var marshalErr error
				encodedCmd, marshalErr = json.Marshal(syncPayload)
				if marshalErr != nil {
					h.logOutcome(ctx, acct, botId, "", "marshal_error")
					httpx.FromError(w, r, marshalErr)
					return
				}
			}
		}

		queued := false
		var cmdSeq int64
		txErr := h.txCoord.run(ctx, func(txCtx context.Context, tr txRepos) error {
			if err := tr.routines.Put(txCtx, routineRow); err != nil {
				return err
			}
			for _, trig := range triggerRows {
				if err := tr.triggers.Put(txCtx, trig); err != nil {
					return err
				}
			}
			if tr.workflows != nil {
				if err := tr.workflows.UpdateWorkflow(txCtx, routineID, spec.workflowMode, spec.briefingTemplate); err != nil {
					return err
				}
			}
			if tr.steps != nil {
				for _, st := range stepRows {
					if err := tr.steps.Put(txCtx, st); err != nil {
						return err
					}
				}
			}
			if !h.localMode && tr.commands != nil && hasLease && lease.DeviceID != "" {
				cmd, enqErr := tr.commands.Enqueue(txCtx, lease.DeviceID, CommandTypeRoutineCreate, encodedCmd)
				if enqErr != nil {
					return enqErr
				}
				cmdSeq = cmd.CSeq
				queued = !lease.Online && cmdSeq > 0
			}
			return nil
		})
		if txErr != nil {
			h.logOutcome(ctx, acct, botId, "", "create_error")
			httpx.FromError(w, r, txErr)
			return
		}

		h.publishRoutineChanged(ctx, acct, botId, routineID, "created")

		dto := buildRoutineDTO(routineRow, spec.workflowMode, spec.briefingTemplate, triggerRows, stepRows)
		dto.Queued = boolPtr(queued)
		if cmdSeq > 0 {
			seq := cmdSeq
			dto.CommandSeq = &seq
		}

		status := http.StatusOK
		if queued && cmdSeq > 0 {
			status = http.StatusAccepted
		}
		h.logOutcome(ctx, acct, botId, "", outcomeForStatus(status, queued))
		_ = httpx.WriteJSON(w, status, dto)
	})
}

// GetRoutine serves GET /api/v1/routines/{routineId}.
func (h *Handler) GetRoutine(w http.ResponseWriter, r *http.Request, routineId string) {
	ctx, acct, principal, ok := h.authorize(w, r, AuthzActionRead)
	if !ok {
		return
	}

	row, found := h.loadRoutineOwned(ctx, w, r, principal, acct, routineId, AuthzActionRead)
	if !found {
		return
	}

	dto, err := h.hydrateRoutine(ctx, row)
	if err != nil {
		h.logOutcome(ctx, acct, row.BotID, "", "hydrate_error")
		httpx.FromError(w, r, err)
		return
	}

	h.logOutcome(ctx, acct, row.BotID, "", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, dto)
}

// UpdateRoutine serves PATCH /api/v1/routines/{routineId}.
func (h *Handler) UpdateRoutine(w http.ResponseWriter, r *http.Request, routineId string, params gen.UpdateRoutineParams) {
	ctx, acct, principal, ok := h.authorize(w, r, AuthzActionWrite)
	if !ok {
		return
	}

	rawBytes, err := readRawBody(r)
	if err != nil {
		h.logOutcome(ctx, acct, "", "", "invalid_body")
		writeDecodeError(w, r, err)
		return
	}

	key := extractIdempotencyKey(r, params.IdempotencyKey)
	h.idemp.run(ctx, w, r, acct, idempSubject(principal, h.localMode), key, rawBytes, func(w http.ResponseWriter) {
		existing, found := h.loadRoutineOwned(ctx, w, r, principal, acct, routineId, AuthzActionWrite)
		if !found {
			return
		}

		rawBody, decErr := decodeJSONBytes(rawBytes)
		if decErr != nil {
			h.logOutcome(ctx, acct, existing.BotID, "", "invalid_body")
			writeDecodeError(w, r, decErr)
			return
		}

		patch, fieldErr := parseUpdateRequest(rawBody)
		if fieldErr != nil {
			h.logOutcome(ctx, acct, existing.BotID, "", "validation_failed")
			writeValidationError(w, r, fieldErr)
			return
		}

		curMode, curBriefing, wfErr := h.loadWorkflowMeta(ctx, existing.ID)
		if wfErr != nil {
			h.logOutcome(ctx, acct, existing.BotID, "", "workflow_load_error")
			httpx.FromError(w, r, wfErr)
			return
		}
		curTriggers, trigErr := h.listRoutineTriggers(ctx, existing.ID)
		if trigErr != nil {
			h.logOutcome(ctx, acct, existing.BotID, "", "triggers_load_error")
			httpx.FromError(w, r, trigErr)
			return
		}
		curSteps, stepErr := h.listRoutineSteps(ctx, existing.ID)
		if stepErr != nil {
			h.logOutcome(ctx, acct, existing.BotID, "", "steps_load_error")
			httpx.FromError(w, r, stepErr)
			return
		}

		updated := existing
		if patch.hasName {
			updated.Name = patch.name
		}
		if patch.hasInstruction {
			updated.Instruction = patch.instruction
		}
		if patch.hasModel {
			updated.Model = patch.model
		}
		if patch.hasEnabled {
			updated.Enabled = patch.enabled
		}
		if patch.hasRememberItems {
			updated.RememberItems = patch.rememberItems
		}
		if patch.hasRetry {
			updated.Retry = patch.retry
		}

		nextMode := curMode
		if patch.hasWorkflowMode {
			nextMode = patch.workflowMode
		}
		nextBriefing := curBriefing
		if patch.hasBriefingTemplate {
			nextBriefing = patch.briefingTemplate
		}

		if nextMode == portprodcap.WorkflowModeSingle {
			if strings.TrimSpace(updated.Instruction) == "" {
				h.logOutcome(ctx, acct, existing.BotID, "", "validation_failed")
				writeValidationError(w, r, &httpx.FieldError{
					Field:   "/instruction",
					Message: "instruction is required when workflow_mode is 'single'",
				})
				return
			}
			if patch.hasSteps && len(patch.steps) > 0 {
				h.logOutcome(ctx, acct, existing.BotID, "", "validation_failed")
				writeValidationError(w, r, &httpx.FieldError{
					Field:   "/steps",
					Message: "steps are only allowed when workflow_mode is 'dag'",
				})
				return
			}
		}

		if nextMode == portprodcap.WorkflowModeDAG {
			hasResultingSteps := (patch.hasSteps && len(patch.steps) > 0) || (!patch.hasSteps && len(curSteps) > 0)
			if !hasResultingSteps {
				h.logOutcome(ctx, acct, existing.BotID, "", "validation_failed")
				writeValidationError(w, r, &httpx.FieldError{
					Field:   "/steps",
					Message: "at least one step is required when workflow_mode is 'dag'",
				})
				return
			}
		}

		if patch.hasBaseVersion && patch.baseVersion != existing.Version {
			h.logOutcome(ctx, acct, existing.BotID, "", "version_conflict")
			httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, ports.ErrConflict)
			return
		}

		updated.Version = existing.Version + 1
		now := h.clock.Now().UTC()

		nextTriggers := curTriggers
		if patch.hasTriggers {
			ownedTriggerIDs := make(map[string]struct{}, len(curTriggers))
			for _, old := range curTriggers {
				ownedTriggerIDs[old.ID] = struct{}{}
			}
			nextTriggers = make([]storeroutines.RoutineTrigger, 0, len(patch.triggers))
			for _, t := range patch.triggers {
				tid := ""
				if t.id != "" {
					if _, owned := ownedTriggerIDs[t.id]; owned {
						tid = t.id
						delete(ownedTriggerIDs, t.id)
					}
				}
				if tid == "" {
					tid = storeroutines.NewULID()
				}
				nextTriggers = append(nextTriggers, storeroutines.RoutineTrigger{
					ID:        tid,
					AccountID: acct,
					RoutineID: existing.ID,
					Kind:      string(t.kind),
					Spec:      t.spec,
				})
			}
		}

		replaceSteps := patch.hasSteps || nextMode == portprodcap.WorkflowModeSingle
		nextSteps := curSteps
		if nextMode == portprodcap.WorkflowModeSingle {
			nextSteps = nil
		} else if patch.hasSteps {
			ownedSteps := make(map[string]prodcapstore.RoutineStep, len(curSteps))
			ownedByKey := make(map[string]prodcapstore.RoutineStep, len(curSteps))
			for _, old := range curSteps {
				ownedSteps[old.ID] = old
				ownedByKey[old.StepKey] = old
			}
			claimedIDs := make([]string, len(patch.steps))
			// Pass 1: claim explicit step IDs belonging to this routine.
			for i, s := range patch.steps {
				if s.id != "" {
					if _, owned := ownedSteps[s.id]; owned {
						claimedIDs[i] = s.id
						delete(ownedSteps, s.id)
					}
				}
			}
			// Pass 2: match omitted IDs by existing step_key to preserve routine_step_runs FK.
			for i, s := range patch.steps {
				if claimedIDs[i] != "" {
					continue
				}
				if s.id == "" {
					if prev, ok := ownedByKey[s.stepKey]; ok {
						if _, stillFree := ownedSteps[prev.ID]; stillFree {
							claimedIDs[i] = prev.ID
							delete(ownedSteps, prev.ID)
						}
					}
				}
				if claimedIDs[i] == "" {
					claimedIDs[i] = storeroutines.NewULID()
				}
			}

			origCreated := make(map[string]time.Time, len(curSteps))
			for _, old := range curSteps {
				origCreated[old.ID] = old.CreatedAt
			}
			nextSteps = make([]prodcapstore.RoutineStep, 0, len(patch.steps))
			for i, s := range patch.steps {
				sid := claimedIDs[i]
				createdAt := now
				if prevAt, ok := origCreated[sid]; ok && !prevAt.IsZero() {
					createdAt = prevAt
				}
				nextSteps = append(nextSteps, prodcapstore.RoutineStep{
					ID:           sid,
					AccountID:    acct,
					RoutineID:    existing.ID,
					StepKey:      s.stepKey,
					Title:        s.title,
					StepOrder:    s.stepOrder,
					DependsOn:    s.dependsOnJSON,
					ConditionCEL: s.conditionCEL,
					ToolOrPrompt: s.toolOrPromptJSON,
					TimeoutSec:   s.timeoutSec,
					RetryPolicy:  s.retryPolicyJSON,
					OnFailure:    string(s.onFailure),
					CreatedAt:    createdAt,
				})
			}
		}

		var lease DeviceLease
		var hasLease bool
		var encodedCmd json.RawMessage
		if !h.localMode && h.commands != nil {
			var leaseErr error
			lease, hasLease, leaseErr = h.resolveLease(ctx, existing.BotID)
			if leaseErr != nil {
				h.logOutcome(ctx, acct, existing.BotID, "", "lease_error")
				httpx.FromError(w, r, leaseErr)
				return
			}
			if hasLease && lease.DeviceID != "" {
				syncPayload := RoutineSyncPayload{
					Routine:          updated,
					WorkflowMode:     nextMode,
					BriefingTemplate: nextBriefing,
					Triggers:         nextTriggers,
					Steps:            nextSteps,
					BaseVersion:      existing.Version,
				}
				var marshalErr error
				encodedCmd, marshalErr = json.Marshal(syncPayload)
				if marshalErr != nil {
					h.logOutcome(ctx, acct, existing.BotID, "", "marshal_error")
					httpx.FromError(w, r, marshalErr)
					return
				}
			}
		}

		queued := false
		var cmdSeq int64
		txErr := h.txCoord.run(ctx, func(txCtx context.Context, tr txRepos) error {
			if patch.hasBaseVersion {
				if vr, ok := tr.routines.(ports.VersionedRepo[storeroutines.Routine]); ok {
					if err := vr.PutIfVersion(txCtx, updated, patch.baseVersion); err != nil {
						return err
					}
				} else if err := tr.routines.Put(txCtx, updated); err != nil {
					return err
				}
			} else {
				if err := tr.routines.Put(txCtx, updated); err != nil {
					return err
				}
			}

			if patch.hasTriggers {
				if err := syncRoutineTriggersTx(txCtx, tr, acct, existing.ID, curTriggers, nextTriggers); err != nil {
					return err
				}
			}
			if tr.workflows != nil {
				if err := tr.workflows.UpdateWorkflow(txCtx, existing.ID, nextMode, nextBriefing); err != nil {
					return err
				}
			}
			if replaceSteps {
				if err := syncRoutineStepsTx(txCtx, tr, acct, existing.ID, curSteps, nextSteps); err != nil {
					return err
				}
			}
			if !h.localMode && tr.commands != nil && hasLease && lease.DeviceID != "" {
				cmd, enqErr := tr.commands.Enqueue(txCtx, lease.DeviceID, CommandTypeRoutineUpdate, encodedCmd)
				if enqErr != nil {
					return enqErr
				}
				cmdSeq = cmd.CSeq
				queued = !lease.Online && cmdSeq > 0
			}
			return nil
		})
		if txErr != nil {
			h.logOutcome(ctx, acct, existing.BotID, "", "update_error")
			httpx.FromError(w, r, txErr)
			return
		}

		h.publishRoutineChanged(ctx, acct, existing.BotID, existing.ID, "updated")

		dto := buildRoutineDTO(updated, nextMode, nextBriefing, nextTriggers, nextSteps)
		dto.Queued = boolPtr(queued)
		if cmdSeq > 0 {
			seq := cmdSeq
			dto.CommandSeq = &seq
		}

		status := http.StatusOK
		if queued && cmdSeq > 0 {
			status = http.StatusAccepted
		}
		h.logOutcome(ctx, acct, existing.BotID, "", outcomeForStatus(status, queued))
		_ = httpx.WriteJSON(w, status, dto)
	})
}

// DeleteRoutine serves DELETE /api/v1/routines/{routineId}.
func (h *Handler) DeleteRoutine(w http.ResponseWriter, r *http.Request, routineId string, params gen.DeleteRoutineParams) {
	ctx, acct, principal, ok := h.authorize(w, r, AuthzActionWrite)
	if !ok {
		return
	}

	key := extractIdempotencyKey(r, params.IdempotencyKey)
	h.idemp.run(ctx, w, r, acct, idempSubject(principal, h.localMode), key, nil, func(w http.ResponseWriter) {
		existing, found := h.loadRoutineOwned(ctx, w, r, principal, acct, routineId, AuthzActionWrite)
		if !found {
			return
		}

		var lease DeviceLease
		var hasLease bool
		var encodedCmd json.RawMessage
		if !h.localMode && h.commands != nil {
			var leaseErr error
			lease, hasLease, leaseErr = h.resolveLease(ctx, existing.BotID)
			if leaseErr != nil {
				h.logOutcome(ctx, acct, existing.BotID, "", "lease_error")
				httpx.FromError(w, r, leaseErr)
				return
			}
			if hasLease && lease.DeviceID != "" {
				delPayload := RoutineDeletePayload{
					RoutineID: existing.ID,
					BotID:     existing.BotID,
				}
				var marshalErr error
				encodedCmd, marshalErr = json.Marshal(delPayload)
				if marshalErr != nil {
					h.logOutcome(ctx, acct, existing.BotID, "", "marshal_error")
					httpx.FromError(w, r, marshalErr)
					return
				}
			}
		}

		queued := false
		var cmdSeq int64
		txErr := h.txCoord.run(ctx, func(txCtx context.Context, tr txRepos) error {
			if err := deleteRoutineGraphTx(txCtx, tr, existing.ID); err != nil {
				return err
			}
			if !h.localMode && tr.commands != nil && hasLease && lease.DeviceID != "" {
				cmd, enqErr := tr.commands.Enqueue(txCtx, lease.DeviceID, CommandTypeRoutineDelete, encodedCmd)
				if enqErr != nil {
					return enqErr
				}
				cmdSeq = cmd.CSeq
				queued = !lease.Online && cmdSeq > 0
			}
			return nil
		})
		if txErr != nil {
			h.logOutcome(ctx, acct, existing.BotID, "", "delete_error")
			httpx.FromError(w, r, txErr)
			return
		}

		h.publishRoutineChanged(ctx, acct, existing.BotID, existing.ID, "deleted")

		if queued && cmdSeq > 0 {
			w.Header().Set(HeaderQueued, "true")
		}
		h.logOutcome(ctx, acct, existing.BotID, "", outcomeForStatus(http.StatusNoContent, queued))
		w.WriteHeader(http.StatusNoContent)
	})
}

// RunRoutineNow serves POST /api/v1/routines/{routineId}/run.
func (h *Handler) RunRoutineNow(w http.ResponseWriter, r *http.Request, routineId string, params gen.RunRoutineNowParams) {
	ctx, acct, principal, ok := h.authorize(w, r, AuthzActionWrite)
	if !ok {
		return
	}

	rawBytes, err := readRawBody(r)
	if err != nil {
		h.logOutcome(ctx, acct, "", "", "invalid_body")
		writeDecodeError(w, r, err)
		return
	}

	key := extractIdempotencyKey(r, params.IdempotencyKey)
	h.idemp.run(ctx, w, r, acct, idempSubject(principal, h.localMode), key, rawBytes, func(w http.ResponseWriter) {
		routineRow, found := h.loadRoutineOwned(ctx, w, r, principal, acct, routineId, AuthzActionWrite)
		if !found {
			return
		}

		rawBody, decErr := decodeOptionalJSONBytes(rawBytes)
		if decErr != nil {
			h.logOutcome(ctx, acct, routineRow.BotID, "", "invalid_body")
			writeDecodeError(w, r, decErr)
			return
		}

		runReq, fieldErr := parseRunNowRequest(rawBody)
		if fieldErr != nil {
			h.logOutcome(ctx, acct, routineRow.BotID, "", "validation_failed")
			writeValidationError(w, r, fieldErr)
			return
		}

		wfMode, wfBriefing, wfErr := h.loadWorkflowMeta(ctx, routineRow.ID)
		if wfErr != nil {
			h.logOutcome(ctx, acct, routineRow.BotID, "", "workflow_load_error")
			httpx.FromError(w, r, wfErr)
			return
		}

		triggerID, trigErr := h.resolveManualTriggerID(ctx, routineRow.ID, runReq.triggerID)
		if trigErr != nil {
			h.logOutcome(ctx, acct, routineRow.BotID, "", "trigger_error")
			if fe, ok := trigErr.(*httpx.FieldError); ok {
				writeValidationError(w, r, fe)
				return
			}
			httpx.FromError(w, r, trigErr)
			return
		}

		lease, hasLease, leaseErr := h.resolveLease(ctx, routineRow.BotID)
		if leaseErr != nil {
			h.logOutcome(ctx, acct, routineRow.BotID, "", "lease_error")
			httpx.FromError(w, r, leaseErr)
			return
		}

		// If a live Forwarder is configured and a reachable device is online, try
		// forwarding directly first. ErrBotOffline falls back to command queueing
		// or 503 bot_offline below.
		if !h.localMode && h.forwarder != nil && hasLease && lease.Online && lease.DeviceID != "" {
			fwdReq := r.Clone(ctx)
			fwdReq.Body = io.NopCloser(bytes.NewReader(runReq.rawBytes))
			fwdReq.ContentLength = int64(len(runReq.rawBytes))
			fwdErr := h.forwarder.Forward(w, fwdReq, lease.DeviceID)
			if fwdErr == nil {
				h.logOutcome(ctx, acct, routineRow.BotID, "", "forwarded")
				return
			}
			if !errors.Is(fwdErr, ports.ErrBotOffline) {
				h.logOutcome(ctx, acct, routineRow.BotID, "", "forward_error")
				httpx.FromError(w, r, fwdErr)
				return
			}
			// Bot went offline mid-forward.
			lease.Online = false
		}

		// Cloud routing guard: never report 202 / queued:true when zero commands can
		// be enqueued; return 503 bot_offline when no unrevoked routeable device exists,
		// when no command queue is configured for an offline bot, or when the caller
		// explicitly required an online bot.
		noCommandQueueOffline := !h.localMode && h.commands == nil && (h.forwarder != nil || h.leases != nil) && (!hasLease || !lease.Online)
		noRouteableDevice := !h.localMode && (h.commands != nil || h.leases != nil) && (!hasLease || lease.DeviceID == "")
		if noCommandQueueOffline || noRouteableDevice || (!h.localMode && runReq.requireOnline && (!hasLease || !lease.Online)) {
			h.logOutcome(ctx, acct, routineRow.BotID, "", "bot_offline")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return
		}

		now := h.clock.Now().UTC()
		scheduledAt := now
		if !runReq.scheduledAt.IsZero() {
			scheduledAt = runReq.scheduledAt.UTC()
		}
		eventID := runReq.eventID
		if eventID == "" {
			eventID = "manual:" + storeroutines.NewULID()
		}
		fireID := fire.FireID(routineRow.ID, triggerID, scheduledAt, eventID)

		initialStatus := string(fire.StatusPending)
		if h.localMode || (h.commands == nil && h.forwarder == nil && !hasLease) {
			initialStatus = string(fire.StatusDispatched)
		}
		var devPtr *string
		if hasLease && lease.DeviceID != "" {
			d := lease.DeviceID
			devPtr = &d
		}

		runRow := storeroutines.RoutineRun{
			FireID:      fireID,
			AccountID:   acct,
			RoutineID:   routineRow.ID,
			TriggerID:   triggerID,
			ScheduledAt: scheduledAt,
			Status:      initialStatus,
			DeviceID:    devPtr,
			CreatedAt:   now,
		}

		fireCmd := cloudsched.RoutineFireCommand{
			FireID:      fireID,
			RoutineID:   routineRow.ID,
			TriggerID:   triggerID,
			BotID:       routineRow.BotID,
			TriggerKind: fire.TriggerManual,
			ScheduledAt: scheduledAt,
			EventID:     eventID,
			Fence:       lease.Fence,
			Payload:     runReq.payload,
		}

		queued := false
		var cmdSeq int64
		duplicate := false

		switch {
		case h.localMode:
			won, claimErr := h.runs.ClaimFire(ctx, runRow)
			if claimErr != nil {
				h.logOutcome(ctx, acct, routineRow.BotID, "", "claim_error")
				httpx.FromError(w, r, claimErr)
				return
			}
			if !won {
				if existingRun, getErr := h.runs.Get(ctx, fireID); getErr == nil {
					runRow = existingRun
				}
				duplicate = true
				break
			}
			if h.fireRunner != nil {
				if runErr := h.fireRunner.RunFire(ctx, fireCmd); runErr != nil {
					if cur, getErr := h.runs.Get(ctx, fireID); getErr == nil {
						runRow = cur
					}
					runRow.Status = string(fire.StatusFailed)
					_ = h.runs.Put(ctx, runRow)
					h.logOutcome(ctx, acct, routineRow.BotID, ptrVal(runRow.RunID), "local_run_error")
					httpx.FromError(w, r, runErr)
					return
				}
				// Re-read the persisted row after RunFire so we preserve its RunID
				// and any terminal/post-execution status written by the runner.
				persisted, getErr := h.runs.Get(ctx, fireID)
				if getErr == nil {
					runRow = persisted
				}
				if runRow.Status == "" || runRow.Status == string(fire.StatusPending) {
					runRow.Status = string(fire.StatusDispatched)
					if putErr := h.runs.Put(ctx, runRow); putErr != nil {
						h.logOutcome(ctx, acct, routineRow.BotID, ptrVal(runRow.RunID), "run_update_error")
						httpx.FromError(w, r, putErr)
						return
					}
				}
			} else {
				runRow.Status = string(fire.StatusDispatched)
				if putErr := h.runs.Put(ctx, runRow); putErr != nil {
					h.logOutcome(ctx, acct, routineRow.BotID, "", "run_update_error")
					httpx.FromError(w, r, putErr)
					return
				}
			}

		case h.commands != nil && hasLease && lease.DeviceID != "":
			encoded, marshalErr := json.Marshal(fireCmd)
			if marshalErr != nil {
				h.logOutcome(ctx, acct, routineRow.BotID, "", "marshal_error")
				httpx.FromError(w, r, marshalErr)
				return
			}
			txErr := h.txCoord.run(ctx, func(txCtx context.Context, tr txRepos) error {
				won, claimErr := tr.runs.ClaimFire(txCtx, runRow)
				if claimErr != nil {
					return claimErr
				}
				if !won {
					if existingRun, getErr := tr.runs.Get(txCtx, fireID); getErr == nil {
						runRow = existingRun
					}
					duplicate = true
					return nil
				}
				cmd, enqErr := tr.commands.Enqueue(txCtx, lease.DeviceID, CommandTypeRoutineFire, encoded)
				if enqErr != nil {
					return enqErr
				}
				cmdSeq = cmd.CSeq
				if !lease.Online {
					queued = cmdSeq > 0
					runRow.Status = string(fire.StatusPending)
				} else {
					queued = false
					runRow.Status = string(fire.StatusDispatched)
					if putErr := tr.runs.Put(txCtx, runRow); putErr != nil {
						return putErr
					}
				}
				return nil
			})
			if txErr != nil {
				h.logOutcome(ctx, acct, routineRow.BotID, "", "enqueue_error")
				httpx.FromError(w, r, txErr)
				return
			}

		default:
			won, claimErr := h.runs.ClaimFire(ctx, runRow)
			if claimErr != nil {
				h.logOutcome(ctx, acct, routineRow.BotID, "", "claim_error")
				httpx.FromError(w, r, claimErr)
				return
			}
			if !won {
				if existingRun, getErr := h.runs.Get(ctx, fireID); getErr == nil {
					runRow = existingRun
				}
				duplicate = true
			}
		}

		if duplicate {
			briefingURL := h.resolveBriefingURL(ctx, routineRow.ID, fireID)
			dto := buildRoutineRunDTO(routineRow, wfMode, wfBriefing, runRow, briefingURL)
			dto.Queued = boolPtr(runRow.Status == string(fire.StatusPending))
			h.logOutcome(ctx, acct, routineRow.BotID, ptrVal(runRow.RunID), "duplicate")
			_ = httpx.WriteJSON(w, http.StatusOK, dto)
			return
		}

		if !queued {
			h.publishRoutineFired(ctx, acct, routineRow.BotID, ptrVal(runRow.DeviceID), lease.Fence, runRow)
		}

		briefingURL := h.resolveBriefingURL(ctx, routineRow.ID, fireID)
		dto := buildRoutineRunDTO(routineRow, wfMode, wfBriefing, runRow, briefingURL)
		dto.Queued = boolPtr(queued)
		if cmdSeq > 0 {
			seq := cmdSeq
			dto.CommandSeq = &seq
		}

		status := http.StatusOK
		if queued && cmdSeq > 0 {
			status = http.StatusAccepted
		}
		h.logOutcome(ctx, acct, routineRow.BotID, ptrVal(runRow.RunID), outcomeForStatus(status, queued))
		_ = httpx.WriteJSON(w, status, dto)
	})
}

// ListRoutineRuns serves GET /api/v1/routines/{routineId}/runs.
func (h *Handler) ListRoutineRuns(w http.ResponseWriter, r *http.Request, routineId string, _ gen.ListRoutineRunsParams) {
	ctx, acct, principal, ok := h.authorize(w, r, AuthzActionRead)
	if !ok {
		return
	}

	routineRow, found := h.loadRoutineOwned(ctx, w, r, principal, acct, routineId, AuthzActionRead)
	if !found {
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOutcome(ctx, acct, routineRow.BotID, "", "invalid_page_params")
		httpx.FromError(w, r, err)
		return
	}

	wfMode, wfBriefing, err := h.loadWorkflowMeta(ctx, routineRow.ID)
	if err != nil {
		h.logOutcome(ctx, acct, routineRow.BotID, "", "workflow_load_error")
		httpx.FromError(w, r, err)
		return
	}

	page, err := h.runs.List(ctx, pageParams.ListOpts(map[string]string{"routine_id": routineRow.ID}))
	if err != nil {
		h.logOutcome(ctx, acct, routineRow.BotID, "", "list_runs_error")
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.Routine, 0, len(page.Items))
	for _, run := range page.Items {
		briefingURL := ""
		if wfMode == portprodcap.WorkflowModeDAG {
			briefingURL = h.resolveBriefingURL(ctx, routineRow.ID, run.FireID)
		}
		items = append(items, buildRoutineRunDTO(routineRow, wfMode, wfBriefing, run, briefingURL))
	}

	var body gen.ListRoutineRuns200JSONResponse
	body.Body.Items = items
	if page.NextCursor != "" {
		nc := page.NextCursor
		body.Body.NextCursor = &nc
	}
	httpx.WriteNextLink(w, r, page.NextCursor)
	h.logOutcome(ctx, acct, routineRow.BotID, "", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, body.Body)
}

// ListRoutineRunSteps serves GET /api/v1/routines/{routineId}/runs/{fireId}/steps (CR-009).
func (h *Handler) ListRoutineRunSteps(w http.ResponseWriter, r *http.Request, routineId string, fireId string, _ gen.ListRoutineRunStepsParams) {
	ctx, acct, principal, ok := h.authorize(w, r, AuthzActionRead)
	if !ok {
		return
	}

	routineRow, found := h.loadRoutineOwned(ctx, w, r, principal, acct, routineId, AuthzActionRead)
	if !found {
		return
	}

	runRow, err := h.runs.Get(ctx, fireId)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.rejectNotFound(w, r, principal, acct, routineRow.BotID, AuthzActionRead)
			return
		}
		h.logOutcome(ctx, acct, routineRow.BotID, "", "get_run_error")
		httpx.FromError(w, r, err)
		return
	}
	if runRow.RoutineID != routineRow.ID {
		h.rejectNotFound(w, r, principal, acct, routineRow.BotID, AuthzActionRead)
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOutcome(ctx, acct, routineRow.BotID, ptrVal(runRow.RunID), "invalid_page_params")
		httpx.FromError(w, r, err)
		return
	}

	wfMode, wfBriefing, err := h.loadWorkflowMeta(ctx, routineRow.ID)
	if err != nil {
		h.logOutcome(ctx, acct, routineRow.BotID, ptrVal(runRow.RunID), "workflow_load_error")
		httpx.FromError(w, r, err)
		return
	}

	stepMeta := make(map[string]prodcapstore.RoutineStep)
	if allSteps, stepErr := h.listRoutineSteps(ctx, routineRow.ID); stepErr == nil {
		for _, s := range allSteps {
			stepMeta[s.ID] = s
		}
	}

	items := make([]gen.RoutineStepRun, 0)
	var nextCursor string
	if h.stepRuns != nil {
		page, listErr := h.stepRuns.List(ctx, pageParams.ListOpts(map[string]string{
			"fire_id":    fireId,
			"routine_id": routineRow.ID,
		}))
		if listErr != nil {
			h.logOutcome(ctx, acct, routineRow.BotID, ptrVal(runRow.RunID), "list_step_runs_error")
			httpx.FromError(w, r, listErr)
			return
		}
		nextCursor = page.NextCursor
		for _, sr := range page.Items {
			items = append(items, buildStepRunDTO(sr, stepMeta))
		}
	}

	briefingURL := h.resolveBriefingURLFromSteps(ctx, routineRow.ID, fireId, stepMeta)
	runStatus := runRow.Status
	resp := gen.RoutineRunStepsPage{
		FireId:       fireId,
		RoutineId:    routineRow.ID,
		WorkflowMode: gen.RoutineRunStepsPageWorkflowMode(wfMode),
		Status:       &runStatus,
		Items:        items,
	}
	if wfBriefing != nil && strings.TrimSpace(*wfBriefing) != "" {
		bt := *wfBriefing
		resp.BriefingTemplate = &bt
	}
	if briefingURL != "" {
		bu := briefingURL
		resp.BriefingUrl = &bu
	}
	if nextCursor != "" {
		nc := nextCursor
		resp.NextCursor = &nc
	}

	httpx.WriteNextLink(w, r, nextCursor)
	h.logOutcome(ctx, acct, routineRow.BotID, ptrVal(runRow.RunID), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// --- Authorization, tenant scoping, and logging helpers ---

func (h *Handler) resolveEnforcer() app.Enforcer {
	if h.enforcer != nil {
		return h.enforcer
	}
	if h.enforcerResolver != nil {
		return h.enforcerResolver()
	}
	return nil
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, act string) (context.Context, string, authzenforcer.Principal, bool) {
	ctx := r.Context()
	principal, hasPrincipal := authzenforcer.PrincipalFromContext(ctx)
	rawCtxAcct, _ := ports.AccountFromContext(ctx)
	ctxAcct := strings.TrimSpace(rawCtxAcct)
	principalAcct := strings.TrimSpace(principal.AccountID)

	enf := h.resolveEnforcer()
	if !h.localMode && enf == nil {
		// Fail closed in cloud mode when no Casbin enforcer is wired.
		h.logOutcome(ctx, principalAcct, "", "", "authz_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return ctx, "", authzenforcer.Principal{}, false
	}

	if enf != nil {
		if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" || principalAcct == "" {
			h.logOutcome(ctx, "", "", "", "unauthenticated")
			httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
			return ctx, "", authzenforcer.Principal{}, false
		}
		if ctxAcct != "" && ctxAcct != principalAcct {
			h.rejectNotFound(w, r, principal, principalAcct, "", act)
			return ctx, "", principal, false
		}
		allowed, err := enf.Enforce(ctx, principal.Subject, principal.Domain(), AuthzObjectRoutine, act)
		if err != nil {
			h.logOutcome(ctx, principalAcct, "", "", "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization evaluation failed"))
			return ctx, "", principal, false
		}
		if !allowed {
			h.logOutcome(ctx, principalAcct, "", "", "forbidden")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return ctx, "", principal, false
		}
		ctx = ports.WithAccount(ctx, principalAcct)
		return ctx, principalAcct, principal, true
	}

	// Local mode with no enforcer configured: still enforce cross-tenant guard
	// if both context account and principal account are present and disagree.
	if hasPrincipal && principalAcct != "" && ctxAcct != "" && ctxAcct != principalAcct {
		h.rejectNotFound(w, r, principal, principalAcct, "", act)
		return ctx, "", principal, false
	}
	if ctxAcct != "" {
		return ctx, ctxAcct, principal, true
	}
	if hasPrincipal && principalAcct != "" {
		ctx = ports.WithAccount(ctx, principalAcct)
		return ctx, principalAcct, principal, true
	}
	h.logOutcome(ctx, "", "", "", "unauthenticated")
	httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
	return ctx, "", principal, false
}

func (h *Handler) verifyBotOwned(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	acct string,
	botID string,
	act string,
) bool {
	if strings.TrimSpace(botID) == "" {
		h.rejectNotFound(w, r, principal, acct, "", act)
		return false
	}
	if h.bots == nil {
		return true
	}
	_, err := h.bots.Get(ctx, botID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.rejectNotFound(w, r, principal, acct, botID, act)
			return false
		}
		h.logOutcome(ctx, acct, botID, "", "bot_lookup_error")
		httpx.FromError(w, r, err)
		return false
	}
	return true
}

func (h *Handler) loadRoutineOwned(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	acct string,
	routineID string,
	act string,
) (storeroutines.Routine, bool) {
	if strings.TrimSpace(routineID) == "" {
		h.rejectNotFound(w, r, principal, acct, "", act)
		return storeroutines.Routine{}, false
	}
	row, err := h.routines.Get(ctx, routineID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.rejectNotFound(w, r, principal, acct, "", act)
			return storeroutines.Routine{}, false
		}
		h.logOutcome(ctx, acct, "", "", "get_error")
		httpx.FromError(w, r, err)
		return storeroutines.Routine{}, false
	}
	return row, true
}

func (h *Handler) rejectNotFound(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	acct string,
	botID string,
	act string,
) {
	h.logOutcome(r.Context(), acct, botID, "", "not_found")
	if principal.AccountID != "" && principal.Subject != "" {
		var concreteEnf *authzenforcer.Enforcer
		if enf := h.resolveEnforcer(); enf != nil {
			concreteEnf, _ = enf.(*authzenforcer.Enforcer)
		}
		authzenforcer.RejectCrossTenant(w, r, principal, AuthzObjectRoutine, act, h.auditor, concreteEnf, h.logger)
		return
	}
	httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
}

func (h *Handler) logOutcome(ctx context.Context, accountID, botID, runID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

// --- Hydration, repository, sync command, and event helpers ---

func (h *Handler) countBotRoutines(ctx context.Context, botID string) (int, error) {
	total := 0
	cursor := ""
	for {
		page, err := h.routines.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"bot_id": botID},
		})
		if err != nil {
			return 0, err
		}
		total += len(page.Items)
		if page.NextCursor == "" || total >= fire.MaxRoutinesPerBot {
			return total, nil
		}
		cursor = page.NextCursor
	}
}

func (h *Handler) loadWorkflowMeta(ctx context.Context, routineID string) (portprodcap.WorkflowMode, *string, error) {
	if h.workflows == nil {
		return portprodcap.WorkflowModeSingle, nil, nil
	}
	wf, err := h.workflows.Get(ctx, routineID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return portprodcap.WorkflowModeSingle, nil, nil
		}
		return "", nil, err
	}
	mode := portprodcap.WorkflowMode(strings.TrimSpace(wf.WorkflowMode))
	if !mode.Valid() {
		mode = portprodcap.WorkflowModeSingle
	}
	return mode, wf.BriefingTemplate, nil
}

func (h *Handler) listRoutineTriggers(ctx context.Context, routineID string) ([]storeroutines.RoutineTrigger, error) {
	type byRoutineLister interface {
		ListByRoutine(ctx context.Context, routineID string) ([]storeroutines.RoutineTrigger, error)
	}
	if fast, ok := h.triggers.(byRoutineLister); ok {
		return fast.ListByRoutine(ctx, routineID)
	}
	var out []storeroutines.RoutineTrigger
	cursor := ""
	for {
		page, err := h.triggers.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"routine_id": routineID},
		})
		if err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

func (h *Handler) listRoutineSteps(ctx context.Context, routineID string) ([]prodcapstore.RoutineStep, error) {
	if h.steps == nil {
		return nil, nil
	}
	type byRoutineLister interface {
		ListByRoutine(ctx context.Context, routineID string) ([]prodcapstore.RoutineStep, error)
	}
	if fast, ok := h.steps.(byRoutineLister); ok {
		return fast.ListByRoutine(ctx, routineID)
	}
	var out []prodcapstore.RoutineStep
	cursor := ""
	for {
		page, err := h.steps.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"routine_id": routineID},
		})
		if err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StepOrder != out[j].StepOrder {
			return out[i].StepOrder < out[j].StepOrder
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (h *Handler) hydrateRoutine(ctx context.Context, row storeroutines.Routine) (gen.Routine, error) {
	mode, briefing, err := h.loadWorkflowMeta(ctx, row.ID)
	if err != nil {
		return gen.Routine{}, err
	}
	triggers, err := h.listRoutineTriggers(ctx, row.ID)
	if err != nil {
		return gen.Routine{}, err
	}
	var steps []prodcapstore.RoutineStep
	if mode == portprodcap.WorkflowModeDAG {
		steps, err = h.listRoutineSteps(ctx, row.ID)
		if err != nil {
			return gen.Routine{}, err
		}
	}
	return buildRoutineDTO(row, mode, briefing, triggers, steps), nil
}

func (h *Handler) resolveManualTriggerID(ctx context.Context, routineID, requested string) (string, error) {
	if requested != "" {
		triggers, err := h.listRoutineTriggers(ctx, routineID)
		if err != nil {
			return "", err
		}
		for _, tr := range triggers {
			if tr.ID == requested {
				return tr.ID, nil
			}
		}
		return "", &httpx.FieldError{
			Field:   "/trigger_id",
			Message: "trigger_id does not belong to this routine",
		}
	}
	triggers, err := h.listRoutineTriggers(ctx, routineID)
	if err != nil {
		return "", err
	}
	for _, tr := range triggers {
		if tr.Kind == string(fire.TriggerManual) {
			return tr.ID, nil
		}
	}
	if len(triggers) > 0 {
		return triggers[0].ID, nil
	}
	return routineID, nil
}

func (h *Handler) resolveLease(ctx context.Context, botID string) (DeviceLease, bool, error) {
	if h.leases == nil {
		return DeviceLease{}, false, nil
	}
	lease, err := h.leases.ResolveLease(ctx, botID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) || errors.Is(err, cloudsched.ErrNoLeaseHolder) || errors.Is(err, ports.ErrBotOffline) {
			return DeviceLease{}, false, nil
		}
		return DeviceLease{}, false, err
	}
	return lease, lease.DeviceID != "", nil
}

func (h *Handler) resolveBriefingURL(ctx context.Context, routineID, fireID string) string {
	if h.stepRuns == nil {
		return ""
	}
	stepMeta := make(map[string]prodcapstore.RoutineStep)
	if allSteps, err := h.listRoutineSteps(ctx, routineID); err == nil {
		for _, s := range allSteps {
			stepMeta[s.ID] = s
		}
	}
	return h.resolveBriefingURLFromSteps(ctx, routineID, fireID, stepMeta)
}

func (h *Handler) resolveBriefingURLFromSteps(ctx context.Context, routineID, fireID string, stepMeta map[string]prodcapstore.RoutineStep) string {
	if h.stepRuns == nil {
		return ""
	}
	type byFireLister interface {
		ListByFire(ctx context.Context, fireID string) ([]prodcapstore.RoutineStepRun, error)
	}
	var allRuns []prodcapstore.RoutineStepRun
	if fast, ok := h.stepRuns.(byFireLister); ok {
		rows, err := fast.ListByFire(ctx, fireID)
		if err != nil {
			return ""
		}
		allRuns = rows
	} else {
		cursor := ""
		for {
			page, err := h.stepRuns.List(ctx, ports.ListOpts{
				Cursor: cursor,
				Limit:  ports.MaxPageLimit,
				Filter: map[string]string{"fire_id": fireID, "routine_id": routineID},
			})
			if err != nil {
				return ""
			}
			allRuns = append(allRuns, page.Items...)
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
	}

	bestOrder := -1
	bestSHA := ""
	for _, sr := range allRuns {
		if sr.RoutineID != routineID || sr.OutputBlobSHA == nil || strings.TrimSpace(*sr.OutputBlobSHA) == "" {
			continue
		}
		order := 0
		if st, ok := stepMeta[sr.StepID]; ok {
			order = st.StepOrder
			if strings.Contains(strings.ToLower(st.StepKey), "brief") || strings.Contains(strings.ToLower(st.StepKey), "compile") {
				order += 10000
			}
		}
		if order >= bestOrder {
			bestOrder = order
			bestSHA = strings.TrimSpace(*sr.OutputBlobSHA)
		}
	}
	if bestSHA == "" {
		return ""
	}
	return "/api/v1/blobs/" + bestSHA
}

func (h *Handler) publishRoutineChanged(ctx context.Context, accountID, botID, routineID, action string) {
	if h.bus == nil {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"account_id": accountID,
		"bot_id":     botID,
		"routine_id": routineID,
		"action":     action,
		"at":         h.clock.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return
	}
	_ = h.bus.Publish(ctx, cloudsched.EventTopicRoutineChanged, payload)
}

func (h *Handler) publishRoutineFired(ctx context.Context, accountID, botID, deviceID string, fence int64, run storeroutines.RoutineRun) {
	if h.bus == nil {
		return
	}
	env := gen.EventEnvelope{
		Type:      cloudsched.EventTopicRoutineFired,
		AccountID: accountID,
		DeviceID:  deviceID,
		Seq:       1,
		Fence:     fence,
		At:        h.clock.Now().UTC(),
		BotID:     botID,
	}
	ev := gen.RoutineFiredEvent{
		FireID:      run.FireID,
		RoutineID:   run.RoutineID,
		Status:      run.Status,
		ScheduledAt: run.ScheduledAt.UTC().Format(time.RFC3339),
		TriggerID:   run.TriggerID,
	}
	if encoded, err := gen.EncodeEventEnvelope(env, ev); err == nil {
		_ = h.bus.Publish(ctx, cloudsched.EventTopicRoutineFired, encoded)
	}
}

// --- DTO builders (generated api/gen types only) ---

func buildRoutineDTO(
	row storeroutines.Routine,
	mode portprodcap.WorkflowMode,
	briefing *string,
	triggers []storeroutines.RoutineTrigger,
	steps []prodcapstore.RoutineStep,
) gen.Routine {
	id := row.ID
	botID := row.BotID
	name := row.Name
	instr := row.Instruction
	enabled := row.Enabled
	remember := row.RememberItems
	retry := row.Retry
	if retry == "" {
		retry = "none"
	}
	ver := row.Version
	if !mode.Valid() {
		mode = portprodcap.WorkflowModeSingle
	}
	wfMode := gen.RoutineWorkflowMode(mode)

	dto := gen.Routine{
		Id:            &id,
		BotId:         &botID,
		Name:          &name,
		Instruction:   &instr,
		Enabled:       &enabled,
		RememberItems: &remember,
		Retry:         &retry,
		Version:       &ver,
		WorkflowMode:  &wfMode,
	}
	if len(row.Model) > 0 {
		var modelVal any
		if err := json.Unmarshal(row.Model, &modelVal); err == nil {
			dto.Model = modelVal
		}
	}
	if briefing != nil && strings.TrimSpace(*briefing) != "" {
		bt := *briefing
		dto.BriefingTemplate = &bt
	}
	if len(triggers) > 0 {
		list := make([]gen.RoutineTrigger, 0, len(triggers))
		for _, tr := range triggers {
			trID := tr.ID
			trRID := tr.RoutineID
			kind := gen.RoutineTriggerKind(tr.Kind)
			item := gen.RoutineTrigger{
				Id:        &trID,
				RoutineId: &trRID,
				Kind:      &kind,
			}
			if len(tr.Spec) > 0 {
				var specMap map[string]any
				if err := json.Unmarshal(tr.Spec, &specMap); err == nil {
					item.Spec = &specMap
				}
			}
			list = append(list, item)
		}
		dto.Triggers = &list
	}
	if len(steps) > 0 {
		list := make([]gen.RoutineStep, 0, len(steps))
		for _, st := range steps {
			stID := st.ID
			stRID := st.RoutineID
			sk := st.StepKey
			title := st.Title
			order := st.StepOrder
			timeout := st.TimeoutSec
			onFail := gen.RoutineStepOnFailure(st.OnFailure)
			createdAt := st.CreatedAt.UTC()

			deps := make([]string, 0)
			if len(st.DependsOn) > 0 {
				_ = json.Unmarshal([]byte(st.DependsOn), &deps)
			}
			var toolPrompt map[string]any
			if len(st.ToolOrPrompt) > 0 {
				_ = json.Unmarshal([]byte(st.ToolOrPrompt), &toolPrompt)
			}
			var retryPol map[string]any
			if len(st.RetryPolicy) > 0 {
				_ = json.Unmarshal([]byte(st.RetryPolicy), &retryPol)
			}
			item := gen.RoutineStep{
				Id:         &stID,
				RoutineId:  &stRID,
				StepKey:    &sk,
				Title:      &title,
				StepOrder:  &order,
				DependsOn:  &deps,
				TimeoutSec: &timeout,
				OnFailure:  &onFail,
				CreatedAt:  &createdAt,
			}
			if retryPol != nil {
				item.RetryPolicy = &retryPol
			}
			if toolPrompt != nil {
				item.ToolOrPrompt = &toolPrompt
			}
			if st.ConditionCEL != nil && *st.ConditionCEL != "" {
				cc := *st.ConditionCEL
				item.ConditionCel = &cc
			}
			list = append(list, item)
		}
		dto.Steps = &list
	}
	return dto
}

func buildRoutineRunDTO(
	routine storeroutines.Routine,
	mode portprodcap.WorkflowMode,
	briefing *string,
	run storeroutines.RoutineRun,
	briefingURL string,
) gen.Routine {
	id := routine.ID
	botID := routine.BotID
	name := routine.Name
	ver := routine.Version
	if !mode.Valid() {
		mode = portprodcap.WorkflowModeSingle
	}
	wfMode := gen.RoutineWorkflowMode(mode)
	fireID := run.FireID
	rID := run.RoutineID
	tID := run.TriggerID
	sched := run.ScheduledAt.UTC()
	status := run.Status
	created := run.CreatedAt.UTC()

	dto := gen.Routine{
		Id:           &id,
		BotId:        &botID,
		Name:         &name,
		Version:      &ver,
		WorkflowMode: &wfMode,
		FireId:       &fireID,
		RoutineId:    &rID,
		TriggerId:    &tID,
		ScheduledAt:  &sched,
		Status:       &status,
		CreatedAt:    &created,
	}
	if briefing != nil && strings.TrimSpace(*briefing) != "" {
		bt := *briefing
		dto.BriefingTemplate = &bt
	}
	if run.RunID != nil && *run.RunID != "" {
		rid := *run.RunID
		dto.RunId = &rid
	}
	if run.DeviceID != nil && *run.DeviceID != "" {
		did := *run.DeviceID
		dto.DeviceId = &did
	}
	if briefingURL != "" {
		bu := briefingURL
		dto.BriefingUrl = &bu
	}
	return dto
}

func buildStepRunDTO(sr prodcapstore.RoutineStepRun, stepMeta map[string]prodcapstore.RoutineStep) gen.RoutineStepRun {
	item := gen.RoutineStepRun{
		Id:        sr.ID,
		FireId:    sr.FireID,
		RoutineId: sr.RoutineID,
		StepId:    sr.StepID,
		Status:    gen.RoutineStepRunStatus(sr.Status),
		Attempt:   sr.Attempt,
	}
	if meta, ok := stepMeta[sr.StepID]; ok {
		sk := meta.StepKey
		title := meta.Title
		order := meta.StepOrder
		item.StepKey = &sk
		item.Title = &title
		item.StepOrder = &order
	}
	if sr.OutputBlobSHA != nil && *sr.OutputBlobSHA != "" {
		v := *sr.OutputBlobSHA
		item.OutputBlobSha = &v
	}
	if sr.OutputSummary != nil && *sr.OutputSummary != "" {
		v := *sr.OutputSummary
		item.OutputSummary = &v
	}
	if sr.ErrorCode != nil && *sr.ErrorCode != "" {
		v := *sr.ErrorCode
		item.ErrorCode = &v
	}
	if sr.StartedAt != nil && !sr.StartedAt.IsZero() {
		t := sr.StartedAt.UTC()
		item.StartedAt = &t
	}
	if sr.FinishedAt != nil && !sr.FinishedAt.IsZero() {
		t := sr.FinishedAt.UTC()
		item.FinishedAt = &t
	}
	return item
}

// --- Request decoding and strict JSON-pointer validation ---

type parsedTrigger struct {
	id   string
	kind fire.TriggerKind
	spec storeroutines.JSONB
}

type parsedStep struct {
	id               string
	stepKey          string
	title            string
	stepOrder        int
	dependsOn        []string
	dependsOnJSON    prodcapstore.JSONText
	conditionCEL     *string
	toolOrPromptJSON prodcapstore.JSONText
	timeoutSec       int
	retryPolicyJSON  prodcapstore.JSONText
	onFailure        portprodcap.StepFailureAction
}

type parsedCreateRequest struct {
	name             string
	instruction      string
	model            storeroutines.JSONB
	enabled          bool
	rememberItems    bool
	retry            string
	workflowMode     portprodcap.WorkflowMode
	briefingTemplate *string
	triggers         []parsedTrigger
	steps            []parsedStep
}

type parsedUpdateRequest struct {
	hasName             bool
	name                string
	hasInstruction      bool
	instruction         string
	hasModel            bool
	model               storeroutines.JSONB
	hasEnabled          bool
	enabled             bool
	hasRememberItems    bool
	rememberItems       bool
	hasRetry            bool
	retry               string
	hasWorkflowMode     bool
	workflowMode        portprodcap.WorkflowMode
	hasBriefingTemplate bool
	briefingTemplate    *string
	hasTriggers         bool
	triggers            []parsedTrigger
	hasSteps            bool
	steps               []parsedStep
	hasBaseVersion      bool
	baseVersion         int64
}

type parsedRunNowRequest struct {
	triggerID     string
	scheduledAt   time.Time
	eventID       string
	payload       json.RawMessage
	requireOnline bool
	rawBytes      []byte
}

type jsonDecodeResult struct {
	body     map[string]any
	rawBytes []byte
}

func readRawBody(r *http.Request) ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, nil
	}
	return io.ReadAll(r.Body)
}

func decodeJSONBytes(raw []byte) (jsonDecodeResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return jsonDecodeResult{}, &httpx.FieldError{Field: "/", Message: "request body must be a JSON object"}
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return jsonDecodeResult{}, &httpx.FieldError{Field: "/", Message: "request body must be a valid JSON object"}
	}
	if m == nil {
		return jsonDecodeResult{}, &httpx.FieldError{Field: "/", Message: "request body must be a JSON object"}
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return jsonDecodeResult{}, &httpx.FieldError{Field: "/", Message: "request body must contain a single JSON object"}
	}
	return jsonDecodeResult{body: m, rawBytes: raw}, nil
}

func decodeOptionalJSONBytes(raw []byte) (jsonDecodeResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return jsonDecodeResult{body: map[string]any{}, rawBytes: raw}, nil
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return jsonDecodeResult{}, &httpx.FieldError{Field: "/", Message: "request body must be a valid JSON object"}
	}
	if m == nil {
		return jsonDecodeResult{}, &httpx.FieldError{Field: "/", Message: "request body must be a JSON object"}
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return jsonDecodeResult{}, &httpx.FieldError{Field: "/", Message: "request body must contain a single JSON object"}
	}
	return jsonDecodeResult{body: m, rawBytes: raw}, nil
}

func idempSubject(principal authzenforcer.Principal, localMode bool) string {
	if s := strings.TrimSpace(principal.Subject); s != "" {
		return s
	}
	if localMode {
		return "local"
	}
	return ""
}

func writeDecodeError(w http.ResponseWriter, r *http.Request, err error) {
	if httpx.IsBodyTooLarge(err) {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, err)
		return
	}
	var fe *httpx.FieldError
	if errors.As(err, &fe) {
		writeValidationError(w, r, fe)
		return
	}
	httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
}

func writeValidationError(w http.ResponseWriter, r *http.Request, fe *httpx.FieldError) {
	httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
}

func parseCreateRequest(res jsonDecodeResult) (parsedCreateRequest, *httpx.FieldError) {
	m := res.body
	out := parsedCreateRequest{
		enabled:      true,
		retry:        "none",
		workflowMode: portprodcap.WorkflowModeSingle,
	}

	rawName, exists := m["name"]
	if !exists {
		return parsedCreateRequest{}, &httpx.FieldError{Field: "/name", Message: "name is required"}
	}
	name, ok := rawName.(string)
	if !ok {
		return parsedCreateRequest{}, &httpx.FieldError{Field: "/name", Message: "name must be a string"}
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxRoutineNameLen {
		return parsedCreateRequest{}, &httpx.FieldError{Field: "/name", Message: fmt.Sprintf("name must be 1..%d characters", maxRoutineNameLen)}
	}
	out.name = name

	if rawMode, ok := m["workflow_mode"]; ok && rawMode != nil {
		s, isStr := rawMode.(string)
		if !isStr {
			return parsedCreateRequest{}, &httpx.FieldError{Field: "/workflow_mode", Message: "workflow_mode must be 'single' or 'dag'"}
		}
		mode := portprodcap.WorkflowMode(strings.TrimSpace(s))
		if !mode.Valid() {
			return parsedCreateRequest{}, &httpx.FieldError{Field: "/workflow_mode", Message: "workflow_mode must be 'single' or 'dag'"}
		}
		out.workflowMode = mode
	}

	if rawInstr, ok := m["instruction"]; ok && rawInstr != nil {
		s, isStr := rawInstr.(string)
		if !isStr {
			return parsedCreateRequest{}, &httpx.FieldError{Field: "/instruction", Message: "instruction must be a string"}
		}
		out.instruction = strings.TrimSpace(s)
	}
	if out.workflowMode == portprodcap.WorkflowModeSingle && out.instruction == "" {
		return parsedCreateRequest{}, &httpx.FieldError{Field: "/instruction", Message: "instruction is required when workflow_mode is 'single'"}
	}

	if rawModel, ok := m["model"]; ok && rawModel != nil {
		encoded, err := json.Marshal(rawModel)
		if err != nil {
			return parsedCreateRequest{}, &httpx.FieldError{Field: "/model", Message: "model must be valid JSON"}
		}
		out.model = storeroutines.JSONB(encoded)
	}

	if rawEnabled, ok := m["enabled"]; ok && rawEnabled != nil {
		b, isBool := rawEnabled.(bool)
		if !isBool {
			return parsedCreateRequest{}, &httpx.FieldError{Field: "/enabled", Message: "enabled must be a boolean"}
		}
		out.enabled = b
	}

	if rawRem, ok := m["remember_items"]; ok && rawRem != nil {
		b, isBool := rawRem.(bool)
		if !isBool {
			return parsedCreateRequest{}, &httpx.FieldError{Field: "/remember_items", Message: "remember_items must be a boolean"}
		}
		out.rememberItems = b
	}

	if rawRetry, ok := m["retry"]; ok && rawRetry != nil {
		s, isStr := rawRetry.(string)
		if !isStr {
			return parsedCreateRequest{}, &httpx.FieldError{Field: "/retry", Message: "retry must be 'none' or 'safe'"}
		}
		s = strings.TrimSpace(s)
		if s != "none" && s != "safe" {
			return parsedCreateRequest{}, &httpx.FieldError{Field: "/retry", Message: "retry must be 'none' or 'safe'"}
		}
		out.retry = s
	}

	if rawBT, ok := m["briefing_template"]; ok && rawBT != nil {
		s, isStr := rawBT.(string)
		if !isStr {
			return parsedCreateRequest{}, &httpx.FieldError{Field: "/briefing_template", Message: "briefing_template must be a string"}
		}
		trimmed := strings.TrimSpace(s)
		if trimmed != "" {
			out.briefingTemplate = &trimmed
		}
	}

	if rawTriggers, ok := m["triggers"]; ok && rawTriggers != nil {
		triggers, fe := parseTriggers(rawTriggers)
		if fe != nil {
			return parsedCreateRequest{}, fe
		}
		out.triggers = triggers
	}

	if rawSteps, ok := m["steps"]; ok && rawSteps != nil {
		steps, fe := parseSteps(rawSteps)
		if fe != nil {
			return parsedCreateRequest{}, fe
		}
		out.steps = steps
	}

	if out.workflowMode == portprodcap.WorkflowModeSingle && len(out.steps) > 0 {
		return parsedCreateRequest{}, &httpx.FieldError{Field: "/steps", Message: "steps are only allowed when workflow_mode is 'dag'"}
	}
	if out.workflowMode == portprodcap.WorkflowModeDAG {
		if len(out.steps) == 0 {
			return parsedCreateRequest{}, &httpx.FieldError{Field: "/steps", Message: "at least one step is required when workflow_mode is 'dag'"}
		}
		if fe := ValidateStepsDAG(out.steps); fe != nil {
			return parsedCreateRequest{}, fe
		}
	}

	return out, nil
}

func parseUpdateRequest(res jsonDecodeResult) (parsedUpdateRequest, *httpx.FieldError) {
	m := res.body
	if len(m) == 0 {
		return parsedUpdateRequest{}, &httpx.FieldError{Field: "/", Message: "at least one updatable field is required"}
	}

	var out parsedUpdateRequest
	mutableFields := 0

	if rawName, ok := m["name"]; ok {
		s, isStr := rawName.(string)
		if !isStr {
			return parsedUpdateRequest{}, &httpx.FieldError{Field: "/name", Message: "name must be a string"}
		}
		s = strings.TrimSpace(s)
		if s == "" || len(s) > maxRoutineNameLen {
			return parsedUpdateRequest{}, &httpx.FieldError{Field: "/name", Message: fmt.Sprintf("name must be 1..%d characters", maxRoutineNameLen)}
		}
		out.hasName = true
		out.name = s
		mutableFields++
	}

	if rawInstr, ok := m["instruction"]; ok {
		s, isStr := rawInstr.(string)
		if !isStr {
			return parsedUpdateRequest{}, &httpx.FieldError{Field: "/instruction", Message: "instruction must be a string"}
		}
		out.hasInstruction = true
		out.instruction = strings.TrimSpace(s)
		mutableFields++
	}

	if rawModel, ok := m["model"]; ok {
		out.hasModel = true
		if rawModel != nil {
			encoded, err := json.Marshal(rawModel)
			if err != nil {
				return parsedUpdateRequest{}, &httpx.FieldError{Field: "/model", Message: "model must be valid JSON"}
			}
			out.model = storeroutines.JSONB(encoded)
		}
		mutableFields++
	}

	if rawEnabled, ok := m["enabled"]; ok {
		b, isBool := rawEnabled.(bool)
		if !isBool {
			return parsedUpdateRequest{}, &httpx.FieldError{Field: "/enabled", Message: "enabled must be a boolean"}
		}
		out.hasEnabled = true
		out.enabled = b
		mutableFields++
	}

	if rawRem, ok := m["remember_items"]; ok {
		b, isBool := rawRem.(bool)
		if !isBool {
			return parsedUpdateRequest{}, &httpx.FieldError{Field: "/remember_items", Message: "remember_items must be a boolean"}
		}
		out.hasRememberItems = true
		out.rememberItems = b
		mutableFields++
	}

	if rawRetry, ok := m["retry"]; ok {
		s, isStr := rawRetry.(string)
		if !isStr {
			return parsedUpdateRequest{}, &httpx.FieldError{Field: "/retry", Message: "retry must be 'none' or 'safe'"}
		}
		s = strings.TrimSpace(s)
		if s != "none" && s != "safe" {
			return parsedUpdateRequest{}, &httpx.FieldError{Field: "/retry", Message: "retry must be 'none' or 'safe'"}
		}
		out.hasRetry = true
		out.retry = s
		mutableFields++
	}

	if rawMode, ok := m["workflow_mode"]; ok {
		s, isStr := rawMode.(string)
		if !isStr {
			return parsedUpdateRequest{}, &httpx.FieldError{Field: "/workflow_mode", Message: "workflow_mode must be 'single' or 'dag'"}
		}
		mode := portprodcap.WorkflowMode(strings.TrimSpace(s))
		if !mode.Valid() {
			return parsedUpdateRequest{}, &httpx.FieldError{Field: "/workflow_mode", Message: "workflow_mode must be 'single' or 'dag'"}
		}
		out.hasWorkflowMode = true
		out.workflowMode = mode
		mutableFields++
	}

	if rawBT, ok := m["briefing_template"]; ok {
		out.hasBriefingTemplate = true
		if rawBT != nil {
			s, isStr := rawBT.(string)
			if !isStr {
				return parsedUpdateRequest{}, &httpx.FieldError{Field: "/briefing_template", Message: "briefing_template must be a string or null"}
			}
			trimmed := strings.TrimSpace(s)
			if trimmed != "" {
				out.briefingTemplate = &trimmed
			}
		}
		mutableFields++
	}

	if rawTriggers, ok := m["triggers"]; ok {
		triggers, fe := parseTriggers(rawTriggers)
		if fe != nil {
			return parsedUpdateRequest{}, fe
		}
		out.hasTriggers = true
		out.triggers = triggers
		mutableFields++
	}

	if rawSteps, ok := m["steps"]; ok {
		steps, fe := parseSteps(rawSteps)
		if fe != nil {
			return parsedUpdateRequest{}, fe
		}
		if len(steps) > 0 {
			if fe := ValidateStepsDAG(steps); fe != nil {
				return parsedUpdateRequest{}, fe
			}
		}
		out.hasSteps = true
		out.steps = steps
		mutableFields++
	}

	for _, verKey := range []string{"base_version", "version"} {
		if rawVer, ok := m[verKey]; ok && rawVer != nil {
			v, parseOK := parsePositiveInt64(rawVer)
			if !parseOK {
				return parsedUpdateRequest{}, &httpx.FieldError{Field: "/" + verKey, Message: verKey + " must be a positive integer"}
			}
			out.hasBaseVersion = true
			out.baseVersion = v
			break
		}
	}

	if mutableFields == 0 {
		return parsedUpdateRequest{}, &httpx.FieldError{Field: "/", Message: "at least one updatable field is required"}
	}
	return out, nil
}

func parseRunNowRequest(res jsonDecodeResult) (parsedRunNowRequest, *httpx.FieldError) {
	m := res.body
	out := parsedRunNowRequest{rawBytes: res.rawBytes}

	if rawTID, ok := m["trigger_id"]; ok && rawTID != nil {
		s, isStr := rawTID.(string)
		if !isStr || !ulidPattern.MatchString(strings.TrimSpace(s)) {
			return parsedRunNowRequest{}, &httpx.FieldError{Field: "/trigger_id", Message: "trigger_id must be a valid 26-character ULID"}
		}
		out.triggerID = strings.TrimSpace(s)
	}

	if rawSched, ok := m["scheduled_at"]; ok && rawSched != nil {
		s, isStr := rawSched.(string)
		if !isStr {
			return parsedRunNowRequest{}, &httpx.FieldError{Field: "/scheduled_at", Message: "scheduled_at must be an RFC3339 timestamp"}
		}
		ts, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
		if err != nil {
			return parsedRunNowRequest{}, &httpx.FieldError{Field: "/scheduled_at", Message: "scheduled_at must be a valid RFC3339 timestamp"}
		}
		out.scheduledAt = ts.UTC()
	}

	if rawEv, ok := m["event_id"]; ok && rawEv != nil {
		s, isStr := rawEv.(string)
		if !isStr || strings.Contains(s, "|") || len(s) > 256 {
			return parsedRunNowRequest{}, &httpx.FieldError{Field: "/event_id", Message: "event_id must be a string up to 256 characters without '|'"}
		}
		out.eventID = strings.TrimSpace(s)
	}

	if rawPayload, ok := m["payload"]; ok && rawPayload != nil {
		if _, isObj := rawPayload.(map[string]any); !isObj {
			return parsedRunNowRequest{}, &httpx.FieldError{Field: "/payload", Message: "payload must be a JSON object"}
		}
		encoded, err := json.Marshal(rawPayload)
		if err != nil {
			return parsedRunNowRequest{}, &httpx.FieldError{Field: "/payload", Message: "payload must be valid JSON"}
		}
		out.payload = encoded
	}

	if rawReqOnline, ok := m["require_online"]; ok && rawReqOnline != nil {
		b, isBool := rawReqOnline.(bool)
		if !isBool {
			return parsedRunNowRequest{}, &httpx.FieldError{Field: "/require_online", Message: "require_online must be a boolean"}
		}
		out.requireOnline = b
	}

	return out, nil
}

func parseTriggers(raw any) ([]parsedTrigger, *httpx.FieldError) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, &httpx.FieldError{Field: "/triggers", Message: "triggers must be an array"}
	}
	if len(arr) > maxTriggers {
		return nil, &httpx.FieldError{Field: "/triggers", Message: fmt.Sprintf("at most %d triggers are allowed per routine", maxTriggers)}
	}
	out := make([]parsedTrigger, 0, len(arr))
	for i, elem := range arr {
		obj, isObj := elem.(map[string]any)
		if !isObj {
			return nil, &httpx.FieldError{Field: fmt.Sprintf("/triggers/%d", i), Message: "trigger must be an object"}
		}
		var pt parsedTrigger
		if rawID, ok := obj["id"]; ok && rawID != nil {
			s, isStr := rawID.(string)
			if !isStr || !ulidPattern.MatchString(strings.TrimSpace(s)) {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/triggers/%d/id", i), Message: "trigger id must be a valid 26-character ULID"}
			}
			pt.id = strings.TrimSpace(s)
		}
		rawKind, exists := obj["kind"]
		if !exists {
			return nil, &httpx.FieldError{Field: fmt.Sprintf("/triggers/%d/kind", i), Message: "trigger kind is required"}
		}
		kindStr, isStr := rawKind.(string)
		if !isStr {
			return nil, &httpx.FieldError{Field: fmt.Sprintf("/triggers/%d/kind", i), Message: "trigger kind must be a string"}
		}
		kind := fire.TriggerKind(strings.TrimSpace(kindStr))
		if !kind.Valid() {
			return nil, &httpx.FieldError{Field: fmt.Sprintf("/triggers/%d/kind", i), Message: fmt.Sprintf("unsupported trigger kind %q", kindStr)}
		}
		pt.kind = kind

		pt.spec = storeroutines.JSONB(`{}`)
		if rawSpec, ok := obj["spec"]; ok && rawSpec != nil {
			specObj, isMap := rawSpec.(map[string]any)
			if !isMap {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/triggers/%d/spec", i), Message: "trigger spec must be a JSON object"}
			}
			if kind == fire.TriggerWatch {
				if rawInterval, ok := specObj["interval_seconds"]; ok && rawInterval != nil {
					sec, okNum := parsePositiveInt64(rawInterval)
					if !okNum || time.Duration(sec)*time.Second < fire.MinWatchInterval {
						return nil, &httpx.FieldError{
							Field:   fmt.Sprintf("/triggers/%d/spec/interval_seconds", i),
							Message: fmt.Sprintf("watch interval_seconds must be at least %d", int(fire.MinWatchInterval.Seconds())),
						}
					}
				}
			}
			encoded, err := json.Marshal(specObj)
			if err != nil {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/triggers/%d/spec", i), Message: "trigger spec must be valid JSON"}
			}
			pt.spec = storeroutines.JSONB(encoded)
		}
		out = append(out, pt)
	}
	return out, nil
}

func parseSteps(raw any) ([]parsedStep, *httpx.FieldError) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, &httpx.FieldError{Field: "/steps", Message: "steps must be an array"}
	}
	if len(arr) > maxDAGSteps {
		return nil, &httpx.FieldError{Field: "/steps", Message: fmt.Sprintf("at most %d steps are allowed per DAG routine", maxDAGSteps)}
	}

	out := make([]parsedStep, 0, len(arr))
	seenKeys := make(map[string]struct{}, len(arr))
	for i, elem := range arr {
		obj, isObj := elem.(map[string]any)
		if !isObj {
			return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d", i), Message: "step must be an object"}
		}

		ps := parsedStep{
			stepOrder:        i + 1,
			dependsOn:        []string{},
			dependsOnJSON:    prodcapstore.JSONText("[]"),
			toolOrPromptJSON: prodcapstore.JSONText("{}"),
			timeoutSec:       60,
			retryPolicyJSON:  prodcapstore.JSONText("{}"),
			onFailure:        portprodcap.StepFailureAbort,
		}

		if rawID, ok := obj["id"]; ok && rawID != nil {
			s, isStr := rawID.(string)
			if !isStr || !ulidPattern.MatchString(strings.TrimSpace(s)) {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/id", i), Message: "step id must be a valid 26-character ULID"}
			}
			ps.id = strings.TrimSpace(s)
		}

		rawKey, exists := obj["step_key"]
		if !exists {
			return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/step_key", i), Message: "step_key is required"}
		}
		keyStr, isStr := rawKey.(string)
		if !isStr || strings.TrimSpace(keyStr) == "" {
			return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/step_key", i), Message: "step_key must be a non-empty string"}
		}
		ps.stepKey = strings.TrimSpace(keyStr)
		if _, dup := seenKeys[ps.stepKey]; dup {
			return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/step_key", i), Message: fmt.Sprintf("duplicate step_key %q", ps.stepKey)}
		}
		seenKeys[ps.stepKey] = struct{}{}

		rawTitle, exists := obj["title"]
		if !exists {
			return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/title", i), Message: "title is required"}
		}
		titleStr, isStr := rawTitle.(string)
		if !isStr || strings.TrimSpace(titleStr) == "" {
			return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/title", i), Message: "title must be a non-empty string"}
		}
		ps.title = strings.TrimSpace(titleStr)

		if rawOrder, ok := obj["step_order"]; ok && rawOrder != nil {
			ord, okInt := parseNonNegativeInt(rawOrder)
			if !okInt {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/step_order", i), Message: "step_order must be a non-negative integer"}
			}
			ps.stepOrder = ord
		}

		if rawDeps, ok := obj["depends_on"]; ok && rawDeps != nil {
			depArr, isArr := rawDeps.([]any)
			if !isArr {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/depends_on", i), Message: "depends_on must be an array of step_key strings"}
			}
			deps := make([]string, 0, len(depArr))
			for j, d := range depArr {
				ds, okStr := d.(string)
				if !okStr || strings.TrimSpace(ds) == "" {
					return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/depends_on/%d", i, j), Message: "dependency must be a non-empty step_key string"}
				}
				deps = append(deps, strings.TrimSpace(ds))
			}
			encoded, err := json.Marshal(deps)
			if err != nil {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/depends_on", i), Message: "depends_on must be valid JSON"}
			}
			ps.dependsOn = deps
			ps.dependsOnJSON = prodcapstore.JSONText(encoded)
		}

		if rawCEL, ok := obj["condition_cel"]; ok && rawCEL != nil {
			s, isStr := rawCEL.(string)
			if !isStr {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/condition_cel", i), Message: "condition_cel must be a string"}
			}
			trimmed := strings.TrimSpace(s)
			if trimmed != "" {
				ps.conditionCEL = &trimmed
			}
		}

		if rawTool, ok := obj["tool_or_prompt"]; ok && rawTool != nil {
			toolMap, isMap := rawTool.(map[string]any)
			if !isMap {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/tool_or_prompt", i), Message: "tool_or_prompt must be a JSON object"}
			}
			encoded, err := json.Marshal(toolMap)
			if err != nil {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/tool_or_prompt", i), Message: "tool_or_prompt must be valid JSON"}
			}
			ps.toolOrPromptJSON = prodcapstore.JSONText(encoded)
		}

		if rawTimeout, ok := obj["timeout_sec"]; ok && rawTimeout != nil {
			sec, okPos := parsePositiveInt64(rawTimeout)
			if !okPos || sec > 86400 {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/timeout_sec", i), Message: "timeout_sec must be an integer between 1 and 86400"}
			}
			ps.timeoutSec = int(sec)
		}

		if rawRetry, ok := obj["retry_policy"]; ok && rawRetry != nil {
			rpMap, isMap := rawRetry.(map[string]any)
			if !isMap {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/retry_policy", i), Message: "retry_policy must be a JSON object"}
			}
			encoded, err := json.Marshal(rpMap)
			if err != nil {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/retry_policy", i), Message: "retry_policy must be valid JSON"}
			}
			ps.retryPolicyJSON = prodcapstore.JSONText(encoded)
		}

		if rawFail, ok := obj["on_failure"]; ok && rawFail != nil {
			s, isStr := rawFail.(string)
			if !isStr {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/on_failure", i), Message: "on_failure must be 'continue', 'abort', or 'fallback'"}
			}
			act := portprodcap.StepFailureAction(strings.TrimSpace(s))
			if !act.Valid() {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/steps/%d/on_failure", i), Message: "on_failure must be 'continue', 'abort', or 'fallback'"}
			}
			ps.onFailure = act
		}

		out = append(out, ps)
	}
	return out, nil
}

// ValidateStepsDAG validates that steps form an acyclic directed graph using
// Kahn's topological sort (CR-009 D-055). Unknown dependencies, self-edges,
// and cycles return a *httpx.FieldError pointing at the offending step's
// depends_on JSON pointer (HTTP 422).
func ValidateStepsDAG(steps []parsedStep) *httpx.FieldError {
	if len(steps) == 0 {
		return &httpx.FieldError{Field: "/steps", Message: "at least one step is required"}
	}
	indexByKey := make(map[string]int, len(steps))
	for i, s := range steps {
		if _, dup := indexByKey[s.stepKey]; dup {
			return &httpx.FieldError{
				Field:   fmt.Sprintf("/steps/%d/step_key", i),
				Message: fmt.Sprintf("duplicate step_key %q", s.stepKey),
			}
		}
		indexByKey[s.stepKey] = i
	}

	inDegree := make(map[string]int, len(steps))
	dependents := make(map[string][]string, len(steps))
	for _, s := range steps {
		inDegree[s.stepKey] = 0
	}

	for i, s := range steps {
		seenDep := make(map[string]struct{}, len(s.dependsOn))
		for j, dep := range s.dependsOn {
			if dep == s.stepKey {
				return &httpx.FieldError{
					Field:   fmt.Sprintf("/steps/%d/depends_on/%d", i, j),
					Message: fmt.Sprintf("DAG cycle detected: step %q depends on itself", s.stepKey),
				}
			}
			if _, ok := indexByKey[dep]; !ok {
				return &httpx.FieldError{
					Field:   fmt.Sprintf("/steps/%d/depends_on/%d", i, j),
					Message: fmt.Sprintf("step %q depends on unknown step_key %q", s.stepKey, dep),
				}
			}
			if _, dup := seenDep[dep]; dup {
				continue
			}
			seenDep[dep] = struct{}{}
			inDegree[s.stepKey]++
			dependents[dep] = append(dependents[dep], s.stepKey)
		}
	}

	queue := make([]string, 0, len(steps))
	for _, s := range steps {
		if inDegree[s.stepKey] == 0 {
			queue = append(queue, s.stepKey)
		}
	}

	visited := 0
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		visited++
		for _, next := range dependents[curr] {
			inDegree[next]--
			if inDegree[next] == 0 {
				queue = append(queue, next)
			}
		}
	}

	if visited != len(steps) {
		firstIdx := len(steps)
		cycleKeys := make([]string, 0)
		for i, s := range steps {
			if inDegree[s.stepKey] > 0 {
				cycleKeys = append(cycleKeys, s.stepKey)
				if i < firstIdx {
					firstIdx = i
				}
			}
		}
		return &httpx.FieldError{
			Field:   fmt.Sprintf("/steps/%d/depends_on", firstIdx),
			Message: fmt.Sprintf("DAG cycle detected involving steps: %s", strings.Join(cycleKeys, ", ")),
		}
	}
	return nil
}

// ValidateStoredStepsDAG validates a slice of prodcapstore.RoutineStep rows for
// DAG acyclicity (used by bot-side appliers before applying synced routines).
func ValidateStoredStepsDAG(steps []prodcapstore.RoutineStep) error {
	if len(steps) == 0 {
		return nil
	}
	parsed := make([]parsedStep, 0, len(steps))
	for _, st := range steps {
		var deps []string
		if len(st.DependsOn) > 0 {
			if err := json.Unmarshal([]byte(st.DependsOn), &deps); err != nil {
				return fmt.Errorf("%w: step %q invalid depends_on", ports.ErrInvalidInput, st.StepKey)
			}
		}
		parsed = append(parsed, parsedStep{
			stepKey:   strings.TrimSpace(st.StepKey),
			title:     strings.TrimSpace(st.Title),
			stepOrder: st.StepOrder,
			dependsOn: deps,
		})
	}
	if fe := ValidateStepsDAG(parsed); fe != nil {
		return fmt.Errorf("%w: %s", portprodcap.ErrCycleDetected, fe.Message)
	}
	return nil
}

func parsePositiveInt64(raw any) (int64, bool) {
	switch v := raw.(type) {
	case json.Number:
		n, err := v.Int64()
		return n, err == nil && n > 0
	case float64:
		n := int64(v)
		return n, float64(n) == v && n > 0
	case int:
		return int64(v), v > 0
	case int64:
		return v, v > 0
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n, err == nil && n > 0
	default:
		return 0, false
	}
}

func parseNonNegativeInt(raw any) (int, bool) {
	switch v := raw.(type) {
	case json.Number:
		n, err := v.Int64()
		return int(n), err == nil && n >= 0
	case float64:
		n := int(v)
		return n, float64(n) == v && n >= 0
	case int:
		return v, v >= 0
	case int64:
		return int(v), v >= 0
	default:
		return 0, false
	}
}

func boolPtr(v bool) *bool { return &v }

func ptrVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func outcomeForStatus(status int, queued bool) string {
	if queued {
		return "queued"
	}
	if status >= 200 && status < 300 {
		return "ok"
	}
	return fmt.Sprintf("status_%d", status)
}

// --- gen.ServerInterface wrapper & hugo-cloud composition wiring ---

type routinesServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so all 8 routine OpenAPI operations are
// served by h while every other operation delegates to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newRoutinesServer(base, h, nil)
	s.resolve()
	return s
}

func newRoutinesServer(base gen.ServerInterface, h *Handler, a *app.App) *routinesServer {
	if prev, ok := base.(*routinesServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &routinesServer{handler: h, base: base, app: a}
}

func (s *routinesServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *routinesServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *routinesServer) ListRoutines(w http.ResponseWriter, r *http.Request, botId string, params gen.ListRoutinesParams) {
	s.handler.ListRoutines(w, r, botId, params)
}

func (s *routinesServer) CreateRoutine(w http.ResponseWriter, r *http.Request, botId string, params gen.CreateRoutineParams) {
	s.handler.CreateRoutine(w, r, botId, params)
}

func (s *routinesServer) GetRoutine(w http.ResponseWriter, r *http.Request, routineId string) {
	s.handler.GetRoutine(w, r, routineId)
}

func (s *routinesServer) UpdateRoutine(w http.ResponseWriter, r *http.Request, routineId string, params gen.UpdateRoutineParams) {
	s.handler.UpdateRoutine(w, r, routineId, params)
}

func (s *routinesServer) DeleteRoutine(w http.ResponseWriter, r *http.Request, routineId string, params gen.DeleteRoutineParams) {
	s.handler.DeleteRoutine(w, r, routineId, params)
}

func (s *routinesServer) RunRoutineNow(w http.ResponseWriter, r *http.Request, routineId string, params gen.RunRoutineNowParams) {
	s.handler.RunRoutineNow(w, r, routineId, params)
}

func (s *routinesServer) ListRoutineRuns(w http.ResponseWriter, r *http.Request, routineId string, params gen.ListRoutineRunsParams) {
	s.handler.ListRoutineRuns(w, r, routineId, params)
}

func (s *routinesServer) ListRoutineRunSteps(w http.ResponseWriter, r *http.Request, routineId string, fireId string, params gen.ListRoutineRunStepsParams) {
	s.handler.ListRoutineRunSteps(w, r, routineId, fireId, params)
}

// --- Devices lease & command adapters for hugo-cloud WireApp ---

type devicesCommandAdapter struct {
	repo  *storedevices.CommandRepo
	clock ports.Clock
}

func (a devicesCommandAdapter) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	row, err := a.repo.Enqueue(ctx, deviceID, cmdType, storedevices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	return row.ToPortCommand(), nil
}

// WireApp wires the Cloud API routines handlers onto hugo-cloud's RoleAPI App
// from cmd/hugo-cloud/wire.go whenever core.store is registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	core, ok := rawStore.(*corestore.Store)
	if !ok || core == nil || core.DB() == nil {
		return
	}

	rDialect := storeroutines.DialectPostgres
	bDialect := storebots.DialectPostgres
	cDialect := storecomputers.DialectPostgres
	dDialect := storedevices.DialectPostgres
	pDialect := prodcapstore.DialectPostgres
	if core.Dialect() == corestore.DialectSQLite {
		rDialect = storeroutines.DialectSQLite
		bDialect = storebots.DialectSQLite
		cDialect = storecomputers.DialectSQLite
		dDialect = storedevices.DialectSQLite
		pDialect = prodcapstore.DialectSQLite
	}

	rStore, err := storeroutines.NewFromGORM(rDialect, core.DB(), storeroutines.WithLogger(a.Logger))
	if err != nil {
		logWireWarning(a.Logger, "routines_store_init_failed")
		return
	}
	bStore, err := storebots.New(core.DB(), bDialect, storebots.WithLogger(a.Logger), storebots.WithClock(a.Clock))
	if err != nil {
		logWireWarning(a.Logger, "bots_store_init_failed")
		return
	}

	var cStore *storecomputers.Store
	if cs, cErr := storecomputers.NewStore(core.DB(), cDialect, storecomputers.WithLogger(a.Logger)); cErr == nil {
		cStore = cs
	}

	var wfRepo WorkflowRepo
	var stepRepo ports.Repo[prodcapstore.RoutineStep]
	var stepRunRepo ports.Repo[prodcapstore.RoutineStepRun]

	if raw, ok := a.Repos.Lookup("routine_workflows"); ok {
		if r, ok := raw.(WorkflowRepo); ok {
			wfRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("routine_steps"); ok {
		if r, ok := raw.(ports.Repo[prodcapstore.RoutineStep]); ok {
			stepRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("routine_step_runs"); ok {
		if r, ok := raw.(ports.Repo[prodcapstore.RoutineStepRun]); ok {
			stepRunRepo = r
		}
	}
	if wfRepo == nil || stepRepo == nil || stepRunRepo == nil {
		if pStore, pErr := prodcapstore.NewFromGORM(core.DB(), pDialect, prodcapstore.WithLogger(a.Logger), prodcapstore.WithClock(a.Clock)); pErr == nil {
			if wfRepo == nil {
				wfRepo = pStore.RoutineWorkflows()
			}
			if stepRepo == nil {
				stepRepo = pStore.RoutineSteps()
			}
			if stepRunRepo == nil {
				stepRunRepo = pStore.RoutineStepRuns()
			}
		}
	}

	cmds := a.Commands
	sqlCommands := false
	var leases LeaseResolver
	if dStore, dErr := storedevices.NewStore(core.DB(), dDialect, storedevices.WithLogger(a.Logger), storedevices.WithClock(a.Clock)); dErr == nil {
		if cmds == nil {
			cmds = devicesCommandAdapter{repo: dStore.Commands, clock: a.Clock}
		}
		// WireApp is always backed by core.DB(), so bind commands onto the
		// active GORM transaction (even when a.Commands was pre-populated with
		// *lease.CommandRepoAdapter or another SQL ports.Commands adapter).
		sqlCommands = cmds != nil
		var compReader ports.ComputerRepo[storecomputers.Computer]
		if cStore != nil {
			compReader = cStore.Computers()
		}
		leases = NewDevicesLeaseResolver(DevicesLeaseConfig{
			Leases:    dStore.BotLeases,
			Devices:   dStore.Devices,
			Bots:      bStore.Bots(),
			Computers: compReader,
			Clock:     a.Clock,
		})
	}

	// Resolve Casbin enforcer lazily from a.Enforcer or a.Repos("authz.enforcer")
	// so registration order in cmd/hugo-cloud/wire.go cannot leave the handler with
	// a nil enforcer.
	enforcerResolver := func() app.Enforcer {
		if a.Enforcer != nil {
			return a.Enforcer
		}
		if a.Repos != nil {
			if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
				if e, ok := raw.(app.Enforcer); ok && e != nil {
					return e
				}
			}
		}
		return nil
	}

	var auditor authzenforcer.AuditRecorder
	if appStore, appErr := approvals.OpenGORM(core.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		auditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	// Always wire rStore.Webhooks() lazily without issuing startup DB I/O;
	// txCoordinator checks webhook_endpoints existence inside the request
	// transaction on delete and caches only positive results.
	handler, err := NewHandler(Config{
		Routines:         rStore.Routines(),
		Triggers:         rStore.Triggers(),
		Runs:             rStore.Runs(),
		Items:            rStore.Items(),
		Webhooks:         rStore.Webhooks(),
		Bots:             bStore.Bots(),
		Workflows:        wfRepo,
		Steps:            stepRepo,
		StepRuns:         stepRunRepo,
		Tx:               rStore,
		Commands:         cmds,
		SQLCommands:      sqlCommands,
		Forwarder:        a.Forwarder,
		Leases:           leases,
		Bus:              a.Bus,
		EnforcerResolver: enforcerResolver,
		Auditor:          auditor,
		IdempotencyRepo:  a.Repos.Idempotency,
		Clock:            a.Clock,
		Logger:           a.Logger,
	})
	if err != nil {
		logWireWarning(a.Logger, "handler_init_failed")
		return
	}

	a.Repos.Register("routines.store", rStore)
	a.Repos.Register("routines.handler", handler)

	srv := newRoutinesServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

func logWireWarning(logger *slog.Logger, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelWarn, LogEvent,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}
