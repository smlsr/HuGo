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
