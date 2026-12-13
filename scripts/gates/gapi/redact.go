package main

import (
	"bufio"
	"bytes"
	"encoding/json"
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

	bearerRe   = regexp.MustCompile(`(?i)\b(Bearer|Basic)([ \t]+)([^\s'"\\,;}\])<\[][^\s'"\\,;}\])<]*)`)
	jwtRe      = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*\b`)
	tokenRe    = regexp.MustCompile(`\b(?:hugo_sk_[A-Za-z0-9_-]+|ya29\.[A-Za-z0-9._-]+|gh[pousr]_[A-Za-z0-9_]{10,}|github_pat_[A-Za-z0-9_]{10,}|AKIA[0-9A-Z]{16}|AIza[A-Za-z0-9_-]{20,}|sk-[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{10,})\b`)
	urlCredsRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^\s/?#'"<>()\[\]{}@]+)@`)

	// An Authorization header value always runs to the end of its line. The JSON
	// key form "Authorization": is not matched here; the JSON walker and the
	// key=value rules own it.
	authHeaderRe = regexp.MustCompile(`(?i)\b(?:proxy-)?authorization[ \t]*[:=][ \t]*`)
	// A header value counts as already redacted only when nothing but closing
	// punctuation follows the placeholder on that line.
	authValueDoneRe = regexp.MustCompile(`^\[REDACTED\][\s\\"'\]}),;]*$`)
	// An escaped secret key (\"password\": ...) keeps its value only when that
	// value is exactly the placeholder; anything else is redacted to end of line.
	escapedValueDoneRe = regexp.MustCompile(`^\\*["']?\[REDACTED\]\\*["']?(?:[,}\]]|$)`)

	manifestKeyLineRe = regexp.MustCompile(`^\s*-?\s*(?:key|env_var|secret_id)\s*:\s*["']?([A-Za-z0-9_.-]+)["']?\s*$`)

	secretReOnce       sync.Once
	secretKeyNameRe    *regexp.Regexp
	kvQuotedSecretRe   *regexp.Regexp
	kvUnquotedColonRe  *regexp.Regexp
	kvUnquotedEqRe     *regexp.Regexp
	escapedSecretKeyRe *regexp.Regexp
	secretAssignTailRe *regexp.Regexp
)

func initSecretRegexes() {
	secretReOnce.Do(func() {
		patterns := []string{baseSecretKeyPattern}
		for _, name := range loadManifestSecretKeys() {
			patterns = append(patterns, regexp.QuoteMeta(name))
		}
		keyIdent := `[A-Za-z0-9_.-]*(?:` + strings.Join(patterns, "|") + `)[A-Za-z0-9_.-]*`
		secretKeyNameRe = regexp.MustCompile(`(?i)^` + keyIdent + `$`)

		// Bare keys need a token boundary so URL path segments such as
		// "/api/v1/platform/secrets": are never treated as keys.
		bareKey := `(?:^|[\s(\[{,;|&?"'])` + keyIdent
		quotedKey := `\\*["']` + keyIdent + `\\*["']`
		keyPart := `(?:` + quotedKey + `|` + bareKey + `)`

		quotedVal := `(\\"(?:\\\\.|[^"\\\r\n]|\\[^"])*\\"|\\'(?:\\\\.|[^'\\\r\n]|\\[^'])*\\'|"(?:\\.|[^"\\\r\n])*"|'(?:\\.|[^'\\\r\n])*'|"(?:\\.|[^"\\\r\n])*$|'(?:\\.|[^'\\\r\n])*$)`
		kvQuotedSecretRe = regexp.MustCompile(`(?im)(` + keyPart + `[ \t]*[:=][ \t]*)` + quotedVal)
		unquotedVal := `(\[REDACTED\]|[^\s,;}\])&'"\\]+)`
		kvUnquotedColonRe = regexp.MustCompile(`(?i)(` + keyPart + `[ \t]*:[ \t]*)` + unquotedVal)
		kvUnquotedEqRe = regexp.MustCompile(`(?i)(` + keyPart + `(?:=|[ \t]+=[ \t]+))` + unquotedVal)

		escapedSecretKeyRe = regexp.MustCompile(`(?i)\\+["']` + keyIdent + `\\+["'][ \t]*[:=][ \t]*`)
		secretAssignTailRe = regexp.MustCompile(`(?i)` + keyPart + `[ \t]*[:=][ \t]*\\*["']?$`)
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

// Redact scrubs tokens, secrets, passwords, PEM material, URL userinfo and
// Authorization headers. JSON input is redacted on the decoded tree and stays
// valid JSON. In other text, embedded JSON and escaped JSON string literals are
// redacted exactly; an Authorization header or an escaped secret key whose value
// cannot be decoded is redacted to the end of its line.
func Redact(s string) string {
	return redactString(s, 0)
}

func redactString(s string, depth int) string {
	if s == "" {
		return ""
	}
	if depth > maxJSONDepth {
		return redactedSecret
	}
	if out, ok := redactWholeJSON(s, depth); ok {
		return out
	}
	return redactText(s, depth)
}

func redactText(s string, depth int) string {
	initSecretRegexes()
	s = pemBlockRe.ReplaceAllString(s, redactedPEM)
	s = pemOpenRe.ReplaceAllString(s, redactedPEM)
	s = urlCredsRe.ReplaceAllString(s, "${1}"+redactedCreds+"@")
	s = bearerRe.ReplaceAllString(s, "${1}${2}"+redactedSecret)
	s = jwtRe.ReplaceAllString(s, redactedSecret)
	s = tokenRe.ReplaceAllString(s, redactedSecret)
	s = rewriteJSONLiterals(s, depth)
	s = redactRestOfLine(s, authHeaderRe, authValueDoneRe)
	s = redactRestOfLine(s, escapedSecretKeyRe, escapedValueDoneRe)
	return redactJSONSpans(s, depth)
}

func decodeJSONPrefix(s string) (any, int, bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, 0, false
	}
	return v, int(dec.InputOffset()), true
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

func redactWholeJSON(s string, depth int) (string, bool) {
	t := strings.TrimSpace(s)
	if t == "" || (t[0] != '{' && t[0] != '[' && t[0] != '"') {
		return "", false
	}
	v, n, ok := decodeJSONPrefix(t)
	if !ok || n != len(t) {
		return "", false
	}
	return marshalJSONNoEscape(redactJSONValue(v, depth))
}

func redactJSONValue(v any, depth int) any {
	if depth > maxJSONDepth {
		return redactedSecret
	}
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, elem := range val {
			if isSecretKey(k) && !isNullOrBool(elem) {
				out[k] = redactedSecret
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
		return redactString(val, depth+1)
	default:
		return val
	}
}

func isNullOrBool(v any) bool {
	switch v.(type) {
	case nil, bool:
		return true
	default:
		return false
	}
}

// rewriteJSONLiterals re-quotes every "..." literal whose decoded value is one
// complete JSON object or array, after redacting that value. Other literals are
// left untouched for the later passes, so a mis-paired quote can never hide
// bytes from them: a rewritten literal holds only exactly-redacted JSON.
func rewriteJSONLiterals(s string, depth int) string {
	var b strings.Builder
	last := 0
	for i := 0; i+1 < len(s); i++ {
		if s[i] != '"' || (s[i+1] != '{' && s[i+1] != '[') {
			continue
		}
		end := quotedLiteralEnd(s, i)
		if end < 0 {
			continue
		}
		inner, ok := unquoteLiteral(s[i:end])
		if !ok {
			continue
		}
		red, ok := redactWholeJSON(inner, depth+1)
		if !ok {
			continue
		}
		quoted, ok := marshalJSONNoEscape(red)
		if !ok {
			continue
		}
		b.WriteString(s[last:i])
		b.WriteString(quoted)
		last = end
		i = end - 1
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// quotedLiteralEnd returns the index just past the closing quote of the
// single-line "..." literal that starts at s[start], or -1.
func quotedLiteralEnd(s string, start int) int {
	for i := start + 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		case '\n', '\r':
			return -1
		}
	}
	return -1
}

func unquoteLiteral(lit string) (string, bool) {
	var out string
	if err := json.Unmarshal([]byte(lit), &out); err == nil {
		return out, true
	}
	if out, err := strconv.Unquote(lit); err == nil {
		return out, true
	}
	return "", false
}

// redactRestOfLine replaces the text after each marker match, up to the end of
// its line, with [REDACTED] unless done already matches that text.
func redactRestOfLine(s string, marker, done *regexp.Regexp) string {
	var b strings.Builder
	last := 0
	for _, m := range marker.FindAllStringIndex(s, -1) {
		if m[0] < last {
			continue
		}
		eol := len(s)
		if n := strings.IndexAny(s[m[1]:], "\r\n"); n >= 0 {
			eol = m[1] + n
		}
		val := s[m[1]:eol]
		if strings.TrimSpace(val) == "" || done.MatchString(val) {
			continue
		}
		b.WriteString(s[last:m[1]])
		b.WriteString(redactedSecret)
		last = eol
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// redactJSONSpans redacts each embedded JSON object or array on its decoded
// tree, replaces one assigned to a secret key outright, and applies the
// key=value rules to the text between spans.
func redactJSONSpans(s string, depth int) string {
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '{' && s[i] != '[' {
			continue
		}
		v, n, ok := decodeJSONPrefix(s[i:])
		if !ok {
			continue
		}
		gap := s[last:i]
		b.WriteString(redactKV(gap))
		if secretAssignTailRe.MatchString(gap) {
			b.WriteString(redactedSecret)
		} else {
			b.WriteString(redactJSONSpan(s[i:i+n], v, depth))
		}
		last = i + n
		i = last - 1
	}
	b.WriteString(redactKV(s[last:]))
	return b.String()
}

func redactJSONSpan(raw string, v any, depth int) string {
	out, ok := marshalJSONNoEscape(redactJSONValue(v, depth))
	if !ok {
		return redactedSecret
	}
	if orig, ok := marshalJSONNoEscape(v); ok && orig == out {
		return raw
	}
	return out
}

func redactKV(s string) string {
	if s == "" {
		return ""
	}
	s = replaceKVQuoted(s, kvQuotedSecretRe)
	s = replaceKVUnquoted(s, kvUnquotedColonRe)
	return replaceKVUnquoted(s, kvUnquotedEqRe)
}

func replaceKVQuoted(s string, re *regexp.Regexp) string {
	return re.ReplaceAllStringFunc(s, func(match string) string {
		subs := re.FindStringSubmatchIndex(match)
		if len(subs) < 6 {
			return match
		}
		prefix := match[subs[2]:subs[3]]
		val := match[subs[4]:subs[5]]
		for _, q := range []string{`\"`, `\'`, `"`, `'`} {
			if !strings.HasPrefix(val, q) {
				continue
			}
			if val == q+q {
				return match
			}
			return prefix + q + redactedSecret + q
		}
		return prefix + redactedSecret
	})
}

func replaceKVUnquoted(s string, re *regexp.Regexp) string {
	return re.ReplaceAllStringFunc(s, func(match string) string {
		subs := re.FindStringSubmatchIndex(match)
		if len(subs) < 6 {
			return match
		}
		prefix := match[subs[2]:subs[3]]
		switch strings.TrimSpace(match[subs[4]:subs[5]]) {
		case "null", "true", "false", redactedSecret, redactedPEM, redactedEmail:
			return match
		}
		return prefix + redactedSecret
	})
}
