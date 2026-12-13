// Package googlejit implements Google/Gmail OIDC login and verified-email JIT
// account creation strictly over github.com/ttec-digital-humanify/ssokit
// (CAP-AUTH-GMAIL-JIT, docs/spec/AUTH-TENANCY.md §9.3, DOMAIN-FLOWS.md F32).
package googlejit

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	sso "github.com/ttec-digital-humanify/ssokit"
)

const (
	maxEmailLen       = 320
	maxDisplayNameLen = 120
	maxPictureURLLen  = 2048
	maxLocaleLen      = 35
)

var (
	// ErrUnverifiedEmail is returned when email_verified is missing or false.
	ErrUnverifiedEmail = errors.New("googlejit: email is not verified")
	// ErrInvalidClaims is returned when required verified claims are missing or inconsistent.
	ErrInvalidClaims = errors.New("googlejit: invalid verified claims")
	// ErrDisallowedDomain is returned when the verified email domain is not in allowed_email_domains.
	ErrDisallowedDomain = errors.New("googlejit: email domain not allowed")
)

var safeLocaleRe = regexp.MustCompile(`^[A-Za-z]{2,8}(?:[-_][A-Za-z0-9]{1,8})*$`)

// VerifiedClaims holds the canonical Google OIDC claims extracted from an ID
// token AFTER cryptographic verification (signature, iss, aud, exp, nonce) has
// already succeeded via ssokit.
type VerifiedClaims struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Picture       string
	Locale        string
}

type rawVerifiedPayload struct {
	Iss           string `json:"iss"`
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified *bool  `json:"email_verified"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
	Locale        string `json:"locale"`
}

// ExtractVerifiedClaims extracts Google profile claims and enforces explicit
// `email_verified == true` from a JWT ID token that has ALREADY been verified
// by ssokit's Validator.Validate. It never performs cryptographic verification
// itself and must only be invoked with an ssokit-validated token and identity.
func ExtractVerifiedClaims(verifiedIDToken string, ident sso.Identity) (VerifiedClaims, error) {
	if !ident.EmailTrusted {
		return VerifiedClaims{}, ErrUnverifiedEmail
	}
	parts := strings.Split(strings.TrimSpace(verifiedIDToken), ".")
	if len(parts) != 3 || parts[1] == "" {
		return VerifiedClaims{}, ErrInvalidClaims
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return VerifiedClaims{}, ErrInvalidClaims
	}
	var raw rawVerifiedPayload
	if err := json.Unmarshal(payloadBytes, &raw); err != nil {
		return VerifiedClaims{}, ErrInvalidClaims
	}

	// Google JIT strictly requires an explicit boolean `"email_verified": true`
	// claim; missing or false values are always rejected.
	if raw.EmailVerified == nil || !*raw.EmailVerified {
		return VerifiedClaims{}, ErrUnverifiedEmail
	}

	issuer := strings.TrimSpace(raw.Iss)
	subject := strings.TrimSpace(ident.Subject)
	rawSub := strings.TrimSpace(raw.Sub)
	if issuer == "" || subject == "" || rawSub == "" || rawSub != subject {
		return VerifiedClaims{}, ErrInvalidClaims
	}

	// Require the raw JWT `email` claim itself to be explicitly present and
	// non-empty; never accept ssokit's fallback from `preferred_username`.
	rawEmail, ok := NormalizeEmail(raw.Email)
	if !ok {
		return VerifiedClaims{}, ErrInvalidClaims
	}
	identEmail, ok := NormalizeEmail(ident.Email)
	if !ok || identEmail != rawEmail {
		return VerifiedClaims{}, ErrInvalidClaims
	}

	return VerifiedClaims{
		Issuer:        issuer,
		Subject:       subject,
		Email:         rawEmail,
		EmailVerified: true,
		Name:          SanitizeDisplayName(raw.Name),
		Picture:       SanitizePictureURL(raw.Picture),
		Locale:        SanitizeLocale(raw.Locale),
	}, nil
}

// NormalizeEmail canonicalizes a verified email address as lower(trim(email))
// and verifies basic local@domain syntax with no control characters or spaces.
func NormalizeEmail(raw string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" || len(norm) > maxEmailLen {
		return "", false
	}
	for _, r := range norm {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", false
		}
	}
	at := strings.IndexByte(norm, '@')
	if at <= 0 || at != strings.LastIndexByte(norm, '@') {
		return "", false
	}
	domain := norm[at+1:]
	if len(domain) < 3 || !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", false
	}
	return norm, true
}

// CheckAllowedEmailDomain checks whether email's domain is permitted by
// allowedDomains. An empty allowedDomains slice allows all verified domains.
func CheckAllowedEmailDomain(email string, allowedDomains []string) bool {
	if len(allowedDomains) == 0 {
		return true
	}
	norm, ok := NormalizeEmail(email)
	if !ok {
		return false
	}
	at := strings.LastIndexByte(norm, '@')
	domain := norm[at+1:]
	for _, candidate := range allowedDomains {
		allowed := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(candidate), "@"))
		if allowed != "" && domain == allowed {
			return true
		}
	}
	return false
}

// SanitizePictureURL accepts only valid https:// avatar URLs without embedded
// credentials and drops everything else (javascript:, data:, http:, etc.).
func SanitizePictureURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxPictureURLLen {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

// SanitizeLocale accepts a bounded BCP-47-like locale tag (e.g. en-US, fr)
// and drops malformed or overly long tags.
func SanitizeLocale(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxLocaleLen {
		return ""
	}
	if !safeLocaleRe.MatchString(trimmed) {
		return ""
	}
	return strings.ReplaceAll(trimmed, "_", "-")
}

// SanitizeDisplayName strips control characters and bounds display_name length.
func SanitizeDisplayName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.TrimSpace(b.String())
	runes := []rune(clean)
	if len(runes) > maxDisplayNameLen {
		clean = strings.TrimSpace(string(runes[:maxDisplayNameLen]))
	}
	return clean
}
