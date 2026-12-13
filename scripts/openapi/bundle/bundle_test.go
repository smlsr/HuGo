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

func TestBuildPrivateDoc_MergesInternalComponentsAndDetectsCollisions(t *testing.T) {
	primary := map[string]any{
		"openapi": "3.1.0",
		"info":    map[string]any{"title": "HUGO API", "version": "v1"},
		"paths": map[string]any{
			"/api/v1/public/ping": map[string]any{
				"get": map[string]any{
					"operationId": "ping",
					"security":    []any{},
					"responses": map[string]any{
						"200": map[string]any{"description": "OK"},
					},
				},
			},
		},
		"components": map[string]any{
			"schemas": map[string]any{
				"SharedEnvelope": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"ok": map[string]any{"type": "boolean"},
					},
				},
			},
			"responses": map[string]any{
				"Internal": map[string]any{"description": "Internal error"},
			},
		},
	}

	internal := map[string]any{
		"openapi": "3.1.0",
		"paths": map[string]any{
			"/internal/status/{nodeId}": map[string]any{
				"get": map[string]any{
					"operationId": "getInternalNodeStatus",
					"tags":        []any{"internal-node"},
					"x-audience":  "internal",
					"parameters": []any{
						map[string]any{"$ref": "#/components/parameters/InternalNodeID"},
					},
					"responses": map[string]any{
						"200": map[string]any{"$ref": "#/components/responses/InternalNodeStatusResponse"},
						"500": map[string]any{"$ref": "hugo.v1.yaml#/components/responses/Internal"},
					},
				},
			},
		},
		"components": map[string]any{
			"parameters": map[string]any{
				"InternalNodeID": map[string]any{
					"name":     "nodeId",
					"in":       "path",
					"required": true,
					"schema":   map[string]any{"type": "string"},
				},
			},
			"schemas": map[string]any{
				// Identical definition to primary: must merge cleanly without error.
				"SharedEnvelope": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"ok": map[string]any{"type": "boolean"},
					},
				},
				"InternalNodeStatus": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"envelope": map[string]any{"$ref": "hugo.v1.yaml#/components/schemas/SharedEnvelope"},
						"state":    map[string]any{"type": "string"},
					},
				},
			},
			"responses": map[string]any{
				"InternalNodeStatusResponse": map[string]any{
					"description": "Node status",
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": map[string]any{"$ref": "#/components/schemas/InternalNodeStatus"},
						},
					},
				},
			},
		},
	}

	priv, err := buildPrivateDoc(primary, internal)
	if err != nil {
		t.Fatalf("buildPrivateDoc with internal components failed: %v", err)
	}
	if err := validateBundledDoc("private", priv); err != nil {
		t.Fatalf("validateBundledDoc failed after merging internal components: %v", err)
	}

	comps := priv["components"].(map[string]any)
	for _, check := range [][2]string{
		{"parameters", "InternalNodeID"},
		{"schemas", "InternalNodeStatus"},
		{"responses", "InternalNodeStatusResponse"},
	} {
		sec, ok := comps[check[0]].(map[string]any)
		if !ok {
			t.Fatalf("private doc missing components.%s", check[0])
		}
		if _, exists := sec[check[1]]; !exists {
			t.Fatalf("private doc missing components.%s.%s", check[0], check[1])
		}
	}

	// Verify hugo.v1.yaml# ref inside merged internal component schema was rewritten to local #/.
	nodeSchema := comps["schemas"].(map[string]any)["InternalNodeStatus"].(map[string]any)
	envProp := nodeSchema["properties"].(map[string]any)["envelope"].(map[string]any)
	if got := envProp["$ref"]; got != "#/components/schemas/SharedEnvelope" {
		t.Fatalf("expected rewritten ref #/components/schemas/SharedEnvelope, got %v", got)
	}

	// Differing definition for an identically named component MUST fail closed.
	colliding := deepCloneMap(internal)
	colliding["components"].(map[string]any)["schemas"].(map[string]any)["SharedEnvelope"] = map[string]any{
		"type": "object",
		"properties": map[string]any{
			"ok": map[string]any{"type": "string"},
		},
	}
	if _, err := buildPrivateDoc(primary, colliding); err == nil {
		t.Fatal("expected collision error for differing components.schemas.SharedEnvelope, got nil")
	} else if !strings.Contains(err.Error(), "SharedEnvelope") {
		t.Fatalf("expected error to name colliding component SharedEnvelope, got: %v", err)
	}
}

func TestBundle_IgnoresLiteralRefPayloadsAndScimPropertyRef(t *testing.T) {
	scimURL := "https://example.test/scim/v2/Users/123"
	primaryRefLiteral := "hugo.v1.yaml#/components/schemas/LiteralPayloadShouldStayUntouched"

	primary := map[string]any{
		"openapi": "3.1.0",
		"info":    map[string]any{"title": "HUGO API", "version": "v1"},
		"paths": map[string]any{
			"/scim/v2/Users": map[string]any{
				"get": map[string]any{
					"operationId": "listScimUsers",
					"x-audience":  "external",
					"responses": map[string]any{
						"200": map[string]any{
							"description": "SCIM user list",
							"content": map[string]any{
								"application/scim+json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/ScimUser"},
									"example": map[string]any{
										"id":   "123",
										"$ref": scimURL,
									},
									"examples": map[string]any{
										"foo": map[string]any{
											"summary": "SCIM example with literal $ref",
											"value": map[string]any{
												"id":   "123",
												"$ref": scimURL,
											},
										},
										"shared": map[string]any{
											"$ref": "#/components/examples/SharedScimExample",
										},
									},
								},
							},
						},
					},
				},
			},
		},
		"components": map[string]any{
			"examples": map[string]any{
				"SharedScimExample": map[string]any{
					"summary": "Reusable SCIM example",
					"value": map[string]any{
						"$ref": scimURL,
					},
				},
			},
			"schemas": map[string]any{
				"ReferencedPropSchema": map[string]any{
					"type": "string",
				},
				"ScimUser": map[string]any{
					"type": "object",
					"default": map[string]any{
						"$ref": scimURL,
					},
					"const": map[string]any{
						"$ref": scimURL,
					},
					"enum": []any{
						map[string]any{"$ref": scimURL},
					},
					"examples": []any{
						map[string]any{"$ref": scimURL},
					},
					"properties": map[string]any{
						"$ref": map[string]any{
							"type":        "string",
							"format":      "uri",
							"description": "RFC 7643 SCIM resource URI",
							"example":     scimURL,
						},
						// A property literally named "example" whose schema uses a real $ref
						// must still have its $ref collected and kept by pruneComponents.
						"example": map[string]any{
							"$ref": "#/components/schemas/ReferencedPropSchema",
						},
					},
				},
			},
		},
	}

	internal := map[string]any{
		"openapi": "3.1.0",
		"paths": map[string]any{
			"/internal/scim-mirror": map[string]any{
				"get": map[string]any{
					"operationId": "getInternalScimMirror",
					"x-audience":  "internal",
					"responses": map[string]any{
						"200": map[string]any{
							"description": "OK",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "hugo.v1.yaml#/components/schemas/ScimUser"},
									"example": map[string]any{
										"$ref": primaryRefLiteral,
									},
									"examples": map[string]any{
										"literal": map[string]any{
											"value": map[string]any{
												"$ref": primaryRefLiteral,
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	ext, err := buildExternalDoc(primary)
	if err != nil {
		t.Fatalf("buildExternalDoc: %v", err)
	}
	if err := validateBundledDoc("external", ext); err != nil {
		t.Fatalf("validateBundledDoc(external) failed on SCIM $ref payloads: %v", err)
	}

	// Verify real refs inside components.examples and properties.example survived pruning.
	extComps := ext["components"].(map[string]any)
	if _, ok := extComps["examples"].(map[string]any)["SharedScimExample"]; !ok {
		t.Fatal("external doc pruned reachable SharedScimExample")
	}
	if _, ok := extComps["schemas"].(map[string]any)["ReferencedPropSchema"]; !ok {
		t.Fatal("external doc pruned ReferencedPropSchema referenced from properties.example")
	}

	priv, err := buildPrivateDoc(primary, internal)
	if err != nil {
		t.Fatalf("buildPrivateDoc: %v", err)
	}
	if err := validateBundledDoc("private", priv); err != nil {
		t.Fatalf("validateBundledDoc(private) failed on SCIM $ref payloads: %v", err)
	}

	// Verify literal $ref values in internal.yaml example & examples.*.value were NOT rewritten.
	mirrorContent := priv["paths"].(map[string]any)["/internal/scim-mirror"].(map[string]any)["get"].(map[string]any)["responses"].(map[string]any)["200"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)
	if got := mirrorContent["schema"].(map[string]any)["$ref"]; got != "#/components/schemas/ScimUser" {
		t.Fatalf("expected rewritten schema ref #/components/schemas/ScimUser, got %v", got)
	}
	if got := mirrorContent["example"].(map[string]any)["$ref"]; got != primaryRefLiteral {
		t.Fatalf("example literal $ref was mutated: got %v, want %v", got, primaryRefLiteral)
	}
	if got := mirrorContent["examples"].(map[string]any)["literal"].(map[string]any)["value"].(map[string]any)["$ref"]; got != primaryRefLiteral {
		t.Fatalf("examples.literal.value $ref was mutated: got %v, want %v", got, primaryRefLiteral)
	}
}

func TestBundle_NamedEntryMapsIncludingResponsesDefault(t *testing.T) {
	primary := map[string]any{
		"openapi": "3.1.0",
		"info":    map[string]any{"title": "HUGO API", "version": "v1"},
		"paths": map[string]any{
			"/api/v1/items": map[string]any{
				"get": map[string]any{
					"operationId": "listItems",
					"x-audience":  "external",
					"responses": map[string]any{
						"200": map[string]any{
							"description": "OK",
							"headers": map[string]any{
								"default": map[string]any{"$ref": "#/components/headers/DefaultHeader"},
							},
							"links": map[string]any{
								"default": map[string]any{"$ref": "#/components/links/DefaultLink"},
							},
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/ItemEnvelope"},
								},
							},
						},
						// Referenced ONLY from responses.default — must be retained by pruneComponents!
						"default": map[string]any{
							"$ref": "#/components/responses/Problem",
						},
					},
					"callbacks": map[string]any{
						"default": map[string]any{"$ref": "#/components/callbacks/DefaultCallback"},
					},
				},
			},
		},
		"components": map[string]any{
			"responses": map[string]any{
				"Problem": map[string]any{
					"description": "RFC 9457 Problem Details",
					"content": map[string]any{
						"application/problem+json": map[string]any{
							"schema": map[string]any{"$ref": "#/components/schemas/ProblemBody"},
						},
					},
				},
				"UnusedResponse": map[string]any{
					"description": "Should be pruned",
				},
			},
			"headers": map[string]any{
				"DefaultHeader": map[string]any{
					"description": "Header referenced under headers.default",
					"schema":      map[string]any{"type": "string"},
				},
			},
			"links": map[string]any{
				"DefaultLink": map[string]any{
					"operationId": "listItems",
				},
			},
			"callbacks": map[string]any{
				"DefaultCallback": map[string]any{
					"{$request.body#/url}": map[string]any{
						"post": map[string]any{
							"responses": map[string]any{
								"200": map[string]any{"description": "ack"},
							},
						},
					},
				},
			},
			"schemas": map[string]any{
				"ProblemBody": map[string]any{
					"type": "object",
				},
				"DefTarget": map[string]any{
					"type": "string",
				},
				"ItemEnvelope": map[string]any{
					"type": "object",
					"$defs": map[string]any{
						"default": map[string]any{"$ref": "#/components/schemas/DefTarget"},
					},
				},
			},
		},
	}

	internal := map[string]any{
		"openapi": "3.1.0",
		"paths": map[string]any{
			"/internal/check": map[string]any{
				"get": map[string]any{
					"operationId": "getInternalCheck",
					"x-audience":  "internal",
					"responses": map[string]any{
						"200": map[string]any{"description": "OK"},
						// Cross-file ref inside responses.default MUST be rewritten and validated!
						"default": map[string]any{
							"$ref": "./common.yaml#/components/responses/Problem",
						},
					},
				},
			},
		},
	}

	ext, err := buildExternalDoc(primary)
	if err != nil {
		t.Fatalf("buildExternalDoc: %v", err)
	}
	if err := validateBundledDoc("external", ext); err != nil {
		t.Fatalf("validateBundledDoc(external) failed: %v", err)
	}

	extComps := ext["components"].(map[string]any)
	for _, check := range [][2]string{
		{"responses", "Problem"},
		{"schemas", "ProblemBody"},
		{"headers", "DefaultHeader"},
		{"links", "DefaultLink"},
		{"callbacks", "DefaultCallback"},
		{"schemas", "DefTarget"},
	} {
		sec, ok := extComps[check[0]].(map[string]any)
		if !ok {
			t.Fatalf("external doc missing components.%s", check[0])
		}
		if _, exists := sec[check[1]]; !exists {
			t.Fatalf("external doc pruned reachable components.%s.%s", check[0], check[1])
		}
	}
	if _, leaked := extComps["responses"].(map[string]any)["UnusedResponse"]; leaked {
		t.Fatal("external doc failed to prune UnusedResponse")
	}

	priv, err := buildPrivateDoc(primary, internal)
	if err != nil {
		t.Fatalf("buildPrivateDoc: %v", err)
	}
	if err := validateBundledDoc("private", priv); err != nil {
		t.Fatalf("validateBundledDoc(private) failed: %v", err)
	}

	internalDefault := priv["paths"].(map[string]any)["/internal/check"].(map[string]any)["get"].(map[string]any)["responses"].(map[string]any)["default"].(map[string]any)
	if got := internalDefault["$ref"]; got != "#/components/responses/Problem" {
		t.Fatalf("expected responses.default.$ref rewritten to #/components/responses/Problem, got %v", got)
	}

	// Verify an unresolvable cross-file ref in responses.default still fails closed!
	brokenInternal := deepCloneMap(internal)
	brokenInternal["paths"].(map[string]any)["/internal/check"].(map[string]any)["get"].(map[string]any)["responses"].(map[string]any)["default"] = map[string]any{
		"$ref": "./common.yaml#/components/responses/DoesNotExist",
	}
	brokenPriv, err := buildPrivateDoc(primary, brokenInternal)
	if err != nil {
		t.Fatalf("buildPrivateDoc(broken): %v", err)
	}
	if err := validateBundledDoc("private", brokenPriv); err == nil {
		t.Fatal("expected validateBundledDoc to fail closed on dangling responses.default.$ref")
	}
}
