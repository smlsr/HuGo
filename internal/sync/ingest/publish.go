package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// AccountEventsTopic returns the per-tenant event stream bus topic subscribed
// by SSE/WebSocket clients ("events.<account_id>").
func AccountEventsTopic(accountID string) string {
	return "events." + strings.TrimSpace(accountID)
}

// publishEnvelopes publishes each committed event envelope to ports.Bus on both
// the per-tenant event stream topic ("events.<account_id>") and the canonical
// AsyncAPI event-type topic (env.Type) so both event-stream consumers and
// domain subscribers receive the canonical EventEnvelope JSON.
func publishEnvelopes(ctx context.Context, bus ports.Bus, envelopes []gen.EventEnvelope) error {
	if bus == nil || len(envelopes) == 0 {
		return nil
	}
	var firstErr error
	for _, env := range envelopes {
		payload, err := json.Marshal(env)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("sync/ingest: marshal event %s: %w", env.Type, err)
			}
			continue
		}
		if acct := strings.TrimSpace(env.AccountID); acct != "" {
			if err := bus.Publish(ctx, AccountEventsTopic(acct), payload); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if evType := strings.TrimSpace(env.Type); evType != "" {
			if err := bus.Publish(ctx, evType, payload); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
