package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactClosingQuoteDoesNotSwallowFollowingJSON(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		want   []string
		forbid []string
	}{
		{
			name:   "unrewritten quoted string then escaped quote and secret before JSON object",
			in:     `label="ok" api_key=inline_secret_1 \"note\" {"client_secret": {"raw": "nested_obj_secret"}, "tokens": ["arr_tok_1", "arr_tok_2"], "safe": "keep"}`,
			want:   []string{`label="ok"`, `api_key=[REDACTED]`, `"client_secret":"[REDACTED]"`, `"tokens":"[REDACTED]"`, `"safe":"keep"`},
			forbid: []string{"inline_secret_1", "nested_obj_secret", "arr_tok_1", "arr_tok_2"},
		},
		{
			name:   "unrewritten quoted string then secret key prefix and escaped quote before JSON",
			in:     `tag="req-1" token=\"escaped\" {"FCM_CREDENTIALS": {"private_key": "fcm_nested_priv", "client_id": "fcm_cid"}, "ok": true}`,
			want:   []string{`tag="req-1"`, `"FCM_CREDENTIALS":"[REDACTED]"`, `"ok":true`},
			forbid: []string{"fcm_nested_priv", "fcm_cid"},
		},
		{
			name:   "unpaired quote with escaped quote and inline secret before JSON object",
			in:     `unpaired " api_key=unpaired_inline_secret \"x\" {"client_secret": {"raw": "unpaired_nested_secret"}}`,
			want:   []string{`api_key=[REDACTED]`, `"client_secret":"[REDACTED]"`},
			forbid: []string{"unpaired_inline_secret", "unpaired_nested_secret"},
		},
		{
			name:   "unterminated quote on line before JSON object",
			in:     "msg=\"unterminated\n{\"client_secret\":{\"raw\":\"next_line_secret\"},\"ok\":true}",
			want:   []string{`"client_secret":"[REDACTED]"`, `"ok":true`},
			forbid: []string{"next_line_secret"},
		},
		{
			name:   "quoted password before JSON object redacts both",
			in:     `label="safe" password="p@ss\"word" {"credentials": ["cred_a", "cred_b"]}`,
			want:   []string{`label="safe"`, `password="[REDACTED]"`, `"credentials":"[REDACTED]"`},
			forbid: []string{"p@ss", "cred_a", "cred_b"},
		},
		{
			name:   "unpaired quote before secret primitive array and trailing quoted string",
			in:     `unpaired " secret_tokens=[111, 222] trailing "ok"`,
			want:   []string{`secret_tokens=[REDACTED]`, `"ok"`},
			forbid: []string{"111", "222"},
		},
		{
			name:   "unpaired quote before escaped JSON string literal with nested secret object",
			in:     `unpaired " payload="{\"client_secret\":{\"raw\":\"esc_obj_secret\"},\"ok\":true}"`,
			want:   []string{`\"client_secret\":\"[REDACTED]\"`, `\"ok\":true`},
			forbid: []string{"esc_obj_secret"},
		},
		{
			name:   "unrewritten quoted string followed by escaped quote and secret key assignment before JSON object",
			in:     `msg="ok" prefix \" secret_obj={"nested": {"raw": "secret_obj_leak"}, "items": ["tok_a"]}`,
			want:   []string{`msg="ok"`, `secret_obj=[REDACTED]`},
			forbid: []string{"secret_obj_leak", "tok_a"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Redact(tc.in)
			for _, bad := range tc.forbid {
				if strings.Contains(got, bad) {
					t.Errorf("Redact(%q) leaked %q in %q", tc.in, bad, got)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("Redact(%q) = %q, want substring %q", tc.in, got, want)
				}
			}
			if again := Redact(got); again != got {
				t.Errorf("Redact is not idempotent: first=%q second=%q", got, again)
			}
		})
	}
}

func TestRedactPrefixedAndInlineAuthorizationHeaders(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		want   []string
		forbid []string
	}{
		{
			name:   "timestamp-prefixed non-bearer Authorization header",
			in:     `2026-12-13T05:00:00Z ERROR Authorization: CustomScheme opaque-secret-token-123`,
			want:   []string{`2026-12-13T05:00:00Z ERROR Authorization: [REDACTED]`},
			forbid: []string{"CustomScheme", "opaque-secret-token-123"},
		},
		{
			name:   "timestamp-prefixed lowercase authorization header",
			in:     `2026-12-13T05:00:00Z WARN authorization: Token lower_secret_tok_999`,
			want:   []string{`2026-12-13T05:00:00Z WARN authorization: [REDACTED]`},
			forbid: []string{"Token", "lower_secret_tok_999"},
		},
		{
			name:   "level-prefixed Proxy-Authorization Negotiate header",
			in:     `[WARN] Proxy-Authorization: Negotiate YIIFproxySecretPayload==`,
			want:   []string{`[WARN] Proxy-Authorization: [REDACTED]`},
			forbid: []string{"Negotiate", "YIIFproxySecretPayload"},
		},
		{
			name:   "prefixed AWS4-HMAC-SHA256 Authorization header",
			in:     `2026-12-13T05:00:00Z WARN Authorization: AWS4-HMAC-SHA256 Credential=AKIA1234567890ABCDEF/20261212/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=deadbeefcafe999`,
			want:   []string{`2026-12-13T05:00:00Z WARN Authorization: [REDACTED]`},
			forbid: []string{"AWS4-HMAC-SHA256", "AKIA1234567890ABCDEF", "deadbeefcafe999"},
		},
		{
			name:   "prefixed Digest Proxy-Authorization header redacts to end of line",
			in:     `2026-12-13T05:00:00Z WARN Proxy-Authorization: Digest username="Mufasa", realm="test", response="digestsecret777"; status=401`,
			want:   []string{`2026-12-13T05:00:00Z WARN Proxy-Authorization: [REDACTED]`},
			forbid: []string{"Digest", "Mufasa", "digestsecret777"},
		},
		{
			name:   "prefixed auth-param Authorization header still redacts trailing non-param secret",
			in:     `2026-12-13T05:00:00Z WARN Authorization: ApiKey k=v trailing_secret_after_param`,
			want:   []string{`2026-12-13T05:00:00Z WARN Authorization: [REDACTED]`},
			forbid: []string{"ApiKey", "trailing_secret_after_param"},
		},
		{
			name:   "inline bracketed Digest Proxy-Authorization redacts to end of line",
			in:     `headers=[Proxy-Authorization: Digest username="Mufasa", response="digest_in_list", X-Request-Id: req-keep-digest]`,
			want:   []string{`headers=[Proxy-Authorization: [REDACTED]`},
			forbid: []string{"Digest", "Mufasa", "digest_in_list"},
		},
		{
			name:   "inline semicolon-separated Authorization header redacts to end of line",
			in:     `GET /api/v1/bots; Authorization: ApiKey my_inline_api_key_456; X-Request-Id: req-keep-1`,
			want:   []string{`GET /api/v1/bots; Authorization: [REDACTED]`},
			forbid: []string{"ApiKey", "my_inline_api_key_456"},
		},
		{
			name:   "inline bracketed header list with Proxy-Authorization redacts to end of line",
			in:     `headers=[Proxy-Authorization: CustomScheme bracket_secret_val, X-Request-Id: req-keep-2]`,
			want:   []string{`headers=[Proxy-Authorization: [REDACTED]`},
			forbid: []string{"CustomScheme", "bracket_secret_val"},
		},
		{
			name:   "inline quoted Authorization header string redacts to end of line",
			in:     `err="Authorization: Token quoted_header_secret_789" next=keep`,
			want:   []string{`err="Authorization: [REDACTED]`},
			forbid: []string{"Token", "quoted_header_secret_789"},
		},
		{
			name:   "embedded JSON Authorization header preserves valid JSON",
			in:     `resp={"Authorization":"CustomScheme json_hdr_secret","X-Request-Id":"req-keep-3"}`,
			want:   []string{`"Authorization":"[REDACTED]"`, `"X-Request-Id":"req-keep-3"`},
			forbid: []string{"CustomScheme", "json_hdr_secret"},
		},
		{
			name:   "prefixed Authorization header containing embedded JSON object and trailing secret",
			in:     `2026-12-13T05:00:00Z WARN Authorization: CustomScheme {"kid":"k1"} trailing-header-secret`,
			want:   []string{`2026-12-13T05:00:00Z WARN Authorization: [REDACTED]`},
			forbid: []string{"CustomScheme", "k1", "trailing-header-secret"},
		},
		{
			name:   "escaped JSON string containing inline Authorization header preserves escaped quotes",
			in:     `raw="{\"msg\":\"GET /x; Authorization: ApiKey esc_hdr_secret\"}"`,
			want:   []string{`\"GET /x; Authorization: [REDACTED]\"`},
			forbid: []string{"ApiKey", "esc_hdr_secret"},
		},
		{
			name:   "lowercase word prefixed authorization header with multi-token scheme value",
			in:     `header authorization: CustomScheme tok_part_1 tok_part_2`,
			want:   []string{`header authorization: [REDACTED]`},
			forbid: []string{"CustomScheme", "tok_part_1", "tok_part_2"},
		},
		{
			name:   "inline comma-separated Authorization header in braces redacts to end of line",
			in:     `{X-Request-Id: req-keep-4, Authorization: Token brace_secret_val}`,
			want:   []string{`{X-Request-Id: req-keep-4, Authorization: [REDACTED]`},
			forbid: []string{"Token", "brace_secret_val"},
		},
		{
			name:   "escaped JSON string with auth-param Authorization preserves escaped quote",
			in:     `raw="{\"msg\":\"Authorization: Digest realm=test\"}"`,
			want:   []string{`\"Authorization: [REDACTED]\"`},
			forbid: []string{"Digest", "realm=test"},
		},
		{
			name:   "fake REDACTED prefix inside Authorization header still redacts trailing secret",
			in:     `2026-12-13T05:00:00Z WARN Authorization: [REDACTED] real_trailing_secret_999`,
			want:   []string{`2026-12-13T05:00:00Z WARN Authorization: [REDACTED]`},
			forbid: []string{"real_trailing_secret_999"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Redact(tc.in)
			for _, bad := range tc.forbid {
				if strings.Contains(got, bad) {
					t.Errorf("Redact(%q) leaked %q in %q", tc.in, bad, got)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("Redact(%q) = %q, want substring %q", tc.in, got, want)
				}
			}
			if again := Redact(got); again != got {
				t.Errorf("Redact is not idempotent: first=%q second=%q", got, again)
			}
		})
	}
}

func TestRedactBugbotR5Regressions(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		want   []string
		forbid []string
	}{
		{
			name:   "R5-1 escaped quotes and backslash-n inside Authorization value",
			in:     `msg="Authorization: Digest username=\\\"Mufasa\\\", response=\"r5_esc_secret\"\nX-Trailing: r5_after_escaped_newline" next=r5_tail`,
			want:   []string{`msg="Authorization: [REDACTED]`},
			forbid: []string{"Mufasa", "r5_esc_secret", "r5_after_escaped_newline", "r5_tail"},
		},
		{
			name:   "R5-2 SigV4 SignedHeaders semicolons before Signature",
			in:     `GET /x; Authorization: AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20261213/us-east-1/s3/aws4_request, SignedHeaders=host;x-amz-date, Signature=r5sigv4deadbeef`,
			want:   []string{`GET /x; Authorization: [REDACTED]`},
			forbid: []string{"AKIDEXAMPLE", "x-amz-date", "r5sigv4deadbeef"},
		},
		{
			name:   "R5-3 unpaired quote before text literal holding escaped nested JSON secret",
			in:     `unpaired " note="prefix {\"client_secret\":{\"raw\":\"r5_nested_esc\"}}" after=keep`,
			want:   []string{`\"client_secret\":[REDACTED]`},
			forbid: []string{"r5_nested_esc"},
		},
		{
			name:   "R5-4 secret primitive array before quoted and escaped secrets",
			in:     `tokens=[1,2] password="r5_pw_after_array" detail="tokens=[1,2] {\"credentials\":{\"raw\":\"r5_spanned_leak\"}}" after=keep`,
			want:   []string{`tokens=[REDACTED] password="[REDACTED]"`, `\"credentials\":[REDACTED]`},
			forbid: []string{"[1,2]", "r5_pw_after_array", "r5_spanned_leak"},
		},
		{
			name:   "bare secret key directly after a quote",
			in:     `err="token=r5_quoted_bare" note='password=r5_single_bare'`,
			want:   []string{`err="token=[REDACTED]"`, `note='password=[REDACTED]'`},
			forbid: []string{"r5_quoted_bare", "r5_single_bare"},
		},
		{
			name:   "R5-5 apostrophes before Authorization and escaped JSON",
			in:     "user's retry: detail=\"{\\\"api_key\\\":\\\"r5_apos_esc\\\"}\" don't stop\ndon't retry: Authorization: Custom {\"kid\":\"k1\"} r5_after_json",
			want:   []string{`\"api_key\":\"[REDACTED]\"`, `don't stop`, `don't retry: Authorization: [REDACTED]`},
			forbid: []string{"r5_apos_esc", "k1", "r5_after_json"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Redact(tc.in)
			for _, bad := range tc.forbid {
				if strings.Contains(got, bad) {
					t.Errorf("Redact(%q) leaked %q in %q", tc.in, bad, got)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("Redact(%q) = %q, want substring %q", tc.in, got, want)
				}
			}
			if again := Redact(got); again != got {
				t.Errorf("Redact is not idempotent: first=%q second=%q", got, again)
			}
		})
	}
}

func TestRedactJSONInputStaysValidJSON(t *testing.T) {
	in := `{"log":"Authorization: Digest response=\"r5_json_secret\"\nX-Request-Id: req-keep-r5","nested":"prefix {\"client_secret\":{\"raw\":\"r5_json_nested\"}} done","headers":{"Proxy-Authorization":"Basic r5_basic"},"items":[{"token":"r5_item"},"don't Authorization: r5_item_hdr","Bearer r5_bearer_tok"]}`
	got := Redact(in)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("Redact(JSON) produced invalid JSON %q: %v", got, err)
	}
	for _, bad := range []string{"r5_json_secret", "r5_json_nested", "r5_basic", "r5_item", "r5_item_hdr", "r5_bearer_tok"} {
		if strings.Contains(got, bad) {
			t.Errorf("Redact(JSON) leaked %q in %q", bad, got)
		}
	}
	if parsed["log"] != "Authorization: [REDACTED]\nX-Request-Id: req-keep-r5" {
		t.Errorf("expected header redacted to its decoded line end only, got %#v", parsed["log"])
	}
	if again := Redact(got); again != got {
		t.Errorf("Redact is not idempotent: first=%q second=%q", got, again)
	}

	// Top-level JSON string scalar roots must remain valid JSON and idempotent.
	scalarCases := []struct {
		name   string
		in     string
		want   string
		forbid []string
	}{
		{
			name:   "top-level JSON string with Authorization header",
			in:     `"Authorization: Bearer r6_scalar_tok"`,
			want:   "Authorization: [REDACTED]",
			forbid: []string{"r6_scalar_tok"},
		},
		{
			name:   "top-level JSON string with newline and KV secret",
			in:     `"line1\npassword=r6_scalar_pw"`,
			want:   "line1\npassword=[REDACTED]",
			forbid: []string{"r6_scalar_pw"},
		},
		{
			name:   "top-level JSON string with Authorization line before safe second line",
			in:     `"Authorization: Digest response=\"r6_scalar_digest\"\nX-Request-Id: req-keep-r6"`,
			want:   "Authorization: [REDACTED]\nX-Request-Id: req-keep-r6",
			forbid: []string{"r6_scalar_digest"},
		},
	}
	for _, tc := range scalarCases {
		t.Run(tc.name, func(t *testing.T) {
			gotScalar := Redact(tc.in)
			var decoded string
			if err := json.Unmarshal([]byte(gotScalar), &decoded); err != nil {
				t.Fatalf("Redact(%q) produced invalid JSON string %q: %v", tc.in, gotScalar, err)
			}
			if decoded != tc.want {
				t.Errorf("Redact(%q) decoded = %q, want %q", tc.in, decoded, tc.want)
			}
			for _, bad := range tc.forbid {
				if strings.Contains(gotScalar, bad) {
					t.Errorf("Redact(%q) leaked %q in %q", tc.in, bad, gotScalar)
				}
			}
			if again := Redact(gotScalar); again != gotScalar {
				t.Errorf("Redact is not idempotent on JSON string scalar: first=%q second=%q", gotScalar, again)
			}
		})
	}
}

func FuzzRedactJSONValidAndIdempotent(f *testing.F) {
	for _, seed := range []string{
		`{"a":"Authorization: x\ny","token":"t"}`,
		`"Authorization: Bearer tok"`,
		`"line1\npassword=sec"`,
		`msg="{\"api_key\":\"s\"}" k=v`,
		`user's Authorization: x {"a":1}`,
		`tokens=[1,2] "x {\"secret\":{\"r\":\"s\"}}"`,
		`[{"cookie":"c"},"Bearer abc"]`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		got := Redact(in)
		if json.Valid([]byte(in)) && !json.Valid([]byte(got)) {
			t.Fatalf("Redact(%q) turned valid JSON into %q", in, got)
		}
		if again := Redact(got); again != got {
			t.Fatalf("Redact is not idempotent: %q -> %q -> %q", in, got, again)
		}
	})
}
