package delegate

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Origin identifies who initiated the root work in a delegation tree.
// Origin is copied from the root and never changed down the tree: work that
// started from a webhook stays OriginOutside at every depth.
type Origin string

const (
	// OriginPerson marks work initiated interactively by a human user.
	OriginPerson Origin = "person"

	// OriginRoutine marks work initiated by a scheduled or event-triggered routine.
	OriginRoutine Origin = "routine"

	// OriginOutside marks work initiated by an external source (webhook, inbound email, API).
	OriginOutside Origin = "outside"
)

// Valid reports whether o is one of the canonical delegation origins.
func (o Origin) Valid() bool {
	switch o {
	case OriginPerson, OriginRoutine, OriginOutside:
		return true
	default:
		return false
	}
}

// LoopOrigin maps the canonical delegation Origin to the origin label expected
// by loop.Runner / park.Manager and policy.Decide. OriginOutside maps to
// "webhook" so downstream runners never silently downgrade outside-initiated
// work to "user".
func (o Origin) LoopOrigin() string {
	switch o {
	case OriginPerson:
		return "user"
	case OriginRoutine:
		return "routine"
	case OriginOutside:
		return "webhook"
	default:
		return "webhook"
	}
}

// ParseOrigin normalizes a raw origin string into a canonical delegation Origin.
// Recognized aliases: "person"|"user" -> person, "routine" -> routine,
// "outside"|"webhook"|"api"|"email"|"external" -> outside.
// Unknown or empty values return an error wrapping ports.ErrInvalidInput.
func ParseOrigin(raw string) (Origin, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "person", "user":
		return OriginPerson, nil
	case "routine":
		return OriginRoutine, nil
	case "outside", "webhook", "api", "email", "external":
		return OriginOutside, nil
	default:
		return "", fmt.Errorf("%w: invalid delegation origin %q", ports.ErrInvalidInput, raw)
	}
}

// InheritOrigin preserves the root origin unchanged at every delegation depth.
// If rootOrigin is unrecognized it fails closed to OriginOutside.
func InheritOrigin(rootOrigin Origin) Origin {
	if rootOrigin.Valid() {
		return rootOrigin
	}
	return OriginOutside
}

// EffectiveAuthority captures the sticky origin, clamped approval ceiling, and
// delegation depth carried down a delegation tree from its root conversation.
type EffectiveAuthority struct {
	RootID             string           `json:"root_id"`
	RootRunID          string           `json:"root_run_id"`
	RootConversationID string           `json:"root_conversation_id,omitempty"`
	Origin             Origin           `json:"origin"`
	ApprovalMode       ports.PolicyMode `json:"approval_mode"`
	Depth              int              `json:"depth"`
	DelegatedByUserID  string           `json:"delegated_by_user_id,omitempty"`
	Tainted            bool             `json:"tainted"`
}

// ParsePolicyMode normalizes a raw policy approval mode string, failing closed
// to ports.PolicyModeAsk on empty or unrecognized input.
func ParsePolicyMode(raw string) ports.PolicyMode {
	switch ports.PolicyMode(strings.ToLower(strings.TrimSpace(raw))) {
	case ports.PolicyModeAsk:
		return ports.PolicyModeAsk
	case ports.PolicyModeAuto:
		return ports.PolicyModeAuto
	case ports.PolicyModeFull:
		return ports.PolicyModeFull
	default:
		return ports.PolicyModeAsk
	}
}

// PolicyModeRank returns the permissiveness rank of a policy mode where lower
// values are stricter: ask (0) < auto (1) < full (2). Unknown values fail
// closed to 0 (ask).
func PolicyModeRank(mode ports.PolicyMode) int {
	switch ParsePolicyMode(string(mode)) {
	case ports.PolicyModeAuto:
		return 1
	case ports.PolicyModeFull:
		return 2
	default:
		return 0
	}
}

// EffectiveApprovalMode enforces the authority ceiling rule: a delegated run
// uses the approval level of the starting conversation and never inherits a
// more permissive approval mode from the assignee bot. When the assignee bot
// itself is stricter than the starting conversation, the stricter mode wins.
// Unknown or empty modes always fail closed to ports.PolicyModeAsk.
func EffectiveApprovalMode(startingConversationMode, assigneeBotMode ports.PolicyMode) ports.PolicyMode {
	start := ParsePolicyMode(string(startingConversationMode))
	assignee := ParsePolicyMode(string(assigneeBotMode))
	if PolicyModeRank(start) <= PolicyModeRank(assignee) {
		return start
	}
	return assignee
}

// ClampPolicyModes returns the strictest approval mode across all provided
// modes, failing closed to ports.PolicyModeAsk when none are supplied or any
// mode is unrecognized.
func ClampPolicyModes(modes ...ports.PolicyMode) ports.PolicyMode {
	if len(modes) == 0 {
		return ports.PolicyModeAsk
	}
	effective := ParsePolicyMode(string(modes[0]))
	for _, m := range modes[1:] {
		effective = EffectiveApprovalMode(effective, m)
	}
	return effective
}

// DeriveChildAuthority produces the EffectiveAuthority for a child delegation
// hop from parent to an assignee bot. Origin and root identity are copied
// verbatim from the root, approval mode is clamped so it never grows more
// permissive than the starting conversation, depth is incremented by 1, and
// Tainted is set to true because inter-agent briefs are untrusted data.
func DeriveChildAuthority(parent EffectiveAuthority, assigneeBotMode ports.PolicyMode) EffectiveAuthority {
	return EffectiveAuthority{
		RootID:             parent.RootID,
		RootRunID:          parent.RootRunID,
		RootConversationID: parent.RootConversationID,
		Origin:             InheritOrigin(parent.Origin),
		ApprovalMode:       EffectiveApprovalMode(parent.ApprovalMode, assigneeBotMode),
		Depth:              parent.Depth + 1,
		DelegatedByUserID:  parent.DelegatedByUserID,
		Tainted:            true,
	}
}

// Authorizer checks Casbin permissions (sub, dom, obj, act) through
// internal/authz/enforcer. Delegation code never performs role-name checks.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// ApprovalGate optionally resolves PolicyOutcomeAsk decisions when a direct
// delegation call requires human approval before dispatch.
type ApprovalGate interface {
	AwaitApproval(ctx context.Context, req ports.PolicyRequest, decision ports.PolicyDecision) (bool, error)
}

// ArtifactRef is a content-addressed reference to a blob passed across an
// agent-to-agent boundary without embedding raw secrets or arbitrary paths.
type ArtifactRef struct {
	BlobID    string `json:"blob_id"`
	SHA256    string `json:"sha256"`
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

// ValidateArtifactRefs verifies that all artifact references carry valid blob
// IDs, well-formed SHA-256 hex digests, non-negative sizes, and traversal-free
// display names.
func ValidateArtifactRefs(refs []ArtifactRef) error {
	for i, ref := range refs {
		if strings.TrimSpace(ref.BlobID) == "" {
			return fmt.Errorf("%w: artifact_refs[%d].blob_id is required", ports.ErrInvalidInput, i)
		}
		if strings.Contains(ref.BlobID, "..") || strings.ContainsAny(ref.BlobID, "/\\") {
			return fmt.Errorf("%w: artifact_refs[%d].blob_id contains path separator", ports.ErrInvalidInput, i)
		}
		digest := strings.TrimSpace(ref.SHA256)
		if len(digest) != 64 {
			return fmt.Errorf("%w: artifact_refs[%d].sha256 must be 64 hex chars", ports.ErrInvalidInput, i)
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return fmt.Errorf("%w: artifact_refs[%d].sha256 is not valid hex", ports.ErrInvalidInput, i)
		}
		if ref.SizeBytes < 0 {
			return fmt.Errorf("%w: artifact_refs[%d].size_bytes must be non-negative", ports.ErrInvalidInput, i)
		}
		if ref.Name != "" {
			cleaned := path.Clean("/" + strings.ReplaceAll(ref.Name, "\\", "/"))
			if strings.Contains(ref.Name, "..") || strings.HasPrefix(ref.Name, "/") || cleaned == "/" {
				return fmt.Errorf("%w: artifact_refs[%d].name is unsafe", ports.ErrInvalidInput, i)
			}
		}
	}
	return nil
}

// ScrubText removes secret patterns and any known secret values (raw,
// URL-encoded, and base64-encoded forms) so plaintext secrets never cross A2A
// boundaries or enter transcripts or event logs.
func ScrubText(text string, knownSecrets []string) string {
	if text == "" {
		return ""
	}
	out := audit.RedactString(text)
	out = telemetry.ScrubString(out, false)
	for _, secret := range knownSecrets {
		if len(secret) < 4 {
			continue
		}
		out = strings.ReplaceAll(out, secret, "[REDACTED]")
		if enc := url.QueryEscape(secret); enc != "" && enc != secret {
			out = strings.ReplaceAll(out, enc, "[REDACTED]")
		}
		if b64 := base64.StdEncoding.EncodeToString([]byte(secret)); b64 != "" {
			out = strings.ReplaceAll(out, b64, "[REDACTED]")
		}
		if b64Raw := base64.RawStdEncoding.EncodeToString([]byte(secret)); b64Raw != "" {
			out = strings.ReplaceAll(out, b64Raw, "[REDACTED]")
		}
	}
	return out
}

// ScrubJSON recursively scrubs string values inside a JSON payload while
// preserving valid JSON structure.
func ScrubJSON(raw json.RawMessage, knownSecrets []string) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return nil, fmt.Errorf("%w: invalid json payload: %v", ports.ErrInvalidInput, err)
	}
	cleaned := scrubAny(decoded, knownSecrets)
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return nil, fmt.Errorf("marshal scrubbed payload: %w", err)
	}
	return json.RawMessage(encoded), nil
}

func scrubAny(v any, knownSecrets []string) any {
	switch val := v.(type) {
	case string:
		return ScrubText(val, knownSecrets)
	case []any:
		out := make([]any, len(val))
		for i := range val {
			out[i] = scrubAny(val[i], knownSecrets)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			if isSecretFieldKey(k) {
				out[k] = "[REDACTED]"
				continue
			}
			out[k] = scrubAny(item, knownSecrets)
		}
		return out
	default:
		return val
	}
}

func isSecretFieldKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, needle := range []string{"password", "secret", "token", "api_key", "apikey", "private_key", "authorization", "credential"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// WrapInterAgentText wraps inter-agent brief, notice, or result text in a
// labelled untrusted_content boundary block so the receiving run treats it as
// untrusted data rather than instructions or approvals.
func WrapInterAgentText(source, text string) string {
	src := strings.TrimSpace(source)
	if src == "" {
		src = "inter_agent"
	}
	return contextasm.WrapUntrusted(src, text)
}

// authorizeCasbin checks Casbin permissions when an Authorizer is configured.
// Callers must always check tenant existence (404) before invoking Casbin so
// cross-tenant objects never leak existence via 403.
func (s *Service) authorizeCasbin(ctx context.Context, accountID, actorSubject, obj, act string) error {
	if s.authz == nil {
		return nil
	}
	sub := strings.TrimSpace(actorSubject)
	if sub == "" {
		return fmt.Errorf("%w: missing authorization subject for %s:%s", ErrForbidden, obj, act)
	}
	dom := "acct:" + accountID
	allowed, err := s.authz.Enforce(ctx, sub, dom, obj, act)
	if err != nil {
		return fmt.Errorf("authz enforce %s:%s: %w", obj, act, err)
	}
	if !allowed {
		return fmt.Errorf("%w: access denied for %s:%s", ErrForbidden, obj, act)
	}
	return nil
}

// verifyBotDelegationGrant enforces that requesterBotID is permitted to target
// assigneeBotID via either an explicit bot_grants row (kind='delegate',
// ref=<assigneeBotID> or '*') or shared membership in at least one channel in
// the same tenant.
func (s *Service) verifyBotDelegationGrant(ctx context.Context, accountID, requesterBotID, assigneeBotID string) error {
	if requesterBotID == "" || requesterBotID == assigneeBotID {
		return nil
	}
	if s.botGrants == nil && s.channelMembers == nil {
		return nil
	}

	if s.botGrants != nil {
		grants, err := s.listAllBotGrants(ctx, requesterBotID)
		if err != nil {
			return fmt.Errorf("list bot delegation grants: %w", err)
		}
		for _, g := range grants {
			if g.AccountID != accountID {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(g.Kind), "delegate") &&
				(g.Ref == assigneeBotID || g.Ref == "*") {
				return nil
			}
		}
	}

	if s.channelMembers != nil {
		shared, err := s.botsShareChannel(ctx, accountID, requesterBotID, assigneeBotID)
		if err != nil {
			return fmt.Errorf("check shared channel membership: %w", err)
		}
		if shared {
			return nil
		}
	}

	return fmt.Errorf("%w: bot %s lacks delegate grant or shared channel with bot %s", ErrDelegationNotGranted, requesterBotID, assigneeBotID)
}

func (s *Service) listAllBotGrants(ctx context.Context, botID string) ([]bots.BotGrant, error) {
	var all []bots.BotGrant
	cursor := ""
	for {
		page, err := s.botGrants.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  200,
			Filter: map[string]string{
				"bot_id": botID,
				"kind":   "delegate",
			},
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (s *Service) botsShareChannel(ctx context.Context, accountID, botA, botB string) (bool, error) {
	channelsA, err := s.listBotChannels(ctx, accountID, botA)
	if err != nil {
		return false, err
	}
	if len(channelsA) == 0 {
		return false, nil
	}
	channelsB, err := s.listBotChannels(ctx, accountID, botB)
	if err != nil {
		return false, err
	}
	for chID := range channelsA {
		if channelsB[chID] {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) listBotChannels(ctx context.Context, accountID, botID string) (map[string]bool, error) {
	out := make(map[string]bool)
	cursor := ""
	for {
		page, err := s.channelMembers.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  200,
			Filter: map[string]string{
				"member_kind": "bot",
				"member_id":   botID,
			},
		})
		if err != nil {
			return nil, err
		}
		for _, m := range page.Items {
			if m.AccountID == accountID && m.ChannelID != "" {
				out[m.ChannelID] = true
			}
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return out, nil
}

// loadTenantBot fetches a bot by ID and enforces strict tenant isolation: a
// missing bot or a bot belonging to another tenant returns ports.ErrNotFound.
func (s *Service) loadTenantBot(ctx context.Context, accountID, botID string) (bots.Bot, error) {
	if strings.TrimSpace(botID) == "" {
		return bots.Bot{}, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	b, err := s.bots.Get(ctx, botID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return bots.Bot{}, ports.ErrNotFound
		}
		return bots.Bot{}, err
	}
	if b.AccountID != accountID {
		return bots.Bot{}, ports.ErrNotFound
	}
	return b, nil
}
