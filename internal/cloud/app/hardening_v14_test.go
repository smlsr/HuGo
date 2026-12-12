package app

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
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
		{"v14_14_bad_host_never_crosses_angle_closer", `<postgres://u:p@bad!host>;password=foo@bar.io next_ok`,
			[]string{"foo@", "bar.io"}, []string{`<postgres://[REDACTED]>;password=REDACTED next_ok`}},
		{"v14_14_bad_host_never_crosses_paren_closer", `(postgres://bad!host:5432)token=foo@bar.io next_ok`,
			[]string{"foo@", "bar.io"}, []string{`(postgres://[REDACTED])token=REDACTED next_ok`}},
		{"v14_14_bad_host_never_crosses_escaped_newline", `postgres://u:p@bad!host\npassword=foo@bar.io next_ok`,
			[]string{"foo@", "bar.io"}, []string{`postgres://[REDACTED]\npassword=REDACTED next_ok`}},
		{"v14_14_bracket_closer_glued_to_field_ends_url", `[postgres://db.internal]token=foo@bar.io next_ok`,
			[]string{"foo@", "bar.io"}, []string{`[postgres://db.internal]token=REDACTED next_ok`}},
		{"v14_14_bad_host_never_crosses_bracket_closer", `[postgres://u:p@bad!host]token=foo@bar.io next_ok`,
			[]string{"foo@", "bar.io"}, []string{`[postgres://[REDACTED]]token=REDACTED next_ok`}},
		{"v14_14_field_glued_to_angle_stop_ends_url", `postgres://u:p@db.internal<token=AngleTok@corp.io next_ok`,
			[]string{"AngleTok", "corp.io"}, []string{`postgres://u:REDACTED@db.internal<token=REDACTED next_ok`}},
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
		{"v14_16_value_at_ambiguous_closer_keeps_later_text", `url="https://x.io?secret=" next="secret_val"`,
			nil, []string{`url="https://x.io?secret="REDACTED"secret_val"`}},
		{"v14_16_value_at_ambiguous_closer_stops_before_next_secret", `url="https://x.io?secret=" token="TokVal" end`,
			[]string{"TokVal"}, []string{`url="https://x.io?REDACTED" token="REDACTED" end`}},
		{"v14_16_value_at_ambiguous_closer_without_url", `q="a?secret=" token="TokVal" end`,
			[]string{"TokVal"}, []string{`q="a?secret=" token="REDACTED" end`}},
		{"v14_16_escaped_quoted_query_value_left_whole", `see https://x.io/cb?token=\"EscTok Tail\" end`,
			[]string{"EscTok", "Tail"}, []string{`see https://x.io/cb?token=\"REDACTED\" end`}},
		{"v14_16_nested_escaped_quoted_query_value_left_whole", `x=\"https://x.io/cb?token=\"EscTok Tail\"\" end`,
			[]string{"EscTok", "Tail"}, []string{`x=\"https://x.io/cb?token=\"REDACTED\"\" end`}},
		{"v14_16_json_object_query_value_left_whole", `see https://x.io/cb?token={ "k": "JsonTok Tail" } end`,
			[]string{"JsonTok", "Tail"}, []string{`see https://x.io/cb?token=[REDACTED] end`}},
		{"v14_16_json_array_query_value_left_whole", `see https://x.io/cb?token=["ArrTok"] end`,
			[]string{"ArrTok"}, []string{`see https://x.io/cb?token=[REDACTED] end`}},
		{"v14_16_unescaped_json_value_ends_at_its_bracket", `msg="token={"k":"JsonA JsonB"}" end next="keep_me"`,
			[]string{"JsonA", "JsonB"}, []string{`msg="token=[REDACTED]" end next="keep_me"`}},
		{"v14_16_escaped_json_value_still_ends_at_string_closer", `msg="token={\"k\":\"JsonA JsonB\"} more" next="keep_me"`,
			[]string{"JsonA", "JsonB"}, []string{`msg="token=[REDACTED] more" next="keep_me"`}},
		{"v14_16_unclosed_json_value_ends_at_string_closer", `msg="token={unclosed" next="keep_me"`,
			[]string{"unclosed"}, []string{`msg="token=[REDACTED]" next="keep_me"`}},
		{"v14_16_unescaped_json_query_value_in_quoted_url", `x "postgres://db.internal/cb?token={"k":"JsonA JsonB"}" end next="keep_me"`,
			[]string{"JsonA", "JsonB"}, []string{`x "postgres://db.internal/cb?token=[REDACTED]" end next="keep_me"`}},
		{"v14_16_multi_part_password_never_split", `https://user:password=part1;part2@corp.io`,
			[]string{"part1", "part2"}, []string{`https://user:REDACTED@corp.io`}},
		{"v14_16_key_in_password_with_tail_never_split", `https://user:pass;token=;TailTok@corp.io`,
			[]string{"pass", "TailTok", "corp.io"}, []string{`https://[REDACTED]`}},
		{"v14_16_key_in_password_with_parts_never_split", `https://user:pass;token=CredA;CredB@corp.io/x next_ok`,
			[]string{"pass", "CredA", "CredB", "corp.io"}, []string{`https://[REDACTED] next_ok`}},
		{"v14_16_single_quoted_key_after_host_is_a_field", `https://u:p@h.io,'secret': ValTok end`,
			[]string{"ValTok"}, []string{`https://u:REDACTED@h.io,'secret': REDACTED end`}},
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
		{"v14_17_bracket_balancing_in_later_string_redacts_both_readings", `msg="token=[unclosed" a="b" password="s]ecretTail" end`,
			[]string{"unclosed", "ecretTail"}, []string{`msg="token=[REDACTED]" end`}},
		{"v14_17_brace_balancing_in_later_string_redacts_both_readings", `msg="token={unclosed" a="b" password="s}ecretTail" end`,
			[]string{"unclosed", "ecretTail"}, []string{`msg="token=[REDACTED]" end`}},
		{"v14_17_bracket_balancing_past_escaped_closer_redacts_both_readings", `msg=\"token=[unclosed\" a=\"b\" password=\"s]ecretTail\" end`,
			[]string{"unclosed", "ecretTail"}, []string{`msg=\"token=[REDACTED]\" end`}},
		{"v14_17_value_after_unmatched_quote_starting_with_space", `err: "detail api_key=" Sec Tok" end`,
			[]string{"Sec", "Tok"}, []string{`err: "detail api_key="REDACTED" end`}},
		{"v14_17_value_after_unmatched_quote_starting_with_comma", `err: "detail api_key=",SecTok" end`,
			[]string{"SecTok"}, []string{`err: "detail api_key="REDACTED" end`}},
		{"v14_17_closer_before_unlisted_delimiter_keeps_next_key", `x="api_key="|token="TokVal" end`,
			[]string{"TokVal"}, []string{`token="REDACTED" end`}},
		{"v14_17_closer_before_backslash_escape_keeps_next_key", `x="api_key="\ntoken="TokVal" end`,
			[]string{"TokVal"}, []string{`token="REDACTED" end`}},
		{"v14_17_escaped_closer_before_delimiter_keeps_next_key", `x=\"api_key=\"|token=\"TokVal\" end`,
			[]string{"TokVal"}, []string{`token=\"REDACTED\" end`}},
		{"v14_17_cut_authority_checked_before_peeling_bang", `postgres://admin:1234!,api_key="x@corp.io" end`,
			[]string{"1234", "corp.io"}, []string{`postgres://[REDACTED]!,api_key="REDACTED" end`}},
		{"v14_17_cut_authority_checked_before_peeling_colon", `postgres://admin:1234:,api_key="x@corp.io" end`,
			[]string{"1234", "corp.io"}, []string{`postgres://[REDACTED]:,api_key="REDACTED" end`}},
		{"v14_17_cut_authority_checked_before_peeling_dot", `postgres://admin:1234.,api_key="x@corp.io" end`,
			[]string{"1234", "corp.io"}, []string{`postgres://[REDACTED].,api_key="REDACTED" end`}},
		{"v14_17_cut_keeps_ambiguity_of_earlier_stop", `postgres://u@a"x@corp.io\\napi_key=\"s t\" end`,
			[]string{"corp.io", "s t"}, []string{`postgres://[REDACTED]\\napi_key=\"REDACTED\" end`}},
		{"v14_17_spaced_key_after_separator_left_to_field", `https://h.io/path,password = SecretVal end`,
			[]string{"SecretVal"}, []string{`https://h.io/path,password = REDACTED end`}},
		{"v14_17_spaced_query_key_left_to_field", `https://h.io/cb?q=1&token = SecretVal end`,
			[]string{"SecretVal"}, []string{`&token = REDACTED end`}},
		{"v14_17_spaced_quoted_key_left_to_field", `https://u:p@h.io/x,"password" = SecretVal end`,
			[]string{"SecretVal"}, []string{`https://u:REDACTED@h.io/x,"password" = REDACTED end`}},
		{"v14_17_secret_flag_after_separator_left_to_flag", `https://h.io/x,--api-key SecretVal end`,
			[]string{"SecretVal"}, []string{`https://h.io/x,--api-key REDACTED end`}},
		{"v14_17_backslash_before_key_not_n_r_t", `postgres://u:p;\password:Sec@corp.io end`,
			[]string{"Sec@", "corp.io"}, []string{`postgres://[REDACTED];\password:REDACTED end`}},
		{"v14_17_literal_backslashes_before_t_key", `postgres://u:p;\\token:Sec@corp.io end`,
			[]string{"Sec@", "corp.io"}, []string{`postgres://[REDACTED];\\token:REDACTED end`}},
		{"v14_17_literal_backslashes_before_n_key", `postgres://u:p;\\\\napi_key:Sec@corp.io end`,
			[]string{"Sec@", "corp.io"}, []string{`postgres://[REDACTED];\\\\napi_key:REDACTED end`}},
		{"v14_17_escape_letter_starts_key_at_depth1", `\"postgres://u:p;\\token:Sec@corp.io\" end`,
			[]string{"Sec@", "corp.io"}, []string{`\"postgres://[REDACTED];\\token:REDACTED\" end`}},
		{"v14_17_key_past_escape_letter", `postgres://u:p;\npassword:Sec@corp.io end`,
			[]string{"Sec@", "corp.io"}, []string{`postgres://[REDACTED];\npassword:REDACTED end`}},
		{"v14_17_key_past_escape_letter_at_depth1", `\"postgres://u:p;\\npassword:Sec@corp.io\" end`,
			[]string{"Sec@", "corp.io"}, []string{`\"postgres://[REDACTED];\\npassword:REDACTED\" end`}},
		{"v14_17_flag_past_literal_backslashes", `postgres://u:p;\\n--api-key=Sec@corp.io end`,
			[]string{"Sec@", "corp.io"}, []string{`postgres://[REDACTED];\\n--api-key=REDACTED end`}},
		{"v14_17_deeper_run_before_key_at_depth1", `\"postgres://u:p;\\\\npassword:Sec@corp.io\" end`,
			[]string{"Sec@", "corp.io"}, []string{`\"postgres://[REDACTED];\\\\npassword:REDACTED\" end`}},
		{"v14_17_quoted_key_past_literal_escape_letter", `<postgres://u:p,\\n"password":"Sec@corp.io"> end`,
			[]string{"Sec@", "corp.io"}, []string{`<postgres://[REDACTED],\\n"password":"REDACTED"> end`}},
		{"v14_17_closer_without_own_closer_redacts_to_line_end", `x="token=" --api-key SecretVal end`,
			[]string{"SecretVal"}, []string{`x="token="REDACTED`}},
		{"v14_17_unmatched_url_quote_never_poisons_field", `'https://u:pa"ss@h.io/cb?token=" Sec Tail"' end`,
			[]string{"Sec", "Tail"}, []string{`'https://u:REDACTED@h.io/cb?token="REDACTED"' end`}},
		{"v14_17_unmatched_url_quote_never_poisons_comma_value", `'https://u:pa"ss@h.io/cb?token=",Sec Tail"' end`,
			[]string{"Sec", "Tail"}, []string{`'https://u:REDACTED@h.io/cb?token="REDACTED"' end`}},
		{"v14_18_empty_value_at_line_end_in_open_string", `"api_key=`, nil, []string{`"api_key=`}},
		{"v14_18_empty_value_at_input_end_after_quote", `x="token=`, nil, []string{`x="token=`}},
		{"v14_18_flag_value_at_input_end_in_open_string", `"--api-key `, nil, []string{`"--api-key `}},
		{"v14_18_empty_value_at_line_end_before_newline", "x=\"token=\nnext", nil, []string{"x=\"token=\nnext"}},
		{"v14_18_gsm_at_input_end_in_open_string", `msg="gsm:`, nil, []string{`msg="gsm:REDACTED`}},
		{"v14_18_inner_error_label_stays_in_value", `x="api_key="Sec1 my-token: Sec2" end`,
			[]string{"Sec1", "Sec2"}, []string{`x="api_key="REDACTED" end`}},
		{"v14_18_inner_flag_placeholder_stays_in_value", `x="api_key="Sec1 --token value Sec2" end`,
			[]string{"Sec1", "Sec2"}, []string{`x="api_key="REDACTED" end`}},
		{"v14_18_inner_field_ending_before_closer_stays_in_value", `x="api_key="Sec1 token=Sec2 Sec3" end`,
			[]string{"Sec1", "Sec2", "Sec3"}, []string{`x="api_key="REDACTED" end`}},
		{"v14_18_escaped_closer_value_starts_after_whole_quote", `x=\"api_key=\"token=Sec Tail\" end`,
			[]string{"Sec", "Tail"}, []string{`x=\"api_key=\"REDACTED\" end`}},
		{"v14_18_field_glued_to_value_quote_is_scrubbed_alone", `x=\"token=\"token=\"Sec\" end`,
			[]string{"Sec"}, []string{`x=\"token=\"token=\"REDACTED\" end`}},
		{"v14_18_gsm_never_takes_enclosing_closer", `msg="gsm:" next="a b" token="Sec Tail" end`,
			[]string{"Sec", "Tail"}, []string{`msg="gsm:REDACTED" next="a b" token="REDACTED" end`}},
		{"v14_18_gsm_never_takes_enclosing_closer_before_field", `msg="gsm:" token="Sec Tail" end`,
			[]string{"Sec", "Tail"}, []string{`msg="gsm:REDACTED" token="REDACTED" end`}},
		{"v14_18_unescaped_json_with_text_before_closer", `msg="token={"k":"JsonA JsonB"} end" next="keep_me"`,
			[]string{"JsonA", "JsonB"}, []string{`msg="token=[REDACTED]" next="keep_me"`}},
		{"v14_18_unescaped_array_with_text_before_closer", `msg="token=[ "JsonA JsonB" ] tail" next="keep_me"`,
			[]string{"JsonA", "JsonB"}, []string{`msg="token=[REDACTED]" next="keep_me"`}},
		{"v14_18_peeled_url_quote_pairs_with_field", `'https://h.io/a",token="Sec Tail@c.io"' end`,
			[]string{"Sec", "Tail"}, []string{`'https://h.io/a",token="REDACTED"' end`}},
		{"v14_18_quote_left_by_url_cut_pairs_with_field", `dial https://u",token="SecTail@h.io end`,
			[]string{"SecTail"}, []string{`dial https://u",token="REDACTED`}},
		{"v14_18_quote_replaced_with_url_pairs_with_nothing", `dial https://u:p"x@h.io,token="Sec@h.io end`,
			[]string{"Sec"}, []string{`dial https://[REDACTED],token="REDACTED`}},
		{"v14_18_url_closer_never_quotes_key", `"https://x.io?x=token"=1`,
			nil, []string{`"https://x.io?REDACTED"=1`}},
		{"v14_18_url_closer_never_quotes_label_key", `"https://x.io/secret": ok`,
			nil, []string{`"https://x.io/secret": ok`}},
		{"v14_18_flag_dashes_inside_word_stay_in_url", `https://x.io?q=my--token next`,
			nil, []string{`https://x.io?REDACTED next`}},
		{"v14_18_flag_placeholder_stays_in_url", `https://h.io/x,--api-key value end`,
			nil, []string{`https://h.io/REDACTED value end`}},
		{"v14_18_later_stop_before_at_checks_field", `postgres://u:p\nq\n,password:Sec@corp.io end`,
			[]string{"Sec", "corp.io"}, []string{`postgres://[REDACTED]\n,password:REDACTED end`}},
		{"v14_18_later_separator_before_at_checks_field", `postgres://u@a\nb;token:Sec@corp.io end`,
			[]string{"Sec", "corp.io"}, []string{`postgres://[REDACTED];token:REDACTED end`}},
		{"v14_18_first_ambiguous_stop_marks_cut_url", `dial https://u:pw"@PwTail.iotoken="x@h.io end`,
			[]string{"PwTail"}, []string{`dial https://[REDACTED].iotoken="REDACTED`}},
		{"v14_18_key_at_escape_letter_of_stop", `\"https://u:p\\token=sec@host/x\" end`,
			[]string{"sec", "host"}, []string{`\"https://[REDACTED]\\token=REDACTED\" end`}},
		{"v14_19_whole_value_stops_before_later_key", `msg="token={"k":"v"} token="Sec" end"`,
			[]string{"Sec"}, []string{`msg="token=[REDACTED] token="REDACTED" end"`}},
		{"v14_19_whole_value_stops_before_later_flag", `msg="token={"k":"v"} --api-key "Sec" end"`,
			[]string{"Sec"}, []string{`msg="token=[REDACTED] --api-key "REDACTED" end"`}},
		{"v14_19_whole_value_stops_before_later_fs_op", `msg="token={"k":"v"} open "sk_live_abcdefgh1234": denied"`,
			[]string{"sk_live"}, []string{`msg="token=[REDACTED] open "[REDACTED]": denied"`}},
		{"v14_19_inner_single_quoted_value_ends_before_field_past_its_quote", `x="api_key="token='Sec1 secret='Sec2" end`,
			[]string{"Sec1", "Sec2"}, []string{`x="api_key="REDACTED secret='REDACTED`}},
		{"v14_19_fs_operand_after_unmatched_quote", `"err open "sk_live_abcdefgh1234": denied`,
			[]string{"sk_live"}, []string{`"err open "[REDACTED]": denied`}},
		{"v14_19_unclosed_value_after_unmatched_quote", `"unclosed api_key="Secret`,
			[]string{"Secret"}, []string{`"unclosed api_key="REDACTED`}},
		{"v14_19_unclosed_value_stops_at_shallower_closer", `dial "https://\"token=\" SecTail" end`,
			[]string{"SecTail"}, []string{`dial "https://[REDACTED]\"token=\"REDACTED" end`}},
		{"v14_19_gsm_quoted_ref_at_enclosing_closer", `"err gsm:"projects/p/secrets/s"`,
			[]string{"projects/p"}, []string{`"err gsm:"REDACTED"`}},
		{"v14_19_gsm_quoted_ref_keeps_line_pairing", `msg="gsm:"projects/p/secrets/s" next="a"`,
			[]string{"projects/p"}, []string{`msg="gsm:"REDACTED" next="a"`}},
		{"v14_19_gsm_ref_body_stops_before_key", `"gsm:"token="Sec end`,
			[]string{"Sec"}, []string{`"gsm:REDACTED"token="REDACTED`}},
		{"v14_19_field_after_escaped_quote_stop", `see https://u:p\"\\token=Sec@corp.io end`,
			[]string{"Sec", "corp.io"}, []string{`see https://[REDACTED]\"\\token=REDACTED end`}},
		{"v14_19_quote_before_cut_pairs_with_json_value", `dial "https://\"token={\"Sec end`,
			[]string{"Sec"}, []string{`dial "https://[REDACTED] end`}},
		{"v14_19_quote_peeled_from_cut_pairs_with_json_value", `dial 'https://",token={" end`,
			nil, []string{`dial 'https://[REDACTED] end`}},
		{"v14_19_flag_value_ignores_replaced_url_quote", `dial 'https://u:p\",--api-key \"" end`,
			nil, []string{`dial 'https://[REDACTED],--api-key \"REDACTED" end`}},
		{"v14_19_flag_after_escape_letter_cuts_url", `https://h.io/x\\n--api-key Sec end`,
			[]string{"Sec"}, []string{`https://h.io/REDACTED--api-key REDACTED end`}},
		{"v14_19_flag_after_tab_escape_cuts_url", `https://u:p@h.io/x\\t--api-key Sec end`,
			[]string{"Sec"}, []string{`https://u:REDACTED@h.io/REDACTED--api-key REDACTED end`}},
		{"v14_20_quoted_value_keeps_separator_before_fs_op", `err api_key="x,open "sk_live_abcdefgh1234": err`,
			[]string{"sk_live"}, []string{`err api_key="REDACTED,open "[REDACTED]": err`}},
		{"v14_20_escaped_value_keeps_separator_before_fs_op", `"err api_key=\"x,open \"sk_live_abcdefgh1234\": err"`,
			[]string{"sk_live"}, []string{`"err api_key=\"REDACTED,open \"[REDACTED]\": err"`}},
		{"v14_20_escaped_value_keeps_space_before_fs_op", `"err api_key=\"x stat \"sk_live_abcdefgh1234\": err"`,
			[]string{"sk_live"}, []string{`"err api_key=\"REDACTED stat \"[REDACTED]\": err"`}},
		{"v14_20_whole_value_keeps_separator_before_fs_op", `msg="token={"k":"v w"},open "sk_live_abcdefgh1234": err"`,
			[]string{"sk_live"}, []string{`msg="token=[REDACTED],open "[REDACTED]": err"`}},
		{"v14_20_gsm_closer_keeps_separator_before_fs_op", `"msg=gsm:",open "sk_live_abcdefgh1234": err`,
			[]string{"sk_live"}, []string{`"msg=gsm:REDACTED",open "[REDACTED]": err`}},
		{"v14_20_gsm_closer_stops_before_bearer", `"msg=gsm:",Bearer eyJSecTok end`,
			[]string{"eyJSecTok"}, []string{`"msg=gsm:REDACTED",Bearer REDACTED end`}},
		{"v14_20_gsm_closer_keeps_separator_before_key", `"msg=gsm:",token="SecTok end`,
			[]string{"SecTok"}, []string{`"msg=gsm:REDACTED",token="REDACTED`}},
		{"v14_20_value_stops_before_gsm_ref", `"msg=gsm:",gsm:'projects/p/secrets/a SecRef' end`,
			[]string{"SecRef"}, []string{`"msg=gsm:REDACTED",gsm:REDACTED end`}},
		{"v14_20_value_stops_before_quoted_gsm_ref", `"msg=gsm:",gsm:"projects/p/secrets/a SecRef"`,
			[]string{"SecRef"}, []string{`"msg=gsm:REDACTED",gsm:REDACTED`}},
		{"v14_20_separator_kept_only_before_word_field", `x="api_key="a,--password "SecPw" end`,
			[]string{"SecPw"}, []string{`x="api_key="REDACTED--password "REDACTED" end`}},
		{"v14_20_field_glued_to_text_keeps_quoted_value", `dial open 'Sec1u:ptoken=' end`,
			[]string{"Sec1"}, []string{`dial open [REDACTED]:ptoken='REDACTED`}},
		{"v14_20_field_at_quote_leaves_value_empty", `err api_key="open "sk_live_abcdefgh1234": err`,
			[]string{"sk_live"}, []string{`err api_key="open "[REDACTED]": err`}},
		{"v14_20_safe_path_hides_no_key", `x="api_key="open /tmp/token: "SecTok end" end`,
			[]string{"SecTok"}, []string{`x="api_key="REDACTED/token: "REDACTED" end`}},
		{"v14_20_flag_value_hides_no_earlier_key", `x="api_key="--password a,token="SecTok end" end`,
			[]string{"SecTok"}, []string{`x="api_key="REDACTED,token="REDACTED" end`}},
		{"v14_20_flag_value_hides_no_earlier_quoted_key", `x="api_key="--token 'a secret='Sec2 c" end`,
			[]string{"Sec2"}, []string{`x="api_key="REDACTED secret='REDACTED`}},
		{"v14_20_inner_value_hides_fields_of_its_own_pass", `x="api_key="token=a/secret='Sec2 c" end`,
			[]string{"Sec2"}, []string{`x="api_key="REDACTED" end`}},
		{"v14_20_gsm_quoted_ref_runs_to_its_closer", `"err gsm:"projects/p/secrets/my SecRef""`,
			[]string{"SecRef"}, []string{`"err gsm:"REDACTED""`}},
		{"v14_20_gsm_quoted_ref_keeps_later_pairing", `"err gsm:"projects/p/secrets/my SecRef" next="a b"`,
			[]string{"SecRef"}, []string{`"err gsm:"REDACTED" next="a b"`}},
		{"v14_20_gsm_escaped_ref_runs_to_its_closer", `"err gsm:\"projects/p/secrets/my SecRef\""`,
			[]string{"SecRef"}, []string{`"err gsm:REDACTED"`}},
		{"v14_21_AC1_closer_at_line_end_opens_no_field", `err token="my_secret_key="`,
			[]string{"my_secret"}, []string{`err token="REDACTED"`}},
		{"v14_21_AC1_empty_value_opens_no_field", `err password="my_secret_key=""`,
			[]string{"my_secret"}, []string{`err password="REDACTED""`}},
		{"v14_21_AC1_safe_path_opens_no_fs_op", `err token="a open "/tmp/x": e`,
			nil, []string{`err token="REDACTED"/tmp/x": e`}},
		{"v14_21_AC1_operand_without_colon_opens_no_fs_op", `err token="a open "x y" e`,
			nil, []string{`err token="REDACTED"x y" e`}},
		{"v14_21_AC1_single_quote_opens_no_fs_op", `err token='a open 'x y': e`,
			nil, []string{`err token='REDACTED'x y': e`}},
		{"v14_21_AC2_safe_operand_hides_no_inner_fs_op", `x="api_key="open /a/open "SecOp tail": e" end`,
			[]string{"SecOp"}, []string{`"[REDACTED]": e" end`}},
		{"v14_21_AC1_field_after_colon", `err password="x:token="SecTok tail": err`,
			[]string{"SecTok"}, []string{`err password="REDACTED:token="REDACTED": err`}},
		{"v14_21_AC1_field_after_escaped_newline", `err password="x\ntoken="SecTok tail": err`,
			[]string{"SecTok"}, []string{`err password="REDACTED\ntoken="REDACTED": err`}},
		{"v14_21_AC1_flag_glued_to_text", `err password="x--token "SecTok tail": err`,
			[]string{"SecTok"}, []string{`err password="REDACTED--token "REDACTED": err`}},
		{"v14_21_AC1_key_after_letter_is_no_field", `err password="xémy_secret_key=": e`,
			[]string{"my_secret"}, []string{`err password="REDACTED": e`}},
		{"v14_21_AC1_cut_keeps_multibyte_separator", `x="token="éopen "sk_live_abcdefgh1234": e`,
			[]string{"sk_live"}, []string{`x="token="éopen "[REDACTED]": e`}},
		{"v14_21_AC2_flag_hides_no_key_inside_its_match", `x="api_key="--token = "SecTok end" end`,
			[]string{"SecTok"}, []string{`x="api_key="REDACTED-token = "REDACTED" end`}},
		{"v14_21_AC2_key_value_read_after_gsm_ref", `"err gsm:"token='gsm:'a b' " SecTail end`,
			[]string{"SecTail"}, []string{`"err gsm:REDACTED"token='REDACTED`}},
		{"v14_21_AC3_gsm_ref_keeps_unpaired_deeper_quote", `"err gsm:"a\"b" token=\"SecTok tail\" c" end`,
			[]string{"SecTok"}, []string{`"err gsm:"REDACTED\"" token=\"REDACTED\" c" end`}},
		{"v14_21_AC3_gsm_ref_keeps_each_unpaired_depth", `"err gsm:"a\"b\\\"c" token=\"SecTok tail\" c\\\" d" end`,
			[]string{"SecTok"}, []string{`"err gsm:"REDACTED\"\\\"" token=\"REDACTED\" c\\\" d" end`}},
		{"v14_21_AC3_cut_keeps_escaped_quote_whole", `"err gsm:"token=\"\"token=" end`,
			nil, []string{`"err gsm:"REDACTED\"\"token="REDACTED`}},
		{"v14_22_AC1_value_cut_to_empty_opens_no_field", `err password="SecPwtoken="token=" end`,
			[]string{"SecPw"}, []string{`err password="REDACTED"token="REDACTED`}},
		{"v14_22_AC1_flag_value_cut_to_empty_opens_no_field", `err password="SecPw--token "token=" end`,
			[]string{"SecPw"}, []string{`err password="REDACTED"token="REDACTED`}},
		{"v14_22_AC1_value_closed_by_shallower_quote_opens_no_field", `msg="password=\"SecPwtoken=\"" end`,
			[]string{"SecPw"}, []string{`msg="password=\"REDACTED\"" end`}},
		{"v14_22_AC1_empty_gsm_value_opens_no_field", `gsm:"SecG gsm:"token=" end`,
			[]string{"SecG"}, []string{`gsm:REDACTEDtoken="REDACTED`}},
		{"v14_22_AC2_operand_before_url_colon_opens_no_fs_op", `err password="SecPw open "a":/b end`,
			[]string{"SecPw", "open"}, []string{`err password="REDACTED"a":/b end`}},
		{"v14_22_AC4_gsm_ref_after_contained_ref_is_found", `"err gsm:"gsm:(a)gsm:"SecGsm b end`,
			[]string{"SecGsm"}, []string{`"err gsm:"REDACTED)gsm:REDACTED`}},
		{"v14_22_AC5_gsm_ref_keeps_quote_closing_outer_string", `msg=\"gsm:",\"SecG\"" end`,
			[]string{"SecG"}, []string{`msg=\"gsm:"REDACTED\"\"" end`}},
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
		for ci, cred := range creds {
			for hi, host := range hosts {
				for _, nb := range neighbors {
					url := "postgres://" + cred + host
					keep := ""
					if ci <= 2 && hi <= 3 {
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

// TestURLHandoffCartesianProduct crosses the seams where a URL hands text to
// the assignment scrubber: a secret query or path field whose value is empty,
// quoted, escape-quoted or JSON and runs past the URL's container; a field
// with a quoted key after the host; a key inside a multi-part password; and a
// later attribute after a URL whose last value is empty. Every wrapper and
// placement is tried. The trailing attribute's plain value survives (a
// single-quoted empty value is the exception: only double-quoted strings
// are tracked, so its closing quote opens a value, as it does without a
// URL; an empty value at a double-quoted string's closer opens a value that
// ends before the next secret field, so the "next=" key may go), a clean URL
// keeps its host unless its wrapper closer is glued to more URL text or the
// field after it has no '@' to end the authority.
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
		for ci, cred := range creds {
			// An unescaped '"' in a double-quoted URL closes its container,
			// so the rest is not URL text (v14_6_closing_quote_stops_before_later_at).
			if strings.Contains(cred, `"`) && strings.Contains(w[0], `"`) {
				continue
			}
			for hi, host := range hosts {
				for _, sfx := range suffixes {
					url := "postgres://" + cred + host
					var keeps []string
					if w[1] != `'` || !strings.HasSuffix(sfx, "=") {
						keeps = append(keeps, `keep_me"`)
					}
					glued := w[1] == ")" && strings.IndexByte(" ,&", sfx[0]) < 0
					if ci <= 1 && hi <= 2 && !glued && !strings.HasPrefix(sfx, ";token:") {
						keeps = append(keeps, "postgres://"+strings.Replace(cred, "CRED_SECRET", "REDACTED", 1)+host)
					}
					combos = append(combos, urlCombo{in: "dial " + w[0] + url + w[1] + sfx + " end" + trailer, keeps: keeps})
					if w[1] != "" {
						combos = append(combos, urlCombo{in: "dial " + w[0] + url + sfx + w[1] + " end" + trailer, keeps: keeps[:min(len(keeps), 1)]})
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

// TestURLFieldCutCartesianProduct cuts URLs before a neighbouring field whose
// value holds the URL's '@', after every authority shape: one that only
// looks complete once its trailing punctuation is peeled, userinfo that ran
// past a stop, unfinished userinfo and clean hosts. The field follows every
// separator and escape, with keys behind backslash runs of every parity,
// quoted keys and flags. No part of the field's value may show, and when
// the field shares the URL's container, so the URL is cut before it, nothing
// before the cut that is not a complete authority may either. A raw "\\n"
// separates only at escape depth 1; at depth 0 it is literal userinfo.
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
					// A quote in the field closes a quoted wrapper before the field.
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

// TestValueBoundQuotePairing crosses the two ways a value can meet the
// string that encloses its key: an unclosed {...} or [...] value whose
// string closes before a later quoted secret holding a closing bracket, and
// a quote at the value's start that the pairing of the line cannot tell
// from that string's closer, followed by any delimiter, by a later secret
// field, or by text inside the value that looks like a field the scrubbers
// leave alone or that ends early. Neither may show any part of a secret
// value, at escape depths 0 to 2, and no prefix of any line may panic.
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

// TestGSMRefQuotePairing checks AC3 on every combination: replacing the
// gsm: references leaves the double quotes of the rest of the line paired as
// before, so the scrubbers after scrubGSM read the same strings.
func TestGSMRefQuotePairing(t *testing.T) {
	pres := []string{`"err gsm:"`, `x="gsm:"`, `msg=\"gsm:\"`, `"a \"b gsm:"`, `"err gsm:\"`}
	parts := []string{`a`, `\"`, `\\\"`, `"`, ` `, `token=`, `\"token=`, `SEC`, `,`, `\\"`}
	sufs := []string{`"`, `" end`, `\"" end`, ` x\" y"`, `" a=\"b\"`}
	n, fails := 0, 0
	var gen func(body string, depth int)
	gen = func(body string, depth int) {
		for _, pre := range pres {
			for _, suf := range sufs {
				in := pre + body + suf
				n++
				d0, open0 := enclosingString(in, 0, len(in), textSpan{})
				out := scrubGSM(in)
				if d1, open1 := enclosingString(out, 0, len(out), textSpan{}); d1 != d0 || open1 != open0 {
					if fails++; fails <= 20 {
						t.Errorf("pairing changed: (%d, %v) -> (%d, %v)\n in: %q\nout: %q", d0, open0, d1, open1, in, out)
					}
				}
			}
		}
		if depth > 0 {
			for _, p := range parts {
				gen(body+p, depth-1)
			}
		}
	}
	gen("", 3)
	if fails > 20 {
		t.Errorf("%d of %d combinations changed the pairing", fails, n)
	}
}

// TestGSMRefQuoteStack checks AC3 to AC5 on every combination of open
// strings before a gsm: reference whose quote closes the enclosing string
// and quotes in its value, at escape depths 0 to 4: the replacement adds only
// quotes after REDACTED and leaves the line's stack of open strings as the
// original text does, and the copy that nextSecretField reads (gsmShadow)
// holds the quotes that scrubGSM writes.
func TestGSMRefQuoteStack(t *testing.T) {
	quote := func(d int) string { return strings.Repeat(`\`, 1<<d-1) + `"` }
	seqs := []string{""}
	for n := 0; n < 3; n++ {
		for _, seq := range seqs {
			if strings.Count(seq, `"`) == n {
				for d := 0; d <= 4; d++ {
					seqs = append(seqs, seq+quote(d)+"a")
				}
			}
		}
	}
	quotes := func(s string) []int {
		var depths []int
		for i := 0; ; {
			tok, ok := nextQuote(s, i, len(s), '"')
			if !ok {
				return depths
			}
			depths, i = append(depths, tok.depth), tok.end
		}
	}
	n, fails := 0, 0
	fail := func(format string, args ...any) {
		if fails++; fails <= 20 {
			t.Errorf(format, args...)
		}
	}
	for _, pre := range seqs {
		for d := 0; d <= 4; d++ {
			for _, body := range seqs {
				for _, closer := range []string{"", quote(d)} {
					in := "x" + pre + " gsm:" + quote(d) + "b" + body + closer + " end"
					at := strings.Index(in, "gsm:")
					tok, _ := quoteTokenAt(in, at+len("gsm:"), len(in))
					if !closesEnclosing(in, at, tok) {
						continue
					}
					n++
					end, repl := gsmRef(in, at, at+len("gsm:"))
					if _, kept, _ := strings.Cut(repl, redacted); strings.Trim(kept, `\"`) != "" {
						fail("kept text after REDACTED: %q\n in: %q", repl, in)
					}
					if got, want := quoteStack(in[:at]+repl, 0, at+len(repl), nil), quoteStack(in, 0, end, nil); !slices.Equal(got, want) {
						fail("open strings %v, want %v\n in: %q\nrepl: %q", got, want, in, repl)
					}
					out := scrubGSM(in)
					if shadow, field := gsmShadow(in, 0, len(in), textSpan{}); field == len(in) && !slices.Equal(quotes(shadow), quotes(out)) {
						fail("shadow quotes %v, scrubGSM %v\n in: %q\nshadow: %q\nout: %q", quotes(shadow), quotes(out), in, shadow, out)
					}
				}
			}
		}
	}
	if n < 10000 || fails > 20 {
		t.Errorf("%d of %d combinations failed", fails, n)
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
