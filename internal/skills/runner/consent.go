package runner

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/policy/cards"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ConsentReason explains why a skill script invocation requires human confirmation
// on a digest-pinned POL-CARDS approval card.
type ConsentReason string

const (
	// ConsentReasonUnapproved indicates no active skill_script_approvals row matches
	// the script's exact SHA-256 digest and runtime.
	ConsentReasonUnapproved ConsentReason = "unapproved_script"
	// ConsentReasonDigestChanged indicates a prior approval existed for the script
	// path under a different SHA-256 digest or runtime and was invalidated.
	ConsentReasonDigestChanged ConsentReason = "digest_changed"
	// ConsentReasonTaintedRun indicates the active run ingested untrusted content
	// and must escalate to human confirmation even when the digest is approved.
	ConsentReasonTaintedRun ConsentReason = "tainted_run"
	// ConsentReasonPolicyAsk indicates policy.Decide returned PolicyOutcomeAsk
	// (for example, ask mode or a declared AlwaysAsks action kind).
	ConsentReasonPolicyAsk ConsentReason = "policy_ask"

	maxConversationGrants = 4096
)

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// DigestConsentStatus describes the state of digest-pinned consent for one
// (skill_id, script_path, runtime, script_sha256) tuple prior to prompting.
type DigestConsentStatus struct {
	Approved            bool
	DigestChanged       bool
	PreviousSHA256      string
	StaleRevoked        int
	Approval            *ports.SkillScriptApproval
	ConversationGranted bool
}

type conversationGrantKey struct {
	accountID      string
	conversationID string
	skillID        string
	scriptPath     string
	scriptSHA256   string
	runtime        ports.SkillScriptRuntime
}

type consentCardInput struct {
	AccountID      string
	BotID          string
	ConversationID string
	RunID          string
	CallID         string
	SkillID        string
	SkillName      string
	ScriptPath     string
	Runtime        ports.SkillScriptRuntime
	ScriptSHA256   string
	EffectiveKind  ports.ActionKind
	ActionKinds    []string
	SecretNames    []string
	Reason         ConsentReason
	PolicyDecision ports.PolicyDecision
	Tainted        bool
	ConsentStatus  DigestConsentStatus
}

// checkDigestConsent inspects skill_script_approvals for an active, unrevoked
// approval pinned to the exact (skillID, scriptPath, scriptSHA256, runtime)
// tuple. If active approvals exist for scriptPath under a different digest or
// runtime, they are automatically revoked so modified scripts always force a
// fresh digest-pinned human approval card.
func (r *Runner) checkDigestConsent(
	ctx context.Context,
	accountID, conversationID, skillID, scriptPath string,
	runtime ports.SkillScriptRuntime,
	scriptSHA256 string,
	tainted bool,
) (DigestConsentStatus, error) {
	if r.scriptApprovals == nil {
		return DigestConsentStatus{}, ErrApprovalRepoRequired
	}

	var status DigestConsentStatus

	existing, err := r.scriptApprovals.Lookup(ctx, skillID, scriptPath, scriptSHA256)
	switch {
	case err == nil:
		if existing.AccountID != "" && existing.AccountID != accountID {
			return DigestConsentStatus{}, ports.ErrNotFound
		}
		if existing.RevokedAt == nil && existing.Runtime == runtime {
			cp := existing
			status.Approved = true
			status.Approval = &cp
			return status, nil
		}
	case !errors.Is(err, ports.ErrNotFound):
		return DigestConsentStatus{}, fmt.Errorf("lookup script approval: %w", err)
	}

	// No exact active digest+runtime match: check for stale approvals on this
	// script path and revoke them so modified scripts invalidate prior consent.
	rows, listErr := r.scriptApprovals.ListBySkill(ctx, skillID)
	if listErr != nil && !errors.Is(listErr, ports.ErrNotFound) {
		return DigestConsentStatus{}, fmt.Errorf("list script approvals: %w", listErr)
	}

	now := r.now()
	var latestStaleTime time.Time
	for _, row := range rows {
		if row.AccountID != "" && row.AccountID != accountID {
			continue
		}
		if row.ScriptPath != scriptPath || row.RevokedAt != nil {
			continue
		}
		if row.ScriptSHA256 == scriptSHA256 && row.Runtime == runtime {
			// Defensive: if Lookup missed it due to timing, treat as approved.
			cp := row
			status.Approved = true
			status.Approval = &cp
			return status, nil
		}
		status.DigestChanged = true
		if status.PreviousSHA256 == "" || row.ApprovedAt.After(latestStaleTime) {
			status.PreviousSHA256 = row.ScriptSHA256
			latestStaleTime = row.ApprovedAt
		}
		if revokeErr := r.scriptApprovals.Revoke(ctx, row.ID, now); revokeErr != nil && !errors.Is(revokeErr, ports.ErrNotFound) {
			return DigestConsentStatus{}, fmt.Errorf("revoke stale script approval: %w", revokeErr)
		}
		status.StaleRevoked++
	}

	// Conversation-scoped grants remain valid only for the exact matching digest
	// and runtime, and never bypass taint escalation.
	if !tainted && conversationID != "" && r.hasConversationGrant(conversationGrantKey{
		accountID:      accountID,
		conversationID: conversationID,
		skillID:        skillID,
		scriptPath:     scriptPath,
		scriptSHA256:   scriptSHA256,
		runtime:        runtime,
	}) {
		status.Approved = true
		status.ConversationGranted = true
	}

	return status, nil
}

func resolveConsentReason(status DigestConsentStatus, tainted bool, polOutcome ports.PolicyOutcome) ConsentReason {
	if status.DigestChanged {
		return ConsentReasonDigestChanged
	}
	if !status.Approved {
		return ConsentReasonUnapproved
	}
	if tainted {
		return ConsentReasonTaintedRun
	}
	if polOutcome == ports.PolicyOutcomeAsk {
		return ConsentReasonPolicyAsk
	}
	return ConsentReasonPolicyAsk
}

func buildConsentApprovalRequest(in consentCardInput) ports.ApprovalRequest {
	actionKinds := normalizeSortedUnique(append([]string{string(ports.ActionKindExec)}, in.ActionKinds...))
	secretNames := normalizeSortedUnique(in.SecretNames)

	skillLabel := strings.TrimSpace(in.SkillName)
	if skillLabel == "" {
		skillLabel = in.SkillID
	}

	// Safe, secret-free arguments payload for the approval card (never includes
	// stdin, secret values, or untrusted raw arguments).
	safeArgs, _ := json.Marshal(map[string]string{
		"skill":         skillLabel,
		"skill_id":      in.SkillID,
		"script":        in.ScriptPath,
		"runtime":       string(in.Runtime),
		"script_sha256": in.ScriptSHA256,
	})

	meta := map[string]string{
		"skill":          skillLabel,
		"skill_id":       in.SkillID,
		"script_path":    in.ScriptPath,
		"runtime":        string(in.Runtime),
		"script_sha256":  in.ScriptSHA256,
		"action_kinds":   strings.Join(actionKinds, ","),
		"secrets":        strings.Join(secretNames, ","),
		"reason":         string(in.Reason),
		"tainted":        strconv.FormatBool(in.Tainted),
		"digest_changed": strconv.FormatBool(in.ConsentStatus.DigestChanged),
	}
	if in.ConsentStatus.PreviousSHA256 != "" {
		meta["previous_sha256"] = in.ConsentStatus.PreviousSHA256
	}

	decision := in.PolicyDecision
	decision.Outcome = ports.PolicyOutcomeAsk
	decision.Kind = in.EffectiveKind
	if decision.Reason == "" {
		decision.Reason = string(in.Reason)
	}
	if decision.Step == "" {
		switch in.Reason {
		case ConsentReasonTaintedRun:
			decision.Step = "taint"
		case ConsentReasonDigestChanged, ConsentReasonUnapproved:
			decision.Step = "skill_consent"
		default:
			decision.Step = "policy"
		}
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Run %s script %s from skill %s (sha256:%s)",
		in.Runtime, in.ScriptPath, skillLabel, shortDigest(in.ScriptSHA256))
	switch in.Reason {
	case ConsentReasonDigestChanged:
		sb.WriteString(" — script digest changed since previous approval")
	case ConsentReasonUnapproved:
		sb.WriteString(" — unapproved script digest")
	case ConsentReasonTaintedRun:
		sb.WriteString(" — run contains untrusted content")
	}
	if len(actionKinds) > 0 {
		fmt.Fprintf(&sb, "; action kinds: %s", strings.Join(actionKinds, ", "))
	}
	if len(secretNames) > 0 {
		fmt.Fprintf(&sb, "; declared secrets: %s", strings.Join(secretNames, ", "))
	}

	return ports.ApprovalRequest{
		AccountID:      in.AccountID,
		BotID:          in.BotID,
		ConversationID: in.ConversationID,
		RunID:          in.RunID,
		Call: ports.ToolCall{
			ID:        in.CallID,
			Name:      SkillRunScriptToolName,
			Arguments: safeArgs,
		},
		Decision: decision,
		Summary:  sb.String(),
		Metadata: meta,
	}
}

func (r *Runner) awaitDigestApproval(ctx context.Context, in consentCardInput) (ports.ApprovalAnswer, error) {
	if r.approvals == nil {
		return ports.ApprovalAnswer{}, ErrApprovalsRequired
	}

	apprReq := buildConsentApprovalRequest(in)
	ans, err := r.approvals.Await(ctx, apprReq)
	if err != nil {
		if errors.Is(err, cards.ErrUntrustedAnswer) {
			return ports.ApprovalAnswer{}, fmt.Errorf("%w: %v", ErrUntrustedApproval, err)
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ports.ApprovalAnswer{}, err
		}
		return ports.ApprovalAnswer{}, fmt.Errorf("%w: %v", ErrScriptDenied, err)
	}

	if isUntrustedAnswerer(ans.AnsweredBy) {
		return ports.ApprovalAnswer{}, fmt.Errorf("%w: approval answerer %q is not a human actor", ErrUntrustedApproval, ans.AnsweredBy)
	}
	if !ans.Allowed || (ans.Kind != "" && !ans.Kind.Allowed()) {
		return ans, fmt.Errorf("%w: human denied script execution", ErrScriptDenied)
	}

	approvedBy := strings.TrimSpace(ans.AnsweredBy)
	if approvedBy == "" {
		approvedBy = "person"
	}

	switch ans.Kind {
	case ports.ApprovalAllowAlways:
		if !in.ConsentStatus.Approved || in.ConsentStatus.ConversationGranted {
			if r.scriptApprovals == nil {
				return ans, ErrApprovalRepoRequired
			}
			approvedAt := ans.AnsweredAt.UTC()
			if approvedAt.IsZero() {
				approvedAt = r.now()
			}
			rec := ports.SkillScriptApproval{
				ID:           newULID(approvedAt),
				AccountID:    in.AccountID,
				SkillID:      in.SkillID,
				ScriptPath:   in.ScriptPath,
				ScriptSHA256: in.ScriptSHA256,
				Runtime:      in.Runtime,
				ApprovedBy:   approvedBy,
				ApprovedAt:   approvedAt,
			}
			if recErr := r.scriptApprovals.Record(ctx, rec); recErr != nil {
				return ans, fmt.Errorf("record digest-pinned script approval: %w", recErr)
			}
		}
	case ports.ApprovalAllowConversation:
		if in.ConversationID != "" {
			r.recordConversationGrant(conversationGrantKey{
				accountID:      in.AccountID,
				conversationID: in.ConversationID,
				skillID:        in.SkillID,
				scriptPath:     in.ScriptPath,
				scriptSHA256:   in.ScriptSHA256,
				runtime:        in.Runtime,
			})
		}
	case ports.ApprovalAllowOnce, "":
		// Permits only this single execution; never persists a reusable approval.
	}

	return ans, nil
}

func (r *Runner) hasConversationGrant(key conversationGrantKey) bool {
	r.convMu.RLock()
	defer r.convMu.RUnlock()
	_, ok := r.convGrants[key]
	return ok
}

func (r *Runner) recordConversationGrant(key conversationGrantKey) {
	r.convMu.Lock()
	defer r.convMu.Unlock()
	if r.convGrants == nil {
		r.convGrants = make(map[conversationGrantKey]struct{})
	}
	if _, exists := r.convGrants[key]; exists {
		return
	}
	if len(r.convOrder) >= maxConversationGrants {
		evict := r.convOrder[0]
		r.convOrder = r.convOrder[1:]
		delete(r.convGrants, evict)
	}
	r.convGrants[key] = struct{}{}
	r.convOrder = append(r.convOrder, key)
}

func isUntrustedAnswerer(answeredBy string) bool {
	low := strings.ToLower(strings.TrimSpace(answeredBy))
	if low == "" {
		return false
	}
	untrustedPrefixes := []string{
		"bot:",
		"mcp:",
		"page:",
		"web:",
		"email:",
		"file:",
		"webhook:",
		"routine:",
		"untrusted:",
		"sms:",
		"inter_agent:",
	}
	for _, prefix := range untrustedPrefixes {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return low == "untrusted" || low == "bot" || low == "mcp" || low == "page" || low == "email" || low == "file"
}

func normalizeSortedUnique(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

func shortDigest(sha string) string {
	trimmed := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(sha)), "sha256:")
	if len(trimmed) > 12 {
		return trimmed[:12]
	}
	return trimmed
}

// newULID generates a 26-character Crockford Base32 ULID matching HUGO's
// schema (`size:26` PK columns in skill_script_approvals).
func newULID(now time.Time) string {
	ms := uint64(max(0, now.UTC().UnixMilli()))
	var entropy [10]byte
	_, _ = rand.Read(entropy[:])

	var out [26]byte
	// 48-bit timestamp -> 10 base32 chars.
	out[0] = crockfordAlphabet[(ms>>45)&0x1F]
	out[1] = crockfordAlphabet[(ms>>40)&0x1F]
	out[2] = crockfordAlphabet[(ms>>35)&0x1F]
	out[3] = crockfordAlphabet[(ms>>30)&0x1F]
	out[4] = crockfordAlphabet[(ms>>25)&0x1F]
	out[5] = crockfordAlphabet[(ms>>20)&0x1F]
	out[6] = crockfordAlphabet[(ms>>15)&0x1F]
	out[7] = crockfordAlphabet[(ms>>10)&0x1F]
	out[8] = crockfordAlphabet[(ms>>5)&0x1F]
	out[9] = crockfordAlphabet[ms&0x1F]

	// 80-bit entropy -> 16 base32 chars (two 40-bit chunks of 5 bytes -> 8 chars).
	encode40 := func(dst []byte, src []byte) {
		v := uint64(src[0])<<32 | uint64(src[1])<<24 | uint64(src[2])<<16 | uint64(src[3])<<8 | uint64(src[4])
		for i := 7; i >= 0; i-- {
			dst[i] = crockfordAlphabet[v&0x1F]
			v >>= 5
		}
	}
	encode40(out[10:18], entropy[0:5])
	encode40(out[18:26], entropy[5:10])
	return string(out[:])
}
