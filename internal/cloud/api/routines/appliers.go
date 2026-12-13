package routines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	cloudsched "github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// RoutineSyncPayload is the JSON payload carried by `routine.create` and
// `routine.update` cloud-to-bot sync commands. It never carries secrets.
type RoutineSyncPayload struct {
	Routine          storeroutines.Routine          `json:"routine"`
	WorkflowMode     portprodcap.WorkflowMode       `json:"workflow_mode,omitempty"`
	BriefingTemplate *string                        `json:"briefing_template,omitempty"`
	Triggers         []storeroutines.RoutineTrigger `json:"triggers,omitempty"`
	Steps            []prodcapstore.RoutineStep     `json:"steps,omitempty"`
	BaseVersion      int64                          `json:"base_version,omitempty"`
}

// RoutineDeletePayload is the JSON payload carried by `routine.delete` commands.
type RoutineDeletePayload struct {
	RoutineID string `json:"routine_id"`
	BotID     string `json:"bot_id,omitempty"`
}

// ApplierConfig configures the bot-side command appliers registered on
// ports.Appliers for `routine.create`, `routine.update`, `routine.delete`,
// and `routine.fire`.
type ApplierConfig struct {
	Routines   ports.RoutineRepo[storeroutines.Routine]
	Triggers   ports.Repo[storeroutines.RoutineTrigger]
	Runs       RunRepo
	Items      ports.Repo[storeroutines.RoutineItem]
	Webhooks   ports.WebhookEndpointRepo[storeroutines.WebhookEndpoint]
	Workflows  WorkflowRepo
	Steps      ports.Repo[prodcapstore.RoutineStep]
	StepRuns   ports.Repo[prodcapstore.RoutineStepRun]
	Tx         ports.Tx
	Bus        ports.Bus
	FireRunner FireRunner
	Clock      ports.Clock
	Logger     *slog.Logger
}

// LocalConfig configures the local hugod HTTP handler serving the same 8
// routine OpenAPI operations directly over local SQLite repositories.
type LocalConfig struct {
	Routines   ports.RoutineRepo[storeroutines.Routine]
	Triggers   ports.Repo[storeroutines.RoutineTrigger]
	Runs       RunRepo
	Items      ports.Repo[storeroutines.RoutineItem]
	Webhooks   ports.WebhookEndpointRepo[storeroutines.WebhookEndpoint]
	Bots       BotReader
	Workflows  WorkflowRepo
	Steps      ports.Repo[prodcapstore.RoutineStep]
	StepRuns   ports.Repo[prodcapstore.RoutineStepRun]
	Tx         ports.Tx
	Bus        ports.Bus
	FireRunner FireRunner
	Clock      ports.Clock
	Logger     *slog.Logger
}

// NewLocalHandler constructs a local-mode routines Handler for hugod so all 8
// routine operations are served identically over hugod's local API without
// requiring a cloud tunnel.
func NewLocalHandler(cfg LocalConfig) (*Handler, error) {
	return NewHandler(Config{
		Routines:   cfg.Routines,
		Triggers:   cfg.Triggers,
		Runs:       cfg.Runs,
		Items:      cfg.Items,
		Webhooks:   cfg.Webhooks,
		Bots:       cfg.Bots,
		Workflows:  cfg.Workflows,
		Steps:      cfg.Steps,
		StepRuns:   cfg.StepRuns,
		Tx:         cfg.Tx,
		Bus:        cfg.Bus,
		FireRunner: cfg.FireRunner,
		Clock:      cfg.Clock,
		Logger:     cfg.Logger,
		LocalMode:  true,
	})
}

// WrapLocalServer composes a local hugod routines Handler onto base.
func WrapLocalServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	return WrapServer(base, h)
}

// RegisterAppliers registers the bot-side command appliers for
// `routine.create`, `routine.update`, `routine.delete`, and `routine.fire`
// on reg (ports.Appliers).
func RegisterAppliers(reg ports.Appliers, cfg ApplierConfig) error {
	if reg == nil {
		return fmt.Errorf("%w: appliers registry is required", ports.ErrInvalidInput)
	}
	a, err := newAppliers(cfg)
	if err != nil {
		return err
	}

	if err := reg.Register(CommandTypeRoutineCreate, a.applyCreate); err != nil {
		return err
	}
	if err := reg.Register(CommandTypeRoutineUpdate, a.applyUpdate); err != nil {
		return err
	}
	if err := reg.Register(CommandTypeRoutineDelete, a.applyDelete); err != nil {
		return err
	}
	if err := reg.Register(CommandTypeRoutineFire, a.applyFire); err != nil {
		return err
	}
	return nil
}

type appliers struct {
	routines   ports.RoutineRepo[storeroutines.Routine]
	triggers   ports.Repo[storeroutines.RoutineTrigger]
	runs       RunRepo
	items      ports.Repo[storeroutines.RoutineItem]
	webhooks   ports.WebhookEndpointRepo[storeroutines.WebhookEndpoint]
	workflows  WorkflowRepo
	steps      ports.Repo[prodcapstore.RoutineStep]
	stepRuns   ports.Repo[prodcapstore.RoutineStepRun]
	tx         ports.Tx
	txCoord    txCoordinator
	bus        ports.Bus
	fireRunner FireRunner
	clock      ports.Clock
	logger     *slog.Logger
}

func newAppliers(cfg ApplierConfig) (*appliers, error) {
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
	tc := newTxCoordinator(cfg.Tx, clk, logger, txRepos{
		routines:  cfg.Routines,
		triggers:  cfg.Triggers,
		runs:      cfg.Runs,
		items:     cfg.Items,
		webhooks:  cfg.Webhooks,
		workflows: cfg.Workflows,
		steps:     cfg.Steps,
		stepRuns:  cfg.StepRuns,
	}, false)
	return &appliers{
		routines:   cfg.Routines,
		triggers:   cfg.Triggers,
		runs:       cfg.Runs,
		items:      tc.base.items,
		webhooks:   tc.base.webhooks,
		workflows:  cfg.Workflows,
		steps:      cfg.Steps,
		stepRuns:   cfg.StepRuns,
		tx:         cfg.Tx,
		txCoord:    tc,
		bus:        cfg.Bus,
		fireRunner: cfg.FireRunner,
		clock:      clk,
		logger:     logger,
	}, nil
}

func (a *appliers) scopedContext(ctx context.Context, cmd ports.Command) (context.Context, string, error) {
	acct := strings.TrimSpace(cmd.AccountID)
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(ctxAcct) != "" {
		if acct != "" && acct != ctxAcct {
			return ctx, "", ports.ErrConflict
		}
		acct = ctxAcct
	}
	if acct == "" {
		return ctx, "", ports.ErrMissingAccount
	}
	return ports.WithAccount(ctx, acct), acct, nil
}

func (a *appliers) applyCreate(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, err := a.scopedContext(ctx, cmd)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "account_mismatch"}, nil
	}

	var payload RoutineSyncPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	if strings.TrimSpace(payload.Routine.ID) == "" || strings.TrimSpace(payload.Routine.BotID) == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing_routine_id"}, nil
	}
	if payload.Routine.AccountID != "" && payload.Routine.AccountID != acct {
		return ports.CommandResult{Rejected: true, Reason: "cross_tenant_payload"}, nil
	}

	mode := payload.WorkflowMode
	if mode == "" {
		mode = portprodcap.WorkflowModeSingle
	}
	if !mode.Valid() {
		return ports.CommandResult{Rejected: true, Reason: "invalid_workflow_mode"}, nil
	}
	if mode == portprodcap.WorkflowModeDAG {
		if err := ValidateStoredStepsDAG(payload.Steps); err != nil {
			return ports.CommandResult{Rejected: true, Reason: "invalid_dag"}, nil
		}
	}

	routineRow := payload.Routine
	routineRow.AccountID = acct
	if routineRow.Version <= 0 {
		routineRow.Version = 1
	}

	err = a.txCoord.run(ctx, func(txCtx context.Context, tr txRepos) error {
		if err := tr.routines.Put(txCtx, routineRow); err != nil {
			return err
		}
		for _, trig := range payload.Triggers {
			trig.AccountID = acct
			trig.RoutineID = routineRow.ID
			if err := tr.triggers.Put(txCtx, trig); err != nil {
				return err
			}
		}
		if tr.workflows != nil {
			if err := tr.workflows.UpdateWorkflow(txCtx, routineRow.ID, mode, payload.BriefingTemplate); err != nil {
				return err
			}
		}
		if tr.steps != nil {
			for _, st := range payload.Steps {
				st.AccountID = acct
				st.RoutineID = routineRow.ID
				if err := tr.steps.Put(txCtx, st); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ports.ErrConflict) || errors.Is(err, ports.ErrInvalidInput) {
			a.log(ctx, acct, routineRow.BotID, "", "apply_create_rejected")
			return ports.CommandResult{Rejected: true, Reason: err.Error()}, nil
		}
		a.log(ctx, acct, routineRow.BotID, "", "apply_create_error")
		return ports.CommandResult{}, err
	}

	a.publishChanged(ctx, acct, routineRow.BotID, routineRow.ID, "created")
	a.log(ctx, acct, routineRow.BotID, "", "apply_create_ok")
	ack, _ := json.Marshal(map[string]any{"routine_id": routineRow.ID, "version": routineRow.Version})
	return ports.CommandResult{Data: ack}, nil
}

func (a *appliers) applyUpdate(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, err := a.scopedContext(ctx, cmd)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "account_mismatch"}, nil
	}

	var payload RoutineSyncPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	if strings.TrimSpace(payload.Routine.ID) == "" || strings.TrimSpace(payload.Routine.BotID) == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing_routine_id"}, nil
	}
	if payload.Routine.AccountID != "" && payload.Routine.AccountID != acct {
		return ports.CommandResult{Rejected: true, Reason: "cross_tenant_payload"}, nil
	}

	mode := payload.WorkflowMode
	if mode == "" {
		mode = portprodcap.WorkflowModeSingle
	}
	if !mode.Valid() {
		return ports.CommandResult{Rejected: true, Reason: "invalid_workflow_mode"}, nil
	}
	if mode == portprodcap.WorkflowModeDAG {
		if err := ValidateStoredStepsDAG(payload.Steps); err != nil {
			return ports.CommandResult{Rejected: true, Reason: "invalid_dag"}, nil
		}
	}

	routineRow := payload.Routine
	routineRow.AccountID = acct

	nextSteps := payload.Steps
	if mode == portprodcap.WorkflowModeSingle {
		nextSteps = nil
	}

	err = a.txCoord.run(ctx, func(txCtx context.Context, tr txRepos) error {
		if payload.BaseVersion > 0 {
			if vr, ok := tr.routines.(ports.VersionedRepo[storeroutines.Routine]); ok {
				if err := vr.PutIfVersion(txCtx, routineRow, payload.BaseVersion); err != nil {
					return err
				}
			} else if err := tr.routines.Put(txCtx, routineRow); err != nil {
				return err
			}
		} else if err := tr.routines.Put(txCtx, routineRow); err != nil {
			return err
		}

		if payload.Triggers != nil {
			existingTriggers, listErr := listTriggersFromRepo(txCtx, tr.triggers, routineRow.ID)
			if listErr != nil {
				return listErr
			}
			if err := syncRoutineTriggersTx(txCtx, tr, acct, routineRow.ID, existingTriggers, payload.Triggers); err != nil {
				return err
			}
		}
		if tr.workflows != nil {
			if err := tr.workflows.UpdateWorkflow(txCtx, routineRow.ID, mode, payload.BriefingTemplate); err != nil {
				return err
			}
		}
		if tr.steps != nil && (payload.Steps != nil || mode == portprodcap.WorkflowModeSingle) {
			existingSteps, listErr := listStepsFromRepo(txCtx, tr.steps, routineRow.ID)
			if listErr != nil {
				return listErr
			}
			if err := syncRoutineStepsTx(txCtx, tr, acct, routineRow.ID, existingSteps, nextSteps); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ports.ErrConflict) {
			a.log(ctx, acct, routineRow.BotID, "", "apply_update_conflict")
			return ports.CommandResult{Rejected: true, Reason: "version_conflict"}, nil
		}
		if errors.Is(err, ports.ErrInvalidInput) || errors.Is(err, ports.ErrNotFound) {
			a.log(ctx, acct, routineRow.BotID, "", "apply_update_rejected")
			return ports.CommandResult{Rejected: true, Reason: err.Error()}, nil
		}
		a.log(ctx, acct, routineRow.BotID, "", "apply_update_error")
		return ports.CommandResult{}, err
	}

	a.publishChanged(ctx, acct, routineRow.BotID, routineRow.ID, "updated")
	a.log(ctx, acct, routineRow.BotID, "", "apply_update_ok")
	ack, _ := json.Marshal(map[string]any{"routine_id": routineRow.ID, "version": routineRow.Version})
	return ports.CommandResult{Data: ack}, nil
}

func (a *appliers) applyDelete(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, err := a.scopedContext(ctx, cmd)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "account_mismatch"}, nil
	}

	var payload RoutineDeletePayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	if strings.TrimSpace(payload.RoutineID) == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing_routine_id"}, nil
	}

	err = a.txCoord.run(ctx, func(txCtx context.Context, tr txRepos) error {
		return deleteRoutineGraphTx(txCtx, tr, payload.RoutineID)
	})
	if err != nil {
		a.log(ctx, acct, payload.BotID, "", "apply_delete_error")
		return ports.CommandResult{}, err
	}

	a.publishChanged(ctx, acct, payload.BotID, payload.RoutineID, "deleted")
	a.log(ctx, acct, payload.BotID, "", "apply_delete_ok")
	ack, _ := json.Marshal(map[string]any{"routine_id": payload.RoutineID, "deleted": true})
	return ports.CommandResult{Data: ack}, nil
}

func (a *appliers) applyFire(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, err := a.scopedContext(ctx, cmd)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "account_mismatch"}, nil
	}

	var payload cloudsched.RoutineFireCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	if strings.TrimSpace(payload.FireID) == "" || strings.TrimSpace(payload.RoutineID) == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing_fire_fields"}, nil
	}

	if _, err := a.routines.Get(ctx, payload.RoutineID); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			a.log(ctx, acct, payload.BotID, "", "apply_fire_routine_missing")
			return ports.CommandResult{Rejected: true, Reason: "routine_not_found"}, nil
		}
		return ports.CommandResult{}, err
	}

	now := a.clock.Now().UTC()
	schedAt := payload.ScheduledAt.UTC()
	if schedAt.IsZero() {
		schedAt = now
	}
	trigID := strings.TrimSpace(payload.TriggerID)
	if trigID == "" {
		trigID = payload.RoutineID
	}
	var devPtr *string
	if strings.TrimSpace(cmd.DeviceID) != "" {
		d := strings.TrimSpace(cmd.DeviceID)
		devPtr = &d
	}

	runRow := storeroutines.RoutineRun{
		FireID:      payload.FireID,
		AccountID:   acct,
		RoutineID:   payload.RoutineID,
		TriggerID:   trigID,
		ScheduledAt: schedAt,
		Status:      string(fire.StatusRunning),
		DeviceID:    devPtr,
		CreatedAt:   now,
	}

	won, err := a.runs.ClaimFire(ctx, runRow)
	if err != nil {
		a.log(ctx, acct, payload.BotID, "", "apply_fire_claim_error")
		return ports.CommandResult{}, err
	}
	if !won {
		existing, getErr := a.runs.Get(ctx, payload.FireID)
		if getErr != nil {
			a.log(ctx, acct, payload.BotID, "", "apply_fire_lookup_error")
			return ports.CommandResult{}, getErr
		}
		if isTerminalFireOutcome(existing.Status) {
			a.log(ctx, acct, payload.BotID, ptrVal(existing.RunID), "apply_fire_duplicate")
			ack, _ := json.Marshal(map[string]any{
				"fire_id":   payload.FireID,
				"duplicate": true,
				"status":    existing.Status,
			})
			return ports.CommandResult{Data: ack}, nil
		}
		// Existing row is non-terminal or previously failed transiently:
		// transition to running while preserving any persisted RunID and retry.
		runRow = existing
		runRow.Status = string(fire.StatusRunning)
		if runRow.DeviceID == nil && devPtr != nil {
			runRow.DeviceID = devPtr
		}
		if putErr := a.runs.Put(ctx, runRow); putErr != nil {
			a.log(ctx, acct, payload.BotID, ptrVal(runRow.RunID), "apply_fire_retry_claim_error")
			return ports.CommandResult{}, putErr
		}
	}

	if a.fireRunner != nil {
		if runErr := a.fireRunner.RunFire(ctx, payload); runErr != nil {
			if cur, getErr := a.runs.Get(ctx, payload.FireID); getErr == nil {
				runRow = cur
			}
			runRow.Status = string(fire.StatusFailed)
			_ = a.runs.Put(ctx, runRow)
			a.log(ctx, acct, payload.BotID, ptrVal(runRow.RunID), "apply_fire_run_error")
			return ports.CommandResult{}, runErr
		}
	}

	// Re-read after RunFire so we never clobber a RunID or terminal status
	// persisted by the runner.
	if persisted, getErr := a.runs.Get(ctx, payload.FireID); getErr == nil {
		runRow = persisted
	}
	if !isTerminalFireOutcome(runRow.Status) {
		runRow.Status = string(fire.StatusDone)
		if err := a.runs.Put(ctx, runRow); err != nil {
			a.log(ctx, acct, payload.BotID, ptrVal(runRow.RunID), "apply_fire_update_error")
			return ports.CommandResult{}, err
		}
	}

	a.log(ctx, acct, payload.BotID, ptrVal(runRow.RunID), "apply_fire_ok")
	ack, _ := json.Marshal(map[string]any{
		"fire_id": payload.FireID,
		"status":  runRow.Status,
		"run_id":  ptrVal(runRow.RunID),
	})
	return ports.CommandResult{Data: ack}, nil
}

func (a *appliers) publishChanged(ctx context.Context, acct, botID, routineID, action string) {
	if a.bus == nil {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"account_id": acct,
		"bot_id":     botID,
		"routine_id": routineID,
		"action":     action,
	})
	if err != nil {
		return
	}
	_ = a.bus.Publish(ctx, cloudsched.EventTopicRoutineChanged, payload)
}

func (a *appliers) log(ctx context.Context, acct, botID, runID, outcome string) {
	if a == nil || a.logger == nil {
		return
	}
	a.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", acct),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}
