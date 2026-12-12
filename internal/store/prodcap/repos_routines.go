package prodcap

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// --- 3. RoutineWorkflowRepo (tenant-scoped additive columns on routines) ---

// RoutineWorkflowRepo manages the CR-009 additive workflow_mode and
// briefing_template columns on routines within the caller's tenant.
type RoutineWorkflowRepo struct {
	store *Store
}

// Get retrieves workflow metadata for routineID within the caller's tenant.
func (r *RoutineWorkflowRepo) Get(ctx context.Context, routineID string) (RoutineWorkflow, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return RoutineWorkflow{}, err
	}
	if err := validateChar26("routine_id", routineID, true); err != nil {
		return RoutineWorkflow{}, ports.ErrNotFound
	}
	var row RoutineWorkflow
	err = r.store.dbFor(ctx).
		Select("id, account_id, bot_id, name, workflow_mode, briefing_template").
		Where("id = ? AND account_id = ?", routineID, acct).
		First(&row).Error
	if err != nil {
		return RoutineWorkflow{}, mapDBError(err)
	}
	return row, nil
}

// UpdateWorkflow updates workflow_mode and briefing_template on a routine owned
// by the caller's tenant, returning ports.ErrNotFound across tenants.
func (r *RoutineWorkflowRepo) UpdateWorkflow(ctx context.Context, routineID string, mode portprodcap.WorkflowMode, briefingTemplate *string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("routine_id", routineID, true); err != nil {
		return ports.ErrNotFound
	}
	if !mode.Valid() {
		return fmt.Errorf("%w: invalid workflow_mode %q", ports.ErrInvalidInput, mode)
	}
	res := r.store.dbFor(ctx).Table("routines").
		Where("id = ? AND account_id = ?", routineID, acct).
		Updates(map[string]any{
			"workflow_mode":     string(mode),
			"briefing_template": briefingTemplate,
		})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "routines", "update_workflow")
	return nil
}

// List lists routines' workflow metadata within the caller's tenant.
func (r *RoutineWorkflowRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[RoutineWorkflow], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[RoutineWorkflow]{}, err
	}
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[RoutineWorkflow]{}, err
	}
	q := r.store.dbFor(ctx).Model(&RoutineWorkflow{}).
		Select("id, account_id, bot_id, name, workflow_mode, briefing_template").
		Where("account_id = ?", acct)
	if v := opts.Filter["bot_id"]; v != "" {
		q = q.Where("bot_id = ?", v)
	}
	if v := opts.Filter["workflow_mode"]; v != "" {
		q = q.Where("workflow_mode = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []RoutineWorkflow
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[RoutineWorkflow]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[RoutineWorkflow]{Items: rows, NextCursor: next}, nil
}

// --- 4. RoutineStepRepo (tenant + bot, RLS: routine_steps) ---

// RoutineStepRepo manages tenant-scoped DAG routine steps.
type RoutineStepRepo struct {
	store *Store
}

var _ ports.Repo[RoutineStep] = (*RoutineStepRepo)(nil)

func (r *RoutineStepRepo) Get(ctx context.Context, id string) (RoutineStep, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return RoutineStep{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return RoutineStep{}, ports.ErrNotFound
	}
	var row RoutineStep
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return RoutineStep{}, mapDBError(err)
	}
	return row, nil
}

func (r *RoutineStepRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[RoutineStep], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[RoutineStep]{}, err
	}
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[RoutineStep]{}, err
	}
	q := r.store.dbFor(ctx).Model(&RoutineStep{}).Where("account_id = ?", acct)
	if v := opts.Filter["routine_id"]; v != "" {
		q = q.Where("routine_id = ?", v)
	}
	if v := opts.Filter["step_key"]; v != "" {
		q = q.Where("step_key = ?", v)
	}
	if v := opts.Filter["title"]; v != "" {
		q = q.Where("title = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []RoutineStep
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[RoutineStep]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[RoutineStep]{Items: rows, NextCursor: next}, nil
}

// ListByRoutine returns all steps for routineID within the caller's tenant ordered by step_order.
func (r *RoutineStepRepo) ListByRoutine(ctx context.Context, routineID string) ([]RoutineStep, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateChar26("routine_id", routineID, true); err != nil {
		return nil, err
	}
	var rows []RoutineStep
	if err := r.store.dbFor(ctx).
		Where("account_id = ? AND routine_id = ?", acct, routineID).
		Order("step_order ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

func (r *RoutineStepRepo) Put(ctx context.Context, v RoutineStep) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if v.ID == "" {
		v.ID = NewULID()
	}
	if err := validateChar26("id", v.ID, true); err != nil {
		return err
	}
	if err := validateChar26("routine_id", v.RoutineID, true); err != nil {
		return err
	}
	if strings.TrimSpace(v.StepKey) == "" || strings.TrimSpace(v.Title) == "" {
		return fmt.Errorf("%w: step_key and title are required", ports.ErrInvalidInput)
	}
	if v.TimeoutSec < 0 {
		return fmt.Errorf("%w: timeout_sec must be > 0", ports.ErrInvalidInput)
	}
	if v.TimeoutSec == 0 {
		v.TimeoutSec = 60
	}
	if !portprodcap.StepFailureAction(v.OnFailure).Valid() {
		return fmt.Errorf("%w: invalid on_failure %q", ports.ErrInvalidInput, v.OnFailure)
	}
	if v.DependsOn, err = normalizeJSON(v.DependsOn, "[]"); err != nil {
		return fmt.Errorf("%w: depends_on: %v", ports.ErrInvalidInput, err)
	}
	if v.ToolOrPrompt, err = normalizeJSON(v.ToolOrPrompt, "{}"); err != nil {
		return fmt.Errorf("%w: tool_or_prompt: %v", ports.ErrInvalidInput, err)
	}
	if v.RetryPolicy, err = normalizeJSON(v.RetryPolicy, "{}"); err != nil {
		return fmt.Errorf("%w: retry_policy: %v", ports.ErrInvalidInput, err)
	}
	v.AccountID = acct
	if v.CreatedAt.IsZero() {
		v.CreatedAt = r.store.now()
	} else {
		v.CreatedAt = normalizeTime(v.CreatedAt)
	}

	// Verify parent routine belongs to caller's tenant.
	var routineCount int64
	if err := r.store.dbFor(ctx).Table("routines").
		Where("id = ? AND account_id = ?", v.RoutineID, acct).
		Count(&routineCount).Error; err != nil {
		return mapDBError(err)
	}
	if routineCount == 0 {
		return ports.ErrNotFound
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"routine_id":     v.RoutineID,
			"step_key":       v.StepKey,
			"title":          v.Title,
			"step_order":     v.StepOrder,
			"depends_on":     v.DependsOn,
			"condition_cel":  v.ConditionCEL,
			"tool_or_prompt": v.ToolOrPrompt,
			"timeout_sec":    v.TimeoutSec,
			"retry_policy":   v.RetryPolicy,
			"on_failure":     v.OnFailure,
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "routine_steps.account_id = ?", Vars: []any{acct}},
			},
		},
	}).Create(&v)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: routine_step owned by another tenant", ports.ErrConflict)
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "routine_steps", "put")
	return nil
}

func (r *RoutineStepRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if err := tx.Where("account_id = ? AND step_id = ?", acct, id).Delete(&RoutineStepRun{}).Error; err != nil {
			return mapDBError(err)
		}
		res := tx.Where("id = ? AND account_id = ?", id, acct).Delete(&RoutineStep{})
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "routine_steps", "delete")
	return nil
}

// --- 5. RoutineStepRunRepo (tenant + bot, RLS: routine_step_runs) ---

// RoutineStepRunRepo manages tenant-scoped DAG step execution records.
type RoutineStepRunRepo struct {
	store *Store
}

var _ ports.Repo[RoutineStepRun] = (*RoutineStepRunRepo)(nil)

func (r *RoutineStepRunRepo) Get(ctx context.Context, id string) (RoutineStepRun, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return RoutineStepRun{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return RoutineStepRun{}, ports.ErrNotFound
	}
	var row RoutineStepRun
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return RoutineStepRun{}, mapDBError(err)
	}
	return row, nil
}

func (r *RoutineStepRunRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[RoutineStepRun], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[RoutineStepRun]{}, err
	}
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[RoutineStepRun]{}, err
	}
	q := r.store.dbFor(ctx).Model(&RoutineStepRun{}).Where("account_id = ?", acct)
	if v := opts.Filter["fire_id"]; v != "" {
		q = q.Where("fire_id = ?", v)
	}
	if v := opts.Filter["routine_id"]; v != "" {
		q = q.Where("routine_id = ?", v)
	}
	if v := opts.Filter["step_id"]; v != "" {
		q = q.Where("step_id = ?", v)
	}
	if v := opts.Filter["status"]; v != "" {
		q = q.Where("status = ?", v)
	}
	if v := opts.Filter["output_summary"]; v != "" {
		q = q.Where("output_summary = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []RoutineStepRun
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[RoutineStepRun]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[RoutineStepRun]{Items: rows, NextCursor: next}, nil
}

// ListByFire returns all step runs for fireID within the caller's tenant.
func (r *RoutineStepRunRepo) ListByFire(ctx context.Context, fireID string) ([]RoutineStepRun, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(fireID) == "" {
		return nil, fmt.Errorf("%w: fire_id is required", ports.ErrInvalidInput)
	}
	var rows []RoutineStepRun
	if err := r.store.dbFor(ctx).
		Where("account_id = ? AND fire_id = ?", acct, fireID).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

func (r *RoutineStepRunRepo) Put(ctx context.Context, v RoutineStepRun) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if v.ID == "" {
		v.ID = NewULID()
	}
	if err := validateChar26("id", v.ID, true); err != nil {
		return err
	}
	if strings.TrimSpace(v.FireID) == "" {
		return fmt.Errorf("%w: fire_id is required", ports.ErrInvalidInput)
	}
	if err := validateChar26("routine_id", v.RoutineID, true); err != nil {
		return err
	}
	if err := validateChar26("step_id", v.StepID, true); err != nil {
		return err
	}
	if !portprodcap.StepRunStatus(v.Status).Valid() {
		return fmt.Errorf("%w: invalid step run status %q", ports.ErrInvalidInput, v.Status)
	}
	if v.Attempt < 0 {
		return fmt.Errorf("%w: attempt must be > 0", ports.ErrInvalidInput)
	}
	if v.Attempt == 0 {
		v.Attempt = 1
	}
	v.AccountID = acct
	v.StartedAt = normalizeTimePtr(v.StartedAt)
	v.FinishedAt = normalizeTimePtr(v.FinishedAt)

	// Verify step_id belongs to caller's tenant (and same routine).
	var stepCount int64
	if err := r.store.dbFor(ctx).Table("routine_steps").
		Where("id = ? AND account_id = ? AND routine_id = ?", v.StepID, acct, v.RoutineID).
		Count(&stepCount).Error; err != nil {
		return mapDBError(err)
	}
	if stepCount == 0 {
		return ports.ErrNotFound
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"fire_id":         v.FireID,
			"routine_id":      v.RoutineID,
			"step_id":         v.StepID,
			"status":          v.Status,
			"attempt":         v.Attempt,
			"output_blob_sha": v.OutputBlobSHA,
			"output_summary":  v.OutputSummary,
			"error_code":      v.ErrorCode,
			"started_at":      v.StartedAt,
			"finished_at":     v.FinishedAt,
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "routine_step_runs.account_id = ?", Vars: []any{acct}},
			},
		},
	}).Create(&v)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: routine_step_run owned by another tenant", ports.ErrConflict)
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "routine_step_runs", "put")
	return nil
}

func (r *RoutineStepRunRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&RoutineStepRun{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "routine_step_runs", "delete")
	return nil
}
