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
	pemBlockRe = regexp.MustCompile(`(?s)-----BEGIN [^-]+-----.*?-----END [^-]+-----`)
	pemOpenRe  = regexp.MustCompile(`(?s)-----BEGIN [^-]+-----.*$`)

	authHeaderKeyRe      = regexp.MustCompile(`(?im)(^|[ \t,;{"'\[])((?:Proxy-)?Authorization)([ \t]*:[ \t]*)`)
	authHeaderParamValRe = regexp.MustCompile(`^(?:[A-Za-z0-9._-]+[ \t]+)?[A-Za-z0-9._-]+=(?:"(?:\\.|[^"\\\r\n])*"|\\"(?:[^"\\\r\n]|\\\\)*\\"|'(?:\\.|[^'\\\r\n])*'|[^\s"',;}\]\r\n]+)(?:[ \t]*,[ \t]*[A-Za-z0-9._-]+=(?:"(?:\\.|[^"\\\r\n])*"|\\"(?:[^"\\\r\n]|\\\\)*\\"|'(?:\\.|[^'\\\r\n])*'|[^\s"',;}\]\r\n]+))*`)

	bearerRe   = regexp.MustCompile(`(?i)\b(Bearer|Basic)([ \t]+)([^\s'"\\,;}\])<]+)`)
	jwtRe      = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*\b`)
	tokenRe    = regexp.MustCompile(`\b(?:hugo_sk_[A-Za-z0-9_-]+|ya29\.[A-Za-z0-9._-]+|gh[pousr]_[A-Za-z0-9_]{10,}|github_pat_[A-Za-z0-9_]{10,}|AKIA[0-9A-Z]{16}|AIza[A-Za-z0-9_-]{20,}|sk-[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{10,})\b`)
	urlCredsRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^\s/?#'"<>()\[\]{}@]+)@`)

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
		unquotedVal := `(\[REDACTED\]|[^\s,;}\])&'"\\]+)`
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

func isKeyIdentByte(c byte) bool {
	return (c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') ||
		c == '_' || c == '.' || c == '-'
}

func isBareKeyBoundary(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '(', '[', '{', ',', ';', '|', '&', '?':
		return true
	default:
		return false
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
	var key string
	switch {
	case strings.HasSuffix(trimmed, `\"`):
		idx := strings.LastIndex(trimmed[:len(trimmed)-2], `\"`)
		if idx < 0 {
			return false
		}
		key = trimmed[idx+2 : len(trimmed)-2]
	case strings.HasSuffix(trimmed, `\'`):
		idx := strings.LastIndex(trimmed[:len(trimmed)-2], `\'`)
		if idx < 0 {
			return false
		}
		key = trimmed[idx+2 : len(trimmed)-2]
	case strings.HasSuffix(trimmed, `"`):
		idx := strings.LastIndexByte(trimmed[:len(trimmed)-1], '"')
		if idx < 0 {
			return false
		}
		key = trimmed[idx+1 : len(trimmed)-1]
	case strings.HasSuffix(trimmed, `'`):
		idx := strings.LastIndexByte(trimmed[:len(trimmed)-1], '\'')
		if idx < 0 {
			return false
		}
		key = trimmed[idx+1 : len(trimmed)-1]
	default:
		start := len(trimmed)
		for start > 0 && isKeyIdentByte(trimmed[start-1]) {
			start--
		}
		if start > 0 && !isBareKeyBoundary(trimmed[start-1]) {
			return false
		}
		key = trimmed[start:]
	}
	return key != "" && isSecretKey(key)
}

func precededByOddBackslashes(s string, idx int) bool {
	bs := 0
	for j := idx - 1; j >= 0 && s[j] == '\\'; j-- {
		bs++
	}
	return bs%2 == 1
}

func unquoteGoOrJSONString(lit string) (string, bool) {
	var inner string
	if err := json.Unmarshal([]byte(lit), &inner); err == nil {
		return inner, true
	}
	if unquoted, err := strconv.Unquote(lit); err == nil {
		return unquoted, true
	}
	return "", false
}

func redactAuthHeaders(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	pos := 0
	for pos < len(s) {
		loc := authHeaderKeyRe.FindStringSubmatchIndex(s[pos:])
		if loc == nil {
			b.WriteString(s[pos:])
			break
		}
		// Guard against (?m)^ matching index 0 of the sliced suffix s[pos:] mid-line.
		if loc[2] == 0 && loc[3] == 0 && pos > 0 && s[pos-1] != '\n' && s[pos-1] != '\r' {
			b.WriteByte(s[pos])
			pos++
			continue
		}
		// Match group 1 = leading delimiter (or empty at line start),
		// group 2 = header name, group 3 = ": " separator.
		delimEnd := pos + loc[3]
		hdrStart := pos + loc[4]
		hdrEnd := pos + loc[5]
		valStart := pos + loc[7]

		lineStart := strings.LastIndexAny(s[:hdrStart], "\r\n") + 1
		lineEnd := len(s)
		if nl := strings.IndexAny(s[valStart:], "\r\n"); nl >= 0 {
			lineEnd = valStart + nl
		}
		atLineStart := strings.Trim(s[lineStart:hdrStart], " \t") == ""

		valEnd := scanAuthHeaderValueEnd(s, lineStart, hdrStart, valStart, lineEnd, atLineStart)
		val := strings.TrimRight(s[valStart:valEnd], " \t")
		if val == redactedSecret {
			b.WriteString(s[pos:valEnd])
			pos = valEnd
			continue
		}
		if val == "" && !atLineStart {
			b.WriteString(s[pos:valStart])
			pos = valStart
			continue
		}

		// Preserve mid-sentence lowercase English prose such as
		// "note: check authorization: role policy keeps trailing prose" while still
		// redacting all header forms (capitalized, Proxy-Authorization, delimited,
		// log-prefixed, 1-2 token values, or values containing non-prose characters).
		if !atLineStart && s[hdrStart:hdrEnd] == "authorization" &&
			isPrecededByLowercaseWord(s, lineStart, hdrStart) && isLowercaseProseValue(val) {
			b.WriteString(s[pos:valStart])
			pos = valStart
			continue
		}

		b.WriteString(s[pos:delimEnd])
		b.WriteString(s[hdrStart:hdrEnd])
		if atLineStart {
			b.WriteString(": ")
		} else {
			b.WriteString(s[hdrEnd:valStart])
		}
		b.WriteString(redactedSecret)
		pos = valEnd
	}
	return b.String()
}

func scanAuthHeaderValueEnd(s string, lineStart, hdrStart, valStart, lineEnd int, atLineStart bool) int {
	if atLineStart {
		return lineEnd
	}
	rest := s[valStart:lineEnd]
	inQuote := hasUnclosedQuote(s[lineStart:hdrStart])
	i := valStart
	if strings.HasPrefix(rest, redactedSecret) {
		i = valStart + len(redactedSecret)
	} else if loc := authHeaderParamValRe.FindStringIndex(rest); loc != nil && loc[1] > 0 {
		end := valStart + loc[1]
		if end < lineEnd && (s[end] == '"' || s[end] == '\'') && precededByOddBackslashes(s[valStart:end], end-valStart) {
			return end - 1
		}
		i = end
	}
	for i < lineEnd {
		ch := s[i]
		if !inQuote && (ch == '{' || ch == '[') {
			dec := json.NewDecoder(strings.NewReader(s[i:lineEnd]))
			dec.UseNumber()
			var v any
			if err := dec.Decode(&v); err == nil && dec.InputOffset() > 0 {
				i += int(dec.InputOffset())
				continue
			}
		}
		if ch == '"' || ch == '\'' || ch == ',' || ch == ';' || ch == '}' || ch == ']' {
			// Do not swallow an escaping backslash immediately before a closing quote
			// (e.g. \" inside an escaped JSON string literal).
			if (ch == '"' || ch == '\'') && precededByOddBackslashes(s[valStart:i], i-valStart) {
				return i - 1
			}
			return i
		}
		i++
	}
	return lineEnd
}

func hasUnclosedQuote(prefix string) bool {
	inDouble := false
	inSingle := false
	for i := 0; i < len(prefix); i++ {
		if prefix[i] == '\\' && i+1 < len(prefix) {
			i++
			continue
		}
		switch prefix[i] {
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		}
	}
	return inDouble || inSingle
}

func isPrecededByLowercaseWord(s string, lineStart, hdrStart int) bool {
	j := hdrStart - 1
	if j < lineStart || (s[j] != ' ' && s[j] != '\t') {
		return false
	}
	for j >= lineStart && (s[j] == ' ' || s[j] == '\t') {
		j--
	}
	return j >= lineStart && s[j] >= 'a' && s[j] <= 'z'
}

func isLowercaseProseValue(val string) bool {
	words := strings.Fields(val)
	if len(words) < 3 {
		return false
	}
	for _, w := range words {
		for i := 0; i < len(w); i++ {
			if w[i] < 'a' || w[i] > 'z' {
				return false
			}
		}
	}
	return true
}

// containsSpannedJSON reports whether a candidate quoted span s[start:end] crosses
// into an unescaped JSON object or array starting inside (start, end) whose decoded
// extent runs past end (or is assigned to a secret key), indicating an unpaired quote
// before a real JSON payload.
func containsSpannedJSON(s string, start, end int) bool {
	for j := start + 1; j < end; j++ {
		if s[j] != '{' && s[j] != '[' {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(s[j:]))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err == nil {
			n := int(dec.InputOffset())
			if n > 0 && (j+n > end || endsWithSecretKeyAssignment(s[start+1:j])) {
				return true
			}
		}
	}
	return false
}

// startsEscapedJSONLiteral reports whether s[pos:] begins with a quoted JSON string
// literal (such as "{\"secret\":{...}}") so an earlier unpaired '"' cannot consume
// its opening quote.
func startsEscapedJSONLiteral(s string, pos int) bool {
	end, ok := scanGoQuotedStringEnd(s, pos)
	if !ok {
		return false
	}
	lit := s[pos:end]
	if !strings.Contains(lit, `\"`) || (!strings.Contains(lit, "{") && !strings.Contains(lit, "[")) {
		return false
	}
	unquoted, ok := unquoteGoOrJSONString(lit)
	if !ok {
		return false
	}
	trimmed := strings.TrimSpace(unquoted)
	if len(trimmed) < 2 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var v any
	return dec.Decode(&v) == nil && strings.TrimSpace(trimmed[dec.InputOffset():]) == ""
}

// redactTextWithEmbeddedJSON redacts Authorization headers first, then walks s
// deterministically to redact embedded JSON objects/arrays and quoted JSON string
// literals via encoding/json while applying plain-text secret redaction elsewhere.
func redactTextWithEmbeddedJSON(s string, depth int) string {
	// Scrub Authorization / Proxy-Authorization headers BEFORE embedded JSON scanning
	// so JSON tokens inside a header never leak trailing header secrets.
	s = redactAuthHeaders(s)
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
		if ch == '"' && !precededByOddBackslashes(s, i) {
			end, ok := scanGoQuotedStringEnd(s, i)
			if !ok || containsSpannedJSON(s, i, end) || startsEscapedJSONLiteral(s, end-1) {
				// Unterminated quote or unpaired quote crossing into a following JSON
				// object/array or escaped-JSON literal: advance past only this '"'.
				i++
				continue
			}
			lit := s[i:end]
			if strings.Contains(lit, `\"`) && (strings.Contains(lit, "{") || strings.Contains(lit, "[")) {
				if unquoted, uok := unquoteGoOrJSONString(lit); uok {
					prefix := s[last:i]
					if endsWithSecretKeyAssignment(prefix) {
						b.WriteString(redactPlainText(prefix))
						b.WriteString(`"` + redactedSecret + `"`)
						i = end
						last = i
						continue
					}
					if redactedJSON, rok := tryRedactWholeJSON(unquoted); rok && redactedJSON != unquoted {
						if quoted, qok := marshalJSONNoEscape(redactedJSON); qok {
							b.WriteString(redactPlainText(prefix))
							b.WriteString(quoted)
							i = end
							last = i
							continue
						}
					}
					redactedSub := redactTextWithEmbeddedJSON(unquoted, depth+1)
					if redactedSub != unquoted {
						if quoted, qok := marshalJSONNoEscape(redactedSub); qok {
							b.WriteString(redactPlainText(prefix))
							b.WriteString(quoted)
							i = end
							last = i
							continue
						}
					}
				}
			}
			// Self-contained quoted string that did not require JSON rewriting: advance
			// past its closing '"' (keeping last unchanged so redactPlainText still
			// inspects KV assignments like password="...") so the closing '"' is never
			// rescanned as a new opening quote.
			i = end
			continue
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
	out = redactAuthHeaders(out)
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

func isHexByte(b byte) bool {
	_, ok := hexVal(b)
	return ok
}

func isEmailLocalByte(b byte) bool {
	return b >= 0x80 ||
		(b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '.' || b == '_' || b == '%' || b == '+' || b == '-'
}

func isEmailLocalAtom(a decodedAtom) bool {
	if isEmailLocalByte(a.ch) {
		return true
	}
	// Treat percent-encoded space (%20) inside an unquoted local-part as part of
	// the email span (e.g. alice%20bob%40acme.test), while raw spaces stay boundaries.
	if a.ch == ' ' && a.origEnd-a.origStart > 1 {
		return true
	}
	return false
}

// isPercentWrapperDelimiter identifies structural URL/SCIM/JSON delimiter bytes
// (such as %22 quote, %27 apostrophe, %3D '=', %26 '&') so wrapper delimiters
// around emails are preserved while %XX local-part bytes (%20, %C3%A9, %be) are not.
func isPercentWrapperDelimiter(b byte) bool {
	switch b {
	case '"', '\'', '=', '&', '?', '/', ':', ';', ',', '<', '>', '(', ')', '[', ']', '{', '}', '\r', '\n', '\t', '\\':
		return true
	default:
		return false
	}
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

// trimLeadingBackslashEscape excludes JSON/Go escape letter(s) (\n, \r, \t, \b,
// \f, \xXX, \uXXXX) when a local-part begins immediately after an odd backslash run.
func trimLeadingBackslashEscape(atoms []decodedAtom, l, at int) int {
	if l <= 0 || atoms[l-1].ch != '\\' {
		return l
	}
	bs := 0
	for j := l - 1; j >= 0 && atoms[j].ch == '\\'; j-- {
		bs++
	}
	if bs%2 == 0 {
		return l
	}
	switch atoms[l].ch {
	case 'n', 'r', 't', 'b', 'f':
		return l + 1
	case 'x':
		if l+2 < at && isHexByte(atoms[l+1].ch) && isHexByte(atoms[l+2].ch) {
			return l + 3
		}
	case 'u':
		if l+4 < at &&
			isHexByte(atoms[l+1].ch) &&
			isHexByte(atoms[l+2].ch) &&
			isHexByte(atoms[l+3].ch) &&
			isHexByte(atoms[l+4].ch) {
			return l + 5
		}
	}
	return l
}

func findEmailSpansInAtoms(atoms []decodedAtom) []byteSpan {
	n := len(atoms)
	if n == 0 {
		return nil
	}
	// Only mark %XX triplets that decode to structural URL/SCIM/JSON delimiters
	// (%22, %27, %3D, %26, etc.) as boundaries; non-ASCII UTF-8 (%C3%A9),
	// literal %+hex (100%beef), and %20 stay part of the local-part span.
	isDelim := make([]bool, n)
	for i := 0; i < n; i++ {
		if atoms[i].ch == '%' && i+2 < n {
			hi, ok1 := hexVal(atoms[i+1].ch)
			lo, ok2 := hexVal(atoms[i+2].ch)
			if ok1 && ok2 && isPercentWrapperDelimiter((hi<<4)|lo) {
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
		for l > 0 && !isDelim[l-1] && isEmailLocalAtom(atoms[l-1]) {
			l--
		}
		if l == at {
			continue
		}
		l = trimLeadingBackslashEscape(atoms, l, at)
		if l >= at {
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
// e-mail address in s (including %40, %2540, %2e, UTF-8 %C3%A9, %20, and literal '%'
// in local-parts) with <redacted-email> while preserving JSON backslash escapes and
// surrounding URL-encoded wrapper delimiters.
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
