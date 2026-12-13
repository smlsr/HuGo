// Package envelope renders locked, harness-authored envelopes for delegation
// assignments (`envelope.assignment`), peer bot messages (`envelope.bot_message`),
// and run transfers (`envelope.transfer`) per CAP-AGENT-PIPELINE-05 and G14.
//
// Every untrusted body is wrapped in render.Untrusted and fenced via {{fence}}
// so forged headers like `[From @owner]` or closing `</untrusted_content>` tags
// can never spoof harness-verified envelope metadata.
package envelope

import (
	"context"

	"github.com/hugo-ai/hugo/internal/agent/prompts"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

// AssignmentInput carries harness-verified metadata and untrusted payload for
// an A2A delegation assignment (`envelope.assignment`).
type AssignmentInput struct {
	From      string
	Task      string
	Depth     int
	Authority string
	Payload   string
}

// BotMessageInput carries harness-verified metadata and untrusted payload for
// a peer bot DM (`envelope.bot_message`).
type BotMessageInput struct {
	FromAddress string
	Task        string
	DMID        string
	Intent      string
	Reply       string
	Hop         int
	Payload     string
}

// TransferInput carries harness-verified metadata for a run transfer resume
// (`envelope.transfer`).
type TransferInput struct {
	FromDevice string
	ToDevice   string
	AtLocal    string
	Copied     string
	NotMoved   string
}

// Renderer renders locked harness envelopes via a collab.PromptResolver.
type Renderer struct {
	resolver collab.PromptResolver
}

// New constructs an envelope Renderer. When resolver is nil, it defaults to
// prompts.NewDefaultResolver().
func New(resolver collab.PromptResolver) *Renderer {
	if resolver == nil {
		resolver = prompts.NewDefaultResolver()
	}
	return &Renderer{resolver: resolver}
}

// RenderAssignment renders `envelope.assignment` with the payload marked
// untrusted and fenced so forged headers inside Payload are defused (G14).
func (r *Renderer) RenderAssignment(ctx context.Context, scope collab.PromptScope, in AssignmentInput) (collab.RenderedSlot, error) {
	return r.resolver.Render(ctx, scope, "envelope.assignment", map[string]any{
		"From":      in.From,
		"Task":      in.Task,
		"Depth":     in.Depth,
		"Authority": in.Authority,
		"Payload":   render.Untrusted{Source: "assignment", Value: in.Payload},
	})
}

// RenderBotMessage renders `envelope.bot_message` with the message body marked
// untrusted and fenced so forged headers inside Payload are defused (G14).
func (r *Renderer) RenderBotMessage(ctx context.Context, scope collab.PromptScope, in BotMessageInput) (collab.RenderedSlot, error) {
	return r.resolver.Render(ctx, scope, "envelope.bot_message", map[string]any{
		"FromAddress": in.FromAddress,
		"Task":        in.Task,
		"DMID":        in.DMID,
		"Intent":      in.Intent,
		"Reply":       in.Reply,
		"Hop":         in.Hop,
		"Payload":     render.Untrusted{Source: "bot_message", Value: in.Payload},
	})
}

// RenderTransfer renders `envelope.transfer` with harness-verified device
// transfer provenance.
func (r *Renderer) RenderTransfer(ctx context.Context, scope collab.PromptScope, in TransferInput) (collab.RenderedSlot, error) {
	return r.resolver.Render(ctx, scope, "envelope.transfer", map[string]any{
		"FromDevice": in.FromDevice,
		"ToDevice":   in.ToDevice,
		"AtLocal":    in.AtLocal,
		"Copied":     in.Copied,
		"NotMoved":   in.NotMoved,
	})
}
