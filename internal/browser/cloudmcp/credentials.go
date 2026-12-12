package cloudmcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultBrowserbaseAPIKeySecretRef is the default ports.Secrets reference
	// for platform/org Browserbase API keys.
	DefaultBrowserbaseAPIKeySecretRef = "env:BROWSERBASE_API_KEY"
	// DefaultBrowserbaseProjectIDSecretRef is the default ports.Secrets reference
	// for platform/org Browserbase project IDs.
	DefaultBrowserbaseProjectIDSecretRef = "env:BROWSERBASE_PROJECT_ID"
	// DefaultKernelAPIKeySecretRef is the default ports.Secrets reference for
	// platform/org Kernel API keys.
	DefaultKernelAPIKeySecretRef = "env:KERNEL_API_KEY"

	byokSecretPurposePrefix = "browser_backends.secret_enc:"
)

var (
	// ErrCredentialsUnavailable indicates provider credentials could not be
	// resolved from either tenant BYOK KMS storage or ports.Secrets.
	ErrCredentialsUnavailable = fmt.Errorf("%w: cloud browser credentials unavailable", ports.ErrBackendUnavailable)

	liveViewTokenPattern = regexp.MustCompile(`\blv_[A-Za-z0-9_.-]{6,}\b`)
	liveViewPathPattern  = regexp.MustCompile(`(?i)(/live-view/)([^\s"'&<>?#]+)`)
)

// EnvelopeOpener matches browserbackends.EnvelopeCipher for decrypting tenant
// KMS-encrypted BYOK secret blobs in memory without importing GORM packages.
type EnvelopeOpener interface {
	Open(ctx context.Context, accountID, purpose string, ciphertext []byte) ([]byte, error)
}

// BYOKPlaintextGetter matches browserbackends.BackendConfigRepo.GetSecretPlaintext
// for callers that wire the GORM repository directly.
type BYOKPlaintextGetter interface {
	GetSecretPlaintext(ctx context.Context, id string) ([]byte, error)
}

// SecretScrubber scrubs resolved API keys, encoded key variants, and signed
// Live View tokens out of error strings, logs, and transcripts.
type SecretScrubber struct {
	mu      sync.RWMutex
	secrets map[string]struct{}
}

// NewSecretScrubber allocates an empty SecretScrubber.
func NewSecretScrubber() *SecretScrubber {
	return &SecretScrubber{
		secrets: make(map[string]struct{}),
	}
}

// Add registers a secret value (plus common encodings) for live scrubbing.
func (s *SecretScrubber) Add(secret string) {
	if s == nil {
		return
	}
	trimmed := strings.TrimSpace(secret)
	if len(trimmed) < 4 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.secrets == nil {
		s.secrets = make(map[string]struct{})
	}
	s.secrets[secret] = struct{}{}
	s.secrets[trimmed] = struct{}{}
	if enc := url.QueryEscape(trimmed); enc != trimmed && len(enc) >= 4 {
		s.secrets[enc] = struct{}{}
	}
	if b64 := base64.StdEncoding.EncodeToString([]byte(trimmed)); len(b64) >= 4 {
		s.secrets[b64] = struct{}{}
	}
	if rawB64 := base64.RawStdEncoding.EncodeToString([]byte(trimmed)); len(rawB64) >= 4 {
		s.secrets[rawB64] = struct{}{}
	}
}

// Scrub removes registered secret values, Live View signed tokens, and general
// credential patterns from text.
func (s *SecretScrubber) Scrub(text string) string {
	if text == "" {
		return ""
	}
	out := text
	if s != nil {
		s.mu.RLock()
		for sec := range s.secrets {
			if sec != "" && strings.Contains(out, sec) {
				out = strings.ReplaceAll(out, sec, telemetry.RedactedPlaceholder)
			}
		}
		s.mu.RUnlock()
	}
	out = liveViewPathPattern.ReplaceAllString(out, "${1}"+telemetry.RedactedPlaceholder)
	out = liveViewTokenPattern.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = telemetry.ScrubString(out, true)
	return out
}

// Zero clears all registered secret references.
func (s *SecretScrubber) Zero() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.secrets)
}

// resolvedCredentials holds in-memory provider authentication material for one
// request/session. Fields are intentionally unexported and LogValue always
// redacts so structured loggers cannot accidentally leak credentials.
type resolvedCredentials struct {
	source         ports.BrowserCredentialSource
	apiKey         string
	projectID      string
	authHeaderName string
	authScheme     string
	extraHeaders   map[string]string
}

// LogValue ensures slog never prints credential material.
func (c resolvedCredentials) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("source", string(c.source)),
		slog.Bool("has_api_key", c.apiKey != ""),
		slog.Bool("has_project_id", c.projectID != ""),
	)
}

func (c *resolvedCredentials) registerSecrets(scrubber *SecretScrubber) {
	if c == nil || scrubber == nil {
		return
	}
	scrubber.Add(c.apiKey)
	for _, v := range c.extraHeaders {
		scrubber.Add(v)
	}
}

func (c *resolvedCredentials) zero() {
	if c == nil {
		return
	}
	c.apiKey = ""
	c.projectID = ""
	c.authHeaderName = ""
	c.authScheme = ""
	clear(c.extraHeaders)
}

func (c *resolvedCredentials) applyHeaders(h http.Header, kind ports.BrowserBackendKind) {
	if c == nil || h == nil {
		return
	}
	if c.apiKey != "" {
		switch kind {
		case ports.BrowserBackendBrowserbaseMCP:
			h.Set("X-BB-API-Key", c.apiKey)
			if c.projectID != "" {
				h.Set("X-BB-Project-Id", c.projectID)
			}
		case ports.BrowserBackendKernelMCP:
			h.Set("X-Kernel-API-Key", c.apiKey)
			h.Set("Authorization", "Bearer "+c.apiKey)
		case ports.BrowserBackendCustomMCP:
			headerName := strings.TrimSpace(c.authHeaderName)
			if headerName == "" {
				headerName = "Authorization"
			}
			scheme := strings.TrimSpace(c.authScheme)
			if strings.EqualFold(headerName, "Authorization") {
				if scheme == "" {
					scheme = "Bearer"
				}
				if strings.HasPrefix(strings.ToLower(c.apiKey), strings.ToLower(scheme)+" ") {
					h.Set(headerName, c.apiKey)
				} else {
					h.Set(headerName, scheme+" "+c.apiKey)
				}
			} else {
				h.Set(headerName, c.apiKey)
			}
		}
	}
	for k, v := range c.extraHeaders {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			h.Set(k, v)
		}
	}
}

type byokPayload struct {
	APIKey         string            `json:"api_key"`
	Token          string            `json:"token"`
	ProjectID      string            `json:"project_id"`
	AuthHeaderName string            `json:"auth_header_name"`
	AuthHeader     string            `json:"auth_header"`
	AuthScheme     string            `json:"auth_scheme"`
	Headers        map[string]string `json:"headers"`
}

func parseBYOKPlaintext(plaintext []byte) (resolvedCredentials, error) {
	trimmed := strings.TrimSpace(string(plaintext))
	if trimmed == "" {
		return resolvedCredentials{}, fmt.Errorf("%w: empty tenant BYOK secret", ErrCredentialsUnavailable)
	}
	creds := resolvedCredentials{
		source: ports.BrowserCredentialBYOK,
	}
	if strings.HasPrefix(trimmed, "{") {
		var p byokPayload
		if err := json.Unmarshal([]byte(trimmed), &p); err != nil {
			return resolvedCredentials{}, fmt.Errorf("%w: malformed tenant BYOK JSON payload", ErrCredentialsUnavailable)
		}
		creds.apiKey = strings.TrimSpace(p.APIKey)
		if creds.apiKey == "" {
			creds.apiKey = strings.TrimSpace(p.Token)
		}
		creds.projectID = strings.TrimSpace(p.ProjectID)
		creds.authHeaderName = strings.TrimSpace(p.AuthHeaderName)
		if creds.authHeaderName == "" {
			creds.authHeaderName = strings.TrimSpace(p.AuthHeader)
		}
		creds.authScheme = strings.TrimSpace(p.AuthScheme)
		if len(p.Headers) > 0 {
			creds.extraHeaders = make(map[string]string, len(p.Headers))
			for k, v := range p.Headers {
				if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
					creds.extraHeaders[strings.TrimSpace(k)] = strings.TrimSpace(v)
				}
			}
		}
		if creds.apiKey == "" && len(creds.extraHeaders) == 0 {
			return resolvedCredentials{}, fmt.Errorf("%w: tenant BYOK secret contains no key or auth headers", ErrCredentialsUnavailable)
		}
		return creds, nil
	}
	creds.apiKey = trimmed
	return creds, nil
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func (b *Backend) resolveCredentials(ctx context.Context, accountID string, scrubber *SecretScrubber) (resolvedCredentials, error) {
	if b.cfg.DelegateAuthToGateway && b.cfg.RunsOn == ports.BrowserRunsOnGateway {
		return resolvedCredentials{
			source:    ports.BrowserCredentialNone,
			projectID: strings.TrimSpace(b.cfg.ProjectID),
		}, nil
	}

	source := b.cfg.CredentialSource
	if source == "" {
		switch {
		case b.cfg.BackendConfigID != "" && (b.cfg.BackendConfigRepo != nil || b.cfg.BYOKPlaintext != nil):
			source = ports.BrowserCredentialBYOK
		case b.cfg.Secrets != nil:
			source = ports.BrowserCredentialPlatformSecret
		default:
			source = ports.BrowserCredentialNone
		}
	}

	switch source {
	case ports.BrowserCredentialNone:
		creds := resolvedCredentials{
			source:         ports.BrowserCredentialNone,
			projectID:      strings.TrimSpace(b.cfg.ProjectID),
			authHeaderName: strings.TrimSpace(b.cfg.AuthHeaderName),
			authScheme:     strings.TrimSpace(b.cfg.AuthScheme),
		}
		return creds, nil

	case ports.BrowserCredentialBYOK:
		return b.resolveBYOKCredentials(ctx, accountID, scrubber)

	case ports.BrowserCredentialPlatformSecret:
		return b.resolvePlatformSecrets(ctx, scrubber)

	default:
		return resolvedCredentials{}, fmt.Errorf("%w: unsupported credential source %q", ports.ErrInvalidInput, source)
	}
}

func (b *Backend) resolveBYOKCredentials(ctx context.Context, accountID string, scrubber *SecretScrubber) (resolvedCredentials, error) {
	backendID := strings.TrimSpace(b.cfg.BackendConfigID)
	if backendID == "" {
		return resolvedCredentials{}, fmt.Errorf("%w: backend_config_id is required for BYOK credentials", ErrCredentialsUnavailable)
	}

	lookupCtx := ctx
	acct := strings.TrimSpace(accountID)
	if acct == "" {
		acct = strings.TrimSpace(b.cfg.AccountID)
	}
	if _, ok := ports.AccountFromContext(lookupCtx); !ok && acct != "" {
		lookupCtx = ports.WithAccount(lookupCtx, acct)
	}
	if acct == "" {
		if ctxAcct, ok := ports.AccountFromContext(lookupCtx); ok {
			acct = strings.TrimSpace(ctxAcct)
		}
	}

	var plaintext []byte
	var err error
	if b.cfg.BYOKPlaintext != nil {
		plaintext, err = b.cfg.BYOKPlaintext.GetSecretPlaintext(lookupCtx, backendID)
		if err != nil {
			return resolvedCredentials{}, fmt.Errorf("%w: failed to load tenant BYOK secret", ErrCredentialsUnavailable)
		}
	} else {
		if b.cfg.BackendConfigRepo == nil {
			return resolvedCredentials{}, fmt.Errorf("%w: backend config repository is not configured", ErrCredentialsUnavailable)
		}
		if b.cfg.BYOKCipher == nil {
			return resolvedCredentials{}, fmt.Errorf("%w: KMS envelope cipher is not configured", ErrCredentialsUnavailable)
		}
		if acct == "" {
			return resolvedCredentials{}, fmt.Errorf("%w: account_id is required for KMS BYOK decryption", ErrCredentialsUnavailable)
		}
		ciphertext, getErr := b.cfg.BackendConfigRepo.GetEncryptedSecret(lookupCtx, backendID)
		if getErr != nil {
			return resolvedCredentials{}, fmt.Errorf("%w: encrypted tenant BYOK secret not found", ErrCredentialsUnavailable)
		}
		if len(ciphertext) == 0 {
			return resolvedCredentials{}, fmt.Errorf("%w: tenant BYOK secret is empty", ErrCredentialsUnavailable)
		}
		plaintext, err = b.cfg.BYOKCipher.Open(lookupCtx, acct, byokSecretPurposePrefix+backendID, ciphertext)
		if err != nil {
			return resolvedCredentials{}, fmt.Errorf("%w: KMS decryption of tenant BYOK secret failed", ErrCredentialsUnavailable)
		}
	}
	defer zeroBytes(plaintext)

	creds, err := parseBYOKPlaintext(plaintext)
	if err != nil {
		return resolvedCredentials{}, err
	}
	if creds.projectID == "" {
		creds.projectID = strings.TrimSpace(b.cfg.ProjectID)
	}
	if creds.authHeaderName == "" {
		creds.authHeaderName = strings.TrimSpace(b.cfg.AuthHeaderName)
	}
	if creds.authScheme == "" {
		creds.authScheme = strings.TrimSpace(b.cfg.AuthScheme)
	}
	creds.registerSecrets(scrubber)
	return creds, nil
}

func (b *Backend) resolvePlatformSecrets(ctx context.Context, scrubber *SecretScrubber) (resolvedCredentials, error) {
	if b.cfg.Secrets == nil {
		return resolvedCredentials{}, fmt.Errorf("%w: ports.Secrets provider is not configured", ErrCredentialsUnavailable)
	}
	creds := resolvedCredentials{
		source:         ports.BrowserCredentialPlatformSecret,
		projectID:      strings.TrimSpace(b.cfg.ProjectID),
		authHeaderName: strings.TrimSpace(b.cfg.AuthHeaderName),
		authScheme:     strings.TrimSpace(b.cfg.AuthScheme),
	}

	keyRef := strings.TrimSpace(b.cfg.SecretRef)
	if keyRef == "" {
		switch b.cfg.Kind {
		case ports.BrowserBackendBrowserbaseMCP:
			keyRef = DefaultBrowserbaseAPIKeySecretRef
		case ports.BrowserBackendKernelMCP:
			keyRef = DefaultKernelAPIKeySecretRef
		case ports.BrowserBackendCustomMCP:
			// Custom MCP endpoints may operate without an API key unless SecretRef is set.
			return creds, nil
		}
	}
	if _, err := ports.ParseSecretRef(keyRef); err != nil {
		return resolvedCredentials{}, fmt.Errorf("%w: invalid secret_ref", ports.ErrInvalidSecretRef)
	}

	rawKey, err := b.cfg.Secrets.Get(ctx, keyRef)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return resolvedCredentials{}, fmt.Errorf("%w: secret %q not found", ErrCredentialsUnavailable, keyRef)
		}
		return resolvedCredentials{}, fmt.Errorf("%w: failed to resolve secret %q", ErrCredentialsUnavailable, keyRef)
	}
	key := strings.TrimSpace(rawKey)
	if key == "" {
		return resolvedCredentials{}, fmt.Errorf("%w: resolved secret %q is empty", ErrCredentialsUnavailable, keyRef)
	}
	creds.apiKey = key

	// Resolve optional BROWSERBASE_PROJECT_ID for Browserbase when not explicitly configured.
	if b.cfg.Kind == ports.BrowserBackendBrowserbaseMCP && creds.projectID == "" {
		projRef := strings.TrimSpace(b.cfg.ProjectIDSecretRef)
		if projRef == "" {
			projRef = DefaultBrowserbaseProjectIDSecretRef
		}
		if _, parseErr := ports.ParseSecretRef(projRef); parseErr == nil {
			if projVal, projErr := b.cfg.Secrets.Get(ctx, projRef); projErr == nil {
				creds.projectID = strings.TrimSpace(projVal)
			}
		}
	}

	creds.registerSecrets(scrubber)
	return creds, nil
}
