package scim

import (
	"errors"
	"net/http"
	"slices"
	"testing"
)

func memberValues(res map[string]any) []string {
	var out []string
	for _, m := range listOf(res["members"]) {
		out = append(out, Scalar(Lookup(objOf(m), "value")))
	}
	return out
}

// RFC 7644 §3.5.2.1: add to a multi-valued attribute appends; it never replaces the values already there.
func Test_add_merges_a_multi_valued_attribute(t *testing.T) {
	cases := []struct {
		name string
		cur  any
		op   PatchOperation
		want []string
	}{
		{"path members, a list", []any{map[string]any{"value": "A"}},
			PatchOperation{Op: "add", Path: "members", Value: []any{map[string]any{"value": "B"}}}, []string{"A", "B"}},
		{"path members, one object", []any{map[string]any{"value": "A"}},
			PatchOperation{Op: "add", Path: "members", Value: map[string]any{"value": "B"}}, []string{"A", "B"}},
		{"no path", []any{map[string]any{"value": "A"}},
			PatchOperation{Op: "add", Value: map[string]any{"members": []any{map[string]any{"value": "B"}}}}, []string{"A", "B"}},
		{"a value already there is not repeated", []any{map[string]any{"value": "A"}},
			PatchOperation{Op: "Add", Path: "members", Value: []any{map[string]any{"value": "A"}, map[string]any{"value": "C"}}}, []string{"A", "C"}},
		{"replace still replaces", []any{map[string]any{"value": "A"}},
			PatchOperation{Op: "replace", Path: "members", Value: []any{map[string]any{"value": "B"}}}, []string{"B"}},
		{"remove by value", []any{map[string]any{"value": "A"}, map[string]any{"value": "B"}},
			PatchOperation{Op: "remove", Path: "members", Value: []any{map[string]any{"value": "A"}}}, []string{"B"}},
		{"remove by filter", []any{map[string]any{"value": "A"}, map[string]any{"value": "B"}},
			PatchOperation{Op: "remove", Path: `members[value eq "B"]`}, []string{"A"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := map[string]any{"displayName": "G", "members": c.cur}
			if err := ApplyPatch(res, []PatchOperation{c.op}); err != nil {
				t.Fatal(err)
			}
			if got := memberValues(res); !slices.Equal(got, c.want) {
				t.Errorf("members = %v, want %v", got, c.want)
			}
		})
	}
}

func Test_patch_paths_extension_and_errors(t *testing.T) {
	res := map[string]any{"userName": "a", "emails": []any{map[string]any{"type": "work", "value": "old@x"}}}
	ops := []PatchOperation{
		{Op: "replace", Path: "active", Value: false},
		{Op: "replace", Path: `emails[type eq "work"].value`, Value: "new@x"},
		{Op: "add", Path: SchemaEnterprise + ":department", Value: "Ops"},
		{Op: "replace", Path: "name.givenName", Value: "Ann"},
	}
	if err := ApplyPatch(res, ops); err != nil {
		t.Fatal(err)
	}
	if active, ok, _ := ActiveOf(res); !ok || active {
		t.Fatal("active not replaced")
	}
	flat := Flatten(res)
	if flat["mail"] != "new@x" || flat["department"] != "Ops" || flat["givenname"] != "Ann" {
		t.Fatalf("flattened = %v", flat)
	}
	var se *Error
	if err := ApplyPatch(res, nil); !errors.As(err, &se) || se.Status != http.StatusBadRequest || se.Type != InvalidSyntax {
		t.Fatalf("empty patch: %v", err)
	}
	if err := ApplyPatch(res, []PatchOperation{{Op: "move"}}); !errors.As(err, &se) || se.Type != InvalidSyntax {
		t.Fatalf("bad op: %v", err)
	}
	if err := ApplyPatch(res, []PatchOperation{{Op: "remove"}}); !errors.As(err, &se) || se.Type != NoTarget {
		t.Fatalf("remove without path: %v", err)
	}
}

func Test_parse_eq(t *testing.T) {
	if a, v, err := ParseEq(`userName eq "ann@x"`); err != nil || a != "userName" || v != "ann@x" {
		t.Fatalf("ParseEq = %q %q %v", a, v, err)
	}
	if a, v, err := ParseEq(" "); err != nil || a != "" || v != "" {
		t.Fatal("blank filter is no filter")
	}
	var se *Error
	if _, _, err := ParseEq(`userName sw "a"`); !errors.As(err, &se) || se.Type != InvalidFilter {
		t.Fatalf("unsupported filter: %v", err)
	}
}

func Test_active_of_accepts_strings_and_refuses_junk(t *testing.T) {
	if a, ok, err := ActiveOf(map[string]any{"Active": "true"}); err != nil || !ok || !a {
		t.Fatal("string true")
	}
	if _, ok, _ := ActiveOf(map[string]any{}); ok {
		t.Fatal("absent active reported present")
	}
	if _, _, err := ActiveOf(map[string]any{"active": 3.0}); err == nil {
		t.Fatal("number accepted")
	}
}
