package googlejit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// GoogleAccountsIssuer is the canonical Google production OIDC issuer.
	GoogleAccountsIssuer = "https://accounts.google.com"

	// EnvGoogleOIDCClientID holds an optional real Google OAuth 2.0 Web Client ID
	// (`*.apps.googleusercontent.com`) that reconciles the `google` provider in cloud.
	EnvGoogleOIDCClientID = "HUGO_GOOGLE_OIDC_CLIENT_ID"

	// EnvGoogleOIDCClientSecret holds the Google OAuth 2.0 Web Client Secret.
	EnvGoogleOIDCClientSecret = "HUGO_GOOGLE_OIDC_CLIENT_SECRET"

	// EnvGoogleOIDCSecretRef optionally overrides the stored `oidc_providers.secret_ref`
	// for `idp=google` (e.g. `gsm:projects/<proj>/secrets/hugo-google-oidc-client-secret/versions/latest`).
	EnvGoogleOIDCSecretRef = "HUGO_GOOGLE_OIDC_SECRET_REF"

	// GSMGoogleOIDCClientIDSecret is the GCP Secret Manager secret_id for Google OIDC client_id.
	GSMGoogleOIDCClientIDSecret = "hugo-google-oidc-client-id"

	// GSMGoogleOIDCClientSecretID is the GCP Secret Manager secret_id for Google OIDC client_secret.
	GSMGoogleOIDCClientSecretID = "hugo-google-oidc-client-secret"

	googleReconcileCooldown = 60 * time.Second
)

// IsLocalOrTestEnv reports whether env is local, test, or unset (which preserves
// local/test behavior for unit tests and local Docker Compose stacks).
func IsLocalOrTestEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "", "local", "test":
		return true
	default:
		return false
	}
}

// IsLocalOrFakeProvider reports whether a provider row points to the local fake IdP
// or a localhost/localtest.me issuer that must never be surfaced in cloud environments.
func IsLocalOrFakeProvider(idp, preset, issuer string) bool {
	if strings.EqualFold(strings.TrimSpace(idp), PresetFake) {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(preset), PresetFake) {
		return true
	}
	lowIssuer := strings.ToLower(strings.TrimSpace(issuer))
	if lowIssuer == "" {
		return false
	}
	for _, marker := range []string{
		"hugo-fakes",
		".localtest.me",
		"/fake/idp",
		"://localhost",
		"://127.0.0.1",
	} {
		if strings.Contains(lowIssuer, marker) {
			return true
		}
	}
	return false
}

// IsPlaceholderClientID reports whether clientID is empty or a known placeholder
// value that cannot complete real OIDC authentication in cloud environments.
func IsPlaceholderClientID(clientID string) bool {
	low := strings.ToLower(strings.TrimSpace(clientID))
	if low == "" {
		return true
	}
	switch low {
	case "hugo-web", "hugo-web-google", "placeholder", "changeme", "todo", "replace-me", "your-client-id", "unset", "none":
		return true
	}
	if strings.HasSuffix(low, "-placeholder.apps.googleusercontent.com") || strings.HasSuffix(low, "-placeholder") {
		return true
	}
	for _, prefix := range []string{"placeholder", "changeme", "todo", "replace-me", "your-", "fake-", "__generate"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return strings.Contains(low, "__generate")
}

// IsPlaceholderSecret reports whether secret is empty or a known local/placeholder
// value that must never activate a confidential OIDC provider in cloud environments.
func IsPlaceholderSecret(secret string) bool {
	low := strings.ToLower(strings.TrimSpace(secret))
	if low == "" {
		return true
	}
	switch low {
	case "fake-google-oidc-client-secret-local", "placeholder", "changeme", "todo", "replace-me", "your-client-secret", "unset", "none":
		return true
	}
	if strings.HasSuffix(low, "-placeholder") {
		return true
	}
	for _, prefix := range []string{"fake-", "placeholder", "changeme", "todo", "replace-me", "your-", "__generate"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return strings.Contains(low, "__generate")
}

// ResolveProviderSecret resolves secretRef via secrets without logging or returning
// secret material in errors. For `env:HUGO_GOOGLE_OIDC_CLIENT_SECRET`, when the env
// var is absent it also tries GCP Secret Manager keys (`gsm:HUGO_GOOGLE_OIDC_CLIENT_SECRET`
// and `gsm:hugo-google-oidc-client-secret`) so seeded Google OIDC rows work seamlessly
// on GKE once the secret is added to Secret Manager.
func ResolveProviderSecret(ctx context.Context, secrets ports.Secrets, secretRef string) (string, error) {
	ref := strings.TrimSpace(secretRef)
	if ref == "" {
		return "", nil
	}
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if secrets == nil {
		if parsed.Scheme == ports.SecretSchemeEnv {
			if val, ok := os.LookupEnv(parsed.Key); ok && strings.TrimSpace(val) != "" {
				return strings.TrimSpace(val), nil
			}
			return "", ports.ErrNotFound
		}
		return "", ports.ErrNotFound
	}
	val, err := secrets.Get(ctx, parsed.String())
	if err == nil && strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val), nil
	}
	if (err == nil || errors.Is(err, ports.ErrNotFound)) &&
		parsed.Scheme == ports.SecretSchemeEnv &&
		parsed.Key == EnvGoogleOIDCClientSecret {
		for _, fb := range []string{
			"gsm:" + EnvGoogleOIDCClientSecret,
			"gsm:" + GSMGoogleOIDCClientSecretID,
		} {
			if fbVal, fbErr := secrets.Get(ctx, fb); fbErr == nil && strings.TrimSpace(fbVal) != "" {
				return strings.TrimSpace(fbVal), nil
			}
		}
	}
	if err != nil {
		return "", err
	}
	return "", ports.ErrNotFound
}

// ResolveGoogleClientID looks up a real, non-placeholder Google OAuth 2.0 Web
// client_id from the process environment (`HUGO_GOOGLE_OIDC_CLIENT_ID`) first,
// then from `ports.Secrets` (`gsm:HUGO_GOOGLE_OIDC_CLIENT_ID` and
// `gsm:hugo-google-oidc-client-id`).
func ResolveGoogleClientID(
	ctx context.Context,
	lookupEnv func(string) (string, bool),
	secrets ports.Secrets,
) string {
	if lookupEnv != nil {
		if raw, ok := lookupEnv(EnvGoogleOIDCClientID); ok {
			val := strings.TrimSpace(raw)
			if !IsPlaceholderClientID(val) {
				return val
			}
		}
	}
	if secrets != nil {
		for _, ref := range []string{
			"env:" + EnvGoogleOIDCClientID,
			"gsm:" + EnvGoogleOIDCClientID,
			"gsm:" + GSMGoogleOIDCClientIDSecret,
		} {
			if raw, err := secrets.Get(ctx, ref); err == nil {
				val := strings.TrimSpace(raw)
				if !IsPlaceholderClientID(val) {
					return val
				}
			}
		}
	}
	return ""
}

// ResolveGoogleSecretRef determines the canonical secret_ref to store on the
// `google` OIDC provider in non-local/test environments.
func ResolveGoogleSecretRef(
	ctx context.Context,
	gcpProject string,
	lookupEnv func(string) (string, bool),
	secrets ports.Secrets,
) string {
	if lookupEnv != nil {
		if explicit, ok := lookupEnv(EnvGoogleOIDCSecretRef); ok {
			explicit = strings.TrimSpace(explicit)
			if explicit != "" {
				if parsed, err := ports.ParseSecretRef(explicit); err == nil {
					return parsed.String()
				}
			}
		}
		if raw, ok := lookupEnv(EnvGoogleOIDCClientSecret); ok && !IsPlaceholderSecret(raw) {
			return "env:" + EnvGoogleOIDCClientSecret
		}
	}
	if secrets != nil {
		if raw, err := secrets.Get(ctx, "env:"+EnvGoogleOIDCClientSecret); err == nil && !IsPlaceholderSecret(raw) {
			return "env:" + EnvGoogleOIDCClientSecret
		}
		proj := strings.TrimSpace(gcpProject)
		if proj != "" {
			fullRef := fmt.Sprintf("gsm:projects/%s/secrets/%s/versions/latest", proj, GSMGoogleOIDCClientSecretID)
			if raw, err := secrets.Get(ctx, fullRef); err == nil && !IsPlaceholderSecret(raw) {
				return fullRef
			}
		}
		for _, ref := range []string{
			"gsm:" + EnvGoogleOIDCClientSecret,
			"gsm:" + GSMGoogleOIDCClientSecretID,
		} {
			if raw, err := secrets.Get(ctx, ref); err == nil && !IsPlaceholderSecret(raw) {
				if proj != "" {
					return fmt.Sprintf("gsm:projects/%s/secrets/%s/versions/latest", proj, GSMGoogleOIDCClientSecretID)
				}
				return "gsm:" + GSMGoogleOIDCClientSecretID
			}
		}
	}
	return ""
}

// CloudRedirectURIs builds the canonical OIDC redirect_uris allowlist for baseURL:
// `["<baseURL>/api/v1/auth/sso/callback", "<baseURL>/"]`.
func CloudRedirectURIs(baseURL string) []string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil
	}
	origin := u.Scheme + "://" + u.Host
	return []string{
		origin + "/api/v1/auth/sso/callback",
		origin + "/",
	}
}

// ReconcileCloudGoogleProvider updates any existing `idp='google'` row in
// `oidc_providers` when running outside `local`/`test` and a real, non-placeholder
// Google OAuth 2.0 Web Client ID (`HUGO_GOOGLE_OIDC_CLIENT_ID` or GSM
// `hugo-google-oidc-client-id`) is available. It ensures:
//   - `client_id` is updated to the real Google client ID;
//   - `issuer` is set to `https://accounts.google.com` when currently empty or local/fake;
//   - `secret_ref` points at the resolvable env or GSM secret ref when available;
//   - `redirect_uris` includes `<BASE_URL>/api/v1/auth/sso/callback` and `<BASE_URL>/`.
//
// It is idempotent and returns (true, nil) if any row was modified.
func (s *Store) ReconcileCloudGoogleProvider(
	ctx context.Context,
	env, baseURL, gcpProject string,
	lookupEnv func(string) (string, bool),
	secrets ports.Secrets,
) (bool, error) {
	if s == nil || s.db == nil || IsLocalOrTestEnv(env) {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	clientID := ResolveGoogleClientID(ctx, lookupEnv, secrets)
	secretRef := ResolveGoogleSecretRef(ctx, gcpProject, lookupEnv, secrets)
	if clientID == "" && secretRef == "" {
		return false, nil
	}

	var rows []corestore.OIDCProvider
	if err := s.db.WithContext(ctx).
		Table("oidc_providers").
		Where("LOWER(idp) = ?", PresetGoogle).
		Find(&rows).Error; err != nil {
		return false, fmt.Errorf("googlejit: load google provider for cloud reconcile: %w", err)
	}
	if len(rows) == 0 {
		return false, nil
	}

	wantRedirects := CloudRedirectURIs(baseURL)
	changed := false
	for _, row := range rows {
		updates := map[string]any{}

		if clientID != "" && strings.TrimSpace(row.ClientID) != clientID {
			updates["client_id"] = clientID
		}
		if (clientID != "" || !IsPlaceholderClientID(row.ClientID)) &&
			(strings.TrimSpace(row.Issuer) == "" || IsLocalOrFakeProvider(row.IDP, PresetGoogle, row.Issuer)) {
			updates["issuer"] = GoogleAccountsIssuer
		}
		currentSecretRef := ""
		if row.SecretRef != nil {
			currentSecretRef = strings.TrimSpace(*row.SecretRef)
		}
		if secretRef != "" && currentSecretRef != secretRef {
			// Upgrade from empty or unresolvable env: ref to the active cloud ref.
			if currentSecretRef == "" || currentSecretRef == "env:"+EnvGoogleOIDCClientSecret {
				updates["secret_ref"] = secretRef
			}
		}
		if len(wantRedirects) > 0 && (clientID != "" || !IsPlaceholderClientID(row.ClientID)) {
			merged := mergeCloudRedirects(row.RedirectURIs, wantRedirects)
			if !slices.Equal([]string(row.RedirectURIs), merged) {
				encoded, err := json.Marshal(merged)
				if err != nil {
					return changed, fmt.Errorf("googlejit: encode redirect_uris: %w", err)
				}
				updates["redirect_uris"] = string(encoded)
			}
		}
		if len(updates) == 0 {
			continue
		}
		if err := s.db.WithContext(ctx).
			Table("oidc_providers").
			Where("id = ?", row.ID).
			Updates(updates).Error; err != nil {
			return changed, fmt.Errorf("googlejit: update google provider for cloud: %w", err)
		}
		changed = true
	}
	return changed, nil
}

func mergeCloudRedirects(existing []string, want []string) []string {
	out := make([]string, 0, len(want)+len(existing))
	for _, u := range want {
		if !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	for _, u := range existing {
		low := strings.ToLower(strings.TrimSpace(u))
		if low == "" || strings.Contains(low, ".localtest.me") || strings.Contains(low, "://localhost") || strings.Contains(low, "://127.0.0.1") {
			continue
		}
		if !slices.Contains(out, strings.TrimSpace(u)) {
			out = append(out, strings.TrimSpace(u))
		}
	}
	return out
}

func (s *Store) maybeReconcileCloudGoogle(ctx context.Context, env string, secrets ports.Secrets) {
	if s == nil || IsLocalOrTestEnv(env) {
		return
	}
	now := s.clock.Now()
	s.reconcileMu.Lock()
	if !s.lastReconcile.IsZero() && now.Sub(s.lastReconcile) < googleReconcileCooldown {
		s.reconcileMu.Unlock()
		return
	}
	s.lastReconcile = now
	s.reconcileMu.Unlock()

	_, _ = s.ReconcileCloudGoogleProvider(ctx, env, s.baseURL, s.gcpProject, os.LookupEnv, secrets)
}
