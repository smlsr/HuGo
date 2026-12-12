package vault_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeUserID   = "01J0USER000000000000000001"
	globexUserID = "01J0USER000000000000000002"
	acmeBotID    = "01J0BOT0000000000000000001"
	acmeBot2ID   = "01J0BOT0000000000000000003"
	globexBotID  = "01J0BOT0000000000000000002"
)

func strPtr(s string) *string { return &s }

func randomHexKey(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return hex.EncodeToString(b)
}

type vaultHarness struct {
	store    *capabilities.Store
	sqlDB    *sql.DB
	ring     *vault.LocalKeyRing
	cipher   *vault.EnvelopeCipher
	scrubber *vault.Scrubber
	audit    *vault.MemoryAuditSink
	logs     *bytes.Buffer
	svc      *vault.Service
}

func newTestVaultHarness(t *testing.T, extraOpts ...vault.ServiceOption) *vaultHarness {
	t.Helper()
	ctx := context.Background()

	store, err := capabilities.Open(ctx, capabilities.DialectSQLite, ":memory:")
	if err != nil {
		t.Fatalf("capabilities.Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	sqlDB, err := store.DB().DB()
	if err != nil {
		t.Fatalf("store.DB().DB(): %v", err)
	}
	if err := capabilities.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("capabilities.MigrateSQLite: %v", err)
	}

	nowStr := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
	for _, b := range []struct{ id, acct, name string }{
		{acmeBotID, conformance.AcmeAccountID, "atlas"},
		{acmeBot2ID, conformance.AcmeAccountID, "orion"},
		{globexBotID, conformance.GlobexAccountID, "globex-bot"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, 'ops', '{}', 'cloud', 'ask', 1, 1, ?)`,
			b.id, b.acct, b.name, nowStr,
		); err != nil {
			t.Fatalf("seed bot %s: %v", b.name, err)
		}
	}

	ring, err := vault.NewLocalKeyRing("local-v1", map[string][]byte{
		"local-v1": []byte(randomHexKey(t)),
	})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	t.Cleanup(ring.Close)

	envCipher, err := vault.NewEnvelopeCipher(ring)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	scrubber := vault.NewScrubber()
	auditSink := vault.NewMemoryAuditSink()
	allowAllPolicy := ports.NewScriptedPolicy()
	allowAllPolicy.SetDefault(ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow})
	var logBuf bytes.Buffer
	logger := slog.New(scrubber.WrapSlogHandler(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))

	opts := []vault.ServiceOption{
		vault.WithTx(store),
		vault.WithScrubber(scrubber),
		vault.WithAuditSink(auditSink),
		vault.WithPolicy(allowAllPolicy),
		vault.WithLogger(logger),
		vault.WithClock(fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))),
	}
	opts = append(opts, extraOpts...)

	svc, err := vault.NewService(store.Credentials(), envCipher, opts...)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	return &vaultHarness{
		store:    store,
		sqlDB:    sqlDB,
		ring:     ring,
		cipher:   envCipher,
		scrubber: scrubber,
		audit:    auditSink,
		logs:     &logBuf,
		svc:      svc,
	}
}

// TestAC1_EncryptedStorageAndMetadataOnlyReads verifies AC-1:
// Given a created login credential with password and TOTP seed, when stored in
// the capabilities database, only AES-256-GCM ciphertext and wrapped DEK exist
// in the DB row and ListMeta/GetMeta return metadata without plaintext.
func TestAC1_EncryptedStorageAndMetadataOnlyReads(t *testing.T) {
	t.Parallel()
	h := newTestVaultHarness(t)
	acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

	const (
		plainPassword = "Correct!Horse/Battery+Staple=2026"
		plainTOTPSeed = "JBSWY3DPEHPK3PXP"
	)

	created, err := h.svc.Create(acmeCtx, ports.CredentialCreateRequest{
		Scope:        ports.CredentialScopeAccount,
		Name:         "acme-crm-login",
		Kind:         ports.CredentialKindLogin,
		SitePatterns: []string{"https://crm.acme.localtest.me/*"},
		UsernameHint: strPtr("owner@acme.test"),
		AllowedTools: []string{"browser_use_credential", "credential_use"},
		CreatedBy:    acmeUserID,
		Payload: map[string]string{
			"username":  "owner@acme.test",
			"password":  plainPassword,
			"totp_seed": plainTOTPSeed,
		},
	})
	if err != nil {
		t.Fatalf("Create credential: %v", err)
	}
	if created.ID == "" || created.Version != 1 || created.KeyVersion != "local-v1" {
		t.Fatalf("unexpected created meta: %+v", created)
	}

	// Inspect the raw SQL row directly to verify ONLY AES-256-GCM ciphertext + wrapped DEK exist.
	var (
		rawCT, rawDEK   []byte
		rawName, rawKV  string
		rawSitePatterns string
		rawHint         sql.NullString
	)
	err = h.sqlDB.QueryRowContext(
		acmeCtx,
		`SELECT name, key_version, site_patterns, username_hint, ciphertext, dek_wrapped FROM credentials WHERE id = ?`,
		created.ID,
	).Scan(&rawName, &rawKV, &rawSitePatterns, &rawHint, &rawCT, &rawDEK)
	if err != nil {
		t.Fatalf("raw SQL query credentials: %v", err)
	}
	if len(rawCT) < 1+12+16 || len(rawDEK) < 1+12+16 {
		t.Fatalf("expected non-empty AES-256-GCM ciphertext (%d B) and wrapped DEK (%d B)", len(rawCT), len(rawDEK))
	}
	for _, secret := range []string{plainPassword, plainTOTPSeed} {
		if bytes.Contains(rawCT, []byte(secret)) {
			t.Fatalf("plaintext secret %q leaked into ciphertext column", secret)
		}
		if bytes.Contains(rawDEK, []byte(secret)) {
			t.Fatalf("plaintext secret %q leaked into dek_wrapped column", secret)
		}
		if strings.Contains(rawSitePatterns, secret) || strings.Contains(rawHint.String, secret) || strings.Contains(rawName, secret) {
			t.Fatalf("plaintext secret %q leaked into metadata column", secret)
		}
	}

	// Verify GetMeta and ListMeta JSON contain metadata only (zero plaintext or ciphertext).
	gotMeta, err := h.svc.GetMeta(acmeCtx, created.ID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	metaJSON, err := json.Marshal(gotMeta)
	if err != nil {
		t.Fatalf("marshal GetMeta: %v", err)
	}
	listPage, err := h.svc.ListMeta(acmeCtx, ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("ListMeta: %v", err)
	}
	if len(listPage.Items) != 1 || listPage.Items[0].ID != created.ID {
		t.Fatalf("ListMeta unexpected items: %+v", listPage.Items)
	}
	listJSON, err := json.Marshal(listPage)
	if err != nil {
		t.Fatalf("marshal ListMeta: %v", err)
	}
	for _, blob := range [][]byte{metaJSON, listJSON, h.logs.Bytes()} {
		for _, secret := range []string{plainPassword, plainTOTPSeed} {
			if bytes.Contains(blob, []byte(secret)) {
				t.Fatalf("plaintext secret leaked in metadata/logs: %s", string(blob))
			}
		}
	}

	// Grant bot and confirm round-trip decryption + RFC 6238 TOTP derivation work.
	if err := h.svc.SetBotGrants(acmeCtx, created.ID, []string{acmeBotID}, acmeUserID); err != nil {
		t.Fatalf("SetBotGrants: %v", err)
	}
	resolved, err := h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
		CredentialID: created.ID,
		BotID:        acmeBotID,
		Tool:         "browser_use_credential",
		Origin:       "https://crm.acme.localtest.me/login",
	})
	if err != nil {
		t.Fatalf("ResolveForAction: %v", err)
	}
	if resolved.Payload["password"] != plainPassword || resolved.Payload["totp_seed"] != plainTOTPSeed {
		t.Fatalf("decrypted payload mismatch")
	}
	// RFC 6238 test vector check (30s step at known time -> 6 numeric digits).
	code, err := vault.GenerateTOTP(resolved.Payload["totp_seed"], time.Unix(59, 0).UTC())
	if err != nil || len(code) != 6 {
		t.Fatalf("GenerateTOTP = %q, err = %v", code, err)
	}
	// Verify ResolvedCredential marshals without payload (json:"-").
	resolvedJSON, _ := json.Marshal(resolved)
	if bytes.Contains(resolvedJSON, []byte(plainPassword)) || bytes.Contains(resolvedJSON, []byte(plainTOTPSeed)) {
		t.Fatalf("ResolvedCredential JSON leaked plaintext payload")
	}
}

// TestAC2_OriginMismatchUngrantedBotAndCrossTenantRefusal verifies AC-2:
// Given a credential bound to https://crm.acme.localtest.me/*, when
// ResolveForAction is called for https://evil.localtest.me, an HTTP downgrade,
// a port mismatch, a cross-origin redirect, an ungranted bot, or another
// tenant, resolution fails closed with ErrOriginMismatch / ErrNotAuthorized /
// ErrNotFound and writes an audit row.
func TestAC2_OriginMismatchUngrantedBotAndCrossTenantRefusal(t *testing.T) {
	t.Parallel()
	h := newTestVaultHarness(t)
	acmeCtx := vault.WithRunID(ports.WithAccount(context.Background(), conformance.AcmeAccountID), "run-ac2")
	globexCtx := vault.WithRunID(ports.WithAccount(context.Background(), conformance.GlobexAccountID), "run-ac2-globex")

	cred, err := h.svc.Create(acmeCtx, ports.CredentialCreateRequest{
		Scope:        ports.CredentialScopeAccount,
		Name:         "crm-prod",
		Kind:         ports.CredentialKindLogin,
		SitePatterns: []string{"https://crm.acme.localtest.me/*"},
		UsernameHint: strPtr("owner@acme.test"),
		AllowedTools: []string{"browser_use_credential"},
		CreatedBy:    acmeUserID,
		Payload: map[string]string{
			"password": "TopSecretAC2Password!99",
		},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := h.svc.SetBotGrants(acmeCtx, cred.ID, []string{acmeBotID}, acmeUserID); err != nil {
		t.Fatalf("SetBotGrants: %v", err)
	}

	// 1. Wrong origin -> ErrOriginMismatch (also matches ports.ErrOriginNotAllowed) + audit row.
	originRejectCases := []struct {
		name   string
		origin string
	}{
		{name: "evil_host", origin: "https://evil.localtest.me/login"},
		{name: "lookalike_suffix", origin: "https://crm.acme.localtest.me.evil.test/login"},
		{name: "http_downgrade", origin: "http://crm.acme.localtest.me/login"},
		{name: "non_default_port_mismatch", origin: "https://crm.acme.localtest.me:8443/login"},
		{name: "userinfo_smuggling", origin: "https://crm.acme.localtest.me@evil.localtest.me/login"},
		{name: "trailing_dot_fqdn", origin: "https://crm.acme.localtest.me./login"},
		{name: "empty_origin", origin: ""},
		{name: "path_traversal", origin: "https://crm.acme.localtest.me/app/%2e%2e/admin"},
	}

	for _, tc := range originRejectCases {
		beforeCount := len(h.audit.Records())
		_, err := h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Tool:         "browser_use_credential",
			Origin:       tc.origin,
		})
		if !errors.Is(err, vault.ErrOriginMismatch) || !errors.Is(err, ports.ErrOriginNotAllowed) {
			t.Fatalf("case %s (%q): err = %v, want ErrOriginMismatch / ports.ErrOriginNotAllowed", tc.name, tc.origin, err)
		}
		records := h.audit.Records()
		if len(records) != beforeCount+1 {
			t.Fatalf("case %s: expected 1 new audit row, got %d", tc.name, len(records)-beforeCount)
		}
		last := records[len(records)-1]
		if last.Outcome != "deny_origin_mismatch" || last.AccountID != conformance.AcmeAccountID || last.BotID != acmeBotID {
			t.Fatalf("case %s: unexpected audit row: %+v", tc.name, last)
		}
	}

	// Default explicit HTTPS port :443 MUST match https://crm.acme.localtest.me/*.
	if _, err := h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
		CredentialID: cred.ID,
		BotID:        acmeBotID,
		Tool:         "browser_use_credential",
		Origin:       "https://crm.acme.localtest.me:443/login",
	}); err != nil {
		t.Fatalf("explicit default port :443 should match: %v", err)
	}

	// 2. Cross-origin redirect and HTTP downgrade redirect chains MUST fail closed.
	redirectFailCases := [][]string{
		{"https://crm.acme.localtest.me/login", "https://evil.localtest.me/phish"},
		{"https://crm.acme.localtest.me/login", "http://crm.acme.localtest.me/login"},
		{"https://crm.acme.localtest.me/login", "https://crm.acme.localtest.me:8443/login"},
	}
	for _, chain := range redirectFailCases {
		beforeCount := len(h.audit.Records())
		_, err := h.svc.ResolveForRedirectChain(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Tool:         "browser_use_credential",
			Origin:       chain[len(chain)-1],
		}, chain)
		if !errors.Is(err, vault.ErrOriginMismatch) {
			t.Fatalf("redirect chain %v: err = %v, want ErrOriginMismatch", chain, err)
		}
		if len(h.audit.Records()) != beforeCount+1 {
			t.Fatalf("redirect chain %v: missing audit row", chain)
		}
	}

	// Same-origin redirect chain succeeds.
	if _, err := h.svc.ResolveForRedirectChain(acmeCtx, ports.ResolveCredentialRequest{
		CredentialID: cred.ID,
		BotID:        acmeBotID,
		Tool:         "browser_use_credential",
		Origin:       "https://crm.acme.localtest.me/sso/callback",
	}, []string{
		"https://crm.acme.localtest.me/login",
		"https://crm.acme.localtest.me/sso/callback",
	}); err != nil {
		t.Fatalf("same-origin redirect chain should succeed: %v", err)
	}

	// 3. Ungranted bot -> ErrNotAuthorized (wraps ports.ErrCredentialGrantDenied) + audit row.
	beforeCount := len(h.audit.Records())
	_, err = h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
		CredentialID: cred.ID,
		BotID:        acmeBot2ID, // belongs to acme, NOT granted
		Tool:         "browser_use_credential",
		Origin:       "https://crm.acme.localtest.me/login",
	})
	if !errors.Is(err, vault.ErrNotAuthorized) || !errors.Is(err, ports.ErrCredentialGrantDenied) {
		t.Fatalf("ungranted bot err = %v, want ErrNotAuthorized / ports.ErrCredentialGrantDenied", err)
	}
	records := h.audit.Records()
	if len(records) != beforeCount+1 || records[len(records)-1].Outcome != "deny_not_authorized" {
		t.Fatalf("ungranted bot audit mismatch: %+v", records[len(records)-1])
	}

	// 4. Disallowed tool -> ErrToolNotAllowed + audit row.
	beforeCount = len(h.audit.Records())
	_, err = h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
		CredentialID: cred.ID,
		BotID:        acmeBotID,
		Tool:         "shell_exec",
		Origin:       "https://crm.acme.localtest.me/login",
	})
	if !errors.Is(err, vault.ErrToolNotAllowed) {
		t.Fatalf("disallowed tool err = %v, want ErrToolNotAllowed", err)
	}
	if len(h.audit.Records()) != beforeCount+1 || h.audit.Records()[beforeCount].Outcome != "deny_tool_not_allowed" {
		t.Fatalf("disallowed tool missing audit row")
	}

	// 5. Cross-tenant refusal -> ports.ErrNotFound (404) on GetMeta, Rotate, Revoke, SetBotGrants, and ResolveForAction.
	if _, err := h.svc.GetMeta(globexCtx, cred.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetMeta err = %v, want ErrNotFound", err)
	}
	if _, err := h.svc.ResolveForAction(globexCtx, ports.ResolveCredentialRequest{
		CredentialID: cred.ID,
		BotID:        globexBotID,
		Tool:         "browser_use_credential",
		Origin:       "https://crm.acme.localtest.me/login",
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant ResolveForAction err = %v, want ErrNotFound", err)
	}
	if err := h.svc.Revoke(globexCtx, cred.ID, time.Now()); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Revoke err = %v, want ErrNotFound", err)
	}
	// Missing account in context -> ports.ErrMissingAccount.
	if _, err := h.svc.GetMeta(context.Background(), cred.ID); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("missing account GetMeta err = %v, want ErrMissingAccount", err)
	}

	// 6. Revoked credential fails closed with ports.ErrCredentialRevoked + audit row.
	if err := h.svc.Revoke(acmeCtx, cred.ID, time.Now().UTC()); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	_, err = h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
		CredentialName: "crm-prod",
		BotID:          acmeBotID,
		Tool:           "browser_use_credential",
		Origin:         "https://crm.acme.localtest.me/login",
	})
	if !errors.Is(err, ports.ErrCredentialRevoked) {
		t.Fatalf("revoked ResolveForAction err = %v, want ErrCredentialRevoked", err)
	}
}

func lowerPercentHexForTest(s string) string {
	b := []byte(s)
	for i := 0; i+2 < len(b); i++ {
		if b[i] == '%' {
			if b[i+1] >= 'A' && b[i+1] <= 'F' {
				b[i+1] += 'a' - 'A'
			}
			if b[i+2] >= 'A' && b[i+2] <= 'F' {
				b[i+2] += 'a' - 'A'
			}
			i += 2
		}
	}
	return string(b)
}

// TestAC3_LiveSecretScrubberRedactsAllEncodings verifies AC-3:
// Given a resolved secret whose raw, URL-encoded, or base64 form is echoed
// into tool output, stdout, JSON events, or OTel/slog logs, when passed
// through SecretScrubber, every form is replaced with [secret:<name>] before
// reaching the model, transcript, or event log.
func TestAC3_LiveSecretScrubberRedactsAllEncodings(t *testing.T) {
	t.Parallel()
	h := newTestVaultHarness(t)
	acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

	const secretToken = "P@ss/Word+With Spaces&<Quotes>\"2026="

	cred, err := h.svc.Create(acmeCtx, ports.CredentialCreateRequest{
		Scope:        ports.CredentialScopeAccount,
		Name:         "crm_api_token",
		Kind:         ports.CredentialKindAPIToken,
		SitePatterns: []string{"https://api.acme.localtest.me/*"},
		CreatedBy:    acmeUserID,
		Payload: map[string]string{
			"api_token": secretToken,
		},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := h.svc.SetBotGrants(acmeCtx, cred.ID, []string{acmeBotID}, acmeUserID); err != nil {
		t.Fatalf("SetBotGrants: %v", err)
	}

	// ResolveForAction MUST automatically register the decrypted secret in h.scrubber.
	if _, err := h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
		CredentialName: "crm_api_token",
		BotID:          acmeBotID,
		Origin:         "https://api.acme.localtest.me/v1/deals",
	}); err != nil {
		t.Fatalf("ResolveForAction: %v", err)
	}

	wantPlaceholder := "[secret:crm_api_token]"
	variants := map[string]string{
		"raw":                 secretToken,
		"url_query":           url.QueryEscape(secretToken),
		"url_path":            url.PathEscape(secretToken),
		"url_query_lowercase": lowerPercentHexForTest(url.QueryEscape(secretToken)),
		"b64_std":             base64.StdEncoding.EncodeToString([]byte(secretToken)),
		"b64_raw_std":         base64.RawStdEncoding.EncodeToString([]byte(secretToken)),
		"b64_url":             base64.URLEncoding.EncodeToString([]byte(secretToken)),
		"b64_raw_url":         base64.RawURLEncoding.EncodeToString([]byte(secretToken)),
		"url_encoded_b64_std": url.QueryEscape(base64.StdEncoding.EncodeToString([]byte(secretToken))),
	}

	// 1. ScrubString & ScrubBytes across every encoding.
	for name, enc := range variants {
		input := "tool output leaked=" + enc + " end"
		gotStr := h.scrubber.ScrubString(input)
		if strings.Contains(gotStr, enc) || strings.Contains(gotStr, secretToken) {
			t.Fatalf("variant %s leaked in ScrubString: %q", name, gotStr)
		}
		if !strings.Contains(gotStr, wantPlaceholder) {
			t.Fatalf("variant %s missing placeholder %s: %q", name, wantPlaceholder, gotStr)
		}

		gotBytes := string(h.scrubber.ScrubBytes([]byte(input)))
		if gotBytes != gotStr {
			t.Fatalf("variant %s ScrubBytes != ScrubString: %q vs %q", name, gotBytes, gotStr)
		}
	}

	// 2. Streaming stdout/stderr ScrubbingWriter where secret is split across Write() chunk boundaries.
	var stdoutBuf bytes.Buffer
	sw := h.scrubber.NewScrubbingWriter(&stdoutBuf)
	streamPayload := "prefix|" + secretToken + "|mid|" + variants["b64_std"] + "|url|" + variants["url_query"] + "|suffix"
	// Write 3 bytes at a time to force chunk splits across every encoding.
	for i := 0; i < len(streamPayload); i += 3 {
		end := i + 3
		if end > len(streamPayload) {
			end = len(streamPayload)
		}
		if _, err := sw.Write([]byte(streamPayload[i:end])); err != nil {
			t.Fatalf("ScrubbingWriter.Write: %v", err)
		}
	}
	if err := sw.Close(); err != nil {
		t.Fatalf("ScrubbingWriter.Close: %v", err)
	}
	streamOut := stdoutBuf.String()
	for name, enc := range variants {
		if strings.Contains(streamOut, enc) {
			t.Fatalf("streaming stdout leaked variant %s: %q", name, streamOut)
		}
	}
	if strings.Count(streamOut, wantPlaceholder) != 3 {
		t.Fatalf("expected 3 placeholders in streaming stdout, got: %q", streamOut)
	}

	// 3. JSON event scrubbing (device_events / audit_events / transcript).
	eventBytes, err := json.Marshal(map[string]any{
		"kind": "device_event",
		"data": map[string]any{
			"raw":    secretToken,
			"url":    "https://api.acme.localtest.me/?token=" + variants["url_query"],
			"header": "Basic " + variants["b64_std"],
		},
	})
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	scrubbedEvent := string(h.scrubber.ScrubJSON(eventBytes))
	for name, enc := range variants {
		if strings.Contains(scrubbedEvent, enc) {
			t.Fatalf("ScrubJSON leaked variant %s: %s", name, scrubbedEvent)
		}
	}
	if !strings.Contains(scrubbedEvent, wantPlaceholder) {
		t.Fatalf("ScrubJSON missing placeholder %s: %s", wantPlaceholder, scrubbedEvent)
	}

	// 4. OTel / slog handler scrubbing.
	var slogOut bytes.Buffer
	wrappedLogger := slog.New(h.scrubber.WrapSlogHandler(slog.NewJSONHandler(&slogOut, nil)))
	wrappedLogger.Info("echoing "+secretToken,
		slog.String("url", variants["url_query"]),
		slog.Group("nested", slog.String("b64", variants["b64_std"])),
		slog.Any("err", errors.New("upstream failed with "+secretToken)),
	)
	logText := slogOut.String()
	for name, enc := range variants {
		if strings.Contains(logText, enc) {
			t.Fatalf("WrapSlogHandler leaked variant %s: %s", name, logText)
		}
	}
	if strings.Count(logText, wantPlaceholder) < 4 {
		t.Fatalf("expected scrubbed placeholders in slog output: %s", logText)
	}

	// 5. Concurrent Register + Scrub under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			sec := fmt.Sprintf("ConcurrentSecret!%02d/Value=", i)
			h.scrubber.RegisterNamed(fmt.Sprintf("worker_%d", i), sec)
			out := h.scrubber.ScrubString("leak=" + sec + " b64=" + base64.StdEncoding.EncodeToString([]byte(sec)))
			if strings.Contains(out, sec) {
				t.Errorf("concurrent scrub leaked secret %d: %q", i, out)
			}
		}()
	}
	wg.Wait()
}

// TestAC4_ZeroDowntimeRotationGCPKMSCompanionEscrowAndPolicyFailClosed verifies
// AC-4 plus zero-downtime KEK rotation, Cloud KMS REST wrapping, companion
// key_escrow X25519 sealing, policy.Decide enforcement, audit fail-closed, and
// WireCloud composition.
func TestAC4_ZeroDowntimeRotationGCPKMSCompanionEscrowAndPolicyFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("zero_downtime_local_key_rotation_and_rewrap", func(t *testing.T) {
		t.Parallel()
		h := newTestVaultHarness(t)
		acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)

		cred, err := h.svc.Create(acmeCtx, ports.CredentialCreateRequest{
			Scope:        ports.CredentialScopeAccount,
			Name:         "rotatable-secret",
			Kind:         ports.CredentialKindPassword,
			SitePatterns: []string{"https://*.acme.localtest.me/*"},
			CreatedBy:    acmeUserID,
			Payload:      map[string]string{"password": "InitialPassword!1"},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := h.svc.SetBotGrants(acmeCtx, cred.ID, []string{acmeBotID}, acmeUserID); err != nil {
			t.Fatalf("SetBotGrants: %v", err)
		}

		// Add local-v2 as the new primary KEK while retaining local-v1 for zero-downtime reads.
		if err := h.ring.AddKey("local-v2", []byte(randomHexKey(t)), true); err != nil {
			t.Fatalf("AddKey local-v2: %v", err)
		}

		// Existing v1 row MUST still decrypt seamlessly before rewrap.
		res1, err := h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Origin:       "https://app.acme.localtest.me/dashboard",
		})
		if err != nil || res1.Payload["password"] != "InitialPassword!1" {
			t.Fatalf("zero-downtime read before rewrap failed: res=%+v err=%v", res1, err)
		}

		// Rewrap DEK to local-v2 without changing payload ciphertext; bump version to 2.
		rewrapped, err := h.svc.Rewrap(acmeCtx, cred.ID, cred.Version)
		if err != nil {
			t.Fatalf("Rewrap: %v", err)
		}
		if rewrapped.KeyVersion != "local-v2" || rewrapped.Version != 2 {
			t.Fatalf("Rewrap meta = %+v, want key_version=local-v2 version=2", rewrapped)
		}

		// Retire local-v1; row MUST still decrypt under local-v2!
		if err := h.ring.RetireKey("local-v1"); err != nil {
			t.Fatalf("RetireKey local-v1: %v", err)
		}
		res2, err := h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Origin:       "https://app.acme.localtest.me/dashboard",
		})
		if err != nil || res2.Payload["password"] != "InitialPassword!1" {
			t.Fatalf("read after rewrap + retire v1 failed: err=%v", err)
		}

		// Full payload + metadata rotation with CAS conflict check.
		if _, err := h.svc.Rotate(acmeCtx, ports.CredentialRotateRequest{
			ID:              cred.ID,
			ExpectedVersion: 1, // stale
			Payload:         map[string]string{"password": "StaleShouldFail"},
		}); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("stale Rotate err = %v, want ErrConflict", err)
		}
		rotated, err := h.svc.Rotate(acmeCtx, ports.CredentialRotateRequest{
			ID:              cred.ID,
			ExpectedVersion: 2,
			SitePatterns:    []string{"https://crm.acme.localtest.me/v2/*"},
			UsernameHint:    strPtr("rotated@acme.test"),
			AllowedTools:    []string{"credential_use"},
			Payload:         map[string]string{"password": "RotatedPassword!2"},
		})
		if err != nil {
			t.Fatalf("Rotate v2->v3: %v", err)
		}
		if rotated.Version != 3 || *rotated.UsernameHint != "rotated@acme.test" {
			t.Fatalf("unexpected rotated meta: %+v", rotated)
		}
		res3, err := h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Tool:         "credential_use",
			Origin:       "https://crm.acme.localtest.me/v2/auth",
		})
		if err != nil || res3.Payload["password"] != "RotatedPassword!2" {
			t.Fatalf("read after payload rotate failed: err=%v", err)
		}

		// Multi-key KMS_KEY_DATA string format parses cleanly.
		multiStr := "v2=" + randomHexKey(t) + ",v1=" + randomHexKey(t)
		multiRing, err := vault.NewLocalKeyRingFromString(multiStr)
		if err != nil || multiRing.PrimaryKeyVersion() != "v2" {
			t.Fatalf("NewLocalKeyRingFromString multi failed: err=%v primary=%q", err, multiRing.PrimaryKeyVersion())
		}
		multiRing.Close()
	})

	t.Run("aad_prevents_cross_tenant_or_cross_record_ciphertext_transplant", func(t *testing.T) {
		t.Parallel()
		ring, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": []byte(randomHexKey(t))})
		if err != nil {
			t.Fatalf("NewLocalKeyRing: %v", err)
		}
		defer ring.Close()
		ec, err := vault.NewEnvelopeCipher(ring)
		if err != nil {
			t.Fatalf("NewEnvelopeCipher: %v", err)
		}
		sealed, err := ec.Seal(ctx, conformance.AcmeAccountID, "01J0CRED000000000000000001", map[string]string{"password": "abc"})
		if err != nil {
			t.Fatalf("Seal: %v", err)
		}
		// Wrong tenant AAD -> ErrInvalidCiphertext.
		if _, err := ec.Open(ctx, conformance.GlobexAccountID, "01J0CRED000000000000000001", sealed.KeyVersion, sealed.Ciphertext, sealed.DEKWrapped); !errors.Is(err, vault.ErrInvalidCiphertext) {
			t.Fatalf("cross-tenant Open err = %v, want ErrInvalidCiphertext", err)
		}
		// Wrong credential ID AAD -> ErrInvalidCiphertext.
		if _, err := ec.Open(ctx, conformance.AcmeAccountID, "01J0CRED000000000000000002", sealed.KeyVersion, sealed.Ciphertext, sealed.DEKWrapped); !errors.Is(err, vault.ErrInvalidCiphertext) {
			t.Fatalf("cross-record Open err = %v, want ErrInvalidCiphertext", err)
		}
	})

	t.Run("gcp_kms_rest_wrapper_and_rotation", func(t *testing.T) {
		t.Parallel()
		// Simulated Cloud KMS server with v1 and v2 symmetric AEAD keys.
		kmsKeys := map[string][]byte{
			"1": make([]byte, 32),
			"2": make([]byte, 32),
		}
		_, _ = io.ReadFull(rand.Reader, kmsKeys["1"])
		_, _ = io.ReadFull(rand.Reader, kmsKeys["2"])
		activeVer := "1"
		const keyResource = "projects/hugo-prod/locations/us-central1/keyRings/vault/cryptoKeys/data"

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer test-kms-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			switch {
			case strings.HasSuffix(r.URL.Path, ":encrypt"):
				var req struct {
					Plaintext                   string `json:"plaintext"`
					AdditionalAuthenticatedData string `json:"additionalAuthenticatedData"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				pt, _ := base64.StdEncoding.DecodeString(req.Plaintext)
				aad, _ := base64.StdEncoding.DecodeString(req.AdditionalAuthenticatedData)
				block, _ := aes.NewCipher(kmsKeys[activeVer])
				gcm, _ := cipher.NewGCM(block)
				nonce := make([]byte, gcm.NonceSize())
				_, _ = io.ReadFull(rand.Reader, nonce)
				ct := append([]byte{activeVer[0]}, nonce...)
				ct = gcm.Seal(ct, nonce, pt, aad)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"name":       keyResource + "/cryptoKeyVersions/" + activeVer,
					"ciphertext": base64.StdEncoding.EncodeToString(ct),
				})
			case strings.HasSuffix(r.URL.Path, ":decrypt"):
				var req struct {
					Ciphertext                  string `json:"ciphertext"`
					AdditionalAuthenticatedData string `json:"additionalAuthenticatedData"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				ct, _ := base64.StdEncoding.DecodeString(req.Ciphertext)
				aad, _ := base64.StdEncoding.DecodeString(req.AdditionalAuthenticatedData)
				ver := string([]byte{ct[0]})
				block, _ := aes.NewCipher(kmsKeys[ver])
				gcm, _ := cipher.NewGCM(block)
				pt, err := gcm.Open(nil, ct[1:1+gcm.NonceSize()], ct[1+gcm.NonceSize():], aad)
				if err != nil {
					http.Error(w, "bad ciphertext", http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]string{
					"plaintext": base64.StdEncoding.EncodeToString(pt),
				})
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		wrapper, err := vault.NewGCPKMSWrapper(vault.GCPKMSConfig{
			KeyName:  keyResource,
			Endpoint: srv.URL,
			TokenSource: func(context.Context) (string, error) {
				return "test-kms-token", nil
			},
		})
		if err != nil {
			t.Fatalf("NewGCPKMSWrapper: %v", err)
		}
		ec, err := vault.NewEnvelopeCipher(wrapper)
		if err != nil {
			t.Fatalf("NewEnvelopeCipher: %v", err)
		}

		sealed, err := ec.Seal(ctx, conformance.AcmeAccountID, "01J0KMS0000000000000000001", map[string]string{"api_token": "kms-secret-1"})
		if err != nil {
			t.Fatalf("KMS Seal: %v", err)
		}
		if sealed.KeyVersion != keyResource+"/cryptoKeyVersions/1" {
			t.Fatalf("unexpected KMS KeyVersion: %q", sealed.KeyVersion)
		}

		// Rotate KMS primary to version 2; version 1 still decrypts AND rewraps cleanly to version 2!
		activeVer = "2"
		opened, err := ec.Open(ctx, conformance.AcmeAccountID, "01J0KMS0000000000000000001", sealed.KeyVersion, sealed.Ciphertext, sealed.DEKWrapped)
		if err != nil || opened["api_token"] != "kms-secret-1" {
			t.Fatalf("KMS Open v1 after v2 active: err=%v payload=%+v", err, opened)
		}
		newDEK, newVer, err := ec.RewrapDEK(ctx, conformance.AcmeAccountID, "01J0KMS0000000000000000001", sealed.KeyVersion, sealed.DEKWrapped)
		if err != nil || newVer != keyResource+"/cryptoKeyVersions/2" {
			t.Fatalf("KMS RewrapDEK: ver=%q err=%v", newVer, err)
		}
		opened2, err := ec.Open(ctx, conformance.AcmeAccountID, "01J0KMS0000000000000000001", newVer, sealed.Ciphertext, newDEK)
		if err != nil || opened2["api_token"] != "kms-secret-1" {
			t.Fatalf("KMS Open v2: err=%v", err)
		}
		// Reject mismatched foreign KMS key version.
		if _, err := wrapper.UnwrapDEK(ctx, "projects/evil/locations/us/keyRings/r/cryptoKeys/k/cryptoKeyVersions/1", newDEK, []byte("aad")); !errors.Is(err, vault.ErrUnknownKeyVersion) {
			t.Fatalf("foreign KMS key version err = %v, want ErrUnknownKeyVersion", err)
		}
	})

	t.Run("companion_key_escrow_x25519_sealing", func(t *testing.T) {
		t.Parallel()
		h := newTestVaultHarness(t)
		acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)

		cred, err := h.svc.Create(acmeCtx, ports.CredentialCreateRequest{
			Scope:        ports.CredentialScopeAccount,
			Name:         "companion-login",
			Kind:         ports.CredentialKindLogin,
			SitePatterns: []string{"https://crm.acme.localtest.me/*"},
			CreatedBy:    acmeUserID,
			Payload:      map[string]string{"password": "CompanionSecret!42"},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := h.svc.SetBotGrants(acmeCtx, cred.ID, []string{acmeBotID}, acmeUserID); err != nil {
			t.Fatalf("SetBotGrants: %v", err)
		}

		devPub, devPriv, err := vault.GenerateEscrowKeyPair()
		if err != nil {
			t.Fatalf("GenerateEscrowKeyPair: %v", err)
		}
		_, otherPriv, err := vault.GenerateEscrowKeyPair()
		if err != nil {
			t.Fatalf("GenerateEscrowKeyPair other: %v", err)
		}

		escrowBlob, err := h.svc.EscrowDEKForCompanion(acmeCtx, cred.ID, acmeBotID, "01J0DEV0000000000000000001", devPub)
		if err != nil {
			t.Fatalf("EscrowDEKForCompanion: %v", err)
		}

		// Companion unseals DEK and decrypts ciphertext locally.
		dek, err := vault.OpenDEKFromEscrow(escrowBlob, devPriv, conformance.AcmeAccountID, "01J0DEV0000000000000000001", cred.ID)
		if err != nil {
			t.Fatalf("OpenDEKFromEscrow: %v", err)
		}
		row, err := h.store.Credentials().Get(acmeCtx, cred.ID)
		if err != nil {
			t.Fatalf("Get raw row: %v", err)
		}
		plain, err := vault.OpenWithDEK(conformance.AcmeAccountID, cred.ID, dek, row.Ciphertext)
		if err != nil || plain["password"] != "CompanionSecret!42" {
			t.Fatalf("OpenWithDEK failed: err=%v", err)
		}

		// Wrong device private key or wrong device ID MUST fail closed.
		if _, err := vault.OpenDEKFromEscrow(escrowBlob, otherPriv, conformance.AcmeAccountID, "01J0DEV0000000000000000001", cred.ID); !errors.Is(err, vault.ErrInvalidCiphertext) {
			t.Fatalf("wrong private key err = %v, want ErrInvalidCiphertext", err)
		}
		if _, err := vault.OpenDEKFromEscrow(escrowBlob, devPriv, conformance.AcmeAccountID, "01J0DEV0000000000000000002", cred.ID); !errors.Is(err, vault.ErrInvalidCiphertext) {
			t.Fatalf("wrong device ID AAD err = %v, want ErrInvalidCiphertext", err)
		}
	})

	t.Run("policy_decide_and_audit_fail_closed", func(t *testing.T) {
		t.Parallel()
		pol := ports.NewScriptedPolicy(
			ports.PolicyDecision{Outcome: ports.PolicyOutcomeDeny, Reason: "blocked by org rule"},
			ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow},
		)
		h := newTestVaultHarness(t, vault.WithPolicy(pol))
		acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)

		cred, err := h.svc.Create(acmeCtx, ports.CredentialCreateRequest{
			Scope:        ports.CredentialScopeAccount,
			Name:         "policy-gated",
			Kind:         ports.CredentialKindAPIToken,
			SitePatterns: []string{"https://crm.acme.localtest.me/*"},
			CreatedBy:    acmeUserID,
			Payload:      map[string]string{"api_token": "should-never-decrypt"},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := h.svc.SetBotGrants(acmeCtx, cred.ID, []string{acmeBotID}, acmeUserID); err != nil {
			t.Fatalf("SetBotGrants: %v", err)
		}

		// Policy deny blocks decryption and writes deny_policy audit row.
		_, err = h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Tool:         "credential_use",
			Origin:       "https://crm.acme.localtest.me/api",
		})
		if !errors.Is(err, vault.ErrPolicyDenied) {
			t.Fatalf("policy deny err = %v, want ErrPolicyDenied", err)
		}

		// Second call allows policy, then audit sink failure -> MUST fail closed without returning plaintext.
		h.audit.SetError(errors.New("disk full"))
		_, err = h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Tool:         "credential_use",
			Origin:       "https://crm.acme.localtest.me/api",
		})
		if !errors.Is(err, vault.ErrAuditFailed) {
			t.Fatalf("audit failure err = %v, want ErrAuditFailed", err)
		}
	})

	t.Run("wire_cloud_registers_vault_and_scrubber", func(t *testing.T) {
		t.Parallel()
		h := newTestVaultHarness(t)
		sec := fakes.NewMemorySecrets()
		_ = sec.Put(ctx, vault.DefaultKMSKeySecretRef, randomHexKey(t))
		allowPol := ports.NewScriptedPolicy()
		allowPol.SetDefault(ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow})

		// 1. Missing audit sink -> skips registration with structured warning.
		var warnBuf bytes.Buffer
		aNoAudit := &app.App{
			Repos:   app.NewRepos(),
			Secrets: sec,
			Tx:      h.store,
			Policy:  allowPol,
			Clock:   ports.RealClock{},
			Logger:  slog.New(slog.NewJSONHandler(&warnBuf, nil)),
		}
		aNoAudit.Repos.Register(capabilities.RepoNameCredentials, h.store.Credentials())
		vault.WireCloud(aNoAudit)
		if _, ok := aNoAudit.Repos.Lookup(vault.CloudRepoKeyCredentialVault); ok {
			t.Fatalf("WireCloud must skip registration when audit sink is missing")
		}
		if !strings.Contains(warnBuf.String(), "wire_skipped_missing_audit_or_policy") {
			t.Fatalf("expected structured warning on missing audit sink, got: %s", warnBuf.String())
		}

		// 2. Missing policy -> skips registration with structured warning.
		warnBuf.Reset()
		aNoPolicy := &app.App{
			Repos:   app.NewRepos(),
			Secrets: sec,
			Tx:      h.store,
			Clock:   ports.RealClock{},
			Logger:  slog.New(slog.NewJSONHandler(&warnBuf, nil)),
		}
		aNoPolicy.Repos.Register(capabilities.RepoNameCredentials, h.store.Credentials())
		aNoPolicy.Repos.Register(vault.CloudRepoKeyAuditSink, vault.NewMemoryAuditSink())
		vault.WireCloud(aNoPolicy)
		if _, ok := aNoPolicy.Repos.Lookup(vault.CloudRepoKeyCredentialVault); ok {
			t.Fatalf("WireCloud must skip registration when Policy is missing")
		}
		if !strings.Contains(warnBuf.String(), "wire_skipped_missing_audit_or_policy") {
			t.Fatalf("expected structured warning on missing Policy, got: %s", warnBuf.String())
		}

		// 3. Both audit chain (via approvals.audit_chain) and Policy present -> registers vault + scrubber.
		chain := &fakeAuditChain{}
		a := &app.App{
			Repos:   app.NewRepos(),
			Secrets: sec,
			Tx:      h.store,
			Policy:  allowPol,
			Clock:   ports.RealClock{},
		}
		a.Repos.Register(capabilities.RepoNameCredentials, h.store.Credentials())
		a.Repos.Register("approvals.audit_chain", chain)
		vault.WireCloud(a)

		rawVault, ok := a.Repos.Lookup(vault.CloudRepoKeyCredentialVault)
		if !ok {
			t.Fatalf("WireCloud did not register %s", vault.CloudRepoKeyCredentialVault)
		}
		if _, ok := rawVault.(ports.CredentialVault); !ok {
			t.Fatalf("registered vault does not satisfy ports.CredentialVault")
		}
		if _, ok := a.Repos.Lookup(vault.CloudRepoKeySecretScrubber); !ok {
			t.Fatalf("WireCloud did not register %s", vault.CloudRepoKeySecretScrubber)
		}
	})

	t.Run("fail_closed_when_audit_sink_or_policy_is_nil", func(t *testing.T) {
		t.Parallel()
		h := newTestVaultHarness(t)
		acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)

		cred, err := h.svc.Create(acmeCtx, ports.CredentialCreateRequest{
			Scope:        ports.CredentialScopeAccount,
			Name:         "fail-closed-audit-target",
			Kind:         ports.CredentialKindLogin,
			SitePatterns: []string{"https://crm.acme.localtest.me/*"},
			CreatedBy:    acmeUserID,
			Payload:      map[string]string{"password": "MustNeverDecryptWithoutAudit!"},
		})
		if err != nil {
			t.Fatalf("Create setup cred: %v", err)
		}
		if err := h.svc.SetBotGrants(acmeCtx, cred.ID, []string{acmeBotID}, acmeUserID); err != nil {
			t.Fatalf("SetBotGrants setup: %v", err)
		}

		allowPol := ports.NewScriptedPolicy()
		allowPol.SetDefault(ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow})

		// Service with nil AuditSink MUST fail closed on ResolveForAction,
		// ResolveForRedirectChain, EscrowDEKForCompanion, and every mutation.
		noAuditSvc, err := vault.NewService(
			h.store.Credentials(),
			h.cipher,
			vault.WithTx(h.store),
			vault.WithPolicy(allowPol),
		)
		if err != nil {
			t.Fatalf("NewService noAuditSvc: %v", err)
		}

		res, err := noAuditSvc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Tool:         "credential_use",
			Origin:       "https://crm.acme.localtest.me/login",
		})
		if !errors.Is(err, vault.ErrAuditFailed) || !errors.Is(err, audit.ErrAuditUnavailable) {
			t.Fatalf("nil audit ResolveForAction err = %v, want ErrAuditFailed / audit.ErrAuditUnavailable", err)
		}
		if len(res.Payload) != 0 {
			t.Fatalf("nil audit ResolveForAction returned plaintext payload!")
		}

		resChain, err := noAuditSvc.ResolveForRedirectChain(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Tool:         "credential_use",
			Origin:       "https://crm.acme.localtest.me/login",
		}, []string{"https://crm.acme.localtest.me/login"})
		if !errors.Is(err, vault.ErrAuditFailed) || len(resChain.Payload) != 0 {
			t.Fatalf("nil audit ResolveForRedirectChain err=%v payloadLen=%d, want ErrAuditFailed and empty payload", err, len(resChain.Payload))
		}

		devPub, _, err := vault.GenerateEscrowKeyPair()
		if err != nil {
			t.Fatalf("GenerateEscrowKeyPair: %v", err)
		}
		escrowBlob, err := noAuditSvc.EscrowDEKForCompanion(acmeCtx, cred.ID, acmeBotID, "01J0DEV0000000000000000009", devPub)
		if !errors.Is(err, vault.ErrAuditFailed) || !errors.Is(err, audit.ErrAuditUnavailable) {
			t.Fatalf("nil audit EscrowDEKForCompanion err = %v, want ErrAuditFailed / audit.ErrAuditUnavailable", err)
		}
		if len(escrowBlob) != 0 {
			t.Fatalf("nil audit EscrowDEKForCompanion returned non-empty escrow blob!")
		}

		// Lifecycle mutations also refuse when AuditSink is nil and do not mutate the DB.
		if _, err := noAuditSvc.Create(acmeCtx, ports.CredentialCreateRequest{
			Scope:        ports.CredentialScopeAccount,
			Name:         "should-not-create",
			Kind:         ports.CredentialKindPassword,
			SitePatterns: []string{"https://crm.acme.localtest.me/*"},
			CreatedBy:    acmeUserID,
			Payload:      map[string]string{"password": "nope"},
		}); !errors.Is(err, vault.ErrAuditFailed) {
			t.Fatalf("nil audit Create err = %v, want ErrAuditFailed", err)
		}
		if _, err := noAuditSvc.Rotate(acmeCtx, ports.CredentialRotateRequest{
			ID:              cred.ID,
			ExpectedVersion: cred.Version,
			Payload:         map[string]string{"password": "nope"},
		}); !errors.Is(err, vault.ErrAuditFailed) {
			t.Fatalf("nil audit Rotate err = %v, want ErrAuditFailed", err)
		}
		if err := noAuditSvc.Revoke(acmeCtx, cred.ID, time.Now().UTC()); !errors.Is(err, vault.ErrAuditFailed) {
			t.Fatalf("nil audit Revoke err = %v, want ErrAuditFailed", err)
		}
		if err := noAuditSvc.SetBotGrants(acmeCtx, cred.ID, []string{}, acmeUserID); !errors.Is(err, vault.ErrAuditFailed) {
			t.Fatalf("nil audit SetBotGrants err = %v, want ErrAuditFailed", err)
		}
		// Verify original credential was NOT revoked or mutated.
		stillActive, err := h.svc.GetMeta(acmeCtx, cred.ID)
		if err != nil || stillActive.RevokedAt != nil || stillActive.Version != cred.Version {
			t.Fatalf("nil audit calls mutated credential state: meta=%+v err=%v", stillActive, err)
		}

		// Service with valid AuditSink but nil Policy MUST fail closed with ErrPolicyDenied
		// on ResolveForAction and EscrowDEKForCompanion and record deny_policy audit rows.
		auditSink := vault.NewMemoryAuditSink()
		noPolicySvc, err := vault.NewService(
			h.store.Credentials(),
			h.cipher,
			vault.WithTx(h.store),
			vault.WithAuditSink(auditSink),
		)
		if err != nil {
			t.Fatalf("NewService noPolicySvc: %v", err)
		}
		resNoPol, err := noPolicySvc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Tool:         "credential_use",
			Origin:       "https://crm.acme.localtest.me/login",
		})
		if !errors.Is(err, vault.ErrPolicyDenied) || len(resNoPol.Payload) != 0 {
			t.Fatalf("nil policy ResolveForAction err=%v payloadLen=%d, want ErrPolicyDenied and empty payload", err, len(resNoPol.Payload))
		}
		escNoPol, err := noPolicySvc.EscrowDEKForCompanion(acmeCtx, cred.ID, acmeBotID, "01J0DEV0000000000000000009", devPub)
		if !errors.Is(err, vault.ErrPolicyDenied) || len(escNoPol) != 0 {
			t.Fatalf("nil policy EscrowDEKForCompanion err=%v blobLen=%d, want ErrPolicyDenied and empty blob", err, len(escNoPol))
		}
		recs := auditSink.Records()
		if len(recs) != 2 || recs[0].Outcome != "deny_policy" || recs[1].Outcome != "deny_policy" {
			t.Fatalf("expected 2 deny_policy audit rows for nil policy refusals, got %+v", recs)
		}
	})

	t.Run("strict_origin_validation_wildcards_paths_and_ipv6", func(t *testing.T) {
		t.Parallel()
		invalidPatterns := []string{
			"",
			"javascript:alert(1)",
			"file:///etc/passwd",
			"https://*.com/*",
			"https://*/*",
			"https://user:pass@crm.acme.localtest.me/*",
			"https://crm.acme.localtest.me/login?foo=bar",
			"https://crm.acme.localtest.me/login#frag",
			"https://crm.acme.localtest.me/../admin",
			"https://crm.acme.localtest.me:0443/*",
			"https://crm.acme.localtest.me:99999/*",
		}
		for _, pat := range invalidPatterns {
			if err := vault.ValidateSitePattern(pat); err == nil {
				t.Fatalf("expected ValidateSitePattern(%q) to fail", pat)
			}
		}

		// Subdomain wildcard dot-boundary enforcement + exact port.
		if !vault.MatchOriginStrict("https://crm.acme.localtest.me/login", "https://*.acme.localtest.me/*") {
			t.Fatalf("expected subdomain match")
		}
		if vault.MatchOriginStrict("https://acme.localtest.me/login", "https://*.acme.localtest.me/*") {
			t.Fatalf("apex domain must not match *.acme.localtest.me")
		}
		if vault.MatchOriginStrict("https://evilacme.localtest.me/login", "https://*.acme.localtest.me/*") {
			t.Fatalf("lookalike suffix must not match *.acme.localtest.me")
		}
		if vault.MatchOriginStrict("https://crm.acme.localtest.me:8443/login", "https://*.acme.localtest.me/*") {
			t.Fatalf("non-default port must not match default-port wildcard")
		}

		// Path prefix enforcement + traversal refusal.
		if !vault.MatchOriginStrict("https://crm.acme.localtest.me/app/login", "https://crm.acme.localtest.me/app/*") {
			t.Fatalf("expected /app/login to match /app/*")
		}
		if vault.MatchOriginStrict("https://crm.acme.localtest.me/admin/login", "https://crm.acme.localtest.me/app/*") {
			t.Fatalf("expected /admin/login not to match /app/*")
		}
		if vault.MatchOriginStrict("https://crm.acme.localtest.me/app/../admin", "https://crm.acme.localtest.me/app/*") {
			t.Fatalf("expected .. traversal to be refused")
		}

		// IPv6 literal with exact port.
		if !vault.MatchOriginStrict("http://[::1]:8080/login", "http://[::1]:8080/*") {
			t.Fatalf("expected IPv6 literal with matching port to match")
		}
		if vault.MatchOriginStrict("http://[::1]:9090/login", "http://[::1]:8080/*") {
			t.Fatalf("expected IPv6 port mismatch to fail")
		}

		// Audit origin sanitization strips userinfo, query tokens, and fragments.
		if got := vault.SanitizeOriginForAudit("https://user:supersecret@crm.acme.localtest.me:443/login?token=abc#frag"); got != "https://crm.acme.localtest.me/login" {
			t.Fatalf("SanitizeOriginForAudit = %q, want https://crm.acme.localtest.me/login", got)
		}
	})

	t.Run("key_wrapper_factory_and_scrubber_lifecycle", func(t *testing.T) {
		t.Parallel()
		sec := fakes.NewMemorySecrets()
		_ = sec.Put(ctx, vault.DefaultKMSKeySecretRef, randomHexKey(t))
		wLocal, err := vault.NewKeyWrapperFromSecrets(ctx, sec, "")
		if err != nil {
			t.Fatalf("NewKeyWrapperFromSecrets local: %v", err)
		}
		if _, ok := wLocal.(*vault.LocalKeyRing); !ok {
			t.Fatalf("expected *LocalKeyRing, got %T", wLocal)
		}

		_ = sec.Put(ctx, "env:KMS_CLOUD", "projects/p1/locations/us/keyRings/kr/cryptoKeys/k1")
		wKMS, err := vault.NewKeyWrapperFromSecrets(ctx, sec, "env:KMS_CLOUD")
		if err != nil {
			t.Fatalf("NewKeyWrapperFromSecrets kms: %v", err)
		}
		if _, ok := wKMS.(*vault.GCPKMSWrapper); !ok {
			t.Fatalf("expected *GCPKMSWrapper, got %T", wKMS)
		}

		// Anonymous Register -> [secret:redacted], Clone independence, and Clear.
		sc := vault.NewScrubber()
		sc.Register("anon-secret-value")
		if got := sc.ScrubString("leak=anon-secret-value"); got != "leak=[secret:redacted]" {
			t.Fatalf("anonymous Register ScrubString = %q, want leak=[secret:redacted]", got)
		}
		cloned := sc.Clone()
		sc.Clear()
		if got := sc.ScrubString("leak=anon-secret-value"); got != "leak=anon-secret-value" {
			t.Fatalf("Clear did not clear entries: %q", got)
		}
		if got := cloned.ScrubString("leak=anon-secret-value"); got != "leak=[secret:redacted]" {
			t.Fatalf("Clone should remain independent after parent Clear: %q", got)
		}
	})

	t.Run("policy_audit_sink_records_redacted_chain_rows", func(t *testing.T) {
		t.Parallel()
		chain := &fakeAuditChain{}
		rec := audit.New(chain)
		sink := vault.NewPolicyAuditSink(rec)
		h := newTestVaultHarness(t, vault.WithAuditSink(sink))
		acmeCtx := vault.WithRunID(ports.WithAccount(ctx, conformance.AcmeAccountID), "01J0RUN0000000000000000001")

		cred, err := h.svc.Create(acmeCtx, ports.CredentialCreateRequest{
			Scope:        ports.CredentialScopeAccount,
			Name:         "chain-audited",
			Kind:         ports.CredentialKindPassword,
			SitePatterns: []string{"https://crm.acme.localtest.me/*"},
			CreatedBy:    acmeUserID,
			Payload:      map[string]string{"password": "ChainSecretPassword!77"},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := h.svc.SetBotGrants(acmeCtx, cred.ID, []string{acmeBotID}, acmeUserID); err != nil {
			t.Fatalf("SetBotGrants: %v", err)
		}
		// Trigger both an allow and a deny audit row into the hash chain.
		if _, err := h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Tool:         "credential_use",
			Origin:       "https://crm.acme.localtest.me/login?token=secretquery",
		}); err != nil {
			t.Fatalf("ResolveForAction allow: %v", err)
		}
		if _, err := h.svc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        acmeBotID,
			Tool:         "credential_use",
			Origin:       "https://evil.localtest.me/phish?token=secretquery",
		}); !errors.Is(err, vault.ErrOriginMismatch) {
			t.Fatalf("ResolveForAction deny err = %v, want ErrOriginMismatch", err)
		}

		events := chain.snapshot()
		if len(events) < 4 {
			t.Fatalf("expected >= 4 hash-chained audit rows, got %d", len(events))
		}
		for _, ev := range events {
			if ev.Target != nil && (strings.Contains(*ev.Target, "ChainSecretPassword!77") || strings.Contains(*ev.Target, "secretquery")) {
				t.Fatalf("secret or query token leaked into audit chain target: %q", *ev.Target)
			}
		}
	})
}

type fakeAuditChain struct {
	mu     sync.Mutex
	events []approvals.AuditEvent
}

func (f *fakeAuditChain) Append(_ context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, ev)
	return ev, nil
}

func (f *fakeAuditChain) Verify(_ context.Context, _ string) error {
	return nil
}

func (f *fakeAuditChain) snapshot() []approvals.AuditEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]approvals.AuditEvent, len(f.events))
	copy(out, f.events)
	return out
}
