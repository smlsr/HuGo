package app

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"
)

func TestBugbotV14ScannerAndErrorScrub(t *testing.T) {
	check := func(t *testing.T, got string, leaks, keeps []string) {
		t.Helper()
		for _, l := range leaks {
			if strings.Contains(got, l) {
				t.Errorf("leaked %q: %q", l, got)
			}
		}
		for _, k := range keeps {
			if !strings.Contains(got, k) {
				t.Errorf("want %q in %q", k, got)
			}
		}
	}

	for _, tc := range []struct {
		name, in     string
		leaks, keeps []string
	}{
		{"v14_1_spaced_empty_value_leaves_next_key", `password= api_token="SpacedNextTok"`,
			[]string{"SpacedNextTok"}, []string{`password= api_token="REDACTED"`}},
		{"v14_1_spaced_empty_value_leaves_next_flag", `password: --api-key=FlagEqTok`,
			[]string{"FlagEqTok"}, []string{`password: --api-key=REDACTED`}},
		{"v14_1_yaml_header_never_takes_next_line", "secrets:\n  api_key: YamlNextTok\n",
			[]string{"YamlNextTok"}, []string{"secrets:\n  api_key: REDACTED\n"}},
		{"v14_1_yaml_header_keeps_next_plain_key", "secrets:\n  region: us-east1\n",
			nil, []string{"secrets:\n  region: us-east1\n"}},
		{"v14_1_unspaced_key_shaped_value_is_the_value", `password=api_token==`,
			[]string{"api_token"}, []string{`password=REDACTED`}},
		{"v14_2_unmatched_earlier_quote_does_not_enclose_value", `err: "unclosed detail api_key="UnmatchedTok"`,
			[]string{"UnmatchedTok"}, []string{`api_key="REDACTED"`}},
		{"v14_2_enclosing_string_still_bounds_escaped_value", `msg="api_key=\"EnclosedTok\"" next=1`,
			[]string{"EnclosedTok"}, []string{`api_key=\"REDACTED\"" next=1`}},
		{"v14_5_token_user_with_empty_password", `https://sk_live_abcd1234:@api.example.com/x`,
			[]string{"sk_live_abcd1234"}, []string{`https://REDACTED@api.example.com/x`}},
		{"v14_5_basic_auth_with_empty_password", `https://deploybot:@api.example.com/x`,
			[]string{"deploybot"}, []string{`https://REDACTED@api.example.com/x`}},
		{"v14_5_token_shaped_user", `https://ABCDEFGH12345678:pw@h.example/x`,
			[]string{"ABCDEFGH12345678"}, []string{`https://REDACTED@h.example/x`}},
		{"v14_5_jwt_shaped_user", `https://aaaaaaaaaa.bbbbbbbbbb.cccccccccc:pw@h.example/x`,
			[]string{"aaaaaaaaaa"}, []string{`https://REDACTED@h.example/x`}},
		{"v14_5_secret_named_user", `https://api_token:pw@h.example/x`,
			[]string{"api_token"}, []string{`https://REDACTED@h.example/x`}},
		{"v14_5_plain_user_and_password_only_kept", `https://alice:pw@h.example/x redis://:pw@cache:6379/0`,
			[]string{":pw@"}, []string{`https://alice:REDACTED@h.example/x`, `redis://:REDACTED@cache:6379/0`}},
		{"v14_6_q_formatted_url_escaped_quote_in_password", fmt.Sprintf("dial %q failed", `postgres://user:pa"QuotePwTok@db.internal/app`),
			[]string{"QuotePwTok"}, []string{`dial "postgres://user:REDACTED@db.internal/app" failed`}},
		{"v14_6_single_quoted_url_escaped_quote_in_password", `'postgres://u:pa\'SqPwTok@db.internal/app'`,
			[]string{"SqPwTok"}, []string{`'postgres://u:REDACTED@db.internal/app'`}},
		{"v14_6_escaped_opener_still_closes_at_its_depth", `{"msg":"dial \"postgres://u:pw@db.internal/app\" failed"}`,
			[]string{":pw@"}, []string{`\"postgres://u:REDACTED@db.internal/app\" failed"}`}},
		{"v14_6_closing_quote_stops_before_later_at", `'https://h.example/x'@other`,
			nil, []string{`'https://h.example/x'@other`}},
		{"v14_7_multi_at_userinfo_with_stop", `postgres://u@org:pa"MultiAtTok@db.internal/app`,
			[]string{"MultiAtTok"}, []string{`postgres://REDACTED@db.internal/app`}},
		{"v14_7_multi_at_userinfo_in_q_string", fmt.Sprintf("%q", `postgres://u@org:pa"QMultiAtTok@db.internal/app`),
			[]string{"QMultiAtTok"}, []string{`"postgres://REDACTED@db.internal/app"`}},
		{"v14_7_slash_in_password_before_stop", `postgres://u:a/b"SlashPwTok@db/app`,
			[]string{"SlashPwTok"}, []string{`postgres://[REDACTED]`}},
		{"v14_8_quoted_url_never_crosses_its_closer_to_at", `"postgres://u:pa\"C1Tok@host",password=sec@safe.internal`,
			[]string{"C1Tok", "safe.internal"}, []string{`"postgres://u:REDACTED@host",password=REDACTED`}},
		{"v14_8_single_quoted_url_never_crosses_its_closer", `'postgres://u:pa\'C2Tok@host',password=sec@safe.internal`,
			[]string{"C2Tok", "safe.internal"}, []string{`'postgres://u:REDACTED@host',password=REDACTED`}},
		{"v14_8_unmatched_earlier_quote_keeps_url_container", `err: "x url="postgres://u:pa\"C3Tok@host",password=sec@safe.internal`,
			[]string{"C3Tok", "safe.internal"}, []string{`url="postgres://u:REDACTED@host",password=REDACTED`}},
		{"v14_8_shallower_quote_closes_escaped_opener", `x=\\\'https://u:p@h.example/x\'@safe.internal`,
			[]string{":p@"}, []string{`\\\'https://u:REDACTED@h.example/x\'@safe.internal`}},
		{"v14_9_angle_closer_after_host_ends_url", `<https://example.com>;password=sec@safe.internal`,
			[]string{"safe.internal"}, []string{`<https://example.com>;password=REDACTED`}},
		{"v14_9_angle_closer_after_host_port_ends_url", `<https://example.com:8443>;password=sec@safe.internal`,
			[]string{"safe.internal"}, []string{`<https://example.com:8443>;password=REDACTED`}},
		{"v14_9_angle_closer_after_bad_host_ends_url", `<https://bad!host>;password=sec@safe.internal`,
			[]string{"safe.internal", "bad!host"}, []string{`<https://[REDACTED]>;password=REDACTED`}},
		{"v14_9_escaped_newline_after_path_ends_url", `https://ops:p@example.com/path\npassword=sec@safe.internal`,
			[]string{"safe.internal", ":p@"}, []string{`https://ops:REDACTED@example.com/path\npassword=REDACTED`}},
		{"v14_9_backtick_closer_after_host_ends_url", "`https://example.com:8443`,password=sec@safe.internal",
			[]string{"safe.internal"}, []string{"`,password=REDACTED"}},
		{"v14_9_host_then_comma_field_is_not_userinfo", `https://example.com,password=sec@safe.internal`,
			[]string{"safe.internal"}, []string{`https://[REDACTED]`}},
		{"v14_9_host_then_paren_field_is_not_userinfo", `https://example.com)token=sec@safe.internal`,
			[]string{"safe.internal"}, []string{`https://[REDACTED]`}},
		{"v14_9_semicolon_inside_password_kept_in_userinfo", `postgres://u:pa;SemiPwTok@h/db`,
			[]string{"SemiPwTok"}, []string{`postgres://u:REDACTED@h/db`}},
		{"v14_10_deeper_quote_in_query_stays_in_url", `"https://host/cb?token=a\"QTailTok"`,
			[]string{"QTailTok"}, []string{`"https://host/cb?REDACTED"`}},
		{"v14_10_deeper_quote_in_fragment_stays_in_url", `"https://host/cb#frag=a\"FTailTok"`,
			[]string{"FTailTok"}, []string{`"https://host/cb#REDACTED"`}},
		{"v14_10_escaped_closer_keeps_its_backslash", `\'https://u:p@h.example/x\' next`,
			[]string{":p@"}, []string{`\'https://u:REDACTED@h.example/x\' next`}},
		{"v14_10_trailing_deeper_quote_not_peeled", `u="postgres://h/x\"" n=1`,
			nil, []string{`u="postgres://h/REDACTED" n=1`}},
		{"v14_10_escaped_newline_ends_quoted_url", `msg="https://h.example/x\npassword=sec@safe.internal"`,
			[]string{"safe.internal"}, []string{`"https://h.example/x\npassword=REDACTED"`}},
	} {
		t.Run(tc.name, func(t *testing.T) { check(t, ScrubText(tc.in), tc.leaks, tc.keeps) })
	}

	t.Run("v14_3_repeated_host_never_splits_a_credentialed_url", func(t *testing.T) {
		inner := &net.DNSError{Err: "no such host", Name: "api.example.com", IsNotFound: true}
		err := fmt.Errorf("GET https://user:UrlPwTok@api.example.com/v1?sig=QuerySigTok#frag=FragTok: %w", inner)
		check(t, ScrubError(err), []string{"UrlPwTok", "QuerySigTok", "FragTok"},
			[]string{"https://user:REDACTED@api.example.com/v1?REDACTED", "lookup [REDACTED]: no such host"})
	})

	t.Run("v14_4_net_error_messages_are_scrubbed", func(t *testing.T) {
		inner := &url.Error{Op: "Get", URL: "https://u:UnwrapTok@h.example/x", Err: errors.New("boom")}
		innerDNS := &net.DNSError{Err: "server misbehaving", Name: "InnerHostTok.example"}
		for name, err := range map[string]error{
			"dns_err":         &net.DNSError{Err: "bad reply from https://u:DnsErrTok@resolver.example/x", Name: "db.example"},
			"dns_unwrap_err":  &net.DNSError{Err: inner.Error(), UnwrapErr: inner, Name: "db.example"},
			"dns_unwrap_host": &net.DNSError{Err: "via " + innerDNS.Error(), UnwrapErr: innerDNS, Name: "db.example"},
			"addr_err":        &net.AddrError{Err: "invalid token=AddrErrTok", Addr: "127.0.0.1:1"},
		} {
			got := ScrubError(fmt.Errorf("dial: %w", err))
			if strings.Contains(got, "ErrTok") || strings.Contains(got, "UnwrapTok") || strings.Contains(got, "InnerHostTok") || !strings.Contains(got, "REDACTED") {
				t.Errorf("%s: ScrubError = %q", name, got)
			}
		}
	})
}
