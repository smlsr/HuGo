package matrix

import (
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	casbinconfig "github.com/hugo-ai/hugo/config/casbin"
)

// TestPlatformAdminOperationsMatrixCoverage verifies that every one of the 10
// CAP-PLAT-ADMIN-STORE-API operations in api/gen/authz.gen.go maps cleanly into
// Casbin policy.csv allowing ONLY role:operator in platform domain "*" and
// denying every tenant role in both acct:acme and "*".
func TestPlatformAdminOperationsMatrixCoverage(t *testing.T) {
	ev, err := NewSeededRoleEvaluator(casbinconfig.ModelConf, casbinconfig.PolicyCSV)
	if err != nil {
		t.Fatalf("NewSeededRoleEvaluator: %v", err)
	}

	ops := []struct {
		opID string
		obj  string
		act  string
	}{
		{"getPlatformMaintenance", "platform_maintenance", "read"},
		{"putPlatformMaintenance", "platform_maintenance", "write"},
		{"listPlatformAdmins", "platform_admin", "read"},
		{"createPlatformAdmin", "platform_admin", "write"},
		{"updatePlatformAdmin", "platform_admin", "write"},
		{"removePlatformAdmin", "platform_admin", "admin"},
		{"listPlatformSecrets", "platform_secret", "read"},
		{"createPlatformSecret", "platform_secret", "write"},
		{"rotatePlatformSecret", "platform_secret", "write"},
		{"revokePlatformSecret", "platform_secret", "admin"},
		{"getPlatformBifrostStatus", "platform_bifrost", "read"},
		{"getPlatformBifrostConfig", "platform_bifrost", "read"},
		{"putPlatformBifrostConfig", "platform_bifrost", "write"},
		{"validatePlatformBifrostConfig", "platform_bifrost", "write"},
		{"reloadPlatformBifrostConfig", "platform_bifrost", "admin"},
		{"restartPlatformBifrost", "platform_bifrost", "admin"},
		{"listPlatformBifrostProviders", "platform_bifrost", "read"},
		{"putPlatformBifrostProviderSecret", "platform_bifrost", "write"},
		{"revokePlatformBifrostProviderSecret", "platform_bifrost", "admin"},
		{"testPlatformBifrostProvider", "platform_bifrost", "read"},
		{"getPlatformOtelStatus", "platform_otel", "read"},
		{"getPlatformOtelConfig", "platform_otel", "read"},
		{"putPlatformOtelConfig", "platform_otel", "write"},
		{"validatePlatformOtelConfig", "platform_otel", "write"},
		{"reloadPlatformOtelConfig", "platform_otel", "admin"},
		{"restartPlatformOtel", "platform_otel", "admin"},
		{"listPlatformPlans", "platform_plan", "read"},
		{"createPlatformPlan", "platform_plan", "write"},
		{"updatePlatformPlan", "platform_plan", "write"},
		{"listPlatformPipelinePrompts", "platform_pipeline", "read"},
		{"publishPlatformPipelinePrompts", "platform_pipeline", "write"},
		{"getPlatformPipelinePromptVersion", "platform_pipeline", "read"},
		{"restorePlatformPipelinePromptVersion", "platform_pipeline", "write"},
	}

	tenantRoles := []string{"owner", "admin", "member", "viewer", "approver"}

	for _, op := range ops {
		op := op
		t.Run(op.opID, func(t *testing.T) {
			req, ok := gen.LookupOperationAuthz(op.opID)
			if !ok {
				t.Fatalf("operation %q missing from api/gen/authz.gen.go", op.opID)
			}
			if req.Obj != op.obj || req.Act != op.act {
				t.Fatalf("LookupOperationAuthz(%q) = (%s, %s), want (%s, %s)", op.opID, req.Obj, req.Act, op.obj, op.act)
			}
			if !ev.Enforce("user:operator", "*", req.Obj, req.Act) {
				t.Fatalf("role:operator denied (%s, %s) in domain *", req.Obj, req.Act)
			}
			for _, role := range tenantRoles {
				if ev.Enforce("user:"+role, "acct:acme", req.Obj, req.Act) {
					t.Errorf("tenant role %s allowed (%s, %s) in acct:acme, want deny", role, req.Obj, req.Act)
				}
				if ev.Enforce("user:"+role, "*", req.Obj, req.Act) {
					t.Errorf("tenant role %s allowed (%s, %s) in domain *, want deny", role, req.Obj, req.Act)
				}
			}
		})
	}
}
