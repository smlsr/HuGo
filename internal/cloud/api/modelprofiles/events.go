package modelprofiles

import (
	"context"
	"encoding/json"
	"sync/atomic"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

var eventSeq atomic.Int64

func (h *Handler) publishEvent(ctx context.Context, accountID, botID, conversationID, runID string, ev gen.HugoEvent) {
	if h.bus == nil || accountID == "" || ev == nil {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	env := gen.EventEnvelope{
		Type:           ev.Type(),
		AccountID:      accountID,
		DeviceID:       h.deviceID,
		Seq:            eventSeq.Add(1),
		Fence:          1,
		At:             h.clock.Now().UTC(),
		BotID:          botID,
		ConversationID: conversationID,
		RunID:          runID,
		Data:           raw,
	}
	encoded, err := json.Marshal(env)
	if err != nil {
		return
	}
	_ = h.bus.Publish(ctx, "events."+accountID, encoded)
}

func (h *Handler) publishProfileChanged(ctx context.Context, accountID string, p modelselect.ModelProfile, op string) {
	locked := p.LockedByOrg
	ev := gen.ModelProfileChangedEvent{
		ProfileID:   p.ID,
		Scope:       string(p.Scope),
		Version:     p.Version,
		Op:          op,
		BotID:       stringPtrIfNonEmpty(p.BotID),
		OwnerUserID: stringPtrIfNonEmpty(p.OwnerUserID),
		Slug:        p.Slug,
		LockedByOrg: &locked,
	}
	h.publishEvent(ctx, accountID, p.BotID, "", "", ev)
}

func (h *Handler) publishPolicyChanged(ctx context.Context, accountID string, p modelselect.AccountModelPolicy, op string) {
	allowLocal := p.AllowLocalBYOK
	allowCustom := p.AllowCustomProfileText
	ev := gen.ModelPolicyChangedEvent{
		PolicyID:               p.ID,
		LockMode:               string(p.LockMode),
		Version:                p.Version,
		Op:                     op,
		BotID:                  stringPtrIfNonEmpty(p.BotID),
		RoleName:               stringPtrIfNonEmpty(p.RoleName),
		LockedProfileID:        stringPtrIfNonEmpty(p.LockedProfileID),
		AllowLocalByok:         &allowLocal,
		AllowCustomProfileText: &allowCustom,
		MaxReasoningEffort:     string(p.MaxReasoningEffort),
		MaxCostTier:            string(p.MaxCostTier),
	}
	h.publishEvent(ctx, accountID, p.BotID, "", "", ev)
}

func (h *Handler) publishSelectionResolved(ctx context.Context, accountID, botID string, dec modelselect.SelectDecision) {
	latency := int32(dec.RouterLatencyMS)
	staged := dec.Staged
	ev := gen.ModelSelectionResolvedEvent{
		SelectionID:     dec.SelectionID,
		ConversationID:  dec.ConversationID,
		BotID:           botID,
		ModeRequested:   string(dec.ModeRequested),
		ProfileID:       stringPtrIfNonEmpty(dec.ProfileID),
		ResolvedTarget:  dec.Target,
		ProviderScope:   string(dec.ProviderScope),
		ReasoningEffort: string(dec.ReasoningEffort),
		DecisionSource:  string(dec.DecisionSource),
		Complexity:      stringPtrIfNonEmpty(string(dec.Complexity)),
		RouterLatencyMs: &latency,
		Staged:          &staged,
	}
	h.publishEvent(ctx, accountID, botID, dec.ConversationID, "", ev)
}
