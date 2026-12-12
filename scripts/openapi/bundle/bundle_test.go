package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func TestBuildExternalAndPrivateDocs_SeparationAndDeterminism(t *testing.T) {
	primary := map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":   "HUGO API",
			"version": "v1",
		},
		"tags": []any{
			map[string]any{"name": "public"},
			map[string]any{"name": "bots"},
			map[string]any{"name": "platform"},
			map[string]any{"name": "tunnel"},
		},
		"paths": map[string]any{
			"/api/v1/public/platform-status": map[string]any{
				"get": map[string]any{
					"operationId":     "getPublicPlatformStatus",
					"tags":            []any{"public"},
					"x-audience":      "external",
					"x-status":        "implemented",
					"x-ticket":        "CR-016",
					"security":        []any{},
					"x-public-reason": "public status",
					"responses": map[string]any{
						"200": map[string]any{
							"description": "OK",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/PublicStatus"},
								},
							},
						},
					},
				},
			},
			"/api/v1/bots": map[string]any{
				"get": map[string]any{
					"operationId": "listBots",
					"tags":        []any{"bots"},
					"x-audience":  "external",
					"x-status":    "implemented",
					"x-ticket":    "API-BOTS",
					"security":    []any{map[string]any{"session": []any{}}},
					"x-authz":     map[string]any{"obj": "bot", "act": "read"},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "OK",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/Bot"},
								},
							},
						},
					},
				},
			},
			"/api/v1/admin/accounts/{accountId}/entitlement-overrides": map[string]any{
				"put": map[string]any{
					"operationId": "putEntitlementOverrides",
					"tags":        []any{"platform"},
					"x-audience":  "external",
					"x-status":    "implemented",
					"security":    []any{map[string]any{"session": []any{}}},
					"x-authz":     map[string]any{"obj": "platform", "act": "admin"},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "OK",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/AdminOnly"},
								},
							},
						},
					},
				},
			},
			"/api/v1/openapi.json": map[string]any{
				"get": map[string]any{
					"operationId": "getPrivateOpenAPIJSON",
					"tags":        []any{"platform"},
					"x-audience":  "internal",
					"x-status":    "implemented",
					"security":    []any{map[string]any{"session": []any{}}},
					"x-authz":     map[string]any{"obj": "platform", "act": "read"},
					"responses": map[string]any{
						"200": map[string]any{"description": "OK"},
					},
				},
			},
			"/api/v1/tunnel": map[string]any{
				"get": map[string]any{
					"operationId": "openTunnel",
					"tags":        []any{"tunnel"},
					"x-audience":  "internal",
					"x-status":    "implemented",
					"security":    []any{map[string]any{"apiKey": []any{}}},
					"x-authz":     map[string]any{"obj": "device", "act": "write"},
					"responses": map[string]any{
						"101": map[string]any{"description": "WebSocket"},
					},
				},
			},
		},
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"session": map[string]any{"type": "http", "scheme": "bearer"},
				"apiKey":  map[string]any{"type": "http", "scheme": "bearer"},
			},
			"schemas": map[string]any{
				"PublicStatus": map[string]any{"type": "object"},
				"Bot":          map[string]any{"type": "object"},
				"AdminOnly":    map[string]any{"type": "object"},
			},
			"responses": map[string]any{
				"Internal": map[string]any{"description": "Internal error"},
			},
		},
	}

	internal := map[string]any{
		"openapi": "3.1.0",
		"paths": map[string]any{
			"/healthz": map[string]any{
				"get": map[string]any{
					"operationId": "getHealthz",
					"tags":        []any{"every-process"},
					"x-audience":  "internal",
					"responses": map[string]any{
						"200": map[string]any{"description": "OK"},
						"500": map[string]any{"$ref": "hugo.v1.yaml#/components/responses/Internal"},
					},
				},
			},
		},
	}

	ext, err := buildExternalDoc(primary)
	if err != nil {
		t.Fatalf("buildExternalDoc: %v", err)
	}
	priv, err := buildPrivateDoc(primary, internal)
	if err != nil {
		t.Fatalf("buildPrivateDoc: %v", err)
	}
	if err := validateBundledDoc("external", ext); err != nil {
		t.Fatalf("validate external: %v", err)
	}
	if err := validateBundledDoc("private", priv); err != nil {
		t.Fatalf("validate private: %v", err)
	}

	extPaths := ext["paths"].(map[string]any)
	if _, ok := extPaths["/api/v1/public/platform-status"]; !ok {
		t.Fatal("external doc missing /api/v1/public/platform-status")
	}
	if _, ok := extPaths["/api/v1/bots"]; !ok {
		t.Fatal("external doc missing /api/v1/bots")
	}
	for _, forbidden := range []string{
		"/api/v1/admin/accounts/{accountId}/entitlement-overrides",
		"/api/v1/openapi.json",
		"/api/v1/tunnel",
		"/healthz",
	} {
		if _, exists := extPaths[forbidden]; exists {
			t.Fatalf("external doc leaked internal/admin path %q", forbidden)
		}
	}

	// Internal x-authz metadata must be stripped from external operations while preserving security.
	botsGet := extPaths["/api/v1/bots"].(map[string]any)["get"].(map[string]any)
	if _, hasAuthz := botsGet["x-authz"]; hasAuthz {
		t.Fatal("external doc leaked x-authz on /api/v1/bots")
	}
	if _, hasSec := botsGet["security"]; !hasSec {
		t.Fatal("external doc stripped security from /api/v1/bots")
	}

	// AdminOnly schema should be pruned from external components.
	extSchemas := ext["components"].(map[string]any)["schemas"].(map[string]any)
	if _, leaked := extSchemas["AdminOnly"]; leaked {
		t.Fatal("external doc leaked unreferenced AdminOnly schema")
	}

	// Private doc must retain 100% of external + internal + admin + internal.yaml paths and x-authz.
	privPaths := priv["paths"].(map[string]any)
	for _, required := range []string{
		"/api/v1/public/platform-status",
		"/api/v1/bots",
		"/api/v1/admin/accounts/{accountId}/entitlement-overrides",
		"/api/v1/openapi.json",
		"/api/v1/tunnel",
		"/healthz",
	} {
		if _, ok := privPaths[required]; !ok {
			t.Fatalf("private doc missing required path %q", required)
		}
	}
	privBotsGet := privPaths["/api/v1/bots"].(map[string]any)["get"].(map[string]any)
	if _, ok := privBotsGet["x-authz"]; !ok {
		t.Fatal("private doc missing x-authz metadata")
	}

	// Determinism check across repeated marshals.
	j1, err := marshalDeterministicJSON(ext)
	if err != nil {
		t.Fatalf("json marshal 1: %v", err)
	}
	j2, err := marshalDeterministicJSON(ext)
	if err != nil {
		t.Fatalf("json marshal 2: %v", err)
	}
	if string(j1) != string(j2) {
		t.Fatal("JSON output is non-deterministic")
	}

	y1, err := marshalDeterministicYAML(priv)
	if err != nil {
		t.Fatalf("yaml marshal 1: %v", err)
	}
	y2, err := marshalDeterministicYAML(priv)
	if err != nil {
		t.Fatalf("yaml marshal 2: %v", err)
	}
	if string(y1) != string(y2) {
		t.Fatal("YAML output is non-deterministic")
	}
	if !strings.HasPrefix(string(y1), "openapi: 3.1.0\ninfo:\n") {
		t.Fatalf("unexpected YAML top-level ordering:\n%s", string(y1[:min(len(y1), 120)]))
	}

	// End-to-end file write test via run().
	tmp := t.TempDir()
	primaryFile := filepath.Join(tmp, "primary.yaml")
	internalFile := filepath.Join(tmp, "internal.yaml")
	outDir := filepath.Join(tmp, "dist")

	pb, _ := yaml.Marshal(primary)
	ib, _ := yaml.Marshal(internal)
	if err := os.WriteFile(primaryFile, pb, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(internalFile, ib, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(primaryFile, internalFile, outDir); err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, fname := range []string{
		"hugo.external.v1.json",
		"hugo.external.v1.yaml",
		"hugo.private.v1.json",
		"hugo.private.v1.yaml",
	} {
		data, err := os.ReadFile(filepath.Join(outDir, fname))
		if err != nil {
			t.Fatalf("read %s: %v", fname, err)
		}
		if len(data) == 0 {
			t.Fatalf("empty output file %s", fname)
		}
		if strings.HasSuffix(fname, ".json") {
			var parsed map[string]any
			if err := json.Unmarshal(data, &parsed); err != nil {
				t.Fatalf("invalid JSON in %s: %v", fname, err)
			}
		} else {
			var parsed map[string]any
			if err := yaml.Unmarshal(data, &parsed); err != nil {
				t.Fatalf("invalid YAML in %s: %v", fname, err)
			}
		}
	}
}
