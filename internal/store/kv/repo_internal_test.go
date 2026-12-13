package kv

import "testing"

func TestJSONSemanticallyEqual_NumbersAndTrailingTokens(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{"reordered_object", `{"b":1,"a":2}`, `{"a": 2, "b": 1}`, true},
		{"sci_vs_int", `{"n":1e2}`, `{"n":100}`, true},
		{"float_vs_int", `{"n":1.0}`, `{"n":1}`, true},
		{"neg_zero_vs_zero", `{"n":-0}`, `{"n":0}`, true},
		{"neg_zero_decimal", `{"n":-0.0}`, `{"n":0.00}`, true},
		{"nested_numbers", `[1e2, {"x": 1.0, "y": -0}]`, `[100, {"y": 0, "x": 1}]`, true},
		{"large_int_equal", `{"id":9007199254740993}`, `{"id":9007199254740993.0}`, true},
		{"large_int_distinct_beyond_float64", `{"id":9007199254740993}`, `{"id":9007199254740992}`, false},
		{"uint64_max_equal", `{"id":18446744073709551615}`, `{"id":18446744073709551615}`, true},
		{"huge_exponent_equal", `{"n":1e5000}`, `{"n":1.0e5000}`, true},
		{"huge_exponent_unequal", `{"n":1e5000}`, `{"n":2e5000}`, false},
		{"trailing_token_in_a", `{"a":1} trailing`, `{"a":1}`, false},
		{"trailing_token_in_b", `{"a":1}`, `{"a":1} 2`, false},
		{"trailing_tokens_in_both", `{"a":1} 2`, `{"a":1} 2`, false},
		{"different_types_num_vs_str", `{"a":1}`, `{"a":"1"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := jsonSemanticallyEqual([]byte(tc.a), []byte(tc.b)); got != tc.want {
				t.Fatalf("jsonSemanticallyEqual(%s, %s) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}
