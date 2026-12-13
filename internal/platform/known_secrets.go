package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ExternalSecretSource identifies where an externally supplied secret was
// detected during metadata-only probing (never returning plaintext values).
type ExternalSecretSource string

const (
	ExternalSecretSourceGSM  ExternalSecretSource = "gsm"
	ExternalSecretSourceEnv  ExternalSecretSource = "env"
	ExternalSecretSourceNone ExternalSecretSource = "none"

	externalProbeTimeout = 2 * time.Second
)

// ExternalSecretStatus reports non-secret presence metadata for one known HuGo
// platform secret key (CR-023). Plaintext secret material is never retained.
type ExternalSecretStatus struct {
	Key        string
	Configured bool
	Source     ExternalSecretSource
	SecretRef  string
}

// KnownSecretSpec pairs a canonical environment key with its default Google
// Cloud Secret Manager secret_id from scripts/secrets/manifest.yaml.
type KnownSecretSpec struct {
	Key             string
	DefaultSecretID string
}

// KnownPlatformSecretSpecs enumerates the canonical operator-manageable HuGo
// secrets surfaced in S41 Platform Secrets (CR-023) in deterministic order.
var KnownPlatformSecretSpecs = []KnownSecretSpec{
	// Authentication & OIDC
	{Key: "HUGO_GOOGLE_OIDC_CLIENT_ID", DefaultSecretID: "hugo-google-oidc-client-id"},
	{Key: "HUGO_GOOGLE_OIDC_CLIENT_SECRET", DefaultSecretID: "hugo-google-oidc-client-secret"},
	{Key: "HUGO_BOOTSTRAP_ADMIN_PASSWORD", DefaultSecretID: "hugo-bootstrap-admin-password"},
	// AI & Bifrost Routing
	{Key: "GEMINI_API_KEY", DefaultSecretID: "hugo-gemini-api-key"},
	{Key: "XAI_API_KEY", DefaultSecretID: "hugo-xai-api-key"},
	{Key: "BIFROST_ADMIN_KEY", DefaultSecretID: "hugo-bifrost-admin-key"},
	// Cloud Stealth Browsers
	{Key: "BROWSERBASE_API_KEY", DefaultSecretID: "hugo-browserbase-api-key"},
	{Key: "BROWSERBASE_PROJECT_ID", DefaultSecretID: "hugo-browserbase-project-id"},
	{Key: "KERNEL_API_KEY", DefaultSecretID: "hugo-kernel-api-key"},
	// Companions & Sandboxes
	{Key: "FLY_API_TOKEN", DefaultSecretID: "hugo-fly-api-token"},
	{Key: "E2B_API_KEY", DefaultSecretID: "hugo-e2b-api-key"},
	// Push, Billing & Mail
	{Key: "APNS_KEY", DefaultSecretID: "hugo-apns-key"},
	{Key: "FCM_CREDENTIALS", DefaultSecretID: "hugo-fcm-credentials"},
	{Key: "WEBPUSH_VAPID_PRIVATE", DefaultSecretID: "hugo-webpush-vapid-private"},
	{Key: "BILLING_WEBHOOK_SECRET", DefaultSecretID: "hugo-billing-webhook-secret"},
	{Key: "MAIL_INBOUND_SECRET", DefaultSecretID: "hugo-mail-inbound-secret"},
	// Core Infrastructure
	{Key: "HUGO_DIRECTORY_SIGNING_KEY", DefaultSecretID: "hugo-directory-signing-key"},
	{Key: "SESSION_SIGNING_KEY", DefaultSecretID: "hugo-session-signing-key"},
	{Key: "DATABASE_URL", DefaultSecretID: "hugo-database-url"},
	{Key: "REDIS_URL", DefaultSecretID: "hugo-redis-url"},
}

// ParseSecretIDsJSON parses an optional JSON map (such as HUGO_SECRET_IDS_JSON)
// mapping canonical secret env keys to Secret Manager secret IDs.
func ParseSecretIDsJSON(raw string) map[string]string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return nil
	}
	out := make(map[string]string, len(parsed))
	for k, v := range parsed {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ResolveSecretByName unwraps an active KMS-sealed `platform_managed` secret
// by its canonical name strictly for internal platform runtime consumers
// (never exposed over HTTP APIs).
func (s *Service) ResolveSecretByName(ctx context.Context, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmtInvalidInput("secret name is required")
	}
	if s.cipher == nil {
		return "", ErrKMSUnavailable
	}
	rec, err := s.store.Secrets().GetByName(ctx, name)
	if err != nil {
		return "", err
	}
	if rec.Plane != platformadmin.PlanePlatformManaged {
		return "", ErrCrossPlaneRefused
	}
	if rec.Status != platformadmin.SecretStatusActive {
		return "", ErrAlreadyRevoked
	}
	if len(rec.Ciphertext) == 0 || len(rec.DEKWrapped) == 0 {
		return "", ports.ErrNotFound
	}
	payload, err := s.cipher.Open(ctx, PlatformVaultAADScope, rec.ID, rec.KMSKeyVersion, rec.Ciphertext, rec.DEKWrapped)
	if err != nil {
		return "", err
	}
	val := payload["value"]
	clear(payload)
	return val, nil
}

// ProbeKnownSecretStatuses inspects external secret presence (`gsm:` / `env:`)
// for every canonical known platform secret without ever returning, retaining,
// or logging plaintext secret material.
func (s *Service) ProbeKnownSecretStatuses(ctx context.Context) []ExternalSecretStatus {
	out := make([]ExternalSecretStatus, len(KnownPlatformSecretSpecs))
	for i, spec := range KnownPlatformSecretSpecs {
		out[i] = ExternalSecretStatus{
			Key:        spec.Key,
			Configured: false,
			Source:     ExternalSecretSourceNone,
		}
	}
	if s == nil || s.secrets == nil {
		return out
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, externalProbeTimeout)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(len(KnownPlatformSecretSpecs))
	for i, spec := range KnownPlatformSecretSpecs {
		go func(idx int, sp KnownSecretSpec) {
			defer wg.Done()
			out[idx] = s.probeSingleKnownSecret(probeCtx, sp)
		}(i, spec)
	}
	wg.Wait()
	return out
}

func (s *Service) probeSingleKnownSecret(ctx context.Context, spec KnownSecretSpec) ExternalSecretStatus {
	status := ExternalSecretStatus{
		Key:        spec.Key,
		Configured: false,
		Source:     ExternalSecretSourceNone,
	}
	secretID := spec.DefaultSecretID
	if override, ok := s.secretIDs[spec.Key]; ok && strings.TrimSpace(override) != "" {
		secretID = strings.TrimSpace(override)
	}

	// 1. Check GCP Secret Manager (`gsm:<secret_id>`) when configured.
	if secretID != "" {
		gsmRef := string(ports.SecretSchemeGSM) + ":" + secretID
		if strings.HasPrefix(strings.ToLower(secretID), string(ports.SecretSchemeGSM)+":") {
			gsmRef = secretID
		}
		if parsed, pErr := ports.ParseSecretRef(gsmRef); pErr == nil && parsed.Scheme == ports.SecretSchemeGSM {
			if val, err := s.secrets.Get(ctx, parsed.String()); err == nil {
				usable := isUsableExternalValue(val)
				val = ""
				_ = val
				if usable {
					status.Configured = true
					status.Source = ExternalSecretSourceGSM
					status.SecretRef = parsed.String()
					return status
				}
			}
		}
	}

	// 2. Check process/dotenv environment (`env:<KEY>`). If the env value is an
	// explicit `gsm:<id>` pointer, resolve that pointer rather than reporting
	// an unexpanded reference string as an `env` secret.
	envRef := string(ports.SecretSchemeEnv) + ":" + spec.Key
	if val, err := s.secrets.Get(ctx, envRef); err == nil {
		trimmed := strings.TrimSpace(val)
		val = ""
		_ = val
		if strings.HasPrefix(strings.ToLower(trimmed), string(ports.SecretSchemeGSM)+":") {
			if parsed, pErr := ports.ParseSecretRef(trimmed); pErr == nil && parsed.Scheme == ports.SecretSchemeGSM {
				if resolved, rErr := s.secrets.Get(ctx, parsed.String()); rErr == nil {
					usable := isUsableExternalValue(resolved)
					resolved = ""
					_ = resolved
					if usable {
						status.Configured = true
						status.Source = ExternalSecretSourceGSM
						status.SecretRef = parsed.String()
					}
				}
			}
			return status
		}
		if isUsableExternalValue(trimmed) {
			status.Configured = true
			status.Source = ExternalSecretSourceEnv
			status.SecretRef = envRef
			return status
		}
	}

	return status
}

func isUsableExternalValue(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "__GENERATE") && strings.HasSuffix(trimmed, "__") {
		return false
	}
	if strings.HasPrefix(strings.ToLower(trimmed), string(ports.SecretSchemeGSM)+":") {
		return false
	}
	return true
}

func fmtInvalidInput(msg string) error {
	return errors.Join(ports.ErrInvalidInput, errors.New("platform: "+msg))
}
