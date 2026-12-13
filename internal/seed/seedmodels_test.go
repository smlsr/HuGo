package seed_test

import (
	"testing"

	seedmodels "github.com/hugo-ai/hugo/seed/seed-models"
)

func TestCAPMDLSEED_AC1_ValidateDirAndManifestOrder(t *testing.T) {
	seedmodels.RunAC1ValidateDirAndManifestOrder(t)
}

func TestCAPMDLSEED_AC2_TwoConsecutiveRunsIdempotent(t *testing.T) {
	seedmodels.RunAC2TwoConsecutiveRunsIdempotent(t)
}

func TestCAPMDLSEED_AC3_ResetReloadsWithoutFKViolations(t *testing.T) {
	seedmodels.RunAC3ResetReloadsWithoutFKViolations(t)
}

func TestCAPMDLSEED_AC4_GovernanceInvariantsAndCrossTenantIsolation(t *testing.T) {
	seedmodels.RunAC4GovernanceInvariantsAndCrossTenantIsolation(t)
}
