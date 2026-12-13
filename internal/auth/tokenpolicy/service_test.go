package tokenpolicy

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	storetp "github.com/hugo-ai/hugo/internal/store/tokenpolicy"
)

type testFixture struct {
	svc        *Service
	store      *storetp.Store
	db         *gorm.DB
	notifier   *MemoryReauthNotifier
	now        time.Time
	accountID  string
	userID     string
	deviceID   string
	devicePub  ed25519.PublicKey
	devicePriv ed25519.PrivateKey
}

func newTestFixture(t *testing.T) *testFixture {
	t.Helper()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	db, err := gorm.Open(corestore.NewSQLiteDialector("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{
		Logger: logger.Discard,
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	ctx := context.Background()
	if err := corestore.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("corestore MigrateSQLite: %v", err)
	}
	botRunner, err := migrate.NewBot(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := botRunner.Up(ctx); err != nil {
		t.Fatalf("botRunner.Up: %v", err)
	}
	if err := storedevices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices MigrateSQLiteCloudTables: %v", err)
	}
	tpStore, err := storetp.OpenGORM(ctx, db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("tokenpolicy OpenGORM: %v", err)
	}

	acctID := "01J00000000000000000000010"
	userID := "01J00000000000000000000001"
	devID := "01J00000000000000000000105"
	dn := "Owner Acme"
	if err := db.Create(&corestore.Account{ID: acctID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now}).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	if err := db.Create(&corestore.User{ID: userID, Email: "owner@acme.test", DisplayName: &dn, AuthType: "sso", Status: "active", CreatedAt: now}).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := db.Create(&corestore.Membership{ID: "01J00000000000000000000011", AccountID: acctID, UserID: userID, CreatedAt: now}).Error; err != nil {
		t.Fatalf("seed membership: %v", err)
	}
	if err := db.Create(&corestore.Grant{ID: "01J00000000000000000000012", AccountID: acctID, UserID: userID, Role: "owner", ScopeType: "account", ScopeID: acctID, GrantedBy: userID, CreatedAt: now}).Error; err != nil {
		t.Fatalf("seed grant: %v", err)
	}

	devPub, devPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate device key: %v", err)
	}
	if err := db.Table("devices").Create(map[string]any{
		"id":         devID,
		"account_id": acctID,
		"name":       "Atlas Companion Box",
		"kind":       "companion",
		"public_key": []byte(devPub),
		"created_at": now,
	}).Error; err != nil {
		t.Fatalf("seed device: %v", err)
	}

	f := &testFixture{
		store:      tpStore,
		db:         db,
		notifier:   NewMemoryReauthNotifier(),
		now:        now,
		accountID:  acctID,
		userID:     userID,
		deviceID:   devID,
		devicePub:  devPub,
		devicePriv: devPriv,
	}
	svc, err := NewService(Config{
		Store:    tpStore,
		CoreDB:   db,
		Notifier: f.notifier,
		Clock:    func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	f.svc = svc
	return f
}

func signArbitraryJWT(t *testing.T, priv ed25519.PrivateKey, claims any) string {
	t.Helper()
	hdr := dev.Header{Alg: "EdDSA", Typ: "JWT", Kid: dev.KeyID(priv.Public().(ed25519.PublicKey))}
	hb, err := json.Marshal(hdr)
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	cb, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	input := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(cb)
	sig := ed25519.Sign(priv, []byte(input))
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestPlatformBoundsAndClamping(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	// Exceeding platform ceiling must return ValidationError (422).
	_, err := f.svc.PutTenantPolicy(ctx, f.accountID, f.userID, gen.TokenClassSubagentWorker, gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   900,
		MaxLifetimeSeconds: 9999999, // > 604800 platform ceiling
		IdleExpirySeconds:  3600,
	})
	var valErr *ValidationError
	if !errors.As(err, &valErr) || valErr.Pointer != "/max_lifetime_seconds" {
		t.Fatalf("expected ValidationError on /max_lifetime_seconds, got %v", err)
	}

	// Below platform min_access_ttl_seconds must return ValidationError (422).
	_, err = f.svc.PutTenantPolicy(ctx, f.accountID, f.userID, gen.TokenClassCompanionDaemon, gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   120, // < 300 platform min
		MaxLifetimeSeconds: 86400,
		IdleExpirySeconds:  3600,
	})
	if !errors.As(err, &valErr) || valErr.Pointer != "/access_ttl_seconds" {
		t.Fatalf("expected ValidationError on /access_ttl_seconds, got %v", err)
	}

	// Within bounds succeeds and newly issued session respects configured TTLs.
	notifyBefore := int64(300)
	saved, err := f.svc.PutTenantPolicy(ctx, f.accountID, f.userID, gen.TokenClassCompanionDaemon, gen.TokenPolicyPutRequest{
		AccessTtlSeconds:          1800,
		MaxLifetimeSeconds:        86400,
		IdleExpirySeconds:         7200,
		ReauthNotifyBeforeSeconds: &notifyBefore,
	})
	if err != nil {
		t.Fatalf("PutTenantPolicy valid: %v", err)
	}
	if saved.AccessTtlSeconds != 1800 || saved.MaxLifetimeSeconds != 86400 || saved.IdleExpirySeconds != 7200 {
		t.Fatalf("unexpected saved policy: %+v", saved)
	}

	sess, err := f.svc.IssueClassSession(ctx, SessionIssueInput{
		AccountID:   f.accountID,
		AccountSlug: "acme",
		UserID:      f.userID,
		Email:       "owner@acme.test",
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceID:    f.deviceID,
	})
	if err != nil {
		t.Fatalf("IssueClassSession: %v", err)
	}
	if sess.TokenClass == nil || *sess.TokenClass != gen.TokenClassCompanionDaemon {
		t.Fatalf("expected token_class=companion_daemon, got %v", sess.TokenClass)
	}
	if sess.ExpiresAt == nil || !sess.ExpiresAt.Equal(f.now.Add(1800*time.Second)) {
		t.Fatalf("expected expires_at=%s, got %v", f.now.Add(1800*time.Second), sess.ExpiresAt)
	}
	if sess.MaxExpiresAt == nil || !sess.MaxExpiresAt.Equal(f.now.Add(86400*time.Second)) {
		t.Fatalf("expected max_expires_at=%s, got %v", f.now.Add(86400*time.Second), sess.MaxExpiresAt)
	}
	if sess.IdleExpiresAt == nil || !sess.IdleExpiresAt.Equal(f.now.Add(7200*time.Second)) {
		t.Fatalf("expected idle_expires_at=%s, got %v", f.now.Add(7200*time.Second), sess.IdleExpiresAt)
	}

	// Verify signed EdDSA access JWT exp matches expires_at.
	_, claims, err := dev.VerifyToken(*sess.AccessToken, f.svc.PublicKey(), f.now)
	if err != nil {
		t.Fatalf("VerifyToken: %v", err)
	}
	if claims.Expires != f.now.Add(1800*time.Second).Unix() {
		t.Fatalf("expected JWT exp=%d, got %d", f.now.Add(1800*time.Second).Unix(), claims.Expires)
	}

	// Advance clock past idle_expires_at and verify RefreshClassSession demands reauth.
	f.now = f.now.Add(7201 * time.Second)
	if _, err := f.svc.RefreshClassSession(ctx, *sess.RefreshToken); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("expected ErrReauthRequired after idle expiry, got %v", err)
	}
}

func TestAC1_NotifyBeforeDefaultClampedToAccessTTL(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	// Omitting reauth_notify_before_seconds with access_ttl_seconds=120 (< platform default grace 300)
	// must clamp the default to 120 instead of returning 422.
	saved, err := f.svc.PutTenantPolicy(ctx, f.accountID, f.userID, gen.TokenClassWebSession, gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   120,
		MaxLifetimeSeconds: 3600,
		IdleExpirySeconds:  1800,
	})
	if err != nil {
		t.Fatalf("PutTenantPolicy with omitted reauth_notify_before_seconds: %v", err)
	}
	if saved.ReauthNotifyBeforeSeconds != 120 {
		t.Fatalf("effective ReauthNotifyBeforeSeconds = %d, want 120", saved.ReauthNotifyBeforeSeconds)
	}

	// Explicit out-of-range value (> access_ttl_seconds) still returns 422.
	explicitTooLarge := int64(300)
	_, err = f.svc.PutTenantPolicy(ctx, f.accountID, f.userID, gen.TokenClassWebSession, gen.TokenPolicyPutRequest{
		AccessTtlSeconds:          120,
		MaxLifetimeSeconds:        3600,
		IdleExpirySeconds:         1800,
		ReauthNotifyBeforeSeconds: &explicitTooLarge,
	})
	var valErr *ValidationError
	if !errors.As(err, &valErr) || valErr.Pointer != "/reauth_notify_before_seconds" {
		t.Fatalf("expected ValidationError on /reauth_notify_before_seconds, got %v", err)
	}

	// EffectiveTokenPolicy also clamps the no-tenant branch when platform grace > default access TTL.
	plat := CanonicalPlatformDefaults(f.now)[storetp.ClassWebSession]
	plat.DefaultAccessTTLSec = 120
	plat.ReauthGraceSec = 300
	eff := EffectiveTokenPolicy(nil, plat)
	if eff.ReauthNotifyBeforeSeconds != 120 {
		t.Fatalf("no-tenant EffectiveTokenPolicy notifyBefore = %d, want 120", eff.ReauthNotifyBeforeSeconds)
	}
}

func TestAC1_RefreshUpdatesDeviceExpiryAndFlagsReauth(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	// Set companion_daemon policy: access=1800s, idle=7200s, max=86400s.
	_, err := f.svc.PutTenantPolicy(ctx, f.accountID, f.userID, gen.TokenClassCompanionDaemon, gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   1800,
		MaxLifetimeSeconds: 86400,
		IdleExpirySeconds:  7200,
	})
	if err != nil {
		t.Fatalf("PutTenantPolicy: %v", err)
	}

	sess, err := f.svc.IssueClassSession(ctx, SessionIssueInput{
		AccountID:   f.accountID,
		AccountSlug: "acme",
		UserID:      f.userID,
		Email:       "owner@acme.test",
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceID:    f.deviceID,
	})
	if err != nil {
		t.Fatalf("IssueClassSession: %v", err)
	}

	// Advance 1000s and refresh: device expiries must advance with the rotated session.
	f.now = f.now.Add(1000 * time.Second)
	refreshed, err := f.svc.RefreshClassSession(ctx, *sess.RefreshToken)
	if err != nil {
		t.Fatalf("RefreshClassSession: %v", err)
	}
	devMeta, err := f.store.GetDeviceMetadata(ctx, f.accountID, f.deviceID)
	if err != nil {
		t.Fatalf("GetDeviceMetadata after refresh: %v", err)
	}
	if devMeta.TokenExpiresAt == nil || !devMeta.TokenExpiresAt.Equal(*refreshed.ExpiresAt) {
		t.Fatalf("device token_expires_at = %v, want %v", devMeta.TokenExpiresAt, refreshed.ExpiresAt)
	}
	if devMeta.TokenIdleExpiresAt == nil || !devMeta.TokenIdleExpiresAt.Equal(*refreshed.IdleExpiresAt) {
		t.Fatalf("device token_idle_expires_at = %v, want %v", devMeta.TokenIdleExpiresAt, refreshed.IdleExpiresAt)
	}
	if devMeta.ReauthRequired {
		t.Fatalf("expected device reauth_required=false after healthy refresh")
	}

	// Advance past idle expiry: RefreshClassSession refuses and flags device reauth_required
	// WITHOUT wiping existing token_*_expires_at columns.
	f.now = f.now.Add(7201 * time.Second)
	if _, err := f.svc.RefreshClassSession(ctx, *refreshed.RefreshToken); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("expected ErrReauthRequired, got %v", err)
	}
	devMetaAfterRefusal, err := f.store.GetDeviceMetadata(ctx, f.accountID, f.deviceID)
	if err != nil {
		t.Fatalf("GetDeviceMetadata after refusal: %v", err)
	}
	if !devMetaAfterRefusal.ReauthRequired || ptrStr(devMetaAfterRefusal.ReauthReason) != "idle_expired" {
		t.Fatalf("expected device reauth_required=true reason=idle_expired, got %+v", devMetaAfterRefusal)
	}
	if devMetaAfterRefusal.TokenExpiresAt == nil || !devMetaAfterRefusal.TokenExpiresAt.Equal(*refreshed.ExpiresAt) {
		t.Fatalf("refusal wiped device token_expires_at: got %v, want %v", devMetaAfterRefusal.TokenExpiresAt, refreshed.ExpiresAt)
	}

	// CreateReauthRequest must also preserve existing device token_*_expires_at columns.
	runID := "01J00000000000000000000601"
	proof := SignDeviceReauthProof(f.devicePriv, gen.TokenClassCompanionDaemon, f.deviceID, runID, "token_expired")
	if _, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &proof,
	}, ""); err != nil {
		t.Fatalf("CreateReauthRequest: %v", err)
	}
	devMetaAfterReq, err := f.store.GetDeviceMetadata(ctx, f.accountID, f.deviceID)
	if err != nil {
		t.Fatalf("GetDeviceMetadata after CreateReauthRequest: %v", err)
	}
	if devMetaAfterReq.TokenExpiresAt == nil || devMetaAfterReq.TokenMaxExpiresAt == nil || devMetaAfterReq.TokenIdleExpiresAt == nil {
		t.Fatalf("CreateReauthRequest nulled device token_*_expires_at: %+v", devMetaAfterReq)
	}
}

func TestAC3_NewServiceRequiresSigningKeyOutsideLocal(t *testing.T) {
	f := newTestFixture(t)
	if _, err := NewService(Config{
		Store:  f.store,
		CoreDB: f.db,
		Env:    "prod",
	}); err == nil {
		t.Fatal("expected NewService without PrivateKey in prod to fail closed")
	}
	if _, err := NewService(Config{
		Store:  f.store,
		CoreDB: f.db,
		Env:    "",
	}); err != nil {
		t.Fatalf("expected NewService with empty Env (defaults to local) to succeed, got %v", err)
	}
}

func TestAC3_ReauthProofRejectsShortMsgReplay(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	// Static prefix+deviceID shortMsg must be rejected (replayable bearer removed).
	shortSig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(f.devicePriv, []byte(ReauthProofPrefix+f.deviceID)))
	runID := "01J00000000000000000000601"
	_, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &shortSig,
	}, "")
	if !errors.Is(err, storetp.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for shortMsg signature, got %v", err)
	}
}

func TestAC3_ReauthProofRejectsRevokedSession(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	sess, err := f.svc.IssueClassSession(ctx, SessionIssueInput{
		AccountID:   f.accountID,
		AccountSlug: "acme",
		UserID:      f.userID,
		Email:       "owner@acme.test",
		TokenClass:  gen.TokenClassSubagentWorker,
	})
	if err != nil {
		t.Fatalf("IssueClassSession: %v", err)
	}

	// Explicitly revoke the session.
	revokedAt := f.now.Add(time.Minute)
	if err := f.db.Table("sessions").Where("id = ?", *sess.SessionId).Update("revoked_at", revokedAt).Error; err != nil {
		t.Fatalf("revoke session: %v", err)
	}

	_, err = f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass: gen.TokenClassSubagentWorker,
		SessionId:  sess.SessionId,
		Reason:     "token_expired",
		Proof:      sess.AccessToken,
	}, "")
	if !errors.Is(err, storetp.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for revoked session JWT, got %v", err)
	}
}

func TestAC3_ReauthProofRejectsTestSessionInProd(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	_, prodPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	prodSvc, err := NewService(Config{
		Store:      f.store,
		CoreDB:     f.db,
		PrivateKey: prodPriv,
		Issuer:     "https://api.hugo.example",
		Audience:   dev.DefaultAudience,
		Env:        "prod",
		BaseURL:    "https://api.hugo.example",
		Clock:      func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatalf("NewService(prod): %v", err)
	}

	sess, err := prodSvc.IssueClassSession(ctx, SessionIssueInput{
		AccountID:   f.accountID,
		AccountSlug: "acme",
		UserID:      f.userID,
		Email:       "owner@acme.test",
		TokenClass:  gen.TokenClassSubagentWorker,
	})
	if err != nil {
		t.Fatalf("IssueClassSession: %v", err)
	}

	testSessionJWT := signArbitraryJWT(t, prodPriv, dev.Claims{
		Issuer:   "https://api.hugo.example",
		Audience: dev.DefaultAudience,
		Subject:  "user:" + f.userID,
		Acct:     f.accountID,
		Session:  *sess.SessionId,
		Env:      "prod",
		TokenUse: dev.TokenUseTestSession,
		IssuedAt: f.now.Add(-2 * time.Hour).Unix(),
		Expires:  f.now.Add(-time.Hour).Unix(),
	})

	_, err = prodSvc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass: gen.TokenClassSubagentWorker,
		SessionId:  sess.SessionId,
		Reason:     "token_expired",
		Proof:      &testSessionJWT,
	}, "")
	if !errors.Is(err, storetp.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for test_session JWT in prod, got %v", err)
	}
}

func TestAC3_ReauthProofRejectsNonUserSubject(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	sess, err := f.svc.IssueClassSession(ctx, SessionIssueInput{
		AccountID:   f.accountID,
		AccountSlug: "acme",
		UserID:      f.userID,
		Email:       "owner@acme.test",
		TokenClass:  gen.TokenClassSubagentWorker,
	})
	if err != nil {
		t.Fatalf("IssueClassSession: %v", err)
	}

	badSubjects := []string{
		f.userID,             // missing user: prefix
		"device:" + f.userID, // wrong prefix
		"key:" + f.userID,    // wrong prefix
		"user:short",         // not 26 chars
	}
	for _, sub := range badSubjects {
		tok := signArbitraryJWT(t, dev.DefaultLocalSigningKey(), dev.Claims{
			Issuer:   dev.DefaultIssuer,
			Audience: dev.DefaultAudience,
			Subject:  sub,
			Acct:     f.accountID,
			Session:  *sess.SessionId,
			Env:      "local",
			TokenUse: TokenUseSession,
			IssuedAt: f.now.Add(-2 * time.Hour).Unix(),
			Expires:  f.now.Add(-time.Hour).Unix(),
		})
		_, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
			TokenClass: gen.TokenClassSubagentWorker,
			SessionId:  sess.SessionId,
			Reason:     "token_expired",
			Proof:      &tok,
		}, "")
		if !errors.Is(err, storetp.ErrInvalidCredentials) {
			t.Fatalf("subject %q: expected ErrInvalidCredentials, got %v", sub, err)
		}
	}
}

func TestAC3_ReauthProofDeviceCredentialPkMismatch(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	pkSum := sha256.Sum256(f.devicePub)
	goodPKHex := hex.EncodeToString(pkSum[:])
	wrongPKHex := hex.EncodeToString(sha256.New().Sum(nil))

	// Mismatched pk_sha256 must return 401 ErrInvalidCredentials.
	badDevJWT := signArbitraryJWT(t, dev.DefaultLocalSigningKey(), authdevices.DeviceCredentialClaims{
		Issuer:    dev.DefaultIssuer,
		Subject:   "device:" + f.deviceID,
		Audience:  authdevices.DeviceCredentialAudience,
		AccountID: f.accountID,
		DeviceID:  f.deviceID,
		PKSHA256:  wrongPKHex,
		TokenUse:  authdevices.TokenUseDevice,
		IssuedAt:  f.now.Add(-48 * time.Hour).Unix(),
		ExpiresAt: f.now.Add(-time.Hour).Unix(),
	})
	if _, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass: gen.TokenClassCompanionDaemon,
		DeviceId:   &f.deviceID,
		Reason:     "token_expired",
		Proof:      &badDevJWT,
	}, ""); !errors.Is(err, storetp.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for mismatched pk_sha256, got %v", err)
	}

	// Matching pk_sha256 (even with expired exp) succeeds on Path A2.
	goodDevJWT := signArbitraryJWT(t, dev.DefaultLocalSigningKey(), authdevices.DeviceCredentialClaims{
		Issuer:    dev.DefaultIssuer,
		Subject:   "device:" + f.deviceID,
		Audience:  authdevices.DeviceCredentialAudience,
		AccountID: f.accountID,
		DeviceID:  f.deviceID,
		PKSHA256:  goodPKHex,
		TokenUse:  authdevices.TokenUseDevice,
		IssuedAt:  f.now.Add(-48 * time.Hour).Unix(),
		ExpiresAt: f.now.Add(-time.Hour).Unix(),
	})
	created, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass: gen.TokenClassCompanionDaemon,
		DeviceId:   &f.deviceID,
		Reason:     "token_expired",
		Proof:      &goodDevJWT,
	}, "")
	if err != nil {
		t.Fatalf("expected valid DeviceCredentialClaims JWT to succeed, got %v", err)
	}
	if created.RequestId == "" || created.PollSecret == "" {
		t.Fatalf("unexpected created response: %+v", created)
	}
}

func TestAC3_ReauthProofRemovedMember401(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	// Issue a valid session while member is active, then remove membership.
	sess, err := f.svc.IssueClassSession(ctx, SessionIssueInput{
		AccountID:   f.accountID,
		AccountSlug: "acme",
		UserID:      f.userID,
		Email:       "owner@acme.test",
		TokenClass:  gen.TokenClassSubagentWorker,
	})
	if err != nil {
		t.Fatalf("IssueClassSession: %v", err)
	}

	if err := f.db.Table("memberships").Where("account_id = ? AND user_id = ?", f.accountID, f.userID).Delete(nil).Error; err != nil {
		t.Fatalf("delete membership: %v", err)
	}

	// Subagent JWT path must fail with 401.
	if _, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass: gen.TokenClassSubagentWorker,
		SessionId:  sess.SessionId,
		Reason:     "token_expired",
		Proof:      sess.AccessToken,
	}, ""); !errors.Is(err, storetp.ErrInvalidCredentials) {
		t.Fatalf("subagent removed member: expected ErrInvalidCredentials, got %v", err)
	}

	// Companion device signature path must also fail with 401.
	proof := SignDeviceReauthProof(f.devicePriv, gen.TokenClassCompanionDaemon, f.deviceID, "", "token_expired")
	if _, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass: gen.TokenClassCompanionDaemon,
		DeviceId:   &f.deviceID,
		Reason:     "token_expired",
		Proof:      &proof,
	}, ""); !errors.Is(err, storetp.ErrInvalidCredentials) {
		t.Fatalf("companion removed member: expected ErrInvalidCredentials, got %v", err)
	}
}

func TestAC3_PollRollbackOnIssueFailure(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	runID := "01J00000000000000000000601"
	proof := SignDeviceReauthProof(f.devicePriv, gen.TokenClassCompanionDaemon, f.deviceID, runID, "token_expired")
	created, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &proof,
	}, "")
	if err != nil {
		t.Fatalf("CreateReauthRequest: %v", err)
	}
	if _, err := f.svc.ApproveReauthRequest(ctx, f.accountID, f.userID, created.RequestId, gen.ReauthRequestApproveRequest{
		Decision: gen.ReauthDecisionApprove,
	}); err != nil {
		t.Fatalf("ApproveReauthRequest: %v", err)
	}

	// Inject a failure inside the PollReauthRequest transaction AFTER PollAndConsume
	// by suspending the user; transaction must roll back without burning the secret.
	if err := f.db.Table("users").Where("id = ?", f.userID).Update("status", "suspended").Error; err != nil {
		t.Fatalf("suspend user: %v", err)
	}
	if _, err := f.svc.PollReauthRequest(ctx, created.RequestId, gen.ReauthRequestPollRequest{
		PollSecret: &created.PollSecret,
	}); !errors.Is(err, storetp.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for suspended user, got %v", err)
	}

	// Verify DB row stayed `approved` with `consumed_at IS NULL` (rollback succeeded).
	row, err := f.store.Reauth.GetByID(ctx, created.RequestId)
	if err != nil {
		t.Fatalf("GetByID after failed poll: %v", err)
	}
	if row.Status != storetp.ReauthStatusApproved || row.ConsumedAt != nil {
		t.Fatalf("expected rollback to keep status=approved consumed_at=nil, got status=%q consumed_at=%v", row.Status, row.ConsumedAt)
	}

	// Restore active user status -> polling with the SAME poll_secret now succeeds!
	if err := f.db.Table("users").Where("id = ?", f.userID).Update("status", "active").Error; err != nil {
		t.Fatalf("restore user: %v", err)
	}
	polled, err := f.svc.PollReauthRequest(ctx, created.RequestId, gen.ReauthRequestPollRequest{
		PollSecret: &created.PollSecret,
	})
	if err != nil {
		t.Fatalf("PollReauthRequest after recovery: %v", err)
	}
	if polled.Status != gen.ReauthStatusConsumed || polled.Session == nil {
		t.Fatalf("expected consumed session after recovery, got %+v", polled)
	}
}

func TestCompanionAndSubagentReauthEndToEnd(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	runID := "01J00000000000000000000601"
	proof := SignDeviceReauthProof(f.devicePriv, gen.TokenClassCompanionDaemon, f.deviceID, runID, "token_expired")
	created, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &proof,
	}, "")
	if err != nil {
		t.Fatalf("CreateReauthRequest: %v", err)
	}
	if created.Status != gen.ReauthStatusPending || created.PollSecret == "" {
		t.Fatalf("unexpected create response: %+v", created)
	}

	// Verify urgent account-wide human-endpoint alert dispatched (excluding companions).
	alerts := f.notifier.Alerts()
	if len(alerts) != 1 {
		t.Fatalf("expected 1 alert, got %d", len(alerts))
	}
	if alerts[0].Scope != ReauthAlertScope || alerts[0].Priority != ReauthAlertPriority || !alerts[0].ExcludeCompanions {
		t.Fatalf("unexpected alert routing: %+v", alerts[0])
	}
	if alerts[0].ParkedRunID != runID {
		t.Fatalf("expected parked_run_id=%s in alert, got %q", runID, alerts[0].ParkedRunID)
	}

	// Owner approves request.
	approved, err := f.svc.ApproveReauthRequest(ctx, f.accountID, f.userID, created.RequestId, gen.ReauthRequestApproveRequest{
		Decision: gen.ReauthDecisionApprove,
	})
	if err != nil {
		t.Fatalf("ApproveReauthRequest: %v", err)
	}
	if approved.Status != gen.ReauthStatusApproved {
		t.Fatalf("expected approved status, got %q", approved.Status)
	}

	// Poll consumes atomically and returns fresh class-scoped session.
	pollResp, err := f.svc.PollReauthRequest(ctx, created.RequestId, gen.ReauthRequestPollRequest{
		PollSecret: &created.PollSecret,
	})
	if err != nil {
		t.Fatalf("PollReauthRequest: %v", err)
	}
	if pollResp.Status != gen.ReauthStatusConsumed || pollResp.Session == nil {
		t.Fatalf("expected consumed response with session, got %+v", pollResp)
	}
	if pollResp.Session.TokenClass == nil || *pollResp.Session.TokenClass != gen.TokenClassCompanionDaemon {
		t.Fatalf("expected companion_daemon session, got %v", pollResp.Session.TokenClass)
	}

	// Replay poll must return ErrInvalidCredentials.
	if _, err := f.svc.PollReauthRequest(ctx, created.RequestId, gen.ReauthRequestPollRequest{
		PollSecret: &created.PollSecret,
	}); !errors.Is(err, storetp.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials on replay, got %v", err)
	}
}

func TestAC3_ReauthDeviceProofResolvesActiveMemberSessionNotOwner(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	// Seed two non-owner active members in the same account.
	member1ID := "01J00000000000000000000002"
	member2ID := "01J00000000000000000000003"
	dn1 := "Member One"
	dn2 := "Member Two"
	if err := f.db.Create(&corestore.User{ID: member1ID, Email: "member1@acme.test", DisplayName: &dn1, AuthType: "sso", Status: "active", CreatedAt: f.now}).Error; err != nil {
		t.Fatalf("seed member1: %v", err)
	}
	if err := f.db.Create(&corestore.Membership{ID: "01J00000000000000000000013", AccountID: f.accountID, UserID: member1ID, CreatedAt: f.now}).Error; err != nil {
		t.Fatalf("seed member1 membership: %v", err)
	}
	if err := f.db.Create(&corestore.User{ID: member2ID, Email: "member2@acme.test", DisplayName: &dn2, AuthType: "sso", Status: "active", CreatedAt: f.now}).Error; err != nil {
		t.Fatalf("seed member2: %v", err)
	}
	if err := f.db.Create(&corestore.Membership{ID: "01J00000000000000000000014", AccountID: f.accountID, UserID: member2ID, CreatedAt: f.now}).Error; err != nil {
		t.Fatalf("seed member2 membership: %v", err)
	}

	// Issue an older device-bound session for member1, then a newer one for member2.
	sess1, err := f.svc.IssueClassSession(ctx, SessionIssueInput{
		AccountID:   f.accountID,
		AccountSlug: "acme",
		UserID:      member1ID,
		Email:       "member1@acme.test",
		DisplayName: dn1,
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceID:    f.deviceID,
	})
	if err != nil {
		t.Fatalf("issue member1 session: %v", err)
	}
	f.now = f.now.Add(1 * time.Minute)
	sess2, err := f.svc.IssueClassSession(ctx, SessionIssueInput{
		AccountID:   f.accountID,
		AccountSlug: "acme",
		UserID:      member2ID,
		Email:       "member2@acme.test",
		DisplayName: dn2,
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceID:    f.deviceID,
	})
	if err != nil {
		t.Fatalf("issue member2 session: %v", err)
	}

	// Path A1 (Ed25519 signature, session_id omitted): must resolve newest active device session user (member2), NOT owner.
	runID := "01J00000000000000000000620"
	sigProof := SignDeviceReauthProof(f.devicePriv, gen.TokenClassCompanionDaemon, f.deviceID, runID, "token_expired")
	callerA1, err := f.svc.VerifyReauthCaller(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &sigProof,
	}, runID, "token_expired")
	if err != nil {
		t.Fatalf("VerifyReauthCaller A1: %v", err)
	}
	if callerA1.UserID != member2ID {
		t.Fatalf("Path A1 without session_id: want newest active member %s, got %s (owner=%s)", member2ID, callerA1.UserID, f.userID)
	}

	// Path A2 (DeviceCredentialClaims JWT, session_id omitted): must also resolve member2, NOT owner.
	pkSum := sha256.Sum256(f.devicePub)
	devJWT := signArbitraryJWT(t, f.svc.privKey, authdevices.DeviceCredentialClaims{
		Issuer:    f.svc.issuer,
		Subject:   "device:" + f.deviceID,
		Audience:  authdevices.DeviceCredentialAudience,
		TokenUse:  authdevices.TokenUseDevice,
		DeviceID:  f.deviceID,
		AccountID: f.accountID,
		PKSHA256:  hex.EncodeToString(pkSum[:]),
		IssuedAt:  f.now.Add(-time.Hour).Unix(),
		ExpiresAt: f.now.Add(-time.Minute).Unix(),
	})
	callerA2, err := f.svc.VerifyReauthCaller(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &devJWT,
	}, runID, "token_expired")
	if err != nil {
		t.Fatalf("VerifyReauthCaller A2: %v", err)
	}
	if callerA2.UserID != member2ID {
		t.Fatalf("Path A2 without session_id: want newest active member %s, got %s", member2ID, callerA2.UserID)
	}

	// CreateReauthRequest must attribute the request to member2 (owner cannot list or approve it).
	created, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &sigProof,
	}, "")
	if err != nil {
		t.Fatalf("CreateReauthRequest: %v", err)
	}
	ownerList, err := f.svc.ListReauthRequests(ctx, f.accountID, f.userID, "", 50)
	if err != nil {
		t.Fatalf("ListReauthRequests owner: %v", err)
	}
	if len(ownerList.Items) != 0 {
		t.Fatalf("expected 0 pending requests for owner, got %d", len(ownerList.Items))
	}
	member2List, err := f.svc.ListReauthRequests(ctx, f.accountID, member2ID, "", 50)
	if err != nil {
		t.Fatalf("ListReauthRequests member2: %v", err)
	}
	if len(member2List.Items) != 1 || member2List.Items[0].Id != created.RequestId {
		t.Fatalf("expected request %s attributed to member2, got %+v", created.RequestId, member2List.Items)
	}
	if _, err := f.svc.ApproveReauthRequest(ctx, f.accountID, f.userID, created.RequestId, gen.ReauthRequestApproveRequest{
		Decision: gen.ReauthDecisionApprove,
	}); !errors.Is(err, storetp.ErrCrossTenant) {
		t.Fatalf("owner must not approve member2's reauth request: want ErrCrossTenant, got %v", err)
	}
	if _, err := f.svc.ApproveReauthRequest(ctx, f.accountID, member2ID, created.RequestId, gen.ReauthRequestApproveRequest{
		Decision: gen.ReauthDecisionApprove,
	}); err != nil {
		t.Fatalf("member2 approve own reauth request: %v", err)
	}
	polled, err := f.svc.PollReauthRequest(ctx, created.RequestId, gen.ReauthRequestPollRequest{PollSecret: &created.PollSecret})
	if err != nil {
		t.Fatalf("poll member2 approved request: %v", err)
	}
	if polled.Session == nil || ptrStr(polled.Session.UserId) != member2ID {
		t.Fatalf("expected minted session for member2 (%s), got %+v", member2ID, polled.Session)
	}

	// Revoking both member sessions falls back cleanly to the account owner.
	revAt := f.now
	if err := f.db.Table("sessions").Where("id IN ?", []string{*sess1.SessionId, *sess2.SessionId, *polled.Session.SessionId}).Update("revoked_at", revAt).Error; err != nil {
		t.Fatalf("revoke device sessions: %v", err)
	}
	callerFallback, err := f.svc.VerifyReauthCaller(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &sigProof,
	}, runID, "token_expired")
	if err != nil {
		t.Fatalf("VerifyReauthCaller owner fallback: %v", err)
	}
	if callerFallback.UserID != f.userID {
		t.Fatalf("when no non-revoked device session exists, want owner %s, got %s", f.userID, callerFallback.UserID)
	}

	// Real DB error on sessions table must propagate instead of silently falling back to owner.
	if err := f.db.Exec("DROP TABLE sessions").Error; err != nil {
		t.Fatalf("drop sessions table: %v", err)
	}
	if _, err := f.svc.VerifyReauthCaller(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &sigProof,
	}, runID, "token_expired"); err == nil || errors.Is(err, storetp.ErrInvalidCredentials) {
		t.Fatalf("expected propagated DB error when sessions table fails, got %v", err)
	}
}

func TestAC3_CreateReauthDeviceIdempotencyIsolatedPerUser(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	// Seed User B on the same account sharing f.deviceID.
	userBID := "01J00000000000000000000002"
	dnB := "Member B"
	if err := f.db.Create(&corestore.User{ID: userBID, Email: "memberb@acme.test", DisplayName: &dnB, AuthType: "sso", Status: "active", CreatedAt: f.now}).Error; err != nil {
		t.Fatalf("seed userB: %v", err)
	}
	if err := f.db.Create(&corestore.Membership{ID: "01J00000000000000000000015", AccountID: f.accountID, UserID: userBID, CreatedAt: f.now}).Error; err != nil {
		t.Fatalf("seed userB membership: %v", err)
	}

	sessA, err := f.svc.IssueClassSession(ctx, SessionIssueInput{
		AccountID:   f.accountID,
		AccountSlug: "acme",
		UserID:      f.userID,
		Email:       "owner@acme.test",
		DisplayName: "Owner Acme",
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceID:    f.deviceID,
	})
	if err != nil {
		t.Fatalf("issue sessA: %v", err)
	}
	sessB, err := f.svc.IssueClassSession(ctx, SessionIssueInput{
		AccountID:   f.accountID,
		AccountSlug: "acme",
		UserID:      userBID,
		Email:       "memberb@acme.test",
		DisplayName: dnB,
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceID:    f.deviceID,
	})
	if err != nil {
		t.Fatalf("issue sessB: %v", err)
	}

	runID := "01J00000000000000000000621"
	sharedKey := "shared-device-idem-key"

	// User A initiates a device reauth request via Path A3 (user session JWT).
	proofA := ptrStr(sessA.AccessToken)
	respA, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &proofA,
	}, sharedKey)
	if err != nil {
		t.Fatalf("User A CreateReauthRequest: %v", err)
	}

	// User B on the SAME device reuses the EXACT same Idempotency-Key.
	// User B must NOT rotate or hijack User A's pending request.
	proofB := ptrStr(sessB.AccessToken)
	respB, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &proofB,
	}, sharedKey)
	if err != nil {
		t.Fatalf("User B CreateReauthRequest: %v", err)
	}
	if respB.RequestId == respA.RequestId {
		t.Fatalf("cross-user hijack: User B collided with User A's pending request %s", respA.RequestId)
	}

	// User A's original poll_secret must still work (was not invalidated by User B).
	pollA, err := f.svc.PollReauthRequest(ctx, respA.RequestId, gen.ReauthRequestPollRequest{PollSecret: &respA.PollSecret})
	if err != nil {
		t.Fatalf("User A original poll_secret must still be valid: %v", err)
	}
	if pollA.Status != gen.ReauthStatusPending {
		t.Fatalf("expected User A request still pending, got %s", pollA.Status)
	}

	// User B must not see User A's request and approving User B's request mints ONLY User B's session.
	listB, err := f.svc.ListReauthRequests(ctx, f.accountID, userBID, "", 50)
	if err != nil {
		t.Fatalf("ListReauthRequests userB: %v", err)
	}
	if len(listB.Items) != 1 || listB.Items[0].Id != respB.RequestId {
		t.Fatalf("expected userB to see only %s, got %+v", respB.RequestId, listB.Items)
	}
	if _, err := f.svc.ApproveReauthRequest(ctx, f.accountID, userBID, respB.RequestId, gen.ReauthRequestApproveRequest{
		Decision: gen.ReauthDecisionApprove,
	}); err != nil {
		t.Fatalf("userB approve own request: %v", err)
	}
	polledB, err := f.svc.PollReauthRequest(ctx, respB.RequestId, gen.ReauthRequestPollRequest{PollSecret: &respB.PollSecret})
	if err != nil {
		t.Fatalf("poll userB request: %v", err)
	}
	if polledB.Session == nil || ptrStr(polledB.Session.UserId) != userBID {
		t.Fatalf("expected session minted for userB (%s), got %+v", userBID, polledB.Session)
	}

	// Defense-in-depth: even if a pending row already exists with User B's exact
	// idempotency_hash but owned by User A, rotateExisting must reject with
	// ErrIdempotencyKeyReuse (409) without rotating challenge_hash.
	collisionKey := "defense-in-depth-collision-key"
	userBHash := storetp.HashSecret(
		f.accountID + "|" + userBID + "|device:" + f.deviceID + "|device_session|POST|" + reauthCreatePath + "|" + collisionKey,
	)
	origSecret := "rps_untouched_user_a_secret"
	origHash := storetp.HashSecret(origSecret)
	devIDCopy := f.deviceID
	runIDCopy := runID
	seededA, err := f.store.Reauth.Create(ctx, storetp.ReauthRequest{
		AccountID:       f.accountID,
		UserID:          f.userID,
		TokenClass:      string(gen.TokenClassCompanionDaemon),
		DeviceID:        &devIDCopy,
		RunID:           &runIDCopy,
		ChallengeHash:   origHash,
		IdempotencyHash: &userBHash,
		Reason:          "token_expired",
		Status:          storetp.ReauthStatusPending,
		ExpiresAt:       f.now.Add(15 * time.Minute),
		CreatedAt:       f.now,
	})
	if err != nil {
		t.Fatalf("seed collision row: %v", err)
	}
	if _, err := f.svc.CreateReauthRequest(ctx, gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &proofB,
	}, collisionKey); !errors.Is(err, ErrIdempotencyKeyReuse) {
		t.Fatalf("defense-in-depth user mismatch: want ErrIdempotencyKeyReuse, got %v", err)
	}
	reloaded, err := f.store.Reauth.GetByID(ctx, seededA.ID)
	if err != nil {
		t.Fatalf("reload collision row: %v", err)
	}
	if reloaded.ChallengeHash != origHash {
		t.Fatalf("User A's challenge_hash was mutated on cross-user collision")
	}
}

func TestAC3_CreateReauthIdempotencyRaceAndExpiryTransitions(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()

	runID := "01J00000000000000000000622"
	proof := SignDeviceReauthProof(f.devicePriv, gen.TokenClassCompanionDaemon, f.deviceID, runID, "token_expired")
	req := gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &f.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &proof,
	}

	// 1. Expired pending row: CreateReauthRequest with same Idempotency-Key expires
	// the stale row and creates a fresh pending request (never leaks 410 or 500).
	r1, err := f.svc.CreateReauthRequest(ctx, req, "expiry-slot-key")
	if err != nil {
		t.Fatalf("initial CreateReauthRequest: %v", err)
	}
	f.now = f.now.Add(20 * time.Minute)
	r2, err := f.svc.CreateReauthRequest(ctx, req, "expiry-slot-key")
	if err != nil {
		t.Fatalf("CreateReauthRequest after expiry: %v", err)
	}
	if r2.RequestId == r1.RequestId {
		t.Fatalf("expected fresh request ID after stale row expired, got same %s", r2.RequestId)
	}
	staleRow, err := f.store.Reauth.GetByID(ctx, r1.RequestId)
	if err != nil {
		t.Fatalf("reload stale row: %v", err)
	}
	if staleRow.Status != storetp.ReauthStatusExpired {
		t.Fatalf("expected stale row marked expired, got %s", staleRow.Status)
	}

	// 2. RotateChallenge on an expired status='pending' row marks it expired so the
	// partial unique index slot is immediately freed for a fresh Create.
	slotHash := storetp.HashSecret("direct-rotate-expired-slot")
	devCopy := f.deviceID
	expiredPending, err := f.store.Reauth.Create(ctx, storetp.ReauthRequest{
		AccountID:       f.accountID,
		UserID:          f.userID,
		TokenClass:      string(gen.TokenClassCompanionDaemon),
		DeviceID:        &devCopy,
		ChallengeHash:   storetp.HashSecret("secret-1"),
		IdempotencyHash: &slotHash,
		Reason:          "token_expired",
		Status:          storetp.ReauthStatusPending,
		ExpiresAt:       f.now.Add(-1 * time.Second),
		CreatedAt:       f.now.Add(-16 * time.Minute),
	})
	if err != nil {
		t.Fatalf("seed expired pending row: %v", err)
	}
	if _, err := f.store.Reauth.RotateChallenge(ctx, expiredPending.ID, f.accountID, storetp.HashSecret("secret-2"), f.now); !errors.Is(err, storetp.ErrExpired) {
		t.Fatalf("RotateChallenge on expired pending row: want ErrExpired, got %v", err)
	}
	if _, err := f.store.Reauth.Create(ctx, storetp.ReauthRequest{
		AccountID:       f.accountID,
		UserID:          f.userID,
		TokenClass:      string(gen.TokenClassCompanionDaemon),
		DeviceID:        &devCopy,
		ChallengeHash:   storetp.HashSecret("secret-3"),
		IdempotencyHash: &slotHash,
		Reason:          "token_expired",
		Status:          storetp.ReauthStatusPending,
		ExpiresAt:       f.now.Add(15 * time.Minute),
		CreatedAt:       f.now,
	}); err != nil {
		t.Fatalf("expected partial unique slot freed after RotateChallenge expired row, got %v", err)
	}

	// 3. Concurrent CreateReauthRequest with identical Idempotency-Key and concurrent
	// approval must never leak ErrDuplicateIdemKey or ErrExpired.
	const workers = 6
	errCh := make(chan error, workers)
	idCh := make(chan string, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, callErr := f.svc.CreateReauthRequest(ctx, req, "concurrent-race-key")
			if callErr != nil {
				errCh <- callErr
				return
			}
			idCh <- resp.RequestId
		}()
	}
	// Approve whichever pending request lands first mid-flight.
	var approveWg sync.WaitGroup
	approveWg.Add(1)
	go func() {
		defer approveWg.Done()
		if id, ok := <-idCh; ok && id != "" {
			_, _ = f.svc.ApproveReauthRequest(ctx, f.accountID, f.userID, id, gen.ReauthRequestApproveRequest{
				Decision: gen.ReauthDecisionApprove,
			})
		}
	}()
	wg.Wait()
	close(idCh)
	approveWg.Wait()
	close(errCh)
	for callErr := range errCh {
		if errors.Is(callErr, storetp.ErrDuplicateIdemKey) || errors.Is(callErr, storetp.ErrExpired) {
			t.Fatalf("CreateReauthRequest leaked raw race error: %v", callErr)
		}
		if !errors.Is(callErr, storetp.ErrConflict) {
			t.Fatalf("unexpected concurrent CreateReauthRequest error: %v", callErr)
		}
	}
}
