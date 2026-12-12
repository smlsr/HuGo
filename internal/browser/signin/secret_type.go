package signin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/mfa"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tools/ask"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// CredentialField identifies the supported credential fields typed by
// `browser_use_credential` (CR-003, D-044).
type CredentialField string

const (
	CredentialFieldUsername CredentialField = "username"
	CredentialFieldPassword CredentialField = "password"
	CredentialFieldTOTP     CredentialField = "totp"
)

// Valid reports whether f is one of username | password | totp.
func (f CredentialField) Valid() bool {
	switch f {
	case CredentialFieldUsername, CredentialFieldPassword, CredentialFieldTOTP:
		return true
	default:
		return false
	}
}

// TypeSecretRequest configures daemon-side secret typing for `browser_type`
// with `{secret: name}` (or `secret`, `secret_ref`, `{{secret:name}}`).
type TypeSecretRequest struct {
	Ref            string   `json:"ref"`
	Text           string   `json:"text,omitempty"`
	Secret         string   `json:"secret,omitempty"`
	SecretRef      string   `json:"secret_ref,omitempty"`
	ClearFirst     bool     `json:"clear_first,omitempty"`
	Submit         bool     `json:"submit,omitempty"`
	FieldName      string   `json:"field_name,omitempty"`
	SitePatterns   []string `json:"site_patterns,omitempty"`
	RedirectChain  []string `json:"redirect_chain,omitempty"`
	RequireHTTPS   bool     `json:"require_https,omitempty"`
	ExpectedOrigin string   `json:"expected_origin,omitempty"`
}

// TypeSecretResult is the strictly secret-free outcome returned to the model
// and callers after daemon-side secret typing. The model and logs see ONLY
// the symbolic secret name, never the resolved value.
type TypeSecretResult struct {
	OK         bool                     `json:"ok"`
	Action     string                   `json:"action"`
	Ref        string                   `json:"ref"`
	SecretName string                   `json:"secret_name"`
	Origin     string                   `json:"origin"`
	Backend    ports.BrowserBackendKind `json:"browser_backend,omitempty"`
	AuditID    string                   `json:"audit_id,omitempty"`
	Summary    string                   `json:"summary"`
	Tainted    bool                     `json:"tainted"`
}

// UseCredentialRequest configures CR-003 `browser_use_credential(credential_id, field, ref)`.
type UseCredentialRequest struct {
	CredentialID  string          `json:"credential_id"`
	Field         CredentialField `json:"field"`
	Ref           string          `json:"ref"`
	ClearFirst    bool            `json:"clear_first,omitempty"`
	Submit        bool            `json:"submit,omitempty"`
	RedirectChain []string        `json:"redirect_chain,omitempty"`
}

// UseCredentialResult is the strictly secret-free outcome returned by
// `browser_use_credential`. Zero plaintext credential bytes or TOTP digits ever
// appear in this struct, tool results, snapshots, events, or logs.
type UseCredentialResult struct {
	OK             bool                     `json:"ok"`
	Action         string                   `json:"action"`
	CredentialID   string                   `json:"credential_id"`
	CredentialName string                   `json:"credential_name,omitempty"`
	Field          CredentialField          `json:"field"`
	Ref            string                   `json:"ref"`
	Origin         string                   `json:"origin"`
	Backend        ports.BrowserBackendKind `json:"browser_backend,omitempty"`
	AuditID        string                   `json:"audit_id,omitempty"`
	Summary        string                   `json:"summary"`
	Tainted        bool                     `json:"tainted"`
}

// KeychainOriginBinding optionally binds a symbolic keychain secret name to a
// specific tenant account and allowed web origin site_patterns so keychain
// secret typing enforces the same strict origin pinning as vault credentials.
type KeychainOriginBinding struct {
	AccountID    string
	SitePatterns []string
}

// SecretTyperConfig configures a SecretTyper.
type SecretTyperConfig struct {
	Policy   ports.Policy
	Audit    AuditRecorder
	Keychain ports.Secrets
	// Vault is the daemon credential vault used for `vault:` / `secret:` refs
	// and `browser_use_credential`. In production, construct *vault.Service with
	// `vault.WithPolicy(signin.WrapVaultPolicy(pol))` (wrapping the outermost
	// policy engine / taint.Guard) so human-approved Ask gates verified by
	// SecretTyper resolve cleanly while unapproved Ask, hard blocks, and CEL
	// Deny rules still fail closed.
	Vault        ports.CredentialVault
	MFABroker    *mfa.Broker
	Scrubber     ports.SecretScrubber
	Bus          ports.Bus
	EventSink    EventSink
	DeviceID     string
	RequireHTTPS bool
	Clock        ports.Clock
	Logger       *slog.Logger
	Telemetry    *telemetry.Providers
	Tracer       trace.Tracer
}

// SecretTyper implements daemon-side secret typing (`browser_type` with
// `{secret: name}`) and CR-003 domain-verified Login Vault autofill
// (`browser_use_credential`).
type SecretTyper struct {
	policy       ports.Policy
	audit        AuditRecorder
	keychain     ports.Secrets
	vault        ports.CredentialVault
	mfaBroker    *mfa.Broker
	scrubber     ports.SecretScrubber
	bus          ports.Bus
	eventSink    EventSink
	deviceID     string
	requireHTTPS bool
	clock        ports.Clock
	logger       *slog.Logger
	tracer       trace.Tracer

	mu       sync.RWMutex
	bindings map[string]KeychainOriginBinding
	seq      atomic.Int64
}

var (
	browserTypeInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"clear_first":{"type":"boolean"},"field_name":{"type":"string"},"ref":{"description":"Live element ref from browser_snapshot (e.g. e12).","type":"string"},"secret":{"description":"Canonical daemon secret reference (secret:<name>, vault:<name>, or keychain:<name>) resolved strictly inside hugod; never pass a raw secret value.","pattern":"^(secret|vault|keychain):[A-Za-z0-9_.\\-]+$","type":"string"},"secret_ref":{"description":"Canonical secret reference (secret:<name>, vault:<name>, or keychain:<name>).","pattern":"^(secret|vault|keychain):[A-Za-z0-9_.\\-]+$","type":"string"},"submit":{"type":"boolean"},"text":{"description":"Plain text or {{secret:name}} placeholder.","type":"string"}},"required":["ref"],"type":"object"}`)

	browserUseCredentialInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"clear_first":{"type":"boolean"},"credential_id":{"description":"Vault credential ID bound to the active site origin.","type":"string"},"field":{"description":"Credential field to type silently inside hugod.","enum":["username","password","totp"],"type":"string"},"ref":{"description":"Live element ref from browser_snapshot (e.g. e12).","type":"string"},"submit":{"type":"boolean"}},"required":["credential_id","field","ref"],"type":"object"}`)

	// Secret reference prefix tables aligned 1:1 with internal/policy/engine.secretRefPrefixes.
	allowedSecretRefPrefixes = []string{
		"secret:",
		"vault:",
		"keychain:",
	}
	blockedSecretRefPrefixes = []string{
		"env:",
		"gsm:",
		"op://",
		"bw://",
	}
)

// NewSecretTyper creates a SecretTyper with live SecretScrubber-wrapped logging.
func NewSecretTyper(cfg SecretTyperConfig) *SecretTyper {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	scrubber := cfg.Scrubber
	if scrubber == nil {
		scrubber = vault.NewScrubber()
	}
	deviceID := strings.TrimSpace(cfg.DeviceID)
	if deviceID == "" {
		deviceID = defaultDeviceID
	}

	logger := cfg.Logger
	if logger == nil && cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
		logger = cfg.Telemetry.Logger
	}
	if logger == nil {
		logger = telemetry.NewLogger(ServiceName,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	logger = wrapLoggerWithScrubber(logger, scrubber)

	tracer := cfg.Tracer
	if tracer == nil {
		if cfg.Telemetry != nil && cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer(tracerScopeName)
		} else {
			tracer = otel.Tracer(tracerScopeName)
		}
	}

	return &SecretTyper{
		policy:       cfg.Policy,
		audit:        cfg.Audit,
		keychain:     cfg.Keychain,
		vault:        cfg.Vault,
		mfaBroker:    cfg.MFABroker,
		scrubber:     scrubber,
		bus:          cfg.Bus,
		eventSink:    cfg.EventSink,
		deviceID:     deviceID,
		requireHTTPS: cfg.RequireHTTPS,
		clock:        clk,
		logger:       logger,
		tracer:       tracer,
		bindings:     make(map[string]KeychainOriginBinding),
	}
}

func (s *SecretTyper) bindDeps(deps BotDeps) {
	s.mu.Lock()
	s.policy = deps.Policy
	s.audit = deps.Audit
	s.keychain = deps.Keychain
	s.vault = deps.Vault
	s.mfaBroker = deps.MFABroker
	s.mu.Unlock()
}

func (s *SecretTyper) getPolicy() ports.Policy {
	s.mu.RLock()
	pol := s.policy
	s.mu.RUnlock()
	return pol
}

func (s *SecretTyper) getAudit() AuditRecorder {
	s.mu.RLock()
	aud := s.audit
	s.mu.RUnlock()
	return aud
}

func (s *SecretTyper) getKeychain() ports.Secrets {
	s.mu.RLock()
	kc := s.keychain
	s.mu.RUnlock()
	return kc
}

func (s *SecretTyper) getVault() ports.CredentialVault {
	s.mu.RLock()
	vl := s.vault
	s.mu.RUnlock()
	return vl
}

func bindingKey(acct, name string) string {
	return acct + "\x00" + name
}

func (s *SecretTyper) lookupKeychainBinding(acct, name string) (KeychainOriginBinding, bool) {
	s.mu.RLock()
	b, ok := s.bindings[bindingKey(acct, name)]
	s.mu.RUnlock()
	return b, ok
}

// BindKeychainOrigin pins a symbolic keychain secret name to an explicit tenant
// account and allowed origin site_patterns verified fail-closed before reading
// or typing from the daemon keychain.
func (s *SecretTyper) BindKeychainOrigin(accountID, secretName string, binding KeychainOriginBinding) error {
	acct := firstNonEmpty(accountID, binding.AccountID)
	if acct == "" {
		return fmt.Errorf("%w: account_id is required for keychain binding", ports.ErrInvalidInput)
	}
	name, err := ask.ValidateSecretName(secretName)
	if err != nil {
		return err
	}
	if len(binding.SitePatterns) == 0 {
		return fmt.Errorf("%w: at least one site_pattern is required for keychain binding", ports.ErrInvalidInput)
	}
	for _, pat := range binding.SitePatterns {
		if err := vault.ValidateSitePattern(pat); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.bindings[bindingKey(acct, name)] = KeychainOriginBinding{
		AccountID:    acct,
		SitePatterns: append([]string(nil), binding.SitePatterns...),
	}
	s.mu.Unlock()
	return nil
}

// TypeSecret resolves `{secret: name}` from the daemon keychain (or optional
// CredentialVault) AFTER verifying active page origin/scheme/redirects and
// passing fail-closed policy.Decide + pre-dispatch AuditRecorder, then types
// the secret into the browser session. When the named secret does not exist,
// it returns *UnknownSecretError (`unknown_secret`) and types nothing (AC-2).
func (s *SecretTyper) TypeSecret(ctx context.Context, target Target, req TypeSecretRequest) (TypeSecretResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := s.tracer.Start(ctx, "browser.signin.type_secret",
		trace.WithAttributes(attribute.String("tool", ToolBrowserType)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		return TypeSecretResult{}, err
	}
	acct, err := resolveAccount(ctx, target.AccountID)
	if err != nil {
		return TypeSecretResult{}, err
	}
	ctx = ports.WithAccount(ctx, acct)

	ref := strings.TrimSpace(req.Ref)
	if ref == "" {
		return TypeSecretResult{}, fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}
	if target.Session == nil {
		return TypeSecretResult{}, fmt.Errorf("%w: browser session is required", ports.ErrInvalidInput)
	}

	spec, isSecret, err := parseSecretTypeRequest(req)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_secret_ref")
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "invalid_secret_ref",
			slog.String("op", ToolBrowserType))
		return TypeSecretResult{}, err
	}
	if !isSecret {
		return TypeSecretResult{}, fmt.Errorf("%w: browser_type secret reference is required", ports.ErrInvalidInput)
	}

	// Verify active browser page URL, scheme, origin, redirect chain, explicit
	// site_patterns, and non-overridable sensitive sites FAIL-CLOSED before
	// reading vault/keychain or dispatching keystrokes.
	chain := req.RedirectChain
	if len(chain) == 0 {
		chain = target.RedirectChain
	}
	requireHTTPS := req.RequireHTTPS || s.requireHTTPS
	activeURL, safeOrigin, err := s.verifyActiveOrigin(ctx, target, req.ExpectedOrigin, chain, requireHTTPS, req.SitePatterns)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "origin_denied")
		_ = s.recordDenyAudit(ctx, acct, target, ToolBrowserType, safeOrigin, "deny_origin_mismatch")
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "origin_denied",
			slog.String("op", ToolBrowserType),
			slog.String("secret_name", spec.name),
			slog.String("origin", safeOrigin))
		return TypeSecretResult{}, err
	}

	// Normalize PolicyRequest arguments to canonical `secret:<name>` / `vault:<name>` / `keychain:<name>`
	// so policy.Engine recognizes a valid daemon secret reference without ever
	// seeing plaintext secret values or misclassifying `{"secret": "..."}` as literal.
	polArgs, _ := json.Marshal(map[string]any{
		"ref":         ref,
		"secret_ref":  spec.canonicalRef,
		"text":        spec.canonicalRef,
		"clear_first": req.ClearFirst,
		"submit":      req.Submit,
	})
	auditID, askApproved, decKind, err := s.authorizeAndAudit(ctx, acct, target, ToolBrowserType, polArgs, activeURL, safeOrigin, map[string]string{
		"secret_name":   spec.name,
		"secret_source": "daemon_keychain",
		"field_name":    strings.TrimSpace(req.FieldName),
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "policy_or_audit_blocked")
		return TypeSecretResult{}, err
	}

	// Resolve secret value AFTER origin check, policy.Decide, and pre-dispatch audit succeed.
	secretBytes, usedPatterns, err := s.resolveKeychainOrVaultSecret(ctx, acct, target, activeURL, safeOrigin, spec, askApproved, decKind, polArgs)
	if err != nil {
		if errors.Is(err, ErrUnknownSecret) {
			span.SetStatus(codes.Error, UnknownSecretCode)
			s.logOutcome(ctx, acct, target.BotID, target.RunID, UnknownSecretCode,
				slog.String("op", ToolBrowserType),
				slog.String("secret_name", spec.name),
				slog.String("origin", safeOrigin))
		} else {
			span.RecordError(s.scrubError(err, spec.name, nil))
			span.SetStatus(codes.Error, "resolve_failed")
			s.logOutcome(ctx, acct, target.BotID, target.RunID, "resolve_failed",
				slog.String("op", ToolBrowserType),
				slog.String("secret_name", spec.name),
				slog.String("origin", safeOrigin))
		}
		return TypeSecretResult{}, err
	}
	defer zeroBytes(secretBytes)

	secretVal := string(secretBytes)
	registerNamedOrRaw(s.scrubber, spec.name, secretVal)

	// Re-verify active browser origin AND site_patterns immediately before typing
	// to guard against mid-flight page redirects between policy evaluation and
	// keystroke dispatch (Item 20).
	recheckPatterns := req.SitePatterns
	if len(usedPatterns) > 0 {
		recheckPatterns = append(append([]string(nil), req.SitePatterns...), usedPatterns...)
	}
	if _, _, recheckErr := s.verifyActiveOrigin(ctx, target, safeOrigin, chain, requireHTTPS, recheckPatterns); recheckErr != nil {
		span.SetStatus(codes.Error, "origin_changed")
		return TypeSecretResult{}, recheckErr
	}

	typeErr := target.Session.Type(ctx, ref, secretVal, ports.BrowserTypeOpts{
		ClearFirst: req.ClearFirst,
		Submit:     req.Submit,
		Secret:     true,
	})
	if typeErr != nil {
		safeErr := s.scrubError(typeErr, spec.name, secretBytes)
		span.RecordError(safeErr)
		span.SetStatus(codes.Error, "type_failed")
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "type_failed",
			slog.String("op", ToolBrowserType),
			slog.String("secret_name", spec.name),
			slog.String("origin", safeOrigin))
		return TypeSecretResult{}, safeErr
	}

	backendKind := resolveBackendKind("", target)
	span.SetStatus(codes.Ok, "ok")
	s.logOutcome(ctx, acct, target.BotID, target.RunID, "ok",
		slog.String("op", ToolBrowserType),
		slog.String("secret_name", spec.name),
		slog.String("ref", ref),
		slog.String("origin", safeOrigin),
		slog.String("backend_kind", string(backendKind)),
	)

	return TypeSecretResult{
		OK:         true,
		Action:     ToolBrowserType,
		Ref:        ref,
		SecretName: spec.name,
		Origin:     safeOrigin,
		Backend:    backendKind,
		AuditID:    auditID,
		Summary:    fmt.Sprintf("typed secret %s into [%s]", spec.name, ref),
		Tainted:    true,
	}, nil
}

// UseCredential implements CR-003 `browser_use_credential(credential_id, field, ref)`:
//   - Verifies active browser page origin & redirect chain against `credentials.site_patterns`
//     using metadata-only GetMeta BEFORE any decryption occurs (failing closed with
//     ZERO decryption and ZERO typing on origin mismatch such as https://evil.localtest.me).
//   - Enforces fail-closed `policy.Decide` + pre-dispatch `AuditRecorder` BEFORE decrypting.
//   - Decrypts strictly inside the daemon via `ports.CredentialVault.ResolveForAction`
//     (or `ResolveForRedirectChain`), computes RFC 6238 TOTP for `field == "totp"`,
//     registers every resolved secret with live `SecretScrubber`, zeroizes buffers,
//     types silently (`Secret: true`), emits metadata-only `credential.used`, and
//     returns zero plaintext in tool results, snapshots, events, or logs.
func (s *SecretTyper) UseCredential(ctx context.Context, target Target, req UseCredentialRequest) (UseCredentialResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := s.tracer.Start(ctx, "browser.signin.use_credential",
		trace.WithAttributes(attribute.String("tool", ToolBrowserUseCredential)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		return UseCredentialResult{}, err
	}
	acct, err := resolveAccount(ctx, target.AccountID)
	if err != nil {
		return UseCredentialResult{}, err
	}
	ctx = ports.WithAccount(ctx, acct)

	credID := strings.TrimSpace(req.CredentialID)
	ref := strings.TrimSpace(req.Ref)
	if credID == "" {
		return UseCredentialResult{}, fmt.Errorf("%w: credential_id is required", ports.ErrInvalidInput)
	}
	if !req.Field.Valid() {
		return UseCredentialResult{}, fmt.Errorf("%w: field must be username, password, or totp", ports.ErrInvalidInput)
	}
	if ref == "" {
		return UseCredentialResult{}, fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}
	if target.Session == nil {
		return UseCredentialResult{}, fmt.Errorf("%w: browser session is required", ports.ErrInvalidInput)
	}
	vl := s.getVault()
	if vl == nil {
		return UseCredentialResult{}, ErrSecretResolverUnavailable
	}
	if s.getPolicy() == nil {
		return UseCredentialResult{}, ErrPolicyDenied
	}
	if s.getAudit() == nil {
		return UseCredentialResult{}, ErrAuditUnavailable
	}

	chain := req.RedirectChain
	if len(chain) == 0 {
		chain = target.RedirectChain
	}

	// Step 1: Verify active browser page URL, scheme, non-blocked site, and redirect chain.
	activeURL, safeOrigin, err := s.verifyActiveOrigin(ctx, target, target.ExpectedOrigin, chain, s.requireHTTPS, nil)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "origin_denied")
		_ = s.recordDenyAudit(ctx, acct, target, ToolBrowserUseCredential, safeOrigin, "deny_origin_mismatch")
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "origin_denied",
			slog.String("op", ToolBrowserUseCredential),
			slog.String("credential_id", credID),
			slog.String("origin", safeOrigin))
		return UseCredentialResult{}, err
	}

	// Step 2: Fetch metadata ONLY (ZERO decryption!) and verify credentials.site_patterns
	// fail-closed BEFORE policy/decryption/typing.
	meta, err := vl.GetMeta(ctx, credID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "meta_lookup_failed")
		return UseCredentialResult{}, err
	}
	if meta.AccountID != "" && meta.AccountID != acct {
		return UseCredentialResult{}, ports.ErrNotFound
	}
	if meta.RevokedAt != nil {
		_ = s.recordDenyAudit(ctx, acct, target, ToolBrowserUseCredential, safeOrigin, "deny_revoked")
		return UseCredentialResult{}, ports.ErrCredentialRevoked
	}
	if len(meta.SitePatterns) == 0 || !vault.MatchAnyOriginStrict(activeURL, meta.SitePatterns) {
		span.SetStatus(codes.Error, "origin_mismatch")
		_ = s.recordDenyAudit(ctx, acct, target, ToolBrowserUseCredential, safeOrigin, "deny_origin_mismatch")
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "origin_mismatch",
			slog.String("op", ToolBrowserUseCredential),
			slog.String("credential_id", meta.ID),
			slog.String("field", string(req.Field)),
			slog.String("origin", safeOrigin))
		return UseCredentialResult{}, fmt.Errorf("%w: active origin %s does not match credential site_patterns", ErrOriginNotAllowed, safeOrigin)
	}
	if len(chain) > 0 {
		if err := vault.VerifyOriginChain(chain, meta.SitePatterns); err != nil {
			span.SetStatus(codes.Error, "redirect_mismatch")
			_ = s.recordDenyAudit(ctx, acct, target, ToolBrowserUseCredential, safeOrigin, "deny_redirect_mismatch")
			return UseCredentialResult{}, fmt.Errorf("%w: %v", ErrOriginNotAllowed, err)
		}
	}

	// Step 3: Fail-closed policy.Decide + pre-dispatch AuditRecorder BEFORE decrypting.
	polArgs, _ := json.Marshal(map[string]any{
		"credential_id":   meta.ID,
		"credential_name": meta.Name,
		"field":           string(req.Field),
		"ref":             ref,
		"clear_first":     req.ClearFirst,
		"submit":          req.Submit,
	})
	auditID, askApproved, decKind, err := s.authorizeAndAudit(ctx, acct, target, ToolBrowserUseCredential, polArgs, activeURL, safeOrigin, map[string]string{
		"credential_id":   meta.ID,
		"credential_name": meta.Name,
		"field":           string(req.Field),
		"secret_source":   "credential_vault",
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "policy_or_audit_blocked")
		return UseCredentialResult{}, err
	}

	// Step 4: Decrypt inside hugod via CredentialVault ONLY after origin + policy + audit pass.
	vaultCtx := buildVaultContext(ctx, acct, target, ToolBrowserUseCredential, activeURL, askApproved, decKind, polArgs)

	resolveReq := ports.ResolveCredentialRequest{
		CredentialID: meta.ID,
		BotID:        strings.TrimSpace(target.BotID),
		Tool:         ToolBrowserUseCredential,
		Origin:       activeURL,
	}

	var resolved ports.ResolvedCredential
	type redirectChainResolver interface {
		ResolveForRedirectChain(ctx context.Context, req ports.ResolveCredentialRequest, redirectChain []string) (ports.ResolvedCredential, error)
	}
	if len(chain) > 0 {
		if rcr, ok := vl.(redirectChainResolver); ok {
			resolved, err = rcr.ResolveForRedirectChain(vaultCtx, resolveReq, chain)
		} else {
			resolved, err = vl.ResolveForAction(vaultCtx, resolveReq)
		}
	} else {
		resolved, err = vl.ResolveForAction(vaultCtx, resolveReq)
	}
	if err != nil {
		span.RecordError(s.scrubError(err, meta.Name, nil))
		span.SetStatus(codes.Error, "vault_resolve_failed")
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "vault_resolve_failed",
			slog.String("op", ToolBrowserUseCredential),
			slog.String("credential_id", meta.ID),
			slog.String("field", string(req.Field)),
			slog.String("origin", safeOrigin))
		return UseCredentialResult{}, err
	}

	// Register ALL decrypted payload fields with live SecretScrubber immediately.
	s.registerPayloadSecrets(meta.Name, resolved.Payload)
	defer clearPayloadMap(resolved.Payload)

	valueBytes, err := s.extractCredentialField(resolved, req.Field)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_field")
		return UseCredentialResult{}, err
	}
	defer zeroBytes(valueBytes)

	valStr := string(valueBytes)
	registerNamedOrRaw(s.scrubber, meta.Name+":"+string(req.Field), valStr)

	// Re-verify active origin AND credential site_patterns right before typing
	// to prevent TOCTOU page redirect leaks (Item 20).
	if _, _, recheckErr := s.verifyActiveOrigin(ctx, target, safeOrigin, chain, s.requireHTTPS, meta.SitePatterns); recheckErr != nil {
		span.SetStatus(codes.Error, "origin_changed")
		return UseCredentialResult{}, recheckErr
	}

	if typeErr := target.Session.Type(ctx, ref, valStr, ports.BrowserTypeOpts{
		ClearFirst: req.ClearFirst,
		Submit:     req.Submit,
		Secret:     true,
	}); typeErr != nil {
		safeErr := s.scrubError(typeErr, meta.Name, valueBytes)
		span.RecordError(safeErr)
		span.SetStatus(codes.Error, "type_failed")
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "type_failed",
			slog.String("op", ToolBrowserUseCredential),
			slog.String("credential_id", meta.ID),
			slog.String("field", string(req.Field)),
			slog.String("origin", safeOrigin))
		return UseCredentialResult{}, safeErr
	}

	// Emit strictly metadata-only credential.used event (zero plaintext!).
	s.emitCredentialUsedEvent(ctx, acct, target, meta, req.Field, safeOrigin, auditID)

	backendKind := resolveBackendKind("", target)
	span.SetStatus(codes.Ok, "ok")
	s.logOutcome(ctx, acct, target.BotID, target.RunID, "ok",
		slog.String("op", ToolBrowserUseCredential),
		slog.String("credential_id", meta.ID),
		slog.String("credential_name", meta.Name),
		slog.String("field", string(req.Field)),
		slog.String("ref", ref),
		slog.String("origin", safeOrigin),
		slog.String("backend_kind", string(backendKind)),
	)

	return UseCredentialResult{
		OK:             true,
		Action:         ToolBrowserUseCredential,
		CredentialID:   meta.ID,
		CredentialName: meta.Name,
		Field:          req.Field,
		Ref:            ref,
		Origin:         safeOrigin,
		Backend:        backendKind,
		AuditID:        auditID,
		Summary:        fmt.Sprintf("typed credential %s (%s) into [%s]", meta.Name, req.Field, ref),
		Tainted:        true,
	}, nil
}

// BrowserTypeHandler returns a loop.ToolHandler backing `browser_type` with
// `{secret: name}` resolution. Missing secrets return canonical `unknown_secret`
// (`IsError: true`) and type nothing (AC-2). Plain non-secret typing still passes
// fail-closed policy.Decide + AuditRecorder before dispatch.
func (s *SecretTyper) BrowserTypeHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		if err := ctx.Err(); err != nil {
			return loop.ToolResult{Content: ResultCancelled, IsError: true, Summary: "browser_type cancelled"}, err
		}
		var req TypeSecretRequest
		if err := decodeStrictJSON(tc.Call.Arguments, &req); err != nil {
			return loop.ToolResult{
				Content: "invalid browser_type arguments",
				IsError: true,
				Summary: "browser_type invalid arguments",
			}, err
		}

		var target Target
		if resolve != nil {
			resolved, err := resolve(ctx, tc)
			if err != nil {
				return loop.ToolResult{
					Content: s.scrub(err.Error()),
					IsError: true,
					Summary: "browser_type target error",
				}, err
			}
			target = resolved
		}
		populateTargetFromToolContext(&target, tc)

		if _, isSecret, _ := parseSecretTypeRequest(req); isSecret {
			res, err := s.TypeSecret(ctx, target, req)
			if err != nil {
				if errors.Is(err, ErrUnknownSecret) {
					return loop.ToolResult{
						Content:   UnknownSecretCode,
						IsError:   true,
						Summary:   UnknownSecretCode,
						Untrusted: true,
						Source:    "browser",
					}, nil
				}
				return loop.ToolResult{
					Content:   s.scrub(err.Error()),
					IsError:   true,
					Summary:   "browser_type secret failed",
					Untrusted: true,
					Source:    "browser",
				}, err
			}
			raw, _ := json.Marshal(res)
			return loop.ToolResult{
				Content:   s.scrub(string(raw)),
				IsError:   false,
				Summary:   res.Summary,
				Untrusted: true,
				Source:    "browser",
			}, nil
		}

		// Non-secret literal text typing: still gated fail-closed through policy + audit
		// so model-supplied plaintext passwords are caught by policy.Engine hard blocks.
		res, err := s.typePlainText(ctx, target, req)
		if err != nil {
			return loop.ToolResult{
				Content:   s.scrub(err.Error()),
				IsError:   true,
				Summary:   "browser_type failed",
				Untrusted: true,
				Source:    "browser",
			}, err
		}
		raw, _ := json.Marshal(res)
		return loop.ToolResult{
			Content:   s.scrub(string(raw)),
			IsError:   false,
			Summary:   res.Summary,
			Untrusted: true,
			Source:    "browser",
		}, nil
	}
}

// BrowserUseCredentialHandler returns a loop.ToolHandler backing CR-003
// `browser_use_credential(credential_id, field, ref)`.
func (s *SecretTyper) BrowserUseCredentialHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		if err := ctx.Err(); err != nil {
			return loop.ToolResult{Content: ResultCancelled, IsError: true, Summary: "browser_use_credential cancelled"}, err
		}
		var req UseCredentialRequest
		if err := decodeStrictJSON(tc.Call.Arguments, &req); err != nil {
			return loop.ToolResult{
				Content: "invalid browser_use_credential arguments",
				IsError: true,
				Summary: "browser_use_credential invalid arguments",
			}, err
		}

		var target Target
		if resolve != nil {
			resolved, err := resolve(ctx, tc)
			if err != nil {
				return loop.ToolResult{
					Content: s.scrub(err.Error()),
					IsError: true,
					Summary: "browser_use_credential target error",
				}, err
			}
			target = resolved
		}
		populateTargetFromToolContext(&target, tc)

		res, err := s.UseCredential(ctx, target, req)
		if err != nil {
			return loop.ToolResult{
				Content:   s.scrub(err.Error()),
				IsError:   true,
				Summary:   "browser_use_credential failed",
				Untrusted: true,
				Source:    "browser",
			}, err
		}
		raw, _ := json.Marshal(res)
		return loop.ToolResult{
			Content:   s.scrub(string(raw)),
			IsError:   false,
			Summary:   res.Summary,
			Untrusted: true,
			Source:    "browser",
		}, nil
	}
}

// RegisterTools registers `request_sign_in`, `browser_type` (with `{secret: name}`),
// and `browser_use_credential` onto reg using Replace so it seamlessly upgrades
// an existing tool registry.
func RegisterTools(reg *loop.ToolRegistry, mgr *Manager, typer *SecretTyper, resolve TargetResolver) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	openWorld := true
	if mgr != nil {
		if err := reg.Replace(
			ToolRequestSignIn,
			mgr.RequestSignInHandler(resolve),
			&ports.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &openWorld},
			loop.WithDescription("Park the run and ask the person to take over the live browser and complete sign-in, 2FA, or CAPTCHA."),
			loop.WithInputSchema(requestSignInInputSchema),
			loop.WithActionKind(ports.ActionKindRead),
		); err != nil {
			return err
		}
	}
	if typer != nil {
		if err := reg.Replace(
			ToolBrowserType,
			typer.BrowserTypeHandler(resolve),
			&ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: &openWorld},
			loop.WithDescription("Type text or a daemon-resolved secret ({{secret:name}}, secret:<name>, vault:<name>, or keychain:<name>) into a live browser element ref without exposing the secret to the model."),
			loop.WithInputSchema(browserTypeInputSchema),
			loop.WithActionKind(ports.ActionKindChange),
			loop.WithUntrusted("browser"),
		); err != nil {
			return err
		}
		if err := reg.Replace(
			ToolBrowserUseCredential,
			typer.BrowserUseCredentialHandler(resolve),
			&ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: &openWorld},
			loop.WithDescription("Type a domain-verified Login Vault credential field (username, password, or totp) silently inside hugod."),
			loop.WithInputSchema(browserUseCredentialInputSchema),
			loop.WithActionKind(ports.ActionKindChange),
			loop.WithUntrusted("browser"),
		); err != nil {
			return err
		}
	}
	return nil
}

func (s *SecretTyper) typePlainText(ctx context.Context, target Target, req TypeSecretRequest) (TypeSecretResult, error) {
	acct, err := resolveAccount(ctx, target.AccountID)
	if err != nil {
		return TypeSecretResult{}, err
	}
	ctx = ports.WithAccount(ctx, acct)
	ref := strings.TrimSpace(req.Ref)
	if ref == "" {
		return TypeSecretResult{}, fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}
	if target.Session == nil {
		return TypeSecretResult{}, fmt.Errorf("%w: browser session is required", ports.ErrInvalidInput)
	}
	activeURL, safeOrigin, err := s.verifyActiveOrigin(ctx, target, req.ExpectedOrigin, req.RedirectChain, false, nil)
	if err != nil {
		return TypeSecretResult{}, err
	}

	polArgs, _ := json.Marshal(map[string]any{
		"ref":         ref,
		"text":        req.Text,
		"field_name":  req.FieldName,
		"clear_first": req.ClearFirst,
		"submit":      req.Submit,
	})
	auditID, _, _, err := s.authorizeAndAudit(ctx, acct, target, ToolBrowserType, polArgs, activeURL, safeOrigin, map[string]string{
		"field_name": strings.TrimSpace(req.FieldName),
	})
	if err != nil {
		return TypeSecretResult{}, err
	}
	if err := target.Session.Type(ctx, ref, req.Text, ports.BrowserTypeOpts{
		ClearFirst: req.ClearFirst,
		Submit:     req.Submit,
		Secret:     false,
	}); err != nil {
		return TypeSecretResult{}, s.scrubError(err, "", nil)
	}
	return TypeSecretResult{
		OK:      true,
		Action:  ToolBrowserType,
		Ref:     ref,
		Origin:  safeOrigin,
		Backend: resolveBackendKind("", target),
		AuditID: auditID,
		Summary: fmt.Sprintf("typed text into [%s]", ref),
		Tainted: true,
	}, nil
}

type secretRefSpec struct {
	canonicalRef string
	scheme       string // "secret", "vault", or "keychain"
	name         string
	field        string
}

func hasAnyPrefixFold(s string, prefixes []string) (string, bool) {
	lower := strings.ToLower(s)
	for _, pfx := range prefixes {
		if strings.HasPrefix(lower, pfx) {
			return pfx, true
		}
	}
	return "", false
}

func parseSecretTypeRequest(req TypeSecretRequest) (secretRefSpec, bool, error) {
	if raw := strings.TrimSpace(req.Secret); raw != "" {
		spec, err := parseSecretToken(raw)
		return spec, true, err
	}
	if raw := strings.TrimSpace(req.SecretRef); raw != "" {
		spec, err := parseSecretToken(raw)
		return spec, true, err
	}
	return parseSecretTextPlaceholder(req.Text)
}

func parseSecretTextPlaceholder(raw string) (secretRefSpec, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return secretRefSpec{}, false, nil
	}

	candidate := trimmed
	switch {
	case strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}"):
		candidate = strings.TrimSpace(trimmed[2 : len(trimmed)-2])
	case strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}"):
		return secretRefSpec{}, true, fmt.Errorf("%w: single-brace secret syntax is not allowed; use {{secret:<name>}} or secret:<name>", ports.ErrInvalidSecretRef)
	}

	if _, ok := hasAnyPrefixFold(candidate, allowedSecretRefPrefixes); ok {
		spec, err := parseSecretToken(candidate)
		return spec, true, err
	}
	if pfx, ok := hasAnyPrefixFold(candidate, blockedSecretRefPrefixes); ok {
		return secretRefSpec{}, true, fmt.Errorf("%w: scheme %q is not allowed in browser_type", ports.ErrInvalidSecretRef, pfx)
	}
	return secretRefSpec{}, false, nil
}

func parseSecretToken(raw string) (secretRefSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return secretRefSpec{}, ports.ErrInvalidSecretRef
	}
	switch {
	case strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}"):
		trimmed = strings.TrimSpace(trimmed[2 : len(trimmed)-2])
		if _, ok := hasAnyPrefixFold(trimmed, allowedSecretRefPrefixes); !ok {
			return secretRefSpec{}, fmt.Errorf("%w: invalid placeholder secret reference", ports.ErrInvalidSecretRef)
		}
	case strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}"):
		return secretRefSpec{}, fmt.Errorf("%w: single-brace secret syntax is not allowed", ports.ErrInvalidSecretRef)
	}
	if pfx, ok := hasAnyPrefixFold(trimmed, blockedSecretRefPrefixes); ok {
		return secretRefSpec{}, fmt.Errorf("%w: scheme %q is not allowed in browser_type", ports.ErrInvalidSecretRef, pfx)
	}
	if schemeRaw, key, hasColon := strings.Cut(trimmed, ":"); hasColon {
		scheme := strings.ToLower(strings.TrimSpace(schemeRaw))
		key = strings.TrimSpace(key)
		switch scheme {
		case "secret", "vault":
			name, field := splitSecretField(key)
			if _, err := ask.ValidateSecretName(name); err != nil {
				return secretRefSpec{}, fmt.Errorf("%w: %v", ports.ErrInvalidSecretRef, err)
			}
			return secretRefSpec{
				canonicalRef: scheme + ":" + key,
				scheme:       scheme,
				name:         name,
				field:        field,
			}, nil
		case "keychain":
			if _, err := ask.ValidateSecretName(key); err != nil {
				return secretRefSpec{}, fmt.Errorf("%w: %v", ports.ErrInvalidSecretRef, err)
			}
			return secretRefSpec{
				canonicalRef: "keychain:" + key,
				scheme:       "keychain",
				name:         key,
			}, nil
		default:
			return secretRefSpec{}, fmt.Errorf("%w: scheme %q is not allowed in browser_type", ports.ErrInvalidSecretRef, scheme)
		}
	}
	name, field := splitSecretField(trimmed)
	if _, err := ask.ValidateSecretName(name); err != nil {
		return secretRefSpec{}, fmt.Errorf("%w: %v", ports.ErrInvalidSecretRef, err)
	}
	return secretRefSpec{
		canonicalRef: "secret:" + trimmed,
		scheme:       "secret",
		name:         name,
		field:        field,
	}, nil
}

func splitSecretField(key string) (name, field string) {
	if base, f, ok := strings.Cut(key, "#"); ok && strings.TrimSpace(f) != "" {
		return strings.TrimSpace(base), strings.TrimSpace(f)
	}
	return strings.TrimSpace(key), ""
}

func (s *SecretTyper) resolveKeychainOrVaultSecret(
	ctx context.Context,
	acct string,
	target Target,
	activeURL string,
	safeOrigin string,
	spec secretRefSpec,
	askApproved bool,
	decKind ports.ActionKind,
	polArgs json.RawMessage,
) ([]byte, []string, error) {
	kc := s.getKeychain()
	vl := s.getVault()
	if kc == nil && vl == nil {
		return nil, nil, ErrSecretResolverUnavailable
	}

	// For explicit `vault:` scheme, resolve strictly through CredentialVault.
	if spec.scheme == "vault" {
		if vl == nil {
			return nil, nil, ErrSecretResolverUnavailable
		}
		return s.resolveNamedFromVault(ctx, vl, acct, target, activeURL, spec, askApproved, decKind, polArgs)
	}

	// Resolve CredentialVault FIRST for `secret:` so tenant-/origin-bound vault
	// credentials take precedence over any daemon keychain entry (Item 21).
	if spec.scheme != "keychain" && vl != nil {
		val, pats, err := s.resolveNamedFromVault(ctx, vl, acct, target, activeURL, spec, askApproved, decKind, polArgs)
		if err == nil {
			return val, pats, nil
		}
		if errors.Is(err, ports.ErrOriginNotAllowed) || errors.Is(err, vault.ErrOriginMismatch) {
			return nil, nil, ErrOriginNotAllowed
		}
		if errors.Is(err, ports.ErrCredentialGrantDenied) || errors.Is(err, ports.ErrCredentialRevoked) {
			return nil, nil, err
		}
		if !errors.Is(err, ports.ErrNotFound) {
			return nil, nil, err
		}
	}

	// Keychain fallback (or explicit `keychain:`): ONLY read when an explicit
	// per-account origin binding exists for bindingKey(acct, name) AND matches
	// safeOrigin. Never read the daemon keychain unscoped (Item 21).
	if kc != nil {
		binding, hasBinding := s.lookupKeychainBinding(acct, spec.name)
		if !hasBinding || len(binding.SitePatterns) == 0 || !vault.MatchAnyOriginStrict(safeOrigin, binding.SitePatterns) {
			return nil, nil, &UnknownSecretError{Code: UnknownSecretCode, SecretName: spec.name}
		}
		val, err := kc.Get(ctx, ask.KeychainRef(spec.name))
		if err == nil {
			if val == "" {
				return nil, nil, &UnknownSecretError{Code: UnknownSecretCode, SecretName: spec.name}
			}
			return []byte(val), binding.SitePatterns, nil
		}
		if !errors.Is(err, ports.ErrNotFound) {
			return nil, nil, err
		}
	}

	return nil, nil, &UnknownSecretError{Code: UnknownSecretCode, SecretName: spec.name}
}

type (
	vaultApprovedAskKey struct{}
	vaultCallMetaKey    struct{}
)

// vaultActionKind guarantees that every vault credential resolution initiated
// by SecretTyper (both browser_type with secret_ref and browser_use_credential)
// preserves at least ActionKindCredentialChange regardless of URL path.
func vaultActionKind(decKind ports.ActionKind) ports.ActionKind {
	if decKind.AlwaysAsks() {
		return decKind
	}
	return ports.ActionKindCredentialChange
}

type vaultPolicyScope struct {
	accountID      string
	botID          string
	conversationID string
	runID          string
	origin         string
	tool           string
	site           string
	targetURL      string
}

func newVaultPolicyScope(acct string, target Target, tool, activeURL string) vaultPolicyScope {
	return vaultPolicyScope{
		accountID:      strings.TrimSpace(acct),
		botID:          strings.TrimSpace(target.BotID),
		conversationID: strings.TrimSpace(target.ConversationID),
		runID:          strings.TrimSpace(target.RunID),
		origin:         strings.TrimSpace(target.Origin),
		tool:           strings.TrimSpace(tool),
		site:           canonicalHost(activeURL),
		targetURL:      vault.SanitizeOriginForAudit(activeURL),
	}
}

func (s vaultPolicyScope) matches(req ports.PolicyRequest) bool {
	if strings.TrimSpace(req.AccountID) != s.accountID {
		return false
	}
	if strings.TrimSpace(req.BotID) != s.botID {
		return false
	}
	if strings.TrimSpace(req.ConversationID) != s.conversationID {
		return false
	}
	if strings.TrimSpace(req.RunID) != s.runID {
		return false
	}
	if strings.TrimSpace(req.Origin) != s.origin {
		return false
	}
	if strings.TrimSpace(req.Call.Name) != s.tool {
		return false
	}
	if s.site == "" || canonicalHost(req.Site) != s.site {
		return false
	}
	if s.targetURL != "" && strings.TrimSpace(req.Target) != s.targetURL {
		return false
	}
	return true
}

// vaultCallMeta preserves the classified ActionKind and normalized
// Call.Arguments (including secret_ref / credential_id) from authorizeAndAudit
// so WrapVaultPolicy restores identical classification inside vault.Service
// even when the active URL path contains no credential keywords and
// askApproved is false (e.g. GrantedOnKindCard / ApprovalAllowAlways rules).
type vaultCallMeta struct {
	vaultPolicyScope
	kind     ports.ActionKind
	callArgs json.RawMessage
}

func withVaultCallMeta(ctx context.Context, acct string, target Target, tool, activeURL string, kind ports.ActionKind, callArgs json.RawMessage) context.Context {
	meta := &vaultCallMeta{
		vaultPolicyScope: newVaultPolicyScope(acct, target, tool, activeURL),
		kind:             vaultActionKind(kind),
		callArgs:         append(json.RawMessage(nil), callArgs...),
	}
	return context.WithValue(ctx, vaultCallMetaKey{}, meta)
}

func vaultCallMetaFromContext(ctx context.Context) *vaultCallMeta {
	if ctx == nil {
		return nil
	}
	meta, _ := ctx.Value(vaultCallMetaKey{}).(*vaultCallMeta)
	return meta
}

// vaultApprovedAskGrant is a package-private, single-use, call-scoped token
// attached to vaultCtx ONLY by SecretTyper after authorizeAndAudit has already
// evaluated the real Policy.Decide on the unmodified request, confirmed no
// hard block or CEL Deny rule applies, recorded the pre-dispatch audit row,
// and verified explicit human approval of the resulting PolicyOutcomeAsk gate
// (Target.Gated == true).
type vaultApprovedAskGrant struct {
	vaultPolicyScope
	origMode     ports.PolicyMode
	origTainted  bool
	origKind     ports.ActionKind
	origCallArgs json.RawMessage
	used         atomic.Bool
}

func withVaultApprovedAsk(ctx context.Context, acct string, target Target, tool, activeURL string, kind ports.ActionKind, callArgs json.RawMessage) context.Context {
	origMode := target.Mode
	if origMode == "" {
		origMode = ports.PolicyModeAsk
	}
	grant := &vaultApprovedAskGrant{
		vaultPolicyScope: newVaultPolicyScope(acct, target, tool, activeURL),
		origMode:         origMode,
		origTainted:      target.Tainted,
		origKind:         vaultActionKind(kind),
		origCallArgs:     append(json.RawMessage(nil), callArgs...),
	}
	return context.WithValue(ctx, vaultApprovedAskKey{}, grant)
}

func vaultApprovedAskFromContext(ctx context.Context) *vaultApprovedAskGrant {
	if ctx == nil {
		return nil
	}
	grant, _ := ctx.Value(vaultApprovedAskKey{}).(*vaultApprovedAskGrant)
	return grant
}

type vaultPolicyWrapper struct {
	inner ports.Policy
}

// WrapVaultPolicy wraps inner for `vault.NewService(..., vault.WithPolicy(signin.WrapVaultPolicy(inner)))`.
// Install it as the outermost policy on vault.Service (wrapping policyengine.Engine
// and any taint.Guard).
//
// SecretTyper.authorizeAndAudit evaluates the unmodified PolicyRequest first
// (recording its pre-dispatch audit row and failing closed on Deny, hard
// blocks, or unapproved Ask). When a human has explicitly approved the
// resulting PolicyOutcomeAsk gate (Target.Gated == true), SecretTyper attaches
// a package-private, single-use, strictly-scoped grant to vaultCtx.
//
// Inside Decide, WrapVaultPolicy always delegates to inner.Decide first with
// the caller's original Mode, Tainted, ActionKind (at least
// ActionKindCredentialChange), and Call.Arguments (including secret_ref)
// restored so hard blocks, site blocklists, taint escalations, and CEL Deny
// rules still evaluate on the exact same classified request as
// authorizeAndAudit and fail closed. It never overrides PolicyOutcomeDeny or
// errors. Only when inner.Decide returns PolicyOutcomeAsk and ctx carries an
// unconsumed grant matching (AccountID, BotID, ConversationID, RunID, Origin,
// Tool, Site, Target) does it consume the grant and upgrade that approved Ask
// to PolicyOutcomeAllow (covering one-time UseCredential approvals without a
// persistent GrantedOnKindCard rule, CEL Ask rules evaluated ahead of Mode,
// and tainted runs wired with WithTaintChecker / taint.Guard).
func WrapVaultPolicy(inner ports.Policy) ports.Policy {
	if inner == nil {
		return nil
	}
	if _, ok := inner.(*vaultPolicyWrapper); ok {
		return inner
	}
	return &vaultPolicyWrapper{inner: inner}
}

func (w *vaultPolicyWrapper) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	if w == nil || w.inner == nil {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    req.Kind,
			Reason:  "policy_unavailable",
		}, ErrPolicyDenied
	}

	grant := vaultApprovedAskFromContext(ctx)
	matched := grant != nil && grant.matches(req)
	claimed := matched && grant.used.CompareAndSwap(false, true)

	evalReq := req
	if grant != nil {
		// Restore the caller's original Mode, Tainted, ActionKind, and
		// Call.Arguments (secret_ref / credential_id) whenever a SecretTyper
		// grant is attached (even if already consumed or mismatched) so hard
		// blocks, taint escalations, and CEL Deny rules (including rules on
		// action.kind == "credential_change") evaluate on the exact same
		// classified request as authorizeAndAudit, and replays cannot downgrade
		// ActionKind or inherit the PolicyModeFull fallback.
		if grant.origMode != "" {
			evalReq.Mode = grant.origMode
		}
		if grant.origTainted {
			evalReq.Tainted = true
		}
		if !evalReq.Kind.AlwaysAsks() || grant.origKind.AlwaysAsks() {
			evalReq.Kind = vaultActionKind(grant.origKind)
		}
		if len(evalReq.Call.Arguments) == 0 && len(grant.origCallArgs) > 0 {
			evalReq.Call.Arguments = append(json.RawMessage(nil), grant.origCallArgs...)
		}
	} else if meta := vaultCallMetaFromContext(ctx); meta != nil && meta.matches(req) {
		if !evalReq.Kind.AlwaysAsks() || meta.kind.AlwaysAsks() {
			evalReq.Kind = vaultActionKind(meta.kind)
		}
		if len(evalReq.Call.Arguments) == 0 && len(meta.callArgs) > 0 {
			evalReq.Call.Arguments = append(json.RawMessage(nil), meta.callArgs...)
		}
	}

	dec, err := w.inner.Decide(ctx, evalReq)
	if err != nil {
		return dec, err
	}
	if dec.Outcome == ports.PolicyOutcomeAsk && claimed {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAllow,
			Kind:    dec.Kind,
			RuleID:  dec.RuleID,
			Reason:  "gated_ask_approved",
			Step:    dec.Step,
		}, nil
	}
	return dec, nil
}

func buildVaultPolicyContext(target Target, askApproved bool, kind ports.ActionKind) vault.PolicyContext {
	mode := target.Mode
	tainted := target.Tainted
	if askApproved {
		// Fallback for callers that did not wrap the vault's policy with
		// WrapVaultPolicy: clear ask-mode/taint escalation on PolicyContext
		// after authorizeAndAudit already enforced the unmodified request and
		// verified Target.Gated == true. WrapVaultPolicy restores the original
		// Mode, Tainted, Kind, and Call.Arguments before invoking inner.Decide.
		mode = ports.PolicyModeFull
		tainted = false
	} else if mode == "" {
		mode = ports.PolicyModeAsk
	}
	return vault.PolicyContext{
		ConversationID: strings.TrimSpace(target.ConversationID),
		RunID:          strings.TrimSpace(target.RunID),
		Origin:         strings.TrimSpace(target.Origin),
		Mode:           mode,
		Tainted:        tainted,
		Kind:           vaultActionKind(kind),
	}
}

func buildVaultContext(ctx context.Context, acct string, target Target, tool, activeURL string, askApproved bool, kind ports.ActionKind, callArgs json.RawMessage) context.Context {
	vaultCtx := vault.WithRunID(ports.WithAccount(ctx, acct), target.RunID)
	vaultCtx = vault.WithActor(vaultCtx, firstNonEmpty(target.Actor, actorForBot(target.BotID)))
	vaultCtx = vault.WithPolicyContext(vaultCtx, buildVaultPolicyContext(target, askApproved, kind))
	vaultCtx = withVaultCallMeta(vaultCtx, acct, target, tool, activeURL, kind, callArgs)
	if askApproved {
		vaultCtx = withVaultApprovedAsk(vaultCtx, acct, target, tool, activeURL, kind, callArgs)
	}
	return vaultCtx
}

func (s *SecretTyper) resolveNamedFromVault(
	ctx context.Context,
	vl ports.CredentialVault,
	acct string,
	target Target,
	activeURL string,
	spec secretRefSpec,
	askApproved bool,
	decKind ports.ActionKind,
	polArgs json.RawMessage,
) ([]byte, []string, error) {
	vaultCtx := buildVaultContext(ctx, acct, target, ToolBrowserType, activeURL, askApproved, decKind, polArgs)
	resolved, err := vl.ResolveForAction(vaultCtx, ports.ResolveCredentialRequest{
		CredentialName: spec.name,
		BotID:          strings.TrimSpace(target.BotID),
		Tool:           ToolBrowserType,
		Origin:         activeURL,
	})
	if err != nil {
		return nil, nil, err
	}
	s.registerPayloadSecrets(spec.name, resolved.Payload)
	defer clearPayloadMap(resolved.Payload)

	if spec.field != "" {
		if v, ok := resolved.Payload[spec.field]; ok && v != "" {
			return []byte(v), resolved.Meta.SitePatterns, nil
		}
		return nil, nil, &UnknownSecretError{Code: UnknownSecretCode, SecretName: spec.name}
	}
	for _, pref := range []string{"password", "secret", "api_token", "token", "value", "username"} {
		if v, ok := resolved.Payload[pref]; ok && v != "" {
			return []byte(v), resolved.Meta.SitePatterns, nil
		}
	}
	if len(resolved.Payload) == 1 {
		for _, v := range resolved.Payload {
			if v != "" {
				return []byte(v), resolved.Meta.SitePatterns, nil
			}
		}
	}
	return nil, nil, &UnknownSecretError{Code: UnknownSecretCode, SecretName: spec.name}
}

func (s *SecretTyper) extractCredentialField(resolved ports.ResolvedCredential, field CredentialField) ([]byte, error) {
	switch field {
	case CredentialFieldUsername:
		if v := resolved.Payload["username"]; v != "" {
			return []byte(v), nil
		}
		if resolved.Meta.UsernameHint != nil && strings.TrimSpace(*resolved.Meta.UsernameHint) != "" {
			return []byte(strings.TrimSpace(*resolved.Meta.UsernameHint)), nil
		}
		return nil, fmt.Errorf("%w: credential %s has no username field", ports.ErrNotFound, resolved.Meta.ID)

	case CredentialFieldPassword:
		if v := resolved.Payload["password"]; v != "" {
			return []byte(v), nil
		}
		if resolved.Meta.Kind == ports.CredentialKindPassword {
			if v := resolved.Payload["secret"]; v != "" {
				return []byte(v), nil
			}
		}
		return nil, fmt.Errorf("%w: credential %s has no password field", ports.ErrNotFound, resolved.Meta.ID)

	case CredentialFieldTOTP:
		return computeTOTPFromPayload(resolved, s.now())

	default:
		return nil, fmt.Errorf("%w: unsupported credential field %q", ports.ErrInvalidInput, field)
	}
}

func computeTOTPFromPayload(resolved ports.ResolvedCredential, at time.Time) ([]byte, error) {
	opts := mfa.TOTPOptions{
		Algorithm: mfa.TOTPAlgorithmSHA1,
		Digits:    mfa.DefaultTOTPDigits,
		PeriodSec: mfa.DefaultTOTPPeriodSec,
	}

	raw := firstNonEmpty(
		resolved.Payload["totp_uri"],
		resolved.Payload["otpauth_uri"],
		resolved.Payload["totp_seed"],
		resolved.Payload["totp_secret"],
		resolved.Payload["seed"],
	)
	if raw == "" && resolved.Meta.Kind == ports.CredentialKindTOTPSeed {
		raw = strings.TrimSpace(resolved.Payload["secret"])
	}
	if raw == "" {
		return nil, fmt.Errorf("%w: credential %s has no totp_seed or totp_uri field", ports.ErrNotFound, resolved.Meta.ID)
	}

	seed := raw
	if strings.HasPrefix(strings.ToLower(raw), "otpauth://") {
		u, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(u.Scheme, "otpauth") || !strings.EqualFold(u.Host, "totp") {
			return nil, fmt.Errorf("%w: invalid otpauth totp URI", ports.ErrInvalidInput)
		}
		q := u.Query()
		seed = strings.TrimSpace(q.Get("secret"))
		if seed == "" {
			return nil, fmt.Errorf("%w: otpauth URI missing secret parameter", ports.ErrInvalidInput)
		}
		if alg := strings.TrimSpace(q.Get("algorithm")); alg != "" {
			opts.Algorithm = mfa.TOTPAlgorithm(strings.ToUpper(alg))
		}
		if dStr := strings.TrimSpace(q.Get("digits")); dStr != "" {
			d, convErr := strconv.Atoi(dStr)
			if convErr != nil {
				return nil, fmt.Errorf("%w: invalid otpauth digits", ports.ErrInvalidInput)
			}
			opts.Digits = d
		}
		if pStr := strings.TrimSpace(q.Get("period")); pStr != "" {
			p, convErr := strconv.ParseInt(pStr, 10, 64)
			if convErr != nil {
				return nil, fmt.Errorf("%w: invalid otpauth period", ports.ErrInvalidInput)
			}
			opts.PeriodSec = p
		}
	}

	if alg := strings.TrimSpace(resolved.Payload["totp_algorithm"]); alg != "" {
		opts.Algorithm = mfa.TOTPAlgorithm(strings.ToUpper(alg))
	}
	if dStr := strings.TrimSpace(resolved.Payload["totp_digits"]); dStr != "" {
		d, convErr := strconv.Atoi(dStr)
		if convErr != nil {
			return nil, fmt.Errorf("%w: invalid totp_digits", ports.ErrInvalidInput)
		}
		opts.Digits = d
	}
	if pStr := strings.TrimSpace(resolved.Payload["totp_period"]); pStr != "" {
		p, convErr := strconv.ParseInt(pStr, 10, 64)
		if convErr != nil {
			return nil, fmt.Errorf("%w: invalid totp_period", ports.ErrInvalidInput)
		}
		opts.PeriodSec = p
	}

	switch opts.Algorithm {
	case mfa.TOTPAlgorithmSHA1, mfa.TOTPAlgorithmSHA256, mfa.TOTPAlgorithmSHA512:
	default:
		return nil, fmt.Errorf("%w: unsupported TOTP algorithm %q", ports.ErrInvalidInput, opts.Algorithm)
	}
	if opts.Digits != 6 && opts.Digits != 8 {
		return nil, fmt.Errorf("%w: TOTP digits must be 6 or 8", ports.ErrInvalidInput)
	}
	if opts.PeriodSec < 15 || opts.PeriodSec > 120 {
		return nil, fmt.Errorf("%w: TOTP period must be between 15 and 120 seconds", ports.ErrInvalidInput)
	}

	seedBytes := []byte(seed)
	defer zeroBytes(seedBytes)
	codeBuf, _, err := mfa.ComputeTOTPBase32(string(seedBytes), at, opts)
	if err != nil {
		return nil, err
	}
	return codeBuf, nil
}

func (s *SecretTyper) verifyActiveOrigin(
	ctx context.Context,
	target Target,
	expectedOrigin string,
	redirectChain []string,
	requireHTTPS bool,
	sitePatterns []string,
) (activeURL, safeOrigin string, err error) {
	liveURL, err := activeTabURL(ctx, target.Session)
	if err != nil {
		return "", "", err
	}
	if err := checkSite(liveURL, target.CurrentURL); err != nil {
		return "", vault.SanitizeOriginForAudit(liveURL), err
	}
	orig, origErr := vault.CanonicalOrigin(liveURL)
	if origErr != nil {
		return "", "", fmt.Errorf("%w: %v", ErrOriginNotAllowed, origErr)
	}
	safeOrigin = orig

	if err := crossCheckCurrentURL(liveURL, target.CurrentURL); err != nil {
		return "", safeOrigin, err
	}

	if requireHTTPS {
		u, parseErr := url.Parse(liveURL)
		if parseErr != nil || !strings.EqualFold(u.Scheme, "https") {
			return "", safeOrigin, fmt.Errorf("%w: https scheme required for credential typing", ErrOriginNotAllowed)
		}
	}

	if exp := firstNonEmpty(strings.TrimSpace(expectedOrigin), strings.TrimSpace(target.ExpectedOrigin)); exp != "" {
		expOrig, expErr := vault.CanonicalOrigin(exp)
		if expErr != nil || expOrig != orig {
			return "", safeOrigin, fmt.Errorf("%w: active origin %s does not match expected origin %s", ErrOriginNotAllowed, safeOrigin, exp)
		}
	}

	chain := redirectChain
	if len(chain) == 0 && len(target.RedirectChain) > 0 {
		chain = target.RedirectChain
	}
	if len(chain) > 0 {
		if err := checkSite(chain...); err != nil {
			return "", safeOrigin, err
		}
		initOrig, initErr := vault.CanonicalOrigin(chain[0])
		if initErr != nil {
			return "", safeOrigin, fmt.Errorf("%w: invalid redirect chain initial origin", ErrOriginNotAllowed)
		}
		hopPatterns := []string{initOrig + "/*"}
		for i := 0; i < len(chain)-1; i++ {
			if err := vault.VerifyRedirect(chain[i], chain[i+1], hopPatterns); err != nil {
				return "", safeOrigin, fmt.Errorf("%w: %v", ErrOriginNotAllowed, err)
			}
		}
		lastOrig, lastErr := vault.CanonicalOrigin(chain[len(chain)-1])
		if lastErr != nil || lastOrig != orig {
			return "", safeOrigin, fmt.Errorf("%w: redirect chain final origin does not match active page", ErrOriginNotAllowed)
		}
		if len(sitePatterns) > 0 {
			if err := vault.VerifyOriginChain(chain, sitePatterns); err != nil {
				return "", safeOrigin, fmt.Errorf("%w: %v", ErrOriginNotAllowed, err)
			}
		}
	}

	if len(sitePatterns) > 0 && !vault.MatchAnyOriginStrict(liveURL, sitePatterns) {
		return "", safeOrigin, fmt.Errorf("%w: active origin %s does not match allowed site_patterns", ErrOriginNotAllowed, safeOrigin)
	}

	return liveURL, safeOrigin, nil
}

func (s *SecretTyper) authorizeAndAudit(
	ctx context.Context,
	acct string,
	target Target,
	toolName string,
	callArgs json.RawMessage,
	activeURL string,
	safeOrigin string,
	extraMeta map[string]string,
) (string, bool, ports.ActionKind, error) {
	pol := s.getPolicy()
	if pol == nil {
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "policy_unavailable", slog.String("op", toolName))
		return "", false, "", ErrPolicyDenied
	}
	aud := s.getAudit()
	if aud == nil {
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "audit_unavailable", slog.String("op", toolName))
		return "", false, "", ErrAuditUnavailable
	}

	backendKind := resolveBackendKind("", target)
	tier := target.Tier
	if tier == "" {
		tier = backendKind.DefaultTier()
	}
	mode := target.Mode
	if mode == "" {
		mode = ports.PolicyModeAsk
	}

	meta := map[string]string{
		"browser_backend": string(backendKind),
		"browser_tier":    string(tier),
		"routing_mode":    string(target.RoutingMode),
	}
	for k, v := range extraMeta {
		if strings.TrimSpace(v) != "" {
			meta[k] = v
		}
	}

	polTarget := firstNonEmpty(vault.SanitizeOriginForAudit(activeURL), safeOrigin)
	polReq := ports.PolicyRequest{
		AccountID:      acct,
		BotID:          strings.TrimSpace(target.BotID),
		ConversationID: strings.TrimSpace(target.ConversationID),
		RunID:          strings.TrimSpace(target.RunID),
		Origin:         strings.TrimSpace(target.Origin),
		Mode:           mode,
		Tainted:        target.Tainted,
		Call: ports.ToolCall{
			ID:        target.CallID,
			Name:      toolName,
			Arguments: callArgs,
		},
		Kind:         ports.ActionKindChange,
		Site:         canonicalHost(activeURL),
		Target:       polTarget,
		ReadOnlyHint: false,
		Metadata:     meta,
	}

	dec, polErr := pol.Decide(ctx, polReq)
	if polErr != nil {
		_, _ = aud.Record(ctx, AuditEntry{
			AccountID:      acct,
			BotID:          target.BotID,
			RunID:          target.RunID,
			Actor:          firstNonEmpty(target.Actor, actorForBot(target.BotID)),
			Action:         toolName,
			Kind:           ports.ActionKindChange,
			Target:         safeOrigin,
			Outcome:        "deny",
			BrowserBackend: string(backendKind),
			BrowserTier:    string(tier),
			RoutingMode:    string(target.RoutingMode),
			At:             s.now(),
		})
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "policy_error", slog.String("op", toolName))
		return "", false, "", fmt.Errorf("%w: %v", ErrPolicyDenied, s.scrubError(polErr, "", nil))
	}

	auditID, auditErr := aud.Record(ctx, AuditEntry{
		AccountID:      acct,
		BotID:          target.BotID,
		RunID:          target.RunID,
		Actor:          firstNonEmpty(target.Actor, actorForBot(target.BotID)),
		Action:         toolName,
		Kind:           firstActionKind(dec.Kind, ports.ActionKindChange),
		Target:         safeOrigin,
		RuleID:         dec.RuleID,
		Outcome:        string(dec.Outcome),
		BrowserBackend: string(backendKind),
		BrowserTier:    string(tier),
		RoutingMode:    string(target.RoutingMode),
		At:             s.now(),
	})
	if auditErr != nil {
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "audit_failed", slog.String("op", toolName))
		if !errors.Is(auditErr, ErrAuditUnavailable) {
			return "", false, "", fmt.Errorf("%w: %v", ErrAuditUnavailable, auditErr)
		}
		return "", false, "", auditErr
	}

	switch dec.Outcome {
	case ports.PolicyOutcomeAllow:
		return auditID, false, dec.Kind, nil
	case ports.PolicyOutcomeAsk:
		if target.Gated {
			return auditID, true, dec.Kind, nil
		}
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "policy_ask", slog.String("op", toolName))
		return "", false, "", &ApprovalRequiredError{
			Action: toolName,
			Kind:   dec.Kind,
			Reason: dec.Reason,
			RuleID: dec.RuleID,
		}
	default:
		s.logOutcome(ctx, acct, target.BotID, target.RunID, "policy_denied", slog.String("op", toolName))
		return "", false, "", fmt.Errorf("%w: %s", ErrPolicyDenied, s.scrub(dec.Reason))
	}
}

func (s *SecretTyper) recordDenyAudit(ctx context.Context, acct string, target Target, action, safeOrigin, outcome string) error {
	aud := s.getAudit()
	if aud == nil {
		return ErrAuditUnavailable
	}
	backendKind := resolveBackendKind("", target)
	_, err := aud.Record(ctx, AuditEntry{
		AccountID:      acct,
		BotID:          target.BotID,
		RunID:          target.RunID,
		Actor:          firstNonEmpty(target.Actor, actorForBot(target.BotID)),
		Action:         action,
		Kind:           ports.ActionKindChange,
		Target:         safeOrigin,
		Outcome:        outcome,
		BrowserBackend: string(backendKind),
		BrowserTier:    string(backendKind.DefaultTier()),
		RoutingMode:    string(target.RoutingMode),
		At:             s.now(),
	})
	return err
}

func (s *SecretTyper) emitCredentialUsedEvent(
	ctx context.Context,
	acct string,
	target Target,
	meta ports.CredentialMeta,
	field CredentialField,
	safeOrigin string,
	auditID string,
) {
	ev := gen.CredentialUsedEvent{
		CredentialID: meta.ID,
		Name:         meta.Name,
		Kind:         string(meta.Kind),
		BotID:        target.BotID,
		Tool:         ToolBrowserUseCredential,
		TargetOrigin: safeOrigin,
		Action:       ToolBrowserUseCredential + ":" + string(field),
		UsedAt:       s.now().Format(time.RFC3339Nano),
	}
	env := gen.EventEnvelope{
		Type:           ev.Type(),
		AccountID:      acct,
		DeviceID:       s.deviceID,
		Seq:            s.seq.Add(1),
		At:             s.now(),
		BotID:          target.BotID,
		ConversationID: target.ConversationID,
		RunID:          target.RunID,
	}
	if s.eventSink != nil {
		s.eventSink(ctx, SignInEvent{
			Envelope:    env,
			Event:       ev,
			BackendKind: resolveBackendKind("", target),
		})
	}
	if s.bus != nil {
		wire, err := gen.EncodeEventEnvelope(env, ev)
		if err != nil {
			return
		}
		if s.scrubber != nil {
			wire = s.scrubber.ScrubBytes(wire)
		}
		_ = s.bus.Publish(ctx, EventTopicCredentialUsed, wire)
	}
}

func (s *SecretTyper) registerPayloadSecrets(prefix string, payload map[string]string) {
	if s.scrubber == nil || len(payload) == 0 {
		return
	}
	if concrete, ok := s.scrubber.(*vault.Scrubber); ok {
		concrete.RegisterPayload(prefix, payload, nil)
		return
	}
	for k, v := range payload {
		if v != "" {
			registerNamedOrRaw(s.scrubber, prefix+":"+k, v)
		}
	}
}

func clearPayloadMap(m map[string]string) {
	for k := range m {
		delete(m, k)
	}
}

func (s *SecretTyper) scrub(in string) string {
	out := telemetry.ScrubString(in, false)
	if s.scrubber != nil {
		out = s.scrubber.ScrubString(out)
	}
	return out
}

func (s *SecretTyper) scrubError(err error, secretName string, secretBytes []byte) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if len(secretBytes) > 0 {
		val := string(secretBytes)
		repl := "[secret:redacted]"
		if strings.TrimSpace(secretName) != "" {
			repl = "[secret:" + strings.TrimSpace(secretName) + "]"
		}
		for _, variant := range []string{
			val,
			url.QueryEscape(val),
			url.PathEscape(val),
			base64.StdEncoding.EncodeToString(secretBytes),
			base64.RawStdEncoding.EncodeToString(secretBytes),
			base64.URLEncoding.EncodeToString(secretBytes),
			base64.RawURLEncoding.EncodeToString(secretBytes),
		} {
			if variant != "" {
				msg = strings.ReplaceAll(msg, variant, repl)
			}
		}
	}
	return &scrubbedErr{msg: s.scrub(msg), err: err}
}

func (s *SecretTyper) now() time.Time {
	if s.clock != nil {
		return s.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *SecretTyper) logOutcome(ctx context.Context, acct, botID, runID, outcome string, extra ...slog.Attr) {
	if s.logger == nil {
		return
	}
	attrs := make([]any, 0, 6+len(extra))
	attrs = append(attrs,
		slog.String("account_id", acct),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	s.logger.InfoContext(ctx, LogEvent, attrs...)
}
