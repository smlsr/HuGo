package interpolate

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	// DefaultDisplayName is used only when a bot has neither a human-readable
	// display name, name, nor handle.
	DefaultDisplayName = "HuGo Assistant"
	// DefaultPlatformName is the canonical HuGo platform label.
	DefaultPlatformName = "HuGo"
)

// Identity carries the structured runtime identity of a bot turn across
// hugod, companion execution, hugo-cloud runs, prompt previews, routines,
// channels, and delegated assignments (CR-039).
type Identity struct {
	BotID            string
	DisplayName      string
	Name             string
	Handle           string
	Title            string
	Description      string
	PlatformName     string
	AccountID        string
	AccountName      string
	AccountSlug      string
	TenancyMode      string // "individual" | "member"
	OwnerName        string
	OwnerEmail       string
	CompanionName    string
	CompanionKind    string // "companion" | "host" | "cloud" | "docker"
	RoutingMode      string // "auto" | "profile" | "direct" | "cloud"
	Model            string
	Scenario         string
	CurrentTimeUTC   string
	CurrentTimeLocal string
	Timezone         string
	UTCOffset        string
	Weekday          string
	Date             string
	Time             string
}

var (
	ulidRe = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	// Matches prefixed opaque IDs like bot_01J0..., usr_01J0..., dev_01J0...
	prefixedOpaqueIDRe = regexp.MustCompile(`^[a-z]{2,6}_[0-9A-Za-z]{16,}$`)

	// Matches mustache or Go template placeholder expressions {{ ... }}
	doubleBraceTokenRe = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)
	// Matches known single-brace placeholders like {bot_name} without mangling JSON.
	singleBraceTokenRe = regexp.MustCompile(`\{([a-zA-Z][a-zA-Z0-9_.-]{1,48})\}`)
	// Matches fenced markdown code blocks so literal examples inside ```...``` aren't stripped.
	codeFenceSplitRe = regexp.MustCompile("(?s)(```.*?```)")
)

// IsRawOpaqueID reports whether s looks like an internal ULID, UUID, or
// prefixed opaque database identifier rather than a human-readable label.
func IsRawOpaqueID(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	if ulidRe.MatchString(strings.ToUpper(trimmed)) {
		return true
	}
	if uuidRe.MatchString(trimmed) {
		return true
	}
	return prefixedOpaqueIDRe.MatchString(trimmed)
}

// ResolveDisplayName returns the best human-readable bot name, preferring
// displayName, then name, then handle, while refusing to surface raw opaque
// IDs (ULID/UUID) alone as the bot's display name.
func ResolveDisplayName(displayName, name, handle string) string {
	for _, candidate := range []string{displayName, name} {
		c := strings.TrimSpace(candidate)
		if c != "" && !IsRawOpaqueID(c) {
			return c
		}
	}
	if h := NormalizeHandle(handle); h != "" && !IsRawOpaqueID(h) {
		return humanizeSlug(h)
	}
	return DefaultDisplayName
}

// NormalizeHandle strips leading '@' and whitespace from a handle.
func NormalizeHandle(handle string) string {
	h := strings.TrimSpace(handle)
	h = strings.TrimPrefix(h, "@")
	return strings.TrimSpace(h)
}

// SlugifyHandle converts a human-readable name into a clean lowercase slug
// suitable for @handle display when no explicit handle is stored.
func SlugifyHandle(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || IsRawOpaqueID(trimmed) {
		return ""
	}
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(trimmed) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case r == '-' || r == '_' || unicode.IsSpace(r):
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

func humanizeSlug(slug string) string {
	parts := strings.FieldsFunc(slug, func(r rune) bool {
		return r == '-' || r == '_'
	})
	if len(parts) == 0 {
		return slug
	}
	for i, p := range parts {
		if len(p) == 0 {
			continue
		}
		runes := []rune(p)
		runes[0] = unicode.ToUpper(runes[0])
		parts[i] = string(runes)
	}
	return strings.Join(parts, " ")
}

// TenancyModeFromAccountKind maps accounts.kind to the user-facing tenancy mode
// ("individual" vs "member").
func TenancyModeFromAccountKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "personal", "individual":
		return "individual"
	case "org", "organization", "team", "member":
		return "member"
	default:
		return ""
	}
}

// RoutingModeFromSelection normalizes CR-010 and CR-037 routing/selection fields
// into a concise mode label ("auto", "profile", "direct", or "cloud").
func RoutingModeFromSelection(selectionMode, mode, reasoningEffort, model string) string {
	sm := strings.ToLower(strings.TrimSpace(selectionMode))
	m := strings.ToLower(strings.TrimSpace(mode))
	re := strings.ToLower(strings.TrimSpace(reasoningEffort))
	mdl := strings.ToLower(strings.TrimSpace(model))

	switch sm {
	case "auto":
		return "auto"
	case "profile":
		return "profile"
	case "manual", "direct":
		return "direct"
	case "cloud":
		if re == "auto" || mdl == "auto" || strings.HasSuffix(mdl, "/auto") || strings.HasSuffix(mdl, ":auto") {
			return "auto"
		}
		return "cloud"
	}
	switch m {
	case "auto":
		return "auto"
	case "profile":
		return "profile"
	case "manual", "direct":
		return "direct"
	case "cloud":
		if re == "auto" || mdl == "auto" || strings.HasSuffix(mdl, "/auto") || strings.HasSuffix(mdl, ":auto") {
			return "auto"
		}
		return "cloud"
	}
	if mdl == "auto" || strings.HasSuffix(mdl, "/auto") || strings.HasSuffix(mdl, ":auto") || re == "auto" {
		return "auto"
	}
	if mdl != "" {
		return "direct"
	}
	return ""
}

// ParseRoutingFromModelsJSON derives the canonical routing mode from a bot's
// persisted models JSON (including CR-010 `_default_selection`), falling back
// to effort/model when `_default_selection` is absent.
func ParseRoutingFromModelsJSON(modelsJSON, fallbackEffort, fallbackModel string) string {
	var selMode, mode, effort, model string
	if raw := strings.TrimSpace(modelsJSON); raw != "" {
		var wrap struct {
			DefaultSelection *struct {
				SelectionMode   string `json:"selection_mode"`
				Mode            string `json:"mode"`
				ReasoningEffort string `json:"reasoning_effort"`
				ModelRef        string `json:"model_ref"`
				Model           string `json:"model"`
			} `json:"_default_selection"`
		}
		if json.Unmarshal([]byte(raw), &wrap) == nil && wrap.DefaultSelection != nil {
			selMode = wrap.DefaultSelection.SelectionMode
			mode = wrap.DefaultSelection.Mode
			effort = wrap.DefaultSelection.ReasoningEffort
			model = strings.TrimSpace(wrap.DefaultSelection.ModelRef)
			if model == "" {
				model = strings.TrimSpace(wrap.DefaultSelection.Model)
			}
		}
	}
	if effort == "" {
		effort = fallbackEffort
	}
	if model == "" {
		model = fallbackModel
	}
	return RoutingModeFromSelection(selMode, mode, effort, model)
}

// Normalized returns a copy of id with human-readable defaults populated and
// raw opaque IDs never promoted to DisplayName.
func (id Identity) Normalized() Identity {
	out := id
	out.Handle = NormalizeHandle(out.Handle)
	resolved := ResolveDisplayName(out.DisplayName, out.Name, out.Handle)
	out.DisplayName = resolved
	if strings.TrimSpace(out.Name) == "" || IsRawOpaqueID(out.Name) {
		out.Name = resolved
	} else {
		out.Name = strings.TrimSpace(out.Name)
	}
	if out.Handle == "" {
		out.Handle = SlugifyHandle(out.DisplayName)
	}
	out.Title = strings.TrimSpace(out.Title)
	out.Description = strings.TrimSpace(out.Description)
	out.PlatformName = strings.TrimSpace(out.PlatformName)
	if out.PlatformName == "" {
		out.PlatformName = DefaultPlatformName
	}
	out.AccountName = strings.TrimSpace(out.AccountName)
	out.AccountSlug = strings.TrimSpace(out.AccountSlug)
	if out.AccountName == "" && out.AccountSlug != "" && !IsRawOpaqueID(out.AccountSlug) {
		out.AccountName = out.AccountSlug
	}
	if IsRawOpaqueID(out.AccountName) {
		out.AccountName = ""
	}
	out.TenancyMode = TenancyModeFromAccountKind(out.TenancyMode)
	out.OwnerName = strings.TrimSpace(out.OwnerName)
	if IsRawOpaqueID(out.OwnerName) {
		out.OwnerName = ""
	}
	out.OwnerEmail = strings.TrimSpace(out.OwnerEmail)
	out.CompanionName = strings.TrimSpace(out.CompanionName)
	if IsRawOpaqueID(out.CompanionName) {
		out.CompanionName = ""
	}
	out.CompanionKind = strings.TrimSpace(out.CompanionKind)
	out.RoutingMode = strings.TrimSpace(out.RoutingMode)
	out.Model = strings.TrimSpace(out.Model)
	out.Scenario = strings.TrimSpace(out.Scenario)
	out.Timezone = strings.TrimSpace(out.Timezone)
	if out.Timezone == "" {
		out.Timezone = "UTC"
	}
	return out
}

// WithClock populates UTC and local time fields on id from now and tz.
func (id Identity) WithClock(now time.Time, tz string) Identity {
	out := id
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUTC := now.UTC()
	out.CurrentTimeUTC = nowUTC.Format(time.RFC3339)
	loc := time.UTC
	resolvedTZ := "UTC"
	if candidate := strings.TrimSpace(tz); candidate != "" {
		if loaded, err := time.LoadLocation(candidate); err == nil {
			loc = loaded
			resolvedTZ = candidate
		}
	}
	local := nowUTC.In(loc)
	out.Timezone = resolvedTZ
	out.CurrentTimeLocal = local.Format(time.RFC3339)
	out.UTCOffset = local.Format("-07:00")
	out.Weekday = local.Weekday().String()
	out.Date = local.Format("2006-01-02")
	out.Time = local.Format("15:04:05")
	return out
}

// RenderIdentityBlock renders a deterministic, prompt-cache-stable "## Identity"
// system block for live context assembly (CR-039, D-079). Per-turn clock values
// are intentionally omitted from the stable system block (they live on
// user_prefix / <runtime_context> per D-079) while remaining available through
// ToTemplateVars() for explicit template placeholders.
func (id Identity) RenderIdentityBlock() string {
	n := id.Normalized()
	var b strings.Builder
	b.WriteString("## Identity\n")
	b.WriteString("You are ")
	b.WriteString(n.DisplayName)
	if n.Handle != "" {
		b.WriteString(" (@")
		b.WriteString(n.Handle)
		b.WriteByte(')')
	}
	if n.Title != "" {
		b.WriteString(", ")
		b.WriteString(n.Title)
	}
	if n.AccountName != "" {
		b.WriteString(" for ")
		b.WriteString(n.AccountName)
		if n.TenancyMode != "" {
			b.WriteString(" (")
			b.WriteString(n.TenancyMode)
			b.WriteByte(')')
		}
	} else if n.TenancyMode != "" {
		b.WriteString(" (")
		b.WriteString(n.TenancyMode)
		b.WriteString(" workspace)")
	}
	if n.PlatformName != "" {
		b.WriteString(" on ")
		b.WriteString(n.PlatformName)
	}
	b.WriteByte('.')
	if n.Description != "" {
		b.WriteString("\nRole: ")
		b.WriteString(n.Description)
	}
	if n.OwnerName != "" || n.OwnerEmail != "" {
		b.WriteString("\nOwner: ")
		switch {
		case n.OwnerName != "" && n.OwnerEmail != "":
			fmt.Fprintf(&b, "%s (%s)", n.OwnerName, n.OwnerEmail)
		case n.OwnerName != "":
			b.WriteString(n.OwnerName)
		default:
			b.WriteString(n.OwnerEmail)
		}
	}
	if n.CompanionName != "" {
		b.WriteString("\nExecution node: ")
		b.WriteString(n.CompanionName)
		if n.CompanionKind != "" {
			fmt.Fprintf(&b, " (%s)", n.CompanionKind)
		}
	} else if n.CompanionKind != "" {
		fmt.Fprintf(&b, "\nExecution node: %s", n.CompanionKind)
	}
	if n.RoutingMode != "" {
		b.WriteString("\nRouting mode: ")
		b.WriteString(n.RoutingMode)
		if n.Model != "" {
			fmt.Fprintf(&b, " (model: %s)", n.Model)
		}
	} else if n.Model != "" {
		fmt.Fprintf(&b, "\nActive model: %s", n.Model)
	}
	if n.Scenario != "" {
		b.WriteString("\nScenario: ")
		b.WriteString(n.Scenario)
	}
	return b.String()
}

// ToTemplateVars returns nested template variables compatible with HuGo's
// prompt catalog slots (`core.identity`, `turn.clock`, etc.) and RenderText.
func (id Identity) ToTemplateVars() map[string]any {
	n := id.Normalized()
	currentTime := n.CurrentTimeLocal
	if currentTime == "" {
		currentTime = n.CurrentTimeUTC
	}
	return map[string]any{
		"Bot": map[string]any{
			"ID":          n.BotID,
			"Name":        n.DisplayName,
			"DisplayName": n.DisplayName,
			"Slug":        n.Name,
			"Handle":      n.Handle,
			"Title":       n.Title,
			"Description": n.Description,
		},
		"Account": map[string]any{
			"ID":          n.AccountID,
			"Name":        n.AccountName,
			"Slug":        n.AccountSlug,
			"TenancyMode": n.TenancyMode,
		},
		"Owner": map[string]any{
			"Name":  n.OwnerName,
			"Email": n.OwnerEmail,
		},
		"User": map[string]any{
			"Name":  n.OwnerName,
			"Email": n.OwnerEmail,
		},
		"Platform": map[string]any{
			"Name": n.PlatformName,
		},
		"Companion": map[string]any{
			"Name": n.CompanionName,
			"Kind": n.CompanionKind,
		},
		"Computer": map[string]any{
			"Name": n.CompanionName,
			"Kind": n.CompanionKind,
		},
		"Routing": map[string]any{
			"Mode": n.RoutingMode,
		},
		"Model": map[string]any{
			"ID": n.Model,
		},
		"Clock": map[string]any{
			"Local":   n.CurrentTimeLocal,
			"UTC":     n.CurrentTimeUTC,
			"NowISO":  currentTime,
			"TZ":      n.Timezone,
			"Offset":  n.UTCOffset,
			"Weekday": n.Weekday,
			"Date":    n.Date,
			"Time":    n.Time,
		},
		"Scenario": n.Scenario,
	}
}

// canonicalAliasPaths maps normalized lowercase alias keys (mustache snake_case,
// flat CamelCase, or dot paths) to an ordered list of dotted candidate paths in
// the template vars map.
var canonicalAliasPaths = map[string][]string{
	"bot_name":         {"Bot.DisplayName", "Bot.Name"},
	"botname":          {"Bot.DisplayName", "Bot.Name"},
	"bot.name":         {"Bot.DisplayName", "Bot.Name"},
	"display_name":     {"Bot.DisplayName", "Bot.Name"},
	"displayname":      {"Bot.DisplayName", "Bot.Name"},
	"bot_display_name": {"Bot.DisplayName", "Bot.Name"},
	"botdisplayname":   {"Bot.DisplayName", "Bot.Name"},
	"bot.display_name": {"Bot.DisplayName", "Bot.Name"},
	"bot.displayname":  {"Bot.DisplayName", "Bot.Name"},
	"bot_id":           {"Bot.ID"},
	"botid":            {"Bot.ID"},
	"bot.id":           {"Bot.ID"},
	"bot_handle":       {"Bot.Handle"},
	"bothandle":        {"Bot.Handle"},
	"handle":           {"Bot.Handle"},
	"bot.handle":       {"Bot.Handle"},
	"bot_title":        {"Bot.Title"},
	"bottitle":         {"Bot.Title"},
	"bot.title":        {"Bot.Title"},
	"bot_role":         {"Bot.Description", "Bot.Title"},
	"bot_description":  {"Bot.Description"},
	"botdescription":   {"Bot.Description"},
	"bot.description":  {"Bot.Description"},
	"platform_name":    {"Platform.Name"},
	"platformname":     {"Platform.Name"},
	"platform.name":    {"Platform.Name"},
	"org_name":         {"Account.Name", "Account.Slug"},
	"orgname":          {"Account.Name", "Account.Slug"},
	"org.name":         {"Account.Name", "Account.Slug"},
	"account_name":     {"Account.Name", "Account.Slug"},
	"accountname":      {"Account.Name", "Account.Slug"},
	"account.name":     {"Account.Name", "Account.Slug"},
	"account_slug":     {"Account.Slug", "Account.Name"},
	"tenancy_mode":     {"Account.TenancyMode"},
	"tenancymode":      {"Account.TenancyMode"},
	"account_mode":     {"Account.TenancyMode"},
	"account.tenancy":  {"Account.TenancyMode"},
	"user_name":        {"Owner.Name", "User.Name", "Owner.Email", "User.Email"},
	"username":         {"Owner.Name", "User.Name", "Owner.Email", "User.Email"},
	"user.name":        {"Owner.Name", "User.Name"},
	"owner_name":       {"Owner.Name", "User.Name", "Owner.Email"},
	"ownername":        {"Owner.Name", "User.Name", "Owner.Email"},
	"owner.name":       {"Owner.Name", "User.Name"},
	"user_email":       {"Owner.Email", "User.Email"},
	"useremail":        {"Owner.Email", "User.Email"},
	"owner_email":      {"Owner.Email", "User.Email"},
	"owneremail":       {"Owner.Email", "User.Email"},
	"owner.email":      {"Owner.Email", "User.Email"},
	"companion_name":   {"Companion.Name", "Computer.Name", "Companion.Kind"},
	"companionname":    {"Companion.Name", "Computer.Name", "Companion.Kind"},
	"companion.name":   {"Companion.Name", "Computer.Name"},
	"execution_node":   {"Companion.Name", "Computer.Name", "Companion.Kind"},
	"executionnode":    {"Companion.Name", "Computer.Name", "Companion.Kind"},
	"node_name":        {"Companion.Name", "Computer.Name"},
	"companion_kind":   {"Companion.Kind", "Computer.Kind"},
	"companion.kind":   {"Companion.Kind", "Computer.Kind"},
	"routing_mode":     {"Routing.Mode"},
	"routingmode":      {"Routing.Mode"},
	"routing.mode":     {"Routing.Mode"},
	"selection_mode":   {"Routing.Mode"},
	"model":            {"Model.ID", "Model.Family"},
	"model_id":         {"Model.ID"},
	"model.id":         {"Model.ID"},
	"scenario":         {"Scenario"},
	"current_time":     {"Clock.NowISO", "Clock.Local", "Clock.UTC"},
	"currenttime":      {"Clock.NowISO", "Clock.Local", "Clock.UTC"},
	"current_time_utc": {"Clock.UTC", "Clock.NowISO"},
	"now":              {"Clock.NowISO", "Clock.Local", "Clock.UTC"},
	"now_utc":          {"Clock.UTC"},
	"now_local":        {"Clock.Local", "Clock.UTC"},
	"timezone":         {"Clock.TZ"},
	"tz":               {"Clock.TZ"},
	"clock.tz":         {"Clock.TZ"},
	"clock.utc":        {"Clock.UTC"},
	"clock.local":      {"Clock.Local"},
	"clock.date":       {"Clock.Date"},
	"clock.time":       {"Clock.Time"},
	"clock.weekday":    {"Clock.Weekday"},
	"clock.offset":     {"Clock.Offset"},
	"current_date":     {"Clock.Date"},
	"date":             {"Clock.Date"},
	"weekday":          {"Clock.Weekday"},
	"utc_offset":       {"Clock.Offset"},
	"approval_mode":    {"ApprovalMode"},
	"run_mode":         {"RunMode"},
}

// singleBraceSafeAliases restricts single-brace `{token}` rewriting to explicit
// multi-word identity/runtime tokens so generic REST path templates such as
// `/users/{username}/reports/{date}` or `{model}` are never corrupted.
var singleBraceSafeAliases = map[string]bool{
	"bot_name":         true,
	"botname":          true,
	"bot.name":         true,
	"display_name":     true,
	"displayname":      true,
	"bot_display_name": true,
	"botdisplayname":   true,
	"bot.displayname":  true,
	"bot.display_name": true,
	"bot_handle":       true,
	"bothandle":        true,
	"bot.handle":       true,
	"bot_role":         true,
	"bot_description":  true,
	"bot.description":  true,
	"platform_name":    true,
	"platformname":     true,
	"platform.name":    true,
	"org_name":         true,
	"orgname":          true,
	"org.name":         true,
	"account_name":     true,
	"accountname":      true,
	"account.name":     true,
	"account_slug":     true,
	"tenancy_mode":     true,
	"tenancymode":      true,
	"account_mode":     true,
	"account.tenancy":  true,
	"user_name":        true,
	"user.name":        true,
	"owner_name":       true,
	"ownername":        true,
	"owner.name":       true,
	"user_email":       true,
	"useremail":        true,
	"owner_email":      true,
	"owneremail":       true,
	"owner.email":      true,
	"companion_name":   true,
	"companionname":    true,
	"companion.name":   true,
	"execution_node":   true,
	"executionnode":    true,
	"node_name":        true,
	"companion_kind":   true,
	"companion.kind":   true,
	"routing_mode":     true,
	"routingmode":      true,
	"routing.mode":     true,
	"selection_mode":   true,
	"model_id":         true,
	"model.id":         true,
	"current_time":     true,
	"currenttime":      true,
	"current_time_utc": true,
	"now_utc":          true,
	"now_local":        true,
	"clock.tz":         true,
	"clock.utc":        true,
	"clock.local":      true,
	"clock.date":       true,
	"clock.time":       true,
	"clock.weekday":    true,
	"clock.offset":     true,
	"current_date":     true,
	"utc_offset":       true,
	"approval_mode":    true,
	"run_mode":         true,
}

var inlineCodeSplitRe = regexp.MustCompile("`[^`]*`")

// IsSingleBraceSafeAlias reports whether token is an explicit identity/runtime
// placeholder safe to rewrite in single-brace `{token}` form without colliding
// with generic REST path parameters like `{date}`, `{model}`, or `{username}`.
func IsSingleBraceSafeAlias(token string) bool {
	return singleBraceSafeAliases[normalizeTokenKey(token)]
}

// LookupAliasCandidatePaths returns the candidate canonical dotted paths for an
// alias key (such as "bot_name", "BotName", "org_name", "current_time").
func LookupAliasCandidatePaths(token string) []string {
	key := normalizeTokenKey(token)
	if paths, ok := canonicalAliasPaths[key]; ok {
		return paths
	}
	return nil
}

func normalizeTokenKey(token string) string {
	t := strings.TrimSpace(token)
	t = strings.TrimPrefix(t, ".")
	return strings.ToLower(t)
}

// RenderText interpolates mustache (`{{bot_name}}`, `{{ bot_name }}`), Go
// template (`{{.Bot.Name}}`, `{{.BotName}}`), and known single-brace
// (`{bot_name}`, `{org_name}`, `{current_time}`, etc.) placeholders in raw
// using vars. Code blocks fenced with ``` are preserved untouched.
// Any nil/missing placeholder resolves cleanly without emitting "<no value>"
// or leaving unresolved `{{...}}` tokens in the final prompt.
func RenderText(raw string, vars map[string]any) string {
	if raw == "" {
		return ""
	}
	parts := codeFenceSplitRe.Split(raw, -1)
	fences := codeFenceSplitRe.FindAllString(raw, -1)
	var out strings.Builder
	for i, seg := range parts {
		out.WriteString(interpolateSegment(seg, vars))
		if i < len(fences) {
			out.WriteString(fences[i])
		}
	}
	return strings.ReplaceAll(out.String(), "<no value>", "")
}

func interpolateSegment(seg string, vars map[string]any) string {
	if seg == "" {
		return ""
	}
	// 1. Replace {{ ... }} placeholders (both mustache and Go dot syntax).
	replaced := doubleBraceTokenRe.ReplaceAllStringFunc(seg, func(match string) string {
		sub := doubleBraceTokenRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return ""
		}
		expr := strings.TrimSpace(sub[1])
		if val, ok := resolveVarExpr(expr, vars); ok {
			return val
		}
		// Never leak raw unresolved {{...}} tokens into final prompts.
		return ""
	})

	// 2. Replace explicit identity single-brace tokens like {bot_name}, {org_name}
	//    outside inline backtick code spans, leaving REST path params like
	//    {date}, {model}, {username} and JSON literals untouched.
	var sb strings.Builder
	codeIdx := inlineCodeSplitRe.FindAllStringIndex(replaced, -1)
	if len(codeIdx) == 0 {
		return replaceSafeSingleBraces(replaced, vars)
	}
	last := 0
	for _, span := range codeIdx {
		if span[0] > last {
			sb.WriteString(replaceSafeSingleBraces(replaced[last:span[0]], vars))
		}
		sb.WriteString(replaced[span[0]:span[1]])
		last = span[1]
	}
	if last < len(replaced) {
		sb.WriteString(replaceSafeSingleBraces(replaced[last:], vars))
	}
	return sb.String()
}

func replaceSafeSingleBraces(seg string, vars map[string]any) string {
	return singleBraceTokenRe.ReplaceAllStringFunc(seg, func(match string) string {
		sub := singleBraceTokenRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		if !IsSingleBraceSafeAlias(sub[1]) {
			return match
		}
		if val, ok := resolveVarExpr(sub[1], vars); ok {
			return val
		}
		return ""
	})
}

func resolveVarExpr(expr string, vars map[string]any) (string, bool) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" || len(vars) == 0 {
		return "", false
	}
	// Direct dotted path lookup (case-sensitive first, then case-insensitive).
	dotPath := strings.TrimPrefix(trimmed, ".")
	if val, ok := lookupNestedString(vars, dotPath); ok && val != "" {
		return val, true
	}
	// Alias lookup (snake_case, CamelCase, dot.case).
	if candidates, ok := canonicalAliasPaths[normalizeTokenKey(trimmed)]; ok {
		for _, cand := range candidates {
			if val, found := lookupNestedString(vars, cand); found && val != "" {
				return val, true
			}
		}
		return "", true
	}
	// Fallback direct lookup returning even empty string if key existed.
	if val, ok := lookupNestedString(vars, dotPath); ok {
		return val, true
	}
	return "", false
}

func lookupNestedString(root map[string]any, dotted string) (string, bool) {
	if len(root) == 0 || dotted == "" {
		return "", false
	}
	parts := strings.Split(dotted, ".")
	var cur any = root
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok || m == nil {
			return "", false
		}
		next, exists := m[p]
		if !exists {
			// Case-insensitive fallback on map keys.
			found := false
			for k, v := range m {
				if strings.EqualFold(k, p) {
					next = v
					found = true
					break
				}
			}
			if !found {
				return "", false
			}
		}
		cur = next
	}
	if cur == nil {
		return "", true
	}
	switch v := cur.(type) {
	case string:
		return strings.TrimSpace(v), true
	case fmt.Stringer:
		return strings.TrimSpace(v.String()), true
	case bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64:
		return strings.TrimSpace(fmt.Sprint(v)), true
	default:
		// Never dump composite namespaces (e.g., map[string]any for {{Bot}} or
		// {{Account}}) as raw Go map syntax containing internal ULIDs.
		return "", false
	}
}

// FindUnresolvedPlaceholders returns any "<no value>", unresolved "{{...}}",
// or unresolved known single-brace identity tokens outside fenced code blocks.
func FindUnresolvedPlaceholders(text string) []string {
	if text == "" {
		return nil
	}
	var found []string
	parts := codeFenceSplitRe.Split(text, -1)
	for _, seg := range parts {
		if strings.Contains(seg, "<no value>") {
			found = append(found, "<no value>")
		}
		for _, m := range doubleBraceTokenRe.FindAllString(seg, -1) {
			found = append(found, m)
		}
		noInlineCode := inlineCodeSplitRe.ReplaceAllString(seg, "")
		for _, sub := range singleBraceTokenRe.FindAllStringSubmatch(noInlineCode, -1) {
			if len(sub) >= 2 && IsSingleBraceSafeAlias(sub[1]) {
				found = append(found, sub[0])
			}
		}
	}
	return found
}
