package seedmodels_test

import (
	"testing"

	seedmodels "github.com/hugo-ai/hugo/seed/seed-models"
)

func TestAC1_ValidateDirAndManifestOrder(t *testing.T) {
	seedmodels.RunAC1ValidateDirAndManifestOrder(t)
}

func TestAC2_TwoConsecutiveRunsIdempotent(t *testing.T) {
	seedmodels.RunAC2TwoConsecutiveRunsIdempotent(t)
}

func TestAC3_ResetReloadsWithoutFKViolations(t *testing.T) {
	seedmodels.RunAC3ResetReloadsWithoutFKViolations(t)
}

func TestAC4_GovernanceInvariantsAndCrossTenantIsolation(t *testing.T) {
	seedmodels.RunAC4GovernanceInvariantsAndCrossTenantIsolation(t)
}
