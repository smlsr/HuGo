package modelselect

import (
	"context"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// ModelSelector resolves a ModelSelection (cloud, profile, or manual) under
// the caller's EffectiveModelPolicy, optionally stages cloud prompts in
// StagedPromptStore (never staging local:* targets), and records a non-content
// SelectionReceipt (D-065..D-068).
//
// Implementations MUST enforce ports.RequireAccount(ctx) and never log prompt
// content or secrets.
type ModelSelector interface {
	// SelectAndStage resolves the target model and reasoning effort for req,
	// mints a conversation_id when omitted, conditionally stages the prompt
	// payload for cloud:* targets when req.StagePrompt is true, and persists a
	// non-content SelectionReceipt.
	SelectAndStage(ctx context.Context, req SelectRequest) (SelectDecision, error)

	// TestProfile performs a dry-run classification of a stored or inline
	// natural-language profile against req.SamplePrompt without staging any
	// prompt payload or persisting a SelectionReceipt.
	TestProfile(ctx context.Context, req TestProfileRequest) (SelectDecision, error)
}

// StagedPromptStore manages short-TTL encrypted cloud prompt payloads keyed by
// (account_id, selection_id) for F22 two-step zero-reupload execution (D-067).
//
// Implementations MUST:
//   - Resolve account_id via ports.RequireAccount(ctx).
//   - Reject payloads exceeding the configured byte cap with ErrStagePayloadTooLarge.
//   - Guarantee atomic single-use Consume verifying (account_id, conversation_id,
//     actor_user_id, selection_id) BEFORE deleting the entry so a mismatched
//     caller fails closed without burning the legitimate caller's entry.
//   - Never emit plaintext prompt bytes in logs or error strings.
type StagedPromptStore interface {
	// Put stores entry for ttl (defaulting/clamping per D-067) and returns the
	// effective UTC expiration timestamp.
	Put(ctx context.Context, entry StagedPrompt, ttl time.Duration) (time.Time, error)

	// Consume atomically verifies the caller binding in req against the stored
	// entry and returns + deletes it on the single winning call.
	Consume(ctx context.Context, req StageConsumeRequest) (StagedPrompt, error)

	// Evict immediately removes the staged entry for selectionID within the
	// caller's account. Evict is idempotent and never affects other tenants.
	Evict(ctx context.Context, selectionID string) error
}

// ModelProfileRepo persists tenant-scoped natural-language routing profiles
// (model_profiles) with optimistic version concurrency (ports.ErrConflict) and
// locked-profile deletion protection (ErrProfileInUse).
type ModelProfileRepo interface {
	ports.VersionedRepo[ModelProfile]

	// GetBySlug retrieves an active (non-deleted) profile by its natural key
	// (scope, botID, ownerUserID, slug) within the caller's account.
	GetBySlug(ctx context.Context, scope ProfileScope, botID, ownerUserID, slug string) (ModelProfile, error)

	// ListVisible returns active profiles visible to actorUserID for optional
	// botID (account profiles, bot profiles for botID when non-empty, and user
	// profiles owned by actorUserID) in deterministic ID order.
	ListVisible(ctx context.Context, actorUserID, botID string) ([]ModelProfile, error)
}

// AccountModelPolicyRepo persists tenant-scoped account, role, and bot model
// governance policies (account_model_policies) and resolves strictest-wins
// effective policies (D-068).
type AccountModelPolicyRepo interface {
	ports.VersionedRepo[AccountModelPolicy]

	// GetAccountDefault returns the account-wide default policy (bot_id="" and
	// role_name="") for the caller's account, or ports.ErrNotFound when unset.
	GetAccountDefault(ctx context.Context) (AccountModelPolicy, error)

	// GetByScope returns the policy row matching exact (botID, roleName) for
	// the caller's account, or ports.ErrNotFound when unset.
	GetByScope(ctx context.Context, botID, roleName string) (AccountModelPolicy, error)

	// ResolveEffectivePolicy computes the strictest-wins intersection of the
	// account default, role override, bot override, and bot+role override for
	// the caller's account. Returns an unrestricted default when no rows exist.
	ResolveEffectivePolicy(ctx context.Context, botID, roleName string) (EffectiveModelPolicy, error)

	// IsProfileLocked reports whether profileID is currently referenced as
	// locked_profile_id by any policy row in the caller's account.
	IsProfileLocked(ctx context.Context, profileID string) (bool, error)
}

// SelectionReceiptRepo persists non-content decision receipts
// (model_selection_receipts) scoped to the caller's account.
type SelectionReceiptRepo interface {
	// Put stores a new non-content SelectionReceipt for the caller's account.
	Put(ctx context.Context, receipt SelectionReceipt) error

	// Get returns the SelectionReceipt for selectionID in the caller's account,
	// or ports.ErrNotFound when absent or owned by another tenant.
	Get(ctx context.Context, selectionID string) (SelectionReceipt, error)

	// AttachRun links runID to an existing SelectionReceipt in the caller's
	// account. Re-attaching the same runID is idempotent; attaching a different
	// runID to an already-attached receipt returns ports.ErrConflict.
	AttachRun(ctx context.Context, selectionID, runID string) error
}
