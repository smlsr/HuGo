package link_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ttec-digital-humanify/ssokit"
	"github.com/ttec-digital-humanify/ssokit/link"
	"github.com/ttec-digital-humanify/ssokit/memstore"
)

var now = time.Date(2026, 9, 21, 11, 45, 0, 0, time.UTC)

func agent() sso.Identity {
	return sso.Identity{IDP: "okta", Subject: "00u1agent1", Email: "Agent1@Acme.example", EmailTrusted: true, Groups: []string{"Agents"}}
}

func newLinker(t *testing.T, dir *memstore.Directory, policy link.ScopePolicy, org string) *link.Linker {
	t.Helper()
	l, err := link.New(link.Config{Directory: dir, Policy: policy, Org: org, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func actions(evs []link.Event) []string {
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.Action)
	}
	return out
}

func Test_first_login_binds_by_verified_email_and_syncs_groups(t *testing.T) {
	dir := memstore.NewDirectory()
	dir.PutAccount(link.Account{ID: "u1", Org: "acme", Tenant: "acme-retail", Active: true, SSO: true}, "agent1@acme.example")
	dir.PutGroupRole(link.GroupRole{Org: "acme", IDP: "okta", Group: "Agents", Role: "agent", ScopeType: "tenant", ScopeID: "acme-retail"})
	l := newLinker(t, dir, link.AllowAll, "")

	got, err := l.Link(context.Background(), agent())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "u1" || got[0].Subject != "00u1agent1" || got[0].IDP != "okta" {
		t.Fatalf("linked = %+v, want u1 bound to okta/00u1agent1", got)
	}
	if len(got[0].Grants) != 1 || got[0].Grants[0].GrantedBy != "sso:okta" || got[0].Grants[0].ID == "" {
		t.Fatalf("grants = %+v, want one sso:okta grant", got[0].Grants)
	}
	if !slices.Equal(dir.Groups("u1", "okta"), []string{"Agents"}) {
		t.Fatalf("groups = %v", dir.Groups("u1", "okta"))
	}
	if at, ok := dir.LastLogin("u1"); !ok || !at.Equal(now) {
		t.Fatal("last login not stamped")
	}
	evs := dir.Events()
	if !slices.Equal(actions(evs), []string{link.ActionBound, link.ActionGranted}) || evs[0].Tenant != "acme-retail" || evs[0].After["idp_subject"] != "00u1agent1" {
		t.Fatalf("events = %+v", evs)
	}

	again, err := l.Link(context.Background(), agent())
	if err != nil || len(again) != 1 || len(again[0].Grants) != 1 {
		t.Fatalf("second login = %+v, %v; want the same single grant", again, err)
	}
	if len(dir.Events()) != 2 {
		t.Fatal("an unchanged second login wrote audit rows")
	}
}

func Test_unknown_and_inactive_are_refused_and_nobody_is_provisioned(t *testing.T) {
	dir := memstore.NewDirectory()
	l := newLinker(t, dir, link.AllowAll, "")
	if _, err := l.Link(context.Background(), agent()); !errors.Is(err, link.ErrUnknownUser) {
		t.Fatalf("unknown: %v", err)
	}
	if evs := dir.Events(); len(evs) != 1 || evs[0].Action != link.ActionUnknownUser || evs[0].Org != "*" || evs[0].UserID != "unknown" {
		t.Fatalf("unknown-user audit = %+v", evs)
	}
	if _, err := dir.Account(context.Background(), "u1"); !errors.Is(err, link.ErrNotFound) {
		t.Fatal("an account was provisioned")
	}
	dir.PutAccount(link.Account{ID: "u1", Org: "acme", Active: false, SSO: true}, "agent1@acme.example")
	if _, err := l.Link(context.Background(), agent()); !errors.Is(err, link.ErrNoActiveAccount) {
		t.Fatalf("inactive: %v", err)
	}
}

func Test_email_never_matches_when_unverified_bound_to_another_subject_or_not_sso(t *testing.T) {
	dir := memstore.NewDirectory()
	dir.PutAccount(link.Account{ID: "bound", Org: "acme", Active: true, SSO: true, IDP: "okta", Subject: "someone-else"}, "agent1@acme.example")
	dir.PutAccount(link.Account{ID: "pw", Org: "acme", Active: true, SSO: false}, "agent1@acme.example")
	dir.PutAccount(link.Account{ID: "entra", Org: "acme", Active: true, SSO: true, IDP: "entra"}, "agent1@acme.example")
	l := newLinker(t, dir, link.AllowAll, "")
	if _, err := l.Link(context.Background(), agent()); !errors.Is(err, link.ErrUnknownUser) {
		t.Fatalf("got %v, want ErrUnknownUser: no account may be matched", err)
	}
	dir.PutAccount(link.Account{ID: "free", Org: "acme", Active: true, SSO: true}, "agent1@acme.example")
	untrusted := agent()
	untrusted.EmailTrusted = false
	if _, err := l.Link(context.Background(), untrusted); !errors.Is(err, link.ErrUnknownUser) {
		t.Fatalf("unverified e-mail matched: %v", err)
	}
}

func Test_org_restriction_and_multiple_accounts(t *testing.T) {
	dir := memstore.NewDirectory()
	dir.PutAccount(link.Account{ID: "a", Org: "acme", Active: true, SSO: true, IDP: "okta", Subject: "00u1agent1"})
	dir.PutAccount(link.Account{ID: "b", Org: "acme", Active: true, SSO: true}, "agent1@acme.example")
	dir.PutAccount(link.Account{ID: "c", Org: "other", Active: true, SSO: true}, "agent1@acme.example")
	got, err := newLinker(t, dir, link.AllowAll, "acme").Link(context.Background(), agent())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("linked = %+v, want a (by subject) then b (by e-mail), not c (other org)", got)
	}
}

type racingDir struct{ *memstore.Directory }

func (racingDir) BindSubject(context.Context, string, string, string, link.Event) (bool, error) {
	return false, nil
}

func Test_bind_race_is_refused(t *testing.T) {
	dir := memstore.NewDirectory()
	dir.PutAccount(link.Account{ID: "u1", Org: "acme", Active: true, SSO: true}, "agent1@acme.example")
	l, err := link.New(link.Config{Directory: racingDir{dir}, Policy: link.AllowAll})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Link(context.Background(), agent()); !errors.Is(err, link.ErrBindRace) {
		t.Fatalf("got %v, want ErrBindRace", err)
	}
}

func Test_sync_only_touches_grants_it_wrote_and_obeys_the_policy(t *testing.T) {
	dir := memstore.NewDirectory()
	dir.PutAccount(link.Account{ID: "u1", Org: "acme", Active: true, SSO: true, IDP: "okta", Subject: "00u1agent1", Grants: []link.Grant{
		{ID: "manual", Role: "team_lead", ScopeType: "team", ScopeID: "team-a", GrantedBy: "u:shawn"},
		{ID: "sso-old", Role: "agent", ScopeType: "tenant", ScopeID: "old", GrantedBy: "sso:okta"},
	}})
	dir.PutGroupRole(link.GroupRole{Org: "acme", IDP: "okta", Group: "Agents", Role: "lob_manager", ScopeType: "lob", ScopeID: "demo"})
	dir.PutGroupRole(link.GroupRole{Org: "acme", IDP: "okta", Group: "Agents", Role: "platform_admin", ScopeType: "platform", ScopeID: "*"})
	noPlatform := func(_ context.Context, _ string, m link.GroupRole) (bool, error) {
		return m.ScopeType != "platform", nil
	}
	got, err := newLinker(t, dir, noPlatform, "").Link(context.Background(), agent())
	if err != nil {
		t.Fatal(err)
	}
	var ids, roles []string
	for _, g := range got[0].Grants {
		ids, roles = append(ids, g.ID), append(roles, g.Role)
	}
	if !slices.Contains(ids, "manual") || slices.Contains(ids, "sso-old") || !slices.Contains(roles, "lob_manager") || slices.Contains(roles, "platform_admin") {
		t.Fatalf("grants = %+v: keep manual, drop sso-old, add lob_manager, never platform_admin", got[0].Grants)
	}
	evs := dir.Events()
	if !slices.Equal(actions(evs), []string{link.ActionGranted, link.ActionRevoked}) || evs[1].Before["scope_id"] != "old" {
		t.Fatalf("events = %+v", evs)
	}

	boom := errors.New("policy store down")
	_, err = newLinker(t, dir, func(context.Context, string, link.GroupRole) (bool, error) { return false, boom }, "").Link(context.Background(), agent())
	if !errors.Is(err, boom) {
		t.Fatalf("policy error = %v, want it to abort the login", err)
	}
}

func Test_new_needs_directory_and_policy(t *testing.T) {
	if _, err := link.New(link.Config{Directory: memstore.NewDirectory()}); err == nil {
		t.Fatal("New accepted no policy")
	}
	if _, err := link.New(link.Config{Policy: link.AllowAll}); err == nil {
		t.Fatal("New accepted no directory")
	}
}
