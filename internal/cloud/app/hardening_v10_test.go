package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/internal/telemetry"
)

func TestBugbotV10ScrubAssignmentsPathsAndJSON(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		leaks []string
		keeps []string
	}{
		{"v10_1a_manifest_key_names",
			"SESSION_SIGNING_KEY=SignPw KMS_KEY_DATA=KmsPw BIFROST_ADMIN_KEY=AdminPw APNS_KEY=ApnsPw WEBPUSH_VAPID_PRIVATE=VapidPw BIFROST_LOCAL_DEV_VK=VkPw HUGO_COMPANION_LINK=LinkPw HUGO_COMPUTER_ID=CompPw E2B_API_KEY=E2bPw FCM_CREDENTIALS=FcmPw",
			[]string{"SignPw", "KmsPw", "AdminPw", "ApnsPw", "VapidPw", "VkPw", "LinkPw", "CompPw", "E2bPw", "FcmPw"},
			[]string{"SESSION_SIGNING_KEY=REDACTED", "BIFROST_LOCAL_DEV_VK=REDACTED"}},
		{"v10_1a_json_colon_assignment", `{"api_key": "JsonKeyPw", "n": 1, 'password':'SqJsonPw'}`,
			[]string{"JsonKeyPw", "SqJsonPw"}, []string{`{"api_key": "REDACTED", "n": 1, 'password':'REDACTED'}`}},
		{"v10_1a_yaml_line_start", "kind: x\n  password: YamlPw\ntoken:YamlTok",
			[]string{"YamlPw", "YamlTok"}, []string{"  password: REDACTED\n", "token:REDACTED"}},
		{"v10_1a_go_error_label_is_not_an_assignment", "resolve secret DATABASE_URL: access failed",
			nil, []string{"resolve secret DATABASE_URL: access failed"}},
		{"v10_1a_assignment_after_error_label", "secret DATABASE_URL: password=LabelPw",
			[]string{"LabelPw"}, []string{"secret DATABASE_URL: password=REDACTED"}},
		{"v10_1a_escaped_double_quote", `password="ab\"EscTail" next`,
			[]string{"EscTail"}, []string{`password="REDACTED" next`}},
		{"v10_1a_escaped_single_quote", `secret='a\'SqTail' ok`,
			[]string{"SqTail"}, []string{`secret='REDACTED' ok`}},
		{"v10_1a_unterminated_quote", `token="OpenTok rest`,
			[]string{"OpenTok", "rest"}, []string{`token="REDACTED`}},
		{"v10_1a_json_escaped_quotes", `{"msg":"login token=\"EscJsonTok\" failed"}`,
			[]string{"EscJsonTok"}, []string{`token=\"REDACTED\" failed"}`}},
		{"v10_1a_jwt_path_operand", "open eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl: no such file or directory",
			[]string{"eyJ"}, []string{"open [REDACTED]: no such file"}},
		{"v10_1a_high_entropy_path_operand", "stat /run/dsnSecretToken987654.env: permission denied",
			[]string{"dsnSecretToken987654"}, []string{"stat [REDACTED]: permission denied"}},
		{"v10_1a_plain_path_operand_kept", "open config/local.env: no such file or directory",
			nil, []string{"open config/local.env: no such file"}},
		{"v10_1b_json_url_field_keeps_next_field", `{"msg":"dial failed","url":"postgres://u:JsonPw@h:5432/db","next":"kept"}`,
			[]string{"JsonPw"}, []string{`"url":"postgres://u:REDACTED@h:5432/db","next":"kept"}`}},
		{"v10_1b_json_escaped_url_keeps_backslash", `{"msg":"dial \"postgres://u:EscPw@h/db\" failed","n":1}`,
			[]string{"EscPw"}, []string{`dial \"postgres://u:REDACTED@h/db\" failed","n":1}`}},
		{"v10_1b_quote_inside_password_stays_in_userinfo", `dial postgres://u:pa"QuotePw@h/db end`,
			[]string{"QuotePw"}, []string{"postgres://u:REDACTED@h/db end"}},
		{"v10_1b_single_quoted_url_then_field", `'postgres://u:SqPw@h/db',next`,
			[]string{"SqPw"}, []string{`'postgres://u:REDACTED@h/db',next`}},
		{"v10_1b_mid_token_digits_underscore", "got tok_123://SecretPart end",
			[]string{"tok_123", "SecretPart"}, []string{"got [REDACTED] end"}},
		{"v10_1b_mid_token_userinfo_prefix", "got user@part:postgres://u:pw@h end",
			[]string{"user@part", "u:pw"}, []string{"got [REDACTED] end"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ScrubText(tc.in)
			for _, leak := range tc.leaks {
				if strings.Contains(got, leak) {
					t.Errorf("ScrubText leaked %q: %q", leak, got)
				}
			}
			for _, keep := range tc.keeps {
				if !strings.Contains(got, keep) {
					t.Errorf("ScrubText = %q, want it to contain %q", got, keep)
				}
			}
		})
	}

	t.Run("v10_1a_token_paths_are_never_protected", func(t *testing.T) {
		for _, p := range []string{"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl", "/run/dsnSecretToken987654.env", "abcdefgh12.ijklmnop34.qrstuvwx56"} {
			got := ScrubError(&fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist})
			if got != "open [REDACTED]: file does not exist" {
				t.Errorf("ScrubError(PathError %q) = %q, want the path redacted", p, got)
			}
		}
		if got := ScrubError(&fs.PathError{Op: "open", Path: "seed/manifests/000-index.yaml", Err: fs.ErrNotExist}); !strings.Contains(got, "seed/manifests/000-index.yaml") {
			t.Errorf("plain path redacted: %q", got)
		}
	})

	t.Run("v10_1b_scrub_writer_keeps_json_lines_valid", func(t *testing.T) {
		var out bytes.Buffer
		w := NewScrubWriter(&out)
		lines := []string{
			`{"level":"ERROR","msg":"dial failed","url":"postgres://u:WPw@h:5432/db","next":"kept"}`,
			`{"msg":"dial \"redis://:WRedisPw@cache:6379/0\" failed","api_key":"WKey","n":1}`,
			`{"err":"open eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl: denied","password":"a\"WEsc"}`,
		}
		for _, l := range lines {
			_, _ = w.Write([]byte(l + "\n"))
		}
		for i, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			if !json.Valid([]byte(l)) {
				t.Errorf("line %d not valid JSON after scrub: %s", i, l)
			}
			for _, leak := range []string{"WPw", "WRedisPw", "WKey", "WEsc", "eyJ"} {
				if strings.Contains(l, leak) {
					t.Errorf("line %d leaked %q: %s", i, leak, l)
				}
			}
		}
		if !strings.Contains(out.String(), `"next":"kept"`) {
			t.Errorf("scrub swallowed the next JSON field: %s", out.String())
		}
	})
}

func TestBugbotV10HeadProbesServeListenerAndSecretIDs(t *testing.T) {
	t.Run("v10_2a_head_probes_have_no_allow_and_a_named_route", func(t *testing.T) {
		exp := tracetest.NewInMemoryExporter()
		p, err := telemetry.Setup(context.Background(), "hugo-cloud-hub",
			telemetry.WithEnvironment("test"),
			telemetry.WithEndpoint("http://127.0.0.1:1"),
			telemetry.WithExportTimeout(50*time.Millisecond),
			telemetry.WithMetricInterval(time.Hour),
			telemetry.WithLogWriter(&bytes.Buffer{}),
			telemetry.WithWarningWriter(&bytes.Buffer{}),
			telemetry.WithSetGlobal(false),
			telemetry.WithDisableRetry(),
			telemetry.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(exp)),
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = p.Shutdown(context.Background()) })
		application, err := New(context.Background(), Config{Role: RoleHub, Env: "test"}, WithTelemetry(p))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = application.Close(context.Background()) })
		for _, path := range []string{"/healthz", "/readyz", "/version"} {
			rec := httptest.NewRecorder()
			application.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, path, nil))
			if rec.Code != http.StatusOK || rec.Body.Len() != 0 || len(rec.Header().Values("Allow")) != 0 {
				t.Errorf("HEAD %s = %d body=%d Allow=%q, want 200, no body, no Allow", path, rec.Code, rec.Body.Len(), rec.Header().Values("Allow"))
			}
		}
		names := map[string]bool{}
		for _, s := range exp.GetSpans() {
			names[s.Name] = true
		}
		for _, want := range []string{"HEAD /healthz", "HEAD /readyz", "HEAD /version"} {
			if !names[want] {
				t.Errorf("span %q missing; got %v", want, names)
			}
		}
		rec := httptest.NewRecorder()
		application.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/version", nil))
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("POST /version = %d Allow=%q, want 405 with Allow: GET, HEAD", rec.Code, rec.Header().Get("Allow"))
		}
	})

	serve := func(t *testing.T, runners ...RoleRunner) (error, time.Duration) {
		t.Helper()
		application, err := New(context.Background(), Config{Role: RoleWorker, Env: "test", ShutdownTimeout: 150 * time.Millisecond},
			WithTelemetry(testTelemetry(t, "hugo-cloud-worker", nil)))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range runners {
			application.AddRoleRunner(RoleWorker, r)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- application.ServeListener(ctx, ln) }()
		time.Sleep(50 * time.Millisecond)
		start := time.Now()
		cancel()
		select {
		case err := <-done:
			return err, time.Since(start)
		case <-time.After(5 * time.Second):
			t.Fatal("ServeListener blocked past ShutdownTimeout")
			return nil, 0
		}
	}

	t.Run("v10_2b_hung_runner_is_bounded_by_shutdown_timeout", func(t *testing.T) {
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		err, took := serve(t, func(context.Context) error { <-release; return nil })
		if took > 2*time.Second || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "did not stop within shutdown timeout") {
			t.Errorf("ServeListener = %v after %v, want a deadline error within the shutdown timeout", err, took)
		}
	})

	t.Run("v10_2b_runner_drain_errors_are_joined", func(t *testing.T) {
		errA, errB := errors.New("runner A flush failed"), errors.New("runner B flush failed")
		err, _ := serve(t,
			func(ctx context.Context) error { <-ctx.Done(); return errA },
			func(ctx context.Context) error { <-ctx.Done(); return errB },
			func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
		)
		if !errors.Is(err, errA) || !errors.Is(err, errB) || errors.Is(err, context.Canceled) {
			t.Errorf("ServeListener = %v, want both drain errors joined and no context.Canceled", err)
		}
	})

	t.Run("v10_2c_malformed_secret_ids_fail_closed", func(t *testing.T) {
		env := map[string]string{"HUGO_ENV": "dev", "GOOGLE_CLOUD_PROJECT": "demo-project", "HUGO_SECRET_IDS_JSON": `{"DATABASE_URL": SecretIdsTok`}
		_, _, err := LoadConfigWithOptions(context.Background(), ConfigFlags{Role: "api"}, mapLookup(env))
		if !errors.Is(err, errInvalidSecretIDs) || strings.Contains(err.Error(), "SecretIdsTok") {
			t.Errorf("LoadConfigWithOptions = %v, want the fixed HUGO_SECRET_IDS_JSON error", err)
		}
		_, err = ResolveDatabaseURL(context.Background(), mapLookup(env), "", "")
		if !errors.Is(err, errInvalidSecretIDs) || strings.Contains(err.Error(), "SecretIdsTok") {
			t.Errorf("ResolveDatabaseURL = %v, want the fixed HUGO_SECRET_IDS_JSON error", err)
		}
		env["HUGO_SECRET_IDS_JSON"] = "  "
		if _, err := ResolveDatabaseURL(context.Background(), mapLookup(env), "", ""); err != nil {
			t.Errorf("blank HUGO_SECRET_IDS_JSON: %v, want no error", err)
		}
	})
}
