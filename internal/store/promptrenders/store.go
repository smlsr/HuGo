package promptrenders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/internal/agent/pipeline"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/assemble"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect names the underlying SQL engine.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

// Option customizes a Store.
type Option func(*Store)

// WithClock overrides the Store clock.
func WithClock(clk ports.Clock) Option {
	return func(s *Store) {
		if clk != nil {
			s.clock = clk
		}
	}
}

// Store persists per-run prompt_renders rows and reads/updates runs.prompt_pack_sha
// and runs.pipeline_trace with strict tenant isolation.
type Store struct {
	db      *gorm.DB
	dialect Dialect
	clock   ports.Clock
}

// NewFromGORM creates a prompt_renders Store over an existing GORM DB.
func NewFromGORM(db *gorm.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, errors.New("promptrenders: db is required")
	}
	if dialect == "" {
		dialect = DialectSQLite
	}
	s := &Store{
		db:      db,
		dialect: dialect,
		clock:   ports.RealClock{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// AutoMigrate ensures the `prompt_renders` table exists in SQLite/dev tests.
func (s *Store) AutoMigrate(ctx context.Context) error {
	if s.dialect == DialectSQLite {
		return s.db.WithContext(ctx).Exec(`CREATE TABLE IF NOT EXISTS prompt_renders (
			run_id TEXT NOT NULL,
			account_id TEXT NOT NULL,
			slot_id TEXT NOT NULL,
			placement TEXT NOT NULL,
			layers TEXT NOT NULL DEFAULT '[]',
			sha256 TEXT NOT NULL,
			bytes INTEGER NOT NULL,
			estimated_tokens INTEGER NOT NULL DEFAULT 0,
			truncated INTEGER NOT NULL DEFAULT 0,
			redactions INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL,
			PRIMARY KEY (run_id, slot_id)
		)`).Error
	}
	return s.db.WithContext(ctx).AutoMigrate(&PromptRender{})
}

// RecordPack persists all rendered slot metadata (never raw text/fenced
// payloads) into `prompt_renders` and updates `runs.prompt_pack_sha` and
// `runs.pipeline_trace` (when the runs table has those columns) in one tx.
func (s *Store) RecordPack(ctx context.Context, runID string, pack assemble.PromptPack, traces []pipeline.StageTrace) error {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fmt.Errorf("%w: run_id is required", ports.ErrInvalidInput)
	}
	now := pack.RenderedAt
	if now.IsZero() {
		now = s.clock.Now().UTC()
	}

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, b := range pack.Blocks {
			layers := make([]LayerMeta, len(b.Layers))
			for i, l := range b.Layers {
				layers[i] = LayerMeta{
					Level:      l.ScopeKind,
					OverrideID: l.OverrideID,
					Version:    l.Version,
					Mode:       l.Mode,
				}
			}
			layersJSON, err := json.Marshal(layers)
			if err != nil {
				return err
			}
			row := PromptRender{
				RunID:           runID,
				AccountID:       accountID,
				SlotID:          b.SlotID,
				Placement:       string(b.Placement),
				Layers:          string(layersJSON),
				SHA256:          b.Checksum,
				Bytes:           b.Bytes,
				EstimatedTokens: b.EstimatedTokens,
				Truncated:       b.Truncated,
				Redactions:      b.Redactions,
				CreatedAt:       now,
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "run_id"}, {Name: "slot_id"}},
				UpdateAll: true,
			}).Create(&row).Error; err != nil {
				return err
			}
		}

		// Best-effort update of runs.prompt_pack_sha and runs.pipeline_trace if runs table exists.
		if s.hasRunsColumn(tx, "prompt_pack_sha") {
			updates := map[string]any{"prompt_pack_sha": pack.PackSHA}
			if len(traces) > 0 && s.hasRunsColumn(tx, "pipeline_trace") {
				if raw, err := json.Marshal(traces); err == nil {
					updates["pipeline_trace"] = string(raw)
				}
			}
			if err := tx.Table("runs").
				Where("id = ? AND account_id = ?", runID, accountID).
				Updates(updates).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// GetRunPack returns the tenant-scoped PromptRender rows and run summary for
// runID. Returns ports.ErrNotFound when the run belongs to another tenant or
// has no recorded prompt renders.
func (s *Store) GetRunPack(ctx context.Context, runID string) (RunPackSummary, []PromptRender, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return RunPackSummary{}, nil, err
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return RunPackSummary{}, nil, ports.ErrNotFound
	}

	var summary RunPackSummary
	summary.RunID = runID
	summary.AccountID = accountID
	foundRun := false

	if s.hasRunsTable(s.db.WithContext(ctx)) {
		var row struct {
			ID            string    `gorm:"column:id"`
			AccountID     string    `gorm:"column:account_id"`
			BotID         string    `gorm:"column:bot_id"`
			PromptPackSHA *string   `gorm:"column:prompt_pack_sha"`
			PipelineTrace *string   `gorm:"column:pipeline_trace"`
			StartedAt     time.Time `gorm:"column:started_at"`
			CreatedAt     time.Time `gorm:"column:created_at"`
		}
		cols := "id, account_id, bot_id"
		if s.hasRunsColumn(s.db.WithContext(ctx), "started_at") {
			cols += ", started_at"
		} else if s.hasRunsColumn(s.db.WithContext(ctx), "created_at") {
			cols += ", created_at"
		}
		if s.hasRunsColumn(s.db.WithContext(ctx), "prompt_pack_sha") {
			cols += ", prompt_pack_sha"
		}
		if s.hasRunsColumn(s.db.WithContext(ctx), "pipeline_trace") {
			cols += ", pipeline_trace"
		}
		res := s.db.WithContext(ctx).Table("runs").Select(cols).
			Where("id = ? AND account_id = ?", runID, accountID).
			Take(&row)
		if res.Error == nil {
			foundRun = true
			summary.BotID = row.BotID
			if !row.StartedAt.IsZero() {
				summary.CreatedAt = row.StartedAt
			} else {
				summary.CreatedAt = row.CreatedAt
			}
			if row.PromptPackSHA != nil {
				summary.PromptPackSHA = *row.PromptPackSHA
			}
			if row.PipelineTrace != nil {
				summary.PipelineTrace = *row.PipelineTrace
			}
		} else if !errors.Is(res.Error, gorm.ErrRecordNotFound) {
			return RunPackSummary{}, nil, res.Error
		}
	}

	var renders []PromptRender
	if err := s.db.WithContext(ctx).
		Where("run_id = ? AND account_id = ?", runID, accountID).
		Order("slot_id ASC").
		Find(&renders).Error; err != nil {
		return RunPackSummary{}, nil, err
	}

	if !foundRun && len(renders) == 0 {
		return RunPackSummary{}, nil, ports.ErrNotFound
	}
	if summary.CreatedAt.IsZero() && len(renders) > 0 {
		summary.CreatedAt = renders[0].CreatedAt
	}
	return summary, renders, nil
}

func (s *Store) hasRunsTable(tx *gorm.DB) bool {
	if s.dialect == DialectSQLite {
		var c int64
		if err := tx.Raw("SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name='runs'").Scan(&c).Error; err != nil {
			return false
		}
		return c > 0
	}
	return tx.Migrator().HasTable("runs")
}

func (s *Store) hasRunsColumn(tx *gorm.DB, col string) bool {
	if !s.hasRunsTable(tx) {
		return false
	}
	if s.dialect == DialectSQLite {
		var rows []struct {
			Name string `gorm:"column:name"`
		}
		if err := tx.Raw("PRAGMA table_info(runs)").Scan(&rows).Error; err != nil {
			return false
		}
		for _, r := range rows {
			if strings.EqualFold(r.Name, col) {
				return true
			}
		}
		return false
	}
	return tx.Migrator().HasColumn("runs", col)
}
