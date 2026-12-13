package password_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	passwordauth "github.com/hugo-ai/hugo/internal/auth/password"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type signupTestEnv struct {
	*testEnv
	secrets *corefakes.MemorySecrets
	envVars map[string]string
}

func newSignupTestEnv(t *testing.T, envName string, gcpProject string, envVars map[string]string, secrets *corefakes.MemorySecrets) *signupTestEnv {
	t.Helper()
	base := newTestEnv(t, true)
	if err := base.db.Exec(`CREATE TABLE IF NOT EXISTS casbin_rule (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		ptype TEXT NOT NULL,
		v0 TEXT NOT NULL DEFAULT '',
		v1 TEXT NOT NULL DEFAULT '',
		v2 TEXT NOT NULL DEFAULT '',
		v3 TEXT NOT NULL DEFAULT '',
		v4 TEXT NOT NULL DEFAULT '',
		v5 TEXT NOT NULL DEFAULT ''
	)`).Error; err != nil {
		t.Fatalf("create casbin_rule: %v", err)
	}

	ev := make(map[string]string, len(envVars))
	for k, v := range envVars {
		ev[k] = v
	}

	var secPort ports.Secrets
	if secrets != nil {
		secPort = secrets
	}

	gs, err := authzgrants.New(authzgrants.Config{
		DB:     base.db,
		Logger: slog.New(base.logs),
		Clock:  base.clk,
	})
	if err != nil {
		t.Fatalf("grants.New: %v", err)
	}

	pwH, err := passwordauth.NewHandler(passwordauth.HandlerConfig{
		DB:          base.db,
		Sessions:    base.sessions,
		Authorizer:  base.authz,
		GrantSyncer: gs,
		Secrets:     secPort,
		GCPProject:  gcpProject,
		Env:         envName,
		LookupEnv: func(k string) (string, bool) {
			v, ok := ev[k]
			return v, ok
		},
		Clock:            base.clk,
		Logger:           slog.New(base.logs),
		IPRateLimiter:    passwordauth.NewRateLimiter(50, time.Minute, base.clk),
		IdentRateLimiter: passwordauth.NewRateLimiter(50, time.Minute, base.clk),
	})
	if err != nil {
		t.Fatalf("passwordauth.NewHandler: %v", err)
	}

	r := chi.NewRouter()
	srv := passwordauth.WrapServer(gen.Unimplemented{}, pwH)
	gen.HandlerFromMux(srv, r)
	base.pwH = pwH
	base.router = r

	return &signupTestEnv{
		testEnv: base,
		secrets: secrets,
		envVars: ev,
	}
}

func doSignupRequest(t *testing.T, h http.Handler, body any, extraHeaders map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	switch v := body.(type) {
	case string:
		buf.WriteString(v)
	default:
		if err := json.NewEncoder(&buf).Encode(v); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/signup", &buf)
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "198.51.100.20:43210"
	for k, val := range extraHeaders {
		req.Header.Set(k, val)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAC1_SignUpDisabledWhenNoSecretConfigured(t *testing.T) {
	cases := []struct {
		name    string
		envVars map[string]string
		secrets *corefakes.MemorySecrets
		body    map[string]any
	}{
		{
			name:    "neither_gsm_nor_env_set",
			envVars: nil,
			secrets: corefakes.NewMemorySecrets(),
			body: map[string]any{
				"email":        "alice@example.com",
				"password":     "SuperStrongPassword!2026",
				"signupSecret": "anything",
			},
		},
		{
			name:    "empty_env_secret_does_not_match_empty_body_secret",
			envVars: map[string]string{passwordauth.EnvSignupSecret: ""},
			secrets: nil,
			body: map[string]any{
				"email":        "alice@example.com",
				"password":     "SuperStrongPassword!2026",
				"signupSecret": "",
			},
		},
		{
			name:    "whitespace_only_env_secret_rejected",
			envVars: map[string]string{passwordauth.EnvSignupSecret: "   \t\n  "},
			secrets: nil,
			body: map[string]any{
				"email":        "alice@example.com",
				"password":     "SuperStrongPassword!2026",
				"signupSecret": "   ",
			},
		},
		{
			name:    "generate_placeholder_secret_rejected",
			envVars: map[string]string{passwordauth.EnvSignupSecret: "__GENERATE_32__"},
			secrets: nil,
			body: map[string]any{
				"email":        "alice@example.com",
				"password":     "SuperStrongPassword!2026",
				"signupSecret": "__GENERATE_32__",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSignupTestEnv(t, "dev", "hugo-517401", tc.envVars, tc.secrets)
			rec := doSignupRequest(t, env.router, tc.body, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
			}
			var prob map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("decode problem: %v", err)
			}
			if got := prob["code"]; got != passwordauth.CodeSignupDisabled {
				t.Fatalf("problem.code = %v, want %q", got, passwordauth.CodeSignupDisabled)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", cc)
			}
		})
	}
}

func TestAC2_SignUpRejectsWrongOrMissingSecretAndNeverLogsSecretsOrEmail(t *testing.T) {
	sec := corefakes.NewMemorySecrets()
	const expectedSecret = "gsm-real-signup-secret-998877"
	if err := sec.Put(context.Background(), "gsm:"+passwordauth.GSMSignupSecretID, expectedSecret); err != nil {
		t.Fatalf("sec.Put: %v", err)
	}
	env := newSignupTestEnv(t, "dev", "hugo-517401", nil, sec)

	const submittedWrong = "wrong-secret-candidate-12345"
	const targetEmail = "sensitive-user@example.com"
	const targetPass = "SensitivePassword!2026"

	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{
			name: "wrong_secret",
			body: map[string]any{
				"email":        targetEmail,
				"password":     targetPass,
				"signupSecret": submittedWrong,
			},
		},
		{
			name: "missing_secret",
			body: map[string]any{
				"email":    targetEmail,
				"password": targetPass,
			},
		},
		{
			name: "empty_secret",
			body: map[string]any{
				"email":        targetEmail,
				"password":     targetPass,
				"signupSecret": "",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doSignupRequest(t, env.router, tc.body, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
			}
		})
	}

	// Verify telemetry hygiene: no expected secret, submitted secret, password, or email in logs.
	for _, r := range env.logs.snapshot() {
		raw, _ := json.Marshal(r)
		s := string(raw)
		for _, forbidden := range []string{expectedSecret, submittedWrong, targetEmail, targetPass} {
			if strings.Contains(s, forbidden) {
				t.Fatalf("log record leaked sensitive value %q: %s", forbidden, s)
			}
		}
	}
}

func TestAC3_SignUpSucceedsWithGSMSecretInBodyAndHeaderAndAllowsImmediateLogin(t *testing.T) {
	sec := corefakes.NewMemorySecrets()
	const signupSecret = "gsm-live-signup-secret-2026"
	if err := sec.Put(context.Background(), "gsm:"+passwordauth.GSMSignupSecretID, signupSecret+"\n"); err != nil {
		t.Fatalf("sec.Put: %v", err)
	}
	env := newSignupTestEnv(t, "dev", "hugo-517401", nil, sec)

	// 1. Body signupSecret with explicit username and displayName.
	rec := doSignupRequest(t, env.router, map[string]any{
		"email":        "NewUser@Example.COM",
		"password":     "FreshAccountPass!2026",
		"signupSecret": signupSecret,
		"username":     "NewUser01",
		"displayName":  "New User One",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}

	var sess gen.Session
	if err := json.Unmarshal(rec.Body.Bytes(), &sess); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if deref(sess.AccessToken) == "" || deref(sess.RefreshToken) == "" {
		t.Fatalf("expected non-empty access_token and refresh_token")
	}
	if sess.Email == nil || string(*sess.Email) != "newuser@example.com" {
		t.Fatalf("session.email = %v, want newuser@example.com", sess.Email)
	}
	if deref(sess.DisplayName) != "New User One" {
		t.Fatalf("session.display_name = %v, want New User One", sess.DisplayName)
	}
	accountID := deref(sess.AccountId)
	userID := deref(sess.UserId)
	if accountID == "" || userID == "" {
		t.Fatalf("expected non-empty account_id and user_id: %+v", sess)
	}

	var sawRefreshCookie bool
	for _, c := range rec.Result().Cookies() {
		if c.Name == authweb.RefreshCookieName && c.Value != "" && c.HttpOnly {
			sawRefreshCookie = true
		}
	}
	if !sawRefreshCookie {
		t.Fatalf("expected HttpOnly %s cookie to be set", authweb.RefreshCookieName)
	}

	// Verify Casbin owner grouping row and hash-chained audit row were committed atomically.
	var casbinCount int64
	if err := env.db.Table("casbin_rule").
		Where("ptype = ? AND v0 = ? AND v1 = ? AND v2 = ?", "g", "user:"+userID, "role:owner", "acct:"+accountID).
		Count(&casbinCount).Error; err != nil {
		t.Fatalf("count casbin_rule: %v", err)
	}
	if casbinCount != 1 {
		t.Fatalf("casbin_rule owner g count = %d, want 1", casbinCount)
	}

	var auditRow approvals.AuditEvent
	if err := env.db.Table("audit_events").
		Where("account_id = ? AND action = ?", accountID, "user_signed_up").
		Take(&auditRow).Error; err != nil {
		t.Fatalf("read audit_events: %v", err)
	}
	if auditRow.Hash == "" || auditRow.Outcome != "allow" {
		t.Fatalf("unexpected audit row: %+v", auditRow)
	}

	// Verify newly signed-up user can immediately sign in via passwordLogin with username.
	loginBody, _ := json.Marshal(map[string]any{
		"identifier": "newuser01",
		"password":   "FreshAccountPass!2026",
	})
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/login", bytes.NewReader(loginBody))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.RemoteAddr = "198.51.100.21:44444"
	loginRec := httptest.NewRecorder()
	env.router.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("subsequent passwordLogin status = %d, want 200; body=%s", loginRec.Code, loginRec.Body.String())
	}

	// 2. X-Hugo-Signup-Secret header fallback with omitted body signupSecret, username, displayName.
	rec2 := doSignupRequest(t, env.router, map[string]any{
		"email":    "header.only@example.com",
		"password": "HeaderFallbackPass!2026",
	}, map[string]string{
		passwordauth.HeaderSignupSecret: signupSecret,
	})
	if rec2.Code != http.StatusCreated {
		t.Fatalf("header fallback status = %d, want 201; body=%s", rec2.Code, rec2.Body.String())
	}
	var sess2 gen.Session
	if err := json.Unmarshal(rec2.Body.Bytes(), &sess2); err != nil {
		t.Fatalf("decode header fallback session: %v", err)
	}
	if sess2.Email == nil || string(*sess2.Email) != "header.only@example.com" {
		t.Fatalf("sess2.email = %v, want header.only@example.com", sess2.Email)
	}
}

func TestAC4_SignUpValidationAndDuplicateConflicts(t *testing.T) {
	env := newSignupTestEnv(t, "local", "", map[string]string{
		passwordauth.EnvSignupSecret: "local-signup-secret-2026",
	}, nil)

	validationCases := []struct {
		name string
		body any
	}{
		{name: "malformed_json", body: "{invalid"},
		{
			name: "invalid_email",
			body: map[string]any{
				"email":        "not-an-email",
				"password":     "ValidLongPassword!2026",
				"signupSecret": "local-signup-secret-2026",
			},
		},
		{
			name: "short_password",
			body: map[string]any{
				"email":        "valid@example.com",
				"password":     "short123",
				"signupSecret": "local-signup-secret-2026",
			},
		},
		{
			name: "invalid_username",
			body: map[string]any{
				"email":        "valid@example.com",
				"password":     "ValidLongPassword!2026",
				"signupSecret": "local-signup-secret-2026",
				"username":     "-bad!name-",
			},
		},
	}
	for _, tc := range validationCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doSignupRequest(t, env.router, tc.body, nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
		})
	}

	// First valid signup succeeds.
	rec1 := doSignupRequest(t, env.router, map[string]any{
		"email":        "dup@example.com",
		"password":     "ValidLongPassword!2026",
		"signupSecret": "local-signup-secret-2026",
		"username":     "dupuser",
	}, nil)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("first signup status = %d, want 201; body=%s", rec1.Code, rec1.Body.String())
	}

	// Duplicate email (case-insensitive) -> 409 Conflict.
	recDupEmail := doSignupRequest(t, env.router, map[string]any{
		"email":        "DUP@EXAMPLE.COM",
		"password":     "ValidLongPassword!2026",
		"signupSecret": "local-signup-secret-2026",
		"username":     "otheruser",
	}, nil)
	if recDupEmail.Code != http.StatusConflict {
		t.Fatalf("duplicate email status = %d, want 409; body=%s", recDupEmail.Code, recDupEmail.Body.String())
	}

	// Duplicate explicit username (case-insensitive) -> 409 Conflict.
	recDupUser := doSignupRequest(t, env.router, map[string]any{
		"email":        "different@example.com",
		"password":     "ValidLongPassword!2026",
		"signupSecret": "local-signup-secret-2026",
		"username":     "DUPUSER",
	}, nil)
	if recDupUser.Code != http.StatusConflict {
		t.Fatalf("duplicate username status = %d, want 409; body=%s", recDupUser.Code, recDupUser.Body.String())
	}

	// Omitted username colliding on local-part ("dupuser@other.com") auto-suffixes cleanly -> 201 Created.
	recDerivedCollision := doSignupRequest(t, env.router, map[string]any{
		"email":        "dupuser@other.example.com",
		"password":     "ValidLongPassword!2026",
		"signupSecret": "local-signup-secret-2026",
	}, nil)
	if recDerivedCollision.Code != http.StatusCreated {
		t.Fatalf("derived username collision status = %d, want 201; body=%s", recDerivedCollision.Code, recDerivedCollision.Body.String())
	}
}

func TestAC5_SignUpExplicitGSMRefFailsClosedWithoutFallback(t *testing.T) {
	sec := corefakes.NewMemorySecrets()
	// HUGO_SIGNUP_SECRET env is set, but explicit HUGO_SIGNUP_SECRET_GSM points to an unpopulated GSM secret.
	env := newSignupTestEnv(t, "dev", "hugo-517401", map[string]string{
		passwordauth.EnvSignupSecret:    "should-not-fallback-secret",
		passwordauth.EnvSignupSecretGSM: "gsm:custom-signup-secret",
	}, sec)

	rec := doSignupRequest(t, env.router, map[string]any{
		"email":        "gsmtest@example.com",
		"password":     "ValidLongPassword!2026",
		"signupSecret": "should-not-fallback-secret",
	}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 fail-closed when explicit GSM secret missing; body=%s", rec.Code, rec.Body.String())
	}

	// Populating the explicit GSM secret enables sign-up dynamically.
	if err := sec.Put(context.Background(), "gsm:custom-signup-secret", "real-custom-gsm-secret"); err != nil {
		t.Fatalf("sec.Put: %v", err)
	}
	rec2 := doSignupRequest(t, env.router, map[string]any{
		"email":        "gsmtest@example.com",
		"password":     "ValidLongPassword!2026",
		"signupSecret": "real-custom-gsm-secret",
	}, nil)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("status after GSM secret populated = %d, want 201; body=%s", rec2.Code, rec2.Body.String())
	}
}

func TestAC5_SignUpRejectsUnresolvedSecretRefInEnvVar(t *testing.T) {
	for _, rawRef := range []string{
		"gsm:hugo-signup-secret",
		"GSM:hugo-signup-secret",
		"env:HUGO_SIGNUP_SECRET",
		"env:UNSET_OTHER_SECRET",
		"keychain:hugo/signup-secret",
	} {
		t.Run(rawRef, func(t *testing.T) {
			sec := corefakes.NewMemorySecrets()
			env := newSignupTestEnv(t, "dev", "hugo-517401", map[string]string{
				passwordauth.EnvSignupSecret: rawRef,
			}, sec)

			// Attempting signup with the literal reference string must fail closed (403 signup_disabled).
			rec := doSignupRequest(t, env.router, map[string]any{
				"email":        "refcheck@example.com",
				"password":     "ValidLongPassword!2026",
				"signupSecret": rawRef,
			}, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status for literal ref %q = %d, want 403; body=%s", rawRef, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "signup_disabled") {
				t.Fatalf("expected signup_disabled for unresolved ref %q, got %s", rawRef, rec.Body.String())
			}
		})
	}
}
