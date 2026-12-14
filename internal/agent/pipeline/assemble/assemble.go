// Package assemble implements Stage 4 (`assemble`) of the HUGO run pipeline
// (CAP-AGENT-PIPELINE-04, docs/spec/PROMPTS.md, G12/G13/G15).
//
// It resolves the per-turn local clock (`task -> bot -> user -> account -> UTC`)
// into `turn.clock` (always `user_prefix`), renders active scenario slots in
// canonical `(placement, order)` order, places a single `ephemeral` cache
// breakpoint on the final `system_stable` block, computes a deterministic
// `prompt_pack_sha` (G15), scrubs secrets to `[secret:<name>]`, and records
// OTel `hugo.prompt.pack.bytes` per placement (zero IDs).
package assemble

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/internal/agent/prompts"
	"github.com/hugo-ai/hugo/internal/agent/prompts/catalog"
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	promptreg "github.com/hugo-ai/hugo/internal/agent/prompts/registry"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
	promptstore "github.com/hugo-ai/hugo/internal/store/prompts"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

// Scenario identifies the run scenario assembled by Stage 4.
type Scenario string

const (
	ScenarioChat          Scenario = "chat"
	ScenarioChannel       Scenario = "channel"
	ScenarioBoard         Scenario = "board"
	ScenarioDirectMessage Scenario = "direct_message"
	ScenarioDelegate      Scenario = "delegate"
	ScenarioRoutine       Scenario = "routine"
	ScenarioSubagent      Scenario = "subagent"
	ScenarioSideCall      Scenario = "side_call"
)

// ClockInput provides the candidate timezone chain and timestamps for `turn.clock`.
type ClockInput struct {
	Now               time.Time
	ExplicitTimezone  string // preview override, highest precedence when valid
	TaskTimezone      string
	BotTimezone       string
	UserTimezone      string
	AccountTimezone   string
	PreviousMessageAt *time.Time
}

// ClockContext is the resolved local clock passed to `turn.clock`.
type ClockContext struct {
	NowISO            string `json:"now_iso"`
	UTC               string `json:"utc"`
	Date              string `json:"date"`
	Time              string `json:"time"`
	Weekday           string `json:"weekday"`
	TZ                string `json:"tz"`
	Offset            string `json:"offset"`
	UTCOffset         string `json:"utc_offset"`
	Source            string `json:"source"`
	PreviousMessageAt string `json:"previous_message_at,omitempty"`
	Gap               string `json:"gap,omitempty"`
	GapHuman          string `json:"gap_human,omitempty"`
}

// ResolveClock resolves the timezone chain `explicit -> task -> bot -> user -> account -> UTC`
// and formats human-readable local time fields plus inter-message gap.
func ResolveClock(in ClockInput) (ClockContext, []string) {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}

	candidates := []struct {
		source string
		tz     string
	}{
		{"explicit", in.ExplicitTimezone},
		{"task", in.TaskTimezone},
		{"bot", in.BotTimezone},
		{"user", in.UserTimezone},
		{"account", in.AccountTimezone},
	}

	loc := time.UTC
	tzName := "UTC"
	source := "utc"
	var warnings []string

	for _, c := range candidates {
		trimmed := strings.TrimSpace(c.tz)
		if trimmed == "" {
			continue
		}
		loaded, err := time.LoadLocation(trimmed)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("invalid %s timezone %q; falling back", c.source, trimmed))
			continue
		}
		loc = loaded
		tzName = loaded.String()
		source = c.source
		break
	}

	localNow := now.In(loc)
	offsetStr := localNow.Format("-07:00")
	out := ClockContext{
		NowISO:    localNow.Format(time.RFC3339),
		UTC:       now.UTC().Format(time.RFC3339),
		Date:      localNow.Format("2006-01-02"),
		Time:      localNow.Format("15:04"),
		Weekday:   localNow.Weekday().String(),
		TZ:        tzName,
		Offset:    offsetStr,
		UTCOffset: offsetStr,
		Source:    source,
	}

	if in.PreviousMessageAt != nil && !in.PreviousMessageAt.IsZero() {
		prevLocal := in.PreviousMessageAt.In(loc)
		out.PreviousMessageAt = prevLocal.Format(time.RFC3339)
		if d := localNow.Sub(prevLocal); d > 0 {
			gap := formatHumanGap(d)
			out.Gap = gap
			out.GapHuman = gap
		}
	}

	return out, warnings
}

func formatHumanGap(d time.Duration) string {
	if d < time.Minute {
		secs := int(d.Seconds())
		if secs <= 1 {
			return "1s"
		}
		return fmt.Sprintf("%ds", secs)
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		if m == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh %dm", h, m)
	}
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	if hours == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd %dh", days, hours)
}

// NamedSecret aliases render.NamedSecret so callers can pass duplicate or
// unnamed secrets without map-key collision (#2).
type NamedSecret = render.NamedSecret

// Request carries all inputs to Stage 4 assembly or dry-run preview.
type Request struct {
	Scenario          Scenario
	Scope             collab.PromptScope
	Clock             ClockInput
	Vars              map[string]any
	Secrets           []NamedSecret
	SlotIDs           []string // optional explicit slot list override
	DraftOverrideIDs  []string // preview-only draft overlay IDs (requires *promptreg.Resolver)
	IncludeEmptySlots bool
}

// RenderedBlock represents one rendered slot in an assembled PromptPack.
type RenderedBlock struct {
	SlotID          string
	Placement       collab.PromptPlacement
	Order           int
	Text            string
	Checksum        string
	Bytes           int
	EstimatedTokens int
	Truncated       bool
	Redactions      int
	CacheControl    string
	Layers          []collab.PromptLayer
}

// PromptPack is the deterministic assembled output of Stage 4 (`assemble`).
type PromptPack struct {
	Scenario             Scenario
	Blocks               []RenderedBlock
	PackSHA              string
	RenderedAt           time.Time
	Timezone             string
	TimezoneSource       string
	TotalEstimatedTokens int
	Warnings             []string
}

// ToTurnBlocks converts the PromptPack into provider-ready ContentBlocks split
// by system (`system_stable` with ephemeral breakpoint + `system_volatile`),
// `user_prefix`, and `user_suffix`.
func (p PromptPack) ToTurnBlocks() (system []ports.ContentBlock, userPrefix []ports.ContentBlock, userSuffix []ports.ContentBlock) {
	for _, b := range p.Blocks {
		if strings.TrimSpace(b.Text) == "" {
			continue
		}
		cb := ports.ContentBlock{
			Kind:         ports.BlockKindText,
			Text:         b.Text,
			CacheControl: b.CacheControl,
		}
		switch b.Placement {
		case collab.PlacementSystemStable, collab.PlacementSystemVolatile:
			system = append(system, cb)
		case collab.PlacementUserPrefix:
			userPrefix = append(userPrefix, cb)
		case collab.PlacementUserSuffix:
			userSuffix = append(userSuffix, cb)
		}
	}
	return system, userPrefix, userSuffix
}

// Config configures an Assembler.
type Config struct {
	Resolver  collab.PromptResolver
	Calendar  collab.CalendarWindow
	Clock     ports.Clock
	Telemetry *telemetry.Providers
}

// Assembler renders active slots for a scenario into a deterministic PromptPack.
type Assembler struct {
	resolver  collab.PromptResolver
	calendar  collab.CalendarWindow
	clock     ports.Clock
	packBytes telemetry.Float64Histogram
}

// New constructs an Assembler from cfg.
func New(cfg Config) *Assembler {
	res := cfg.Resolver
	if res == nil {
		res = prompts.NewDefaultResolver()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	var pb telemetry.Float64Histogram
	if cfg.Telemetry != nil && cfg.Telemetry.MeterProvider != nil {
		if h, err := telemetry.NewPromptPackBytes(cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)); err == nil {
			pb = h
		}
	}
	return &Assembler{
		resolver:  res,
		calendar:  cfg.Calendar,
		clock:     clk,
		packBytes: pb,
	}
}

// Assemble executes Stage 4 prompt assembly for req.
func (a *Assembler) Assemble(ctx context.Context, req Request) (PromptPack, error) {
	now := req.Clock.Now
	if now.IsZero() {
		now = a.clock.Now().UTC()
	}
	clockIn := req.Clock
	clockIn.Now = now

	// If a CalendarWindow port is configured and no explicit TZ was forced, let it
	// supply the resolved timezone chain when Task/Bot/User/Account are empty.
	if a.calendar != nil && clockIn.ExplicitTimezone == "" && clockIn.TaskTimezone == "" &&
		clockIn.BotTimezone == "" && clockIn.UserTimezone == "" && clockIn.AccountTimezone == "" {
		if lc, err := a.calendar.Clock(ctx, req.Scope.BotID, req.Scope.TaskSlug, "", now); err == nil && lc.Timezone != "" {
			switch lc.TimezoneSource {
			case collab.TimezoneSourceOverride:
				clockIn.ExplicitTimezone = lc.Timezone
			case collab.TimezoneSourceTask:
				clockIn.TaskTimezone = lc.Timezone
			case collab.TimezoneSourceBot:
				clockIn.BotTimezone = lc.Timezone
			case collab.TimezoneSourceUserProfile, "user":
				clockIn.UserTimezone = lc.Timezone
			case collab.TimezoneSourceAccount:
				clockIn.AccountTimezone = lc.Timezone
			case collab.TimezoneSourceDefault:
				// leave empty so ResolveClock falls back to UTC with source="utc"
			default:
				clockIn.AccountTimezone = lc.Timezone
			}
		}
	}

	clkCtx, warnings := ResolveClock(clockIn)

	// Merge caller vars with canonical Clock struct, Platform/Bot identity normalization,
	// and Scenario (CR-039).
	vars := deepCopyMap(req.Vars)
	if _, hasClock := vars["Clock"]; !hasClock {
		vars["Clock"] = map[string]any{
			"Local":             clkCtx.NowISO,
			"NowISO":            clkCtx.NowISO,
			"UTC":               clkCtx.UTC,
			"Date":              clkCtx.Date,
			"Time":              clkCtx.Time,
			"Weekday":           clkCtx.Weekday,
			"TZ":                clkCtx.TZ,
			"Offset":            clkCtx.Offset,
			"UTCOffset":         clkCtx.UTCOffset,
			"Source":            clkCtx.Source,
			"PreviousMessageAt": clkCtx.PreviousMessageAt,
			"Gap":               clkCtx.Gap,
			"GapHuman":          clkCtx.GapHuman,
		}
	}
	if _, hasScenario := vars["Scenario"]; !hasScenario && req.Scenario != "" {
		vars["Scenario"] = string(req.Scenario)
	}
	normalizeAssemblyVars(vars, req.Scenario)

	slotIDs := req.SlotIDs
	if len(slotIDs) == 0 {
		slotIDs = ScenarioSlots(req.Scenario)
	}

	// Resolve catalog metadata and sort deterministically by (placementOrder, order, id).
	slots := make([]catalog.Slot, 0, len(slotIDs))
	for _, id := range slotIDs {
		s, ok := catalog.Lookup(id)
		if !ok {
			warnings = append(warnings, fmt.Sprintf("unknown slot %q skipped", id))
			continue
		}
		slots = append(slots, s)
	}
	sort.Slice(slots, func(i, j int) bool {
		pi, pj := placementRank(slots[i].Placement), placementRank(slots[j].Placement)
		if pi != pj {
			return pi < pj
		}
		if slots[i].Order != slots[j].Order {
			return slots[i].Order < slots[j].Order
		}
		return slots[i].ID < slots[j].ID
	})

	blocks := make([]RenderedBlock, 0, len(slots))
	bytesByPlacement := make(map[collab.PromptPlacement]int64)
	totalTokens := 0

	regResolver, isReg := a.resolver.(*promptreg.Resolver)
	var draftOverrides []promptstore.PromptOverride
	if len(req.DraftOverrideIDs) > 0 && isReg {
		if loaded, err := regResolver.LoadDraftsByID(ctx, req.DraftOverrideIDs); err == nil {
			draftOverrides = loaded
		} else {
			warnings = append(warnings, fmt.Sprintf("draft overrides unavailable: %v", err))
		}
	}

	for _, s := range slots {
		slotVars := prepareVarsForSlot(s, vars)
		var (
			rendered collab.RenderedSlot
			err      error
		)
		if len(draftOverrides) > 0 && isReg {
			rendered, err = regResolver.RenderWithDrafts(ctx, req.Scope, s.ID, slotVars, draftOverrides...)
		} else {
			rendered, err = a.resolver.Render(ctx, req.Scope, s.ID, slotVars)
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("slot %s render skipped: %v", s.ID, err))
			continue
		}

		// Scrub named secrets and heuristic secrets to [secret:<name>].
		cleanText, redactions := scrubNamedSecrets(rendered.Text, req.Secrets)
		if strings.TrimSpace(cleanText) == "" && !req.IncludeEmptySlots {
			continue
		}
		checksum := rendered.SHA256
		if redactions > 0 {
			checksum = render.Checksum(cleanText)
		}
		byteLen := len(cleanText)
		estTokens := estimateTokens(byteLen)
		totalTokens += estTokens
		bytesByPlacement[rendered.Placement] += int64(byteLen)

		blocks = append(blocks, RenderedBlock{
			SlotID:          s.ID,
			Placement:       rendered.Placement,
			Order:           s.Order,
			Text:            cleanText,
			Checksum:        checksum,
			Bytes:           byteLen,
			EstimatedTokens: estTokens,
			Truncated:       rendered.Truncated,
			Redactions:      redactions,
			Layers:          rendered.Layers,
		})
	}

	// Mark the final non-empty system_stable block with CacheControl="ephemeral"
	// so Anthropic and OpenAI drivers place the cache breakpoint right before
	// system_volatile and never attach it to an empty slot (#6).
	lastStable := -1
	for i := range blocks {
		if blocks[i].Placement == collab.PlacementSystemStable && strings.TrimSpace(blocks[i].Text) != "" {
			lastStable = i
		}
	}
	if lastStable >= 0 {
		blocks[lastStable].CacheControl = "ephemeral"
	}

	// Record OTel hugo.prompt.pack.bytes per placement (zero IDs).
	for placement, n := range bytesByPlacement {
		a.packBytes.Record(ctx, float64(n), attribute.String("placement", string(placement)))
	}

	return PromptPack{
		Scenario:             req.Scenario,
		Blocks:               blocks,
		PackSHA:              computePackSHA(blocks),
		RenderedAt:           now.UTC(),
		Timezone:             clkCtx.TZ,
		TimezoneSource:       clkCtx.Source,
		TotalEstimatedTokens: totalTokens,
		Warnings:             warnings,
	}, nil
}

// ScenarioSlots returns the canonical slot IDs active for a given run scenario.
func ScenarioSlots(sc Scenario) []string {
	baseStable := []string{
		"core.safety",
		"core.identity",
		"core.soul",
		"core.runtime_rules",
		"core.org_rules",
		"core.model_guidance",
		"core.asking",
		"ctx.skills.index",
		"ctx.tools.inventory",
		"ctx.memory.rules",
		"learning.lasting_rules",
	}
	baseVolatile := []string{
		"ctx.memory.notes",
		"ctx.kv.pinned",
		"ctx.directory",
		"ctx.task",
	}
	baseTurn := []string{
		"turn.clock",
		"turn.calendar",
		"turn.attachments",
		"turn.recall",
	}

	switch sc {
	case ScenarioChannel:
		return concat(baseStable, baseVolatile, []string{"ctx.channel"}, baseTurn)
	case ScenarioBoard:
		return concat(baseStable, baseVolatile, []string{"ctx.board"}, baseTurn)
	case ScenarioDirectMessage:
		return concat(baseStable, baseVolatile, baseTurn, []string{"envelope.bot_message"})
	case ScenarioDelegate:
		return concat(baseStable, baseVolatile, baseTurn, []string{"envelope.assignment"})
	case ScenarioRoutine:
		return concat(baseStable, baseVolatile, baseTurn, []string{
			"run_mode.unattended",
			"routine.frame",
			"routine.late",
			"routine.check_back",
			"routine.reply_contract",
		})
	case ScenarioSubagent:
		return []string{
			"core.safety",
			"subagent.system",
			"turn.clock",
			"subagent.result_contract",
		}
	default: // chat and fallback
		return concat(baseStable, baseVolatile, baseTurn)
	}
}

func concat(slices ...[]string) []string {
	total := 0
	for _, s := range slices {
		total += len(s)
	}
	out := make([]string, 0, total)
	for _, s := range slices {
		out = append(out, s...)
	}
	return out
}

func placementRank(p collab.PromptPlacement) int {
	switch p {
	case collab.PlacementSystemStable:
		return 1
	case collab.PlacementSystemVolatile:
		return 2
	case collab.PlacementUserPrefix:
		return 3
	case collab.PlacementUserSuffix:
		return 4
	case collab.PlacementSideSystem:
		return 5
	case collab.PlacementSideUser:
		return 6
	default:
		return 99
	}
}

func prepareVarsForSlot(s catalog.Slot, all map[string]any) map[string]any {
	out := deepCopyMap(all)
	for _, v := range s.Vars {
		path := strings.TrimPrefix(strings.TrimSpace(v.Name), ".")
		if path == "" {
			continue
		}
		parts := strings.Split(path, ".")
		ensurePath(out, parts, defaultZeroForVar(v))
	}
	return out
}

// normalizeAssemblyVars fills safe non-empty identity/platform defaults, ensures
// raw opaque ULIDs never become the bot's display name, and interpolates any
// template placeholders embedded inside Bot.Instructions (CR-039).
// structuredVarNamespaces lists the known object namespaces in Request.Vars that
// callers may pass as Go structs or typed maps. Other top-level values (such as
// time.Time timestamps or render.Untrusted wrappers) are left untouched.
var structuredVarNamespaces = map[string]bool{
	"Platform":  true,
	"Bot":       true,
	"Account":   true,
	"Owner":     true,
	"User":      true,
	"Companion": true,
	"Computer":  true,
	"Routing":   true,
	"Model":     true,
	"Channel":   true,
	"Board":     true,
	"Routine":   true,
	"Task":      true,
}

func normalizeAssemblyVars(vars map[string]any, sc Scenario) {
	if vars == nil {
		return
	}
	// Convert Go struct or typed string-keyed map entries for known prompt
	// namespaces into map[string]any while leaving primitive values, time.Time,
	// and render.Untrusted structs strictly untouched.
	for k := range structuredVarNamespaces {
		v, exists := vars[k]
		if !exists || v == nil {
			continue
		}
		if _, isMap := v.(map[string]any); isMap {
			continue
		}
		if converted, ok := convertToStringAnyMap(v); ok {
			vars[k] = converted
		}
	}

	if platformMap, ok := ensureSubMap(vars, "Platform"); ok {
		if strings.TrimSpace(stringField(platformMap, "Name")) == "" {
			platformMap["Name"] = interpolate.DefaultPlatformName
		}
	}

	if botMap, ok := ensureSubMap(vars, "Bot"); ok {
		displayName := stringField(botMap, "DisplayName")
		name := stringField(botMap, "Name")
		handle := interpolate.NormalizeHandle(stringField(botMap, "Handle"))
		resolved := interpolate.ResolveDisplayName(displayName, name, handle)
		if displayName == "" || interpolate.IsRawOpaqueID(displayName) {
			botMap["DisplayName"] = resolved
		}
		if name == "" || interpolate.IsRawOpaqueID(name) {
			botMap["Name"] = resolved
		}
		if handle != "" {
			botMap["Handle"] = handle
		}
	}

	if acctMap, ok := vars["Account"].(map[string]any); ok {
		if tm := stringField(acctMap, "TenancyMode"); tm != "" {
			acctMap["TenancyMode"] = interpolate.TenancyModeFromAccountKind(tm)
		}
	}

	if sc == ScenarioRoutine {
		if strings.TrimSpace(stringField(vars, "Mode")) == "" {
			vars["Mode"] = "routine"
		}
		if strings.TrimSpace(stringField(vars, "SilentToken")) == "" {
			vars["SilentToken"] = "[SILENT]"
		}
		if strings.TrimSpace(stringField(vars, "NeedsInputToken")) == "" {
			vars["NeedsInputToken"] = "NEEDS INPUT:"
		}
		if strings.TrimSpace(stringField(vars, "FailureToken")) == "" {
			vars["FailureToken"] = "[RUN_FAILURE]"
		}
	}

	if botMap, ok := vars["Bot"].(map[string]any); ok {
		if inst := stringField(botMap, "Instructions"); inst != "" {
			botMap["Instructions"] = interpolate.RenderText(inst, vars)
		}
	}
}

// ensureSubMap returns a mutable map[string]any at root[key], creating one when
// missing or nil, or converting a struct/typed-map namespace. If root[key] is
// already a non-nil scalar value (e.g., router.engagement declaring .Bot as a
// string), it preserves the scalar and returns (nil, false).
func ensureSubMap(root map[string]any, key string) (map[string]any, bool) {
	if existing, ok := root[key]; ok && existing != nil {
		if m, ok := existing.(map[string]any); ok {
			return m, true
		}
		if converted, ok := convertToStringAnyMap(existing); ok {
			root[key] = converted
			return converted, true
		}
		return nil, false
	}
	m := make(map[string]any)
	root[key] = m
	return m, true
}

// convertToStringAnyMap preserves Go struct, *struct, and typed string-keyed map
// values supplied by callers in Request.Vars so normalization never discards
// caller-provided Bot/Platform fields.
func convertToStringAnyMap(v any) (map[string]any, bool) {
	if v == nil {
		return nil, false
	}
	// Never flatten scalar-like domain types such as time.Time or render.Untrusted.
	switch v.(type) {
	case time.Time, *time.Time, render.Untrusted, *render.Untrusted:
		return nil, false
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, false
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return nil, false
		}
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			out[iter.Key().String()] = iter.Value().Interface()
		}
		return out, true
	case reflect.Struct:
		rt := rv.Type()
		out := make(map[string]any, rt.NumField())
		for i := 0; i < rt.NumField(); i++ {
			sf := rt.Field(i)
			if !sf.IsExported() {
				continue
			}
			out[sf.Name] = rv.Field(i).Interface()
		}
		return out, true
	default:
		return nil, false
	}
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func deepCopyMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		if m, ok := v.(map[string]any); ok {
			out[k] = deepCopyMap(m)
		} else {
			out[k] = v
		}
	}
	return out
}

func ensurePath(root map[string]any, parts []string, zeroVal any) {
	if len(parts) == 0 {
		return
	}
	cur := root
	for i := 0; i < len(parts)-1; i++ {
		seg := parts[i]
		existing, ok := cur[seg]
		if !ok || existing == nil {
			next := make(map[string]any)
			cur[seg] = next
			cur = next
			continue
		}
		if nextMap, ok := existing.(map[string]any); ok {
			cur = nextMap
			continue
		}
		// Non-map value (e.g., caller supplied a Go struct) already covers this subtree.
		return
	}
	leaf := parts[len(parts)-1]
	if _, exists := cur[leaf]; !exists {
		cur[leaf] = zeroVal
	}
}

func defaultZeroForVar(v catalog.SlotVar) any {
	switch v.Type {
	case "bool":
		return false
	case "int":
		return 0
	case "list":
		return []any(nil)
	case "object":
		return map[string]any{}
	default:
		return ""
	}
}

func scrubNamedSecrets(text string, secrets []NamedSecret) (string, int) {
	return render.ScrubSecrets(text, secrets)
}

func estimateTokens(byteLen int) int {
	if byteLen <= 0 {
		return 0
	}
	return (byteLen + 3) / 4
}

// computePackSHA computes a deterministic SHA-256 fingerprint over all
// rendered blocks (G15). Same blocks and checksums always yield the same SHA.
func computePackSHA(blocks []RenderedBlock) string {
	h := sha256.New()
	for _, b := range blocks {
		_, _ = fmt.Fprintf(h, "%s|%s|%s|%d\n", b.SlotID, b.Placement, b.Checksum, b.Bytes)
	}
	return hex.EncodeToString(h.Sum(nil))
}
