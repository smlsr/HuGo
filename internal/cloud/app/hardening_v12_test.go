package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBugbotV12StructuredJSONAndEscapedQuotes(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		valid bool
		leaks []string
		keeps []string
	}{
		{"v12_1_json_object_scrubbed_structurally",
			`{"msg":"login","password":"a\"JsonPwTok","nested":{"api_key":"JsonApiTok","list":["postgres://u:JsonUrlTok@h/db"]},"n":12345678901234567890,"ok":true,"token":null}`,
			true, []string{"JsonPwTok", "JsonApiTok", "JsonUrlTok"},
			[]string{`{"msg":"login","password":"[REDACTED]","nested":{"api_key":"[REDACTED]","list":["postgres://u:REDACTED@h/db"]},"n":12345678901234567890,"ok":true,"token":null}`}},
		{"v12_1_escaped_quotes_inside_json_string",
			`{"msg":"retry with password=\"EscAssignTok\" and --api-key \"EscFlagTok\" now"}`,
			true, []string{"EscAssignTok", "EscFlagTok"},
			[]string{`password=\"REDACTED\" and --api-key \"REDACTED\" now`}},
		{"v12_1_json_array_and_whitespace_kept",
			"  [{\"secret\":\"ArrTok\"},\"Bearer abc:ArrBearerTok\"]\n",
			true, []string{"ArrTok", "ArrBearerTok"}, []string{"  [{\"secret\":\"[REDACTED]\"},\"Bearer REDACTED\"]\n"}},
		{"v12_1_value_ending_in_escaped_backslash", `{"msg":"password=EndTok\\","n":1}`,
			true, []string{"EndTok"}, []string{`{"msg":"password=REDACTED\\","n":1}`}},
		{"v12_1_truncated_json_escaped_assignment_flag_fs_gsm",
			`{"msg":"password=\"TruncPwTok\" --api-key \"TruncFlagTok\" open \"/tmp/eyJhbGciOiJIUzI1NiJ9.abcdefgh.ijklmnop\": no such file, ref gsm:\"TruncGsmTok\"`,
			false, []string{"TruncPwTok", "TruncFlagTok", "eyJhbGci", "TruncGsmTok"},
			[]string{`password=\"REDACTED\"`, `--api-key \"REDACTED\"`, `open \"[REDACTED]\": no such file`}},
		{"v12_1_escaped_quotes_around_key", `log {\"api_key\":\"EscKeyTok\",\"n\":1}`,
			false, []string{"EscKeyTok"}, []string{`{\"api_key\":\"REDACTED\",\"n\":1}`}},
		{"v12_1_odd_backslash_never_consumed", `{"m":"secret=OddTok\" x`,
			false, []string{"OddTok"}, []string{`secret=REDACTED\" x`}},
		{"v12_1_url_never_crosses_its_closing_quote", `{"u":"redis://localhost","e":"ops@b.example","p":"x`,
			false, nil, []string{`"u":"redis://localhost","e":"ops@b.example"`}},
		{"v12_1_url_never_crosses_single_or_escaped_quote", `'redis://localhost','ops@b' and \"redis://cache\",\"e\":\"a@b\"`,
			false, nil, []string{`'redis://localhost','ops@b'`, `\"redis://cache\",\"e\":\"a@b\"`}},
		{"v12_1_pem_in_truncated_json_string_stops_at_quote", `{"k":"-----BEGIN PRIVATE KEY-----\nMIIPemJsonTok","next":"kept"`,
			false, []string{"PemJsonTok"}, []string{`{"k":"[REDACTED]","next":"kept"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ScrubText(tc.in)
			for _, l := range tc.leaks {
				if strings.Contains(got, l) {
					t.Errorf("leaked %q: %q", l, got)
				}
			}
			for _, k := range tc.keeps {
				if !strings.Contains(got, k) {
					t.Errorf("want %q in %q", k, got)
				}
			}
			if tc.valid && !json.Valid([]byte(got)) {
				t.Errorf("output is not valid JSON: %q", got)
			}
		})
	}

	t.Run("v12_1_scrub_writer_json_lines_stay_valid", func(t *testing.T) {
		var out bytes.Buffer
		w := NewScrubWriter(&out)
		_, _ = w.Write([]byte(`{"level":"error","error":"dial \"postgres://u:WriterPw@h/db\": refused","dsn":"postgres://u:WriterPw2@h/db"}` + "\n"))
		_ = w.Flush()
		line := strings.TrimSuffix(out.String(), "\n")
		if !json.Valid([]byte(line)) || strings.Contains(line, "WriterPw") || !strings.Contains(line, `"dsn":"[REDACTED]"`) {
			t.Errorf("ScrubWriter JSON line = %q", line)
		}
	})
}

func TestBugbotV12PEMStreamingAndTokenPaths(t *testing.T) {
	write := func(lines ...string) string {
		var out bytes.Buffer
		w := NewScrubWriter(&out)
		for _, l := range lines {
			_, _ = w.Write([]byte(l))
		}
		_ = w.Flush()
		return out.String()
	}

	t.Run("v12_1_unclosed_pem_in_json_record_does_not_swallow_later_lines", func(t *testing.T) {
		got := write(`{"k":"-----BEGIN PRIVATE KEY-----\nMIIJsonPemTok`+"\n", `{"msg":"after"}`+"\n", "plain after\n")
		if strings.Contains(got, "JsonPemTok") || !strings.Contains(got, `{"msg":"after"}`+"\n") || !strings.Contains(got, "plain after\n") {
			t.Errorf("stream = %q", got)
		}
	})

	t.Run("v12_1_begin_inside_a_closed_json_string_opens_no_block", func(t *testing.T) {
		got := write(`{"k":"-----BEGIN PRIVATE KEY-----MIIQuotedTok","n":1}`+"\n", "AAAAvisible\n")
		if strings.Contains(got, "QuotedTok") || !strings.HasSuffix(got, "\nAAAAvisible\n") {
			t.Errorf("stream = %q", got)
		}
	})

	t.Run("v12_1_non_pem_line_ends_the_block", func(t *testing.T) {
		got := write("key -----BEGIN RSA PRIVATE KEY-----\n", "Proc-Type: 4,ENCRYPTED\n", "\n", "MIIBodyTok+/=\n", "level=info msg=next\n")
		if strings.Contains(got, "BodyTok") || strings.Contains(got, "Proc-Type") || got != "key [REDACTED]\nlevel=info msg=next\n" {
			t.Errorf("stream = %q", got)
		}
	})

	t.Run("v12_1_flush_clears_pem_state", func(t *testing.T) {
		var out bytes.Buffer
		w := NewScrubWriter(&out)
		_, _ = w.Write([]byte("-----BEGIN PRIVATE KEY-----\n"))
		_ = w.Flush()
		_, _ = w.Write([]byte("AAAAvisible\n"))
		_ = w.Flush()
		if got := out.String(); got != "[REDACTED]\nAAAAvisible\n" {
			t.Errorf("stream after Flush = %q", got)
		}
	})

	t.Run("v12_1_single_case_and_hex_tokens_are_never_plain_paths", func(t *testing.T) {
		for _, p := range []string{
			"/run/sk_live_abcdefgh12345678.env", "/run/0123456789abcdef0123.env", "/run/ABCDEFGH12345678WXYZ.env",
			"/run/hgs_abcdefgh.env", "/run/a1b2c3d4e5f6a7b8c9d0/x.env",
		} {
			got := ScrubError(&fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist})
			if strings.Contains(got, strings.TrimSuffix(strings.TrimPrefix(p, "/run/"), ".env")) {
				t.Errorf("ScrubError(PathError %q) = %q, want the token path redacted", p, got)
			}
		}
		for _, p := range []string{"/etc/hugo/config.yaml", "/tmp/build123.env", "config/staging.env"} {
			if got := ScrubError(&fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}); !strings.Contains(got, p) {
				t.Errorf("ScrubError(PathError %q) = %q, want the plain path kept", p, got)
			}
		}
	})
}

func TestBugbotV12EncodedProbePathsAndEnvNames(t *testing.T) {
	application, err := New(context.Background(), Config{Role: RoleHub, Env: "test"}, WithTelemetry(testTelemetry(t, "hugo-cloud-hub", nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close(context.Background()) })
	for _, tc := range []struct {
		method, target string
		code           int
	}{
		{"FOO", "/%68ealthz", http.StatusNotFound},
		{http.MethodPost, "/%76ersion", http.StatusNotFound},
		{http.MethodGet, "/%68ealthz", http.StatusNotFound},
		{"FOO", "/version", http.StatusMethodNotAllowed},
	} {
		rec := httptest.NewRecorder()
		application.Router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.target, nil))
		if rec.Code != tc.code {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.target, rec.Code, tc.code)
		}
	}

	for name, want := range map[string]bool{
		"dev": true, "Staging": true, "prod-eu_1": true,
		"ProdSecretTok12345678": false, "prodsecrettok12345678": false, "../x": false, "": false,
	} {
		if got := PlainEnvName(name); got != want {
			t.Errorf("PlainEnvName(%q) = %v, want %v", name, got, want)
		}
	}
}
