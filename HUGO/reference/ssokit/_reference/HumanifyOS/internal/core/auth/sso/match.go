package sso

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"bitbucket.org/ttec/humanifyos/internal/core/auth"
	"bitbucket.org/ttec/humanifyos/internal/core/store"
	"bitbucket.org/ttec/humanifyos/pkg/common"
	"bitbucket.org/ttec/humanifyos/pkg/common/models"
)

// needsTenant reports whether a has no home tenant: no Client and no platform_admin grant. Such an
// account always gets the selection step, where SelectAccount names the tenant.
func needsTenant(a auth.Account) bool {
	return a.Tenant == "" && !slices.ContainsFunc(a.Roles, func(g models.CoreUserRole) bool { return g.Role == common.RolePlatformAdmin })
}

// loginLevel is the level an SSO session starts at: the LOB of the account's primary team, when
// its grants cover it (an agent's tenant grant covers the whole tenant, but the session is the
// agent's own LOB). The zero Level means the lowest level the grants cover.
func (s *Service) loginLevel(ctx context.Context, a auth.Account) (auth.Level, error) {
	if a.Tenant == "" {
		return auth.Level{}, nil
	}
	now := s.now()
	for _, t := range a.Teams {
		if !t.IsPrimary || (t.EffectiveTo != nil && !t.EffectiveTo.After(now)) {
			continue
		}
		lob, err := s.repo.TeamLOB(ctx, a.Tenant, t.TeamID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return auth.Level{}, fmt.Errorf("sso: primary team %s: %w", t.TeamID, err)
		}
		return auth.Level{Tenant: a.Tenant, Program: lob.ProgramID, SubTenant: lob.SubtenantID}, nil
	}
	return auth.Level{}, nil
}
