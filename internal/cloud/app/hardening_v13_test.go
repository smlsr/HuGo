package app

import (
	"bytes"
	"strings"
	"testing"
)

func TestBugbotV13QuoteScannerScrub(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		leaks []string
		keeps []string
	}{
		{"v13_1_ndjson_lines_scrubbed_structurally",
			"{\"api_key\":\"NdKeyTok\",\"m\":\"ok\"}\n{\"msg\":\"password=NdPwTok\"}\nplain token=NdPlainTok\n",
			[]string{"NdKeyTok", "NdPwTok", "NdPlainTok"},
			[]string{"{\"api_key\":\"[REDACTED]\",\"m\":\"ok\"}\n", "{\"msg\":\"password=REDACTED\"}\n", "plain token=REDACTED\n"}},
		{"v13_1_json_value_in_assignment_replaced_whole",
			`SECRET_JSON={"nested":"NestTok","arr":[1,"ArrTok"]} tail`,
			[]string{"NestTok", "ArrTok", "nested"}, []string{`SECRET_JSON=[REDACTED] tail`}},
		{"v13_1_json_value_skips_brackets_inside_its_strings",
			`SECRET_JSON={"a":"x}BraceTok"} tail`,
			[]string{"BraceTok"}, []string{`SECRET_JSON=[REDACTED] tail`}},
		{"v13_1_unclosed_quoted_value_stops_at_enclosing_close",
			`{"m":"password='UnclosedTok","n":"keep"`,
			[]string{"UnclosedTok"}, []string{`password='REDACTED","n":"keep"`}},
		{"v13_1_json_value_after_prefixed_log_label",
			`err: secret={"inner":"InTok"} more`,
			[]string{"InTok"}, []string{`err: secret=[REDACTED] more`}},
		{"v13_1_json_value_after_mid_line_colon_label",
			`decode failed: token: {"a":"MidLineJsonTok"} end`,
			[]string{"MidLineJsonTok"}, []string{`decode failed: token: [REDACTED] end`}},
		{"v13_1_json_value_bounded_by_enclosing_string",
			`{"m":"token: {\"a\":\"EncJsonTok\"} end","n":1`,
			[]string{"EncJsonTok"}, []string{`{"m":"token: [REDACTED] end","n":1`}},
		{"v13_1_json_value_after_secret_flag",
			`--api-key {"k":"FlagJsonTok"} --other; --client-secret ["FlagArrTok"]; --api-key [key] usage`,
			[]string{"FlagJsonTok", "FlagArrTok"}, []string{`--api-key [REDACTED] --other`, `--client-secret [REDACTED];`, `--api-key [key] usage`}},
		{"v13_1_doubly_escaped_quote_does_not_close_assignment",
			`{"m":"x password=\"a\\\"DeepAssignTok\" tail`,
			[]string{"DeepAssignTok"}, []string{`password=\"REDACTED\" tail`}},
		{"v13_1_doubly_escaped_quote_does_not_close_flag_gsm_or_fs_operand",
			`{"m":"--api-key \"a\\\"DeepFlagTok\" x gsm:\"a\\\"DeepGsmTok\" y open \"a\\\"DeepFsTok\": no such file`,
			[]string{"DeepFlagTok", "DeepGsmTok", "DeepFsTok"},
			[]string{`--api-key \"REDACTED\" x`, `gsm:REDACTED y`, `open \"[REDACTED]\": no such file`}},
		{"v13_1_escaped_backslash_before_closing_quote_closes_at_same_depth",
			`{"m":"password=\"ParityTok\\\\\" kept"`,
			[]string{"ParityTok"}, []string{`password=\"REDACTED\\\\\" kept"`}},
		{"v13_1_url_never_crosses_enclosing_string_after_prefix_text",
			`{"msg":"dial postgres://host","password":"UrlPwTok@corp"`,
			[]string{"UrlPwTok"}, []string{`"dial postgres://host","password":"REDACTED"`}},
		{"v13_1_url_in_escaped_string_bounded_by_its_escaped_close",
			`{"m":"{\"u\":\"dial redis://cache\",\"e\":\"ops@b.example\"}"`,
			nil, []string{`redis://cache\",\"e\":\"ops@b.example\"`}},
		{"v13_1_colon_inside_fs_operand_is_redacted_whole",
			`open hgs_part1:ColonPartTok: no such file or directory`,
			[]string{"hgs_part1", "ColonPartTok"}, []string{`open [REDACTED]: no such file or directory`}},
		{"v13_1_plain_fs_path_kept",
			`stat /tmp/x.txt: no such file or directory`,
			nil, []string{`stat /tmp/x.txt: no such file or directory`}},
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
		})
	}

	t.Run("v13_1_quote_depth_follows_backslash_parity", func(t *testing.T) {
		for run, want := range map[int]int{0: 0, 1: 1, 2: 0, 3: 2, 4: 0, 5: 1, 7: 3} {
			if got := quoteDepth(run); got != want {
				t.Errorf("quoteDepth(%d) = %d, want %d", run, got, want)
			}
		}
	})
}

func TestBugbotV13QuotedPEMStream(t *testing.T) {
	write := func(lines ...string) string {
		var out bytes.Buffer
		w := NewScrubWriter(&out)
		for _, l := range lines {
			_, _ = w.Write([]byte(l))
		}
		_ = w.Flush()
		return out.String()
	}

	t.Run("v13_1_multiline_key_inside_quotes_is_dropped_to_end", func(t *testing.T) {
		got := write("{\"key\":\"-----BEGIN PRIVATE KEY-----\n", "MIIEvQuotedLine1Tok\n", "QuotedLine2Tok\n", "-----END PRIVATE KEY-----\"}\n", "after\n")
		if strings.Contains(got, "QuotedLine") || got != "{\"key\":\"[REDACTED]\n\"}\nafter\n" {
			t.Errorf("stream = %q", got)
		}
	})

	t.Run("v13_1_last_base64_line_before_closing_quote_is_dropped", func(t *testing.T) {
		got := write("{\"k\":\"-----BEGIN PRIVATE KEY-----\n", "MIIBodyTok\n", "QuoteTailTok=\",\"n\":1}\n", "  next line\n")
		if strings.Contains(got, "BodyTok") || strings.Contains(got, "QuoteTailTok") || got != "{\"k\":\"[REDACTED]\n\",\"n\":1}\n  next line\n" {
			t.Errorf("stream = %q", got)
		}
	})

	t.Run("v13_1_pem_opens_block_only_when_its_string_stays_open", func(t *testing.T) {
		for line, want := range map[string]bool{
			"{\"k\":\"-----BEGIN PRIVATE KEY-----\n":            true,
			"{\"k\":\"-----BEGIN PRIVATE KEY-----\",\"n\":1}\n": false,
			"{\\\"k\\\":\\\"-----BEGIN PRIVATE KEY-----\n":      true,
			"-----BEGIN PRIVATE KEY-----\n":                     true,
		} {
			if got := pemOpensBlock(line); got != want {
				t.Errorf("pemOpensBlock(%q) = %v, want %v", line, got, want)
			}
		}
	})

	t.Run("v13_1_colon_operand_through_writer", func(t *testing.T) {
		if got := write("open hgs_a:WriterColonTok: no such file\n"); got != "open [REDACTED]: no such file\n" {
			t.Errorf("stream = %q", got)
		}
	})
}
