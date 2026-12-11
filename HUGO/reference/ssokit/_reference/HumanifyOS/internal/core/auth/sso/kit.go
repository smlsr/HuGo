package sso

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/datatypes"

	"bitbucket.org/ttec/humanifyos/internal/core/auth"
	"bitbucket.org/ttec/humanifyos/internal/core/store"
	"bitbucket.org/ttec/humanifyos/pkg/common"
	"bitbucket.org/ttec/humanifyos/pkg/common/models"
	"bitbucket.org/ttec/humanifyos/pkg/lib/sso/link"
)

// directory is link.Directory over Repo: core_user, core_user_auth, core_user_role,
// core_sso_group_role, core_user_sso_group and core_change_log. Every link.Account carries the
// auth.Account it was read from in Host.
type directory struct{ repo Repo }

var _ link.Directory = directory{}

func notFound(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return link.ErrNotFound
	}
	return err
}

func toLink(a auth.Account) link.Account {
	grants := make([]link.Grant, 0, len(a.Roles))
	for _, g := range a.Roles {
		grants = append(grants, link.Grant{
			ID: g.GrantID, Role: string(g.Role), ScopeType: string(g.ScopeType), ScopeID: g.ScopeID,
			GrantedBy: derefStr(g.GrantedBy), GrantedAt: g.GrantedAt,
		})
	}
	return link.Account{
		ID: a.User.UserID, Org: a.User.EnterpriseID, Tenant: a.Tenant, Active: a.Active(),
		SSO: a.HasAuth && a.Auth.AuthType == common.AuthTypeSSO,
		IDP: derefStr(a.Auth.Idp), Subject: derefStr(a.Auth.IdpSubject),
		Grants: grants, Host: a,
	}
}

func toRole(userID string, g link.Grant) models.CoreUserRole {
	by := g.GrantedBy
	return models.CoreUserRole{
		GrantID: g.ID, UserID: userID, Role: common.Role(g.Role), ScopeType: common.GrantScopeType(g.ScopeType),
		ScopeID: g.ScopeID, GrantedBy: &by, GrantedAt: g.GrantedAt,
	}
}

func toChange(ev link.Event) models.CoreChangeLog {
	c := models.CoreChangeLog{
		LogID: ev.ID, EnterpriseID: ev.Org, EntityType: "core_user", EntityID: ev.UserID,
		Action: ev.Action, Actor: ev.Actor, At: ev.At,
	}
	if ev.Tenant != "" {
		t := ev.Tenant
		c.TenantID = &t
	}
	if ev.Before != nil {
		c.Before = jsonOf(ev.Before)
	}
	if ev.After != nil {
		c.After = jsonOf(ev.After)
	}
	return c
}

func jsonOf(v any) datatypes.JSON {
	b, _ := json.Marshal(v)
	return datatypes.JSON(b)
}

func (d directory) AccountBySubject(ctx context.Context, idp, subject string) (link.Account, error) {
	a, err := d.repo.AccountBySubject(ctx, idp, subject)
	if err != nil {
		return link.Account{}, notFound(err)
	}
	return toLink(a), nil
}

func (d directory) AccountsByLogin(ctx context.Context, idp, login string) ([]link.Account, error) {
	accts, err := d.repo.AccountsByLogin(ctx, idp, login)
	if err != nil {
		return nil, notFound(err)
	}
	out := make([]link.Account, 0, len(accts))
	for _, a := range accts {
		out = append(out, toLink(a))
	}
	return out, nil
}

func (d directory) Account(ctx context.Context, id string) (link.Account, error) {
	a, err := d.repo.Account(ctx, id)
	if err != nil {
		return link.Account{}, notFound(err)
	}
	return toLink(a), nil
}

func (d directory) BindSubject(ctx context.Context, id, idp, subject string, ev link.Event) (bool, error) {
	return d.repo.BindSubject(ctx, id, idp, subject, toChange(ev))
}

func (d directory) GroupRoles(ctx context.Context, org, idp string, groups []string) ([]link.GroupRole, error) {
	rows, err := d.repo.GroupRoles(ctx, org, idp, groups)
	if err != nil {
		return nil, err
	}
	out := make([]link.GroupRole, 0, len(rows))
	for _, r := range rows {
		out = append(out, link.GroupRole{
			Org: r.EnterpriseID, IDP: r.Idp, Group: r.GroupName,
			Role: string(r.Role), ScopeType: string(r.ScopeType), ScopeID: r.ScopeID,
		})
	}
	return out, nil
}

func (d directory) ApplySync(ctx context.Context, plan link.SyncPlan) error {
	out := SyncPlan{UserID: plan.UserID, IDP: plan.IDP, Groups: plan.Groups}
	for _, g := range plan.Add {
		out.Add = append(out.Add, toRole(plan.UserID, g))
	}
	for _, g := range plan.Remove {
		out.Remove = append(out.Remove, toRole(plan.UserID, g))
	}
	for _, ev := range plan.Events {
		out.Changes = append(out.Changes, toChange(ev))
	}
	return d.repo.ApplySync(ctx, out)
}

func (d directory) TouchLogin(ctx context.Context, id string, at time.Time) error {
	return d.repo.TouchLogin(ctx, id, at)
}

func (d directory) AppendEvent(ctx context.Context, ev link.Event) error {
	return d.repo.AppendChange(ctx, toChange(ev))
}
