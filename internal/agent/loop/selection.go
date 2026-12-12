package loop

import (
	"maps"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// Metadata keys attached to TurnRequest.Metadata (and preserved inside
// contextasm.Snapshot across parked-run resumes) when a run carries a pinned
// F22 model selection decision (CAP-MDL-RUNTIME, D-065, D-067).
const (
	MetaSelectionID     = "selection_id"
	MetaSelectionMode   = "selection_mode"
	MetaProfileID       = "profile_id"
	MetaResolvedModel   = "resolved_model"
	MetaReasoningEffort = "reasoning_effort"
	MetaConversationID  = "conversation_id"
)

// PinnedSelection records the immutable model selection decision pinned onto a
// run before execution (F22). Once pinned at run start, it is forwarded into
// TurnRequest.Effort and TurnRequest.Metadata and survives parked-run resumes
// via contextasm.Snapshot without allowing mid-run mutation.
type PinnedSelection struct {
	SelectionID     string                      `json:"selection_id,omitempty"`
	SelectionMode   modelselect.SelectionMode   `json:"selection_mode,omitempty"`
	ProfileID       string                      `json:"profile_id,omitempty"`
	ResolvedModel   string                      `json:"resolved_model,omitempty"`
	ReasoningEffort modelselect.ReasoningEffort `json:"reasoning_effort,omitempty"`
}

// IsZero reports whether all fields of p are blank.
func (p *PinnedSelection) IsZero() bool {
	if p == nil {
		return true
	}
	return strings.TrimSpace(p.SelectionID) == "" &&
		strings.TrimSpace(string(p.SelectionMode)) == "" &&
		strings.TrimSpace(p.ProfileID) == "" &&
		strings.TrimSpace(p.ResolvedModel) == "" &&
		strings.TrimSpace(string(p.ReasoningEffort)) == ""
}

// Clone returns a normalized shallow copy of p, or nil when p is empty.
func (p *PinnedSelection) Clone() *PinnedSelection {
	if p.IsZero() {
		return nil
	}
	return &PinnedSelection{
		SelectionID:     strings.TrimSpace(p.SelectionID),
		SelectionMode:   modelselect.SelectionMode(strings.TrimSpace(string(p.SelectionMode))),
		ProfileID:       strings.TrimSpace(p.ProfileID),
		ResolvedModel:   strings.TrimSpace(p.ResolvedModel),
		ReasoningEffort: modelselect.ReasoningEffort(strings.TrimSpace(string(p.ReasoningEffort))),
	}
}

// TurnEffort translates p.ReasoningEffort into the canonical engine
// ports.TurnRequest.Effort vocabulary ("", "low", "medium", "high").
//
// ReasoningEffortNone explicitly disables effort (returning "" even when
// fallback is non-empty). ReasoningEffortMax maps to "high" so local engine
// drivers that validate effort strictly against low|medium|high accept the
// turn while TurnRequest.Metadata["reasoning_effort"] preserves "max".
func (p *PinnedSelection) TurnEffort(fallback string) string {
	fb := strings.TrimSpace(fallback)
	if p == nil {
		return fb
	}
	switch modelselect.ReasoningEffort(strings.TrimSpace(string(p.ReasoningEffort))) {
	case "", modelselect.ReasoningEffortAuto:
		return fb
	case modelselect.ReasoningEffortNone:
		return ""
	case modelselect.ReasoningEffortLow:
		return string(modelselect.ReasoningEffortLow)
	case modelselect.ReasoningEffortMedium:
		return string(modelselect.ReasoningEffortMedium)
	case modelselect.ReasoningEffortHigh, modelselect.ReasoningEffortMax:
		return string(modelselect.ReasoningEffortHigh)
	default:
		return fb
	}
}

// ApplyMetadata returns a copy of base augmented with non-secret pinned
// selection tags when p is non-empty. When p is empty, base is returned
// untouched so legacy callers without F22 selection see zero metadata drift.
func (p *PinnedSelection) ApplyMetadata(base map[string]string, conversationID string) map[string]string {
	if p.IsZero() {
		return base
	}
	out := make(map[string]string, len(base)+6)
	maps.Copy(out, base)
	if v := strings.TrimSpace(p.SelectionID); v != "" {
		out[MetaSelectionID] = v
	}
	if v := strings.TrimSpace(string(p.SelectionMode)); v != "" {
		out[MetaSelectionMode] = v
	}
	if v := strings.TrimSpace(p.ProfileID); v != "" {
		out[MetaProfileID] = v
	}
	if v := strings.TrimSpace(p.ResolvedModel); v != "" {
		out[MetaResolvedModel] = v
	}
	if v := strings.TrimSpace(string(p.ReasoningEffort)); v != "" {
		out[MetaReasoningEffort] = v
	}
	if v := strings.TrimSpace(conversationID); v != "" {
		out[MetaConversationID] = v
	}
	return out
}

// PinnedSelectionFromMetadata extracts a PinnedSelection from TurnRequest or
// contextasm.Snapshot metadata, returning nil when no selection tags exist.
func PinnedSelectionFromMetadata(meta map[string]string) *PinnedSelection {
	if len(meta) == 0 {
		return nil
	}
	sel := &PinnedSelection{
		SelectionID:     strings.TrimSpace(meta[MetaSelectionID]),
		SelectionMode:   modelselect.SelectionMode(strings.TrimSpace(meta[MetaSelectionMode])),
		ProfileID:       strings.TrimSpace(meta[MetaProfileID]),
		ResolvedModel:   strings.TrimSpace(meta[MetaResolvedModel]),
		ReasoningEffort: modelselect.ReasoningEffort(strings.TrimSpace(meta[MetaReasoningEffort])),
	}
	if sel.IsZero() {
		return nil
	}
	return sel
}

// ApplyPinnedSelection pins sel onto run, aligning run.Models.Main.Effort and
// run.Metadata so both Runner.Execute and park.Manager.Execute/Resume preserve
// the resolved model, effort, and selection identity across parked-run resumes.
func ApplyPinnedSelection(run *Run, sel PinnedSelection) {
	if run == nil {
		return
	}
	cloned := sel.Clone()
	if cloned == nil {
		return
	}
	run.PinnedSelection = cloned
	run.Models.Main.Effort = cloned.TurnEffort(run.Models.Main.Effort)
	run.Metadata = cloned.ApplyMetadata(run.Metadata, run.ConversationID)
}
