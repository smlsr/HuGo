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
	// for `idp=google` (e.g. `gsm:hugo-google-oidc-client-secret` or
	// `gsm:projects/<proj>/secrets/hugo-google-oidc-client-secret/versions/latest`).
	EnvGoogleOIDCSecretRef = "HUGO_GOOGLE_OIDC_SECRET_REF"

	// GSMGoogleOIDCClientIDSecret is the GCP Secret Manager secret_id for Google OIDC client_id.
	GSMGoogleOIDCClientIDSecret = "hugo-google-oidc-client-id"

	// GSMGoogleOIDCClientSecretID is the GCP Secret Manager secret_id for Google OIDC client_secret.
	GSMGoogleOIDCClientSecretID = "hugo-google-oidc-client-secret"

	// SeededGoogleOIDCProviderID is the canonical seeded `oidc_providers.id` from
	// `seed/manifests/281-google-oidc-preset.yaml`.
	SeededGoogleOIDCProviderID = "01J00000000000000000000281"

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
// `google` OIDC provider in non-local/test environments. Explicit
// `HUGO_GOOGLE_OIDC_SECRET_REF` overrides take precedence; otherwise env
// secrets return `env:HUGO_GOOGLE_OIDC_CLIENT_SECRET` and GSM secrets prefer
// the canonical short `gsm:hugo-google-oidc-client-secret` ref (while still
// supporting full `gsm:projects/<proj>/secrets/.../versions/latest` refs).
func ResolveGoogleSecretRef(
	ctx context.Context,
	gcpProject string,
	lookupEnv func(string) (string, bool),
	secrets ports.Secrets,
) string {
	if explicit := resolveExplicitGoogleSecretRef(lookupEnv); explicit != "" {
		return explicit
	}
	if lookupEnv != nil {
		if raw, ok := lookupEnv(EnvGoogleOIDCClientSecret); ok && !IsPlaceholderSecret(raw) {
			return "env:" + EnvGoogleOIDCClientSecret
		}
	}
	if secrets != nil {
		if raw, err := secrets.Get(ctx, "env:"+EnvGoogleOIDCClientSecret); err == nil && !IsPlaceholderSecret(raw) {
			return "env:" + EnvGoogleOIDCClientSecret
		}
		shortRef := "gsm:" + GSMGoogleOIDCClientSecretID
		if raw, err := secrets.Get(ctx, shortRef); err == nil && !IsPlaceholderSecret(raw) {
			return shortRef
		}
		envNameRef := "gsm:" + EnvGoogleOIDCClientSecret
		if raw, err := secrets.Get(ctx, envNameRef); err == nil && !IsPlaceholderSecret(raw) {
			return envNameRef
		}
		if proj := strings.TrimSpace(gcpProject); proj != "" {
			fullRef := fmt.Sprintf("gsm:projects/%s/secrets/%s/versions/latest", proj, GSMGoogleOIDCClientSecretID)
			if raw, err := secrets.Get(ctx, fullRef); err == nil && !IsPlaceholderSecret(raw) {
				return fullRef
			}
		}
	}
	return ""
}

func resolveExplicitGoogleSecretRef(lookupEnv func(string) (string, bool)) string {
	if lookupEnv == nil {
		return ""
	}
	raw, ok := lookupEnv(EnvGoogleOIDCSecretRef)
	if !ok {
		return ""
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := ports.ParseSecretRef(trimmed)
	if err != nil {
		return ""
	}
	return parsed.String()
}

func resolveReconcileSecret(
	ctx context.Context,
	lookupEnv func(string) (string, bool),
	secrets ports.Secrets,
	secretRef string,
) (string, error) {
	ref := strings.TrimSpace(secretRef)
	if ref == "" {
		return "", ports.ErrNotFound
	}
	if parsed, err := ports.ParseSecretRef(ref); err == nil && parsed.Scheme == ports.SecretSchemeEnv && lookupEnv != nil {
		if val, ok := lookupEnv(parsed.Key); ok && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val), nil
		}
	}
	return ResolveProviderSecret(ctx, secrets, ref)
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
	explicitSecretRef := resolveExplicitGoogleSecretRef(lookupEnv)
	secretRef := ResolveGoogleSecretRef(ctx, gcpProject, lookupEnv, secrets)

	var rows []corestore.OIDCProvider
	if err := s.db.WithContext(ctx).
		Table("oidc_providers").
		Where("LOWER(idp) = ?", PresetGoogle).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return false, fmt.Errorf("googlejit: load google provider for cloud reconcile: %w", err)
	}
	if len(rows) == 0 {
		return false, nil
	}

	// Process the canonical seeded Google provider first so at most one row is
	// auto-enabled if multiple unconfigured `idp='google'` rows exist.
	slices.SortStableFunc(rows, func(a, b corestore.OIDCProvider) int {
		aCanon := strings.TrimSpace(a.ID) == SeededGoogleOIDCProviderID
		bCanon := strings.TrimSpace(b.ID) == SeededGoogleOIDCProviderID
		if aCanon != bCanon {
			if aCanon {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	enabledCount := 0
	for _, r := range rows {
		if r.Enabled {
			enabledCount++
		}
	}

	wantRedirects := CloudRedirectURIs(baseURL)
	changed := false
	for _, row := range rows {
		wasPlaceholderClientID := IsPlaceholderClientID(row.ClientID)
		wasLocalIssuer := strings.TrimSpace(row.Issuer) == "" || IsLocalOrFakeProvider(row.IDP, PresetGoogle, row.Issuer)
		unactivatedSeedRow := wasPlaceholderClientID || wasLocalIssuer

		effectiveClientID := strings.TrimSpace(row.ClientID)
		if clientID != "" {
			effectiveClientID = clientID
		}
		currentSecretRef := ""
		if row.SecretRef != nil {
			currentSecretRef = strings.TrimSpace(*row.SecretRef)
		}
		effectiveSecretRef := currentSecretRef
		switch {
		case explicitSecretRef != "" && currentSecretRef != explicitSecretRef:
			effectiveSecretRef = explicitSecretRef
		case secretRef != "" && currentSecretRef != secretRef:
			shouldUpgrade := currentSecretRef == "" || currentSecretRef == "env:"+EnvGoogleOIDCClientSecret
			if !shouldUpgrade {
				curVal, curErr := resolveReconcileSecret(ctx, lookupEnv, secrets, currentSecretRef)
				if curErr != nil || IsPlaceholderSecret(curVal) {
					shouldUpgrade = true
				}
			}
			if shouldUpgrade {
				effectiveSecretRef = secretRef
			}
		}

		canEnable := false
		if !IsPlaceholderClientID(effectiveClientID) && effectiveSecretRef != "" {
			if resolved, rErr := resolveReconcileSecret(ctx, lookupEnv, secrets, effectiveSecretRef); rErr == nil && !IsPlaceholderSecret(resolved) {
				canEnable = true
			}
		}

		updates := map[string]any{}

		// Atomic activation gate for unactivated seed rows: when either client_id
		// or client_secret is missing/placeholder/unresolvable (`!canEnable`),
		// leave the seed placeholder client_id/issuer/secret_ref intact (only
		// ensuring `enabled = false` if currently enabled) so a partial reconcile
		// or transient GSM failure never strands the row permanently disabled.
		if unactivatedSeedRow && !canEnable {
			if row.Enabled {
				updates["enabled"] = false
				enabledCount--
			}
		} else {
			if effectiveClientID != strings.TrimSpace(row.ClientID) && !IsPlaceholderClientID(effectiveClientID) {
				updates["client_id"] = effectiveClientID
			}
			if !IsPlaceholderClientID(effectiveClientID) && wasLocalIssuer {
				updates["issuer"] = GoogleAccountsIssuer
			}
			if effectiveSecretRef != currentSecretRef {
				updates["secret_ref"] = effectiveSecretRef
			}
			if len(wantRedirects) > 0 && !IsPlaceholderClientID(effectiveClientID) {
				merged := mergeCloudRedirects(row.RedirectURIs, wantRedirects)
				if !slices.Equal([]string(row.RedirectURIs), merged) {
					encoded, err := json.Marshal(merged)
					if err != nil {
						return changed, fmt.Errorf("googlejit: encode redirect_uris: %w", err)
					}
					updates["redirect_uris"] = string(encoded)
				}
			}
			// Auto-enable ONLY when transitioning an unactivated seed row to real
			// credentials (`unactivatedSeedRow && canEnable`) and no google row is
			// currently enabled (`enabledCount == 0`). Once activated, an operator's
			// intentional `enabled = false` is permanently respected even across
			// subsequent secret_ref or client_id rotations.
			if unactivatedSeedRow && canEnable && !row.Enabled && enabledCount == 0 {
				var otherActiveCount int64
				if countErr := s.db.WithContext(ctx).
					Table("oidc_providers").
					Where("account_id = ? AND enabled = ? AND id <> ?", row.AccountID, true, row.ID).
					Count(&otherActiveCount).Error; countErr != nil {
					return changed, fmt.Errorf("googlejit: check active sibling providers: %w", countErr)
				}
				if otherActiveCount == 0 {
					updates["enabled"] = true
					enabledCount++
				}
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
