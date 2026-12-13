package main

import (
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
			name:   "prefixed Digest Proxy-Authorization header preserves semicolon-separated trailing fields",
			in:     `2026-12-13T05:00:00Z WARN Proxy-Authorization: Digest username="Mufasa", realm="test", response="digestsecret777"; status=401`,
			want:   []string{`Proxy-Authorization: [REDACTED]; status=401`},
			forbid: []string{"Digest", "Mufasa", "digestsecret777"},
		},
		{
			name:   "prefixed auth-param Authorization header still redacts trailing non-param secret",
			in:     `2026-12-13T05:00:00Z WARN Authorization: ApiKey k=v trailing_secret_after_param`,
			want:   []string{`2026-12-13T05:00:00Z WARN Authorization: [REDACTED]`},
			forbid: []string{"ApiKey", "trailing_secret_after_param"},
		},
		{
			name:   "inline bracketed Digest Proxy-Authorization preserves subsequent comma-separated header",
			in:     `headers=[Proxy-Authorization: Digest username="Mufasa", response="digest_in_list", X-Request-Id: req-keep-digest]`,
			want:   []string{`headers=[Proxy-Authorization: [REDACTED], X-Request-Id: req-keep-digest]`},
			forbid: []string{"Digest", "Mufasa", "digest_in_list"},
		},
		{
			name:   "inline semicolon-separated Authorization header",
			in:     `GET /api/v1/bots; Authorization: ApiKey my_inline_api_key_456; X-Request-Id: req-keep-1`,
			want:   []string{`Authorization: [REDACTED];`, `X-Request-Id: req-keep-1`},
			forbid: []string{"ApiKey", "my_inline_api_key_456"},
		},
		{
			name:   "inline bracketed header list with Proxy-Authorization",
			in:     `headers=[Proxy-Authorization: CustomScheme bracket_secret_val, X-Request-Id: req-keep-2]`,
			want:   []string{`headers=[Proxy-Authorization: [REDACTED], X-Request-Id: req-keep-2]`},
			forbid: []string{"CustomScheme", "bracket_secret_val"},
		},
		{
			name:   "inline quoted Authorization header string preserves quotes",
			in:     `err="Authorization: Token quoted_header_secret_789" next=keep`,
			want:   []string{`err="Authorization: [REDACTED]"`, `next=keep`},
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
			name:   "inline comma-separated Authorization header in braces preserves closing brace",
			in:     `{X-Request-Id: req-keep-4, Authorization: Token brace_secret_val}`,
			want:   []string{`{X-Request-Id: req-keep-4, Authorization: [REDACTED]}`},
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
