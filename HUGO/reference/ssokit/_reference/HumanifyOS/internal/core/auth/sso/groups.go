package sso

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"bitbucket.org/ttec/humanifyos/internal/core/store"
	"bitbucket.org/ttec/humanifyos/pkg/common"
	"bitbucket.org/ttec/humanifyos/pkg/common/models"
	"bitbucket.org/ttec/humanifyos/pkg/lib/sso/link"
)

// GrantedByPrefix starts the granted_by of every grant the sync owns: "sso:<idp>".
const GrantedByPrefix = link.GrantedByPrefix

// Audit actions the SSO login writes to core_change_log.
const (
	ChangeSSOBound       = link.ActionBound
	ChangeSSOUnknownUser = link.ActionUnknownUser
	ChangeRoleGranted    = link.ActionGranted
	ChangeRoleRevoked    = link.ActionRevoked
)

// SyncPlan is one user's group sync as Repo.ApplySync applies it.
type SyncPlan struct {
	UserID string
	IDP    string
	Groups []string
	Add    []models.CoreUserRole
	Remove []models.CoreUserRole
	// Changes are the audit rows of Add and Remove.
	Changes []models.CoreChangeLog
}

// GrantedBy is the granted_by of the grants synced from idp.
func GrantedBy(idp string) string { return link.GrantedBy(idp) }

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// scopeAllowed is CORE's link.ScopePolicy: the sync never grants platform scope, an enterprise
// scope other than the user's own, or a tenant of another enterprise, whatever a mapping row says.
func (s *Service) scopeAllowed(ctx context.Context, eid string, m link.GroupRole) (bool, error) {
	switch common.GrantScopeType(m.ScopeType) {
	case common.GrantScopeTypePlatform:
		return false, nil
	case common.GrantScopeTypeEnterprise:
		return m.ScopeID == eid, nil
	case common.GrantScopeTypeTenant:
		owner, err := s.repo.TenantEnterprise(ctx, m.ScopeID)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("sso: tenant %s: %w", m.ScopeID, err)
		}
		return owner == eid, nil
	case common.GrantScopeTypeProgram, common.GrantScopeTypeLob, common.GrantScopeTypeTeam:
		return strings.TrimSpace(m.ScopeID) != "", nil
	}
	return false, nil
}
