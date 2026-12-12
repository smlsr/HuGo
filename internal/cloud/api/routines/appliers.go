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
	workflows  WorkflowRepo
	steps      ports.Repo[prodcapstore.RoutineStep]
	stepRuns   ports.Repo[prodcapstore.RoutineStepRun]
	tx         ports.Tx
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
	return &appliers{
		routines:   cfg.Routines,
		triggers:   cfg.Triggers,
		runs:       cfg.Runs,
		workflows:  cfg.Workflows,
		steps:      cfg.Steps,
		stepRuns:   cfg.StepRuns,
		tx:         cfg.Tx,
		bus:        cfg.Bus,
		fireRunner: cfg.FireRunner,
		clock:      clk,
		logger:     logger,
	}, nil
}

func (a *appliers) inTx(ctx context.Context, fn func(context.Context) error) error {
	if a.tx != nil {
		return a.tx.InTx(ctx, fn)
	}
	return fn(ctx)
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

	err = a.inTx(ctx, func(txCtx context.Context) error {
		if err := a.routines.Put(txCtx, routineRow); err != nil {
			return err
		}
		for _, tr := range payload.Triggers {
			tr.AccountID = acct
			tr.RoutineID = routineRow.ID
			if err := a.triggers.Put(txCtx, tr); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		if a.workflows != nil {
			err = a.workflows.UpdateWorkflow(ctx, routineRow.ID, mode, payload.BriefingTemplate)
		}
		if err == nil && a.steps != nil {
			for _, st := range payload.Steps {
				st.AccountID = acct
				st.RoutineID = routineRow.ID
				if putErr := a.steps.Put(ctx, st); putErr != nil {
					err = putErr
					break
				}
			}
		}
		if err != nil {
			helper := &Handler{
				routines: a.routines,
				triggers: a.triggers,
				runs:     a.runs,
				steps:    a.steps,
				stepRuns: a.stepRuns,
			}
			_ = helper.deleteProdcapChildren(ctx, routineRow.ID)
			_ = a.inTx(ctx, func(txCtx context.Context) error {
				_ = helper.deleteRoutineStoreChildren(txCtx, routineRow.ID)
				return a.routines.Delete(txCtx, routineRow.ID)
			})
		}
	}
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

	err = a.inTx(ctx, func(txCtx context.Context) error {
		if payload.BaseVersion > 0 {
			if vr, ok := a.routines.(ports.VersionedRepo[storeroutines.Routine]); ok {
				if err := vr.PutIfVersion(txCtx, routineRow, payload.BaseVersion); err != nil {
					return err
				}
			} else if err := a.routines.Put(txCtx, routineRow); err != nil {
				return err
			}
		} else if err := a.routines.Put(txCtx, routineRow); err != nil {
			return err
		}

		if payload.Triggers != nil {
			if err := a.replaceTriggers(txCtx, acct, routineRow.ID, payload.Triggers); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		if a.workflows != nil {
			err = a.workflows.UpdateWorkflow(ctx, routineRow.ID, mode, payload.BriefingTemplate)
		}
		if err == nil && a.steps != nil && (payload.Steps != nil || mode == portprodcap.WorkflowModeSingle) {
			err = a.replaceSteps(ctx, acct, routineRow.ID, payload.Steps)
		}
	}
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

	helper := &Handler{
		routines: a.routines,
		triggers: a.triggers,
		runs:     a.runs,
		steps:    a.steps,
		stepRuns: a.stepRuns,
	}
	err = helper.deleteProdcapChildren(ctx, payload.RoutineID)
	if err == nil {
		err = a.inTx(ctx, func(txCtx context.Context) error {
			if err := helper.deleteRoutineStoreChildren(txCtx, payload.RoutineID); err != nil {
				return err
			}
			if err := a.routines.Delete(txCtx, payload.RoutineID); err != nil && !errors.Is(err, ports.ErrNotFound) {
				return err
			}
			return nil
		})
	}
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
		a.log(ctx, acct, payload.BotID, "", "apply_fire_duplicate")
		ack, _ := json.Marshal(map[string]any{"fire_id": payload.FireID, "duplicate": true})
		return ports.CommandResult{Data: ack}, nil
	}

	if a.fireRunner != nil {
		if err := a.fireRunner.RunFire(ctx, payload); err != nil {
			runRow.Status = string(fire.StatusFailed)
			_ = a.runs.Put(ctx, runRow)
			a.log(ctx, acct, payload.BotID, "", "apply_fire_run_error")
			return ports.CommandResult{}, err
		}
	}

	runRow.Status = string(fire.StatusDone)
	if err := a.runs.Put(ctx, runRow); err != nil {
		a.log(ctx, acct, payload.BotID, "", "apply_fire_update_error")
		return ports.CommandResult{}, err
	}

	a.log(ctx, acct, payload.BotID, "", "apply_fire_ok")
	ack, _ := json.Marshal(map[string]any{"fire_id": payload.FireID, "status": runRow.Status})
	return ports.CommandResult{Data: ack}, nil
}

func (a *appliers) replaceTriggers(ctx context.Context, acct, routineID string, next []storeroutines.RoutineTrigger) error {
	helper := &Handler{triggers: a.triggers}
	existing, err := helper.listRoutineTriggers(ctx, routineID)
	if err != nil {
		return err
	}
	for _, old := range existing {
		if err := a.triggers.Delete(ctx, old.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
			return err
		}
	}
	for _, tr := range next {
		tr.AccountID = acct
		tr.RoutineID = routineID
		if err := a.triggers.Put(ctx, tr); err != nil {
			return err
		}
	}
	return nil
}

func (a *appliers) replaceSteps(ctx context.Context, acct, routineID string, next []prodcapstore.RoutineStep) error {
	helper := &Handler{steps: a.steps}
	existing, err := helper.listRoutineSteps(ctx, routineID)
	if err != nil {
		return err
	}
	for _, old := range existing {
		if err := a.steps.Delete(ctx, old.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
			return err
		}
	}
	for _, st := range next {
		st.AccountID = acct
		st.RoutineID = routineID
		if err := a.steps.Put(ctx, st); err != nil {
			return err
		}
	}
	return nil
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
