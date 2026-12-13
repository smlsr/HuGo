// Package promptrenders persists per-run prompt pack metadata (`prompt_renders`,
// `runs.prompt_pack_sha`, `runs.pipeline_trace`) for Postgres and SQLite
// (migrations 0023_prompt_registry.sql & bot/0008_prompt_registry.sql).
//
// Invariant: raw rendered text and fenced untrusted payloads are NEVER persisted
// in prompt_renders — only slot ID, placement, layer provenance, SHA-256
// checksum, byte count, estimated tokens, truncation flag, and redaction count.
package promptrenders

import (
	"encoding/json"
	"time"
)

// PromptRender maps to table `prompt_renders` (PRIMARY KEY (run_id, slot_id)).
type PromptRender struct {
	RunID           string    `gorm:"column:run_id;primaryKey;size:26"`
	AccountID       string    `gorm:"column:account_id;not null;size:26"`
	SlotID          string    `gorm:"column:slot_id;primaryKey;type:text"`
	Placement       string    `gorm:"column:placement;not null;type:text"`
	Layers          string    `gorm:"column:layers;not null;default:'[]'"`
	SHA256          string    `gorm:"column:sha256;not null;type:text"`
	Bytes           int       `gorm:"column:bytes;not null"`
	EstimatedTokens int       `gorm:"column:estimated_tokens;not null;default:0"`
	Truncated       bool      `gorm:"column:truncated;not null;default:false"`
	Redactions      int       `gorm:"column:redactions;not null;default:0"`
	CreatedAt       time.Time `gorm:"column:created_at;not null"`
}

// TableName returns the canonical SQL table name.
func (PromptRender) TableName() string { return "prompt_renders" }

// LayerMeta is one entry serialized in PromptRender.Layers JSON.
type LayerMeta struct {
	Level      string `json:"level"`
	OverrideID string `json:"override_id"`
	Version    int64  `json:"version,omitempty"`
	Mode       string `json:"mode"`
	Checksum   string `json:"checksum,omitempty"`
}

// LayersSlice unmarshals r.Layers into LayerMeta entries.
func (r PromptRender) LayersSlice() []LayerMeta {
	if r.Layers == "" {
		return nil
	}
	var out []LayerMeta
	_ = json.Unmarshal([]byte(r.Layers), &out)
	return out
}

// RunPackSummary captures the run-level prompt pack metadata read from `runs`.
type RunPackSummary struct {
	RunID         string
	AccountID     string
	BotID         string
	PromptPackSHA string
	PipelineTrace string
	CreatedAt     time.Time
}
