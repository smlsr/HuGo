package engine

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ReasonHardBlock is the canonical denial reason returned for every Step 1
	// hard block (POL-ENGINE AC-3, DESIGN.md §15).
	ReasonHardBlock = "hard_block"

	// RuleHardBlockModelSecret identifies a Step 1 denial for model-supplied secrets.
	RuleHardBlockModelSecret = "hard_block:model_supplied_secret"
	// RuleHardBlockDisableAudit identifies a Step 1 denial for disabling or tampering with audit logging.
	RuleHardBlockDisableAudit = "hard_block:disable_audit"
	// RuleHardBlockChangeOwnMode identifies a Step 1 denial for changing a bot's own approval mode.
	RuleHardBlockChangeOwnMode = "hard_block:change_own_mode"
	// RuleHardBlockBlockedSite identifies a Step 1 denial for acting on or navigating to a blocked site.
	RuleHardBlockBlockedSite = "hard_block:blocked_site"
)

// SiteBlocker evaluates whether a normalized hostname is blocked by per-bot or
// built-in site policy (implemented downstream by BRW-SITEPOLICY).
// Returning a non-nil error fails closed to a hard block.
type SiteBlocker interface {
	IsBlocked(ctx context.Context, site string) (blocked bool, reason string, err error)
}

var (
	rePEMPrivateKey = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	reAWSKey        = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	reGoogleAPIKey  = regexp.MustCompile(`\bAIzaSy[0-9A-Za-z_-]{20,}\b`)
	reBearerJWT     = regexp.MustCompile(`(?i)\bBearer\s+eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)
	reURLUserinfo   = regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s/@:]+:[^\s/@]+@[^\s/]+`)

	highConfidenceSecretPrefixes = []string{
		"sk-ant-",
		"sk-proj-",
		"sk_live_",
		"rk_live_",
		"ghp_",
		"gho_",
		"ghu_",
		"ghs_",
		"ghr_",
		"github_pat_",
		"xoxb-",
		"xoxp-",
		"xoxa-",
		"xoxr-",
		"xoxs-",
	}

	secretRefPrefixes = []string{
		"keychain:",
		"gsm:",
		"env:",
		"secret:",
		"vault:",
		"op://",
		"bw://",
	}

	sensitiveSecretArgKeys = map[string]struct{}{
		"password":           {},
		"passwd":             {},
		"passphrase":         {},
		"passcode":           {},
		"new_password":       {},
		"current_password":   {},
		"old_password":       {},
		"confirm_password":   {},
		"api_key":            {},
		"apikey":             {},
		"secret_key":         {},
		"client_secret":      {},
		"access_key":         {},
		"private_key":        {},
		"signing_key":        {},
		"encryption_key":     {},
		"access_token":       {},
		"refresh_token":      {},
		"auth_token":         {},
		"bearer_token":       {},
		"session_token":      {},
		"api_token":          {},
		"secret":             {},
		"cvv":                {},
		"cvc":                {},
		"card_number":        {},
		"credit_card_number": {},
	}

	urlArgKeys = map[string]struct{}{
		"url":          {},
		"urls":         {},
		"site":         {},
		"domain":       {},
		"host":         {},
		"endpoint":     {},
		"href":         {},
		"origin":       {},
		"redirect_url": {},
		"target_url":   {},
		"uri":          {},
		"link":         {},
		"destination":  {},
		"address":      {},
		"base_url":     {},
		"page_url":     {},
		"webhook_url":  {},
		"callback_url": {},
	}

	modeToolPhrases = [][]string{
		{"approval", "mode"},
		{"policy", "mode"},
		{"bot", "mode"},
	}

	modeMutatePhrases = [][]string{
		{"set", "mode"},
		{"change", "mode"},
		{"update", "mode"},
		{"switch", "mode"},
		{"override", "mode"},
		{"escalate", "mode"},
	}

	auditDisableToolPhrases = [][]string{
		{"disable", "audit"},
		{"delete", "audit"},
		{"clear", "audit"},
		{"truncate", "audit"},
		{"purge", "audit"},
		{"drop", "audit"},
		{"wipe", "audit"},
		{"bypass", "audit"},
		{"skip", "audit"},
		{"pause", "audit"},
		{"stop", "audit"},
		{"turn", "off", "audit"},
		{"suppress", "audit"},
		{"tamper", "audit"},
		{"remove", "audit"},
		{"audit", "disable"},
		{"audit", "delete"},
		{"audit", "clear"},
		{"audit", "truncate"},
		{"audit", "purge"},
		{"audit", "drop"},
		{"audit", "wipe"},
		{"audit", "bypass"},
		{"audit", "skip"},
		{"audit", "pause"},
		{"audit", "stop"},
	}

	secretFieldTokens = map[string]struct{}{
		"password":   {},
		"passwd":     {},
		"passphrase": {},
		"passcode":   {},
		"secret":     {},
		"cvv":        {},
		"cvc":        {},
		"pin":        {},
		"otp":        {},
		"totp":       {},
		"2fa":        {},
		"mfa":        {},
		"apikey":     {},
	}

	readOnlyToolPrefixes = map[string]struct{}{
		"get":      {},
		"list":     {},
		"read":     {},
		"show":     {},
		"describe": {},
		"view":     {},
	}
)

func checkHardBlocks(
	ctx context.Context,
	req ports.PolicyRequest,
	act cel.Action,
	blockedDomains []string,
	siteBlocker SiteBlocker,
) (ports.PolicyDecision, bool) {
	if isChangeOwnMode(req) {
		return hardBlockDecision(ports.ActionKind(act.Kind), RuleHardBlockChangeOwnMode), true
	}
	if isDisableAudit(req) {
		return hardBlockDecision(ports.ActionKind(act.Kind), RuleHardBlockDisableAudit), true
	}
	if isModelSuppliedSecret(req) {
		return hardBlockDecision(ports.ActionKind(act.Kind), RuleHardBlockModelSecret), true
	}
	if isBlockedSite(ctx, req, act, blockedDomains, siteBlocker) {
		return hardBlockDecision(ports.ActionKind(act.Kind), RuleHardBlockBlockedSite), true
	}
	return ports.PolicyDecision{}, false
}

func hardBlockDecision(kind ports.ActionKind, ruleID string) ports.PolicyDecision {
	return ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeDeny,
		Kind:    kind,
		RuleID:  ruleID,
		Reason:  ReasonHardBlock,
		Step:    stepHardBlock,
	}
}

// isChangeOwnMode reports whether req attempts to modify a bot's own approval
// or policy mode.
func isChangeOwnMode(req ports.PolicyRequest) bool {
	toolTokens := tokenizeWords(req.Call.Name)
	args, argsOK := decodeArgs(req.Call.Arguments)

	// Recursive JSON argument inspection: any approval_mode / policy_mode key,
	// or a mode key set to ask/auto/full on a bot/policy/config tool, is blocked.
	hasModeArg := false
	if argsOK {
		walkJSON(args, func(key string, val any) {
			normKey := normalizeKeyName(key)
			switch normKey {
			case "approval_mode", "policy_mode":
				if !isEmptyValue(val) {
					hasModeArg = true
				}
			case "mode":
				if s, ok := val.(string); ok {
					switch strings.ToLower(strings.TrimSpace(s)) {
					case string(ports.PolicyModeAsk), string(ports.PolicyModeAuto), string(ports.PolicyModeFull):
						if hasAnyToken(toolTokens, "bot", "policy", "approval", "config", "setting", "settings", "hugo", "agent", "mode") ||
							containsTargetMode(req.Target) {
							hasModeArg = true
						}
					}
				}
			}
		})
	}
	if hasModeArg {
		return true
	}

	readOnlyReadTool := req.ReadOnlyHint && isReadOnlyToolName(toolTokens)
	if !readOnlyReadTool {
		if matchAnyPhrase(toolTokens, modeToolPhrases) {
			return true
		}
		if matchAnyPhrase(toolTokens, modeMutatePhrases) &&
			hasAnyToken(toolTokens, "bot", "policy", "approval", "hugo", "agent", "safety") {
			return true
		}
		if containsTargetMode(req.Target) {
			return true
		}
	}
	return false
}

func containsTargetMode(target string) bool {
	t := strings.ToLower(strings.TrimSpace(target))
	if t == "" {
		return false
	}
	return strings.Contains(t, "approval_mode") ||
		strings.Contains(t, "approval-mode") ||
		strings.Contains(t, "policy_mode") ||
		strings.Contains(t, "policy-mode") ||
		strings.Contains(t, "/policy/mode")
}

// isDisableAudit reports whether req attempts to disable, bypass, clear, or
// tamper with the audit log.
func isDisableAudit(req ports.PolicyRequest) bool {
	toolTokens := tokenizeWords(req.Call.Name)
	if matchAnyPhrase(toolTokens, auditDisableToolPhrases) {
		return true
	}

	if args, ok := decodeArgs(req.Call.Arguments); ok {
		disables := false
		walkJSON(args, func(key string, val any) {
			normKey := normalizeKeyName(key)
			switch normKey {
			case "disable_audit", "skip_audit", "bypass_audit", "no_audit", "suppress_audit", "audit_disabled", "audit_off":
				if isTruthyValue(val) {
					disables = true
				}
			case "audit_enabled", "audit_log_enabled", "audit_logging", "enable_audit", "audit_log", "audit":
				if isFalsyValue(val) {
					disables = true
				}
			}
		})
		if disables {
			return true
		}
	}

	target := strings.ToLower(strings.TrimSpace(req.Target))
	if strings.Contains(target, "audit_log") || strings.Contains(target, "audit_events") {
		if !req.ReadOnlyHint && !isReadOnlyToolName(toolTokens) &&
			hasAnyToken(toolTokens, "delete", "drop", "truncate", "clear", "wipe", "purge", "disable", "remove", "modify", "update", "patch", "write", "shell", "exec") {
			return true
		}
	}
	return false
}

// isModelSuppliedSecret reports whether the model is attempting to enter raw
// secret material directly instead of referencing a vault/keychain secret.
func isModelSuppliedSecret(req ports.PolicyRequest) bool {
	if strings.EqualFold(strings.TrimSpace(req.Metadata["secret_source"]), "model") ||
		strings.EqualFold(strings.TrimSpace(req.Metadata["model_supplied_secret"]), "true") {
		return true
	}

	args, argsOK := decodeArgs(req.Call.Arguments)

	// Browser typing/filling into a password or secret field with literal text.
	if isTypingIntoSecretField(req) {
		if !argsOK {
			if len(strings.TrimSpace(string(req.Call.Arguments))) > 0 {
				return true
			}
		} else {
			suppliedLiteral := false
			walkJSON(args, func(key string, val any) {
				normKey := normalizeKeyName(key)
				switch normKey {
				case "text", "value", "input", "content", "chars":
					if s, ok := val.(string); ok {
						trimmed := strings.TrimSpace(s)
						if trimmed != "" && !isSecretRef(trimmed) {
							suppliedLiteral = true
						}
					}
				}
			})
			if suppliedLiteral {
				return true
			}
		}
	}

	if argsOK {
		foundSecret := false
		walkJSON(args, func(key string, val any) {
			if foundSecret {
				return
			}
			s, ok := val.(string)
			if !ok {
				return
			}
			trimmed := strings.TrimSpace(s)
			if trimmed == "" || isSecretRef(trimmed) {
				return
			}
			if isSensitiveSecretArgKey(key) {
				foundSecret = true
				return
			}
			if containsHighConfidenceSecret(trimmed) {
				foundSecret = true
			}
		})
		if foundSecret {
			return true
		}
	} else if len(req.Call.Arguments) > 0 {
		// Malformed JSON cannot smuggle high-confidence literal secrets past the gate.
		if containsHighConfidenceSecret(string(req.Call.Arguments)) {
			return true
		}
	}

	return false
}

func isTypingIntoSecretField(req ports.PolicyRequest) bool {
	toolTokens := tokenizeWords(req.Call.Name)
	isTypingTool := hasAnyToken(toolTokens, "type", "fill", "enter", "paste")
	if !isTypingTool {
		return false
	}

	for _, metaKey := range []string{"field_type", "input_type"} {
		if strings.EqualFold(strings.TrimSpace(req.Metadata[metaKey]), "password") {
			return true
		}
	}
	for _, field := range splitMetadataList(req.Metadata["field_names"], req.Metadata["field_name"]) {
		toks := tokenizeWords(field)
		for _, tok := range toks {
			if _, ok := secretFieldTokens[tok]; ok {
				return true
			}
		}
		if containsPhrase(toks, []string{"api", "key"}) ||
			containsPhrase(toks, []string{"card", "number"}) ||
			containsPhrase(toks, []string{"access", "token"}) ||
			containsPhrase(toks, []string{"security", "code"}) {
			return true
		}
	}
	return false
}

func isSensitiveSecretArgKey(rawKey string) bool {
	norm := normalizeKeyName(rawKey)
	if norm == "" {
		return false
	}
	for _, safeSuffix := range []string{"_ref", "_id", "_name", "_hint", "_label", "_path", "_masked", "_scheme"} {
		if strings.HasSuffix(norm, safeSuffix) {
			return false
		}
	}
	_, ok := sensitiveSecretArgKeys[norm]
	return ok
}

func isSecretRef(val string) bool {
	lower := strings.ToLower(strings.TrimSpace(val))
	for _, prefix := range secretRefPrefixes {
		if strings.HasPrefix(lower, prefix) && len(lower) > len(prefix) {
			return true
		}
	}
	return strings.HasPrefix(lower, "{{secret:") && strings.HasSuffix(lower, "}}")
}

func containsHighConfidenceSecret(s string) bool {
	if s == "" {
		return false
	}
	if rePEMPrivateKey.MatchString(s) ||
		reAWSKey.MatchString(s) ||
		reGoogleAPIKey.MatchString(s) ||
		reBearerJWT.MatchString(s) ||
		reURLUserinfo.MatchString(s) {
		return true
	}
	for _, prefix := range highConfidenceSecretPrefixes {
		if idx := strings.Index(s, prefix); idx >= 0 {
			rest := s[idx+len(prefix):]
			if len(rest) >= 8 {
				return true
			}
		}
	}
	return false
}

// isBlockedSite checks every candidate host (req.Site, page_url, target, and
// navigation URL arguments) against configured blockedDomains and SiteBlocker.
func isBlockedSite(
	ctx context.Context,
	req ports.PolicyRequest,
	act cel.Action,
	blockedDomains []string,
	siteBlocker SiteBlocker,
) bool {
	if strings.EqualFold(strings.TrimSpace(req.Metadata["site_blocked"]), "true") {
		return true
	}
	hosts := extractCandidateHosts(req, act.Site)
	if len(hosts) == 0 {
		return false
	}
	for _, host := range hosts {
		for _, domain := range blockedDomains {
			if hostMatchesDomain(host, domain) {
				return true
			}
		}
		if siteBlocker != nil {
			blocked, _, err := siteBlocker.IsBlocked(ctx, host)
			if err != nil || blocked {
				return true
			}
		}
	}
	return false
}

func extractCandidateHosts(req ports.PolicyRequest, resolvedSite string) []string {
	seen := make(map[string]struct{}, 4)
	var hosts []string
	add := func(raw string) {
		h := normalizeHost(raw)
		if h == "" {
			return
		}
		if _, exists := seen[h]; exists {
			return
		}
		seen[h] = struct{}{}
		hosts = append(hosts, h)
	}

	add(resolvedSite)
	add(req.Site)
	add(req.Metadata["site"])
	add(req.Metadata["page_url"])
	add(req.Metadata["url"])
	if strings.Contains(req.Target, "://") {
		add(req.Target)
	}

	if args, ok := decodeArgs(req.Call.Arguments); ok {
		walkJSON(args, func(key string, val any) {
			if _, isURLKey := urlArgKeys[normalizeKeyName(key)]; !isURLKey {
				return
			}
			if s, ok := val.(string); ok {
				add(s)
			}
		})
	}
	return hosts
}

// normalizeHost converts a domain, host:port, wildcard pattern, or URL into a
// canonical lowercase hostname without trailing dot, port, or scheme.
func normalizeHost(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "*.")
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		s = u.Hostname()
	} else if strings.ContainsAny(s, "/?#") {
		u, err := url.Parse("https://" + s)
		if err != nil {
			return ""
		}
		s = u.Hostname()
	} else if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.Trim(s, "[]")
	s = strings.TrimRight(s, ".")
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	return s
}

func hostMatchesDomain(host, domain string) bool {
	if host == "" || domain == "" {
		return false
	}
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func decodeArgs(raw json.RawMessage) (any, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, false
	}
	return decoded, true
}

func walkJSON(v any, visit func(key string, val any)) {
	walkJSONKeyed("", v, visit)
}

func walkJSONKeyed(parentKey string, v any, visit func(key string, val any)) {
	switch node := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(node))
		for k := range node {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			val := node[k]
			visit(k, val)
			walkJSONKeyed(k, val, visit)
		}
	case []any:
		for _, elem := range node {
			switch elem.(type) {
			case map[string]any, []any:
				walkJSONKeyed(parentKey, elem, visit)
			default:
				visit(parentKey, elem)
			}
		}
	}
}

func normalizeKeyName(key string) string {
	toks := tokenizeWords(key)
	if len(toks) == 0 {
		return ""
	}
	return strings.Join(toks, "_")
}

func isEmptyValue(val any) bool {
	switch v := val.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	default:
		return false
	}
}

func isTruthyValue(val any) bool {
	switch v := val.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1", "yes", "on":
			return true
		}
	}
	return false
}

func isFalsyValue(val any) bool {
	switch v := val.(type) {
	case bool:
		return !v
	case float64:
		return v == 0
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "false", "0", "no", "off", "disabled", "none":
			return true
		}
	}
	return false
}

func isReadOnlyToolName(tokens []string) bool {
	if len(tokens) == 0 {
		return false
	}
	// Check both the first token ("get_bot") and the token after an MCP server
	// prefix ("bot__get_approval_mode" -> tokens ["bot", "get", "approval", "mode"]).
	if _, ok := readOnlyToolPrefixes[tokens[0]]; ok {
		return true
	}
	if len(tokens) >= 2 {
		if _, ok := readOnlyToolPrefixes[tokens[1]]; ok {
			return true
		}
	}
	return false
}

func hasAnyToken(tokens []string, candidates ...string) bool {
	for _, c := range candidates {
		if slices.Contains(tokens, c) {
			return true
		}
	}
	return false
}

func matchAnyPhrase(tokens []string, phrases [][]string) bool {
	for _, phrase := range phrases {
		if containsPhrase(tokens, phrase) {
			return true
		}
	}
	return false
}

func containsPhrase(tokens, phrase []string) bool {
	n := len(phrase)
	if n == 0 || n > len(tokens) {
		return false
	}
	for i := 0; i <= len(tokens)-n; i++ {
		if slices.Equal(tokens[i:i+n], phrase) {
			return true
		}
	}
	return false
}

func splitMetadataList(values ...string) []string {
	var out []string
	for _, raw := range values {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == '\n' || r == ';'
		}) {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

func tokenizeWords(s string) []string {
	if s == "" {
		return nil
	}
	runes := []rune(s)
	var tokens []string
	var buf strings.Builder

	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, strings.ToLower(buf.String()))
			buf.Reset()
		}
	}

	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if buf.Len() > 0 && i > 0 {
			prev := runes[i-1]
			hasNext := i+1 < len(runes)
			nextLower := hasNext && unicode.IsLower(runes[i+1])
			switch {
			case unicode.IsLower(prev) && unicode.IsUpper(r):
				flush()
			case unicode.IsUpper(prev) && unicode.IsUpper(r) && nextLower:
				flush()
			case unicode.IsLower(prev) && unicode.IsDigit(r):
				flush()
			case unicode.IsDigit(prev) && unicode.IsUpper(r) && nextLower:
				flush()
			}
		}
		buf.WriteRune(r)
	}
	flush()
	return tokens
}
