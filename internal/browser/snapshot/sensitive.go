package snapshot

import (
	"strings"
	"unicode"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// SensitiveReason identifies which signal classified an element as sensitive.
type SensitiveReason string

const (
	SensitiveReasonNone         SensitiveReason = ""
	SensitiveReasonExplicit     SensitiveReason = "explicit"
	SensitiveReasonType         SensitiveReason = "type"
	SensitiveReasonAutocomplete SensitiveReason = "autocomplete"
	SensitiveReasonName         SensitiveReason = "name"
	SensitiveReasonID           SensitiveReason = "id"
	SensitiveReasonPlaceholder  SensitiveReason = "placeholder"
	SensitiveReasonLabel        SensitiveReason = "label"
	SensitiveReasonDescription  SensitiveReason = "description"
	SensitiveReasonExtraAttr    SensitiveReason = "extra_attr"
	SensitiveReasonValuePattern SensitiveReason = "value_pattern"
)

// FieldSignals carries all DOM and accessibility signals evaluated to decide
// whether a field contains sensitive input (password, OTP, card, token, etc.)
// whose value must be masked to empty in trees, transcripts, and event logs.
type FieldSignals struct {
	Role         string
	TagName      string
	Type         string
	Autocomplete string
	Name         string
	ID           string
	Placeholder  string
	Label        string
	Description  string
	Value        string
	Explicit     bool
	ExtraAttrs   map[string]string
}

var sensitiveAutocompleteTokens = map[string]struct{}{
	"current-password":   {},
	"new-password":       {},
	"password":           {},
	"one-time-code":      {},
	"otp":                {},
	"totp":               {},
	"cc-number":          {},
	"cc-csc":             {},
	"cc-exp":             {},
	"cc-exp-month":       {},
	"cc-exp-year":        {},
	"cc-name":            {},
	"cc-given-name":      {},
	"cc-additional-name": {},
	"cc-family-name":     {},
	"cc-type":            {},
	"cvv":                {},
	"cvc":                {},
	"csc":                {},
	"pin":                {},
	"ssn":                {},
	"security-code":      {},
	"secret":             {},
	"token":              {},
	"webauthn":           {},
}

// single-token matches (checked against tokenized words from camelCase/snake_case/kebab-case/spaces).
var sensitiveSingleTokens = map[string]struct{}{
	"password":        {},
	"passwords":       {},
	"passwd":          {},
	"passphrase":      {},
	"passcode":        {},
	"pwd":             {},
	"pin":             {},
	"pincode":         {},
	"otp":             {},
	"totp":            {},
	"hotp":            {},
	"2fa":             {},
	"mfa":             {},
	"cvv":             {},
	"cvv2":            {},
	"cvc":             {},
	"cvc2":            {},
	"csc":             {},
	"ccnum":           {},
	"ccnumber":        {},
	"cardnumber":      {},
	"cardnum":         {},
	"creditcard":      {},
	"debitcard":       {},
	"iban":            {},
	"ssn":             {},
	"taxid":           {},
	"secret":          {},
	"secrets":         {},
	"token":           {},
	"tokens":          {},
	"apikey":          {},
	"bearer":          {},
	"credential":      {},
	"credentials":     {},
	"passkey":         {},
	"onetimecode":     {},
	"onetimepassword": {},
	"privkey":         {},
	"privatekey":      {},
	"secretkey":       {},
	"accesskey":       {},
	"signingkey":      {},
	"clientsecret":    {},
	"masterkey":       {},
}

// multi-token phrases checked against normalized space-separated token sequences.
var sensitivePhrases = []string{
	"one time code",
	"one time password",
	"one time pass",
	"verification code",
	"verify code",
	"security code",
	"auth code",
	"authentication code",
	"authenticator code",
	"sms code",
	"login code",
	"confirmation code",
	"recovery code",
	"backup code",
	"2fa code",
	"mfa code",
	"two factor",
	"six digit code",
	"6 digit code",
	"pin code",
	"credit card",
	"debit card",
	"card number",
	"card num",
	"card no",
	"cc number",
	"cc num",
	"cc exp",
	"cc csc",
	"card exp",
	"card expiry",
	"expiration date",
	"expiry date",
	"security digits",
	"routing number",
	"bank account",
	"account number",
	"sort code",
	"swift code",
	"social security",
	"tax id",
	"national id",
	"passport number",
	"driver license",
	"drivers license",
	"api key",
	"access key",
	"secret key",
	"private key",
	"signing key",
	"encryption key",
	"ssh key",
	"pgp key",
	"client secret",
	"webhook secret",
	"master key",
	"access token",
	"refresh token",
	"auth token",
	"session token",
	"bearer token",
	"personal access",
}

// inputCapableRoles lists accessibility roles and HTML element names that accept
// or display editable/form input values.
var inputCapableRoles = map[string]struct{}{
	"textbox":         {},
	"searchbox":       {},
	"combobox":        {},
	"spinbutton":      {},
	"password":        {},
	"input":           {},
	"textarea":        {},
	"textfield":       {},
	"text":            {},
	"datetime":        {},
	"date":            {},
	"inputtime":       {},
	"contenteditable": {},
}

// IsSensitiveField reports whether sig identifies a sensitive field whose value
// must be masked to empty.
func IsSensitiveField(sig FieldSignals) bool {
	sensitive, _ := ClassifySensitive(sig)
	return sensitive
}

// ClassifySensitive evaluates all DOM and accessibility signals on a field and
// returns whether it is sensitive along with the first matching reason.
func ClassifySensitive(sig FieldSignals) (bool, SensitiveReason) {
	if sig.Explicit {
		return true, SensitiveReasonExplicit
	}

	// 1. HTML input type (always decisive, even before a value is entered).
	inputType := strings.ToLower(strings.TrimSpace(sig.Type))
	if inputType == "password" {
		return true, SensitiveReasonType
	}

	// 2. HTML autocomplete tokens (WHATWG allows space-separated section/contact/field tokens).
	if matchesSensitiveAutocomplete(sig.Autocomplete) {
		return true, SensitiveReasonAutocomplete
	}

	// Only evaluate name/id/placeholder/label/description/extra attrs for
	// input-capable elements or nodes that actually carry a value. This prevents
	// false positives on headings/buttons/links like "Forgot password" or "Sign in".
	inputLike := isInputCapable(sig) || strings.TrimSpace(sig.Value) != ""
	if !inputLike {
		return false, SensitiveReasonNone
	}

	// 3. name attribute.
	if matchesSensitiveText(sig.Name) {
		return true, SensitiveReasonName
	}

	// 4. id attribute.
	if matchesSensitiveText(sig.ID) {
		return true, SensitiveReasonID
	}

	// 5. placeholder attribute.
	if matchesSensitiveText(sig.Placeholder) || looksLikeMaskedPlaceholder(sig.Placeholder) {
		return true, SensitiveReasonPlaceholder
	}

	// 6. Accessible label / <label> / aria-label / AX Name.
	if matchesSensitiveText(sig.Label) {
		return true, SensitiveReasonLabel
	}

	// 7. AX description / aria-describedby.
	if matchesSensitiveText(sig.Description) {
		return true, SensitiveReasonDescription
	}

	// 8. Additional DOM/AX attributes (for example data-testid, aria-roledescription).
	for k, v := range sig.ExtraAttrs {
		keyLow := strings.ToLower(strings.TrimSpace(k))
		if keyLow == "autocomplete" && matchesSensitiveAutocomplete(v) {
			return true, SensitiveReasonAutocomplete
		}
		if keyLow == "type" && strings.EqualFold(strings.TrimSpace(v), "password") {
			return true, SensitiveReasonType
		}
		if matchesSensitiveText(v) {
			return true, SensitiveReasonExtraAttr
		}
	}

	// 9. Value-pattern backstop: bullet-masked password text or known credential token shapes.
	if looksLikeSensitiveValue(sig.Value) {
		return true, SensitiveReasonValuePattern
	}

	return false, SensitiveReasonNone
}

func isInputCapable(sig FieldSignals) bool {
	tag := strings.ToLower(strings.TrimSpace(sig.TagName))
	if tag == "input" || tag == "textarea" {
		// Non-text button inputs do not hold user secret input values.
		t := strings.ToLower(strings.TrimSpace(sig.Type))
		switch t {
		case "button", "submit", "reset", "image", "checkbox", "radio", "range", "color", "file":
			return false
		default:
			return true
		}
	}
	role := strings.ToLower(strings.TrimSpace(sig.Role))
	if _, ok := inputCapableRoles[role]; ok {
		return true
	}
	if strings.TrimSpace(sig.Type) != "" {
		t := strings.ToLower(strings.TrimSpace(sig.Type))
		switch t {
		case "text", "password", "tel", "number", "email", "search", "url", "hidden":
			return true
		}
	}
	return false
}

func matchesSensitiveAutocomplete(ac string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(ac))
	if trimmed == "" || trimmed == "on" || trimmed == "off" {
		return false
	}
	for tok := range strings.FieldsSeq(trimmed) {
		if _, ok := sensitiveAutocompleteTokens[tok]; ok {
			return true
		}
		if strings.HasPrefix(tok, "cc-") {
			return true
		}
		if strings.HasSuffix(tok, "-password") {
			return true
		}
	}
	return false
}

func matchesSensitiveText(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	tokens := tokenizeIdentifiers(raw)
	if len(tokens) == 0 {
		return false
	}
	for _, tok := range tokens {
		if _, ok := sensitiveSingleTokens[tok]; ok {
			return true
		}
	}
	joined := " " + strings.Join(tokens, " ") + " "
	for _, phrase := range sensitivePhrases {
		if strings.Contains(joined, " "+phrase+" ") {
			return true
		}
	}
	return false
}

// tokenizeIdentifiers splits camelCase, PascalCase, snake_case, kebab-case,
// punctuation, and whitespace into lowercase alphanumeric tokens.
func tokenizeIdentifiers(s string) []string {
	runes := []rune(s)
	var tokens []string
	var cur []rune

	flush := func() {
		if len(cur) > 0 {
			tokens = append(tokens, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}

	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if len(cur) > 0 {
			prev := cur[len(cur)-1]
			// Split lower->upper ("cardNumber" -> "card", "number") and
			// acronym->word ("APIToken" -> "api", "token").
			if unicode.IsUpper(r) && unicode.IsLower(prev) {
				flush()
			} else if unicode.IsUpper(r) && unicode.IsUpper(prev) && i+1 < len(runes) && unicode.IsLower(runes[i+1]) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return tokens
}

// looksLikeMaskedPlaceholder catches common password/card mask placeholders
// such as "••••••••" or "•••• •••• •••• ••••" or "XXXX-XXXX-XXXX-XXXX".
func looksLikeMaskedPlaceholder(placeholder string) bool {
	trimmed := strings.TrimSpace(placeholder)
	if len(trimmed) < 4 {
		return false
	}
	bulletCount := 0
	for _, r := range trimmed {
		switch r {
		case '•', '●', '*', '◦', '▪':
			bulletCount++
		case ' ', '-', '/':
		default:
			return false
		}
	}
	return bulletCount >= 4
}

func looksLikeSensitiveValue(val string) bool {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return false
	}
	// Detect Chromium's masked password dots (e.g. "••••••••").
	if isMaskBulletRun(trimmed) {
		return true
	}
	// Detect well-known credential / token patterns via HUGO's shared telemetry scrubber.
	if telemetry.ScrubString(trimmed, false) != trimmed {
		return true
	}
	return false
}

func isMaskBulletRun(s string) bool {
	count := 0
	for _, r := range s {
		switch r {
		case '•', '●', '◦', '*':
			count++
		default:
			return false
		}
	}
	return count >= 3
}

// MaskNode applies sensitive-field redaction in place to n and all descendants.
// Every sensitive node has Sensitive=true, Value="", and any text-bearing child
// nodes stripped so filled secrets can never leak through AX child StaticText.
func MaskNode(n *Node) int {
	if n == nil {
		return 0
	}
	masked := 0
	sig := FieldSignals{
		Role:     n.Role,
		Type:     n.InputType,
		Label:    n.Name,
		Value:    n.Value,
		Explicit: n.Sensitive,
	}
	if IsSensitiveField(sig) {
		n.Sensitive = true
		n.Value = ""
		// Drop descendant text mirrors inside sensitive inputs (e.g., Chromium's
		// StaticText / InlineTextBox children carrying typed input text).
		n.Children = nil
		return 1
	}
	for i := range n.Children {
		masked += MaskNode(&n.Children[i])
	}
	return masked
}

// MaskNodes returns a deep-copied slice of Nodes with all sensitive inputs redacted.
func MaskNodes(nodes []Node) ([]Node, int) {
	if len(nodes) == 0 {
		return nil, 0
	}
	out := make([]Node, len(nodes))
	totalMasked := 0
	for i := range nodes {
		out[i] = cloneNode(nodes[i])
		totalMasked += MaskNode(&out[i])
	}
	return out, totalMasked
}

func cloneNode(n Node) Node {
	cp := n
	if len(n.State) > 0 {
		cp.State = append([]string(nil), n.State...)
	}
	if len(n.Children) > 0 {
		cp.Children = make([]Node, len(n.Children))
		for i := range n.Children {
			cp.Children[i] = cloneNode(n.Children[i])
		}
	}
	return cp
}

// MaskBrowserNodes applies both pkg/ports and BRW-SNAPSHOT sensitive-field rules
// recursively over a ports.BrowserNode tree, returning a freshly masked copy.
func MaskBrowserNodes(nodes []ports.BrowserNode) []ports.BrowserNode {
	if len(nodes) == 0 {
		return nil
	}
	base := ports.MaskSensitiveBrowserNodes(nodes)
	out := make([]ports.BrowserNode, len(base))
	for i := range base {
		out[i] = maskBrowserNode(base[i])
	}
	return out
}

func maskBrowserNode(n ports.BrowserNode) ports.BrowserNode {
	sig := FieldSignals{
		Role:     n.Role,
		Type:     n.InputType,
		Label:    n.Name,
		Value:    n.Value,
		Explicit: n.Sensitive,
	}
	if IsSensitiveField(sig) {
		n.Sensitive = true
		n.Value = ""
		n.Children = nil
		return n
	}
	if len(n.Children) > 0 {
		children := make([]ports.BrowserNode, len(n.Children))
		for i := range n.Children {
			children[i] = maskBrowserNode(n.Children[i])
		}
		n.Children = children
	}
	return n
}

// SanitizeForEventLog returns a safe summary string for event-log and audit
// records, scrubbing any secret tokens or password-like patterns.
func SanitizeForEventLog(summary string) string {
	return telemetry.ScrubString(strings.TrimSpace(summary), false)
}
