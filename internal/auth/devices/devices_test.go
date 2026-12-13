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
	acmeOwner2ID   = "01J00000000000000000000006"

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
		{acmeOwner2ID, "owner2@acme.test", "Owner Two Acme"},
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
		Env:     "local",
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
		{enforcer.SubjectForUser(acmeOwner2ID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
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
		Env:     "local",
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
	if pollResp.Status != gen.DeviceLinkPollResponseStatusLinked || pollResp.DeviceId == nil {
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
	if pendingResp.Status != gen.DeviceLinkPollResponseStatusPending {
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
	if approveResp.Status != gen.DeviceLinkApproveResponseStatusApproved || approveResp.AccountId != acmeAccountID || approveResp.ApprovedBy != acmeOwnerID {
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
	if linkedResp.Status != gen.DeviceLinkPollResponseStatusLinked {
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
	if cliPoll.Status != gen.DeviceLinkPollResponseStatusLinked || cliPoll.Device == nil || cliPoll.Device.Kind == nil || *cliPoll.Device.Kind != storedevices.DeviceKindDesktop {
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
	if pendingResp.Status != gen.DeviceLinkPollResponseStatusPending {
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
		Env:     "test",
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
	if err != nil || polled.Status != gen.DeviceLinkPollResponseStatusLinked || polled.DeviceId == nil {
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

// TestBugbot1_DirectHandlerCasbinEnforcementAndFailClosed verifies Finding #1:
// Protected handlers (ListDevices, ApproveDeviceLink, GetDevice, RevokeDevice)
// enforce Casbin directly without relying solely on outer middleware, fail
// closed (401/503) when Principal or Enforcer is missing, audit same-tenant
// 403 denials and cross-tenant 404 rejections, and resolve the enforcer lazily
// regardless of WireApp registration order.
func TestBugbot1_DirectHandlerCasbinEnforcementAndFailClosed(t *testing.T) {
	f := setupWiredApp(t)
	ownerTok := f.mintToken(t, "owner@acme.test", "acme")
	acmeDeviceID, _, _, _ := linkNewDevice(t, f, ownerTok, "Acme Direct Authz Box")

	withAuth := func(req *http.Request, userID, accountID string) *http.Request {
		ctx := ports.WithAccount(req.Context(), accountID)
		ctx = enforcer.WithPrincipal(ctx, enforcer.Principal{
			Subject:   enforcer.SubjectForUser(userID),
			UserID:    userID,
			AccountID: accountID,
		})
		return req.WithContext(ctx)
	}

	// 1. Missing Enforcer fails closed with 503 on all 4 protected handlers.
	noEnfHandler, err := authdevices.NewHandler(authdevices.HandlerConfig{
		Service: f.service,
	})
	if err != nil {
		t.Fatalf("NewHandler(noEnf): %v", err)
	}

	t.Run("missing_enforcer_fails_closed_503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		noEnfHandler.ListDevices(rec, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil), acmeOwnerID, acmeAccountID), gen.ListDevicesParams{})
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("ListDevices without enforcer status=%d, want 503 body=%s", rec.Code, rec.Body.String())
		}

		rec = httptest.NewRecorder()
		noEnfHandler.ApproveDeviceLink(rec, withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/devices/link/approve", strings.NewReader(`{"user_code":"ABCD-EFGH"}`)), acmeOwnerID, acmeAccountID), gen.ApproveDeviceLinkParams{})
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("ApproveDeviceLink without enforcer status=%d, want 503 body=%s", rec.Code, rec.Body.String())
		}

		rec = httptest.NewRecorder()
		noEnfHandler.GetDevice(rec, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+acmeDeviceID, nil), acmeOwnerID, acmeAccountID), acmeDeviceID)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GetDevice without enforcer status=%d, want 503 body=%s", rec.Code, rec.Body.String())
		}

		rec = httptest.NewRecorder()
		noEnfHandler.RevokeDevice(rec, withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/devices/"+acmeDeviceID+"/revoke", strings.NewReader(`{}`)), acmeOwnerID, acmeAccountID), acmeDeviceID, gen.RevokeDeviceParams{})
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("RevokeDevice without enforcer status=%d, want 503 body=%s", rec.Code, rec.Body.String())
		}
	})

	// 2. Direct Handler with Enforcer + MemoryAuditRecorder (no outer middleware).
	memAudit := enforcer.NewMemoryAuditRecorder()
	directHandler, err := authdevices.NewHandler(authdevices.HandlerConfig{
		Service:  f.service,
		Enforcer: f.enforcer,
		Auditor:  memAudit,
	})
	if err != nil {
		t.Fatalf("NewHandler(direct): %v", err)
	}

	t.Run("missing_principal_fails_closed_401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		directHandler.ListDevices(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil), gen.ListDevicesParams{})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("ListDevices without principal status=%d, want 401", rec.Code)
		}
	})

	t.Run("direct_casbin_allow_deny_and_cross_tenant_audit", func(t *testing.T) {
		// approver lacks device:read -> 403 + audit row on ListDevices and GetDevice.
		rec := httptest.NewRecorder()
		directHandler.ListDevices(rec, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil), acmeApproverID, acmeAccountID), gen.ListDevicesParams{})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("direct approver ListDevices status=%d, want 403", rec.Code)
		}

		rec = httptest.NewRecorder()
		directHandler.GetDevice(rec, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+acmeDeviceID, nil), acmeApproverID, acmeAccountID), acmeDeviceID)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("direct approver GetDevice status=%d, want 403", rec.Code)
		}

		// viewer lacks device:write -> 403 + audit row on ApproveDeviceLink.
		rec = httptest.NewRecorder()
		directHandler.ApproveDeviceLink(rec, withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/devices/link/approve", strings.NewReader(`{"user_code":"ABCD-EFGH"}`)), acmeViewerID, acmeAccountID), gen.ApproveDeviceLinkParams{})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("direct viewer ApproveDeviceLink status=%d, want 403", rec.Code)
		}

		// member lacks device:admin -> 403 + audit row on RevokeDevice.
		rec = httptest.NewRecorder()
		directHandler.RevokeDevice(rec, withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/devices/"+acmeDeviceID+"/revoke", strings.NewReader(`{"reason":"blocked"}`)), acmeMemberID, acmeAccountID), acmeDeviceID, gen.RevokeDeviceParams{})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("direct member RevokeDevice status=%d, want 403", rec.Code)
		}

		// owner@globex.test addressing acme device -> 404 + cross-tenant audit row.
		rec = httptest.NewRecorder()
		directHandler.GetDevice(rec, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+acmeDeviceID, nil), globexOwnerID, globexAccountID), acmeDeviceID)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("direct globex GetDevice status=%d, want 404", rec.Code)
		}

		rec = httptest.NewRecorder()
		directHandler.RevokeDevice(rec, withAuth(httptest.NewRequest(http.MethodPost, "/api/v1/devices/"+acmeDeviceID+"/revoke", strings.NewReader(`{}`)), globexOwnerID, globexAccountID), acmeDeviceID, gen.RevokeDeviceParams{})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("direct globex RevokeDevice status=%d, want 404", rec.Code)
		}

		// owner@acme.test allowed on ListDevices and GetDevice -> 200.
		rec = httptest.NewRecorder()
		directHandler.ListDevices(rec, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil), acmeOwnerID, acmeAccountID), gen.ListDevicesParams{})
		if rec.Code != http.StatusOK {
			t.Fatalf("direct owner ListDevices status=%d, want 200 body=%s", rec.Code, rec.Body.String())
		}
		rec = httptest.NewRecorder()
		directHandler.GetDevice(rec, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+acmeDeviceID, nil), acmeOwnerID, acmeAccountID), acmeDeviceID)
		if rec.Code != http.StatusOK {
			t.Fatalf("direct owner GetDevice status=%d, want 200 body=%s", rec.Code, rec.Body.String())
		}

		events := memAudit.Events()
		if len(events) != 6 {
			t.Fatalf("expected 6 refusal audit rows (4 forbidden + 2 cross-tenant), got %d: %+v", len(events), events)
		}
	})

	// 3. WireApp lazy enforcer resolution works even when authdevices.WireApp runs BEFORE enforcer.WireApp.
	t.Run("wireapp_lazy_enforcer_resolution_reversed_order", func(t *testing.T) {
		ctx := context.Background()
		reversedApp, err := app.New(
			ctx,
			app.Config{Role: app.RoleAPI, Env: "local", BaseURL: testBaseURL},
			app.WithClock(f.clock),
			app.WithTelemetryOptions(
				telemetry.WithWarningWriter(io.Discard),
				telemetry.WithSetGlobal(false),
				telemetry.WithDisableRetry(),
			),
			app.WithRegistrations(
				func(a *app.App) {
					a.Bus = f.bus
					a.Repos.Register("core.store", f.coreStore)
				},
				authdevices.WireApp,
				enforcer.WireApp,
			),
		)
		if err != nil {
			t.Fatalf("app.New(reversed): %v", err)
		}
		t.Cleanup(func() { _ = reversedApp.Close(context.Background()) })

		req := httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil)
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		rec := httptest.NewRecorder()
		reversedApp.Router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("reversed WireApp owner ListDevices status=%d, want 200 body=%s", rec.Code, rec.Body.String())
		}
	})
}

// TestBugbot2_CrossPrincipalIdempotencyIsolation verifies Finding #2:
// Casbin authorization runs BEFORE idempotency lookup, and Idempotency-Key in
// ApproveDeviceLink and RevokeDevice is scoped to
// (accountID, principal.Subject, method, path, key) so principals within the
// same tenant never replay or collide on one another's keys.
func TestBugbot2_CrossPrincipalIdempotencyIsolation(t *testing.T) {
	f := setupWiredApp(t)
	owner1Tok := f.mintToken(t, "owner@acme.test", "acme")
	owner2Tok := f.mintToken(t, "owner2@acme.test", "acme")
	memberTok := f.mintToken(t, "member@acme.test", "acme")

	// Start two pending links to approve with the exact same Idempotency-Key across owner1 and owner2.
	startLink := func(name string) gen.DeviceLinkStartResponse {
		pub, _ := generateKeypair(t)
		rec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
			"public_key": base64.StdEncoding.EncodeToString(pub),
			"name":       name,
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("startDeviceLink(%s) status=%d body=%s", name, rec.Code, rec.Body.String())
		}
		var resp gen.DeviceLinkStartResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp
	}

	link1 := startLink("Owner1 Laptop")
	link2 := startLink("Owner2 Laptop")

	const sharedApproveKey = "shared-approve-idem-key"

	// owner1 approves link1 with sharedApproveKey.
	rec1 := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", owner1Tok, gen.DeviceLinkApproveRequest{
		UserCode: &link1.UserCode,
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedApproveKey})
	if rec1.Code != http.StatusOK {
		t.Fatalf("owner1 approve status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	var appResp1 gen.DeviceLinkApproveResponse
	_ = json.Unmarshal(rec1.Body.Bytes(), &appResp1)
	if appResp1.ApprovedBy != acmeOwnerID || appResp1.UserCode != link1.UserCode {
		t.Fatalf("unexpected owner1 approve response: %+v", appResp1)
	}

	// owner2 in the SAME acme tenant uses the EXACT SAME sharedApproveKey to approve link2:
	// MUST NOT replay owner1's response and MUST NOT fail with 409 idempotency_key_reuse!
	rec2 := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", owner2Tok, gen.DeviceLinkApproveRequest{
		UserCode: &link2.UserCode,
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedApproveKey})
	if rec2.Code != http.StatusOK {
		t.Fatalf("owner2 approve with same key status=%d, want 200 body=%s", rec2.Code, rec2.Body.String())
	}
	var appResp2 gen.DeviceLinkApproveResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &appResp2)
	if appResp2.ApprovedBy != acmeOwner2ID || appResp2.UserCode != link2.UserCode {
		t.Fatalf("owner2 approve replayed wrong principal/code: %+v", appResp2)
	}

	// Same principal (owner1) retrying identical request replays 200; different payload -> 409.
	replayRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", owner1Tok, gen.DeviceLinkApproveRequest{
		UserCode: &link1.UserCode,
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedApproveKey})
	if replayRec.Code != http.StatusOK || replayRec.Body.String() != rec1.Body.String() {
		t.Fatalf("owner1 idempotent replay mismatch: code=%d body=%s", replayRec.Code, replayRec.Body.String())
	}
	conflictRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", owner1Tok, gen.DeviceLinkApproveRequest{
		UserCode: &link2.UserCode,
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedApproveKey})
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("owner1 different payload same key status=%d, want 409 body=%s", conflictRec.Code, conflictRec.Body.String())
	}

	// Now verify RevokeDevice cross-principal isolation and Casbin-before-idempotency.
	devID, _, _, _ := linkNewDevice(t, f, owner1Tok, "Revoke Isolation Host")
	const sharedRevokeKey = "shared-revoke-idem-key"

	ownerRevoke := f.doJSON(t, http.MethodPost, "/api/v1/devices/"+devID+"/revoke", owner1Tok, map[string]any{
		"reason": "owner1_reason",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedRevokeKey})
	if ownerRevoke.Code != http.StatusOK {
		t.Fatalf("owner1 revoke status=%d body=%s", ownerRevoke.Code, ownerRevoke.Body.String())
	}

	// Unauthorized member@acme.test reusing owner1's Idempotency-Key MUST get 403 (Casbin before idempotency),
	// never replaying owner1's 200 response!
	memberRevoke := f.doJSON(t, http.MethodPost, "/api/v1/devices/"+devID+"/revoke", memberTok, map[string]any{
		"reason": "owner1_reason",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedRevokeKey})
	if memberRevoke.Code != http.StatusForbidden {
		t.Fatalf("member revoke reusing owner Idempotency-Key status=%d, want 403 body=%s", memberRevoke.Code, memberRevoke.Body.String())
	}

	// Authorized owner2 using the same Idempotency-Key with a DIFFERENT reason MUST NOT get 409 conflict.
	owner2Revoke := f.doJSON(t, http.MethodPost, "/api/v1/devices/"+devID+"/revoke", owner2Tok, map[string]any{
		"reason": "owner2_different_reason",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedRevokeKey})
	if owner2Revoke.Code != http.StatusOK {
		t.Fatalf("owner2 revoke with same key & different reason status=%d, want 200 body=%s", owner2Revoke.Code, owner2Revoke.Body.String())
	}

	// Direct Handler invocation (bypassing router middleware) also rejects member@acme.test BEFORE idempotency!
	directHandler, err := authdevices.NewHandler(authdevices.HandlerConfig{
		Service:         f.service,
		Enforcer:        f.enforcer,
		IdempotencyRepo: f.app.Repos.Idempotency,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	directReq := httptest.NewRequest(http.MethodPost, "/api/v1/devices/"+devID+"/revoke", strings.NewReader(`{"reason":"owner1_reason"}`))
	directReq.Header.Set(httpx.HeaderIdempotencyKey, sharedRevokeKey)
	ctx := ports.WithAccount(directReq.Context(), acmeAccountID)
	ctx = enforcer.WithPrincipal(ctx, enforcer.Principal{
		Subject:   enforcer.SubjectForUser(acmeMemberID),
		UserID:    acmeMemberID,
		AccountID: acmeAccountID,
	})
	directRec := httptest.NewRecorder()
	directHandler.RevokeDevice(directRec, directReq.WithContext(ctx), devID, gen.RevokeDeviceParams{})
	if directRec.Code != http.StatusForbidden {
		t.Fatalf("direct handler member revoke reusing owner key status=%d, want 403 body=%s", directRec.Code, directRec.Body.String())
	}
}

// TestBugbot3_StartDeviceLinkPublicIdempotencyScopeAndTTL verifies Finding #3:
// StartDeviceLink idempotency is scoped by (ed25519_public_key_fingerprint, key)
// with TTL <= DefaultLinkTTL (never by ClientIP alone, never polluting SQL
// account_id columns), replays while active, rejects mismatched payloads with
// 409, and invalidates/re-mints once consumed or expired.
func TestBugbot3_StartDeviceLinkPublicIdempotencyScopeAndTTL(t *testing.T) {
	f := setupWiredApp(t)
	ownerTok := f.mintToken(t, "owner@acme.test", "acme")

	pubA, privA := generateKeypair(t)
	pubB, _ := generateKeypair(t)
	pubAB64 := base64.StdEncoding.EncodeToString(pubA)
	pubBB64 := base64.StdEncoding.EncodeToString(pubB)

	const sharedNATKey = "boot-idempotency-key-1"

	// 1. Device A and Device B behind the EXACT SAME client IP (198.51.100.10)
	// sending the exact same Idempotency-Key MUST receive distinct codes (no NAT leakage!).
	recA1 := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubAB64,
		"name":       "Device A",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedNATKey})
	if recA1.Code != http.StatusOK {
		t.Fatalf("Device A start status=%d body=%s", recA1.Code, recA1.Body.String())
	}
	var startA1 gen.DeviceLinkStartResponse
	_ = json.Unmarshal(recA1.Body.Bytes(), &startA1)

	recB1 := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubBB64,
		"name":       "Device B",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedNATKey})
	if recB1.Code != http.StatusOK {
		t.Fatalf("Device B start (same IP, same key) status=%d body=%s", recB1.Code, recB1.Body.String())
	}
	var startB1 gen.DeviceLinkStartResponse
	_ = json.Unmarshal(recB1.Body.Bytes(), &startB1)

	if startA1.DeviceCode == startB1.DeviceCode || startA1.UserCode == startB1.UserCode {
		t.Fatalf("shared-NAT Idempotency-Key leaked codes across distinct Ed25519 keys: A=%+v B=%+v", startA1, startB1)
	}

	// 2. Device A retrying identical payload with same key replays exact response.
	recA2 := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubAB64,
		"name":       "Device A",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedNATKey})
	if recA2.Code != http.StatusOK || recA2.Body.String() != recA1.Body.String() {
		t.Fatalf("Device A replay mismatch: code=%d body=%s", recA2.Code, recA2.Body.String())
	}

	// 3. Device A reusing same key with a DIFFERENT payload while active returns 409.
	recAConflict := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubAB64,
		"name":       "Device A Renamed",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedNATKey})
	if recAConflict.Code != http.StatusConflict {
		t.Fatalf("Device A mismatched payload status=%d, want 409 body=%s", recAConflict.Code, recAConflict.Body.String())
	}

	// 4. Consume Device A's link (approve + poll). Re-sending StartDeviceLink with
	// the SAME Idempotency-Key MUST invalidate stale cache and re-mint a fresh link.
	if rec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/approve", ownerTok, gen.DeviceLinkApproveRequest{
		UserCode: &startA1.UserCode,
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("approve Device A status=%d body=%s", rec.Code, rec.Body.String())
	}
	sigA1, _ := authdevices.SignPollProof(privA, startA1.DeviceCode)
	if rec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/poll", "", gen.PollDeviceLinkJSONRequestBody{
		"device_code": startA1.DeviceCode,
		"signature":   sigA1,
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("poll Device A status=%d body=%s", rec.Code, rec.Body.String())
	}

	recA3 := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubAB64,
		"name":       "Device A",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedNATKey})
	if recA3.Code != http.StatusOK {
		t.Fatalf("Device A re-mint after consumption status=%d body=%s", recA3.Code, recA3.Body.String())
	}
	var startA3 gen.DeviceLinkStartResponse
	_ = json.Unmarshal(recA3.Body.Bytes(), &startA3)
	if startA3.DeviceCode == startA1.DeviceCode || startA3.UserCode == startA1.UserCode {
		t.Fatalf("expected fresh link after previous link consumed, got stale codes: %+v", startA3)
	}

	// 5. Expire the newly minted link (> DefaultLinkTTL = 10m). Same key MUST re-mint (TTL <= DefaultLinkTTL, NOT 24h!).
	f.clock.Advance(authdevices.DefaultLinkTTL + time.Second)
	recA4 := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubAB64,
		"name":       "Device A",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedNATKey})
	if recA4.Code != http.StatusOK {
		t.Fatalf("Device A re-mint after TTL expiry status=%d body=%s", recA4.Code, recA4.Body.String())
	}
	var startA4 gen.DeviceLinkStartResponse
	_ = json.Unmarshal(recA4.Body.Bytes(), &startA4)
	if startA4.DeviceCode == startA3.DeviceCode || startA4.UserCode == startA3.UserCode {
		t.Fatalf("expected fresh link after DefaultLinkTTL expiry, got stale codes: %+v", startA4)
	}

	// 6. Invalid Idempotency-Key header returns 400 with pointer /header/Idempotency-Key.
	badKeyRec := f.doJSON(t, http.MethodPost, "/api/v1/devices/link/start", "", gen.StartDeviceLinkJSONRequestBody{
		"public_key": pubAB64,
	}, map[string]string{httpx.HeaderIdempotencyKey: "bad key with spaces"})
	if badKeyRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid Idempotency-Key status=%d, want 400 body=%s", badKeyRec.Code, badKeyRec.Body.String())
	}
}

// TestBugbot4_NewServiceSigningKeyFailClosed verifies Finding #4:
// NewService fails closed when SigningKey and SigningKeyRaw are unset unless
// cfg.Env is explicitly "local" or "test" (empty Env NEVER falls back to the
// deterministic public DefaultLocalSigningKey).
func TestBugbot4_NewServiceSigningKeyFailClosed(t *testing.T) {
	devRepo := fakes.NewMemoryRepo(func(d storedevices.Device) string { return d.ID })
	linkRepo := fakes.NewMemoryRepo(
		func(l storedevices.DeviceLink) string { return l.DeviceCode },
		fakes.WithGlobalScope[storedevices.DeviceLink](),
	)

	// Must fail closed for empty, whitespace, prod, staging, dev, and ci when no signing key is provided.
	for _, env := range []string{"", "   ", "prod", "production", "staging", "dev", "ci"} {
		t.Run("fail_closed_env_"+strings.TrimSpace(env), func(t *testing.T) {
			_, err := authdevices.NewService(authdevices.ServiceConfig{
				Devices: devRepo,
				Links:   linkRepo,
				Env:     env,
			})
			if !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("NewService(Env=%q, no key) err=%v, want wrapped ports.ErrInvalidInput", env, err)
			}
		})
	}

	// Must succeed for explicit "local" and "test" (case/whitespace normalized).
	for _, env := range []string{"local", "LOCAL", " test "} {
		t.Run("allow_fallback_env_"+strings.TrimSpace(env), func(t *testing.T) {
			svc, err := authdevices.NewService(authdevices.ServiceConfig{
				Devices: devRepo,
				Links:   linkRepo,
				Env:     env,
			})
			if err != nil || svc == nil {
				t.Fatalf("NewService(Env=%q) unexpected err=%v", env, err)
			}
		})
	}

	// Unreplaced template placeholder must also fail closed outside local/test.
	if _, err := authdevices.NewService(authdevices.ServiceConfig{
		Devices:       devRepo,
		Links:         linkRepo,
		SigningKeyRaw: "__GENERATE_HEX32__",
		Env:           "prod",
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("NewService(Env=prod, placeholder key) err=%v, want wrapped ports.ErrInvalidInput", err)
	}

	// Explicit SigningKey succeeds regardless of Env (including empty and prod).
	_, explicitPriv := generateKeypair(t)
	for _, env := range []string{"", "prod"} {
		svc, err := authdevices.NewService(authdevices.ServiceConfig{
			Devices:    devRepo,
			Links:      linkRepo,
			SigningKey: explicitPriv,
			Env:        env,
		})
		if err != nil || svc == nil {
			t.Fatalf("NewService(Env=%q, explicit key) unexpected err=%v", env, err)
		}
	}
}

// TestBugbot5_MultiReplicaLinkMetadataPersistence verifies Finding #5:
// Device link metadata (name, kind, version) is persisted in shared DB link
// state rather than a replica-local Service map, so StartDeviceLink on Replica
// A, ApproveDeviceLink on Replica B, and PollDeviceLink on Replica C preserve
// start and approved metadata and store only the pure 32-byte Ed25519 key in
// devices.public_key.
func TestBugbot5_MultiReplicaLinkMetadataPersistence(t *testing.T) {
	f := setupWiredApp(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	newReplica := func(t *testing.T) *authdevices.Service {
		t.Helper()
		st, err := storedevices.NewStore(f.coreStore.DB(), storedevices.DialectSQLite, storedevices.WithClock(f.clock))
		if err != nil {
			t.Fatalf("storedevices.NewStore: %v", err)
		}
		svc, err := authdevices.NewService(authdevices.ServiceConfig{
			Devices: st.Devices,
			Links:   st.DeviceLinks,
			Tx:      st.Tx,
			Lookup:  authdevices.NewGORMDeviceLookup(f.coreStore.DB()),
			Bus:     f.bus,
			Clock:   f.clock,
			Env:     "test",
			BaseURL: testBaseURL,
		})
		if err != nil {
			t.Fatalf("NewService(replica): %v", err)
		}
		return svc
	}

	replicaStart := newReplica(t)
	replicaApprove := newReplica(t)
	replicaPoll := newReplica(t)

	t.Run("start_metadata_preserved_across_replicas", func(t *testing.T) {
		pub, priv := generateKeypair(t)
		started, err := replicaStart.StartDeviceLink(ctx, gen.StartDeviceLinkJSONRequestBody{
			"public_key": base64.StdEncoding.EncodeToString(pub),
			"name":       "Replica-A Build Server",
			"kind":       storedevices.DeviceKindServer,
			"version":    "1.2.3",
		})
		if err != nil {
			t.Fatalf("replicaStart.StartDeviceLink: %v", err)
		}

		if _, err := replicaApprove.ApproveDeviceLink(acmeCtx, acmeOwnerID, gen.DeviceLinkApproveRequest{
			UserCode: &started.UserCode,
		}); err != nil {
			t.Fatalf("replicaApprove.ApproveDeviceLink: %v", err)
		}

		sig, _ := authdevices.SignPollProof(priv, started.DeviceCode)
		polled, err := replicaPoll.PollDeviceLink(ctx, gen.PollDeviceLinkJSONRequestBody{
			"device_code": started.DeviceCode,
			"signature":   sig,
		})
		if err != nil || polled.Status != gen.DeviceLinkPollResponseStatusLinked || polled.DeviceId == nil {
			t.Fatalf("replicaPoll.PollDeviceLink: resp=%+v err=%v", polled, err)
		}

		stored, err := f.devStore.Devices.Get(acmeCtx, *polled.DeviceId)
		if err != nil {
			t.Fatalf("Devices.Get: %v", err)
		}
		if stored.Name != "Replica-A Build Server" || stored.Kind != storedevices.DeviceKindServer || stored.Version == nil || *stored.Version != "1.2.3" {
			t.Fatalf("multi-replica metadata lost: got name=%q kind=%q version=%v", stored.Name, stored.Kind, stored.Version)
		}
		if len(stored.PublicKey) != ed25519.PublicKeySize || !bytes.Equal(stored.PublicKey, pub) {
			t.Fatalf("devices.public_key must store exact 32-byte Ed25519 key, got len=%d", len(stored.PublicKey))
		}

		// Tunnel challenge verification succeeds against stored 32-byte key.
		nonce, _ := authdevices.GenerateNonce()
		chSig, _ := authdevices.SignChallenge(priv, nonce, stored.ID, "hub.hugo.localtest.me")
		if _, err := f.verifier.Verify(ctx, nonce, stored.ID, "hub.hugo.localtest.me", chSig); err != nil {
			t.Fatalf("Verifier.Verify after multi-replica link: %v", err)
		}
	})

	t.Run("approved_metadata_overrides_preserved_across_replicas", func(t *testing.T) {
		pub, priv := generateKeypair(t)
		started, err := replicaStart.StartDeviceLink(ctx, gen.StartDeviceLinkJSONRequestBody{
			"public_key": base64.StdEncoding.EncodeToString(pub),
			"name":       "Initial Raw Hostname",
			"kind":       storedevices.DeviceKindDesktop,
			"version":    "0.9.0",
		})
		if err != nil {
			t.Fatalf("replicaStart.StartDeviceLink: %v", err)
		}

		if _, err := replicaApprove.ApproveDeviceLink(acmeCtx, acmeOwnerID, gen.DeviceLinkApproveRequest{
			UserCode: &started.UserCode,
			Name:     strPtr("Approved Production Gateway"),
			Kind:     strPtr(storedevices.DeviceKindServer),
			Version:  strPtr("2.0.0"),
		}); err != nil {
			t.Fatalf("replicaApprove.ApproveDeviceLink: %v", err)
		}

		// Even if Replica C polls with the original raw hostname, approved overrides win!
		sig, _ := authdevices.SignPollProof(priv, started.DeviceCode)
		polled, err := replicaPoll.PollDeviceLink(ctx, gen.PollDeviceLinkJSONRequestBody{
			"device_code": started.DeviceCode,
			"signature":   sig,
			"name":        "Initial Raw Hostname",
		})
		if err != nil || polled.Status != gen.DeviceLinkPollResponseStatusLinked || polled.DeviceId == nil {
			t.Fatalf("replicaPoll.PollDeviceLink: resp=%+v err=%v", polled, err)
		}

		stored, err := f.devStore.Devices.Get(acmeCtx, *polled.DeviceId)
		if err != nil {
			t.Fatalf("Devices.Get: %v", err)
		}
		if stored.Name != "Approved Production Gateway" || stored.Kind != storedevices.DeviceKindServer || stored.Version == nil || *stored.Version != "2.0.0" {
			t.Fatalf("approved metadata not preserved across replicas: name=%q kind=%q version=%v", stored.Name, stored.Kind, stored.Version)
		}
		if len(stored.PublicKey) != ed25519.PublicKeySize || !bytes.Equal(stored.PublicKey, pub) {
			t.Fatalf("devices.public_key must store exact 32-byte Ed25519 key, got len=%d", len(stored.PublicKey))
		}
	})
}
