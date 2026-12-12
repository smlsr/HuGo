package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// MessageBlockKindLearningUpdate is the EventMessageBlock.Kind used when
	// attaching structured Learning Update report-back cards to chat messages.
	MessageBlockKindLearningUpdate = "learning_update"
	// MessageBlockMIMELearningUpdate is the MIME type for serialized Learning Update cards.
	MessageBlockMIMELearningUpdate = "application/vnd.hugo.learning-update+json"

	maxDiffPreviewLines = 24
	maxDiffPreviewBytes = 2048
	maxLCSMatrixLines   = 200
)

// LearningDiff summarizes the line-level change produced by a knowledge write,
// proposal, promotion, or rollback without carrying unscrubbed secrets.
type LearningDiff struct {
	AddedLines   int      `json:"added_lines"`
	RemovedLines int      `json:"removed_lines"`
	Summary      string   `json:"summary"`
	Preview      string   `json:"preview,omitempty"`
	Hunks        []string `json:"hunks,omitempty"`
}

// UndoHandle provides the one-click rollback target for a Learning Update card.
type UndoHandle struct {
	EntryID    string `json:"entry_id"`
	RevisionID string `json:"revision_id"`
	TargetRev  int64  `json:"target_rev"`
	CurrentRev int64  `json:"current_rev"`
}

// String renders a human- and CLI-friendly rollback reference.
func (h UndoHandle) String() string {
	return fmt.Sprintf("%s@rev%d", h.EntryID, h.TargetRev)
}

// ReportAction describes one interactive card action exposed to users/admins.
type ReportAction struct {
	Kind  string `json:"kind"`  // approve | reject | edit | undo
	Label string `json:"label"` // Approve | Reject | Edit | Undo
	Ref   string `json:"ref"`
}

// LearningUpdate is the structured report-back card emitted whenever an agent
// or user updates, proposes, approves, rejects, promotes, or rolls back a
// knowledge layer entry (docs/spec/DOMAIN-FLOWS.md F13, D-043).
type LearningUpdate struct {
	AccountID  string                `json:"-"`
	EventType  string                `json:"event_type"`
	EntryID    string                `json:"entry_id"`
	Layer      ports.KnowledgeLayer  `json:"layer"`
	ScopeID    string                `json:"scope_id"`
	Key        string                `json:"key"`
	Title      string                `json:"title,omitempty"`
	Summary    string                `json:"summary"`
	Diff       LearningDiff          `json:"diff"`
	Status     ports.KnowledgeStatus `json:"status"`
	Rev        int64                 `json:"rev"`
	RevisionID string                `json:"revision_id"`
	RunID      string                `json:"run_id,omitempty"`
	BotID      string                `json:"bot_id,omitempty"`
	Actor      string                `json:"actor"`
	UndoHandle UndoHandle            `json:"undo_handle"`
	Actions    []ReportAction        `json:"actions"`
	CreatedAt  time.Time             `json:"created_at"`
}

// LearningEvent is the structured event payload published on ports.Bus and
// EventSink whenever a knowledge mutation or lifecycle transition occurs.
type LearningEvent struct {
	Type       string                `json:"type"`
	AccountID  string                `json:"account_id"`
	EntryID    string                `json:"entry_id"`
	Layer      ports.KnowledgeLayer  `json:"layer"`
	ScopeID    string                `json:"scope_id"`
	Key        string                `json:"key"`
	Rev        int64                 `json:"rev"`
	Status     ports.KnowledgeStatus `json:"status"`
	Summary    string                `json:"summary"`
	RunID      string                `json:"run_id,omitempty"`
	BotID      string                `json:"bot_id,omitempty"`
	Actor      string                `json:"actor"`
	RevisionID string                `json:"revision_id"`
	Update     LearningUpdate        `json:"update"`
	At         time.Time             `json:"at"`
}

// EventSink receives typed knowledge lifecycle events (implemented by local
// event logs, SSE broadcasters, or tests).
type EventSink interface {
	Emit(ctx context.Context, ev LearningEvent) error
}

// EventSinkFunc adapts a function to EventSink.
type EventSinkFunc func(ctx context.Context, ev LearningEvent) error

// Emit invokes f(ctx, ev).
func (f EventSinkFunc) Emit(ctx context.Context, ev LearningEvent) error {
	if f == nil {
		return nil
	}
	return f(ctx, ev)
}

// LearningUpdateInput supplies the inputs to BuildLearningUpdate.
type LearningUpdateInput struct {
	EventType  string
	Entry      ports.KnowledgeEntry
	RevisionID string
	Before     *string
	Summary    string
	RunID      string
	BotID      string
	Actor      string
	Scrub      func(string) string
	CreatedAt  time.Time
}

// ChatReport holds the tenant-filtered Markdown and structured message blocks
// ready to append to a conversation reply.
type ChatReport struct {
	Updates         []LearningUpdate        `json:"updates"`
	Markdown        string                  `json:"markdown"`
	Blocks          []gen.EventMessageBlock `json:"blocks"`
	FilteredForeign int                     `json:"filtered_foreign,omitempty"`
}

// BuildLearningUpdate constructs a scrubbed LearningUpdate report-back card
// with diff summary, undo handle, and status-appropriate actions.
func BuildLearningUpdate(in LearningUpdateInput) LearningUpdate {
	scrub := in.Scrub
	if scrub == nil {
		scrub = buildSecretScrubber(nil, nil, nil)
	}

	var scrubbedBefore *string
	if in.Before != nil {
		b := scrub(*in.Before)
		scrubbedBefore = &b
	}
	scrubbedAfter := scrub(in.Entry.Content)
	scrubbedSummary := strings.TrimSpace(scrub(in.Summary))
	scrubbedTitle := strings.TrimSpace(scrub(in.Entry.Title))
	diff := BuildDiff(scrubbedBefore, scrubbedAfter)

	targetRev := in.Entry.Rev - 1
	if targetRev < 0 {
		targetRev = 0
	}
	undoHandle := UndoHandle{
		EntryID:    in.Entry.ID,
		RevisionID: in.RevisionID,
		TargetRev:  targetRev,
		CurrentRev: in.Entry.Rev,
	}

	actions := actionsForStatus(in.Entry.Status, in.Entry.ID, in.RevisionID)
	evType := strings.TrimSpace(in.EventType)
	if evType == "" {
		if in.Entry.Status == ports.KnowledgeStatusProposed {
			evType = EventTypeProposed
		} else {
			evType = EventTypeUpdated
		}
	}
	createdAt := in.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = time.Now().UTC().Truncate(time.Microsecond)
	}

	return LearningUpdate{
		AccountID:  in.Entry.AccountID,
		EventType:  evType,
		EntryID:    in.Entry.ID,
		Layer:      in.Entry.Layer,
		ScopeID:    in.Entry.ScopeID,
		Key:        in.Entry.Key,
		Title:      scrubbedTitle,
		Summary:    scrubbedSummary,
		Diff:       diff,
		Status:     in.Entry.Status,
		Rev:        in.Entry.Rev,
		RevisionID: in.RevisionID,
		RunID:      strings.TrimSpace(in.RunID),
		BotID:      strings.TrimSpace(in.BotID),
		Actor:      strings.TrimSpace(in.Actor),
		UndoHandle: undoHandle,
		Actions:    actions,
		CreatedAt:  createdAt,
	}
}

func actionsForStatus(status ports.KnowledgeStatus, entryID, revisionID string) []ReportAction {
	undoRef := revisionID
	if undoRef == "" {
		undoRef = entryID
	}
	switch status {
	case ports.KnowledgeStatusProposed:
		return []ReportAction{
			{Kind: "approve", Label: "Approve", Ref: entryID},
			{Kind: "reject", Label: "Reject", Ref: entryID},
			{Kind: "edit", Label: "Edit", Ref: entryID},
			{Kind: "undo", Label: "Undo", Ref: undoRef},
		}
	default:
		return []ReportAction{
			{Kind: "edit", Label: "Edit", Ref: entryID},
			{Kind: "undo", Label: "Undo", Ref: undoRef},
		}
	}
}

// BuildDiff computes a deterministic, bounded line diff between before and after.
func BuildDiff(before *string, after string) LearningDiff {
	afterLines := splitNonEmptyLines(after)
	if before == nil {
		added := len(afterLines)
		hunks := make([]string, 0, min(added, maxDiffPreviewLines))
		for _, line := range afterLines {
			hunks = append(hunks, "+ "+line)
		}
		summary := fmt.Sprintf("created (%d %s)", added, pluralize("line", added))
		preview, capped := formatPreview(hunks)
		return LearningDiff{
			AddedLines:   added,
			RemovedLines: 0,
			Summary:      summary,
			Preview:      preview,
			Hunks:        capped,
		}
	}

	beforeLines := splitNonEmptyLines(*before)
	if slices.Equal(beforeLines, afterLines) {
		return LearningDiff{
			AddedLines:   0,
			RemovedLines: 0,
			Summary:      "metadata/status updated (no content change)",
		}
	}

	var (
		added   int
		removed int
		hunks   []string
	)
	if len(beforeLines) <= maxLCSMatrixLines && len(afterLines) <= maxLCSMatrixLines {
		added, removed, hunks = diffLinesLCS(beforeLines, afterLines)
	} else {
		added, removed, hunks = diffLinesPrefixSuffix(beforeLines, afterLines)
	}

	summary := fmt.Sprintf("+%d / -%d %s", added, removed, pluralize("line", added+removed))
	preview, capped := formatPreview(hunks)
	return LearningDiff{
		AddedLines:   added,
		RemovedLines: removed,
		Summary:      summary,
		Preview:      preview,
		Hunks:        capped,
	}
}

func splitNonEmptyLines(s string) []string {
	if s == "" {
		return nil
	}
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return nil
	}
	return strings.Split(norm, "\n")
}

func diffLinesLCS(before, after []string) (added, removed int, hunks []string) {
	n, m := len(before), len(after)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if before[i] == after[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	i, j := 0, 0
	for i < n && j < m {
		switch {
		case before[i] == after[j]:
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			removed++
			hunks = append(hunks, "- "+before[i])
			i++
		default:
			added++
			hunks = append(hunks, "+ "+after[j])
			j++
		}
	}
	for i < n {
		removed++
		hunks = append(hunks, "- "+before[i])
		i++
	}
	for j < m {
		added++
		hunks = append(hunks, "+ "+after[j])
		j++
	}
	return added, removed, hunks
}

func diffLinesPrefixSuffix(before, after []string) (added, removed int, hunks []string) {
	prefix := 0
	for prefix < len(before) && prefix < len(after) && before[prefix] == after[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(before)-prefix && suffix < len(after)-prefix &&
		before[len(before)-1-suffix] == after[len(after)-1-suffix] {
		suffix++
	}
	midBefore := before[prefix : len(before)-suffix]
	midAfter := after[prefix : len(after)-suffix]
	removed = len(midBefore)
	added = len(midAfter)
	for _, line := range midBefore {
		hunks = append(hunks, "- "+line)
	}
	for _, line := range midAfter {
		hunks = append(hunks, "+ "+line)
	}
	return added, removed, hunks
}

func formatPreview(hunks []string) (string, []string) {
	if len(hunks) == 0 {
		return "", nil
	}
	capped := make([]string, 0, min(len(hunks), maxDiffPreviewLines))
	var b strings.Builder
	truncated := false
	for _, h := range hunks {
		if len(capped) >= maxDiffPreviewLines {
			truncated = true
			break
		}
		if b.Len()+len(h)+1 > maxDiffPreviewBytes {
			truncated = true
			break
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(h)
		capped = append(capped, h)
	}
	if truncated {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("... [diff truncated]")
	}
	return b.String(), capped
}

func pluralize(word string, count int) string {
	if count == 1 {
		return word
	}
	return word + "s"
}

// FormatCardMarkdown renders a single LearningUpdate into a chat-ready Markdown
// block after enforcing tenant ownership against ports.RequireAccount(ctx).
// Cross-tenant updates return ports.ErrNotFound without leaking any fields.
func FormatCardMarkdown(ctx context.Context, u LearningUpdate) (string, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(u.AccountID) == "" || u.AccountID != acct {
		return "", ErrNotFound
	}
	return renderCardMarkdownVerified(u), nil
}

// ToMessageBlock encodes a single LearningUpdate as a typed gen.EventMessageBlock
// after verifying tenant ownership against ports.RequireAccount(ctx).
func ToMessageBlock(ctx context.Context, u LearningUpdate) (gen.EventMessageBlock, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.EventMessageBlock{}, err
	}
	if strings.TrimSpace(u.AccountID) == "" || u.AccountID != acct {
		return gen.EventMessageBlock{}, ErrNotFound
	}
	clean := sanitizeLearningUpdate(u)
	raw, err := json.Marshal(clean)
	if err != nil {
		return gen.EventMessageBlock{}, fmt.Errorf("knowledge: marshal learning update block: %w", err)
	}
	ref := clean.RevisionID
	if ref == "" {
		ref = clean.EntryID
	}
	return gen.EventMessageBlock{
		Kind:     MessageBlockKindLearningUpdate,
		MIMEType: MessageBlockMIMELearningUpdate,
		Ref:      ref,
		Text:     string(raw),
	}, nil
}

// RenderChatReport formats a batch of LearningUpdates into a chat report strictly
// scoped to the caller's tenant (ports.RequireAccount(ctx)). Any updates belonging
// to another tenant (or missing AccountID) are dropped so cross-tenant data never
// leaks into Markdown or message blocks.
func RenderChatReport(ctx context.Context, updates []LearningUpdate) (ChatReport, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ChatReport{}, err
	}

	report := ChatReport{
		Updates: make([]LearningUpdate, 0, len(updates)),
		Blocks:  make([]gen.EventMessageBlock, 0, len(updates)),
	}
	parts := make([]string, 0, len(updates))
	for _, u := range updates {
		if strings.TrimSpace(u.AccountID) == "" || u.AccountID != acct {
			report.FilteredForeign++
			continue
		}
		clean := sanitizeLearningUpdate(u)
		report.Updates = append(report.Updates, clean)
		parts = append(parts, renderCardMarkdownVerified(clean))
		block, blockErr := ToMessageBlock(ctx, clean)
		if blockErr == nil {
			report.Blocks = append(report.Blocks, block)
		}
	}
	report.Markdown = strings.Join(parts, "\n\n---\n\n")
	return report, nil
}

func sanitizeLearningUpdate(u LearningUpdate) LearningUpdate {
	scrub := buildSecretScrubber(nil, nil, nil)
	u.Title = scrub(u.Title)
	u.Summary = scrub(u.Summary)
	u.Diff.Summary = scrub(u.Diff.Summary)
	u.Diff.Preview = scrub(u.Diff.Preview)
	if len(u.Diff.Hunks) > 0 {
		hunks := make([]string, len(u.Diff.Hunks))
		for i, h := range u.Diff.Hunks {
			hunks[i] = scrub(h)
		}
		u.Diff.Hunks = hunks
	}
	if len(u.Actions) > 0 {
		u.Actions = slices.Clone(u.Actions)
	}
	return u
}

func renderCardMarkdownVerified(u LearningUpdate) string {
	u = sanitizeLearningUpdate(u)

	heading := "### Learning Update"
	switch u.Status {
	case ports.KnowledgeStatusProposed:
		heading = "### Learning Update (Proposed — Pending Approval)"
	case ports.KnowledgeStatusRejected:
		heading = "### Learning Update (Rejected)"
	case ports.KnowledgeStatusArchived:
		heading = "### Learning Update (Archived)"
	}

	scopeDisplay := u.ScopeID
	if u.Layer == ports.KnowledgeLayerGlobal {
		scopeDisplay = "org:" + u.ScopeID
	}

	var b strings.Builder
	b.WriteString(heading)
	b.WriteString("\n")
	fmt.Fprintf(&b, "- **Layer:** `%s` (`%s`)\n", u.Layer, scopeDisplay)
	fmt.Fprintf(&b, "- **Key:** `%s`\n", u.Key)
	fmt.Fprintf(&b, "- **Status:** `%s` (rev %d)\n", u.Status, u.Rev)
	if u.Summary != "" {
		fmt.Fprintf(&b, "- **Summary:** %s\n", u.Summary)
	}
	if u.Diff.Summary != "" {
		fmt.Fprintf(&b, "- **Diff:** %s\n", u.Diff.Summary)
	}
	if u.Diff.Preview != "" {
		b.WriteString("\n```diff\n")
		b.WriteString(u.Diff.Preview)
		b.WriteString("\n```\n\n")
	}

	prov := make([]string, 0, 3)
	if u.RunID != "" {
		prov = append(prov, fmt.Sprintf("run=`%s`", u.RunID))
	}
	if u.BotID != "" {
		prov = append(prov, fmt.Sprintf("bot=`%s`", u.BotID))
	}
	if u.RevisionID != "" {
		prov = append(prov, fmt.Sprintf("revision=`%s`", u.RevisionID))
	}
	if len(prov) > 0 {
		fmt.Fprintf(&b, "- **Provenance:** %s\n", strings.Join(prov, ", "))
	}

	fmt.Fprintf(&b, "- **Undo Handle:** `%s`", u.UndoHandle.String())
	if u.UndoHandle.RevisionID != "" {
		fmt.Fprintf(&b, " (revision `%s`)", u.UndoHandle.RevisionID)
	}
	b.WriteString("\n")

	if len(u.Actions) > 0 {
		labels := make([]string, len(u.Actions))
		for i, a := range u.Actions {
			labels[i] = a.Label
		}
		fmt.Fprintf(&b, "- **Actions:** %s", strings.Join(labels, " | "))
	}

	return strings.TrimRight(b.String(), "\n")
}

// --- Tenant-scoped Run Report Collector ---

type reportRunKey struct {
	accountID string
	runID     string
}

// ReportCollector accumulates LearningUpdate report-back cards per
// (account_id, run_id) so callers can append structured Learning Update blocks
// to run output without any cross-tenant leakage.
type ReportCollector struct {
	mu      sync.RWMutex
	updates map[reportRunKey][]LearningUpdate
}

// NewReportCollector constructs an empty concurrency-safe ReportCollector.
func NewReportCollector() *ReportCollector {
	return &ReportCollector{
		updates: make(map[reportRunKey][]LearningUpdate),
	}
}

// Record stores u under (u.AccountID, u.RunID). Updates missing AccountID or
// RunID are ignored so unscoped records can never leak across tenants.
func (c *ReportCollector) Record(u LearningUpdate) {
	if c == nil {
		return
	}
	acct := strings.TrimSpace(u.AccountID)
	runID := strings.TrimSpace(u.RunID)
	if acct == "" || runID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	k := reportRunKey{accountID: acct, runID: runID}
	c.updates[k] = append(c.updates[k], cloneLearningUpdate(u))
}

// List returns a defensive copy of LearningUpdates recorded for (account, runID).
func (c *ReportCollector) List(ctx context.Context, runID string) ([]LearningUpdate, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	rid := strings.TrimSpace(runID)
	if rid == "" {
		return nil, nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	src := c.updates[reportRunKey{accountID: acct, runID: rid}]
	if len(src) == 0 {
		return nil, nil
	}
	out := make([]LearningUpdate, len(src))
	for i, u := range src {
		out[i] = cloneLearningUpdate(u)
	}
	return out, nil
}

// Drain atomically returns and removes all LearningUpdates for (account, runID).
func (c *ReportCollector) Drain(ctx context.Context, runID string) ([]LearningUpdate, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	rid := strings.TrimSpace(runID)
	if rid == "" {
		return nil, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	k := reportRunKey{accountID: acct, runID: rid}
	src := c.updates[k]
	delete(c.updates, k)
	if len(src) == 0 {
		return nil, nil
	}
	out := make([]LearningUpdate, len(src))
	for i, u := range src {
		out[i] = cloneLearningUpdate(u)
	}
	return out, nil
}

// RenderForRun renders all LearningUpdates collected for (account, runID) into
// a tenant-scoped ChatReport.
func (c *ReportCollector) RenderForRun(ctx context.Context, runID string) (ChatReport, error) {
	updates, err := c.List(ctx, runID)
	if err != nil {
		return ChatReport{}, err
	}
	return RenderChatReport(ctx, updates)
}

func cloneLearningUpdate(u LearningUpdate) LearningUpdate {
	if len(u.Diff.Hunks) > 0 {
		u.Diff.Hunks = slices.Clone(u.Diff.Hunks)
	}
	if len(u.Actions) > 0 {
		u.Actions = slices.Clone(u.Actions)
	}
	return u
}
