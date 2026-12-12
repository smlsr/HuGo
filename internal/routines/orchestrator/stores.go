package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// WorkflowMeta holds additive CR-009 routine workflow metadata.
type WorkflowMeta struct {
	RoutineID        string
	AccountID        string
	BotID            string
	Name             string
	WorkflowMode     prodcap.WorkflowMode
	BriefingTemplate string
}

// WorkflowStore reads routine workflow metadata for a tenant.
type WorkflowStore interface {
	GetWorkflow(ctx context.Context, routineID string) (WorkflowMeta, error)
}

// StepStore reads persisted DAG routine_steps for a routine within the caller's tenant.
type StepStore interface {
	ListStepsByRoutine(ctx context.Context, routineID string) ([]prodcap.DAGStepSpec, error)
}

// StepRunStore persists and queries tenant-scoped routine_step_runs records.
type StepRunStore interface {
	PutStepRun(ctx context.Context, rec prodcap.StepRunRecord) error
	ListStepRunsByFire(ctx context.Context, routineID, fireID string) ([]prodcap.StepRunRecord, error)
}

// GormWorkflowStore adapts *storeprodcap.RoutineWorkflowRepo to WorkflowStore.
type GormWorkflowStore struct {
	repo *storeprodcap.RoutineWorkflowRepo
}

var _ WorkflowStore = (*GormWorkflowStore)(nil)

// NewGormWorkflowStore constructs a WorkflowStore over repo.
func NewGormWorkflowStore(repo *storeprodcap.RoutineWorkflowRepo) *GormWorkflowStore {
	return &GormWorkflowStore{repo: repo}
}

// GetWorkflow retrieves tenant-scoped workflow metadata for routineID.
func (s *GormWorkflowStore) GetWorkflow(ctx context.Context, routineID string) (WorkflowMeta, error) {
	if s == nil || s.repo == nil {
		return WorkflowMeta{}, ports.ErrNotFound
	}
	row, err := s.repo.Get(ctx, routineID)
	if err != nil {
		return WorkflowMeta{}, err
	}
	var tmpl string
	if row.BriefingTemplate != nil {
		tmpl = *row.BriefingTemplate
	}
	return WorkflowMeta{
		RoutineID:        row.ID,
		AccountID:        row.AccountID,
		BotID:            row.BotID,
		Name:             row.Name,
		WorkflowMode:     prodcap.WorkflowMode(row.WorkflowMode),
		BriefingTemplate: tmpl,
	}, nil
}

// GormStepStore adapts *storeprodcap.RoutineStepRepo to StepStore.
type GormStepStore struct {
	repo *storeprodcap.RoutineStepRepo
}

var _ StepStore = (*GormStepStore)(nil)

// NewGormStepStore constructs a StepStore over repo.
func NewGormStepStore(repo *storeprodcap.RoutineStepRepo) *GormStepStore {
	return &GormStepStore{repo: repo}
}

// ListStepsByRoutine loads and decodes all persisted routine_steps for routineID.
func (s *GormStepStore) ListStepsByRoutine(ctx context.Context, routineID string) ([]prodcap.DAGStepSpec, error) {
	if s == nil || s.repo == nil {
		return nil, nil
	}
	rows, err := s.repo.ListByRoutine(ctx, routineID)
	if err != nil {
		return nil, err
	}
	out := make([]prodcap.DAGStepSpec, 0, len(rows))
	for _, row := range rows {
		spec, err := decodeRoutineStepModel(row)
		if err != nil {
			return nil, err
		}
		out = append(out, spec)
	}
	return out, nil
}

func decodeRoutineStepModel(row storeprodcap.RoutineStep) (prodcap.DAGStepSpec, error) {
	var deps []string
	if raw := strings.TrimSpace(string(row.DependsOn)); raw != "" {
		if err := json.Unmarshal([]byte(raw), &deps); err != nil {
			return prodcap.DAGStepSpec{}, fmt.Errorf("%w: decode depends_on for step %q: %v", ports.ErrInvalidInput, row.StepKey, err)
		}
	}
	var toolOrPrompt map[string]any
	if raw := strings.TrimSpace(string(row.ToolOrPrompt)); raw != "" {
		if err := json.Unmarshal([]byte(raw), &toolOrPrompt); err != nil {
			return prodcap.DAGStepSpec{}, fmt.Errorf("%w: decode tool_or_prompt for step %q: %v", ports.ErrInvalidInput, row.StepKey, err)
		}
	}
	var retryPolicy map[string]any
	if raw := strings.TrimSpace(string(row.RetryPolicy)); raw != "" {
		if err := json.Unmarshal([]byte(raw), &retryPolicy); err != nil {
			return prodcap.DAGStepSpec{}, fmt.Errorf("%w: decode retry_policy for step %q: %v", ports.ErrInvalidInput, row.StepKey, err)
		}
	}
	var cond string
	if row.ConditionCEL != nil {
		cond = *row.ConditionCEL
	}
	return prodcap.DAGStepSpec{
		ID:           row.ID,
		StepKey:      row.StepKey,
		Title:        row.Title,
		StepOrder:    row.StepOrder,
		DependsOn:    deps,
		ConditionCEL: cond,
		ToolOrPrompt: toolOrPrompt,
		TimeoutSec:   row.TimeoutSec,
		RetryPolicy:  retryPolicy,
		OnFailure:    prodcap.StepFailureAction(row.OnFailure),
	}, nil
}

// GormStepRunStore adapts *storeprodcap.RoutineStepRunRepo (with optional
// *storeprodcap.RoutineStepRepo for StepKey lookup) to StepRunStore.
type GormStepRunStore struct {
	runRepo  *storeprodcap.RoutineStepRunRepo
	stepRepo *storeprodcap.RoutineStepRepo
}

var _ StepRunStore = (*GormStepRunStore)(nil)

// NewGormStepRunStore constructs a GormStepRunStore over runRepo and stepRepo.
func NewGormStepRunStore(runRepo *storeprodcap.RoutineStepRunRepo, stepRepo *storeprodcap.RoutineStepRepo) *GormStepRunStore {
	return &GormStepRunStore{runRepo: runRepo, stepRepo: stepRepo}
}

// PutStepRun upserts one tenant-scoped routine_step_runs row.
func (s *GormStepRunStore) PutStepRun(ctx context.Context, rec prodcap.StepRunRecord) error {
	if s == nil || s.runRepo == nil {
		return nil
	}
	model := storeprodcap.RoutineStepRun{
		ID:         rec.ID,
		AccountID:  rec.AccountID,
		FireID:     rec.FireID,
		RoutineID:  rec.RoutineID,
		StepID:     rec.StepID,
		Status:     string(rec.Status),
		Attempt:    rec.Attempt,
		StartedAt:  rec.StartedAt,
		FinishedAt: rec.FinishedAt,
	}
	if rec.OutputBlobSHA != "" {
		v := rec.OutputBlobSHA
		model.OutputBlobSHA = &v
	}
	if rec.OutputSummary != "" {
		v := rec.OutputSummary
		model.OutputSummary = &v
	}
	if rec.ErrorCode != "" {
		v := rec.ErrorCode
		model.ErrorCode = &v
	}
	return s.runRepo.Put(ctx, model)
}

// ListStepRunsByFire returns all step runs matching (account_id, routineID, fireID).
func (s *GormStepRunStore) ListStepRunsByFire(ctx context.Context, routineID, fireID string) ([]prodcap.StepRunRecord, error) {
	if s == nil || s.runRepo == nil {
		return nil, ports.ErrNotFound
	}
	rows, err := s.runRepo.ListByFire(ctx, fireID)
	if err != nil {
		return nil, err
	}
	keyByStepID := map[string]string{}
	if s.stepRepo != nil {
		if steps, stepErr := s.stepRepo.ListByRoutine(ctx, routineID); stepErr == nil {
			for _, st := range steps {
				keyByStepID[st.ID] = st.StepKey
			}
		}
	}
	out := make([]prodcap.StepRunRecord, 0, len(rows))
	for _, row := range rows {
		if row.RoutineID != routineID {
			continue
		}
		rec := prodcap.StepRunRecord{
			ID:         row.ID,
			AccountID:  row.AccountID,
			FireID:     row.FireID,
			RoutineID:  row.RoutineID,
			StepID:     row.StepID,
			StepKey:    keyByStepID[row.StepID],
			Status:     prodcap.StepRunStatus(row.Status),
			Attempt:    row.Attempt,
			StartedAt:  row.StartedAt,
			FinishedAt: row.FinishedAt,
		}
		if row.OutputBlobSHA != nil {
			rec.OutputBlobSHA = *row.OutputBlobSHA
		}
		if row.OutputSummary != nil {
			rec.OutputSummary = *row.OutputSummary
		}
		if row.ErrorCode != nil {
			rec.ErrorCode = *row.ErrorCode
		}
		out = append(out, rec)
	}
	if len(out) == 0 {
		return nil, ports.ErrNotFound
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StepKey != out[j].StepKey {
			return out[i].StepKey < out[j].StepKey
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// MemoryStepRunStore is a tenant-scoped, thread-safe in-memory StepRunStore
// used by default when no persistent GORM store is configured.
type MemoryStepRunStore struct {
	mu   sync.RWMutex
	runs map[string]map[string]prodcap.StepRunRecord // account|routine|fire -> step_id -> rec
}

var _ StepRunStore = (*MemoryStepRunStore)(nil)

// NewMemoryStepRunStore creates an empty MemoryStepRunStore.
func NewMemoryStepRunStore() *MemoryStepRunStore {
	return &MemoryStepRunStore{
		runs: make(map[string]map[string]prodcap.StepRunRecord),
	}
}

func memFireKey(accountID, routineID, fireID string) string {
	return accountID + "|" + routineID + "|" + fireID
}

// PutStepRun stores or updates rec scoped to the caller's tenant.
func (m *MemoryStepRunStore) PutStepRun(ctx context.Context, rec prodcap.StepRunRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	rec.AccountID = acct
	if rec.ID == "" {
		rec.ID = storeprodcap.NewULID()
	}
	key := memFireKey(acct, rec.RoutineID, rec.FireID)
	m.mu.Lock()
	defer m.mu.Unlock()
	bucket, ok := m.runs[key]
	if !ok {
		bucket = make(map[string]prodcap.StepRunRecord)
		m.runs[key] = bucket
	}
	cp := rec
	if rec.StartedAt != nil {
		t := *rec.StartedAt
		cp.StartedAt = &t
	}
	if rec.FinishedAt != nil {
		t := *rec.FinishedAt
		cp.FinishedAt = &t
	}
	bucket[rec.StepID] = cp
	return nil
}

// ListStepRunsByFire returns all step runs for (acct, routineID, fireID) or
// ports.ErrNotFound when absent or owned by another tenant.
func (m *MemoryStepRunStore) ListStepRunsByFire(ctx context.Context, routineID, fireID string) ([]prodcap.StepRunRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	key := memFireKey(acct, routineID, fireID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	bucket, ok := m.runs[key]
	if !ok || len(bucket) == 0 {
		return nil, ports.ErrNotFound
	}
	out := make([]prodcap.StepRunRecord, 0, len(bucket))
	for _, rec := range bucket {
		cp := rec
		if rec.StartedAt != nil {
			t := *rec.StartedAt
			cp.StartedAt = &t
		}
		if rec.FinishedAt != nil {
			t := *rec.FinishedAt
			cp.FinishedAt = &t
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StepKey != out[j].StepKey {
			return out[i].StepKey < out[j].StepKey
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Count returns the total number of stored step run rows across all fires.
func (m *MemoryStepRunStore) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	total := 0
	for _, bucket := range m.runs {
		total += len(bucket)
	}
	return total
}
