// Package isolation implements the cross-tenant isolation and Casbin RBAC
// matrix verification suite for Ticket: VER-ISOLATION (including CR-010 model
// selection staging/profile isolation and CR-012 billing/usage isolation).
package isolation

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	// Seeded account ULIDs from seed/manifests/020-accounts.yaml.
	AccountAcmeID     = "01J0000000000000000000ACME"
	AccountGlobexID   = "01J0000000000000000000GLOB"
	AccountPlatformID = "01J0000000000000000000PLAT"

	// Seeded actor user ULIDs from seed/manifests/030-users.yaml.
	UserAcmeOwnerID    = "01J00000000000000000ACME01"
	UserAcmeAdminID    = "01J00000000000000000ACME02"
	UserAcmeMemberID   = "01J00000000000000000ACME03"
	UserAcmeViewerID   = "01J00000000000000000ACME04"
	UserAcmeApproverID = "01J00000000000000000ACME05"
	UserGlobexOwnerID  = "01J00000000000000000GLOB01"
	UserGlobexViewerID = "01J00000000000000000GLOB02"
	UserPlatformOpID   = "01J00000000000000000PLAT01"
)

// SeededAcmeCatalog maps every OpenAPI path parameter name to a seeded acme
// resource ID collected from seed/manifests/*.yaml, plus the set of sensitive
// acme identifiers and names that must NEVER appear in any cross-tenant 404 body.
type SeededAcmeCatalog struct {
	ParamIDs   map[string]string
	LeakTokens []string
}

// RouteScope classifies how an OpenAPI path-ID operation scopes its path
// parameters under the real enforcer.Middleware + handler contract.
type RouteScope string

const (
	// ScopeExplicitAccount names routes with an explicit `{accountId}` path
	// selector where enforcer.Middleware rejects cross-tenant callers with 404
	// BEFORE Casbin RBAC evaluation.
	ScopeExplicitAccount RouteScope = "explicit_account"
	// ScopeTenantResource names routes addressed by a tenant-owned resource ID
	// (botId, conversationId, approvalId, etc.) where same-tenant Casbin runs
	// first and the account-scoped store/handler returns 404 for foreign IDs.
	ScopeTenantResource RouteScope = "tenant_resource"
	// ScopePlatform names platform-operator routes (/api/v1/admin/* without
	// {accountId}, /api/v1/platform/*, registry admin) where tenant owners
	// receive 403 Forbidden from Casbin.
	ScopePlatform RouteScope = "platform"
	// ScopeCallerImplicit names authenticated routes whose path parameter is a
	// caller-scoped enum/setting or global catalog key (e.g. tokenClass,
	// public registry plugin name) rather than another tenant's private ID.
	ScopeCallerImplicit RouteScope = "caller_implicit"
	// ScopePublic names unauthenticated routes (`security: []`) guarded by
	// per-request poll secrets or HMAC webhook signatures.
	ScopePublic RouteScope = "public"
)

// PathOperation describes one OpenAPI operation whose path template contains
// one or more `{param}` path parameters.
type PathOperation struct {
	OperationID  string
	Method       string
	PathTemplate string
	Params       []string
	Status       string // "implemented" or "planned"
	AuthzObj     string
	AuthzAct     string
	PublicReason string
	IsPublic     bool
	Scope        RouteScope
}

// ClassifyRouteScope determines the authorization/tenancy scope of an OpenAPI
// path-ID operation from its security metadata, path template, and x-authz tuple.
func ClassifyRouteScope(op PathOperation) RouteScope {
	if op.IsPublic {
		return ScopePublic
	}
	for _, p := range op.Params {
		if p == "accountId" {
			return ScopeExplicitAccount
		}
	}
	if strings.HasPrefix(op.AuthzObj, "platform") {
		return ScopePlatform
	}
	switch op.OperationID {
	case "putTokenPolicy", "getShowcaseTemplate", "planShowcaseTemplate",
		"getPromptSlot", "getEffectivePromptSlot", "getAccountKV", "putAccountKV", "deleteAccountKV":
		return ScopeCallerImplicit
	}
	return ScopeTenantResource
}

var pathParamRe = regexp.MustCompile(`\{([^}]+)\}`)

// CollectSeededAcmeIDs parses seed/manifests/*.yaml under repoRoot and builds
// the canonical seeded acme ID map and leakage token list for VER-ISOLATION.
func CollectSeededAcmeIDs(repoRoot string) (*SeededAcmeCatalog, error) {
	manifestDir := filepath.Join(repoRoot, "seed", "manifests")
	entries, err := os.ReadDir(manifestDir)
	if err != nil {
		return nil, fmt.Errorf("read seed manifests dir %s: %w", manifestDir, err)
	}

	// Deterministic defaults covering every OpenAPI path parameter name,
	// overwritten by live values extracted from seed/manifests/*.yaml.
	paramIDs := map[string]string{
		"accountId":      AccountAcmeID,
		"userId":         UserAcmeOwnerID,
		"botId":          "01J0SEED0000000000000B0T01",
		"channelId":      "01J0SEED0000000000000CH001",
		"conversationId": "01J0SEED000000000000C0NV01",
		"runId":          "01J0SEED000000000000RVN001",
		"approvalId":     "01J0SEED000000000000APR001",
		"routineId":      "01J0SEED000000000000RTN001",
		"fireId":         "01J0SEED000000000000RF0001",
		"skillId":        "01J0SEED000000000000SK0001",
		"serverId":       "01J0SEED000000000000MCP001",
		"deviceId":       "01J0SEED000000000000DEV001",
		"computerId":     "01J0SEED000000000000CMP001",
		"entryId":        "01J000000000000000000KN001",
		"providerId":     "01J0SEED0000000000000IDC01",
		"publisherId":    "01J0SEED000000000000PVB001",
		"endpointId":     "01J0SEED000000000000WHK001",
		"sessionId":      "01J0SEED000000000000TCH001",
		"credentialId":   "01J0SEED000000000000CRD001",
		"keyId":          "01J0SEED000000000000KEY001",
		"requestId":      "01J0SEED000000000000REQ001",
		"handoffId":      "01J0SEED000000000000HND001",
		"notificationId": "01J0SEED000000000000NTF001",
		"tokenId":        "01J0SEED000000000000TKN001",
		"id":             "01J0SEED000000000000ASG001",
		"sha":            "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"name":           "acme-crm",
		"tool":           "crm_lookup",
		"version":        "1.0.0",
		"pid":            "1042",
		"planId":         "pro",
		"platform":       "macos",
		"tokenClass":     "companion_daemon",
		"adminId":        UserPlatformOpID,
		"secretId":       "01J0SEED000000000000SEC001",
		"profileId":      "01J0SEED000000000000MP0001",
		"overrideId":     "01J0SEED000000000000AP0001",
		"selectionId":    "01J0SEED000000000000SEL001",
		"backendId":      "01J0SEED000000000000BRW001",
		"templateId":     "home-travel",
		// CR-018 path parameters.
		"attachmentId": "01J0SEED000000000000ATT001",
		"boardId":      "01J0SEED000000000000BRD001",
		"dmId":         "01J0SEED000000000000DM0001",
		"eventId":      "01J0SEED000000000000EVT001",
		"grantId":      "01J0SEED000000000000PGR001",
		"key":          "report.last_sent_at",
		"memberId":     "01J0SEED0000000000000B0T01",
		"memberKind":   "bot",
		"postId":       "01J0SEED000000000000PST001",
		"slotId":       "turn.clock",
		"topicId":      "01J0SEED000000000000TOP001",
		"transferId":   "01J0SEED000000000000XFR001",
	}

	leakSet := map[string]struct{}{
		AccountAcmeID:     {},
		"Acme Robotics":   {},
		"owner@acme.test": {},
		"admin@acme.test": {},
		"acme-host-01":    {},
		"Atlas box":       {},
		"acme/acme-crm":   {},
	}

	entityToParam := map[string]string{
		"bots":                   "botId",
		"channels":               "channelId",
		"conversations":          "conversationId",
		"runs":                   "runId",
		"approvals":              "approvalId",
		"routines":               "routineId",
		"skills":                 "skillId",
		"mcp_servers":            "serverId",
		"devices":                "deviceId",
		"computers":              "computerId",
		"knowledge_entries":      "entryId",
		"webhook_endpoints":      "endpointId",
		"teach_recordings":       "sessionId",
		"publishers":             "publisherId",
		"model_profiles":         "profileId",
		"account_model_policies": "overrideId",
		"browser_backends":       "backendId",
		"notifications":          "notificationId",
	}

	firstSeen := make(map[string]bool)

	for _, de := range entries {
		name := de.Name()
		if de.IsDir() || !strings.HasSuffix(name, ".yaml") || name == "000-index.yaml" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(manifestDir, name))
		if err != nil {
			return nil, fmt.Errorf("read seed manifest %s: %w", name, err)
		}
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse seed manifest %s: %w", name, err)
		}

		inspectRecords := func(entity string, recs []any) {
			for _, item := range recs {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				acct, _ := m["account_id"].(string)
				id, _ := m["id"].(string)
				recName, _ := m["name"].(string)
				isAcme := acct == AccountAcmeID || strings.Contains(id, "ACME") || acct == "01J000000000000000000ACME1" || acct == "01J0ACME000000000000000001"
				if !isAcme {
					continue
				}
				if id != "" && len(id) >= 16 {
					leakSet[id] = struct{}{}
				}
				if recName != "" && len(recName) >= 4 && !strings.EqualFold(recName, "free") && !strings.EqualFold(recName, "team") {
					leakSet[recName] = struct{}{}
				}
				if paramKey, mapped := entityToParam[entity]; mapped && id != "" && !firstSeen[paramKey] {
					paramIDs[paramKey] = id
					firstSeen[paramKey] = true
				}
			}
		}

		if topEntity, ok := doc["entity"].(string); ok {
			if recs, ok := doc["records"].([]any); ok {
				inspectRecords(topEntity, recs)
			}
		}
		if sections, ok := doc["sections"].([]any); ok {
			for _, secRaw := range sections {
				sec, ok := secRaw.(map[string]any)
				if !ok {
					continue
				}
				secEnt, _ := sec["entity"].(string)
				if recs, ok := sec["records"].([]any); ok {
					inspectRecords(secEnt, recs)
				}
			}
		}
	}

	// Ensure every seeded param ULID (length >= 16) is also tracked in LeakTokens.
	for k, v := range paramIDs {
		if k != "adminId" && len(v) >= 16 {
			leakSet[v] = struct{}{}
		}
	}

	leaks := make([]string, 0, len(leakSet))
	for tok := range leakSet {
		leaks = append(leaks, tok)
	}
	sort.Strings(leaks)

	return &SeededAcmeCatalog{
		ParamIDs:   paramIDs,
		LeakTokens: leaks,
	}, nil
}

// ResolvePath substitutes every `{param}` in op.PathTemplate with the seeded
// acme resource ID from cat.
func (cat *SeededAcmeCatalog) ResolvePath(op PathOperation) (string, error) {
	var missing []string
	resolved := pathParamRe.ReplaceAllStringFunc(op.PathTemplate, func(match string) string {
		param := strings.TrimSuffix(strings.TrimPrefix(match, "{"), "}")
		if param == "id" && strings.HasPrefix(op.PathTemplate, "/scim/v2/Users/") {
			if val, ok := cat.ParamIDs["userId"]; ok && val != "" {
				return val
			}
		}
		val, ok := cat.ParamIDs[param]
		if !ok || val == "" {
			missing = append(missing, param)
			return match
		}
		return val
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("operation %s missing seeded acme ID for params %v", op.OperationID, missing)
	}
	return resolved, nil
}

// FindLeakedToken scans body for any seeded acme ID or name. Returns the first
// leaked token if found.
func (cat *SeededAcmeCatalog) FindLeakedToken(body string) (string, bool) {
	for _, tok := range cat.LeakTokens {
		if tok != "" && strings.Contains(body, tok) {
			return tok, true
		}
	}
	return "", false
}

// LoadOpenAPIPathIDOperations parses every path document under api/openapi/paths/*.yaml
// and returns all operations whose path template contains at least one `{param}`.
func LoadOpenAPIPathIDOperations(repoRoot string) ([]PathOperation, error) {
	pathsDir := filepath.Join(repoRoot, "api", "openapi", "paths")
	entries, err := os.ReadDir(pathsDir)
	if err != nil {
		return nil, fmt.Errorf("read openapi paths dir %s: %w", pathsDir, err)
	}

	httpMethods := map[string]bool{
		"get": true, "post": true, "put": true, "patch": true, "delete": true,
	}

	var ops []PathOperation
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".yaml") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(pathsDir, de.Name()))
		if err != nil {
			return nil, fmt.Errorf("read openapi path file %s: %w", de.Name(), err)
		}
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse openapi path file %s: %w", de.Name(), err)
		}
		for route, methodsRaw := range doc {
			if !strings.Contains(route, "{") {
				continue
			}
			methods, ok := methodsRaw.(map[string]any)
			if !ok {
				continue
			}
			matches := pathParamRe.FindAllStringSubmatch(route, -1)
			params := make([]string, 0, len(matches))
			for _, m := range matches {
				params = append(params, m[1])
			}
			for mName, specRaw := range methods {
				if !httpMethods[strings.ToLower(mName)] {
					continue
				}
				spec, ok := specRaw.(map[string]any)
				if !ok {
					continue
				}
				opID, _ := spec["operationId"].(string)
				status, _ := spec["x-status"].(string)
				pubReason, _ := spec["x-public-reason"].(string)
				var obj, act string
				if authzRaw, ok := spec["x-authz"].(map[string]any); ok {
					obj, _ = authzRaw["obj"].(string)
					act, _ = authzRaw["act"].(string)
				}
				isPublic := pubReason != ""
				if sec, ok := spec["security"].([]any); ok && len(sec) == 0 {
					isPublic = true
				}
				op := PathOperation{
					OperationID:  opID,
					Method:       strings.ToUpper(mName),
					PathTemplate: route,
					Params:       params,
					Status:       status,
					AuthzObj:     obj,
					AuthzAct:     act,
					PublicReason: pubReason,
					IsPublic:     isPublic,
				}
				op.Scope = ClassifyRouteScope(op)
				ops = append(ops, op)
			}
		}
	}

	sort.Slice(ops, func(i, j int) bool {
		if ops[i].OperationID != ops[j].OperationID {
			return ops[i].OperationID < ops[j].OperationID
		}
		return ops[i].PathTemplate < ops[j].PathTemplate
	})
	return ops, nil
}

// CheckPathIDCoverage enforces VER-ISOLATION AC-2: every OpenAPI operation
// with a path ID must have an executed isolation case. Returns an error naming
// every missing operationId.
func CheckPathIDCoverage(ops []PathOperation, covered map[string]bool) error {
	var missing []string
	for _, op := range ops {
		if !covered[op.OperationID] {
			missing = append(missing, op.OperationID)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("VER-ISOLATION coverage gap: missing isolation case(s) for operationId(s): %s", strings.Join(missing, ", "))
	}
	return nil
}
