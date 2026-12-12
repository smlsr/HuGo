package extras

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultInlineThreshold is the maximum number of granted tools sent inline before
	// switching to tools_search + DefaultRecentToolsLimit (docs/spec/DESIGN.md §12).
	DefaultInlineThreshold = contextasm.DefaultMaxInlineTools // 40

	// DefaultRecentToolsLimit is the number of most recently used tools sent alongside
	// tools_search when granted tools exceed DefaultInlineThreshold (docs/spec/DESIGN.md §12).
	DefaultRecentToolsLimit = contextasm.DefaultRecentToolsLimit // 15

	// ToolsSearchToolName is the canonical name of the on-demand tool discovery tool.
	ToolsSearchToolName = contextasm.ToolsSearchToolName // "tools_search"

	// DefaultSearchLimit is the default maximum results returned by tools_search.
	DefaultSearchLimit = 10

	// MaxSearchLimit caps the limit parameter accepted by tools_search.
	MaxSearchLimit = 25
)

var toolsSearchInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"limit":{"description":"Maximum number of matching tools to return (default 10, max 25).","maximum":25,"minimum":1,"type":"integer"},"query":{"description":"Keywords describing the capability or tool needed.","type":"string"}},"required":["query"],"type":"object"}`)

// ToolsSearchSpec returns the canonical ports.ToolSpec for `tools_search`.
func ToolsSearchSpec() ports.ToolSpec {
	return ports.ToolSpec{
		Name:        ToolsSearchToolName,
		Description: "Search all granted tools by keyword and load matching tool schemas on demand.",
		InputSchema: append(json.RawMessage(nil), toolsSearchInputSchema...),
	}
}

// GrantedToolsProvider returns the full set of granted tool specs visible to botID
// within the caller's tenant account.
type GrantedToolsProvider interface {
	GrantedTools(ctx context.Context, botID string) ([]ports.ToolSpec, error)
}

// GrantedToolsFunc adapts a function into a GrantedToolsProvider.
type GrantedToolsFunc func(ctx context.Context, botID string) ([]ports.ToolSpec, error)

// GrantedTools invokes f(ctx, botID).
func (f GrantedToolsFunc) GrantedTools(ctx context.Context, botID string) ([]ports.ToolSpec, error) {
	if f == nil {
		return nil, fmt.Errorf("%w: granted tools provider is nil", ports.ErrInvalidInput)
	}
	return f(ctx, botID)
}

// BudgetConfig configures a ToolBudgeter.
type BudgetConfig struct {
	// InlineThreshold overrides DefaultInlineThreshold (40) when positive.
	InlineThreshold int
	// RecentLimit overrides DefaultRecentToolsLimit (15) when positive.
	RecentLimit int
	// MaxSchemaTokens optionally enforces a token budget over exposed tool schemas.
	// Zero disables token-based trimming (only the tool-count threshold applies).
	MaxSchemaTokens int
	// Clock controls MRU timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock
	// Telemetry supplies optional OTel tracer and structured logger.
	Telemetry *telemetry.Providers
	// Scrub optionally applies additional secret redaction to tool descriptions.
	Scrub func(string) string
}

// BudgetSelection reports the deterministic tool set selected for a model turn.
type BudgetSelection struct {
	Tools           []ports.ToolSpec `json:"tools"`
	TotalGranted    int              `json:"total_granted"`
	Budgeted        bool             `json:"budgeted"`
	IncludesSearch  bool             `json:"includes_search"`
	EstimatedTokens int              `json:"estimated_tokens"`
	RecentIncluded  []string         `json:"recent_included,omitempty"`
}

// SearchMatch represents one ranked match returned by `tools_search`.
type SearchMatch struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	Score       int             `json:"score"`
}

type botUsageKey struct {
	accountID string
	botID     string
}

type toolUseStamp struct {
	seq  uint64
	used time.Time
}

// ToolBudgeter tracks per-bot MRU tool usage, enforces HUGO's 40-tool inline budget
// (`tools_search` + 15 most recently used = 16 tool specs) plus optional schema token
// budgeting, integrates with contextasm.Assemble, and provides the `tools_search` handler.
type ToolBudgeter struct {
	inlineThreshold int
	recentLimit     int
	maxSchemaTokens int
	clock           ports.Clock
	tracer          trace.Tracer
	logger          *slog.Logger
	scrubFn         func(string) string

	mu    sync.RWMutex
	seq   uint64
	usage map[botUsageKey]map[string]toolUseStamp
}

// NewToolBudgeter constructs a ToolBudgeter from cfg.
func NewToolBudgeter(cfg BudgetConfig) *ToolBudgeter {
	threshold := cfg.InlineThreshold
	if threshold <= 0 {
		threshold = DefaultInlineThreshold
	}
	recent := cfg.RecentLimit
	if recent <= 0 {
		recent = DefaultRecentToolsLimit
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	tracer, logger := resolveTelemetry(cfg.Telemetry, "hugo.mcp.extras.budget")
	return &ToolBudgeter{
		inlineThreshold: threshold,
		recentLimit:     recent,
		maxSchemaTokens: cfg.MaxSchemaTokens,
		clock:           clk,
		tracer:          tracer,
		logger:          logger,
		scrubFn:         cfg.Scrub,
		usage:           make(map[botUsageKey]map[string]toolUseStamp),
	}
}

// RecordUsage records that botID in the caller's tenant used toolName.
// Most recently used tools are prioritized in the 15-tool inline window when budgeted.
func (b *ToolBudgeter) RecordUsage(ctx context.Context, botID, toolName string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	bot := strings.TrimSpace(botID)
	name := strings.TrimSpace(toolName)
	if bot == "" || name == "" {
		return fmt.Errorf("%w: bot_id and tool_name are required", ports.ErrInvalidInput)
	}
	if name == ToolsSearchToolName {
		return nil
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	key := botUsageKey{accountID: acct, botID: bot}
	if b.usage[key] == nil {
		b.usage[key] = make(map[string]toolUseStamp)
	}
	b.seq++
	b.usage[key][name] = toolUseStamp{
		seq:  b.seq,
		used: b.clock.Now().UTC(),
	}
	return nil
}

// RecentTools returns up to limit recently used tool names for botID in the caller's
// tenant, ordered most-recent-first with deterministic tie-breaking by tool name.
func (b *ToolBudgeter) RecentTools(ctx context.Context, botID string, limit int) ([]string, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	bot := strings.TrimSpace(botID)
	if bot == "" {
		return nil, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}

	type entry struct {
		name  string
		stamp toolUseStamp
	}
	b.mu.RLock()
	byTool := b.usage[botUsageKey{accountID: acct, botID: bot}]
	items := make([]entry, 0, len(byTool))
	for name, st := range byTool {
		items = append(items, entry{name: name, stamp: st})
	}
	b.mu.RUnlock()

	sort.Slice(items, func(i, j int) bool {
		if !items[i].stamp.used.Equal(items[j].stamp.used) {
			return items[i].stamp.used.After(items[j].stamp.used)
		}
		if items[i].stamp.seq != items[j].stamp.seq {
			return items[i].stamp.seq > items[j].stamp.seq
		}
		return items[i].name < items[j].name
	})

	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.name
	}
	return out, nil
}

// Select applies HUGO's tool-budget policy to granted tools for botID:
//   - When len(granted) <= 40 (and within MaxSchemaTokens if configured), all granted tools are returned.
//   - When len(granted) > 40 (or schema tokens exceed MaxSchemaTokens), returns `tools_search`
//     plus up to 15 most recently used granted tools (16 total when >= 15 tools exist).
func (b *ToolBudgeter) Select(ctx context.Context, botID string, granted []ports.ToolSpec) (BudgetSelection, error) {
	ctx, span := b.tracer.Start(ctx, "mcp.extras.budget.select")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return BudgetSelection{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return BudgetSelection{}, err
	}

	deduped := b.canonicalizeAndDedupe(granted)
	totalGranted := len(deduped)
	if totalGranted == 0 {
		return BudgetSelection{}, nil
	}

	totalTokens := EstimateToolSpecsTokens(deduped)
	overCount := totalGranted > b.inlineThreshold
	overTokens := b.maxSchemaTokens > 0 && totalTokens > b.maxSchemaTokens

	if !overCount && !overTokens {
		sel := BudgetSelection{
			Tools:           deduped,
			TotalGranted:    totalGranted,
			Budgeted:        false,
			IncludesSearch:  hasToolNamed(deduped, ToolsSearchToolName),
			EstimatedTokens: totalTokens,
		}
		span.SetAttributes(
			attribute.Bool("mcp.budget.active", false),
			attribute.Int("mcp.budget.total_granted", totalGranted),
			attribute.Int("mcp.budget.selected", len(sel.Tools)),
		)
		logExtrasOutcome(ctx, b.logger, acct, botID, "", "budget.select", "inline")
		return sel, nil
	}

	recentNames, err := b.RecentTools(ctx, botID, 0)
	if err != nil {
		return BudgetSelection{}, err
	}

	byName := make(map[string]ports.ToolSpec, totalGranted)
	for _, t := range deduped {
		byName[t.Name] = t
	}

	searchSpec := ToolsSearchSpec()
	if existing, ok := byName[ToolsSearchToolName]; ok {
		searchSpec = existing
	}

	selected := make([]ports.ToolSpec, 0, b.recentLimit+1)
	seen := make(map[string]struct{}, b.recentLimit+1)
	recentIncluded := make([]string, 0, b.recentLimit)

	selected = append(selected, searchSpec)
	seen[ToolsSearchToolName] = struct{}{}
	usedTokens := EstimateToolSpecTokens(searchSpec)

	canFit := func(spec ports.ToolSpec) bool {
		if b.maxSchemaTokens <= 0 {
			return true
		}
		return usedTokens+EstimateToolSpecTokens(spec) <= b.maxSchemaTokens
	}

	nonSearch := 0
	for _, rn := range recentNames {
		if nonSearch >= b.recentLimit {
			break
		}
		if rn == "" || rn == ToolsSearchToolName {
			continue
		}
		if _, dup := seen[rn]; dup {
			continue
		}
		spec, ok := byName[rn]
		if !ok || !canFit(spec) {
			continue
		}
		selected = append(selected, spec)
		seen[rn] = struct{}{}
		recentIncluded = append(recentIncluded, rn)
		usedTokens += EstimateToolSpecTokens(spec)
		nonSearch++
	}

	// Deterministically pad up to recentLimit from remaining sorted granted tools.
	for _, spec := range deduped {
		if nonSearch >= b.recentLimit {
			break
		}
		if _, dup := seen[spec.Name]; dup {
			continue
		}
		if !canFit(spec) {
			continue
		}
		selected = append(selected, spec)
		seen[spec.Name] = struct{}{}
		usedTokens += EstimateToolSpecTokens(spec)
		nonSearch++
	}

	sort.Slice(selected, func(i, j int) bool {
		return selected[i].Name < selected[j].Name
	})

	sel := BudgetSelection{
		Tools:           selected,
		TotalGranted:    totalGranted,
		Budgeted:        true,
		IncludesSearch:  true,
		EstimatedTokens: usedTokens,
		RecentIncluded:  recentIncluded,
	}

	span.SetAttributes(
		attribute.Bool("mcp.budget.active", true),
		attribute.Int("mcp.budget.total_granted", totalGranted),
		attribute.Int("mcp.budget.selected", len(sel.Tools)),
		attribute.Int("mcp.budget.estimated_tokens", sel.EstimatedTokens),
	)
	logExtrasOutcome(ctx, b.logger, acct, botID, "", "budget.select", "budgeted")
	return sel, nil
}

// AssembleContextInput applies tool budgeting to in and prepares it for contextasm.Assemble.
// When len(in.Tools) > 40, the returned Input carries the exact 16 selected tool specs
// (including `tools_search`) and MRU ordering so contextasm.Assemble produces a byte-deterministic
// TurnRequest with 16 tools.
func (b *ToolBudgeter) AssembleContextInput(ctx context.Context, botID string, in contextasm.Input) (contextasm.Input, BudgetSelection, error) {
	sel, err := b.Select(ctx, botID, in.Tools)
	if err != nil {
		return contextasm.Input{}, BudgetSelection{}, err
	}
	prepared := in
	prepared.Tools = cloneSpecs(sel.Tools)
	prepared.RecentToolNames = append([]string(nil), sel.RecentIncluded...)
	prepared.MaxInlineTools = b.inlineThreshold
	prepared.RecentToolsLimit = b.recentLimit
	return prepared, sel, nil
}

// Search performs a deterministic keyword search over granted tools, matching tool
// names, server namespaces, descriptions, and JSON Schema property names.
func (b *ToolBudgeter) Search(
	ctx context.Context,
	botID string,
	granted []ports.ToolSpec,
	query string,
	limit int,
) ([]SearchMatch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, err
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("%w: query is required", ports.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > MaxSearchLimit {
		limit = MaxSearchLimit
	}

	deduped := b.canonicalizeAndDedupe(granted)
	terms := tokenizeQuery(q)
	lowerQ := strings.ToLower(q)

	matches := make([]SearchMatch, 0)
	for _, spec := range deduped {
		if spec.Name == ToolsSearchToolName {
			continue
		}
		score := scoreToolMatch(spec, lowerQ, terms)
		if score <= 0 {
			continue
		}
		matches = append(matches, SearchMatch{
			Name:        spec.Name,
			Description: spec.Description,
			InputSchema: append(json.RawMessage(nil), spec.InputSchema...),
			Score:       score,
		})
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		return matches[i].Name < matches[j].Name
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	return matches, nil
}

// RegisterToolsSearch registers the `tools_search` built-in tool into reg backed by
// b and provider.
func (b *ToolBudgeter) RegisterToolsSearch(reg *loop.ToolRegistry, provider GrantedToolsProvider) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	if provider == nil {
		return fmt.Errorf("%w: granted tools provider is required", ports.ErrInvalidInput)
	}
	readOnlyFalse := false
	return reg.Register(
		ToolsSearchToolName,
		b.NewToolsSearchHandler(provider),
		&ports.ToolAnnotations{
			Title:           "Tools Search",
			ReadOnlyHint:    true,
			DestructiveHint: &readOnlyFalse,
			IdempotentHint:  true,
			OpenWorldHint:   &readOnlyFalse,
		},
		loop.WithDescription(ToolsSearchSpec().Description),
		loop.WithInputSchema(toolsSearchInputSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithActionKind(ports.ActionKindRead),
	)
}

// NewToolsSearchHandler returns a loop.ToolHandler implementing `tools_search`.
// Matched tools are recorded into the bot's MRU usage table so subsequent turns
// automatically surface them inline without repeating searches.
func (b *ToolBudgeter) NewToolsSearchHandler(provider GrantedToolsProvider) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		ctx, span := b.tracer.Start(ctx, "mcp.extras.budget.tools_search")
		defer span.End()

		if err := ctx.Err(); err != nil {
			return loop.ToolResult{Content: "cancelled", IsError: true}, err
		}
		acct := strings.TrimSpace(tc.AccountID)
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			if acct != "" && acct != ctxAcct {
				return loop.ToolResult{Content: "invalid account context", IsError: true}, ports.ErrInvalidInput
			}
			acct = ctxAcct
		} else if acct != "" {
			ctx = ports.WithAccount(ctx, acct)
		} else if _, err := ports.RequireAccount(ctx); err != nil {
			return loop.ToolResult{Content: "missing account context", IsError: true}, err
		}

		var args struct {
			Query string `json:"query"`
			Limit int    `json:"limit,omitempty"`
		}
		if err := decodeStrictJSON(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{Content: "invalid tools_search arguments", IsError: true}, err
		}

		granted, err := provider.GrantedTools(ctx, tc.BotID)
		if err != nil {
			span.RecordError(err)
			return loop.ToolResult{Content: "failed to load granted tools", IsError: true}, err
		}

		matches, err := b.Search(ctx, tc.BotID, granted, args.Query, args.Limit)
		if err != nil {
			return loop.ToolResult{Content: err.Error(), IsError: true}, err
		}

		// Promote discovered tools into MRU so the next step can invoke them inline.
		for i := len(matches) - 1; i >= 0; i-- {
			_ = b.RecordUsage(ctx, tc.BotID, matches[i].Name)
		}

		payload := struct {
			Matches      []SearchMatch `json:"matches"`
			TotalGranted int           `json:"total_granted"`
		}{
			Matches:      matches,
			TotalGranted: len(granted),
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			return loop.ToolResult{Content: "failed to encode search matches", IsError: true}, err
		}

		span.SetAttributes(attribute.Int("mcp.budget.search_matches", len(matches)))
		logExtrasOutcome(ctx, b.logger, acct, tc.BotID, tc.RunID, "budget.tools_search", "ok")
		return loop.ToolResult{
			Content: string(encoded),
			Summary: fmt.Sprintf("tools_search returned %d match(es)", len(matches)),
		}, nil
	}
}

// EstimateToolSpecTokens estimates the prompt token cost of one ToolSpec (ceil(bytes / 4) + overhead).
func EstimateToolSpecTokens(spec ports.ToolSpec) int {
	bytesLen := len(spec.Name) + len(spec.Description) + len(spec.InputSchema)
	if bytesLen == 0 {
		return 0
	}
	return (bytesLen+3)/4 + 8
}

// EstimateToolSpecsTokens returns the total estimated token footprint of specs.
func EstimateToolSpecsTokens(specs []ports.ToolSpec) int {
	total := 0
	for _, s := range specs {
		total += EstimateToolSpecTokens(s)
	}
	return total
}

func (b *ToolBudgeter) canonicalizeAndDedupe(raw []ports.ToolSpec) []ports.ToolSpec {
	if len(raw) == 0 {
		return nil
	}
	cleaned := make([]ports.ToolSpec, 0, len(raw))
	for _, t := range raw {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			continue
		}
		cleaned = append(cleaned, ports.ToolSpec{
			Name:        name,
			Description: sanitizeServerText(t.Description, b.scrubFn, 2048),
			InputSchema: canonicalJSONBytes(t.InputSchema),
		})
	}
	if len(cleaned) == 0 {
		return nil
	}
	sort.Slice(cleaned, func(i, j int) bool {
		if cleaned[i].Name != cleaned[j].Name {
			return cleaned[i].Name < cleaned[j].Name
		}
		if cleaned[i].Description != cleaned[j].Description {
			return cleaned[i].Description < cleaned[j].Description
		}
		return bytes.Compare(cleaned[i].InputSchema, cleaned[j].InputSchema) < 0
	})

	deduped := make([]ports.ToolSpec, 0, len(cleaned))
	for _, t := range cleaned {
		if len(deduped) > 0 && deduped[len(deduped)-1].Name == t.Name {
			continue
		}
		deduped = append(deduped, t)
	}
	return deduped
}

func scoreToolMatch(spec ports.ToolSpec, lowerQuery string, terms []string) int {
	nameLower := strings.ToLower(spec.Name)
	descLower := strings.ToLower(spec.Description)
	propNamesLower := extractSchemaPropertyNames(spec.InputSchema)

	score := 0
	if nameLower == lowerQuery {
		score += 100
	} else if strings.HasPrefix(nameLower, lowerQuery) {
		score += 50
	} else if strings.Contains(nameLower, lowerQuery) {
		score += 30
	}
	if descLower != "" && strings.Contains(descLower, lowerQuery) {
		score += 15
	}

	nameParts := strings.FieldsFunc(nameLower, func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || r == ':' || r == '/'
	})
	for _, term := range terms {
		if term == "" {
			continue
		}
		if strings.Contains(nameLower, term) {
			score += 12
		}
		for _, np := range nameParts {
			if np == term {
				score += 10
				break
			}
		}
		if descLower != "" && strings.Contains(descLower, term) {
			score += 5
		}
		for _, pn := range propNamesLower {
			if pn == term || strings.Contains(pn, term) {
				score += 3
				break
			}
		}
	}
	return score
}

func extractSchemaPropertyNames(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var obj struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil || len(obj.Properties) == 0 {
		return nil
	}
	names := make([]string, 0, len(obj.Properties))
	for k := range obj.Properties {
		names = append(names, strings.ToLower(k))
	}
	sort.Strings(names)
	return names
}

func tokenizeQuery(q string) []string {
	parts := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		if _, dup := seen[p]; !dup {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	return out
}

func hasToolNamed(specs []ports.ToolSpec, name string) bool {
	for _, s := range specs {
		if s.Name == name {
			return true
		}
	}
	return false
}

func cloneSpecs(in []ports.ToolSpec) []ports.ToolSpec {
	if len(in) == 0 {
		return nil
	}
	out := make([]ports.ToolSpec, len(in))
	for i, s := range in {
		cp := s
		if len(s.InputSchema) > 0 {
			cp.InputSchema = append(json.RawMessage(nil), s.InputSchema...)
		}
		out[i] = cp
	}
	return out
}

func decodeStrictJSON(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("%w: arguments must be a JSON object", ports.ErrInvalidInput)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: malformed tool arguments", ports.ErrInvalidInput)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing data in tool arguments", ports.ErrInvalidInput)
	}
	return nil
}
