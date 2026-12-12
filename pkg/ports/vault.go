package ports

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrOriginNotAllowed indicates that the active action origin does not match
	// any configured site_patterns entry on the requested credential.
	ErrOriginNotAllowed = fmt.Errorf("%w: origin not allowed by credential site_patterns", ErrInvalidInput)

	// ErrCredentialRevoked indicates that a requested credential has been revoked.
	ErrCredentialRevoked = fmt.Errorf("%w: credential revoked", ErrConflict)

	// ErrCredentialGrantDenied indicates that the requesting bot does not hold an
	// active credential_grants row for the requested credential.
	ErrCredentialGrantDenied = fmt.Errorf("%w: bot not granted access to credential", ErrNotFound)
)

// CredentialScope defines the visibility/ownership tier of a vault credential.
type CredentialScope string

const (
	CredentialScopeAccount CredentialScope = "account"
	CredentialScopeUser    CredentialScope = "user"
	CredentialScopeBot     CredentialScope = "bot"
)

// Valid reports whether s is a supported CredentialScope.
func (s CredentialScope) Valid() bool {
	switch s {
	case CredentialScopeAccount, CredentialScopeUser, CredentialScopeBot:
		return true
	default:
		return false
	}
}

// CredentialKind classifies the secret payload shape stored in a credential.
type CredentialKind string

const (
	CredentialKindLogin        CredentialKind = "login"
	CredentialKindPassword     CredentialKind = "password"
	CredentialKindAPIToken     CredentialKind = "api_token"
	CredentialKindTOTPSeed     CredentialKind = "totp_seed"
	CredentialKindHeaderBundle CredentialKind = "header_bundle"
)

// Valid reports whether k is a supported CredentialKind.
func (k CredentialKind) Valid() bool {
	switch k {
	case CredentialKindLogin,
		CredentialKindPassword,
		CredentialKindAPIToken,
		CredentialKindTOTPSeed,
		CredentialKindHeaderBundle:
		return true
	default:
		return false
	}
}

// CredentialMeta exposes non-secret metadata for a stored credential. It NEVER
// carries plaintext or encrypted secret material (D-044).
type CredentialMeta struct {
	ID            string          `json:"id"`
	AccountID     string          `json:"account_id"`
	Scope         CredentialScope `json:"scope"`
	OwnerUserID   *string         `json:"owner_user_id,omitempty"`
	Name          string          `json:"name"`
	Kind          CredentialKind  `json:"kind"`
	SitePatterns  []string        `json:"site_patterns"`
	UsernameHint  *string         `json:"username_hint,omitempty"`
	KeyVersion    string          `json:"key_version"`
	AllowedTools  []string        `json:"allowed_tools"`
	AllowedBotIDs []string        `json:"allowed_bot_ids,omitempty"`
	CreatedBy     string          `json:"created_by"`
	RotatedAt     *time.Time      `json:"rotated_at,omitempty"`
	LastUsedAt    *time.Time      `json:"last_used_at,omitempty"`
	RevokedAt     *time.Time      `json:"revoked_at,omitempty"`
	Version       int64           `json:"version"`
	CreatedAt     time.Time       `json:"created_at"`
}

// CredentialCreateRequest supplies metadata and envelope-encrypted ciphertext
// (or plaintext only inside local in-memory fakes) to create a credential.
// Sensitive fields are tagged json:"-" and redacted by LogValue.
type CredentialCreateRequest struct {
	ID           string            `json:"id,omitempty"`
	Scope        CredentialScope   `json:"scope"`
	OwnerUserID  *string           `json:"owner_user_id,omitempty"`
	Name         string            `json:"name"`
	Kind         CredentialKind    `json:"kind"`
	SitePatterns []string          `json:"site_patterns"`
	UsernameHint *string           `json:"username_hint,omitempty"`
	Ciphertext   []byte            `json:"-"`
	DEKWrapped   []byte            `json:"-"`
	KeyVersion   string            `json:"key_version"`
	AllowedTools []string          `json:"allowed_tools"`
	CreatedBy    string            `json:"created_by"`
	Payload      map[string]string `json:"-"`
	CreatedAt    time.Time         `json:"created_at,omitempty"`
}

// LogValue redacts encrypted and plaintext secret material from structured logs.
func (r CredentialCreateRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", r.ID),
		slog.String("scope", string(r.Scope)),
		slog.String("name", r.Name),
		slog.String("kind", string(r.Kind)),
		slog.String("key_version", r.KeyVersion),
		slog.String("ciphertext", "[REDACTED]"),
		slog.String("dek_wrapped", "[REDACTED]"),
		slog.String("payload", "[REDACTED]"),
	)
}

// CredentialRotateRequest updates a credential's encrypted material and/or
// metadata using optimistic version concurrency. Sensitive fields are tagged
// json:"-" and redacted by LogValue.
type CredentialRotateRequest struct {
	ID              string            `json:"id"`
	ExpectedVersion int64             `json:"expected_version"`
	SitePatterns    []string          `json:"site_patterns,omitempty"`
	UsernameHint    *string           `json:"username_hint,omitempty"`
	Ciphertext      []byte            `json:"-"`
	DEKWrapped      []byte            `json:"-"`
	KeyVersion      string            `json:"key_version"`
	AllowedTools    []string          `json:"allowed_tools,omitempty"`
	Payload         map[string]string `json:"-"`
	RotatedAt       time.Time         `json:"rotated_at,omitempty"`
}

// LogValue redacts encrypted and plaintext secret material from structured logs.
func (r CredentialRotateRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", r.ID),
		slog.Int64("expected_version", r.ExpectedVersion),
		slog.String("key_version", r.KeyVersion),
		slog.String("ciphertext", "[REDACTED]"),
		slog.String("dek_wrapped", "[REDACTED]"),
		slog.String("payload", "[REDACTED]"),
	)
}

// CredentialRecord holds a credential's metadata together with its encrypted
// envelope blobs for vault persistence. Encrypted bytes are tagged json:"-"
// and redacted by LogValue.
type CredentialRecord struct {
	Meta       CredentialMeta `json:"meta"`
	Ciphertext []byte         `json:"-"`
	DEKWrapped []byte         `json:"-"`
}

// LogValue redacts encrypted credential bytes from structured logs.
func (r CredentialRecord) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", r.Meta.ID),
		slog.String("account_id", r.Meta.AccountID),
		slog.String("name", r.Meta.Name),
		slog.String("kind", string(r.Meta.Kind)),
		slog.String("key_version", r.Meta.KeyVersion),
		slog.String("ciphertext", "[REDACTED]"),
		slog.String("dek_wrapped", "[REDACTED]"),
	)
}

// CredentialGrant authorizes one bot to resolve one credential inside the same
// account (`credential_grants` table in 0009_capabilities.sql).
type CredentialGrant struct {
	ID           string    `json:"id"`
	AccountID    string    `json:"account_id"`
	CredentialID string    `json:"credential_id"`
	BotID        string    `json:"bot_id"`
	GrantedBy    string    `json:"granted_by"`
	CreatedAt    time.Time `json:"created_at"`
}

// ResolveCredentialRequest specifies the daemon-side dispatch context checked
// before decrypting a credential for an authenticated tool action (D-044).
type ResolveCredentialRequest struct {
	CredentialID   string `json:"credential_id,omitempty"`
	CredentialName string `json:"credential_name,omitempty"`
	BotID          string `json:"bot_id"`
	Tool           string `json:"tool,omitempty"`
	Origin         string `json:"origin,omitempty"`
}

// ResolvedCredential holds decrypted credential fields strictly for in-daemon
// dispatch (browser typing or sandbox env/header injection). Payload is tagged
// json:"-" and redacted by LogValue so it never leaks to JSON or logs.
type ResolvedCredential struct {
	Meta    CredentialMeta    `json:"meta"`
	Payload map[string]string `json:"-"`
}

// LogValue redacts resolved plaintext credential values from structured logs.
func (r ResolvedCredential) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", r.Meta.ID),
		slog.String("account_id", r.Meta.AccountID),
		slog.String("name", r.Meta.Name),
		slog.String("kind", string(r.Meta.Kind)),
		slog.String("payload", "[REDACTED]"),
	)
}

// MatchOriginPattern reports whether targetURL matches a credential site_pattern
// such as "https://crm.acme.localtest.me/*" or "https://*.acme.test/app/*".
// Scheme must match exactly (no https -> http downgrade), userinfo is rejected,
// host wildcards only match subdomains at a dot boundary, and ports must match
// when explicitly specified.
func MatchOriginPattern(targetURL, pattern string) bool {
	if strings.TrimSpace(targetURL) == "" || strings.TrimSpace(pattern) == "" {
		return false
	}
	u, err := url.Parse(targetURL)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil {
		return false
	}
	schemeSep := strings.Index(pattern, "://")
	if schemeSep <= 0 {
		return false
	}
	patScheme := strings.ToLower(pattern[:schemeSep])
	if strings.ToLower(u.Scheme) != patScheme {
		return false
	}
	rest := pattern[schemeSep+3:]
	if strings.Contains(rest, "@") {
		return false
	}
	patHostPort, patPath, hasPath := strings.Cut(rest, "/")
	if patHostPort == "" {
		return false
	}
	patHost, patPort := splitHostPortLower(patHostPort)
	tgtHost, tgtPort := splitHostPortLower(u.Host)
	if patPort != "" && patPort != tgtPort {
		return false
	}
	if !matchHostPattern(tgtHost, patHost) {
		return false
	}
	if !hasPath || patPath == "*" {
		return true
	}
	wantPath := "/" + patPath
	tgtPath := u.Path
	if tgtPath == "" {
		tgtPath = "/"
	}
	if strings.HasSuffix(wantPath, "*") {
		prefix := strings.TrimSuffix(wantPath, "*")
		return strings.HasPrefix(tgtPath, prefix)
	}
	return tgtPath == wantPath
}

func splitHostPortLower(hostport string) (string, string) {
	lower := strings.ToLower(hostport)
	if idx := strings.LastIndex(lower, ":"); idx > 0 && !strings.Contains(lower[idx+1:], "]") {
		return lower[:idx], lower[idx+1:]
	}
	return lower, ""
}

func matchHostPattern(host, pattern string) bool {
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:] // ".example.com"
		if len(host) <= len(suffix) {
			return false
		}
		return strings.HasSuffix(host, suffix)
	}
	return host == pattern
}

// CredentialVault manages encrypted login/API credentials and daemon-only
// action resolution strictly scoped to the caller's account via
// RequireAccount(ctx) (D-044). External APIs call only the metadata methods;
// ResolveForAction is daemon-only and never returns secrets to models or logs.
type CredentialVault interface {
	ListMeta(ctx context.Context, opts ListOpts) (Page[CredentialMeta], error)
	GetMeta(ctx context.Context, id string) (CredentialMeta, error)
	Create(ctx context.Context, req CredentialCreateRequest) (CredentialMeta, error)
	Rotate(ctx context.Context, req CredentialRotateRequest) (CredentialMeta, error)
	Revoke(ctx context.Context, id string, revokedAt time.Time) error
	SetBotGrants(ctx context.Context, credentialID string, botIDs []string, grantedBy string) error
	ResolveForAction(ctx context.Context, req ResolveCredentialRequest) (ResolvedCredential, error)
}

// SecretScrubber dynamically strips raw, URL-encoded, and base64 forms of
// resolved secrets from stdout/stderr, tool output, transcripts, events, and
// logs (D-044).
type SecretScrubber interface {
	Register(secret string)
	ScrubBytes(in []byte) []byte
	ScrubString(in string) string
}
