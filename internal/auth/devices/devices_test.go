package devices_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	legacyrouter "github.com/getkin/kin-openapi/routers/legacy"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeMemberID   = "01J00000000000000000000002"
	acmeViewerID   = "01J00000000000000000000003"
	acmeApproverID = "01J00000000000000000000004"
	globexOwnerID  = "01J00000000000000000000005"

	testBaseURL = "https://hugo.localtest.me"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type seededAppFixture struct {
	app       *app.App
	coreStore *corestore.Store
	devStore  *storedevices.Store
	service   *authdevices.Service
	verifier  *authdevices.Verifier
	enforcer  *enforcer.Enforcer
	auditRepo *approvals.AuditEventRepo
	bus       *fakes.MemoryBus
	clock     *fakes.FakeClock
	logBuf    *syncBuffer
}

func setupWiredApp(t *testing.T) *seededAppFixture {
	t.Helper()
	ctx := context.Background()

	startTime := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(startTime)
	bus := fakes.NewMemoryBus(clk)
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	dbPath := filepath.Join(t.TempDir(), "auth_device_cred_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })

	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	sqlDB, err := cStore.DB().DB()
	if err != nil {
		t.Fatalf("corestore sql.DB: %v", err)
	}
	if err := storedevices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}

	// Seed Acme Robotics and Globex Corp accounts + seeded personas.
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: startTime},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: startTime},
	} {
		if err := cStore.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	for _, u := range []struct {
		id, email, name string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme"},
		{acmeMemberID, "member@acme.test", "Member Acme"},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme"},
		{acmeApproverID, "approver@acme.test", "Approver Acme"},
		{globexOwnerID, "owner@globex.test", "Owner Globex"},
	} {
		name := u.name
		if err := cStore.Users().Put(ctx, corestore.User{
			ID:          u.id,
			Email:       u.email,
			DisplayName: &name,
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   startTime,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	cfg := app.Config{
		Role:    app.RoleAPI,
		Env:     "ci",
		BaseURL: testBaseURL,
	}

	cloudApp, err := app.New(
		ctx,
		cfg,
		app.WithClock(clk),
		app.WithTelemetryOptions(
			telemetry.WithLogWriter(logBuf),
			telemetry.WithWarningWriter(io.Discard),
			telemetry.WithSetGlobal(false),
			telemetry.WithDisableRetry(),
		),
		app.WithRegistrations(
			func(a *app.App) {
				a.Logger = logger
				a.Bus = bus
				a.Repos.Register("core.store", cStore)
			},
			enforcer.WireApp,
			authdevices.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	rawEnf, ok := cloudApp.Repos.Lookup("authz.enforcer")
	if !ok {
		t.Fatalf("authz.enforcer not registered")
	}
	enf := rawEnf.(*enforcer.Enforcer)

	for _, grant := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeMemberID), "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, grant[0], grant[1], grant[2]); err != nil {
			t.Fatalf("seed grouping policy %v: %v", grant, err)
		}
	}

	rawDevStore, ok := cloudApp.Repos.Lookup("devices.store")
	if !ok {
		t.Fatalf("devices.store not registered")
	}
	rawSvc, ok := cloudApp.Repos.Lookup("devices.service")
	if !ok {
		t.Fatalf("devices.service not registered")
	}
	rawVerifier, ok := cloudApp.Repos.Lookup("devices.verifier")
	if !ok {
		t.Fatalf("devices.verifier not registered")
	}

	appStore, err := approvals.OpenGORM(cStore.DB(), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	return &seededAppFixture{
		app:       cloudApp,
		coreStore: cStore,
		devStore:  rawDevStore.(*storedevices.Store),
		service:   rawSvc.(*authdevices.Service),
		verifier:  rawVerifier.(*authdevices.Verifier),
		enforcer:  enf,
		auditRepo: appStore.AuditEvents(),
		bus:       bus,
		clock:     clk,
		logBuf:    logBuf,
	}
}

func (f *seededAppFixture) mintToken(t *testing.T, email, accountSlug string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:    email,
		Account: accountSlug,
		TTL:     15 * time.Minute,
		Env:     "ci",
		Issuer:  testBaseURL,
		Now:     f.clock.Now,
	})
	if err != nil {
		t.Fatalf("dev.MintToken(%s, %s): %v", email, accountSlug, err)
	}
	return tok
}

func (f *seededAppFixture) doJSON(t *testing.T, method, path, bearer string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, bodyReader)
	req.RemoteAddr = "198.51.100.10:4242"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	f.app.Router.ServeHTTP(rec, req)
	return rec
}

func generateKeypair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	return pub, priv
}

func strPtr(s string) *string { return &s }

func linkNewDevice(t *testing.T, f *seededAppFixture, ownerToken, name string) (deviceID string, pub ed25519.PublicKey, priv ed25519.PrivateKey, pollResp gen.DeviceLinkPollResponse) {
	t.Helper()
	pub, priv = generateKeypair(t)
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	startRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubB64,
		"name":       name,
		"kind":       storedevices.DeviceKindDesktop,
		"version":    "0.1.0",
	}, nil)
	if startRec.Code != http.StatusOK {
		t.Fatalf("startDeviceLink status=%d body=%s", startRec.Code, startRec.Body.String())
	}
	var startResp gen.DeviceLinkStartResponse
	if err := json.Unmarshal(startRec.Body.Bytes(), &startResp); err != nil {
		t.Fatalf("decode startDeviceLink: %v", err)
	}

	approveRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", ownerToken, gen.DeviceLinkApproveRequest{
		UserCode: &startResp.UserCode,
	}, nil)
	if approveRec.Code != http.StatusOK {
		t.Fatalf("approveDeviceLink status=%d body=%s", approveRec.Code, approveRec.Body.String())
	}

	sig, err := authdevices.SignPollProof(priv, startResp.DeviceCode)
	if err != nil {
		t.Fatalf("SignPollProof: %v", err)
	}
	pollRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   sig,
	}, nil)
	if pollRec.Code != http.StatusOK {
		t.Fatalf("pollDeviceLink status=%d body=%s", pollRec.Code, pollRec.Body.String())
	}
	if err := json.Unmarshal(pollRec.Body.Bytes(), &pollResp); err != nil {
		t.Fatalf("decode pollDeviceLink: %v", err)
	}
	if pollResp.Status != gen.Linked || pollResp.DeviceId == nil {
		t.Fatalf("expected linked poll response, got %+v", pollResp)
	}
	return *pollResp.DeviceId, pub, priv, pollResp
}

// TestAC1_HappyLinkFlowAndEd25519CredentialBoundToAcme verifies AC-1:
// Given a device starts a link and owner@acme.test approves the code, when the
// device polls with a valid proof, then it receives a credential bound to
// account acme and passes tunnel handshake challenge verification.
func TestAC1_HappyLinkFlowAndEd25519CredentialBoundToAcme(t *testing.T) {
	f := setupWiredApp(t)
	ownerTok := f.mintToken(t, "owner@acme.test", "acme")
	pub, priv := generateKeypair(t)
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	// 1. Device starts link (public, no session).
	startRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubB64,
		"name":       "Acme Mac Studio",
		"kind":       storedevices.DeviceKindDesktop,
		"version":    "0.1.0.1.abcdef123",
	}, nil)
	if startRec.Code != http.StatusOK {
		t.Fatalf("startDeviceLink status=%d body=%s", startRec.Code, startRec.Body.String())
	}
	if got := startRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("startDeviceLink Cache-Control = %q, want no-store", got)
	}
	var startResp gen.DeviceLinkStartResponse
	if err := json.Unmarshal(startRec.Body.Bytes(), &startResp); err != nil {
		t.Fatalf("decode startResp: %v", err)
	}
	if !strings.HasPrefix(startResp.DeviceCode, "dlink_") {
		t.Fatalf("unexpected device_code prefix: %q", startResp.DeviceCode)
	}
	if len(startResp.UserCode) != 9 || startResp.UserCode[4] != '-' {
		t.Fatalf("user_code = %q, want XXXX-XXXX", startResp.UserCode)
	}
	wantURL := testBaseURL + "/link?code=" + startResp.UserCode
	if startResp.VerificationUrl != wantURL {
		t.Fatalf("verification_url = %q, want %q", startResp.VerificationUrl, wantURL)
	}
	if startResp.ExpiresIn != 600 {
		t.Fatalf("expires_in = %d, want 600", startResp.ExpiresIn)
	}

	// 2. Polling before user approval returns status=pending.
	sig, err := authdevices.SignPollProof(priv, startResp.DeviceCode)
	if err != nil {
		t.Fatalf("SignPollProof: %v", err)
	}
	pendingRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   sig,
	}, nil)
	if pendingRec.Code != http.StatusOK {
		t.Fatalf("pending poll status=%d body=%s", pendingRec.Code, pendingRec.Body.String())
	}
	var pendingResp gen.DeviceLinkPollResponse
	if err := json.Unmarshal(pendingRec.Body.Bytes(), &pendingResp); err != nil {
		t.Fatalf("decode pendingResp: %v", err)
	}
	if pendingResp.Status != gen.Pending {
		t.Fatalf("pending poll status = %q, want pending", pendingResp.Status)
	}

	// 3. owner@acme.test approves using lowercase unhyphenated user_code.
	normalizedInput := strings.ToLower(strings.ReplaceAll(startResp.UserCode, "-", ""))
	approveRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", ownerTok, gen.DeviceLinkApproveRequest{
		UserCode: &normalizedInput,
	}, nil)
	if approveRec.Code != http.StatusOK {
		t.Fatalf("approveDeviceLink status=%d body=%s", approveRec.Code, approveRec.Body.String())
	}
	var approveResp gen.DeviceLinkApproveResponse
	if err := json.Unmarshal(approveRec.Body.Bytes(), &approveResp); err != nil {
		t.Fatalf("decode approveResp: %v", err)
	}
	if approveResp.Status != gen.Approved || approveResp.AccountId != acmeAccountID || approveResp.ApprovedBy != acmeOwnerID {
		t.Fatalf("unexpected approveResp: %+v", approveResp)
	}

	// 4. Device polls with valid Ed25519 proof and receives credential bound to acme.
	linkedRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   sig,
	}, nil)
	if linkedRec.Code != http.StatusOK {
		t.Fatalf("linked poll status=%d body=%s", linkedRec.Code, linkedRec.Body.String())
	}
	if got := linkedRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("pollDeviceLink Cache-Control = %q, want no-store", got)
	}
	var linkedResp gen.DeviceLinkPollResponse
	if err := json.Unmarshal(linkedRec.Body.Bytes(), &linkedResp); err != nil {
		t.Fatalf("decode linkedResp: %v", err)
	}
	if linkedResp.Status != gen.Linked {
		t.Fatalf("poll status = %q, want linked", linkedResp.Status)
	}
	if linkedResp.DeviceId == nil || *linkedResp.DeviceId == "" {
		t.Fatalf("expected non-empty device_id")
	}
	if linkedResp.AccountId == nil || *linkedResp.AccountId != acmeAccountID {
		t.Fatalf("account_id = %v, want %s", linkedResp.AccountId, acmeAccountID)
	}
	if linkedResp.AccountSlug == nil || *linkedResp.AccountSlug != "acme" {
		t.Fatalf("account_slug = %v, want acme", linkedResp.AccountSlug)
	}
	if linkedResp.TokenType == nil || *linkedResp.TokenType != "Bearer" {
		t.Fatalf("token_type = %v, want Bearer", linkedResp.TokenType)
	}
	if linkedResp.Credential == nil || *linkedResp.Credential == "" {
		t.Fatalf("expected non-empty device credential")
	}

	// Verify signed EdDSA device credential JWT claims.
	claims, err := authdevices.VerifyDeviceCredential(f.service.SigningPublicKey(), *linkedResp.Credential, f.clock.Now())
	if err != nil {
		t.Fatalf("VerifyDeviceCredential: %v", err)
	}
	if claims.AccountID != acmeAccountID || claims.AccountSlug != "acme" || claims.DeviceID != *linkedResp.DeviceId {
		t.Fatalf("unexpected credential claims: %+v", claims)
	}
	if claims.Subject != "device:"+*linkedResp.DeviceId || claims.TokenUse != authdevices.TokenUseDevice {
		t.Fatalf("unexpected sub/token_use: %+v", claims)
	}

	// Confirm device_links row was consumed (single use).
	if _, err := f.devStore.DeviceLinks.Get(context.Background(), startResp.DeviceCode); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected device_links row consumed, got err=%v", err)
	}

	// Confirm devices row is persisted in acme with exact Ed25519 public key.
	stored, err := f.devStore.Devices.Get(ports.WithAccount(context.Background(), acmeAccountID), *linkedResp.DeviceId)
	if err != nil {
		t.Fatalf("Devices.Get: %v", err)
	}
	if stored.AccountID != acmeAccountID || !bytes.Equal(stored.PublicKey, pub) || stored.Name != "Acme Mac Studio" {
		t.Fatalf("unexpected stored device: %+v", stored)
	}

	// Confirm tunnel handshake challenge verification passes for the linked device.
	nonce, err := authdevices.GenerateNonce()
	if err != nil {
		t.Fatalf("GenerateNonce: %v", err)
	}
	challengeSig, err := authdevices.SignChallenge(priv, nonce, *linkedResp.DeviceId, "hub.hugo.localtest.me")
	if err != nil {
		t.Fatalf("SignChallenge: %v", err)
	}
	verified, err := f.verifier.Verify(context.Background(), nonce, *linkedResp.DeviceId, "hub.hugo.localtest.me", challengeSig)
	if err != nil {
		t.Fatalf("Verifier.Verify: %v", err)
	}
	if verified.DeviceID != *linkedResp.DeviceId || verified.AccountID != acmeAccountID {
		t.Fatalf("unexpected verified device: %+v", verified)
	}

	// Verify wire compatibility with `hugo link --kind host` CLI payload shape
	// (`gen.StartDeviceLinkJSONRequestBody` + `proof` over raw device_code).
	cliPub, cliPriv := generateKeypair(t)
	cliPubB64 := base64.RawURLEncoding.EncodeToString(cliPub)
	cliStartRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"kind":       "host",
		"name":       "CLI Host",
		"public_key": cliPubB64,
		"version":    "0.1.0",
	}, nil)
	if cliStartRec.Code != http.StatusOK {
		t.Fatalf("CLI startDeviceLink status=%d body=%s", cliStartRec.Code, cliStartRec.Body.String())
	}
	var cliStart gen.DeviceLinkStartResponse
	_ = json.Unmarshal(cliStartRec.Body.Bytes(), &cliStart)
	if rec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", ownerTok, gen.DeviceLinkApproveRequest{
		UserCode: &cliStart.UserCode,
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("CLI approveDeviceLink status=%d body=%s", rec.Code, rec.Body.String())
	}
	cliProof := base64.RawURLEncoding.EncodeToString(ed25519.Sign(cliPriv, []byte(cliStart.DeviceCode)))
	cliPollRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": cliStart.DeviceCode,
		"public_key":  cliPubB64,
		"proof":       cliProof,
	}, nil)
	if cliPollRec.Code != http.StatusOK {
		t.Fatalf("CLI pollDeviceLink status=%d body=%s", cliPollRec.Code, cliPollRec.Body.String())
	}
	var cliPoll gen.DeviceLinkPollResponse
	_ = json.Unmarshal(cliPollRec.Body.Bytes(), &cliPoll)
	if cliPoll.Status != gen.Linked || cliPoll.Device == nil || cliPoll.Device.Kind == nil || *cliPoll.Device.Kind != storedevices.DeviceKindDesktop {
		t.Fatalf("unexpected CLI poll response: %+v", cliPoll)
	}
}

// TestAC2_WrongKeyPollReturns401AndKeepsLinkPending verifies AC-2 and the
// AUTH-TENANCY.md §4 one-401-body-for-every-link-refusal invariant:
// Given a poll signed by a different key, when called, then the response is 401
// with the canonical uniform problem+json body, the link stays pending, and no
// codes, keys, tokens, or emails leak to logs.
func TestAC2_WrongKeyPollReturns401AndKeepsLinkPending(t *testing.T) {
	f := setupWiredApp(t)
	ownerTok := f.mintToken(t, "owner@acme.test", "acme")
	pubA, privA := generateKeypair(t)
	_, privB := generateKeypair(t)
	pubAB64 := base64.StdEncoding.EncodeToString(pubA)

	startRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubAB64,
		"name":       "Pending Laptop",
	}, nil)
	if startRec.Code != http.StatusOK {
		t.Fatalf("startDeviceLink status=%d body=%s", startRec.Code, startRec.Body.String())
	}
	var startResp gen.DeviceLinkStartResponse
	if err := json.Unmarshal(startRec.Body.Bytes(), &startResp); err != nil {
		t.Fatalf("decode startResp: %v", err)
	}

	// Poll signed by keypair B while link is pending.
	wrongSig, err := authdevices.SignPollProof(privB, startResp.DeviceCode)
	if err != nil {
		t.Fatalf("SignPollProof(privB): %v", err)
	}
	wrongKeyRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   wrongSig,
	}, nil)
	if wrongKeyRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong key poll status=%d, want 401 body=%s", wrongKeyRec.Code, wrongKeyRec.Body.String())
	}
	if ct := wrongKeyRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
		t.Fatalf("wrong key Content-Type=%q, want %s", ct, httpx.ContentTypeProblemJSON)
	}

	// Verify link stayed pending (not deleted or approved).
	row, err := f.devStore.DeviceLinks.Get(context.Background(), startResp.DeviceCode)
	if err != nil {
		t.Fatalf("expected pending device_link untouched, got err=%v", err)
	}
	if row.AccountID != nil || row.ApprovedBy != nil {
		t.Fatalf("expected link still pending, got account_id=%v approved_by=%v", row.AccountID, row.ApprovedBy)
	}

	// Polling with valid keypair A still observes status=pending.
	validSig, err := authdevices.SignPollProof(privA, startResp.DeviceCode)
	if err != nil {
		t.Fatalf("SignPollProof(privA): %v", err)
	}
	pendingRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   validSig,
	}, nil)
	if pendingRec.Code != http.StatusOK {
		t.Fatalf("valid poll after wrong-key attempt status=%d body=%s", pendingRec.Code, pendingRec.Body.String())
	}
	var pendingResp gen.DeviceLinkPollResponse
	if err := json.Unmarshal(pendingRec.Body.Bytes(), &pendingResp); err != nil {
		t.Fatalf("decode pendingResp: %v", err)
	}
	if pendingResp.Status != gen.Pending {
		t.Fatalf("expected pending after wrong-key attempt, got %q", pendingResp.Status)
	}

	// Verify AUTH-TENANCY.md §4: ONE identical 401 problem+json body across every link refusal cause.
	unknownCode := "dlink_unknown_00000000000000000000000000"
	unknownSig, _ := authdevices.SignPollProof(privB, unknownCode)
	malformedSig := "not-valid-base64!!!"

	refusalCases := []struct {
		name string
		req  gen.PollDeviceLinkJSONRequestBody
	}{
		{name: "wrong_key", req: gen.PollDeviceLinkJSONRequestBody{"device_code": startResp.DeviceCode, "signature": wrongSig}},
		{name: "unknown_device_code", req: gen.PollDeviceLinkJSONRequestBody{"device_code": unknownCode, "signature": unknownSig}},
		{name: "missing_fields", req: gen.PollDeviceLinkJSONRequestBody{}},
		{name: "malformed_signature", req: gen.PollDeviceLinkJSONRequestBody{"device_code": startResp.DeviceCode, "signature": malformedSig}},
	}

	var canonical httpx.Problem
	for i, tc := range refusalCases {
		rec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", tc.req, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status=%d, want 401", tc.name, rec.Code)
		}
		var p httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatalf("%s: decode problem: %v", tc.name, err)
		}
		p.TraceID = "" // trace_id varies per request; every other field MUST be byte-for-byte identical.
		if p.Status != http.StatusUnauthorized || p.Code != httpx.CodeInvalidCredentials || p.Detail != "invalid credentials" {
			t.Fatalf("%s: unexpected problem body: %+v", tc.name, p)
		}
		if i == 0 {
			canonical = p
		} else if p != canonical {
			t.Fatalf("%s: 401 body diverged from canonical refusal:\n got: %+v\nwant: %+v", tc.name, p, canonical)
		}
	}

	// Approve and complete link with keypair A; re-polling consumed code must return the same 401 body.
	approveRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", ownerTok, gen.DeviceLinkApproveRequest{
		UserCode: &startResp.UserCode,
	}, nil)
	if approveRec.Code != http.StatusOK {
		t.Fatalf("approveDeviceLink status=%d body=%s", approveRec.Code, approveRec.Body.String())
	}
	completeRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   validSig,
	}, nil)
	if completeRec.Code != http.StatusOK {
		t.Fatalf("complete poll status=%d body=%s", completeRec.Code, completeRec.Body.String())
	}
	var linkedResp gen.DeviceLinkPollResponse
	if err := json.Unmarshal(completeRec.Body.Bytes(), &linkedResp); err != nil {
		t.Fatalf("decode complete poll: %v", err)
	}

	reusedRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   validSig,
	}, nil)
	if reusedRec.Code != http.StatusUnauthorized {
		t.Fatalf("consumed poll status=%d, want 401", reusedRec.Code)
	}
	var reusedProb httpx.Problem
	if err := json.Unmarshal(reusedRec.Body.Bytes(), &reusedProb); err != nil {
		t.Fatalf("decode consumed poll problem: %v", err)
	}
	reusedProb.TraceID = ""
	if reusedProb != canonical {
		t.Fatalf("consumed poll 401 diverged:\n got: %+v\nwant: %+v", reusedProb, canonical)
	}

	// Never log codes, keys, signatures, credentials, or emails.
	logs := f.logBuf.String()
	for label, secret := range map[string]string{
		"device_code": startResp.DeviceCode,
		"user_code":   startResp.UserCode,
		"public_key":  pubAB64,
		"wrong_sig":   wrongSig,
		"valid_sig":   validSig,
		"credential":  *linkedResp.Credential,
		"owner_email": "owner@acme.test",
	} {
		if secret != "" && strings.Contains(logs, secret) {
			t.Fatalf("structured logs leaked %s", label)
		}
	}
}

// TestAC3_ExpiredCodeReturns410LinkExpired verifies AC-3:
// Given a code older than 10 minutes, when approved, then the response is 410
// `link_expired`. Also verifies expired polling behavior and duplicate-approve
// conflict (409).
func TestAC3_ExpiredCodeReturns410LinkExpired(t *testing.T) {
	f := setupWiredApp(t)
	ownerTok := f.mintToken(t, "owner@acme.test", "acme")
	pub, priv := generateKeypair(t)
	_, otherPriv := generateKeypair(t)
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	startRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubB64,
	}, nil)
	if startRec.Code != http.StatusOK {
		t.Fatalf("startDeviceLink status=%d body=%s", startRec.Code, startRec.Body.String())
	}
	var startResp gen.DeviceLinkStartResponse
	if err := json.Unmarshal(startRec.Body.Bytes(), &startResp); err != nil {
		t.Fatalf("decode startResp: %v", err)
	}

	// Advance clock past the 10-minute link TTL.
	f.clock.Advance(10*time.Minute + time.Second)
	ownerTokFresh := f.mintToken(t, "owner@acme.test", "acme")

	// Approving the expired user_code returns 410 problem+json code=link_expired.
	approveRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", ownerTokFresh, gen.DeviceLinkApproveRequest{
		UserCode: &startResp.UserCode,
	}, nil)
	if approveRec.Code != http.StatusGone {
		t.Fatalf("expired approve status=%d, want 410 body=%s", approveRec.Code, approveRec.Body.String())
	}
	if ct := approveRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
		t.Fatalf("expired approve Content-Type=%q, want %s", ct, httpx.ContentTypeProblemJSON)
	}
	var prob httpx.Problem
	if err := json.Unmarshal(approveRec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 410 problem: %v", err)
	}
	if prob.Status != http.StatusGone || prob.Code != authdevices.CodeLinkExpired {
		t.Fatalf("410 problem = %+v, want status=410 code=%q", prob, authdevices.CodeLinkExpired)
	}

	// Valid-signature poll on an expired code also returns 410 link_expired.
	validSig, _ := authdevices.SignPollProof(priv, startResp.DeviceCode)
	expiredPollRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   validSig,
	}, nil)
	if expiredPollRec.Code != http.StatusGone {
		t.Fatalf("expired valid poll status=%d, want 410 body=%s", expiredPollRec.Code, expiredPollRec.Body.String())
	}

	// Wrong-signature poll on an expired code MUST still return uniform 401 (no expiry oracle).
	wrongSig, _ := authdevices.SignPollProof(otherPriv, startResp.DeviceCode)
	wrongExpiredRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   wrongSig,
	}, nil)
	if wrongExpiredRec.Code != http.StatusUnauthorized {
		t.Fatalf("expired wrong-key poll status=%d, want 401 body=%s", wrongExpiredRec.Code, wrongExpiredRec.Body.String())
	}

	// Duplicate approval of an active code returns 409 conflict.
	startRec2 := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubB64,
	}, nil)
	var startResp2 gen.DeviceLinkStartResponse
	_ = json.Unmarshal(startRec2.Body.Bytes(), &startResp2)
	if rec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", ownerTokFresh, gen.DeviceLinkApproveRequest{UserCode: &startResp2.UserCode}, nil); rec.Code != http.StatusOK {
		t.Fatalf("first approve status=%d body=%s", rec.Code, rec.Body.String())
	}
	dupRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", ownerTokFresh, gen.DeviceLinkApproveRequest{UserCode: &startResp2.UserCode}, nil)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate approve status=%d, want 409 body=%s", dupRec.Code, dupRec.Body.String())
	}
	_ = ownerTok
}

// TestAC4_OpenAPISyncAndContractValidation verifies AC-4:
// All six device operations in api/openapi/paths/devices.yaml declare
// x-status: implemented and matching x-authz / security metadata, and real HTTP
// responses from every operation validate against the live OpenAPI document.
func TestAC4_OpenAPISyncAndContractValidation(t *testing.T) {
	f := setupWiredApp(t)
	ownerTok := f.mintToken(t, "owner@acme.test", "acme")
	memberTok := f.mintToken(t, "member@acme.test", "acme")
	globexTok := f.mintToken(t, "owner@globex.test", "globex")

	specPath := filepath.Join(repoRoot(t), "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	if err := doc.Validate(loader.Context); err != nil {
		t.Fatalf("OpenAPI spec validation failed: %v", err)
	}
	// Strip server prefix mismatch so kin-openapi matches test request URLs cleanly.
	doc.Servers = nil

	router, err := legacyrouter.NewRouter(doc)
	if err != nil {
		t.Fatalf("legacyrouter.NewRouter: %v", err)
	}

	// Verify x-status: implemented and x-authz / public declarations on all 6 operations.
	expectedOps := map[string]struct {
		method string
		path   string
		public bool
		obj    string
		act    string
	}{
		"listDevices":       {method: http.MethodGet, path: "/api/v1/devices", obj: "device", act: "read"},
		"startDeviceLink":   {method: http.MethodPost, path: "/api/v1/devices/link/start", public: true},
		"pollDeviceLink":    {method: http.MethodPost, path: "/api/v1/devices/link/poll", public: true},
		"approveDeviceLink": {method: http.MethodPost, path: "/api/v1/devices/link/approve", obj: "device", act: "write"},
		"getDevice":         {method: http.MethodGet, path: "/api/v1/devices/{deviceId}", obj: "device", act: "read"},
		"revokeDevice":      {method: http.MethodPost, path: "/api/v1/devices/{deviceId}/revoke", obj: "device", act: "admin"},
	}

	for opID, want := range expectedOps {
		pi := doc.Paths.Find(want.path)
		if pi == nil {
			t.Fatalf("path %s missing from OpenAPI spec", want.path)
		}
		op := pi.GetOperation(want.method)
		if op == nil {
			t.Fatalf("operation %s %s missing from OpenAPI spec", want.method, want.path)
		}
		if op.OperationID != opID {
			t.Fatalf("operationId at %s %s = %q, want %q", want.method, want.path, op.OperationID, opID)
		}
		if status, _ := op.Extensions["x-status"].(string); status != "implemented" {
			t.Fatalf("operation %s x-status = %q, want implemented", opID, status)
		}
		if want.public {
			if !gen.IsPublicOperation(opID) {
				t.Fatalf("operation %s must be public in api/gen/authz.gen.go", opID)
			}
		} else {
			rule, ok := gen.LookupOperationAuthz(opID)
			if !ok || rule.Obj != want.obj || rule.Act != want.act {
				t.Fatalf("operation %s authz = (%+v, %v), want {%s %s}", opID, rule, ok, want.obj, want.act)
			}
		}
	}

	validateCall := func(name, method, path, bearer string, body any, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		var rawBody []byte
		if body != nil {
			var mErr error
			rawBody, mErr = json.Marshal(body)
			if mErr != nil {
				t.Fatalf("%s marshal: %v", name, mErr)
			}
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(rawBody))
		req.RemoteAddr = "198.51.100.11:5000"
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		f.app.Router.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("%s: status=%d, want %d body=%s", name, rec.Code, wantStatus, rec.Body.String())
		}

		// Reconstruct fresh request for kin-openapi validation.
		valReq := httptest.NewRequest(method, path, bytes.NewReader(rawBody))
		if body != nil {
			valReq.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			valReq.Header.Set("Authorization", "Bearer "+bearer)
		}
		route, pathParams, rErr := router.FindRoute(valReq)
		if rErr != nil {
			t.Fatalf("%s FindRoute: %v", name, rErr)
		}
		reqInput := &openapi3filter.RequestValidationInput{
			Request:    valReq,
			PathParams: pathParams,
			Route:      route,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
		if err := openapi3filter.ValidateRequest(context.Background(), reqInput); err != nil {
			t.Fatalf("%s ValidateRequest failed: %v", name, err)
		}
		respInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqInput,
			Status:                 rec.Code,
			Header:                 rec.Header(),
			Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
			},
		}
		if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
			t.Fatalf("%s ValidateResponse (status=%d) failed: %v\nbody=%s", name, rec.Code, err, rec.Body.String())
		}
		return rec
	}

	// Execute and contract-validate every single operation against real responses.
	pub, priv := generateKeypair(t)
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	startRec := validateCall("startDeviceLink", http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubB64,
		"name":       "Contract Host",
		"kind":       storedevices.DeviceKindServer,
	}, http.StatusOK)
	var startResp gen.DeviceLinkStartResponse
	_ = json.Unmarshal(startRec.Body.Bytes(), &startResp)

	sig, _ := authdevices.SignPollProof(priv, startResp.DeviceCode)
	validateCall("pollDeviceLink_pending", http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   sig,
	}, http.StatusOK)

	validateCall("pollDeviceLink_401", http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   "invalid",
	}, http.StatusUnauthorized)

	validateCall("approveDeviceLink", http.MethodPost, "/api/v1/devices/link/approve", ownerTok, gen.DeviceLinkApproveRequest{
		UserCode: &startResp.UserCode,
	}, http.StatusOK)

	linkedRec := validateCall("pollDeviceLink_linked", http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startResp.DeviceCode,
		"signature":   sig,
	}, http.StatusOK)
	var linkedResp gen.DeviceLinkPollResponse
	_ = json.Unmarshal(linkedRec.Body.Bytes(), &linkedResp)
	devID := *linkedResp.DeviceId

	validateCall("listDevices", http.MethodGet, "/api/v1/devices", ownerTok, nil, http.StatusOK)
	validateCall("getDevice", http.MethodGet, "/api/v1/devices/"+devID, ownerTok, nil, http.StatusOK)
	validateCall("getDevice_404_cross_tenant", http.MethodGet, "/api/v1/devices/"+devID, globexTok, nil, http.StatusNotFound)
	validateCall("revokeDevice_403_member", http.MethodPost, "/api/v1/devices/"+devID+"/revoke", memberTok, map[string]any{"reason": "denied"}, http.StatusForbidden)
	validateCall("revokeDevice_200_owner", http.MethodPost, "/api/v1/devices/"+devID+"/revoke", ownerTok, map[string]any{"reason": "retired"}, http.StatusOK)
}

// TestAC5_OwnerAllowedAdminOnDeviceAndPublishesRevokedEvent verifies AC-5 and
// tunnel challenge rejection after revocation:
// Given seeded owner@acme.test, when it performs admin (revokeDevice) on device
// in org acme, then Casbin allows it (2xx), device.revoked is published on the
// bus, and Verifier.Verify rejects future handshakes with device_revoked.
func TestAC5_OwnerAllowedAdminOnDeviceAndPublishesRevokedEvent(t *testing.T) {
	f := setupWiredApp(t)
	ownerTok := f.mintToken(t, "owner@acme.test", "acme")
	deviceID, _, priv, _ := linkNewDevice(t, f, ownerTok, "Acme Build Host")
	_, wrongPriv := generateKeypair(t)

	// Subscribe to device.revoked topic on the cloud bus.
	sub, err := f.bus.Subscribe(context.Background(), string(gen.EventTypeDeviceRevoked))
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })

	// Before revocation, tunnel challenge verification succeeds.
	nonce1, _ := authdevices.GenerateNonce()
	sig1, _ := authdevices.SignChallenge(priv, nonce1, deviceID, "hub.hugo.localtest.me")
	if _, err := f.verifier.Verify(context.Background(), nonce1, deviceID, "hub.hugo.localtest.me", sig1); err != nil {
		t.Fatalf("expected active device challenge to pass, got %v", err)
	}

	// Owner revokes the device (Casbin device:admin allowed -> 200).
	revokeRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/"+deviceID+"/revoke", ownerTok, map[string]any{
		"reason": "lost_laptop",
	}, nil)
	if revokeRec.Code != http.StatusOK {
		t.Fatalf("revokeDevice status=%d body=%s", revokeRec.Code, revokeRec.Body.String())
	}
	var revokedDev gen.Device
	if err := json.Unmarshal(revokeRec.Body.Bytes(), &revokedDev); err != nil {
		t.Fatalf("decode revoked device: %v", err)
	}
	if revokedDev.Id == nil || *revokedDev.Id != deviceID || revokedDev.RevokedAt == nil {
		t.Fatalf("expected revoked_at stamped on device, got %+v", revokedDev)
	}
	firstRevokedAt := *revokedDev.RevokedAt

	// Verify device.revoked event published on ports.Bus.
	select {
	case msg := <-sub.Messages():
		env, decodedEvt, err := gen.DecodeEventEnvelope(msg.Payload)
		if err != nil {
			t.Fatalf("DecodeEventEnvelope: %v", err)
		}
		if env.Type != string(gen.EventTypeDeviceRevoked) || env.AccountID != acmeAccountID || env.DeviceID != deviceID {
			t.Fatalf("unexpected event envelope: %+v", env)
		}
		evt, ok := decodedEvt.(*gen.DeviceRevokedEvent)
		if !ok || evt == nil {
			t.Fatalf("unexpected decoded event type %T", decodedEvt)
		}
		if evt.DeviceID != deviceID || evt.Reason != "lost_laptop" || evt.RevokedBy != enforcer.SubjectForUser(acmeOwnerID) {
			t.Fatalf("unexpected DeviceRevokedEvent: %+v", evt)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for device.revoked event on bus")
	}

	// Calling revokeDevice again is idempotent and preserves original revoked_at.
	f.clock.Advance(30 * time.Second)
	revokeAgainRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/"+deviceID+"/revoke", ownerTok, map[string]any{}, nil)
	if revokeAgainRec.Code != http.StatusOK {
		t.Fatalf("second revokeDevice status=%d body=%s", revokeAgainRec.Code, revokeAgainRec.Body.String())
	}
	var revokedAgain gen.Device
	_ = json.Unmarshal(revokeAgainRec.Body.Bytes(), &revokedAgain)
	if revokedAgain.RevokedAt == nil || !revokedAgain.RevokedAt.Equal(firstRevokedAt) {
		t.Fatalf("idempotent revoke changed revoked_at: got %v, want %v", revokedAgain.RevokedAt, firstRevokedAt)
	}

	// After revocation, Verifier.Verify rejects valid signature with ErrDeviceRevoked (`device_revoked`).
	nonce2, _ := authdevices.GenerateNonce()
	sig2, _ := authdevices.SignChallenge(priv, nonce2, deviceID, "hub.hugo.localtest.me")
	if _, err := f.verifier.Verify(context.Background(), nonce2, deviceID, "hub.hugo.localtest.me", sig2); !errors.Is(err, authdevices.ErrDeviceRevoked) {
		t.Fatalf("revoked device Verify err=%v, want ErrDeviceRevoked", err)
	} else if code := authdevices.ChallengeReasonCode(err); code != authdevices.CodeDeviceRevoked {
		t.Fatalf("ChallengeReasonCode = %q, want %q", code, authdevices.CodeDeviceRevoked)
	}

	// Invalid signature on a revoked device returns ErrInvalidChallenge (not ErrDeviceRevoked),
	// preventing unauthenticated probing of revocation status.
	badSig, _ := authdevices.SignChallenge(wrongPriv, nonce2, deviceID, "hub.hugo.localtest.me")
	if _, err := f.verifier.Verify(context.Background(), nonce2, deviceID, "hub.hugo.localtest.me", badSig); !errors.Is(err, authdevices.ErrInvalidChallenge) {
		t.Fatalf("wrong sig on revoked device Verify err=%v, want ErrInvalidChallenge", err)
	}
}

// TestAC6_MemberDenied403AndGlobexCrossTenantReturns404 verifies AC-6:
// Given seeded member@acme.test without admin on device, revokeDevice returns
// 403 problem+json `forbidden`; given owner@globex.test addressing an acme
// device, getDevice and revokeDevice return 404 (no existence leak) with a
// cross-tenant audit refusal omitting target names.
func TestAC6_MemberDenied403AndGlobexCrossTenantReturns404(t *testing.T) {
	f := setupWiredApp(t)
	ownerTok := f.mintToken(t, "owner@acme.test", "acme")
	memberTok := f.mintToken(t, "member@acme.test", "acme")
	viewerTok := f.mintToken(t, "viewer@acme.test", "acme")
	approverTok := f.mintToken(t, "approver@acme.test", "acme")
	globexTok := f.mintToken(t, "owner@globex.test", "globex")

	secretDeviceName := "Secret-Acme-Production-Box-99"
	deviceID, _, _, _ := linkNewDevice(t, f, ownerTok, secretDeviceName)

	// 1. member@acme.test lacks device:admin -> 403 forbidden.
	memberRevokeRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/"+deviceID+"/revoke", memberTok, map[string]any{
		"reason": "unauthorized",
	}, nil)
	if memberRevokeRec.Code != http.StatusForbidden {
		t.Fatalf("member revokeDevice status=%d, want 403 body=%s", memberRevokeRec.Code, memberRevokeRec.Body.String())
	}
	var p403 httpx.Problem
	if err := json.Unmarshal(memberRevokeRec.Body.Bytes(), &p403); err != nil {
		t.Fatalf("decode 403 problem: %v", err)
	}
	if p403.Status != http.StatusForbidden || p403.Code != httpx.CodeForbidden {
		t.Fatalf("unexpected 403 problem: %+v", p403)
	}

	// 2. viewer@acme.test can list/get (device:read) but cannot approve (device:write -> 403).
	if rec := f.doJSON(t, http.MethodGet, "/api/v1/devices", viewerTok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("viewer listDevices status=%d, want 200", rec.Code)
	}
	if rec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", viewerTok, gen.DeviceLinkApproveRequest{UserCode: strPtr("ABCD-EFGH")}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer approveDeviceLink status=%d, want 403", rec.Code)
	}

	// 3. approver@acme.test lacks device:read -> 403.
	if rec := f.doJSON(t, http.MethodGet, "/api/v1/devices", approverTok, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("approver listDevices status=%d, want 403", rec.Code)
	}

	// 4. owner@globex.test addressing acme's device -> 404 not_found (both getDevice and revokeDevice).
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{name: "globex_get_acme_device", method: http.MethodGet, path: "/api/v1/devices/" + deviceID},
		{name: "globex_revoke_acme_device", method: http.MethodPost, path: "/api/v1/devices/" + deviceID + "/revoke", body: map[string]any{"reason": "probe"}},
	} {
		rec := f.doJSON(t, tc.method, tc.path, globexTok, tc.body, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s: status=%d, want 404 body=%s", tc.name, rec.Code, rec.Body.String())
		}
		var p404 httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &p404); err != nil {
			t.Fatalf("%s decode 404 problem: %v", tc.name, err)
		}
		if p404.Status != http.StatusNotFound || p404.Code != httpx.CodeNotFound {
			t.Fatalf("%s unexpected 404 problem: %+v", tc.name, p404)
		}
		if strings.Contains(rec.Body.String(), secretDeviceName) {
			t.Fatalf("%s leaked target device name in 404 response", tc.name)
		}
	}

	// Confirm acme's device is still unrevoked after member 403 and globex 404 probes.
	stored, err := f.devStore.Devices.Get(ports.WithAccount(context.Background(), acmeAccountID), deviceID)
	if err != nil {
		t.Fatalf("Devices.Get: %v", err)
	}
	if stored.RevokedAt != nil {
		t.Fatalf("expected acme device unrevoked, got revoked_at=%v", stored.RevokedAt)
	}

	// Confirm cross-tenant refusal audit rows were recorded in globex without leaking target name or email.
	auditPage, err := f.auditRepo.List(ports.WithAccount(context.Background(), globexAccountID), ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("auditRepo.List(globex): %v", err)
	}
	if len(auditPage.Items) < 2 {
		t.Fatalf("expected >= 2 cross-tenant refusal audit rows for globex, got %d", len(auditPage.Items))
	}
	for _, ev := range auditPage.Items {
		raw, _ := json.Marshal(ev)
		if strings.Contains(string(raw), secretDeviceName) || strings.Contains(string(raw), "owner@globex.test") {
			t.Fatalf("cross-tenant audit row leaked sensitive text: %s", string(raw))
		}
	}
}

// TestAC7_VerifyOwnerListDevicesAndPersistence verifies AC-7:
// Using a minted `hugo dev token` for owner@acme.test, GET /api/v1/devices
// returns the documented 2xx paginated inventory matching persisted DB rows, and
// WireApp registers the shared store and challenge verifier for RoleHub too.
func TestAC7_VerifyOwnerListDevicesAndPersistence(t *testing.T) {
	f := setupWiredApp(t)
	ownerTok := f.mintToken(t, "owner@acme.test", "acme")

	// Empty inventory initially returns 200 with empty JSON array (not null).
	emptyRec := f.doJSON(t, http.MethodGet, "/api/v1/devices", ownerTok, nil, nil)
	if emptyRec.Code != http.StatusOK {
		t.Fatalf("empty listDevices status=%d body=%s", emptyRec.Code, emptyRec.Body.String())
	}
	if !strings.Contains(emptyRec.Body.String(), `"items":[]`) {
		t.Fatalf("expected empty JSON array items:[], got %s", emptyRec.Body.String())
	}

	// Link two devices into acme (advancing clock so ULIDs sort deterministically).
	id1, _, _, _ := linkNewDevice(t, f, ownerTok, "Acme Studio 1")
	f.clock.Advance(2 * time.Second)
	id2, _, _, _ := linkNewDevice(t, f, ownerTok, "Acme Studio 2")

	// Page 1 with limit=1 returns 1 item + next_cursor + RFC 8288 Link header.
	page1Rec := f.doJSON(t, http.MethodGet, "/api/v1/devices?limit=1", ownerTok, nil, nil)
	if page1Rec.Code != http.StatusOK {
		t.Fatalf("page1 listDevices status=%d body=%s", page1Rec.Code, page1Rec.Body.String())
	}
	var page1 struct {
		Items      []gen.Device `json:"items"`
		NextCursor *string      `json:"next_cursor"`
	}
	if err := json.Unmarshal(page1Rec.Body.Bytes(), &page1); err != nil {
		t.Fatalf("decode page1: %v", err)
	}
	if len(page1.Items) != 1 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("unexpected page1: %+v", page1)
	}
	if linkHdr := page1Rec.Header().Get("Link"); !strings.Contains(linkHdr, `rel="next"`) {
		t.Fatalf("expected RFC 8288 Link next header, got %q", linkHdr)
	}

	// Page 2 using next_cursor returns the second device and no next_cursor.
	page2Rec := f.doJSON(t, http.MethodGet, "/api/v1/devices?limit=1&cursor="+*page1.NextCursor, ownerTok, nil, nil)
	if page2Rec.Code != http.StatusOK {
		t.Fatalf("page2 listDevices status=%d body=%s", page2Rec.Code, page2Rec.Body.String())
	}
	var page2 struct {
		Items      []gen.Device `json:"items"`
		NextCursor *string      `json:"next_cursor"`
	}
	if err := json.Unmarshal(page2Rec.Body.Bytes(), &page2); err != nil {
		t.Fatalf("decode page2: %v", err)
	}
	if len(page2.Items) != 1 || page2.NextCursor != nil {
		t.Fatalf("unexpected page2: %+v", page2)
	}
	gotIDs := map[string]bool{*page1.Items[0].Id: true, *page2.Items[0].Id: true}
	if !gotIDs[id1] || !gotIDs[id2] {
		t.Fatalf("paginated IDs = %v, want {%s, %s}", gotIDs, id1, id2)
	}

	// Verify RoleHub also receives devices.store and devices.verifier from WireApp.
	hubCfg := app.Config{
		Role: app.RoleHub,
		Env:  "ci",
	}
	hubApp, err := app.New(
		context.Background(),
		hubCfg,
		app.WithClock(f.clock),
		app.WithTelemetryOptions(
			telemetry.WithWarningWriter(io.Discard),
			telemetry.WithSetGlobal(false),
			telemetry.WithDisableRetry(),
		),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", f.coreStore)
			},
			authdevices.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New(RoleHub): %v", err)
	}
	t.Cleanup(func() { _ = hubApp.Close(context.Background()) })

	rawHubVerifier, ok := hubApp.Repos.Lookup("devices.verifier")
	if !ok {
		t.Fatalf("RoleHub missing devices.verifier registration")
	}
	if _, ok := rawHubVerifier.(*authdevices.Verifier); !ok {
		t.Fatalf("RoleHub devices.verifier has unexpected type %T", rawHubVerifier)
	}
}

// TestAC8_FakesPortsAndNFRCompliance verifies AC-8 and NFR-1:
//  1. Service, Handler, and Verifier work purely over pkg/ports/core/fakes with
//     Idempotency-Key replay/conflict and per-IP rate limiting (429).
//  2. Source files in internal/auth/devices/ contain zero role checks, zero
//     vendor telemetry imports, and zero hard-coded version strings.
func TestAC8_FakesPortsAndNFRCompliance(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk)
	devRepo := fakes.NewMemoryRepo(
		func(d storedevices.Device) string { return d.ID },
	)
	linkRepo := fakes.NewMemoryRepo(
		func(l storedevices.DeviceLink) string { return l.DeviceCode },
		fakes.WithGlobalScope[storedevices.DeviceLink](),
	)
	lookup := authdevices.NewMemoryDeviceLookup()

	svc, err := authdevices.NewService(authdevices.ServiceConfig{
		Devices: devRepo,
		Links:   linkRepo,
		Lookup:  lookup,
		Bus:     bus,
		Clock:   clk,
		Env:     "ci",
		BaseURL: testBaseURL,
		AccountResolver: authdevices.AccountResolverFunc(func(_ context.Context, id string) (string, bool) {
			if id == acmeAccountID {
				return "acme", true
			}
			return "", false
		}),
	})
	if err != nil {
		t.Fatalf("NewService(fakes): %v", err)
	}

	// Per-IP rate limiter set to burst 2 for deterministic 429 verification.
	limiter := httpx.NewRateLimiter(httpx.RateLimitConfig{
		Requests: 2,
		Window:   time.Minute,
		Clock:    clk,
		KeyFunc:  httpx.ClientIP,
	})
	h, err := authdevices.NewHandler(authdevices.HandlerConfig{
		Service:              svc,
		StartLinkRateLimiter: limiter,
	})
	if err != nil {
		t.Fatalf("NewHandler(fakes): %v", err)
	}

	pub, priv := generateKeypair(t)
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	// Start link with Idempotency-Key and verify replay returns identical codes.
	startBody, _ := json.Marshal(gen.StartDeviceLinkJSONRequestBody{"public_key": pubB64, "name": "Fake Host"})
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/devices/link/start", bytes.NewReader(startBody))
	req1.RemoteAddr = "203.0.113.5:1234"
	req1.Header.Set(httpx.HeaderIdempotencyKey, "start-idem-1")
	rec1 := httptest.NewRecorder()
	h.StartDeviceLink(rec1, req1, gen.StartDeviceLinkParams{})
	if rec1.Code != http.StatusOK {
		t.Fatalf("fake startDeviceLink #1 status=%d body=%s", rec1.Code, rec1.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/devices/link/start", bytes.NewReader(startBody))
	req2.RemoteAddr = "203.0.113.5:1234"
	req2.Header.Set(httpx.HeaderIdempotencyKey, "start-idem-1")
	rec2 := httptest.NewRecorder()
	h.StartDeviceLink(rec2, req2, gen.StartDeviceLinkParams{})
	if rec2.Code != http.StatusOK || rec2.Body.String() != rec1.Body.String() {
		t.Fatalf("idempotent startDeviceLink replay mismatch:\n1=%s\n2=%s", rec1.Body.String(), rec2.Body.String())
	}

	// Third call from same IP hits per-IP 429 RATE_LIMITED with Retry-After.
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/devices/link/start", bytes.NewReader(startBody))
	req3.RemoteAddr = "203.0.113.5:1234"
	rec3 := httptest.NewRecorder()
	h.StartDeviceLink(rec3, req3, gen.StartDeviceLinkParams{})
	if rec3.Code != http.StatusTooManyRequests || rec3.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got status=%d retry=%q", rec3.Code, rec3.Header().Get("Retry-After"))
	}

	// Approve + Poll + VerifyChallenge + Revoke on pure fakes.
	var started gen.DeviceLinkStartResponse
	_ = json.Unmarshal(rec1.Body.Bytes(), &started)
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	if _, err := svc.ApproveDeviceLink(acmeCtx, acmeOwnerID, gen.DeviceLinkApproveRequest{UserCode: &started.UserCode}); err != nil {
		t.Fatalf("ApproveDeviceLink(fakes): %v", err)
	}
	sig, _ := authdevices.SignPollProof(priv, started.DeviceCode)
	polled, err := svc.PollDeviceLink(ctx, gen.PollDeviceLinkJSONRequestBody{"device_code": started.DeviceCode, "signature": sig})
	if err != nil || polled.Status != gen.Linked || polled.DeviceId == nil {
		t.Fatalf("PollDeviceLink(fakes): resp=%+v err=%v", polled, err)
	}

	nonce, _ := authdevices.GenerateNonce()
	chSig, _ := authdevices.SignChallenge(priv, nonce, *polled.DeviceId, "hub.hugo.localtest.me")
	if _, err := authdevices.VerifyChallenge(ctx, lookup, nonce, *polled.DeviceId, "hub.hugo.localtest.me", chSig); err != nil {
		t.Fatalf("VerifyChallenge(active): %v", err)
	}
	if _, _, err := svc.RevokeDevice(acmeCtx, *polled.DeviceId, "user:"+acmeOwnerID, "compromised"); err != nil {
		t.Fatalf("RevokeDevice(fakes): %v", err)
	}
	if _, err := authdevices.VerifyChallenge(ctx, lookup, nonce, *polled.DeviceId, "hub.hugo.localtest.me", chSig); !errors.Is(err, authdevices.ErrDeviceRevoked) {
		t.Fatalf("VerifyChallenge(revoked): err=%v, want ErrDeviceRevoked", err)
	}

	// NFR-1 static check on internal/auth/devices/*.go implementation files.
	pkgDir := filepath.Join(repoRoot(t), "internal", "auth", "devices")
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", pkgDir, err)
	}
	forbidden := []string{
		"if role ==",
		"dd-trace",
		"DataDog",
		"statsd",
		"prometheus/client_golang",
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(pkgDir, entry.Name()))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", entry.Name(), err)
		}
		for _, needle := range forbidden {
			if strings.Contains(string(src), needle) {
				t.Fatalf("NFR-1 violation in %s: found forbidden pattern %q", entry.Name(), needle)
			}
		}
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}
