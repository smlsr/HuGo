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
	"unicode/utf8"
)

func TestBugbotV14ScannerAndErrorScrub(t *testing.T) {
	check := func(t *testing.T, got string, leaks, keeps []string) {
		t.Helper()
		if !utf8.ValidString(got) {
			t.Errorf("invalid UTF-8 in output: %q", got)
		}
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
		// Baseline origin/main v14_1..v14_5 cases (unchanged).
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

		// Clean quoted URLs and quote-depth boundaries.
		{"v14_6_q_formatted_url_escaped_quote_in_password", fmt.Sprintf("dial %q failed", `postgres://user:pa"QuotePwTok@db.internal/app`),
			[]string{"QuotePwTok"}, []string{`dial "postgres://user:REDACTED@db.internal/app" failed`}},
		{"v14_6_single_quoted_url_escaped_quote_in_password", `'postgres://u:pa\'SqPwTok@db.internal/app'`,
			[]string{"SqPwTok"}, []string{`'postgres://u:REDACTED@db.internal/app'`}},
		{"v14_6_escaped_opener_still_closes_at_its_depth", `ts=1 msg="dial \"postgres://u:pw@db.internal/app\"@bar.io failed"`,
			[]string{":pw@"}, []string{`msg="dial \"postgres://u:REDACTED@db.internal/app\"@bar.io failed"`}},
		{"v14_6_depth2_opener_closes_before_later_at", `ts=1 payload="{\"msg\":\"see \\\"https://foo.io\\\" next @bar.io\"}"`,
			nil, []string{`ts=1 payload="{\"msg\":\"see \\\"https://foo.io\\\" next @bar.io\"}"`}},
		{"v14_6_spaced_later_at_after_escaped_closer", `ts=1 msg="dial \"postgres://u:pw@db.internal/app\" @bar.io failed"`,
			[]string{":pw@"}, []string{`msg="dial \"postgres://u:REDACTED@db.internal/app\" @bar.io failed"`}},
		{"v14_6_depth2_glued_later_at_after_escaped_closer", `ts=1 payload="{\"msg\":\"see \\\"https://u:pw@foo.io\\\"@bar.io\"}"`,
			[]string{":pw@"}, []string{`\\\"https://u:REDACTED@foo.io\\\"@bar.io\"}"`}},
		{"v14_6_depth2_opener_with_userinfo_closes_before_later_at", `ts=1 payload="{\"msg\":\"see \\\"https://u:pw@foo.io\\\" next @bar.io\"}"`,
			[]string{":pw@"}, []string{`\\\"https://u:REDACTED@foo.io\\\" next @bar.io\"}"`}},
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

		// Fail-closed URL stop / port / glued-field redaction (CR-002).
		{"v14_9_angle_closer_before_field_fails_closed", `<https://example.com>;password=sec@safe.internal`,
			[]string{"sec@", "safe.internal"}, []string{`<https://[REDACTED]`}},
		{"v14_9_angle_closer_after_host_port_fails_closed", `<https://example.com:8443>;password=sec@safe.internal`,
			[]string{"safe.internal", "sec@"}, []string{`<https://[REDACTED]`}},
		{"v14_9_angle_closer_after_bad_port_fails_closed", `<https://example.com:99999>;password=sec@safe.internal`,
			[]string{"safe.internal", "sec@", "99999"}, []string{`<https://[REDACTED]`}},
		{"v14_9_angle_closer_after_bad_host_fails_closed", `<https://bad!host>;password=sec@safe.internal`,
			[]string{"safe.internal", "bad!host"}, []string{`<https://[REDACTED]`}},
		{"v14_9_escaped_newline_before_field_fails_closed", `https://ops:p@example.com/path\npassword=sec@safe.internal`,
			[]string{"safe.internal", ":p@", "sec@"}, []string{`https://[REDACTED]`}},
		{"v14_9_backtick_closer_before_field_fails_closed", "`https://example.com`,password=sec@safe.internal",
			[]string{"safe.internal", "sec@"}, []string{"`https://[REDACTED]"}},
		{"v14_9_host_then_comma_field_fails_closed", `https://example.com,password=sec@safe.internal`,
			[]string{"safe.internal", "sec@"}, []string{`https://[REDACTED]`}},
		{"v14_9_host_then_paren_field_fails_closed", `https://example.com)token=sec@safe.internal`,
			[]string{"safe.internal", "sec@"}, []string{`https://[REDACTED]`}},
		{"v14_10_escaped_newline_in_quoted_url_fails_closed", `msg="https://h.example/x\npassword=sec@safe.internal"`,
			[]string{"safe.internal", "sec@"}, []string{`msg="https://[REDACTED]"`}},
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
		{"v14_11_glued_field_after_host_fails_closed", `postgres://db.test,token="sec@ret.io"`,
			[]string{"sec@", "ret.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_12_escaped_tab_inside_quoted_password", `"postgres://user:pa\tTabPwTok@host.example"`,
			[]string{"TabPwTok"}, []string{`"postgres://user:REDACTED@host.example"`}},
		{"v14_12_even_backslashes_are_literal_in_password", `"postgres://user:pa\\nLitPwTok@host.example"`,
			[]string{"LitPwTok"}, []string{`"postgres://user:REDACTED@host.example"`}},
		{"v14_12_even_backslashes_never_end_quoted_url", `"postgres://db.internal\\napi_key=EvenTok@corp.io"`,
			[]string{"EvenTok", "corp.io"}, []string{`"postgres://[REDACTED]"`}},
		{"v14_12_odd_escape_in_quoted_url_fails_closed", `"postgres://db.internal\napi_key=OddTok@corp.io"`,
			[]string{"OddTok", "corp.io"}, []string{`"postgres://[REDACTED]"`}},
		{"v14_12_field_value_past_quoted_container_fails_closed", `x "postgres://bad!host,api_key="FieldTok@corp.io"" end`,
			[]string{"FieldTok", "corp.io"}, []string{`x "postgres://[REDACTED]`}},
		{"v14_12_neighbour_colon_field_after_stop_is_ambiguous", `<postgres://u:pa>note:NoteTok@bar.io`,
			[]string{"NoteTok", "bar.io"}, []string{`<postgres://[REDACTED]`}},
		{"v14_13_ipv6_host_then_field_fails_closed", `postgres://[::1]:5432;password=foo@bar.io`,
			[]string{"foo@", "bar.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_13_ipv6_host_then_field_in_userinfo", `"postgres://[::1]:5432>password=foo@bar.io"`,
			[]string{"foo@", "bar.io"}, []string{`"postgres://[REDACTED]"`}},
		{"v14_13_ipv6_literal_never_userinfo", `"postgres://[::1]HostTok@bar.io"`,
			[]string{"HostTok", "bar.io"}, []string{`"postgres://[REDACTED]"`}},
		{"v14_13_ipv6_host_with_userinfo_in_brackets", `[postgres://u:p@[2001:db8::1]:5432]`,
			[]string{":p@"}, []string{`[postgres://u:REDACTED@[2001:db8::1]:5432]`}},
		{"v14_14_bad_host_before_field_fails_closed", `<postgres://u:p@bad!host>;password=foo@bar.io next_ok`,
			[]string{"foo@", "bar.io", "bad!host"}, []string{`<postgres://[REDACTED]`}},
		{"v14_14_bad_host_paren_before_field_fails_closed", `(postgres://bad!host:5432)token=foo@bar.io next_ok`,
			[]string{"foo@", "bar.io", "bad!host"}, []string{`(postgres://[REDACTED]`}},
		{"v14_14_bad_host_escaped_nl_before_field_fails_closed", `postgres://u:p@bad!host\npassword=foo@bar.io next_ok`,
			[]string{"foo@", "bar.io", "bad!host"}, []string{`postgres://[REDACTED]`}},
		{"v14_14_bracket_closer_glued_to_field_fails_closed", `[postgres://db.internal]token=foo@bar.io next_ok`,
			[]string{"foo@", "bar.io"}, []string{`[postgres://[REDACTED]`}},
		{"v14_14_bad_host_bracket_before_field_fails_closed", `[postgres://u:p@bad!host]token=foo@bar.io next_ok`,
			[]string{"foo@", "bar.io", "bad!host"}, []string{`[postgres://[REDACTED]`}},
		{"v14_14_field_glued_to_angle_stop_fails_closed", `postgres://u:p@db.internal<token=AngleTok@corp.io next_ok`,
			[]string{"AngleTok", "corp.io", ":p@"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_glued_unspaced_colon_field_fails_closed", `postgres://db.internal,password:ColonTok@corp.io`,
			[]string{"ColonTok", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_spaced_unspaced_colon_field_is_redacted", `postgres://db.internal; token:ColonTok@corp.io`,
			[]string{"ColonTok", "corp.io"}, []string{`postgres://db.internal; token:REDACTED`}},
		{"v14_15_spaced_colon_is_still_an_error_label", `dial postgres://db.internal: invalid token: expired`,
			nil, []string{`dial postgres://db.internal: invalid token: expired`}},
		{"v14_15_host_port_then_multiword_field_fails_closed", `postgres://db.internal:5432,api_key="Sec1Tok@corp.io Sec2Tok"`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_bad_host_port_then_multiword_field_fails_closed", `postgres://bad_host!:5432,api_key="Sec1Tok@corp.io Sec2Tok"`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io", "bad_host"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_out_of_range_port_then_field_fails_closed", `postgres://db.internal:65536,api_key="Sec1Tok@corp.io Sec2Tok"`,
			[]string{"Sec1Tok", "Sec2Tok", "65536"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_zero_port_then_field_fails_closed", `postgres://db.internal:0;password=Sec1Tok@corp.io`,
			[]string{"Sec1Tok", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_unfinished_userinfo_then_field_fails_closed", `postgres://user:pa,api_key="Sec1Tok@corp.io Sec2Tok"`,
			[]string{"Sec1Tok", "Sec2Tok", ":pa"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_depth1_escaped_newline_nested_url_fails_closed", `"\"postgres://user:pass@host\\napi_key=\\\"Sec1Tok@corp.io Sec2Tok\\\"\""`,
			[]string{"Sec1Tok", "Sec2Tok", ":pass@"}, []string{`"\"postgres://[REDACTED]`}},
		{"v14_15_depth2_escaped_newline_nested_url_fails_closed", `\\\"postgres://user:pass@host\\\\napi_key=\\\\\\\"Sec1Tok@corp.io Sec2Tok\\\\\\\"\\\"`,
			[]string{"Sec1Tok", "Sec2Tok", ":pass@"}, []string{`\\\"postgres://[REDACTED]`}},
		{"v14_15_shallower_escaped_newline_nested_url_fails_closed", `"\"postgres://user:pass@host\napi_key=Sec1Tok@corp.io\""`,
			[]string{"Sec1Tok", ":pass@"}, []string{`"\"postgres://[REDACTED]\""`}},
		{"v14_15_deeper_backslashes_literal_in_nested_password", `"\"postgres://user:pa\\\\nSec1Tok@host.example\""`,
			[]string{"Sec1Tok"}, []string{`"\"postgres://user:REDACTED@host.example\""`}},
		{"v14_15_bare_url_in_nested_string_fails_closed", `"msg=\"dial postgres://user:pass@host\\napi_key=\\\"Sec1Tok@corp.io Sec2Tok\\\"\""`,
			[]string{"Sec1Tok", "Sec2Tok", ":pass@"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_swallowed_quoted_field_fails_closed", `postgres://db.internal\\napi_key=\\\"Sec1Tok@corp.io Sec2Tok\\\"`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_swallowed_field_after_unfinished_userinfo_fails_closed", `postgres://user:pa\\napi_key=\\\"Sec1Tok@corp.io Sec2Tok\\\"`,
			[]string{"Sec1Tok", "Sec2Tok", ":pa"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_quoted_query_value_fails_closed_at_container", `"https://h.example/cb?token=\"Sec1Tok Sec2Tok\"" end`,
			[]string{"Sec1Tok", "Sec2Tok"}, []string{`"https://[REDACTED]`}},
		{"v14_15_ipv6_closer_then_field_fails_closed", `postgres://[::1],api_key="Sec1Tok@corp.io Sec2Tok"`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_bracket_wrapped_ipv6_then_field_fails_closed", `[postgres://[::1]],api_key="Sec1Tok@corp.io"`,
			[]string{"Sec1Tok", "corp.io"}, []string{`[postgres://[REDACTED]`}},
		{"v14_15_query_field_without_at_stays_in_url", `https://h.example/cb?a=1&token=QueryTok next`,
			[]string{"QueryTok"}, []string{`https://h.example/cb?REDACTED next`}},
		{"v14_15_single_quote_opener_depth_fails_closed", `\'postgres://user:pass@host\\napi_key=Sec1Tok@corp.io\'`,
			[]string{"Sec1Tok", "corp.io", ":pass@"}, []string{`\'postgres://[REDACTED]\'`}},
		{"v14_15_bare_url_in_nested_string_unquoted_field_fails_closed", `"msg=\"dial postgres://user:pass@host\\napi_key=Sec1Tok@corp.io\""`,
			[]string{"Sec1Tok", "corp.io", ":pass@"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_swallowed_field_after_bad_port_fails_closed", `postgres://user:99999\\napi_key=\\\"Sec1Tok@corp.io Sec2Tok\\\"`,
			[]string{"Sec1Tok", "Sec2Tok", "99999"}, []string{`postgres://[REDACTED]`}},
		{"v14_15_swallowed_field_value_opens_at_container_end_fails_closed", `"postgres://db.internal\\napi_key="Sec1Tok@corp.io Sec2Tok""`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io"}, []string{`"postgres://[REDACTED]`}},
		{"v14_15_unpeeled_separator_before_value_past_container_fails_closed", `x "postgres://db.internal&api_key="Sec1Tok@corp.io Sec2Tok"" end`,
			[]string{"Sec1Tok", "Sec2Tok", "corp.io"}, []string{`x "postgres://[REDACTED]`}},
		{"v14_15_quoted_query_value_closed_inside_url", `"https://h.example/cb?token=\"QueryTok\"&x=1" end`,
			[]string{"QueryTok"}, []string{`"https://h.example/cb?REDACTED" end`}},
		{"v14_15_secret_flag_after_host_fails_closed", `postgres://db.internal,--api-key=Sec1Tok@corp.io`,
			[]string{"Sec1Tok", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_16_value_at_ambiguous_closer_fails_closed", `url="https://x.io?secret=" token="TokVal" end`,
			[]string{"TokVal"}, []string{`url="https://[REDACTED]`}},
		{"v14_16_valid_json_empty_query_keeps_next_key", `{"url":"https://x.io?secret=","next":"keep_me"}`,
			nil, []string{`"url":"https://x.io?REDACTED"`, `"next":"keep_me"`}},
		{"v14_16_value_at_ambiguous_closer_without_url_fails_closed", `q="a?secret=" token="TokVal" end`,
			[]string{"TokVal"}, []string{`q="a?secret="REDACTED`}},
		{"v14_16_escaped_quoted_query_value_fails_closed", `see https://x.io/cb?token=\"EscTok Tail\" end`,
			[]string{"EscTok", "Tail"}, []string{`see https://[REDACTED]`}},
		{"v14_16_nested_escaped_quoted_query_value_fails_closed", `x=\"https://x.io/cb?token=\"EscTok Tail\"\" end`,
			[]string{"EscTok", "Tail"}, []string{`x=\"https://[REDACTED]`}},
		{"v14_16_json_object_query_value_fails_closed", `see https://x.io/cb?token={ "k": "JsonTok Tail" } end`,
			[]string{"JsonTok", "Tail"}, []string{`see https://[REDACTED]`}},
		{"v14_16_json_array_query_value_fails_closed", `see https://x.io/cb?token=["ArrTok"] end`,
			[]string{"ArrTok"}, []string{`see https://[REDACTED]`}},
		{"v14_16_unescaped_json_value_fails_closed", `msg="token={"k":"JsonA JsonB"}" end next="keep_me"`,
			[]string{"JsonA", "JsonB"}, []string{`msg="token=[REDACTED]`}},
		{"v14_16_escaped_json_value_still_ends_at_string_closer", `msg="token={\"k\":\"JsonA JsonB\"} more" next="keep_me"`,
			[]string{"JsonA", "JsonB"}, []string{`msg="token=[REDACTED] more" next="keep_me"`}},
		{"v14_16_unclosed_json_value_fails_closed", `msg="token={unclosed" next="keep_me"`,
			[]string{"unclosed"}, []string{`msg="token=[REDACTED]`}},
		{"v14_16_unescaped_json_query_value_in_quoted_url_fails_closed", `x "postgres://db.internal/cb?token={"k":"JsonA JsonB"}" end next="keep_me"`,
			[]string{"JsonA", "JsonB"}, []string{`x "postgres://[REDACTED]`}},
		{"v14_16_multi_part_password_never_split", `https://user:password=part1;part2@corp.io`,
			[]string{"part1", "part2"}, []string{`https://user:REDACTED@corp.io`}},
		{"v14_16_key_in_password_with_tail_never_split", `https://user:pass;token=;TailTok@corp.io`,
			[]string{"pass", "TailTok", "corp.io"}, []string{`https://[REDACTED]`}},
		{"v14_16_key_in_password_with_parts_never_split", `https://user:pass;token=CredA;CredB@corp.io/x next_ok`,
			[]string{"pass", "CredA", "CredB", "corp.io"}, []string{`https://[REDACTED] next_ok`}},
		{"v14_16_single_quoted_key_after_host_fails_closed", `https://u:p@h.io,'secret': ValTok end`,
			[]string{"ValTok", ":p@"}, []string{`https://[REDACTED]`}},
		{"v14_16_double_quoted_key_after_host_is_a_field", `https://u:p@h.io,"secret": ValTok end`,
			[]string{"ValTok"}, []string{`https://u:REDACTED@h.io,"secret": REDACTED end`}},
		{"v14_16_out_of_range_port_is_never_a_host", `https://user:999999 token=abc`,
			[]string{"999999", "abc"}, []string{`https://[REDACTED] token=REDACTED`}},
		{"v14_16_out_of_range_port_before_quote_is_never_a_host", `https://user:999999"x token=abc`,
			[]string{"999999", "abc"}, []string{`https://[REDACTED]"x`}},
		{"v14_16_zero_port_is_never_a_host", `https://user:0 token=abc`,
			[]string{"user:0", "abc"}, []string{`https://[REDACTED] token=REDACTED`}},
		{"v14_16_highest_port_is_a_host", `https://db.internal:65535 token=abc`,
			[]string{"abc"}, []string{`https://db.internal:65535 token=REDACTED`}},

		// Fail-closed malformed/nested quote, bracket, gsm, flag, Bearer, and fsOp cases (CR-002).
		{"v14_17_bracket_balancing_in_later_string_fails_closed", `msg="token=[unclosed" a="b" password="s]ecretTail" end`,
			[]string{"unclosed", "ecretTail"}, []string{`msg="token=[REDACTED]`}},
		{"v14_17_brace_balancing_in_later_string_fails_closed", `msg="token={unclosed" a="b" password="s}ecretTail" end`,
			[]string{"unclosed", "ecretTail"}, []string{`msg="token=[REDACTED]`}},
		{"v14_17_bracket_balancing_past_escaped_closer_fails_closed", `msg=\"token=[unclosed\" a=\"b\" password=\"s]ecretTail\" end`,
			[]string{"unclosed", "ecretTail"}, []string{`msg=\"token=[REDACTED]`}},
		{"v14_17_value_after_unmatched_quote_starting_with_space", `err: "detail api_key=" Sec Tok" end`,
			[]string{"Sec", "Tok"}, []string{`err: "detail api_key="REDACTED`}},
		{"v14_17_value_after_unmatched_quote_starting_with_comma", `err: "detail api_key=",SecTok" end`,
			[]string{"SecTok"}, []string{`err: "detail api_key="REDACTED`}},
		{"v14_17_closer_before_unlisted_delimiter_fails_closed", `x="api_key="|token="TokVal" end`,
			[]string{"TokVal"}, []string{`x="api_key="REDACTED`}},
		{"v14_17_closer_before_backslash_escape_fails_closed", `x="api_key="\ntoken="TokVal" end`,
			[]string{"TokVal"}, []string{`x="api_key="REDACTED`}},
		{"v14_17_escaped_closer_before_delimiter_fails_closed", `x=\"api_key=\"|token=\"TokVal\" end`,
			[]string{"TokVal"}, []string{`x=\"api_key=\"REDACTED`}},
		{"v14_17_cut_authority_bang_fails_closed", `postgres://admin:1234!,api_key="x@corp.io" end`,
			[]string{"1234", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_17_cut_authority_colon_fails_closed", `postgres://admin:1234:,api_key="x@corp.io" end`,
			[]string{"1234", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_17_cut_authority_dot_fails_closed", `postgres://admin:1234.,api_key="x@corp.io" end`,
			[]string{"1234", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_17_ambiguous_stop_before_field_fails_closed", `postgres://u@a"x@corp.io\\napi_key=\"s t\" end`,
			[]string{"corp.io", "s t"}, []string{`postgres://[REDACTED]`}},
		{"v14_17_spaced_key_after_separator_fails_closed", `https://h.io/path,password = SecretVal end`,
			[]string{"SecretVal"}, []string{`https://[REDACTED]`}},
		{"v14_17_spaced_query_key_fails_closed", `https://h.io/cb?q=1&token = SecretVal end`,
			[]string{"SecretVal"}, []string{`https://[REDACTED]`}},
		{"v14_17_spaced_quoted_key_after_host_redacts", `https://u:p@h.io/x,"password" = SecretVal end`,
			[]string{"SecretVal", ":p@"}, []string{`https://u:REDACTED@h.io/x,"password" = REDACTED end`}},
		{"v14_17_secret_flag_after_separator_fails_closed", `https://h.io/x,--api-key SecretVal end`,
			[]string{"SecretVal"}, []string{`https://[REDACTED]`}},
		{"v14_17_backslash_before_key_not_n_r_t_fails_closed", `postgres://u:p;\password:Sec@corp.io end`,
			[]string{"Sec@", "corp.io", ":p;"}, []string{`postgres://[REDACTED]`}},
		{"v14_17_literal_backslashes_before_t_key_fails_closed", `postgres://u:p;\\token:Sec@corp.io end`,
			[]string{"Sec@", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_17_literal_backslashes_before_n_key_fails_closed", `postgres://u:p;\\\\napi_key:Sec@corp.io end`,
			[]string{"Sec@", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_17_escape_letter_starts_key_at_depth1_fails_closed", `\"postgres://u:p;\\token:Sec@corp.io\" end`,
			[]string{"Sec@", "corp.io"}, []string{`\"postgres://[REDACTED]\" end`}},
		{"v14_17_key_past_escape_letter_fails_closed", `postgres://u:p;\npassword:Sec@corp.io end`,
			[]string{"Sec@", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_17_key_past_escape_letter_at_depth1_fails_closed", `\"postgres://u:p;\\npassword:Sec@corp.io\" end`,
			[]string{"Sec@", "corp.io"}, []string{`\"postgres://[REDACTED]\" end`}},
		{"v14_17_flag_past_literal_backslashes_fails_closed", `postgres://u:p;\\n--api-key=Sec@corp.io end`,
			[]string{"Sec@", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_17_deeper_run_before_key_at_depth1_fails_closed", `\"postgres://u:p;\\\\npassword:Sec@corp.io\" end`,
			[]string{"Sec@", "corp.io"}, []string{`\"postgres://[REDACTED]\" end`}},
		{"v14_17_quoted_key_past_literal_escape_letter_fails_closed", `<postgres://u:p,\\n"password":"Sec@corp.io"> end`,
			[]string{"Sec@", "corp.io"}, []string{`<postgres://[REDACTED]`}},
		{"v14_17_closer_without_own_closer_redacts_to_line_end", `x="token=" --api-key SecretVal end`,
			[]string{"SecretVal"}, []string{`x="token="REDACTED`}},
		{"v14_17_unmatched_url_quote_fails_closed", `'https://u:pa"ss@h.io/cb?token=" Sec Tail"' end`,
			[]string{"Sec", "Tail", "pa\"ss"}, []string{`'https://[REDACTED]`}},
		{"v14_17_unmatched_url_quote_comma_value_fails_closed", `'https://u:pa"ss@h.io/cb?token=",Sec Tail"' end`,
			[]string{"Sec", "Tail", "pa\"ss"}, []string{`'https://[REDACTED]`}},
		{"v14_18_empty_value_at_line_end_in_open_string", `"api_key=`, nil, []string{`"api_key=`}},
		{"v14_18_empty_value_at_input_end_after_quote", `x="token=`, nil, []string{`x="token=`}},
		{"v14_18_flag_value_at_input_end_in_open_string", `"--api-key `, nil, []string{`"--api-key `}},
		{"v14_18_empty_value_at_line_end_before_newline", "x=\"token=\nnext", nil, []string{"x=\"token=\nnext"}},
		{"v14_18_gsm_at_input_end_in_open_string", `msg="gsm:`, nil, []string{`msg="gsm:REDACTED`}},
		{"v14_18_inner_error_label_fails_closed", `x="api_key="Sec1 my-token: Sec2" end`,
			[]string{"Sec1", "Sec2"}, []string{`x="api_key="REDACTED`}},
		{"v14_18_inner_flag_placeholder_fails_closed", `x="api_key="Sec1 --token value Sec2" end`,
			[]string{"Sec1", "Sec2"}, []string{`x="api_key="REDACTED`}},
		{"v14_18_inner_field_fails_closed", `x="api_key="Sec1 token=Sec2 Sec3" end`,
			[]string{"Sec1", "Sec2", "Sec3"}, []string{`x="api_key="REDACTED`}},
		{"v14_18_escaped_closer_fails_closed", `x=\"api_key=\"token=Sec Tail\" end`,
			[]string{"Sec", "Tail"}, []string{`x=\"api_key=\"REDACTED`}},
		{"v14_18_field_glued_to_value_quote_fails_closed", `x=\"token=\"token=\"Sec\" end`,
			[]string{"Sec"}, []string{`x=\"token=\"REDACTED`}},
		{"v14_18_gsm_at_enclosing_closer_fails_closed", `msg="gsm:" next="a b" token="Sec Tail" end`,
			[]string{"Sec", "Tail"}, []string{`msg="gsm:"REDACTED`}},
		{"v14_18_gsm_at_enclosing_closer_before_field_fails_closed", `msg="gsm:" token="Sec Tail" end`,
			[]string{"Sec", "Tail"}, []string{`msg="gsm:"REDACTED`}},
		{"v14_18_unescaped_json_with_text_before_closer_fails_closed", `msg="token={"k":"JsonA JsonB"} end" next="keep_me"`,
			[]string{"JsonA", "JsonB"}, []string{`msg="token=[REDACTED]`}},
		{"v14_18_unescaped_array_with_text_before_closer_fails_closed", `msg="token=[ "JsonA JsonB" ] tail" next="keep_me"`,
			[]string{"JsonA", "JsonB"}, []string{`msg="token=[REDACTED]`}},
		{"v14_18_peeled_url_quote_before_field_fails_closed", `'https://h.io/a",token="Sec Tail@c.io"' end`,
			[]string{"Sec", "Tail", "c.io"}, []string{`'https://[REDACTED]`}},
		{"v14_18_quote_before_field_fails_closed", `dial https://u",token="SecTail@h.io end`,
			[]string{"SecTail", "h.io"}, []string{`dial https://[REDACTED]`}},
		{"v14_18_ambiguous_url_quote_fails_closed", `dial https://u:p"x@h.io,token="Sec@h.io end`,
			[]string{"Sec", ":p\""}, []string{`dial https://[REDACTED]`}},
		{"v14_18_url_closer_never_quotes_key", `"https://x.io?x=token"=1`,
			nil, []string{`"https://x.io?REDACTED"=1`}},
		{"v14_18_url_closer_never_quotes_label_key", `"https://x.io/secret": ok`,
			nil, []string{`"https://x.io/secret": ok`}},
		{"v14_18_flag_dashes_inside_word_stay_in_url", `https://x.io?q=my--token next`,
			nil, []string{`https://x.io?REDACTED next`}},
		{"v14_18_later_stop_before_at_fails_closed", `postgres://u:p\nq\n,password:Sec@corp.io end`,
			[]string{"Sec", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_18_later_separator_before_at_fails_closed", `postgres://u@a\nb;token:Sec@corp.io end`,
			[]string{"Sec", "corp.io"}, []string{`postgres://[REDACTED]`}},
		{"v14_18_first_ambiguous_stop_fails_closed", `dial https://u:pw"@PwTail.iotoken="x@h.io end`,
			[]string{"PwTail", "x@h.io"}, []string{`dial https://[REDACTED]`}},
		{"v14_18_key_at_escape_letter_of_stop_fails_closed", `\"https://u:p\\token=sec@host/x\" end`,
			[]string{"sec", "host"}, []string{`\"https://[REDACTED]\" end`}},
		{"v14_19_unescaped_json_before_key_fails_closed", `msg="token={"k":"v"} token="Sec" end"`,
			[]string{"Sec"}, []string{`msg="token=[REDACTED]`}},
		{"v14_19_unescaped_json_before_flag_fails_closed", `msg="token={"k":"v"} --api-key "Sec" end"`,
			[]string{"Sec"}, []string{`msg="token=[REDACTED]`}},
		{"v14_19_unescaped_json_before_fs_op_fails_closed", `msg="token={"k":"v"} open "sk_live_abcdefgh1234": denied"`,
			[]string{"sk_live"}, []string{`msg="token=[REDACTED]`}},
		{"v14_19_inner_single_quoted_value_fails_closed", `x="api_key="token='Sec1 secret='Sec2" end`,
			[]string{"Sec1", "Sec2"}, []string{`x="api_key="REDACTED`}},
		{"v14_19_fs_operand_after_unmatched_quote", `"err open "sk_live_abcdefgh1234": denied`,
			[]string{"sk_live"}, []string{`"err open "[REDACTED]": denied`}},
		{"v14_19_unclosed_value_after_unmatched_quote", `"unclosed api_key="Secret`,
			[]string{"Secret"}, []string{`"unclosed api_key="REDACTED`}},
		{"v14_19_unclosed_value_in_url_fails_closed", `dial "https://\"token=\" SecTail" end`,
			[]string{"SecTail"}, []string{`dial "https://[REDACTED]`}},
		{"v14_19_gsm_quoted_ref_at_enclosing_closer", `"err gsm:"projects/p/secrets/s"`,
			[]string{"projects/p"}, []string{`"err gsm:"REDACTED"`}},
		{"v14_19_gsm_quoted_ref_at_enclosing_closer_with_tail", `msg="gsm:"projects/p/secrets/s" next="a"`,
			[]string{"projects/p"}, []string{`msg="gsm:"REDACTED"`}},
		{"v14_19_gsm_ref_before_key_fails_closed", `"gsm:"token="Sec end`,
			[]string{"Sec"}, []string{`"gsm:"REDACTED`}},
		{"v14_19_field_after_escaped_quote_stop_fails_closed", `see https://u:p\"\\token=Sec@corp.io end`,
			[]string{"Sec", "corp.io"}, []string{`see https://[REDACTED]`}},
		{"v14_19_quote_before_json_in_url_fails_closed", `dial "https://\"token={\"Sec end`,
			[]string{"Sec"}, []string{`dial "https://[REDACTED]`}},
		{"v14_19_flag_after_escape_letter_in_url_fails_closed", `https://h.io/x\\n--api-key Sec end`,
			[]string{"Sec"}, []string{`https://[REDACTED]`}},
		{"v14_19_flag_after_tab_escape_in_url_fails_closed", `https://u:p@h.io/x\\t--api-key Sec end`,
			[]string{"Sec", ":p@"}, []string{`https://[REDACTED]`}},
		{"v14_20_quoted_value_before_fs_op_fails_closed", `err api_key="x,open "sk_live_abcdefgh1234": err`,
			[]string{"sk_live"}, []string{`err api_key="REDACTED`}},
		{"v14_20_escaped_value_before_fs_op_fails_closed", `"err api_key=\"x,open \"sk_live_abcdefgh1234\": err"`,
			[]string{"sk_live"}, []string{`"err api_key=\"REDACTED`}},
		{"v14_20_escaped_value_before_stat_op_fails_closed", `"err api_key=\"x stat \"sk_live_abcdefgh1234\": err"`,
			[]string{"sk_live"}, []string{`"err api_key=\"REDACTED`}},
		{"v14_20_unescaped_json_before_fs_op_fails_closed", `msg="token={"k":"v w"},open "sk_live_abcdefgh1234": err"`,
			[]string{"sk_live", "v w"}, []string{`msg="token=[REDACTED]`}},
		{"v14_20_gsm_closer_before_fs_op_fails_closed", `"msg=gsm:",open "sk_live_abcdefgh1234": err`,
			[]string{"sk_live"}, []string{`"msg=gsm:"REDACTED`}},
		{"v14_20_gsm_closer_before_bearer_fails_closed", `"msg=gsm:",Bearer eyJSecTok end`,
			[]string{"eyJSecTok"}, []string{`"msg=gsm:"REDACTED`}},
		{"v14_20_gsm_closer_before_key_fails_closed", `"msg=gsm:",token="SecTok end`,
			[]string{"SecTok"}, []string{`"msg=gsm:"REDACTED`}},
		{"v14_20_gsm_closer_before_gsm_ref_fails_closed", `"msg=gsm:",gsm:'projects/p/secrets/a SecRef' end`,
			[]string{"SecRef"}, []string{`"msg=gsm:"REDACTED`}},
		{"v14_20_gsm_closer_before_quoted_gsm_ref_fails_closed", `"msg=gsm:",gsm:"projects/p/secrets/a SecRef"`,
			[]string{"SecRef"}, []string{`"msg=gsm:"REDACTED"`}},
		{"v14_20_flag_after_ambiguous_closer_fails_closed", `x="api_key="a,--password "SecPw" end`,
			[]string{"SecPw"}, []string{`x="api_key="REDACTED`}},
		{"v14_20_field_glued_to_fs_op_redacts", `dial open 'Sec1u:ptoken=' end`,
			[]string{"Sec1"}, []string{`dial open [REDACTED]`}},
		{"v14_20_fs_op_inside_quoted_value_fails_closed", `err api_key="open "sk_live_abcdefgh1234": err`,
			[]string{"sk_live"}, []string{`err api_key="REDACTED`}},
		{"v14_20_safe_path_after_ambiguous_closer_fails_closed", `x="api_key="open /tmp/token: "SecTok end" end`,
			[]string{"SecTok"}, []string{`x="api_key="REDACTED`}},
		{"v14_20_flag_after_ambiguous_closer_key_fails_closed", `x="api_key="--password a,token="SecTok end" end`,
			[]string{"SecTok"}, []string{`x="api_key="REDACTED`}},
		{"v14_20_flag_after_ambiguous_closer_sq_fails_closed", `x="api_key="--token 'a secret='Sec2 c" end`,
			[]string{"Sec2"}, []string{`x="api_key="REDACTED`}},
		{"v14_20_nested_assignment_fails_closed", `x="api_key="token=a/secret='Sec2 c" end`,
			[]string{"Sec2"}, []string{`x="api_key="REDACTED`}},
		{"v14_20_gsm_quoted_ref_at_closer_with_double_quote_end", `"err gsm:"projects/p/secrets/my SecRef""`,
			[]string{"SecRef"}, []string{`"err gsm:"REDACTED"`}},
		{"v14_20_gsm_quoted_ref_at_closer_with_later_text", `"err gsm:"projects/p/secrets/my SecRef" next="a b"`,
			[]string{"SecRef"}, []string{`"err gsm:"REDACTED"`}},
		{"v14_20_gsm_escaped_ref_runs_to_its_closer", `"err gsm:\"projects/p/secrets/my SecRef\""`,
			[]string{"SecRef"}, []string{`"err gsm:REDACTED"`}},
		{"v14_21_closer_at_line_end_opens_no_field", `err token="my_secret_key="`,
			[]string{"my_secret"}, []string{`err token="REDACTED"`}},
		{"v14_21_empty_trailing_quote_fails_closed", `err password="my_secret_key=""`,
			[]string{"my_secret"}, []string{`err password="REDACTED"`}},
		{"v14_21_nested_fs_op_fails_closed", `x="api_key="open /a/open "SecOp tail": e" end`,
			[]string{"SecOp"}, []string{`x="api_key="REDACTED`}},
		{"v14_21_field_after_colon_fails_closed", `err password="x:token="SecTok tail": err`,
			[]string{"SecTok"}, []string{`err password="REDACTED`}},
		{"v14_21_field_after_escaped_newline_fails_closed", `err password="x\ntoken="SecTok tail": err`,
			[]string{"SecTok"}, []string{`err password="REDACTED`}},
		{"v14_21_flag_glued_to_text_fails_closed", `err password="x--token "SecTok tail": err`,
			[]string{"SecTok"}, []string{`err password="REDACTED`}},
		{"v14_21_multibyte_separator_fails_closed_valid_utf8", `x="token="éopen "sk_live_abcdefgh1234": e`,
			[]string{"sk_live"}, []string{`x="token="REDACTED`}},
		{"v14_21_flag_with_spaces_fails_closed", `x="api_key="--token = "SecTok end" end`,
			[]string{"SecTok"}, []string{`x="api_key="REDACTED`}},
		{"v14_21_gsm_ref_before_single_quoted_key_fails_closed", `"err gsm:"token='gsm:'a b' " SecTail end`,
			[]string{"SecTail"}, []string{`"err gsm:"REDACTED`}},
		{"v14_21_gsm_ref_with_deeper_quote_fails_closed", `"err gsm:"a\"b" token=\"SecTok tail\" c" end`,
			[]string{"SecTok"}, []string{`"err gsm:"REDACTED`}},
		{"v14_21_gsm_ref_with_multi_depth_quotes_fails_closed", `"err gsm:"a\"b\\\"c" token=\"SecTok tail\" c\\\" d" end`,
			[]string{"SecTok"}, []string{`"err gsm:"REDACTED`}},
		{"v14_22_value_cut_to_empty_fails_closed", `err password="SecPwtoken="token=" end`,
			[]string{"SecPw"}, []string{`err password="REDACTED`}},
		{"v14_22_flag_value_cut_to_empty_fails_closed", `err password="SecPw--token "token=" end`,
			[]string{"SecPw"}, []string{`err password="REDACTED`}},
		{"v14_22_value_closed_by_shallower_quote_keeps_outer_end", `msg="password=\"SecPwtoken=\"" end`,
			[]string{"SecPw"}, []string{`msg="password=\"REDACTED\"" end`}},
		{"v14_22_empty_gsm_value_fails_closed", `gsm:"SecG gsm:"token=" end`,
			[]string{"SecG"}, []string{`gsm:REDACTED`}},
		{"v14_22_gsm_ref_after_contained_ref_fails_closed", `"err gsm:"gsm:(a)gsm:"SecGsm b end`,
			[]string{"SecGsm"}, []string{`"err gsm:"REDACTED`}},
		{"v14_22_gsm_ref_at_escaped_closer_fails_closed", `msg=\"gsm:",\"SecG\"" end`,
			[]string{"SecG"}, []string{`msg=\"gsm:"REDACTED`}},

		// Additional CR-002 fail-closed cases (nested quotes, unquoted trigger swallowing, Bearer, URL spills, line isolation).
		{"cr002_nested_gsm_quote_inside_assignment", `token="a gsm:"b" SEC tail"`,
			[]string{"SEC", "tail"}, []string{`REDACTED`}},
		{"cr002_unclosed_gsm_paren_crossing_quote", `token="a gsm:(b"c) SEC tail"`,
			[]string{"SEC", "tail"}, []string{`REDACTED`}},
		{"cr002_unclosed_gsm_angle_crossing_quote", `token="a gsm:<b"c> SEC tail"`,
			[]string{"SEC", "tail"}, []string{`REDACTED`}},
		{"cr002_nested_api_key_gsm_token", `x="api_key="gsm:"a\" "token":"SEC tail"`,
			[]string{"SEC", "tail"}, []string{`REDACTED`}},
		{"cr002_glued_quote_inside_assignment", `err token="a"SecTok" next`,
			[]string{"SecTok"}, []string{`err token="REDACTED`}},
		{"cr002_glued_single_quote_inside_assignment", `err token='a'SecTok' next`,
			[]string{"SecTok"}, []string{`err token='REDACTED`}},
		{"cr002_unquoted_assignment_swallowing_quoted_key", `password=abc:token="SecTok tail" end`,
			[]string{"SecTok", "tail"}, []string{`password=REDACTED`}},
		{"cr002_unquoted_assignment_swallowing_json_key", `password=abc:token={ "k": "SecTok" } end`,
			[]string{"SecTok"}, []string{`password=REDACTED`}},
		{"cr002_unquoted_assignment_swallowing_fs_op", `password=abc:open "sk_live_abcdefgh1234": err`,
			[]string{"sk_live"}, []string{`password=REDACTED`}},
		{"cr002_unquoted_assignment_swallowing_bearer", `password=abc:Bearer SecTok end`,
			[]string{"SecTok"}, []string{`password=REDACTED`}},
		{"cr002_unquoted_assignment_swallowing_spaced_key", `password=abc:token = SecTok end`,
			[]string{"SecTok"}, []string{`password=REDACTED`}},
		{"cr002_enclosed_unclosed_quote_swallowing_key", `msg="password=\"x:token="SecTok tail"`,
			[]string{"SecTok", "tail"}, []string{`msg="password=\"REDACTED`}},
		{"cr002_enclosed_plain_swallowing_key", `msg="password=x:token="SecTok tail"`,
			[]string{"SecTok", "tail"}, []string{`msg="password=REDACTED`}},
		{"cr002_enclosed_glued_closer_with_trigger", `msg="password=\"x:token=\""SecTok`,
			[]string{"SecTok"}, []string{`msg="password=\"REDACTED`}},
		{"cr002_bearer_swallowing_quoted_key", `Authorization: Bearer abc,token="SecTok end"`,
			[]string{"SecTok"}, []string{`Authorization: Bearer REDACTED`}},
		{"cr002_bearer_swallowing_fs_op", `Authorization: Bearer abc,open "sk_live_abcdefgh1234": err`,
			[]string{"sk_live"}, []string{`Authorization: Bearer REDACTED`}},
		{"cr002_bearer_swallowing_gsm", `Authorization: Bearer abc,gsm:"SecTok end"`,
			[]string{"SecTok"}, []string{`Authorization: Bearer REDACTED`}},
		{"cr002_bearer_swallowing_flag", `Authorization: Bearer abc,--api-key SecTok`,
			[]string{"SecTok"}, []string{`Authorization: Bearer REDACTED`}},
		{"cr002_bearer_quoted_credential", `Authorization: Bearer "QuotedBearerTok" ok`,
			[]string{"QuotedBearerTok"}, []string{`Authorization: Bearer "REDACTED" ok`}},
		{"cr002_nested_bearer_after_ambiguous_closer", `x="api_key="Bearer abc,token="SecTok end" end`,
			[]string{"SecTok"}, []string{`REDACTED`}},
		{"cr002_url_swallowing_quoted_gsm", `https://h.io/x,gsm:"SecGsm Tail" end`,
			[]string{"SecGsm", "Tail"}, []string{`https://[REDACTED]`}},
		{"cr002_url_swallowing_spaced_gsm", `https://h.io/x,gsm: SecGsm end`,
			[]string{"SecGsm"}, []string{`https://[REDACTED]`}},
		{"cr002_url_swallowing_paren_gsm", `https://h.io/x,gsm:(SecGsm Tail) end`,
			[]string{"SecGsm", "Tail"}, []string{`https://[REDACTED]`}},
		{"cr002_url_swallowing_angle_gsm", `https://h.io/x,gsm:<SecGsm Tail> end`,
			[]string{"SecGsm", "Tail"}, []string{`https://[REDACTED]`}},
		{"cr002_url_swallowing_bearer", `https://h.io/x,Bearer SecTok end`,
			[]string{"SecTok"}, []string{`https://[REDACTED]`}},
		{"cr002_url_swallowing_fs_op", `https://h.io/x,open "sk_live_abcdefgh1234": err`,
			[]string{"sk_live"}, []string{`https://[REDACTED]`}},
		{"cr002_url_open_path_without_colon_stays_readable", `GET https://api.example.com/open failed`,
			nil, []string{`GET https://api.example.com/open failed`}},
		{"cr002_invalid_quoted_url_glued_to_tail_fails_closed", `dial "https://u:pw"PwTail@h.io next`,
			[]string{"PwTail", ":pw"}, []string{`dial "https://[REDACTED]`}},
		{"cr002_plain_assignment_glued_quote_fails_closed", `password=abc"SecTok" next`,
			[]string{"SecTok", "abc"}, []string{`password=REDACTED`}},
		{"cr002_plain_flag_glued_quote_fails_closed", `--api-key abc"SecTok" next`,
			[]string{"SecTok", "abc"}, []string{`--api-key REDACTED`}},
		{"cr002_plain_gsm_glued_quote_fails_closed", `gsm:abc"SecTok" next`,
			[]string{"SecTok", "abc"}, []string{`gsm:REDACTED`}},
		{"cr002_plain_bearer_glued_quote_fails_closed", `Authorization: Bearer abc"SecTok" next`,
			[]string{"SecTok", "abc"}, []string{`Authorization: Bearer REDACTED`}},
		{"cr002_enclosed_plain_assignment_glued_quote_fails_closed", `msg="password=tok"en_part2" next`,
			[]string{"en_part2", "tok"}, []string{`msg="password=REDACTED`}},
		{"cr002_enclosed_plain_bearer_glued_quote_fails_closed", `msg="Bearer tok"en_part2" next`,
			[]string{"en_part2", "tok"}, []string{`msg="Bearer REDACTED`}},
		{"cr002_enclosed_plain_gsm_glued_quote_fails_closed", `msg="gsm:projects/p/secrets/s"en_part2" next`,
			[]string{"en_part2", "projects/p"}, []string{`msg="gsm:REDACTED`}},
		{"cr002_nested_clean_escaped_quote_keeps_outer_closer", `log: "err api_key=\"SecTok\"" ok`,
			[]string{"SecTok"}, []string{`log: "err api_key=\"REDACTED\"" ok`}},
		{"cr002_fail_closed_stays_isolated_to_one_line", "x=\"api_key=\"Sec1 token=\"Sec2\"\nstatus=ok next=kept",
			[]string{"Sec1", "Sec2"}, []string{"x=\"api_key=\"REDACTED\"\nstatus=ok next=kept"}},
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
// combination may leak any credential or neighbour secret; clean wrapped URLs
// with a separated neighbour outside their closing quote keep their host.
func TestURLBoundaryCartesianProduct(t *testing.T) {
	wrappers := [][2]string{{"", ""}, {`"`, `"`}, {`'`, `'`}, {"<", ">"}, {"`", "`"}, {"(", ")"}, {"[", "]"},
		{`\"`, `\"`}, {`\\\"`, `\\\"`}}
	creds := []string{"", "CRED_SECRET@", "user:CRED_SECRET@", "user:5432CRED_SECRET@", "u@CRED_SECRET:p@CRED_SECRET2@",
		"u,1:CRED_SECRET_A;CRED_SECRET_B@", `user:pa\tCRED_SECRET@`, `user:pa\\nCRED_SECRET@`, `user:pa\\rCRED_SECRET@`, `user:pa\\tCRED_SECRET@`}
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

	var combos []urlCombo
	for _, w := range wrappers {
		quotedWrapper := strings.HasSuffix(w[0], `"`) || strings.HasSuffix(w[0], `'`)
		for ci, cred := range creds {
			for hi, host := range hosts {
				for ni, nb := range neighbors {
					url := "postgres://" + cred + host
					keep := ""
					if ci <= 2 && hi <= 3 && (ni < len(spaced) || quotedWrapper) {
						keep = "postgres://" + strings.Replace(cred, "CRED_SECRET", "REDACTED", 1) + host
					}
					combos = append(combos, urlCombo{in: "dial " + w[0] + url + w[1] + nb + " end", keeps: []string{keep}})
					if w[1] != "" {
						combos = append(combos, urlCombo{in: "dial " + w[0] + url + nb + w[1] + " end"})
					}
				}
			}
		}
	}
	runURLCombos(t, combos, []string{"CRED_SECRET", "NEIGHBOR_SEC", "NEIGHBOR_TAIL", "corp.io"})
}

// TestURLHandoffCartesianProduct crosses URL containers with secret query/path
// fields whose values are empty, quoted, escape-quoted, JSON, spaced or CLI
// flags, plus out-of-range ports. Under fail-closed redaction, no combination
// may leak any credential or neighbour secret.
func TestURLHandoffCartesianProduct(t *testing.T) {
	wrappers := [][2]string{{"", ""}, {`"`, `"`}, {`'`, `'`}, {"<", ">"}, {"(", ")"}, {`\"`, `\"`}}
	creds := []string{"", "user:CRED_SECRET@", "user:pass;token=CRED_SECRET_A;CRED_SECRET_B@",
		"user:pass;token=;CRED_SECRET@", "user:pass,--api-key=CRED_SECRET_A&CRED_SECRET_B@", `u:pa"CRED_SECRET@`}
	hosts := []string{"db.internal", "db.internal:5432", "[::1]", "bad_host!"}
	var suffixes []string
	for _, key := range []string{"/cb?token=", "/cb?a=1&secret=", "?api_key=", ",password="} {
		for _, val := range []string{"", `"NEIGHBOR_SEC NEIGHBOR_TAIL"`, `\"NEIGHBOR_SEC NEIGHBOR_TAIL\"`, `'NEIGHBOR_SEC NEIGHBOR_TAIL'`,
			`" NEIGHBOR_SEC NEIGHBOR_TAIL"`, `",NEIGHBOR_SEC NEIGHBOR_TAIL"`,
			`{"k":"NEIGHBOR_SEC NEIGHBOR_TAIL"}`, `{ "k": "NEIGHBOR_SEC NEIGHBOR_TAIL" }`, `["NEIGHBOR_SEC NEIGHBOR_TAIL"]`} {
			suffixes = append(suffixes, key+val)
		}
	}
	suffixes = append(suffixes, ` token="NEIGHBOR_SEC NEIGHBOR_TAIL"`, `,token="NEIGHBOR_SEC NEIGHBOR_TAIL"`,
		",'secret': NEIGHBOR_SEC", `,"secret": NEIGHBOR_SEC`, ";token:NEIGHBOR_SEC", `&api_key={"k":"NEIGHBOR_SEC NEIGHBOR_TAIL"}`,
		",password = NEIGHBOR_SEC", "&token = NEIGHBOR_SEC", `,"password" = NEIGHBOR_SEC`, ",--api-key NEIGHBOR_SEC",
		"/--client-secret NEIGHBOR_SEC")
	const trailer = ` next="keep_me" token="NEIGHBOR_SEC NEIGHBOR_TAIL"`

	var combos []urlCombo
	for _, w := range wrappers {
		for _, cred := range creds {
			if strings.Contains(cred, `"`) && strings.Contains(w[0], `"`) {
				continue
			}
			for _, host := range hosts {
				for _, sfx := range suffixes {
					url := "postgres://" + cred + host
					combos = append(combos, urlCombo{in: "dial " + w[0] + url + w[1] + sfx + " end" + trailer})
					if w[1] != "" {
						combos = append(combos, urlCombo{in: "dial " + w[0] + url + sfx + w[1] + " end" + trailer})
					}
				}
			}
		}
	}
	for _, port := range []string{"0", "65536", "99999", "999999", "18446744073709551616"} {
		for _, w := range wrappers {
			for _, tail := range []string{"", "/x", `"x`, ";token=NEIGHBOR_SEC"} {
				combos = append(combos, urlCombo{in: "dial " + w[0] + "https://PORT_USER:" + port + tail + w[1] + " end" + trailer},
					urlCombo{in: "dial " + w[0] + "https://PORT_USER:" + port + w[1] + tail + " end" + trailer})
			}
		}
	}
	runURLCombos(t, combos, []string{"CRED_SECRET", "NEIGHBOR_SEC", "NEIGHBOR_TAIL", "PORT_USER"})
}

// TestURLFieldCutCartesianProduct crosses ambiguous URL prefixes with every
// separator, escape depth and neighbouring secret field, asserting zero leaks.
func TestURLFieldCutCartesianProduct(t *testing.T) {
	wrappers := [][2]string{{"", ""}, {`"`, `"`}, {`'`, `'`}, {"<", ">"}, {"(", ")"}, {`\"`, `\"`}}
	prefixes := []string{"admin:1234!", "admin:1234:", "admin:1234.", `u@a"x`, `u@CRED_SECRET:p"x`,
		"user:pa", "db.internal", "db.internal:5432", "[::1]"}
	seps := []string{",", ";", "&", ")", "}", `\n`, `\t`, `\\n`}
	fields := []string{`api_key="NEIGHBOR_SEC@corp.io NEIGHBOR_TAIL"`, "password:NEIGHBOR_SEC@corp.io",
		`\password:NEIGHBOR_SEC@corp.io`, `\\token:NEIGHBOR_SEC@corp.io`, `\\\\napi_key:NEIGHBOR_SEC@corp.io`,
		"--api-key=NEIGHBOR_SEC@corp.io", `"secret":"NEIGHBOR_SEC@corp.io"`, `\"password\":\"NEIGHBOR_SEC@corp.io\"`}
	var combos []urlCombo
	for _, w := range wrappers {
		for _, prefix := range prefixes {
			if strings.Contains(prefix, `"`) && strings.Contains(w[0], `"`) {
				continue
			}
			for _, sep := range seps {
				if sep == `\\n` && w[0] != `\"` {
					continue
				}
				for _, field := range fields {
					url := "postgres://" + prefix
					shared := urlCombo{in: "dial " + w[0] + url + sep + field + w[1] + " end"}
					outside := urlCombo{in: "dial " + w[0] + url + w[1] + sep + field + " end"}
					if !strings.Contains(w[0], `"`) || !strings.Contains(field, `"`) {
						shared.leaks = []string{"1234"}
					}
					if w[1] == "" {
						outside.leaks = []string{"1234"}
					}
					combos = append(combos, shared, outside)
				}
			}
		}
	}
	runURLCombos(t, combos, []string{"CRED_SECRET", "NEIGHBOR_SEC", "NEIGHBOR_TAIL", "corp.io"})
}

// TestValueBoundQuotePairing crosses ambiguous quote and unclosed bracket
// boundaries at escape depths 0 to 2, asserting zero leaks, valid UTF-8 and
// panic-free execution on every prefix.
func TestValueBoundQuotePairing(t *testing.T) {
	quotes := []string{`"`, `\"`, `\\\"`}
	keys := []string{"token", "api_key", "secret"}
	var inputs []string
	for _, q := range quotes {
		for _, key := range keys {
			for _, br := range [][2]string{{"[", "]"}, {"{", "}"}, {"[", "}"}, {"{", "]"}} {
				inputs = append(inputs, "msg="+q+key+"="+br[0]+"unclosed"+q+" a="+q+"b"+q+" password="+q+"s"+br[1]+"SEC_TAIL"+q+" end")
			}
			for _, lead := range []string{"", " ", ",", ";", ")", ">", "|", `\n`, "&", "#"} {
				inputs = append(inputs, "err: "+q+"detail "+key+"="+q+lead+"SEC_VAL more"+q+" end",
					"x="+q+key+"="+q+lead+"password="+q+"SEC_VAL"+q+" end",
					"x="+q+key+"="+q+lead+" token = SEC_VAL end")
			}
			for _, inner := range []string{" my-token: SEC_TAIL", " --token value SEC_TAIL", " token=SEC_VAL SEC_TAIL", " --api-key SEC_VAL SEC_TAIL"} {
				inputs = append(inputs, "x="+q+key+"="+q+"SEC_VAL"+inner+q+" end")
			}
		}
	}
	for _, in := range inputs {
		got := ScrubText(in)
		if !utf8.ValidString(got) {
			t.Errorf("invalid UTF-8 for %q -> %q", in, got)
		}
		for _, leak := range []string{"SEC_TAIL", "SEC_VAL", "unclosed"} {
			if strings.Contains(got, leak) {
				t.Errorf("leaked %q\n in: %q\nout: %q", leak, in, got)
			}
		}
		for i := range in {
			ScrubText(in[:i])
		}
	}
}

// TestGSMNestedQuoteFailClosed exhaustively checks nested and malformed quotes
// around gsm: references at escape depths 0 to 2, asserting zero leaks and
// valid UTF-8 on every combination.
func TestGSMNestedQuoteFailClosed(t *testing.T) {
	pres := []string{`"err gsm:"`, `x="gsm:"`, `msg=\"gsm:\"`, `"a \"b gsm:"`, `token="a gsm:"`}
	parts := []string{`a`, `\"`, `"`, ` `, `token=`, `gsm:`, `SEC_SECRET`, `,`}
	sufs := []string{`"`, `" end`, `\"" end`, ` token="SEC_TAIL"`, ` open "sk_live_abcdefgh1234": err`}
	n := 0
	for _, pre := range pres {
		for _, p1 := range parts {
			for _, p2 := range parts {
				for _, suf := range sufs {
					in := pre + p1 + p2 + suf
					got := ScrubText(in)
					n++
					if !utf8.ValidString(got) {
						t.Fatalf("invalid UTF-8 for %q -> %q", in, got)
					}
					for _, leak := range []string{"SEC_SECRET", "SEC_TAIL", "sk_live"} {
						if strings.Contains(got, leak) {
							t.Fatalf("leaked %q\n in: %q\nout: %q", leak, in, got)
						}
					}
				}
			}
		}
	}
	if n < 1000 {
		t.Fatalf("only %d combinations", n)
	}
}

// TestScrubLinearTime verifies that ScrubText executes in linear time without
// quadratic blowup across adversarial inputs (repeated malformed quotes, fs
// ops, flags, gsm refs, PEM headers, URL trailing delimiters and commas).
func TestScrubLinearTime(t *testing.T) {
	const size = 32 * 1024
	repeatTo := func(unit string, n int) string {
		return strings.Repeat(unit, max(1, n/len(unit)))
	}
	cases := []struct {
		name  string
		in    string
		leaks []string
	}{
		{"repeated_nested_token_quotes", repeatTo(`token="token="SEC_A `, size), []string{"SEC_A"}},
		{"repeated_open_quotes", repeatTo(`open "`, size) + `sk_live_abcdefgh1234": err`, []string{"sk_live"}},
		{"repeated_flag_quotes", repeatTo(`--token "`, size) + `SEC_FLAG"`, []string{"SEC_FLAG"}},
		{"repeated_gsm_quotes", repeatTo(`"msg=gsm:",gsm:"p/s SEC_G" `, size), []string{"SEC_G"}},
		{"repeated_error_labels", repeatTo(`error token: ok `, size) + `token=SEC_END`, []string{"SEC_END"}},
		{"repeated_pem_headers_in_quotes", repeatTo(`"-----BEGIN PRIVATE KEY-----SEC_PEM `, size), []string{"SEC_PEM"}},
		{"url_many_trailing_parens", `https://user:SEC_PW@host.example/path` + strings.Repeat(")", size/2), []string{"SEC_PW"}},
		{"url_many_userinfo_commas", `https://` + strings.Repeat(",", size/2) + `SEC_PW@host.example/path`, []string{"SEC_PW"}},
		{"mixed_adversarial_quotes", repeatTo(`x="token="a b --api-key SEC_1 open "d": e token='f secret=SEC_2' `, size), []string{"SEC_1", "SEC_2"}},
	}
	const budget = 2 * time.Second
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			started := time.Now()
			got := ScrubText(tc.in)
			elapsed := time.Since(started)
			if elapsed > budget {
				t.Errorf("%s (%d bytes) took %v, want <= %v", tc.name, len(tc.in), elapsed, budget)
			}
			if !utf8.ValidString(got) {
				t.Errorf("invalid UTF-8 output")
			}
			for _, leak := range tc.leaks {
				if strings.Contains(got, leak) {
					t.Errorf("leaked %q", leak)
				}
			}
			t.Logf("%s (%d bytes) scrubbed in %v", tc.name, len(tc.in), elapsed)
		})
	}
}

type urlCombo struct {
	in    string
	keeps []string
	leaks []string
}

func runURLCombos(t *testing.T, combos []urlCombo, leaks []string) {
	t.Helper()
	if len(combos) < 5000 {
		t.Fatalf("only %d combinations", len(combos))
	}
	var fails atomic.Int32
	fail := func(format string, args ...any) {
		if fails.Add(1) <= 40 {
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
				if !utf8.ValidString(got) {
					fail("invalid UTF-8\n in: %q\nout: %q", c.in, got)
				}
				for _, leak := range append(c.leaks[:len(c.leaks):len(c.leaks)], leaks...) {
					if strings.Contains(got, leak) {
						fail("leaked %q\n in: %q\nout: %q", leak, c.in, got)
					}
				}
				for _, keep := range c.keeps {
					if keep != "" && !strings.Contains(got, keep) {
						fail("lost %q\n in: %q\nout: %q", keep, c.in, got)
					}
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
