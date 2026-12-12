package tokenpolicy

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	storetp "github.com/hugo-ai/hugo/internal/store/tokenpolicy"
)

type testFixture struct {
	svc        *Service
	db         *gorm.DB
	notifier   *MemoryReauthNotifier
	now        time.Time
	accountID  string
	userID     string
	deviceID   string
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
		db:         db,
		notifier:   NewMemoryReauthNotifier(),
		now:        now,
		accountID:  acctID,
		userID:     userID,
		deviceID:   devID,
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
	})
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
