package ports

import (
	"context"
	"time"
)

// KnowledgeLayer partitions self-learning knowledge entries into explicit
// scopes (docs/spec/DOMAIN-FLOWS.md F13 and D-043).
type KnowledgeLayer string

const (
	// KnowledgeLayerAgent scopes entries to a single bot (scope_id = bot_id).
	KnowledgeLayerAgent KnowledgeLayer = "agent_knowledge"
	// KnowledgeLayerTask scopes entries to a routine, skill, or task key.
	KnowledgeLayerTask KnowledgeLayer = "task_knowledge"
	// KnowledgeLayerGlobal scopes entries org-wide across an account
	// (scope_id = account_id).
	KnowledgeLayerGlobal KnowledgeLayer = "global_knowledge"
)

// Valid reports whether l is one of the three defined knowledge layers.
func (l KnowledgeLayer) Valid() bool {
	switch l {
	case KnowledgeLayerAgent, KnowledgeLayerTask, KnowledgeLayerGlobal:
		return true
	default:
		return false
	}
}

// KnowledgeStatus tracks the approval and lifecycle state of a knowledge entry.
type KnowledgeStatus string

const (
	// KnowledgeStatusActive marks an approved entry loaded into context assembly.
	KnowledgeStatusActive KnowledgeStatus = "active"
	// KnowledgeStatusProposed marks an agent-authored proposal awaiting admin review.
	KnowledgeStatusProposed KnowledgeStatus = "proposed"
	// KnowledgeStatusRejected marks a proposal declined by an admin.
	KnowledgeStatusRejected KnowledgeStatus = "rejected"
	// KnowledgeStatusArchived marks a retired entry excluded from active context.
	KnowledgeStatusArchived KnowledgeStatus = "archived"
)

// Valid reports whether s is a valid KnowledgeStatus.
func (s KnowledgeStatus) Valid() bool {
	switch s {
	case KnowledgeStatusActive, KnowledgeStatusProposed, KnowledgeStatusRejected, KnowledgeStatusArchived:
		return true
	default:
		return false
	}
}

// KnowledgeEntry represents one row of `knowledge_entries` (0009_capabilities.sql
// and bot/0002_capabilities.sql).
type KnowledgeEntry struct {
	ID          string          `json:"id"`
	AccountID   string          `json:"account_id"`
	Layer       KnowledgeLayer  `json:"layer"`
	ScopeID     string          `json:"scope_id"`
	Key         string          `json:"key"`
	Title       string          `json:"title"`
	Content     string          `json:"content"`
	Status      KnowledgeStatus `json:"status"`
	Rev         int64           `json:"rev"`
	SourceRunID *string         `json:"source_run_id,omitempty"`
	SourceBotID *string         `json:"source_bot_id,omitempty"`
	UpdatedBy   string          `json:"updated_by"`
	ApprovedBy  *string         `json:"approved_by,omitempty"`
	UpdatedAt   time.Time       `json:"updated_at"`
	CreatedAt   time.Time       `json:"created_at"`
}

// KnowledgeRevision represents one append-only revision row of
// `knowledge_revisions` (0009_capabilities.sql and bot/0002_capabilities.sql).
type KnowledgeRevision struct {
	ID        string         `json:"id"`
	AccountID string         `json:"account_id"`
	EntryID   string         `json:"entry_id"`
	Layer     KnowledgeLayer `json:"layer"`
	ScopeID   string         `json:"scope_id"`
	Key       string         `json:"key"`
	Rev       int64          `json:"rev"`
	Before    *string        `json:"before,omitempty"`
	After     string         `json:"after"`
	Summary   string         `json:"summary"`
	RunID     *string        `json:"run_id,omitempty"`
	Actor     string         `json:"actor"`
	CreatedAt time.Time      `json:"created_at"`
}

// KnowledgeRepo manages multi-layer agent self-learning entries and revisions
// strictly scoped to the caller's account via RequireAccount(ctx) (D-043).
type KnowledgeRepo interface {
	ListByLayer(ctx context.Context, layer KnowledgeLayer, scopeID string, opts ListOpts) (Page[KnowledgeEntry], error)
	Get(ctx context.Context, id string) (KnowledgeEntry, error)
	GetByKey(ctx context.Context, layer KnowledgeLayer, scopeID, key string) (KnowledgeEntry, error)
	PutIfRev(ctx context.Context, entry KnowledgeEntry, baseRev int64, rev KnowledgeRevision) (KnowledgeEntry, error)
	Propose(ctx context.Context, entry KnowledgeEntry, rev KnowledgeRevision) (KnowledgeEntry, error)
	ApproveProposal(ctx context.Context, id string, approverID string, expectedRev int64) (KnowledgeEntry, error)
	RejectProposal(ctx context.Context, id string, approverID string, expectedRev int64, reason string) (KnowledgeEntry, error)
	Promote(ctx context.Context, id string, targetLayer KnowledgeLayer, targetScopeID string, actor string) (KnowledgeEntry, error)
	ListRevisions(ctx context.Context, entryID string, opts ListOpts) (Page[KnowledgeRevision], error)
	Undo(ctx context.Context, entryID string, targetRev int64, actor string) (KnowledgeEntry, error)
	Delete(ctx context.Context, id string) error
}
