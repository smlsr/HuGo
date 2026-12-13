package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	redactedSecret = "[REDACTED]"
	redactedPEM    = "<redacted-pem>"
	redactedCreds  = "<redacted-credentials>"
	redactedEmail  = "<redacted-email>"

	maxJSONDepth          = 12
	maxPercentDecodeDepth = 3
)

const baseSecretKeyPattern = `password|passwd|pwd|tokens?|secrets?|api[_-]?key|auth[_-]?string|private[_-]?key|` +
	`signing[_-]?key|admin[_-]?key|credentials?|dsn|database[_-]?url|redis[_-]?url|` +
	`jwk|proxy-authorization|authorization|set-cookie|cookie|x-api-key|x-bf-vk|` +
	`kms[_-]?key(?:[_-][a-z0-9_-]+)?|apns[_-]?key|webpush[_-]?vapid[_-]?private|hugo[_-]?companion[_-]?link|` +
	`[a-z0-9][a-z0-9_-]*_(?:tokens|data|private|link)`

var (
	pemBlockRe   = regexp.MustCompile(`(?s)-----BEGIN [^-]+-----.*?-----END [^-]+-----`)
	pemOpenRe    = regexp.MustCompile(`(?s)-----BEGIN [^-]+-----.*$`)
	authHeaderRe = regexp.MustCompile(`(?im)(^|[\r\n,;]|[ \t])((?:Proxy-)?Authorization)([ \t]*:[ \t]*)([^\r\n]+)`)
	bearerRe     = regexp.MustCompile(`(?i)\b(Bearer|Basic)([ \t]+)([^\s'"\\,;}\])<]+)`)
	jwtRe        = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*\b`)
	tokenRe      = regexp.MustCompile(`\b(?:hugo_sk_[A-Za-z0-9_-]+|ya29\.[A-Za-z0-9._-]+|gh[pousr]_[A-Za-z0-9_]{10,}|github_pat_[A-Za-z0-9_]{10,}|AKIA[0-9A-Z]{16}|AIza[A-Za-z0-9_-]{20,}|sk-[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{10,})\b`)
	urlCredsRe   = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^\s/?#'"<>()\[\]{}@]+)@`)

	manifestKeyLineRe = regexp.MustCompile(`^\s*-?\s*(?:key|env_var|secret_id)\s*:\s*["']?([A-Za-z0-9_.-]+)["']?\s*$`)

	secretReOnce      sync.Once
	secretKeyNameRe   *regexp.Regexp
	kvQuotedSecretRe  *regexp.Regexp
	kvUnquotedColonRe *regexp.Regexp
	kvUnquotedEqRe    *regexp.Regexp
)

func initSecretRegexes() {
	secretReOnce.Do(func() {
		patterns := []string{baseSecretKeyPattern}
		for _, name := range loadManifestSecretKeys() {
			patterns = append(patterns, regexp.QuoteMeta(name))
		}
		keyCore := strings.Join(patterns, "|")
		keyIdent := `[A-Za-z0-9_.-]*(?:` + keyCore + `)[A-Za-z0-9_.-]*`
		secretKeyNameRe = regexp.MustCompile(`(?i)^` + keyIdent + `$`)

		// Require matched quotes or a clean token boundary before bare keys so URL
		// path segments like "/api/v1/platform/secrets": are never mis-redacted.
		keyPart := `(?:"` + keyIdent + `"|'` + keyIdent + `'|\\"` + keyIdent + `\\"|\\'` + keyIdent + `\\'|` + `(?:^|[\s(\[{,;|&?])` + keyIdent + `)`

		// Quoted string values support escaped quotes (\" / \') and match empty "" / ''
		// cleanly without consuming the next key on the same line. A line-truncated
		// quoted secret without a closing quote is also scrubbed to end-of-line.
		quotedVal := `(\\"(?:\\\\.|[^"\\\r\n]|\\[^"])*\\"|\\'(?:\\\\.|[^'\\\r\n]|\\[^'])*\\'|"(?:\\.|[^"\\\r\n])*"|'(?:\\.|[^'\\\r\n])*'|"(?:\\.|[^"\\\r\n])*$|'(?:\\.|[^'\\\r\n])*$)`
		kvQuotedSecretRe = regexp.MustCompile(`(?im)(` + keyPart + `[ \t]*[:=][ \t]*)` + quotedVal)

		// Unquoted values after ':' allow optional horizontal whitespace; after '=' require
		// either tight "k=v" or spaced "k = v" so empty "password= next=ok" never eats "next=ok".
		unquotedVal := `([^\s,;}\])&'"\\]+)`
		kvUnquotedColonRe = regexp.MustCompile(`(?i)(` + keyPart + `[ \t]*:[ \t]*)` + unquotedVal)
		kvUnquotedEqRe = regexp.MustCompile(`(?i)(` + keyPart + `(?:=|[ \t]+=[ \t]+))` + unquotedVal)
	})
}

func isSecretKey(key string) bool {
	initSecretRegexes()
	return secretKeyNameRe.MatchString(strings.TrimSpace(key))
}

func loadManifestSecretKeys() []string {
	candidates := []string{filepath.Join("scripts", "secrets", "manifest.yaml")}
	if _, file, _, ok := runtime.Caller(0); ok {
		candidates = append([]string{
			filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "secrets", "manifest.yaml")),
		}, candidates...)
	}

	seen := make(map[string]bool)
	for _, path := range candidates {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			m := manifestKeyLineRe.FindStringSubmatch(scanner.Text())
			if len(m) == 2 {
				seen[m[1]] = true
			}
		}
		_ = f.Close()
		if len(seen) > 0 {
			break
		}
	}

	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

// Redact scrubs tokens, secrets, passwords, PEM material, URL userinfo,
// Authorization headers, JSON secret objects/arrays/strings, and KV assignments.
func Redact(s string) string {
	if s == "" {
		return ""
	}
	if redacted, ok := tryRedactWholeJSON(s); ok {
		return redacted
	}
	return redactTextWithEmbeddedJSON(s, 0)
}

func marshalJSONNoEscape(v any) (string, bool) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", false
	}
	return strings.TrimSuffix(buf.String(), "\n"), true
}

func tryRedactWholeJSON(s string) (string, bool) {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) < 2 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return "", false
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", false
	}
	if strings.TrimSpace(trimmed[dec.InputOffset():]) != "" {
		return "", false
	}
	redacted := redactJSONValue(v, 0)
	return marshalJSONNoEscape(redacted)
}

func redactJSONValue(v any, depth int) any {
	if depth > maxJSONDepth {
		return redactedSecret
	}
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, elem := range val {
			if isSecretKey(k) {
				if elem == nil {
					out[k] = nil
				} else if _, isBool := elem.(bool); isBool {
					out[k] = elem
				} else {
					out[k] = redactedSecret
				}
				continue
			}
			out[k] = redactJSONValue(elem, depth+1)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = redactJSONValue(elem, depth+1)
		}
		return out
	case string:
		trimmed := strings.TrimSpace(val)
		if len(trimmed) >= 2 && (trimmed[0] == '{' || trimmed[0] == '[') {
			dec := json.NewDecoder(strings.NewReader(trimmed))
			dec.UseNumber()
			var nested any
			if err := dec.Decode(&nested); err == nil && strings.TrimSpace(trimmed[dec.InputOffset():]) == "" {
				if marshaled, ok := marshalJSONNoEscape(redactJSONValue(nested, depth+1)); ok {
					return marshaled
				}
			}
		}
		return redactTextWithEmbeddedJSON(val, depth+1)
	default:
		return val
	}
}

// endsWithSecretKeyAssignment reports whether prefix ends with a secret key
// assignment such as `FCM_CREDENTIALS=` or `"credentials": ` so an adjacent
// JSON object/array or quoted JSON literal is replaced wholesale.
func endsWithSecretKeyAssignment(prefix string) bool {
	trimmed := strings.TrimRight(prefix, " \t")
	if trimmed == "" {
		return false
	}
	sep := trimmed[len(trimmed)-1]
	if sep != '=' && sep != ':' {
		return false
	}
	trimmed = strings.TrimRight(trimmed[:len(trimmed)-1], " \t")
	if trimmed == "" {
		return false
	}
	// Strip escaped or unescaped quote wrappers around the key name, if present.
	key := trimmed
	switch {
	case strings.HasSuffix(trimmed, `\"`):
		if idx := strings.LastIndex(trimmed[:len(trimmed)-2], `\"`); idx >= 0 {
			key = trimmed[idx+2 : len(trimmed)-2]
		}
	case strings.HasSuffix(trimmed, `\'`):
		if idx := strings.LastIndex(trimmed[:len(trimmed)-2], `\'`); idx >= 0 {
			key = trimmed[idx+2 : len(trimmed)-2]
		}
	case strings.HasSuffix(trimmed, `"`):
		if idx := strings.LastIndexByte(trimmed[:len(trimmed)-1], '"'); idx >= 0 {
			key = trimmed[idx+1 : len(trimmed)-1]
		}
	case strings.HasSuffix(trimmed, `'`):
		if idx := strings.LastIndexByte(trimmed[:len(trimmed)-1], '\''); idx >= 0 {
			key = trimmed[idx+1 : len(trimmed)-1]
		}
	default:
		start := len(trimmed)
		for start > 0 {
			c := trimmed[start-1]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-' {
				start--
				continue
			}
			break
		}
		key = trimmed[start:]
	}
	return key != "" && isSecretKey(key)
}

// redactTextWithEmbeddedJSON walks s deterministically, redacting any valid
// embedded JSON objects/arrays and Go-quoted escaped JSON literals via
// encoding/json, and applying plain-text secret redaction to surrounding text.
func redactTextWithEmbeddedJSON(s string, depth int) string {
	if depth > maxJSONDepth {
		return redactPlainText(s)
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for i := 0; i < len(s); {
		ch := s[i]
		if ch == '{' || ch == '[' {
			dec := json.NewDecoder(strings.NewReader(s[i:]))
			dec.UseNumber()
			var v any
			if err := dec.Decode(&v); err == nil {
				n := int(dec.InputOffset())
				if n > 0 {
					prefix := s[last:i]
					if endsWithSecretKeyAssignment(prefix) {
						b.WriteString(redactPlainText(prefix))
						b.WriteString(redactedSecret)
						i += n
						last = i
						continue
					}
					if marshaled, ok := marshalJSONNoEscape(redactJSONValue(v, depth)); ok {
						b.WriteString(redactPlainText(prefix))
						b.WriteString(marshaled)
						i += n
						last = i
						continue
					}
				}
			}
			i++
			continue
		}
		if ch == '"' {
			if end, ok := scanGoQuotedStringEnd(s, i); ok {
				lit := s[i:end]
				if strings.Contains(lit, `\"`) && (strings.Contains(lit, "{") || strings.Contains(lit, "[")) {
					if unquoted, err := strconv.Unquote(lit); err == nil {
						prefix := s[last:i]
						if endsWithSecretKeyAssignment(prefix) {
							b.WriteString(redactPlainText(prefix))
							b.WriteString(`"` + redactedSecret + `"`)
							i = end
							last = i
							continue
						}
						if redactedJSON, ok := tryRedactWholeJSON(unquoted); ok {
							b.WriteString(redactPlainText(prefix))
							b.WriteString(strconv.Quote(redactedJSON))
							i = end
							last = i
							continue
						}
						redactedSub := redactTextWithEmbeddedJSON(unquoted, depth+1)
						if redactedSub != unquoted {
							b.WriteString(redactPlainText(prefix))
							b.WriteString(strconv.Quote(redactedSub))
							i = end
							last = i
							continue
						}
					}
				}
				i = end
				continue
			}
		}
		i++
	}
	b.WriteString(redactPlainText(s[last:]))
	return b.String()
}

func scanGoQuotedStringEnd(s string, start int) (int, bool) {
	if start >= len(s) || s[start] != '"' {
		return 0, false
	}
	escaped := false
	for i := start + 1; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		switch s[i] {
		case '\\':
			escaped = true
		case '"':
			return i + 1, true
		case '\n', '\r':
			return 0, false
		}
	}
	return 0, false
}

func redactPlainText(s string) string {
	if s == "" {
		return ""
	}
	initSecretRegexes()
	out := pemBlockRe.ReplaceAllString(s, redactedPEM)
	out = pemOpenRe.ReplaceAllString(out, redactedPEM)
	out = urlCredsRe.ReplaceAllString(out, "${1}"+redactedCreds+"@")
	out = authHeaderRe.ReplaceAllString(out, "${1}${2}${3}"+redactedSecret)
	out = bearerRe.ReplaceAllString(out, "${1}${2}"+redactedSecret)
	out = jwtRe.ReplaceAllString(out, redactedSecret)
	out = tokenRe.ReplaceAllString(out, redactedSecret)
	out = replaceKVQuoted(out, kvQuotedSecretRe)
	out = replaceKVUnquoted(out, kvUnquotedColonRe)
	out = replaceKVUnquoted(out, kvUnquotedEqRe)
	return out
}

func replaceKVQuoted(s string, re *regexp.Regexp) string {
	return re.ReplaceAllStringFunc(s, func(match string) string {
		subs := re.FindStringSubmatchIndex(match)
		if len(subs) < 6 {
			return match
		}
		prefix := match[subs[2]:subs[3]]
		val := match[subs[4]:subs[5]]
		switch {
		case strings.HasPrefix(val, `\"`) && strings.HasSuffix(val, `\"`):
			if len(val) == 4 {
				return match
			}
			return prefix + `\"` + redactedSecret + `\"`
		case strings.HasPrefix(val, `\'`) && strings.HasSuffix(val, `\'`):
			if len(val) == 4 {
				return match
			}
			return prefix + `\'` + redactedSecret + `\'`
		case strings.HasPrefix(val, `"`) && strings.HasSuffix(val, `"`):
			if len(val) == 2 {
				return match
			}
			return prefix + `"` + redactedSecret + `"`
		case strings.HasPrefix(val, `'`) && strings.HasSuffix(val, `'`):
			if len(val) == 2 {
				return match
			}
			return prefix + `'` + redactedSecret + `'`
		case strings.HasPrefix(val, `"`):
			return prefix + `"` + redactedSecret + `"`
		case strings.HasPrefix(val, `'`):
			return prefix + `'` + redactedSecret + `'`
		default:
			return prefix + redactedSecret
		}
	})
}

func replaceKVUnquoted(s string, re *regexp.Regexp) string {
	return re.ReplaceAllStringFunc(s, func(match string) string {
		subs := re.FindStringSubmatchIndex(match)
		if len(subs) < 6 {
			return match
		}
		prefix := match[subs[2]:subs[3]]
		val := strings.TrimSpace(match[subs[4]:subs[5]])
		if val == "null" || val == "true" || val == "false" || val == redactedSecret || val == redactedPEM || val == redactedEmail {
			return match
		}
		return prefix + redactedSecret
	})
}

type decodedAtom struct {
	ch        byte
	origStart int
	origEnd   int
}

type byteSpan struct {
	start int
	end   int
}

func hexVal(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func isEmailLocalByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '.' || b == '_' || b == '%' || b == '+' || b == '-'
}

func isEmailDomainByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '.' || b == '-'
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func decodePercentPass(atoms []decodedAtom) ([]decodedAtom, bool) {
	out := make([]decodedAtom, 0, len(atoms))
	changed := false
	for i := 0; i < len(atoms); {
		if atoms[i].ch == '%' && i+2 < len(atoms) {
			hi, ok1 := hexVal(atoms[i+1].ch)
			lo, ok2 := hexVal(atoms[i+2].ch)
			if ok1 && ok2 {
				out = append(out, decodedAtom{
					ch:        (hi << 4) | lo,
					origStart: atoms[i].origStart,
					origEnd:   atoms[i+2].origEnd,
				})
				changed = true
				i += 3
				continue
			}
		}
		out = append(out, atoms[i])
		i++
	}
	return out, changed
}

func findEmailSpansInAtoms(atoms []decodedAtom) []byteSpan {
	n := len(atoms)
	if n == 0 {
		return nil
	}
	// Mark any %XX triplet whose decoded byte is NOT a valid email local-part byte
	// (such as %22 quote, %27 apostrophe, %20 space, %3D '=', %26 '&') as a hard
	// delimiter so URL-encoded wrappers around emails are preserved while literal '%'
	// or %25 / %2B / %2E inside emails stay part of the redacted span.
	isDelim := make([]bool, n)
	for i := 0; i < n; i++ {
		if atoms[i].ch == '%' && i+2 < n {
			hi, ok1 := hexVal(atoms[i+1].ch)
			lo, ok2 := hexVal(atoms[i+2].ch)
			if ok1 && ok2 && !isEmailLocalByte((hi<<4)|lo) {
				isDelim[i] = true
				isDelim[i+1] = true
				isDelim[i+2] = true
				i += 2
			}
		}
	}

	var spans []byteSpan
	for at := 0; at < n; at++ {
		if atoms[at].ch != '@' {
			continue
		}
		l := at
		for l > 0 && !isDelim[l-1] && isEmailLocalByte(atoms[l-1].ch) {
			l--
		}
		if l == at {
			continue
		}
		r := at + 1
		for r < n && !isDelim[r] && isEmailDomainByte(atoms[r].ch) {
			r++
		}
		// Trim trailing sentence punctuation ('.' / '-').
		for r > at+1 && (atoms[r-1].ch == '.' || atoms[r-1].ch == '-') {
			r--
		}
		if !validEmailDomainAtoms(atoms[at+1 : r]) {
			continue
		}
		spans = append(spans, byteSpan{
			start: atoms[l].origStart,
			end:   atoms[r-1].origEnd,
		})
	}
	return spans
}

func validEmailDomainAtoms(domain []decodedAtom) bool {
	if len(domain) < 4 {
		return false
	}
	if domain[0].ch == '.' || domain[0].ch == '-' {
		return false
	}
	lastDot := -1
	for i, a := range domain {
		if a.ch == '.' {
			if i > 0 && domain[i-1].ch == '.' {
				return false
			}
			lastDot = i
		}
	}
	if lastDot <= 0 || len(domain)-lastDot-1 < 2 {
		return false
	}
	for _, a := range domain[lastDot+1:] {
		if !isASCIIAlpha(a.ch) {
			return false
		}
	}
	return true
}

// RedactEmails deterministically replaces every raw, single-, or multi-percent-encoded
// e-mail address in s (including %40, %2540, %2e, and literal or encoded '%' in local
// parts) with <redacted-email> while preserving surrounding URL-encoded delimiters.
func RedactEmails(s string) string {
	if s == "" {
		return ""
	}
	atoms := make([]decodedAtom, len(s))
	for i := 0; i < len(s); i++ {
		atoms[i] = decodedAtom{ch: s[i], origStart: i, origEnd: i + 1}
	}

	var spans []byteSpan
	spans = append(spans, findEmailSpansInAtoms(atoms)...)
	for round := 0; round < maxPercentDecodeDepth; round++ {
		next, changed := decodePercentPass(atoms)
		if !changed {
			break
		}
		atoms = next
		spans = append(spans, findEmailSpansInAtoms(atoms)...)
	}
	if len(spans) == 0 {
		return s
	}

	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].end > spans[j].end
	})

	merged := make([]byteSpan, 0, len(spans))
	for _, sp := range spans {
		if len(merged) == 0 || sp.start > merged[len(merged)-1].end {
			merged = append(merged, sp)
		} else if sp.end > merged[len(merged)-1].end {
			merged[len(merged)-1].end = sp.end
		}
	}

	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, sp := range merged {
		b.WriteString(s[last:sp.start])
		b.WriteString(redactedEmail)
		last = sp.end
	}
	b.WriteString(s[last:])
	return b.String()
}

// isAuthRefusal reports whether status or message text indicates an
// authentication or authorization refusal (401/403).
func isAuthRefusal(status int, text string) bool {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return true
	}
	low := strings.ToLower(text)
	for _, needle := range []string{
		"401",
		"403",
		"unauthorized",
		"unauthenticated",
		"forbidden",
		"invalid_credentials",
		"auth refusal",
		"access denied",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

// RedactDiagnostic scrubs secrets and, whenever the status or message
// represents an auth refusal, also scrubs raw and URL-encoded e-mail
// addresses per AGENTS.md.
func RedactDiagnostic(status int, text string) string {
	clean := Redact(text)
	if isAuthRefusal(status, clean) {
		clean = RedactEmails(clean)
	}
	return clean
}
