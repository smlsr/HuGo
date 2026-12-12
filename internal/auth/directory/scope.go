// Package directory implements ssokit's link.Directory and link.ScopePolicy
// over HUGO's PostgreSQL/SQLite core and audit tables (`users`, `memberships`,
// `grants`, `sso_group_mappings`, and `audit_events`).
package directory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/ttec-digital-humanify/ssokit/link"

	authzload "github.com/hugo-ai/hugo/internal/authz/load"
)

const (
	// ScopeTypeAccount is the sole tenant scope_type permitted for SSO group
	// mappings per docs/spec/AUTH-TENANCY.md §3.
	ScopeTypeAccount = "acct"

	roleSubjectPrefix = "role:"
	platformObject    = "platform"
	policyEffectAllow = "allow"
	wildcardScope     = "*"
)

// ErrEmptyPolicyRoles is returned when a policy CSV contains no tenant-assignable
// roles.
var ErrEmptyPolicyRoles = errors.New("directory: policy contains no tenant-assignable roles")

// ScopePolicyChecker validates every sso_group_mappings row before ssokit's
// Linker converts it into a grant. It enforces docs/spec/AUTH-TENANCY.md §3-§4:
//   - No platform or wildcard (`*`) scope from a mapping (`scope_type == "acct"`).
//   - Own account only (`m.Org == org` and `m.ScopeID == org`).
//   - Role must exist as a tenant-assignable allow role in `config/casbin/policy.csv`
//     (any role holding `platform` permissions in `policy.csv` is excluded so a
//     tenant group mapping can never grant platform-level privileges).
type ScopePolicyChecker struct {
	allowedRoles  map[string]struct{}
	allowedSorted []string
}

// DefaultScopePolicy parses the embedded `config/casbin/policy.csv` and returns
// a ScopePolicyChecker enforcing HUGO's tenant role and scope vocabulary.
func DefaultScopePolicy() (*ScopePolicyChecker, error) {
	rules, err := authzload.ParseDefaultPolicy()
	if err != nil {
		return nil, fmt.Errorf("directory: parse default casbin policy: %w", err)
	}
	return NewScopePolicy(rules)
}

// NewScopePolicyFromCSV parses a Casbin policy CSV stream and returns a
// ScopePolicyChecker derived strictly from its `p` rules.
func NewScopePolicyFromCSV(r io.Reader) (*ScopePolicyChecker, error) {
	rules, err := authzload.ParsePolicy(r)
	if err != nil {
		return nil, fmt.Errorf("directory: parse casbin policy csv: %w", err)
	}
	return NewScopePolicy(rules)
}

// NewScopePolicy derives the tenant-assignable role set from parsed Casbin `p`
// rows without hard-coding role names. Roles with any `platform` object rule
// are excluded so no account-level SSO group mapping can escalate to platform
// scope.
func NewScopePolicy(rules []authzload.PolicyRow) (*ScopePolicyChecker, error) {
	allRoles := make(map[string]struct{})
	platformRoles := make(map[string]struct{})

	for _, r := range rules {
		if !strings.HasPrefix(r.Sub, roleSubjectPrefix) {
			continue
		}
		roleName := strings.TrimPrefix(r.Sub, roleSubjectPrefix)
		if roleName == "" || strings.TrimSpace(roleName) != roleName {
			continue
		}
		if r.Eft == policyEffectAllow {
			allRoles[roleName] = struct{}{}
		}
		if r.Obj == platformObject {
			platformRoles[roleName] = struct{}{}
		}
	}

	allowed := make(map[string]struct{}, len(allRoles))
	sorted := make([]string, 0, len(allRoles))
	for roleName := range allRoles {
		if _, isPlatform := platformRoles[roleName]; isPlatform {
			continue
		}
		allowed[roleName] = struct{}{}
		sorted = append(sorted, roleName)
	}
	if len(allowed) == 0 {
		return nil, ErrEmptyPolicyRoles
	}
	sort.Strings(sorted)

	return &ScopePolicyChecker{
		allowedRoles:  allowed,
		allowedSorted: sorted,
	}, nil
}

// Allow implements link.ScopePolicy. It returns (true, nil) only when m targets
// org's own account (`m.Org == org`, `m.ScopeType == "acct"`, `m.ScopeID == org`,
// no `*` or platform scope) and assigns a tenant role present in
// `config/casbin/policy.csv`.
func (p *ScopePolicyChecker) Allow(ctx context.Context, org string, m link.GroupRole) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	if p == nil || len(p.allowedRoles) == 0 {
		return false, nil
	}
	if org == "" || org == wildcardScope || strings.TrimSpace(org) != org || strings.Contains(org, wildcardScope) {
		return false, nil
	}
	if m.Org != org {
		return false, nil
	}
	if m.ScopeType != ScopeTypeAccount {
		return false, nil
	}
	if m.ScopeID == "" || m.ScopeID == wildcardScope || strings.Contains(m.ScopeID, wildcardScope) || m.ScopeID != org {
		return false, nil
	}
	if _, ok := p.allowedRoles[m.Role]; !ok {
		return false, nil
	}
	return true, nil
}

// PolicyFunc returns a link.ScopePolicy function bound to p.
func (p *ScopePolicyChecker) PolicyFunc() link.ScopePolicy {
	return p.Allow
}

// AllowedRoles returns a sorted copy of the tenant-assignable roles derived
// from `config/casbin/policy.csv`.
func (p *ScopePolicyChecker) AllowedRoles() []string {
	if p == nil {
		return nil
	}
	return slices.Clone(p.allowedSorted)
}
