package app

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
			[]string{"MultiAtTok", "db.internal"}, []string{`postgres://[REDACTED]`}},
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
			[]string{"safe.internal", "sec@"}, []string{`<https://example.com:8443>;password=REDACTED`}},
		{"v14_9_angle_closer_after_bad_port_is_ambiguous", `<https://example.com:99999>;password=sec@safe.internal`,
			[]string{"safe.internal", "sec@", "99999"}, []string{`<https://[REDACTED]>;password=REDACTED`}},
		{"v14_9_angle_closer_after_bad_host_is_ambiguous", `<https://bad!host>;password=sec@safe.internal`,
			[]string{"safe.internal", "bad!host"}, []string{`<https://[REDACTED]`}},
		{"v14_9_escaped_newline_after_path_ends_url", `https://ops:p@example.com/path\npassword=sec@safe.internal`,
			[]string{"safe.internal", ":p@"}, []string{`https://ops:REDACTED@example.com/path\npassword=REDACTED`}},
		{"v14_9_backtick_closer_after_host_ends_url", "`https://example.com`,password=sec@safe.internal",
			[]string{"safe.internal"}, []string{"`https://example.com`,password=REDACTED"}},
		{"v14_9_host_then_comma_field_ends_url", `https://example.com,password=sec@safe.internal`,
			[]string{"safe.internal"}, []string{`https://example.com,password=REDACTED`}},
		{"v14_9_host_then_paren_field_ends_url", `https://example.com)token=sec@safe.internal`,
			[]string{"safe.internal"}, []string{`https://example.com)token=REDACTED`}},
		{"v14_11_colonless_user_before_stop_is_ambiguous", `postgres://tok"RestTok@host.example/db`,
			[]string{"RestTok", "host.example"}, []string{`postgres://[REDACTED]`}},
		{"v14_11_colonless_user_before_comma", `postgres://tok,RestTok@host.example/db`,
			[]string{"RestTok", "host.example"}, []string{`postgres://[REDACTED]`}},
		{"v14_11_port_shaped_password_before_stop_is_ambiguous", `postgres://user:5432"PortPwTok@host.example/db`,
			[]string{"PortPwTok", "5432", "host.example"}, []string{`postgres://[REDACTED]`}},
		{"v14_11_port_shaped_password_with_comma", `postgres://user:5432secret,MoreTok@host.example/db`,
			[]string{"MoreTok", "5432secret"}, []string{`postgres://user:REDACTED@host.example/db`}},
		{"v14_11_embedded_at_before_stop_is_ambiguous", `postgres://u@p"MoreTok@host.example/db`,
			[]string{"MoreTok", "host.example"}, []string{`postgres://[REDACTED]`}},
		{"v14_11_multiple_stops_run_to_final_at", `postgres://u:a"b"MultiStopTok@h1@host.example/db`,
			[]string{"MultiStopTok", "h1@"}, []string{`postgres://u:REDACTED@host.example/db`}},
		{"v14_11_spaced_field_after_host_keeps_key", `postgres://db.test, token="sec@ret.io"`,
			[]string{"sec@", "ret.io"}, []string{`postgres://db.test, token="REDACTED"`}},
		{"v14_11_glued_field_after_host_keeps_key", `postgres://db.test,token="sec@ret.io"`,
			[]string{"sec@", "ret.io"}, []string{`postgres://db.test,token="REDACTED"`}},
		{"v14_12_escaped_tab_inside_quoted_password", `"postgres://user:pa\tTabPwTok@host.example"`,
			[]string{"TabPwTok"}, []string{`"postgres://user:REDACTED@host.example"`}},
		{"v14_12_even_backslashes_are_literal_in_password", `"postgres://user:pa\\nLitPwTok@host.example"`,
			[]string{"LitPwTok"}, []string{`"postgres://user:REDACTED@host.example"`}},
		{"v14_12_even_backslashes_never_end_quoted_url", `"postgres://db.internal\\napi_key=EvenTok@corp.io"`,
			[]string{"EvenTok", "corp.io"}, []string{`"postgres://[REDACTED]"`}},
		{"v14_12_odd_escape_ends_quoted_url_before_field", `"postgres://db.internal\napi_key=OddTok@corp.io"`,
			[]string{"OddTok", "corp.io"}, []string{`"postgres://db.internal\napi_key=REDACTED"`}},
		{"v14_12_field_value_past_quoted_container", `x "postgres://bad!host,api_key="FieldTok@corp.io"" end`,
			[]string{"FieldTok", "corp.io"}, []string{`"postgres://[REDACTED],api_key="REDACTED""`}},
		{"v14_12_neighbour_colon_field_after_stop_is_ambiguous", `<postgres://u:pa>note:NoteTok@bar.io`,
			[]string{"NoteTok", "bar.io"}, []string{`<postgres://[REDACTED]`}},
		{"v14_13_ipv6_host_then_field_ends_url", `postgres://[::1]:5432;password=foo@bar.io`,
			[]string{"foo@", "bar.io"}, []string{`postgres://[::1]:5432;password=REDACTED`}},
		{"v14_13_ipv6_host_then_field_in_userinfo", `"postgres://[::1]:5432>password=foo@bar.io"`,
			[]string{"foo@", "bar.io"}, []string{`"postgres://[REDACTED]"`}},
		{"v14_13_ipv6_literal_never_userinfo", `"postgres://[::1]HostTok@bar.io"`,
			[]string{"HostTok", "bar.io"}, []string{`"postgres://[REDACTED]"`}},
		{"v14_13_ipv6_host_with_userinfo_in_brackets", `[postgres://u:p@[2001:db8::1]:5432]`,
			[]string{":p@"}, []string{`[postgres://u:REDACTED@[2001:db8::1]:5432]`}},
		{"v14_14_bad_host_never_crosses_angle_closer", `<postgres://u:p@bad!host>;password=foo@bar.io`,
			[]string{"foo@", "bar.io"}, []string{`<postgres://[REDACTED]`}},
		{"v14_14_bad_host_never_crosses_paren_closer", `(postgres://bad!host:5432)token=foo@bar.io`,
			[]string{"foo@", "bar.io"}, []string{`(postgres://[REDACTED]`}},
		{"v14_14_bad_host_never_crosses_escaped_newline", `postgres://u:p@bad!host\npassword=foo@bar.io`,
			[]string{"foo@", "bar.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_glued_unspaced_colon_field_is_redacted", `postgres://db.internal,password:ColonTok@corp.io`,
			[]string{"ColonTok", "corp.io"}, []string{`postgres://db.internal,password:REDACTED`}},
		{"v14_15_spaced_unspaced_colon_field_is_redacted", `postgres://db.internal; token:ColonTok@corp.io`,
			[]string{"ColonTok", "corp.io"}, []string{`postgres://db.internal; token:REDACTED`}},
		{"v14_15_spaced_colon_is_still_an_error_label", `dial postgres://db.internal: invalid token: expired`,
			nil, []string{`dial postgres://db.internal: invalid token: expired`}},
		{"v14_15_host_port_then_multiword_field", `postgres://db.internal:5432,api_key="Sec1Tok@corp.io Sec2Tok"`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io"}, []string{`postgres://db.internal:5432,api_key="REDACTED"`}},
		{"v14_15_bad_host_port_then_multiword_field", `postgres://bad_host!:5432,api_key="Sec1Tok@corp.io Sec2Tok"`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io", "bad_host"}, []string{`postgres://[REDACTED],api_key="REDACTED"`}},
		{"v14_15_out_of_range_port_then_field_is_ambiguous", `postgres://db.internal:65536,api_key="Sec1Tok@corp.io Sec2Tok"`,
			[]string{"Sec1Tok", "Sec2Tok", "65536"}, []string{`postgres://[REDACTED],api_key="REDACTED"`}},
		{"v14_15_zero_port_then_field_is_ambiguous", `postgres://db.internal:0;password=Sec1Tok@corp.io`,
			[]string{"Sec1Tok", "corp.io"}, []string{`postgres://[REDACTED];password=REDACTED`}},
		{"v14_15_unfinished_userinfo_then_field_is_ambiguous", `postgres://user:pa,api_key="Sec1Tok@corp.io Sec2Tok"`,
			[]string{"Sec1Tok", "Sec2Tok", ":pa"}, []string{`postgres://[REDACTED],api_key="REDACTED"`}},
		{"v14_15_depth1_escaped_newline_ends_nested_url", `"\"postgres://user:pass@host\\napi_key=\\\"Sec1Tok@corp.io Sec2Tok\\\"\""`,
			[]string{"Sec1Tok", "Sec2Tok", ":pass@"}, []string{`"\"postgres://user:REDACTED@host\\napi_key=\\\"REDACTED\\\"\""`}},
		{"v14_15_depth2_escaped_newline_ends_nested_url", `\\\"postgres://user:pass@host\\\\napi_key=\\\\\\\"Sec1Tok@corp.io Sec2Tok\\\\\\\"\\\"`,
			[]string{"Sec1Tok", "Sec2Tok", ":pass@"}, []string{`\\\"postgres://user:REDACTED@host\\\\napi_key=\\\\\\\"REDACTED\\\\\\\"\\\"`}},
		{"v14_15_shallower_escaped_newline_ends_nested_url", `"\"postgres://user:pass@host\napi_key=Sec1Tok@corp.io\""`,
			[]string{"Sec1Tok", ":pass@"}, []string{`\"postgres://user:REDACTED@host\napi_key=REDACTED`}},
		{"v14_15_deeper_backslashes_literal_in_nested_password", `"\"postgres://user:pa\\\\nSec1Tok@host.example\""`,
			[]string{"Sec1Tok"}, []string{`"\"postgres://user:REDACTED@host.example\""`}},
		{"v14_15_bare_url_in_nested_string_uses_its_depth", `"msg=\"dial postgres://user:pass@host\\napi_key=\\\"Sec1Tok@corp.io Sec2Tok\\\"\""`,
			[]string{"Sec1Tok", "Sec2Tok", ":pass@"}, []string{`postgres://user:REDACTED@host\\napi_key=\\\"REDACTED\\\"`}},
		{"v14_15_swallowed_quoted_field_is_left_whole", `postgres://db.internal\\napi_key=\\\"Sec1Tok@corp.io Sec2Tok\\\"`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io"}, []string{`postgres://db.internal\\napi_key=\\\"REDACTED\\\"`}},
		{"v14_15_swallowed_field_after_unfinished_userinfo", `postgres://user:pa\\napi_key=\\\"Sec1Tok@corp.io Sec2Tok\\\"`,
			[]string{"Sec1Tok", "Sec2Tok", ":pa"}, []string{`postgres://[REDACTED]\\napi_key=\\\"REDACTED\\\"`}},
		{"v14_15_quoted_query_value_never_cut_short", `"https://h.example/cb?token=\"Sec1Tok Sec2Tok\"" end`,
			[]string{"Sec1Tok", "Sec2Tok"}, []string{`token=\"REDACTED\""`}},
		{"v14_15_ipv6_closer_is_not_a_separator", `postgres://[::1],api_key="Sec1Tok@corp.io Sec2Tok"`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io"}, []string{`postgres://[::1],api_key="REDACTED"`}},
		{"v14_15_bracket_wrapped_ipv6_then_field", `[postgres://[::1]],api_key="Sec1Tok@corp.io"`,
			[]string{"Sec1Tok", "corp.io"}, []string{`[postgres://[::1]],api_key="REDACTED"`}},
		{"v14_15_query_field_without_at_stays_in_url", `https://h.example/cb?a=1&token=QueryTok next`,
			[]string{"QueryTok"}, []string{`https://h.example/cb?REDACTED next`}},
		{"v14_15_single_quote_opener_depth_bounds_escapes", `\'postgres://user:pass@host\\napi_key=Sec1Tok@corp.io\'`,
			[]string{"Sec1Tok", "corp.io", ":pass@"}, []string{`\'postgres://user:REDACTED@host\\napi_key=REDACTED`}},
		{"v14_15_bare_url_in_nested_string_unquoted_field", `"msg=\"dial postgres://user:pass@host\\napi_key=Sec1Tok@corp.io\""`,
			[]string{"Sec1Tok", "corp.io", ":pass@"}, []string{`postgres://user:REDACTED@host\\napi_key=REDACTED\""`}},
		{"v14_15_swallowed_field_after_bad_port_is_ambiguous", `postgres://user:99999\\napi_key=\\\"Sec1Tok@corp.io Sec2Tok\\\"`,
			[]string{"Sec1Tok", "Sec2Tok", "99999"}, []string{`postgres://[REDACTED]\\napi_key=\\\"REDACTED\\\"`}},
		{"v14_15_swallowed_field_value_opens_at_container_end", `"postgres://db.internal\\napi_key="Sec1Tok@corp.io Sec2Tok""`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io"}, []string{`"postgres://db.internal\\napi_key="REDACTED""`}},
		{"v14_15_unpeeled_separator_before_value_past_container", `x "postgres://db.internal&api_key="Sec1Tok@corp.io Sec2Tok"" end`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io"}, []string{`"postgres://db.internal&api_key="REDACTED"" end`}},
		{"v14_15_quoted_query_value_closed_inside_url", `"https://h.example/cb?token=\"QueryTok\"&x=1" end`,
			[]string{"QueryTok"}, []string{`"https://h.example/cb?REDACTED" end`}},
		{"v14_15_secret_flag_after_host_is_a_field", `postgres://db.internal,--api-key=Sec1Tok@corp.io`,
			[]string{"Sec1Tok", "corp.io"}, []string{`postgres://db.internal,--api-key=REDACTED`}},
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

// TestURLBoundaryCartesianProduct crosses every wrapper (including escaped
// quotes at depth 1 and 2), credential shape, host and neighbouring secret
// field (multi-word quoted values, unspaced colon fields and escaped newlines
// at depth 0 to 2), with the neighbour outside and inside the wrapper. No
// combination may show a credential or any part of a neighbour's secret, and
// a clean URL with the neighbour outside its wrapper keeps its host.
func TestURLBoundaryCartesianProduct(t *testing.T) {
	wrappers := [][2]string{{"", ""}, {`"`, `"`}, {`'`, `'`}, {"<", ">"}, {"`", "`"}, {"(", ")"}, {"[", "]"},
		{`\"`, `\"`}, {`\\\"`, `\\\"`}}
	creds := []string{"", "CRED_SECRET@", "user:CRED_SECRET@", "user:5432CRED_SECRET@", "u@CRED_SECRET:p@CRED_SECRET2@",
		"u,1:CRED_SECRET;2@", `user:pa\tCRED_SECRET@`, `user:pa\\nCRED_SECRET@`, `user:pa\\rCRED_SECRET@`, `user:pa\\tCRED_SECRET@`}
	hosts := []string{"db.internal", "db.internal:5432", "[::1]", "[2001:db8::1]:5432", "bad_host!", "bad_host!:5432"}
	spaced := []string{"", `, api_key="NEIGHBOR_SEC@corp.io"`, "; password=NEIGHBOR_SEC@corp.io", "> token=NEIGHBOR_SEC@corp.io",
		"` secret=NEIGHBOR_SEC@corp.io", "\napi_key=NEIGHBOR_SEC@corp.io",
		`, api_key="NEIGHBOR_SEC@corp.io NEIGHBOR_TAIL"`, "\napi_key=\"NEIGHBOR_SEC@corp.io NEIGHBOR_TAIL\"",
		", password:NEIGHBOR_SEC@corp.io", "; token:NEIGHBOR_SEC@corp.io"}
	glued := []string{`,api_key="NEIGHBOR_SEC@corp.io"`, ";password=NEIGHBOR_SEC@corp.io", ">token=NEIGHBOR_SEC@corp.io",
		"`secret=NEIGHBOR_SEC@corp.io", `\napi_key=NEIGHBOR_SEC@corp.io`,
		`,api_key="NEIGHBOR_SEC@corp.io NEIGHBOR_TAIL"`, `\napi_key="NEIGHBOR_SEC@corp.io NEIGHBOR_TAIL"`,
		",password:NEIGHBOR_SEC@corp.io", ";token:NEIGHBOR_SEC@corp.io",
		`\napi_key=\"NEIGHBOR_SEC@corp.io NEIGHBOR_TAIL\"`,
		`\\napi_key=\\\"NEIGHBOR_SEC@corp.io NEIGHBOR_TAIL\\\"`,
		`\\\\napi_key=\\\\\\\"NEIGHBOR_SEC@corp.io NEIGHBOR_TAIL\\\\\\\"`,
		`\\napi_key="NEIGHBOR_SEC@corp.io NEIGHBOR_TAIL"`}
	neighbors := append(append([]string{}, spaced...), glued...)

	type combo struct{ in, keep string }
	var combos []combo
	for _, w := range wrappers {
		for ci, cred := range creds {
			for hi, host := range hosts {
				for _, nb := range neighbors {
					url := "postgres://" + cred + host
					keep := ""
					if ci <= 2 && hi <= 3 {
						keep = "postgres://" + strings.Replace(cred, "CRED_SECRET", "REDACTED", 1) + host
					}
					combos = append(combos, combo{"dial " + w[0] + url + w[1] + nb + " end", keep})
					if w[1] != "" {
						combos = append(combos, combo{"dial " + w[0] + url + nb + w[1] + " end", ""})
					}
				}
			}
		}
	}
	if len(combos) < 5000 {
		t.Fatalf("only %d combinations", len(combos))
	}

	var fails atomic.Int32
	fail := func(format string, args ...any) {
		if fails.Add(1) <= 100000 {
			t.Errorf(format, args...)
		}
	}
	started := time.Now()
	var wg sync.WaitGroup
	const workers = 8
	for k := 0; k < workers; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := k; i < len(combos); i += workers {
				c := combos[i]
				got := ScrubText(c.in)
				for _, leak := range []string{"CRED_SECRET", "NEIGHBOR_SEC", "NEIGHBOR_TAIL", "corp.io"} {
					if strings.Contains(got, leak) {
						fail("leaked %q\n in: %q\nout: %q", leak, c.in, got)
					}
				}
				if c.keep != "" && !strings.Contains(got, c.keep) {
					fail("lost host: want %q\n in: %q\nout: %q", c.keep, c.in, got)
				}
			}
		}()
	}
	wg.Wait()
	t.Logf("%d combinations in %v", len(combos), time.Since(started))
	if n := fails.Load(); n > 40 {
		t.Errorf("%d failures in total", n)
	}
}
