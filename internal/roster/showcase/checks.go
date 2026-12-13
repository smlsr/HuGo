package showcase

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/routines/run"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Pre-AI check kinds showcase templates declare under a trigger's
// `spec.checks`. A quiet tick (no check passes) makes zero model calls.
const (
	// CheckUpcomingEvents passes when a calendar read tool returns an event
	// that starts within the lead window and (optionally) has an attendee
	// outside the internal domains. It stands in for the missing
	// calendar-relative trigger (GAP-REPORT G-048).
	CheckUpcomingEvents = "upcoming_events"
	// CheckConnectorThreshold passes when a connector read tool returns an item
	// whose numeric field crosses a threshold (fare below $780, failed invoice
	// above the enterprise floor, churned subscriptions).
	CheckConnectorThreshold = "connector_threshold"
)

// KnownCheckKinds lists the check kinds RegisterChecks installs.
func KnownCheckKinds() []string {
	return []string{CheckUpcomingEvents, CheckConnectorThreshold}
}

// ToolCaller invokes a read-only connector tool on behalf of a bot and returns
// its structured JSON result. Implementations route through the bot's MCP
// sessions; tests use fixture-backed fakes.
type ToolCaller interface {
	CallTool(ctx context.Context, accountID, botID, tool string, args map[string]any) (json.RawMessage, error)
}

// ToolCallerFunc adapts a function to ToolCaller.
type ToolCallerFunc func(ctx context.Context, accountID, botID, tool string, args map[string]any) (json.RawMessage, error)

// CallTool invokes f.
func (f ToolCallerFunc) CallTool(ctx context.Context, accountID, botID, tool string, args map[string]any) (json.RawMessage, error) {
	return f(ctx, accountID, botID, tool, args)
}

// RegisterChecks installs the showcase check kinds into reg. readOnly reports
// whether a tool name is a read-only binding; checks refuse any other tool so a
// pre-AI check can never cause a side effect outside policy.Decide.
func RegisterChecks(reg *run.CheckRegistry, caller ToolCaller, readOnly func(tool string) bool) error {
	if reg == nil || caller == nil || readOnly == nil {
		return fmt.Errorf("%w: check registry, tool caller and read-only predicate are required", ports.ErrInvalidInput)
	}
	if err := reg.Register(CheckUpcomingEvents, run.CheckFunc(func(ctx context.Context, in run.CheckInput) (run.CheckOutcome, error) {
		return runUpcomingEvents(ctx, caller, readOnly, in)
	})); err != nil {
		return err
	}
	return reg.Register(CheckConnectorThreshold, run.CheckFunc(func(ctx context.Context, in run.CheckInput) (run.CheckOutcome, error) {
		return runConnectorThreshold(ctx, caller, readOnly, in)
	}))
}

// UpcomingEventsConfig is the `config` of an upcoming_events check.
type UpcomingEventsConfig struct {
	Tool            string         `json:"tool"`
	Args            map[string]any `json:"args,omitempty"`
	LeadMinutes     int            `json:"lead_minutes"`
	WindowMinutes   int            `json:"window_minutes"`
	InternalDomains []string       `json:"internal_domains,omitempty"`
	RequireExternal bool           `json:"require_external"`
}

// ThresholdConfig is the `config` of a connector_threshold check.
type ThresholdConfig struct {
	Tool         string         `json:"tool"`
	Args         map[string]any `json:"args,omitempty"`
	ItemsPath    string         `json:"items_path,omitempty"`
	KeyField     string         `json:"key_field"`
	ValueField   string         `json:"value_field"`
	Op           string         `json:"op"`
	Threshold    float64        `json:"threshold"`
	Match        map[string]any `json:"match,omitempty"`
	SummaryField string         `json:"summary_field,omitempty"`
	MinItems     int            `json:"min_items,omitempty"`
}

// ValidateCheck validates one declarative check (kind + config) against the
// template's tool bindings.
func ValidateCheck(kind string, config json.RawMessage, readOnly func(tool string) bool) error {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case CheckUpcomingEvents:
		var cfg UpcomingEventsConfig
		if err := decodeStrict(config, &cfg); err != nil {
			return err
		}
		return cfg.validate(readOnly)
	case CheckConnectorThreshold:
		var cfg ThresholdConfig
		if err := decodeStrict(config, &cfg); err != nil {
			return err
		}
		return cfg.validate(readOnly)
	default:
		return fmt.Errorf("%w: unknown check kind %q (known: %s)", ErrInvalidManifest, kind, strings.Join(KnownCheckKinds(), ", "))
	}
}

func decodeStrict(raw json.RawMessage, into any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("%w: check config: %v", ErrInvalidManifest, err)
	}
	return nil
}

func (c UpcomingEventsConfig) validate(readOnly func(string) bool) error {
	if !readOnly(c.Tool) {
		return fmt.Errorf("%w: upcoming_events tool %q must be a read-only binding", ErrInvalidManifest, c.Tool)
	}
	if c.LeadMinutes < 1 || c.LeadMinutes > 24*60 {
		return fmt.Errorf("%w: upcoming_events lead_minutes must be 1..1440", ErrInvalidManifest)
	}
	if c.WindowMinutes < 1 || c.WindowMinutes > 24*60 {
		return fmt.Errorf("%w: upcoming_events window_minutes must be 1..1440", ErrInvalidManifest)
	}
	if c.RequireExternal && len(c.InternalDomains) == 0 {
		return fmt.Errorf("%w: upcoming_events require_external needs internal_domains", ErrInvalidManifest)
	}
	return nil
}

func (c ThresholdConfig) validate(readOnly func(string) bool) error {
	if !readOnly(c.Tool) {
		return fmt.Errorf("%w: connector_threshold tool %q must be a read-only binding", ErrInvalidManifest, c.Tool)
	}
	if strings.TrimSpace(c.KeyField) == "" || strings.TrimSpace(c.ValueField) == "" {
		return fmt.Errorf("%w: connector_threshold key_field and value_field are required", ErrInvalidManifest)
	}
	if _, err := compareOp(c.Op); err != nil {
		return err
	}
	if math.IsNaN(c.Threshold) || math.IsInf(c.Threshold, 0) {
		return fmt.Errorf("%w: connector_threshold threshold must be finite", ErrInvalidManifest)
	}
	if c.MinItems < 0 {
		return fmt.Errorf("%w: connector_threshold min_items must be >= 0", ErrInvalidManifest)
	}
	return nil
}

func compareOp(op string) (func(a, b float64) bool, error) {
	switch op {
	case "lt":
		return func(a, b float64) bool { return a < b }, nil
	case "lte":
		return func(a, b float64) bool { return a <= b }, nil
	case "gt":
		return func(a, b float64) bool { return a > b }, nil
	case "gte":
		return func(a, b float64) bool { return a >= b }, nil
	case "eq":
		return func(a, b float64) bool { return a == b }, nil
	default:
		return nil, fmt.Errorf("%w: connector_threshold op %q must be lt, lte, gt, gte or eq", ErrInvalidManifest, op)
	}
}

func runUpcomingEvents(ctx context.Context, caller ToolCaller, readOnly func(string) bool, in run.CheckInput) (run.CheckOutcome, error) {
	var cfg UpcomingEventsConfig
	if err := decodeStrict(in.Spec.Config, &cfg); err != nil {
		return run.CheckOutcome{}, err
	}
	if err := cfg.validate(readOnly); err != nil {
		return run.CheckOutcome{}, err
	}
	raw, err := caller.CallTool(ctx, in.AccountID, in.Routine.BotID, cfg.Tool, cfg.Args)
	if err != nil {
		return run.CheckOutcome{}, fmt.Errorf("showcase: %s: %w", cfg.Tool, err)
	}
	var payload struct {
		Events []struct {
			ID        string `json:"id"`
			Title     string `json:"title"`
			Start     string `json:"start"`
			Attendees []struct {
				Email string `json:"email"`
			} `json:"attendees"`
		} `json:"events"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return run.CheckOutcome{}, fmt.Errorf("showcase: %s result: %w", cfg.Tool, err)
	}
	now := in.ScheduledAt
	horizon := now.Add(time.Duration(cfg.LeadMinutes+cfg.WindowMinutes) * time.Minute)
	internal := make(map[string]struct{}, len(cfg.InternalDomains))
	for _, d := range cfg.InternalDomains {
		internal[strings.ToLower(strings.TrimSpace(d))] = struct{}{}
	}
	out := run.CheckOutcome{Kind: CheckUpcomingEvents}
	for _, ev := range payload.Events {
		start, err := time.Parse(time.RFC3339, ev.Start)
		if err != nil || ev.ID == "" {
			continue
		}
		if !start.After(now) || start.After(horizon) {
			continue
		}
		external := 0
		for _, a := range ev.Attendees {
			_, domain, ok := strings.Cut(strings.ToLower(a.Email), "@")
			if !ok {
				continue
			}
			if _, isInternal := internal[domain]; !isInternal {
				external++
			}
		}
		if cfg.RequireExternal && external == 0 {
			continue
		}
		body, _ := json.Marshal(map[string]any{"event_id": ev.ID, "title": ev.Title, "start": ev.Start, "external_attendees": external})
		out.Items = append(out.Items, run.CheckCandidate{
			Key:     "event:" + ev.ID,
			Summary: fmt.Sprintf("%s at %s (%d external attendees)", ev.Title, start.UTC().Format(time.RFC3339), external),
			Payload: body,
		})
	}
	out.Passed = len(out.Items) > 0
	out.Summary = fmt.Sprintf("%d upcoming meetings within %d minutes", len(out.Items), cfg.LeadMinutes+cfg.WindowMinutes)
	return out, nil
}

func runConnectorThreshold(ctx context.Context, caller ToolCaller, readOnly func(string) bool, in run.CheckInput) (run.CheckOutcome, error) {
	var cfg ThresholdConfig
	if err := decodeStrict(in.Spec.Config, &cfg); err != nil {
		return run.CheckOutcome{}, err
	}
	if err := cfg.validate(readOnly); err != nil {
		return run.CheckOutcome{}, err
	}
	cmp, _ := compareOp(cfg.Op)
	raw, err := caller.CallTool(ctx, in.AccountID, in.Routine.BotID, cfg.Tool, cfg.Args)
	if err != nil {
		return run.CheckOutcome{}, fmt.Errorf("showcase: %s: %w", cfg.Tool, err)
	}
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		return run.CheckOutcome{}, fmt.Errorf("showcase: %s result: %w", cfg.Tool, err)
	}
	items, ok := lookupPath(root, cfg.ItemsPath).([]any)
	if !ok {
		return run.CheckOutcome{}, fmt.Errorf("%w: %s result has no array at %q", ports.ErrInvalidInput, cfg.Tool, cfg.ItemsPath)
	}
	out := run.CheckOutcome{Kind: CheckConnectorThreshold}
	for _, it := range items {
		obj, ok := it.(map[string]any)
		if !ok || !matches(obj, cfg.Match) {
			continue
		}
		value, ok := toFloat(lookupPath(obj, cfg.ValueField))
		if !ok || !cmp(value, cfg.Threshold) {
			continue
		}
		key := fmt.Sprint(lookupPath(obj, cfg.KeyField))
		valueText := strconv.FormatFloat(value, 'f', -1, 64)
		label := key
		if cfg.SummaryField != "" {
			label = fmt.Sprint(lookupPath(obj, cfg.SummaryField))
		}
		body, _ := json.Marshal(obj)
		out.Items = append(out.Items, run.CheckCandidate{
			// The value is part of the key so a further move (a lower fare)
			// alerts again while an unchanged item stays deduplicated.
			Key:     key + "@" + valueText,
			Summary: fmt.Sprintf("%s: %s=%s (%s %s)", label, cfg.ValueField, valueText, cfg.Op, strconv.FormatFloat(cfg.Threshold, 'f', -1, 64)),
			Payload: body,
		})
	}
	sort.SliceStable(out.Items, func(i, j int) bool { return out.Items[i].Key < out.Items[j].Key })
	minItems := max(cfg.MinItems, 1)
	out.Passed = len(out.Items) >= minItems
	out.Summary = fmt.Sprintf("%d items %s %s on %s", len(out.Items), cfg.Op, strconv.FormatFloat(cfg.Threshold, 'f', -1, 64), cfg.ValueField)
	return out, nil
}

func lookupPath(v any, path string) any {
	path = strings.TrimSpace(path)
	if path == "" {
		return v
	}
	cur := v
	for _, part := range strings.Split(path, ".") {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = obj[part]
	}
	return cur
}

func matches(obj map[string]any, match map[string]any) bool {
	for k, want := range match {
		if fmt.Sprint(lookupPath(obj, k)) != fmt.Sprint(want) {
			return false
		}
	}
	return true
}

func toFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(t, 64)
		return f, err == nil
	default:
		return 0, false
	}
}
