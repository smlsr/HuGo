package pipelineprompts

import (
	"regexp"
	"strings"
)

// RenderVars carries human-readable identity and runtime context variables
// interpolated into versioned platform pipeline & prompt templates (CR-035).
// Human-readable display names are always preferred over raw ULIDs.
type RenderVars struct {
	BotDisplayName    string
	BotHandle         string
	OrgName           string
	MemberDisplayName string
	MemberEmail       string
	DeviceName        string
	StageName         string
}

var (
	placeholderTokenRe    = regexp.MustCompile(`\{\{\s*\.?\s*([A-Za-z0-9_.-]+)\s*\}\}`)
	anyBracePlaceholderRe = regexp.MustCompile(`\{\{[^}]*\}\}`)
	ulidLikeRe            = regexp.MustCompile(`^01[0-9A-HJKMNP-TV-Z]{24}$`)
)

func looksLikeRawID(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	return ulidLikeRe.MatchString(strings.ToUpper(trimmed))
}

func resolveHumanName(primary, secondary, fallback string) string {
	for _, cand := range []string{primary, secondary} {
		v := strings.TrimSpace(cand)
		if v != "" && !looksLikeRawID(v) && !strings.EqualFold(v, "<no value>") {
			return v
		}
	}
	return fallback
}

// RenderPrompt interpolates known identity/context placeholders using
// human-readable display names (never raw ULIDs) and guarantees that zero
// `<no value>` or unresolved `{{...}}` placeholders remain in the output.
func RenderPrompt(tmpl string, vars RenderVars) string {
	if strings.TrimSpace(tmpl) == "" {
		return ""
	}
	botName := resolveHumanName(vars.BotDisplayName, vars.BotHandle, "HuGo Assistant")
	orgName := resolveHumanName(vars.OrgName, "", "your organization")
	memberName := resolveHumanName(vars.MemberDisplayName, vars.MemberEmail, "team member")
	memberEmail := strings.TrimSpace(vars.MemberEmail)
	if strings.EqualFold(memberEmail, "<no value>") {
		memberEmail = ""
	}
	deviceName := resolveHumanName(vars.DeviceName, "", "bot server")
	stageName := resolveHumanName(vars.StageName, "", "execution")

	lookup := map[string]string{
		"bot_display_name":    botName,
		"botdisplayname":      botName,
		"bot_name":            botName,
		"botname":             botName,
		"bot_handle":          resolveHumanName(vars.BotHandle, botName, botName),
		"org_name":            orgName,
		"orgname":             orgName,
		"account_name":        orgName,
		"member_display_name": memberName,
		"memberdisplayname":   memberName,
		"user_display_name":   memberName,
		"userdisplayname":     memberName,
		"member_name":         memberName,
		"member_email":        memberEmail,
		"device_name":         deviceName,
		"devicename":          deviceName,
		"server_name":         deviceName,
		"stage_name":          stageName,
		"stagename":           stageName,
	}

	rendered := placeholderTokenRe.ReplaceAllStringFunc(tmpl, func(match string) string {
		sub := placeholderTokenRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return ""
		}
		key := strings.ToLower(strings.TrimSpace(sub[1]))
		if val, ok := lookup[key]; ok {
			return val
		}
		return ""
	})
	rendered = anyBracePlaceholderRe.ReplaceAllString(rendered, "")
	rendered = strings.ReplaceAll(rendered, "<no value>", "")
	// Collapse accidental double spaces left by omitted optional placeholders.
	for strings.Contains(rendered, "  ") {
		rendered = strings.ReplaceAll(rendered, "  ", " ")
	}
	return strings.TrimSpace(rendered)
}
