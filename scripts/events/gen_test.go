package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDartFromJSONExprTypedArraysAvoidUncheckedCasts(t *testing.T) {
	cases := []struct {
		name     string
		prop     propSpec
		wantType string
		wantExpr string
		wantTo   string
	}{
		{
			name: "required_int_list",
			prop: propSpec{
				JSONName: "counts",
				DartName: "counts",
				Required: true,
				Schema:   &schema{Type: "array", Items: &schema{Type: "integer"}},
			},
			wantType: "List<int>",
			wantExpr: "_reqIntList(json, 'counts')",
			wantTo:   "counts",
		},
		{
			name: "optional_double_list",
			prop: propSpec{
				JSONName: "scores",
				DartName: "scores",
				Required: false,
				Schema:   &schema{Type: "array", Items: &schema{Type: "number"}},
			},
			wantType: "List<double>?",
			wantExpr: "_optDoubleList(json, 'scores')",
			wantTo:   "scores",
		},
		{
			name: "required_bool_list",
			prop: propSpec{
				JSONName: "flags",
				DartName: "flags",
				Required: true,
				Schema:   &schema{Type: "array", Items: &schema{Type: "boolean"}},
			},
			wantType: "List<bool>",
			wantExpr: "_reqBoolList(json, 'flags')",
			wantTo:   "flags",
		},
		{
			name: "required_obj_map_list",
			prop: propSpec{
				JSONName: "items",
				DartName: "items",
				Required: true,
				Schema:   &schema{Type: "array", Items: &schema{Type: "object"}},
			},
			wantType: "List<Map<String, Object?>>",
			wantExpr: "_reqObjMapList(json, 'items')",
			wantTo:   "items",
		},
		{
			name: "optional_string_map_list",
			prop: propSpec{
				JSONName: "labels",
				DartName: "labels",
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
			wantTo:   "labels",
		},
		{
			name: "untyped_fallback_list",
			prop: propSpec{
				JSONName: "raw",
				DartName: "raw",
				Required: true,
				Schema:   &schema{Type: "array"},
			},
			wantType: "List<Object?>",
			wantExpr: "_reqList(json, 'raw')",
			wantTo:   "raw",
		},
		{
			name: "nullable_string_items",
			prop: propSpec{
				JSONName: "tags",
				DartName: "tags",
				Required: true,
				Schema:   &schema{Type: "array", Items: &schema{Type: "string", Nullable: true}},
			},
			wantType: "List<String?>",
			wantExpr: "_reqMappedList(json, 'tags', (e) => (e == null ? null : _asString(e, 'tags[]')))",
			wantTo:   "tags",
		},
		{
			name: "nullable_ref_items",
			prop: propSpec{
				JSONName: "blocks",
				DartName: "blocks",
				Required: true,
				Schema: &schema{
					Type:  "array",
					Items: &schema{Ref: "#/components/schemas/EventMessageBlock", Nullable: true},
				},
			},
			wantType: "List<EventMessageBlock?>",
			wantExpr: "_reqMappedList(json, 'blocks', (e) => (e == null ? null : EventMessageBlock.fromJson(_asStringKeyMap(e, 'blocks[]'))))",
			wantTo:   "blocks.map((e) => e?.toJson()).toList()",
		},
		{
			name: "nested_nullable_ref_matrix",
			prop: propSpec{
				JSONName: "grid",
				DartName: "grid",
				Required: false,
				Schema: &schema{
					Type: "array",
					Items: &schema{
						Type:     "array",
						Nullable: true,
						Items:    &schema{Ref: "#/components/schemas/EventMessageBlock", Nullable: true},
					},
				},
			},
			wantType: "List<List<EventMessageBlock?>?>?",
			wantExpr: "_optMappedList(json, 'grid', (e) => (e == null ? null : _asMappedList(e, 'grid[]', (e1) => (e1 == null ? null : EventMessageBlock.fromJson(_asStringKeyMap(e1, 'grid[][]'))))))",
			wantTo:   "grid?.map((e) => e?.map((e1) => e1?.toJson()).toList()).toList()",
		},
		{
			name: "nested_int_matrix",
			prop: propSpec{
				JSONName: "matrix",
				DartName: "matrix",
				Required: true,
				Schema: &schema{
					Type: "array",
					Items: &schema{
						Type:  "array",
						Items: &schema{Type: "integer"},
					},
				},
			},
			wantType: "List<List<int>>",
			wantExpr: "_reqMappedList(json, 'matrix', (e) => _asMappedList(e, 'matrix[]', (e1) => _asInt(e1, 'matrix[][]')))",
			wantTo:   "matrix",
		},
		{
			name: "untyped_empty_items_schema",
			prop: propSpec{
				JSONName: "values",
				DartName: "values",
				Required: true,
				Schema: &schema{
					Type:  "array",
					Items: &schema{},
				},
			},
			wantType: "List<Object?>",
			wantExpr: "_reqMappedList(json, 'values', (e) => e)",
			wantTo:   "values",
		},
		{
			name: "nested_untyped_empty_items_schema",
			prop: propSpec{
				JSONName: "nested_values",
				DartName: "nestedValues",
				Required: false,
				Schema: &schema{
					Type: "array",
					Items: &schema{
						Type:  "array",
						Items: &schema{},
					},
				},
			},
			wantType: "List<List<Object?>>?",
			wantExpr: "_optMappedList(json, 'nested_values', (e) => _asMappedList(e, 'nested_values[]', (e1) => e1))",
			wantTo:   "nestedValues",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotType := dartTypeFor(tc.prop.Schema, tc.prop.Required)
			if gotType != tc.wantType {
				t.Errorf("dartTypeFor() = %q, want %q", gotType, tc.wantType)
			}
			gotExpr, err := dartFromJSONExpr(tc.prop)
			if err != nil {
				t.Fatalf("dartFromJSONExpr() unexpected error: %v", err)
			}
			if gotExpr != tc.wantExpr {
				t.Errorf("dartFromJSONExpr() =\n  %q\nwant:\n  %q", gotExpr, tc.wantExpr)
			}
			if strings.Contains(gotExpr, "as List<dynamic>") {
				t.Errorf("dartFromJSONExpr() emitted unchecked cast: %q", gotExpr)
			}
			gotTo := dartToJSONExpr(tc.prop)
			if gotTo != tc.wantTo {
				t.Errorf("dartToJSONExpr() =\n  %q\nwant:\n  %q", gotTo, tc.wantTo)
			}
		})
	}

	t.Run("unsupported_item_type_fails_closed", func(t *testing.T) {
		_, err := dartFromJSONExpr(propSpec{
			JSONName: "bad",
			DartName: "bad",
			Required: true,
			Schema:   &schema{Type: "array", Items: &schema{Type: "bogus"}},
		})
		if err == nil {
			t.Fatal("expected error for unsupported array item type, got nil")
		}
	})
}

func TestGenerateDartNullableAndNestedArraysAnalyzeCleanly(t *testing.T) {
	if _, err := exec.LookPath("dart"); err != nil {
		t.Skip("dart SDK not on PATH")
	}

	helpers := []helperSchemaSpec{
		{
			Name: "SampleItem",
			Schema: &schema{
				Type:     "object",
				Required: []string{"id"},
				Properties: map[string]*schema{
					"id": {Type: "string"},
				},
			},
		},
	}
	events := []eventSpec{
		{
			Key:        "SampleComplex",
			EventType:  "sample.complex",
			GoName:     "SampleComplexEvent",
			TSDataName: "SampleComplexData",
			TSEvtName:  "SampleComplexEvent",
			DartData:   "SampleComplexData",
			DartEvt:    "SampleComplexEvent",
			SchemaName: "SampleComplexData",
			Schema: &schema{
				Type:     "object",
				Required: []string{"tags", "items", "matrix"},
				Properties: map[string]*schema{
					"tags": {
						Type:  "array",
						Items: &schema{Type: "string", Nullable: true},
					},
					"items": {
						Type:  "array",
						Items: &schema{Ref: "#/components/schemas/SampleItem", Nullable: true},
					},
					"matrix": {
						Type:  "array",
						Items: &schema{Type: "array", Items: &schema{Type: "integer", Nullable: true}},
					},
					"grid": {
						Type: "array",
						Items: &schema{
							Type:     "array",
							Nullable: true,
							Items:    &schema{Ref: "#/components/schemas/SampleItem", Nullable: true},
						},
					},
					"values": {
						Type:  "array",
						Items: &schema{},
					},
				},
			},
		},
	}

	src, err := generateDart("synthetic.yaml", helpers, events)
	if err != nil {
		t.Fatalf("generateDart() error: %v", err)
	}

	tmpDir := t.TempDir()
	pubspec := "name: sample_events_check\nenvironment:\n  sdk: '>=3.13.0 <4.0.0'\n"
	if err := os.WriteFile(filepath.Join(tmpDir, "pubspec.yaml"), []byte(pubspec), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmpDir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(tmpDir, "lib", "events.gen.dart")
	if err := os.WriteFile(target, src, 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("dart", "analyze", "--fatal-infos", target)
	cmd.Dir = tmpDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dart analyze --fatal-infos failed: %v\n%s", err, string(out))
	}
}

func TestCollectHelperSchemasRejectsUnsupportedShapes(t *testing.T) {
	baseEnvelope := &schema{Type: "object", Properties: map[string]*schema{"type": {Type: "string"}}}
	validPayload := &schema{Type: "object", Required: []string{"id"}, Properties: map[string]*schema{"id": {Type: "string"}}}

	cases := []struct {
		name   string
		helper *schema
	}{
		{"string_enum_helper", &schema{Type: "string", Enum: []string{"a", "b"}}},
		{"primitive_int_helper", &schema{Type: "integer"}},
		{"array_helper", &schema{Type: "array", Items: &schema{Type: "string"}}},
		{"map_additional_properties_helper", &schema{Type: "object", AdditionalProperties: map[string]any{"type": "string"}}},
		{"empty_object_helper", &schema{Type: "object"}},
		{"ref_alias_helper", &schema{Ref: "#/components/schemas/SampleData"}},
		{"nil_helper", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := &asyncAPIDoc{
				AsyncAPI: "3.0.0",
				Components: components{
					Schemas: map[string]*schema{
						"EventEnvelope": baseEnvelope,
						"SampleData":    validPayload,
						"BadHelper":     tc.helper,
					},
				},
			}
			_, err := collectHelperSchemas(doc, map[string]bool{"SampleData": true})
			if err == nil {
				t.Fatalf("collectHelperSchemas(%s) succeeded, want fail-closed error", tc.name)
			}
		})
	}

	t.Run("closed_object_additionalProperties_false_allowed", func(t *testing.T) {
		closedHelper := &schema{
			Type:                 "object",
			AdditionalProperties: false,
			Required:             []string{"id"},
			Properties:           map[string]*schema{"id": {Type: "string"}},
		}
		doc := &asyncAPIDoc{
			AsyncAPI: "3.0.0",
			Components: components{
				Schemas: map[string]*schema{
					"EventEnvelope": baseEnvelope,
					"SampleData":    validPayload,
					"ClosedHelper":  closedHelper,
				},
			},
		}
		helpers, err := collectHelperSchemas(doc, map[string]bool{"SampleData": true})
		if err != nil {
			t.Fatalf("collectHelperSchemas(closed_helper) failed: %v", err)
		}
		if len(helpers) != 1 || helpers[0].Name != "ClosedHelper" {
			t.Fatalf("got helpers %+v, want [ClosedHelper]", helpers)
		}
	})

	t.Run("rejects_event_envelope_as_message_payload", func(t *testing.T) {
		doc := &asyncAPIDoc{
			AsyncAPI: "3.0.0",
			Components: components{
				Schemas: map[string]*schema{
					"EventEnvelope": baseEnvelope,
				},
				Messages: map[string]*message{
					"BadMsg": {
						Name:    "bad.msg",
						Payload: &schemaRef{Ref: "#/components/schemas/EventEnvelope"},
						Examples: []messageExample{
							{Name: "default", Payload: map[string]any{"type": "bad.msg"}},
						},
					},
				},
			},
		}
		if _, _, err := collectEvents(doc); err == nil {
			t.Fatal("collectEvents() accepted EventEnvelope as message payload, want error")
		}
	})

	subschemaErrorCases := []struct {
		name string
		prop *schema
	}{
		{"nil_property_schema", nil},
		{"ref_to_payload_schema", &schema{Ref: "#/components/schemas/OtherPayload"}},
		{"ref_to_event_envelope", &schema{Ref: "#/components/schemas/EventEnvelope"}},
		{"inline_object_with_properties", &schema{Type: "object", Properties: map[string]*schema{"nested": {Type: "string"}}}},
		{"object_additionalProperties_false_no_props", &schema{Type: "object", AdditionalProperties: false}},
		{"object_additionalProperties_int_map", &schema{Type: "object", AdditionalProperties: map[string]any{"type": "integer"}}},
		{"object_additionalProperties_ref_map", &schema{Type: "object", AdditionalProperties: map[string]any{"$ref": "#/components/schemas/ValidHelper"}}},
		{"untyped_with_properties", &schema{Properties: map[string]*schema{"x": {Type: "string"}}}},
	}

	for _, tc := range subschemaErrorCases {
		t.Run("subschema_"+tc.name, func(t *testing.T) {
			doc := &asyncAPIDoc{
				AsyncAPI: "3.0.0",
				Components: components{
					Schemas: map[string]*schema{
						"EventEnvelope": baseEnvelope,
						"OtherPayload":  validPayload,
						"ValidHelper":   validPayload,
						"SampleData": {
							Type: "object",
							Properties: map[string]*schema{
								"bad": tc.prop,
							},
						},
					},
				},
			}
			_, err := collectHelperSchemas(doc, map[string]bool{"SampleData": true, "OtherPayload": true})
			if err == nil {
				t.Fatalf("collectHelperSchemas(%s) succeeded, want fail-closed error", tc.name)
			}
		})
	}
}
