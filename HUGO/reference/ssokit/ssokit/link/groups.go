package link

import (
	"context"
	"fmt"
	"slices"
	"time"
)

type grantKey struct{ role, scope, id string }

func keyOf(g Grant) grantKey { return grantKey{g.Role, g.ScopeType, g.ScopeID} }

// planSync works out what the sync of a to groups changes. desired is the grants the mappings of
// groups give. The sync adds a desired grant the user lacks and removes the grants it made
// earlier (GrantedBy(idp)) that no mapping gives any more. A grant with any other GrantedBy is
// never touched, and one that already exists under another GrantedBy is not added twice.
func planSync(a Account, idp string, groups []string, desired []Grant, now time.Time, newID func(time.Time) string) SyncPlan {
	plan := SyncPlan{UserID: a.ID, IDP: idp, Groups: groups}
	owner := GrantedBy(idp)
	have := map[grantKey]bool{}
	want := map[grantKey]bool{}
	for _, g := range a.Grants {
		have[keyOf(g)] = true
	}
	for _, g := range desired {
		want[keyOf(g)] = true
	}
	for _, g := range desired {
		if have[keyOf(g)] {
			continue
		}
		have[keyOf(g)] = true
		g.ID = newID(now)
		g.GrantedBy = owner
		g.GrantedAt = now
		plan.Add = append(plan.Add, g)
		plan.Events = append(plan.Events, grantEvent(a, ActionGranted, g, now, newID))
	}
	for _, g := range a.Grants {
		if g.GrantedBy == owner && !want[keyOf(g)] {
			plan.Remove = append(plan.Remove, g)
			plan.Events = append(plan.Events, grantEvent(a, ActionRevoked, g, now, newID))
		}
	}
	return plan
}

func grantEvent(a Account, action string, g Grant, at time.Time, newID func(time.Time) string) Event {
	body := map[string]string{"role": g.Role, "scope_type": g.ScopeType, "scope_id": g.ScopeID, "granted_by": g.GrantedBy}
	ev := Event{ID: newID(at), Org: a.Org, Tenant: a.Tenant, UserID: a.ID, Action: action, Actor: a.ID, At: at}
	if action == ActionGranted {
		ev.After = body
	} else {
		ev.Before = body
	}
	return ev
}

// mappedGrants are the grants the mappings of groups give a user of org, each admitted by the
// ScopePolicy. A row for another org, idp or group is ignored whatever the Directory returned.
func (l *Linker) mappedGrants(ctx context.Context, org, idp string, groups []string) ([]Grant, error) {
	if len(groups) == 0 {
		return nil, nil
	}
	rows, err := l.dir.GroupRoles(ctx, org, idp, groups)
	if err != nil {
		return nil, fmt.Errorf("link: group roles: %w", err)
	}
	var out []Grant
	for _, m := range rows {
		if m.Org != org || m.IDP != idp || !slices.Contains(groups, m.Group) {
			continue
		}
		ok, err := l.policy(ctx, org, m)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, Grant{Role: m.Role, ScopeType: m.ScopeType, ScopeID: m.ScopeID})
		}
	}
	return out, nil
}

// syncGroups replaces a's groups at idp with groups and brings the grants the sync owns in line
// with the mappings. The same groups twice change nothing the second time.
func (l *Linker) syncGroups(ctx context.Context, a Account, idp string, groups []string) error {
	desired, err := l.mappedGrants(ctx, a.Org, idp, groups)
	if err != nil {
		return err
	}
	plan := planSync(a, idp, groups, desired, l.clock(), l.newID)
	if err := l.dir.ApplySync(ctx, plan); err != nil {
		return fmt.Errorf("link: sync groups of %s: %w", a.ID, err)
	}
	return nil
}
