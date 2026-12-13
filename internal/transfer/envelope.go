// Package transfer implements bidirectional host <-> companion task transfer
// orchestration (`CR-018`, `D-080`, `docs/spec/DOMAIN-FLOWS.md` F35).
package transfer

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/hugo-ai/hugo/internal/agent/park"
)

// EnvelopeInput supplies the declared variables for the locked `envelope.transfer`
// slot (`docs/spec/PROMPTS.md`: from_device, to_device, at_local, copied, not_moved).
type EnvelopeInput struct {
	FromDevice string
	ToDevice   string
	AtLocal    string
	Copied     []string
	NotMoved   []string
}

// RenderTransferEnvelope renders the locked, harness-authored `envelope.transfer`
// user-prefix block injected on the first resumed turn after a run moves between
// host and companion. Model text cannot forge or override this block.
func RenderTransferEnvelope(in EnvelopeInput) string {
	from := sanitizeEnvelopeField(in.FromDevice, "unknown-source")
	to := sanitizeEnvelopeField(in.ToDevice, "unknown-target")
	at := sanitizeEnvelopeField(in.AtLocal, time.Now().UTC().Format(time.RFC3339))

	copied := make([]string, 0, len(in.Copied))
	for _, item := range in.Copied {
		clean := sanitizeEnvelopeField(item, "")
		if clean != "" {
			copied = append(copied, clean)
		}
	}
	if len(copied) == 0 {
		copied = []string{"park_snapshot", "prompt_pack", "pinned_models"}
	}

	notMoved := slices.Clone(in.NotMoved)
	if len(notMoved) == 0 {
		notMoved = slices.Clone(park.DefaultNotMoved)
	} else {
		cleanNM := make([]string, 0, len(notMoved))
		for _, item := range notMoved {
			if c := sanitizeEnvelopeField(item, ""); c != "" {
				cleanNM = append(cleanNM, c)
			}
		}
		// Always guarantee browser profiles/sessions and computer sessions are listed as not moved.
		for _, req := range park.DefaultNotMoved {
			if !slices.Contains(cleanNM, req) {
				cleanNM = append(cleanNM, req)
			}
		}
		notMoved = cleanNM
	}

	var b strings.Builder
	b.WriteString("[envelope.transfer | locked]\n")
	fmt.Fprintf(&b, "from_device: %s\n", from)
	fmt.Fprintf(&b, "to_device: %s\n", to)
	fmt.Fprintf(&b, "at_local: %s\n", at)
	fmt.Fprintf(&b, "copied: %s\n", strings.Join(copied, ", "))
	fmt.Fprintf(&b, "not_moved: %s\n", strings.Join(notMoved, ", "))
	b.WriteString("[/envelope.transfer]")
	return b.String()
}

func sanitizeEnvelopeField(raw, fallback string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r == '\r' || r == '\n' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	// Neutralize any attempt to inject envelope delimiters or spoofed peer headers.
	out = strings.ReplaceAll(out, "[/envelope.transfer]", "[envelope.transfer]")
	out = strings.ReplaceAll(out, "[From ", "[from ")
	if out == "" {
		return fallback
	}
	return out
}
