package main

import (
	"strings"
	"testing"
)

func TestDartFromJSONExprTypedArraysAvoidUncheckedCasts(t *testing.T) {
	cases := []struct {
		name     string
		prop     propSpec
		wantType string
		wantExpr string
	}{
		{
			name: "required_int_list",
			prop: propSpec{
				JSONName: "counts",
				Required: true,
				Schema:   &schema{Type: "array", Items: &schema{Type: "integer"}},
			},
			wantType: "List<int>",
			wantExpr: "_reqIntList(json, 'counts')",
		},
		{
			name: "optional_double_list",
			prop: propSpec{
				JSONName: "scores",
				Required: false,
				Schema:   &schema{Type: "array", Items: &schema{Type: "number"}},
			},
			wantType: "List<double>?",
			wantExpr: "_optDoubleList(json, 'scores')",
		},
		{
			name: "required_bool_list",
			prop: propSpec{
				JSONName: "flags",
				Required: true,
				Schema:   &schema{Type: "array", Items: &schema{Type: "boolean"}},
			},
			wantType: "List<bool>",
			wantExpr: "_reqBoolList(json, 'flags')",
		},
		{
			name: "required_obj_map_list",
			prop: propSpec{
				JSONName: "items",
				Required: true,
				Schema:   &schema{Type: "array", Items: &schema{Type: "object"}},
			},
			wantType: "List<Map<String, Object?>>",
			wantExpr: "_reqObjMapList(json, 'items')",
		},
		{
			name: "optional_string_map_list",
			prop: propSpec{
				JSONName: "labels",
				Required: false,
				Schema: &schema{
					Type: "array",
					Items: &schema{
						Type:                 "object",
						AdditionalProperties: map[string]any{"type": "string"},
					},
				},
			},
			wantType: "List<Map<String, String>>?",
			wantExpr: "_optStringMapList(json, 'labels')",
		},
		{
			name: "untyped_fallback_list",
			prop: propSpec{
				JSONName: "raw",
				Required: true,
				Schema:   &schema{Type: "array"},
			},
			wantType: "List<Object?>",
			wantExpr: "_reqList(json, 'raw')",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotType := dartTypeFor(tc.prop.Schema, tc.prop.Required)
			if gotType != tc.wantType {
				t.Errorf("dartTypeFor() = %q, want %q", gotType, tc.wantType)
			}
			gotExpr := dartFromJSONExpr(tc.prop)
			if gotExpr != tc.wantExpr {
				t.Errorf("dartFromJSONExpr() = %q, want %q", gotExpr, tc.wantExpr)
			}
			if strings.Contains(gotExpr, "as List<dynamic>") {
				t.Errorf("dartFromJSONExpr() emitted unchecked cast: %q", gotExpr)
			}
		})
	}
}
