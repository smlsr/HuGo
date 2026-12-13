package main

import (
	"net/http"
	"regexp"
	"strings"
)

const (
	redactedToken = "<redacted-token>"
	redactedPEM   = "<redacted-pem>"
	redactedCreds = "<redacted-credentials>"
	redactedEmail = "<redacted-email>"
)

var (
	pemBlockRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]+-----.*?-----END [A-Z0-9 ]+-----`)
	pemOpenRe  = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----.*`)
	bearerRe   = regexp.MustCompile(`(?i)\b(Bearer|Basic)([ \t]+)([^\s'"\\,;}\])<]+)`)
	jwtRe      = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*\b`)
	tokenRe    = regexp.MustCompile(`\b(?:ya29\.[A-Za-z0-9._-]+|gh[pousr]_[A-Za-z0-9_]{10,}|github_pat_[A-Za-z0-9_]{10,}|AKIA[0-9A-Z]{16}|AIza[A-Za-z0-9_-]{20,}|sk-[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{10,})\b`)
	urlCredsRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^\s/?#'"<>()\[\]{}@]+)@`)
	kvSecretRe = regexp.MustCompile(`(?i)("?(?:password|passwd|pwd|token|secret|api[_-]?key|auth[_-]?string|private[_-]?key|signing[_-]?key|admin[_-]?key|credentials?|dsn|database[_-]?url|redis[_-]?url|jwk|proxy-authorization|authorization|set-cookie|cookie|x-api-key|x-bf-vk)"?[ \t]*[:=][ \t]*)(?:"([^"\\]|\\.)*"|'([^'\\]|\\.)*'|[^\s,;}\])&'"]+)`)
	emailRe    = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
)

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
	out = kvSecretRe.ReplaceAllString(out, "${1}"+redactedToken)
	return out
}

// RedactEmails replaces every e-mail address in s with <redacted-email>.
func RedactEmails(s string) string {
	if s == "" {
		return ""
	}
	return emailRe.ReplaceAllString(s, redactedEmail)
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
// represents an auth refusal, also scrubs e-mail addresses per AGENTS.md.
func RedactDiagnostic(status int, text string) string {
	clean := Redact(text)
	if isAuthRefusal(status, clean) {
		clean = RedactEmails(clean)
	}
	return clean
}
