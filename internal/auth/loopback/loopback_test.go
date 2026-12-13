package loopback

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/api/gen"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storeloopback "github.com/hugo-ai/hugo/internal/store/loopback"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func setupTestService(t *testing.T) (*Service, *fakes.FakeClock, *bytes.Buffer) {
	t.Helper()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	db, err := gorm.Open(corestore.NewSQLiteDialector(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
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

	cs, err := corestore.NewFromSQLDB(sqlDB, corestore.DialectSQLite, slog.New(slog.DiscardHandler), clk)
	if err != nil {
		t.Fatalf("corestore: %v", err)
	}
	if err := cs.Migrate(context.Background()); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	ls, err := storeloopback.NewStore(db, corestore.DialectSQLite, storeloopback.WithClock(clk))
	if err != nil {
		t.Fatalf("storeloopback: %v", err)
	}
	if err := ls.MigrateSQLite(context.Background()); err != nil {
		t.Fatalf("storeloopback.MigrateSQLite: %v", err)
	}

	// Seed acme account + owner@acme.test user + membership.
	if err := db.Table("accounts").Create(&corestore.Account{
		ID:        "01J00000000000000000000010",
		Name:      "Acme Robotics",
		Slug:      "acme",
		PlanID:    "pro",
		CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	dn := "Owner Acme"
	if err := db.Table("users").Create(&corestore.User{
		ID:          "01J00000000000000000000001",
		Email:       "owner@acme.test",
		DisplayName: &dn,
		AuthType:    "sso",
		Status:      "active",
		CreatedAt:   now,
	}).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := db.Table("memberships").Create(&corestore.Membership{
		ID:        "01J00000000000000000000050",
		AccountID: "01J00000000000000000000010",
		UserID:    "01J00000000000000000000001",
		CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed membership: %v", err)
	}

	var logBuf bytes.Buffer
	l := slog.New(slog.NewJSONHandler(&logBuf, nil))

	sessions, err := authweb.NewSessionService(authweb.SessionConfig{
		DB:     db,
		Env:    "local",
		Issuer: "https://hugo.localtest.me",
		Clock:  clk,
		Logger: l,
	})
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}

	svc, err := NewService(Config{
		Store:           ls,
		Sessions:        sessions,
		AccountResolver: NewGORMAccountResolver(db),
		BaseURL:         "https://hugo.localtest.me",
		Clock:           clk,
		Logger:          l,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, clk, &logBuf
}

func TestAC1LoopbackPostAndPKCEExchange(t *testing.T) {
	svc, _, logBuf := setupTestService(t)
	ctx := context.Background()

	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE: %v", err)
	}
	state, err := GenerateStateKey()
	if err != nil {
		t.Fatalf("GenerateStateKey: %v", err)
	}
	handoffKey, handoffKeyHash, err := GenerateHandoffKey()
	if err != nil {
		t.Fatalf("GenerateHandoffKey: %v", err)
	}

	cbURL := "http://127.0.0.1:49215/auth/callback"
	tc := gen.TokenClassInteractiveApp
	startResp, err := svc.Start(ctx, gen.AppAuthHandoffStartRequest{
		ClientKind:          gen.AppAuthClientKindDesktop,
		CallbackMode:        gen.AppAuthCallbackModeLoopbackPost,
		CallbackUrl:         &cbURL,
		CodeChallenge:       challenge,
		CodeChallengeMethod: gen.S256,
		State:               state,
		HandoffKeyHash:      handoffKeyHash,
		TokenClass:          &tc,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if startResp.HandoffId == "" || startResp.ExpiresIn != 600 {
		t.Fatalf("unexpected start response: %+v", startResp)
	}
	parsedLogin, err := url.Parse(startResp.AuthorizeUrl)
	if err != nil {
		t.Fatalf("parse authorize_url: %v", err)
	}
	if parsedLogin.Fragment != "" || parsedLogin.Query().Get("handoff") != startResp.HandoffId {
		t.Fatalf("authorize_url leaked fragment or mismatched handoff: %s", startResp.AuthorizeUrl)
	}
	if strings.Contains(startResp.AuthorizeUrl, "token") || strings.Contains(startResp.AuthorizeUrl, state) || strings.Contains(startResp.AuthorizeUrl, handoffKey) {
		t.Fatalf("authorize_url must never contain tokens, state, or handoff_key: %s", startResp.AuthorizeUrl)
	}

	compResp, err := svc.Complete(ctx, startResp.HandoffId, CallerIdentity{
		UserID:    "01J00000000000000000000001",
		AccountID: "01J00000000000000000000010",
		Email:     "owner@acme.test",
	}, gen.AppAuthHandoffCompleteRequest{})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if compResp.ExchangeCode == "" || compResp.ManualCode == "" || compResp.State != state {
		t.Fatalf("unexpected complete response: %+v", compResp)
	}
	if !strings.HasPrefix(compResp.ManualCode, "HUGO-") {
		t.Fatalf("manual_code = %q, want HUGO-XXXX-XXXX", compResp.ManualCode)
	}

	sess, err := svc.Exchange(ctx, gen.AppAuthHandoffExchangeRequest{
		HandoffId:    startResp.HandoffId,
		ExchangeCode: compResp.ExchangeCode,
		CodeVerifier: verifier,
		State:        state,
		HandoffKey:   handoffKey,
	})
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if sess.AccessToken == nil || *sess.AccessToken == "" || sess.RefreshToken == nil || *sess.RefreshToken == "" {
		t.Fatalf("missing session tokens: %+v", sess)
	}
	if sess.TokenClass == nil || *sess.TokenClass != gen.TokenClassInteractiveApp {
		t.Fatalf("token_class = %v, want interactive_app", sess.TokenClass)
	}
	if sess.MaxExpiresAt == nil || sess.IdleExpiresAt == nil {
		t.Fatalf("expected max_expires_at and idle_expires_at on session: %+v", sess)
	}

	// Ensure zero sensitive values appear in logs.
	logs := logBuf.String()
	for _, secret := range []string{
		verifier, state, handoffKey, handoffKeyHash, compResp.ExchangeCode, compResp.ManualCode,
		*sess.AccessToken, *sess.RefreshToken, "owner@acme.test",
	} {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret %q leaked into logs: %s", secret, logs)
		}
	}
}

func TestAC2ManualFallbackCodeSingleUse(t *testing.T) {
	svc, _, _ := setupTestService(t)
	ctx := context.Background()

	verifier, challenge, _ := GeneratePKCE()
	state, _ := GenerateStateKey()
	handoffKey, handoffKeyHash, _ := GenerateHandoffKey()
	cbURL := "http://[::1]:50123/auth/callback"

	startResp, err := svc.Start(ctx, gen.AppAuthHandoffStartRequest{
		ClientKind:          gen.AppAuthClientKindCli,
		CallbackMode:        gen.AppAuthCallbackModeLoopbackPost,
		CallbackUrl:         &cbURL,
		CodeChallenge:       challenge,
		CodeChallengeMethod: gen.S256,
		State:               state,
		HandoffKeyHash:      handoffKeyHash,
	})
	if err != nil {
		t.Fatalf("Start IPv6 loopback: %v", err)
	}

	compResp, err := svc.Complete(ctx, startResp.HandoffId, CallerIdentity{
		UserID:    "01J00000000000000000000001",
		AccountID: "01J00000000000000000000010",
	}, gen.AppAuthHandoffCompleteRequest{})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	// Exchange using lowercase/whitespace-padded manual_code succeeds.
	sess, err := svc.Exchange(ctx, gen.AppAuthHandoffExchangeRequest{
		HandoffId:    startResp.HandoffId,
		ExchangeCode: "  " + strings.ToLower(compResp.ManualCode) + "  ",
		CodeVerifier: verifier,
		State:        state,
		HandoffKey:   handoffKey,
	})
	if err != nil {
		t.Fatalf("Exchange via manual_code: %v", err)
	}
	if sess.AccessToken == nil || *sess.AccessToken == "" {
		t.Fatalf("expected access token on manual_code exchange")
	}

	// Subsequent attempt with exchange_code MUST fail (single-use across both codes).
	if _, err := svc.Exchange(ctx, gen.AppAuthHandoffExchangeRequest{
		HandoffId:    startResp.HandoffId,
		ExchangeCode: compResp.ExchangeCode,
		CodeVerifier: verifier,
		State:        state,
		HandoffKey:   handoffKey,
	}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("replay with exchange_code err = %v, want ErrInvalidCredentials", err)
	}
}

func TestAC3ValidationAndUniformExchangeRefusals(t *testing.T) {
	svc, clk, logBuf := setupTestService(t)
	ctx := context.Background()

	verifier, challenge, _ := GeneratePKCE()
	state, _ := GenerateStateKey()
	handoffKey, handoffKeyHash, _ := GenerateHandoffKey()

	// Reject external hosts, localhost alias, https, wrong path, missing port, and non-S256.
	badCallbacks := []string{
		"https://evil.example/auth/callback",
		"http://evil.example:49215/auth/callback",
		"http://localhost:49215/auth/callback",
		"https://127.0.0.1:49215/auth/callback",
		"http://127.0.0.1/auth/callback",
		"http://127.0.0.1:49215/wrong",
		"http://127.0.0.2:49215/auth/callback",
		"http://127.0.0.1:49215/auth/callback?token=leak",
		"http://127.0.0.1:49215/auth/callback#frag",
		"http://user:pass@127.0.0.1:49215/auth/callback",
	}
	for _, bad := range badCallbacks {
		cb := bad
		_, err := svc.Start(ctx, gen.AppAuthHandoffStartRequest{
			ClientKind:          gen.AppAuthClientKindDesktop,
			CallbackMode:        gen.AppAuthCallbackModeLoopbackPost,
			CallbackUrl:         &cb,
			CodeChallenge:       challenge,
			CodeChallengeMethod: gen.S256,
			State:               state,
			HandoffKeyHash:      handoffKeyHash,
		})
		fe, ok := FieldErrorPointer(err)
		if !ok || fe.Field != "/callback_url" {
			t.Fatalf("Start(%q) err = %v, want FieldError on /callback_url", bad, err)
		}
	}

	// Reject non-S256 PKCE method.
	goodCB := "http://127.0.0.1:49215/auth/callback"
	_, err := svc.Start(ctx, gen.AppAuthHandoffStartRequest{
		ClientKind:          gen.AppAuthClientKindDesktop,
		CallbackMode:        gen.AppAuthCallbackModeLoopbackPost,
		CallbackUrl:         &goodCB,
		CodeChallenge:       challenge,
		CodeChallengeMethod: gen.AppAuthHandoffStartRequestCodeChallengeMethod("plain"),
		State:               state,
		HandoffKeyHash:      handoffKeyHash,
	})
	if fe, ok := FieldErrorPointer(err); !ok || fe.Field != "/code_challenge_method" {
		t.Fatalf("Start(plain) err = %v, want FieldError on /code_challenge_method", err)
	}

	// Deep link allows strictly hugo://auth/callback.
	badDL := "hugo://evil/callback"
	_, err = svc.Start(ctx, gen.AppAuthHandoffStartRequest{
		ClientKind:          gen.AppAuthClientKindIos,
		CallbackMode:        gen.AppAuthCallbackModeDeepLink,
		CallbackUrl:         &badDL,
		CodeChallenge:       challenge,
		CodeChallengeMethod: gen.S256,
		State:               state,
		HandoffKeyHash:      handoffKeyHash,
	})
	if fe, ok := FieldErrorPointer(err); !ok || fe.Field != "/callback_url" {
		t.Fatalf("Start(bad deep_link) err = %v, want FieldError on /callback_url", err)
	}
	goodDL := MobileDeepLinkCallbackURL
	if _, err := svc.Start(ctx, gen.AppAuthHandoffStartRequest{
		ClientKind:          gen.AppAuthClientKindIos,
		CallbackMode:        gen.AppAuthCallbackModeDeepLink,
		CallbackUrl:         &goodDL,
		CodeChallenge:       challenge,
		CodeChallengeMethod: gen.S256,
		State:               state,
		HandoffKeyHash:      handoffKeyHash,
	}); err != nil {
		t.Fatalf("Start(valid deep_link) err = %v", err)
	}

	// Start & complete a valid handoff, then test wrong verifier, wrong state, wrong handoff_key, and expiry.
	startResp, err := svc.Start(ctx, gen.AppAuthHandoffStartRequest{
		ClientKind:          gen.AppAuthClientKindDesktop,
		CallbackMode:        gen.AppAuthCallbackModeLoopbackPost,
		CallbackUrl:         &goodCB,
		CodeChallenge:       challenge,
		CodeChallengeMethod: gen.S256,
		State:               state,
		HandoffKeyHash:      handoffKeyHash,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	compResp, err := svc.Complete(ctx, startResp.HandoffId, CallerIdentity{
		UserID:    "01J00000000000000000000001",
		AccountID: "01J00000000000000000000010",
	}, gen.AppAuthHandoffCompleteRequest{})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	wrongVerifier, _, _ := GeneratePKCE()
	if _, err := svc.Exchange(ctx, gen.AppAuthHandoffExchangeRequest{
		HandoffId:    startResp.HandoffId,
		ExchangeCode: compResp.ExchangeCode,
		CodeVerifier: wrongVerifier,
		State:        state,
		HandoffKey:   handoffKey,
	}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong verifier err = %v, want ErrInvalidCredentials", err)
	}

	if _, err := svc.Exchange(ctx, gen.AppAuthHandoffExchangeRequest{
		HandoffId:    startResp.HandoffId,
		ExchangeCode: compResp.ExchangeCode,
		CodeVerifier: verifier,
		State:        "st_wrong_state_value_00000000",
		HandoffKey:   handoffKey,
	}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong state err = %v, want ErrInvalidCredentials", err)
	}

	if _, err := svc.Exchange(ctx, gen.AppAuthHandoffExchangeRequest{
		HandoffId:    startResp.HandoffId,
		ExchangeCode: compResp.ExchangeCode,
		CodeVerifier: verifier,
		State:        state,
		HandoffKey:   "hk_wrong_handoff_key_value_00000000000000000",
	}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong handoff_key err = %v, want ErrInvalidCredentials", err)
	}

	// Expire the 120s exchange code -> ErrInvalidCredentials.
	clk.Advance(121 * time.Second)
	if _, err := svc.Exchange(ctx, gen.AppAuthHandoffExchangeRequest{
		HandoffId:    startResp.HandoffId,
		ExchangeCode: compResp.ExchangeCode,
		CodeVerifier: verifier,
		State:        state,
		HandoffKey:   handoffKey,
	}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expired exchange err = %v, want ErrInvalidCredentials", err)
	}

	// Zero secret material in logs across all refusals.
	logs := logBuf.String()
	for _, secret := range []string{verifier, wrongVerifier, state, handoffKey, handoffKeyHash, compResp.ExchangeCode, compResp.ManualCode} {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret %q leaked into refusal logs: %s", secret, logs)
		}
	}
}
