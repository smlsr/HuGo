package main

import (
	"bufio"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
)

const (
	redactedToken = "<redacted-token>"
	redactedPEM   = "<redacted-pem>"
	redactedCreds = "<redacted-credentials>"
	redactedEmail = "<redacted-email>"
)

const baseSecretKeyPattern = `password|passwd|pwd|tokens?|secrets?|api[_-]?key|auth[_-]?string|private[_-]?key|` +
	`signing[_-]?key|admin[_-]?key|credentials?|dsn|database[_-]?url|redis[_-]?url|` +
	`jwk|proxy-authorization|authorization|set-cookie|cookie|x-api-key|x-bf-vk|` +
	`kms[_-]?key(?:[_-][a-z0-9_-]+)?|apns[_-]?key|webpush[_-]?vapid[_-]?private|hugo[_-]?companion[_-]?link|` +
	`[a-z0-9][a-z0-9_-]*_(?:tokens|data|private|link)`

var (
	pemBlockRe = regexp.MustCompile(`(?s)-----BEGIN [^-]+-----.*?-----END [^-]+-----`)
	pemOpenRe  = regexp.MustCompile(`(?s)-----BEGIN [^-]+-----.*$`)
	bearerRe   = regexp.MustCompile(`(?i)\b(Bearer|Basic)([ \t]+)([^\s'"\\,;}\])<]+)`)
	jwtRe      = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*\b`)
	tokenRe    = regexp.MustCompile(`\b(?:hugo_sk_[A-Za-z0-9_-]+|ya29\.[A-Za-z0-9._-]+|gh[pousr]_[A-Za-z0-9_]{10,}|github_pat_[A-Za-z0-9_]{10,}|AKIA[0-9A-Z]{16}|AIza[A-Za-z0-9_-]{20,}|sk-[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{10,})\b`)
	urlCredsRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^\s/?#'"<>()\[\]{}@]+)@`)
	emailRe    = regexp.MustCompile(`(?i)(%[0-9a-f]{2})?(?:[A-Za-z0-9._+\-]|%2b)+(?:@|%40)[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

	manifestKeyLineRe = regexp.MustCompile(`^\s*-?\s*(?:key|env_var|secret_id)\s*:\s*["']?([A-Za-z0-9_.-]+)["']?\s*$`)

	kvSecretOnce sync.Once
	kvSecretRe   *regexp.Regexp
)

func compiledKVSecretRe() *regexp.Regexp {
	kvSecretOnce.Do(func() {
		patterns := []string{baseSecretKeyPattern}
		for _, name := range loadManifestSecretKeys() {
			patterns = append(patterns, regexp.QuoteMeta(name))
		}
		keyCore := strings.Join(patterns, "|")
		keyIdent := `[A-Za-z0-9_.-]*(?:` + keyCore + `)[A-Za-z0-9_.-]*`
		// Require matched quotes or a clean token boundary before bare keys so URL
		// path segments like "/api/v1/platform/secrets": are never mis-redacted.
		keyPart := `(?:"` + keyIdent + `"|'` + keyIdent + `'|\\"` + keyIdent + `\\"|\\'` + keyIdent + `\\'|` + `(?:^|[\s(\[{,;|&?])` + keyIdent + `)`
		valPart := `(?:\\"(?:[^"\\]|\\[^"])*\\"|\\'(?:[^'\\]|\\[^'])*\\'|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^\s,;}\])&'"\\]+)`
		expr := `(?i)(` + keyPart + `[ \t]*[:=][ \t]*)` + valPart
		kvSecretRe = regexp.MustCompile(expr)
	})
	return kvSecretRe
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

// Redact scrubs tokens, secrets, passwords, PEM material, URL userinfo, and
// sensitive header/key-value assignments in O(N) RE2 time.
func Redact(s string) string {
	if s == "" {
		return ""
	}
	out := pemBlockRe.ReplaceAllString(s, redactedPEM)
	out = pemOpenRe.ReplaceAllString(out, redactedPEM)
	out = urlCredsRe.ReplaceAllString(out, "${1}"+redactedCreds+"@")
	out = bearerRe.ReplaceAllString(out, "${1}${2}"+redactedToken)
	out = jwtRe.ReplaceAllString(out, redactedToken)
	out = tokenRe.ReplaceAllString(out, redactedToken)
	re := compiledKVSecretRe()
	out = re.ReplaceAllStringFunc(out, func(match string) string {
		subs := re.FindStringSubmatchIndex(match)
		if len(subs) < 4 {
			return match
		}
		prefix := match[subs[2]:subs[3]]
		val := strings.TrimSpace(match[subs[3]:])
		if val == "null" || val == "true" || val == "false" {
			return match
		}
		return prefix + redactedToken
	})
	return out
}

// RedactEmails replaces every literal (@) and percent-encoded (%40) e-mail
// address in s with <redacted-email>, preserving any leading %XX URL delimiter.
func RedactEmails(s string) string {
	if s == "" {
		return ""
	}
	return emailRe.ReplaceAllString(s, "${1}"+redactedEmail)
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
// represents an auth refusal, also scrubs literal and URL-encoded e-mail
// addresses per AGENTS.md.
func RedactDiagnostic(status int, text string) string {
	clean := Redact(text)
	if isAuthRefusal(status, clean) {
		clean = RedactEmails(clean)
	}
	return clean
}
