package inferencetiers_test

import (
	"context"
	"errors"
	"testing"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
)

// TestCR049_AC4_BlockedPlanBlocksAllInferenceTiers verifies CR-049 AC4 defense-in-depth:
// when an account is on the `blocked` plan, HuGo Cloud Inference, Team BYOK, AND
// Personal BYOK all fail closed with ErrAccountBlocked.
func TestCR049_AC4_BlockedPlanBlocksAllInferenceTiers(t *testing.T) {
	ctx := context.Background()
	st, db := openTestStore(t)

	const acctID = "01J00000000000000000BLK001"
	if err := db.Exec(
		`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		acctID, "Blocked Corp", "blocked-corp", corestore.BlockedPlanID, "org",
	).Error; err != nil {
		t.Fatalf("insert blocked account: %v", err)
	}

	gov, err := st.ResolveCloudInferenceGovernance(ctx, acctID)
	if err != nil {
		t.Fatalf("ResolveCloudInferenceGovernance: %v", err)
	}
	if gov.CloudInferenceEnabled || gov.PlanHugoInferenceEnabled || gov.PersonalTokensAllowed {
		t.Fatalf("expected all inference tiers disabled on blocked plan, got %+v", gov)
	}

	if err := st.EvaluateOrgInferenceAccess(ctx, acctID, "gpt-4o", nil); !errors.Is(err, inferencetiers.ErrAccountBlocked) {
		t.Fatalf("cloud inference err=%v want ErrAccountBlocked", err)
	}
	if err := st.EvaluateOrgInferenceAccess(ctx, acctID, "team_byok:openai/gpt-4o", nil); !errors.Is(err, inferencetiers.ErrAccountBlocked) {
		t.Fatalf("team_byok inference err=%v want ErrAccountBlocked", err)
	}
	if err := st.EvaluatePersonalByokAllowed(ctx, acctID); !errors.Is(err, inferencetiers.ErrAccountBlocked) {
		t.Fatalf("personal_byok err=%v want ErrAccountBlocked", err)
	}
}
