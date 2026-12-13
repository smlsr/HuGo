package addresses

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpAuthzMatchesOpenAPI(t *testing.T) {
	specPath := filepath.Join("..", "..", "..", "..", "api", "openapi", "dist", "hugo.private.v1.json")
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read OpenAPI spec %s: %v", specPath, err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			XAuthz *struct {
				Obj string `json:"obj"`
				Act string `json:"act"`
			} `json:"x-authz"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal OpenAPI spec: %v", err)
	}
	opMap := addressingOpAuthz()
	if len(opMap) == 0 {
		t.Fatal("addressingOpAuthz returned empty map")
	}
	for key, got := range opMap {
		methods, ok := doc.Paths[key.Path]
		if !ok {
			t.Errorf("path %q missing from OpenAPI spec", key.Path)
			continue
		}
		op, ok := methods[strings.ToLower(key.Method)]
		if !ok {
			t.Errorf("operation %s %s missing from OpenAPI spec", key.Method, key.Path)
			continue
		}
		if op.XAuthz == nil {
			t.Errorf("operation %s %s has no x-authz in OpenAPI spec", key.Method, key.Path)
			continue
		}
		if got.obj != op.XAuthz.Obj || got.act != op.XAuthz.Act {
			t.Errorf("op-authz drift for %s %s: code has {%q,%q}, OpenAPI has {%q,%q}",
				key.Method, key.Path, got.obj, got.act, op.XAuthz.Obj, op.XAuthz.Act)
		}
	}
}
