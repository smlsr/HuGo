// Package memstore implements every storage interface of the kit in memory: link.Directory and
// provider.Store. It is the reference for a database-backed implementation and what the tests and
// the example run on. It keeps nothing across restarts.
package memstore

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ttec-digital-humanify/ssokit/link"
	"github.com/ttec-digital-humanify/ssokit/provider"
)

// Directory is link.Directory in memory.
type Directory struct {
	mu         sync.Mutex
	accounts   map[string]link.Account
	logins     map[string][]string
	groupRoles []link.GroupRole
	groups     map[string][]string
	lastLogin  map[string]time.Time
	events     []link.Event
}

// NewDirectory returns an empty directory.
func NewDirectory() *Directory {
	return &Directory{
		accounts: map[string]link.Account{}, logins: map[string][]string{},
		groups: map[string][]string{}, lastLogin: map[string]time.Time{},
	}
}

var _ link.Directory = (*Directory)(nil)

// PutAccount adds or replaces a; logins are the names (e-mail, SSO login) it may be matched by.
func (d *Directory) PutAccount(a link.Account, logins ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.accounts[a.ID] = clone(a)
	folded := make([]string, 0, len(logins))
	for _, l := range logins {
		folded = append(folded, strings.ToLower(strings.TrimSpace(l)))
	}
	d.logins[a.ID] = folded
}

// PutGroupRole adds one group mapping.
func (d *Directory) PutGroupRole(m link.GroupRole) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.groupRoles = append(d.groupRoles, m)
}

// Events are the audit rows written so far.
func (d *Directory) Events() []link.Event {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.events)
}

// Groups are the stored IdP groups of an account at idp.
func (d *Directory) Groups(id, idp string) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.groups[id+"|"+idp])
}

// LastLogin is the account's last login stamp.
func (d *Directory) LastLogin(id string) (time.Time, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, ok := d.lastLogin[id]
	return t, ok
}

// AccountBySubject implements link.Directory.
func (d *Directory) AccountBySubject(_ context.Context, idp, subject string) (link.Account, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, id := range d.ids() {
		if a := d.accounts[id]; a.SSO && a.IDP == idp && a.Subject == subject {
			return clone(a), nil
		}
	}
	return link.Account{}, link.ErrNotFound
}

// AccountsByLogin implements link.Directory.
func (d *Directory) AccountsByLogin(_ context.Context, idp, login string) ([]link.Account, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	login = strings.ToLower(strings.TrimSpace(login))
	var out []link.Account
	for _, id := range d.ids() {
		a := d.accounts[id]
		if a.SSO && (a.IDP == "" || a.IDP == idp) && slices.Contains(d.logins[id], login) {
			out = append(out, clone(a))
		}
	}
	return out, nil
}

// Account implements link.Directory.
func (d *Directory) Account(_ context.Context, id string) (link.Account, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a, ok := d.accounts[id]
	if !ok {
		return link.Account{}, link.ErrNotFound
	}
	return clone(a), nil
}

// BindSubject implements link.Directory.
func (d *Directory) BindSubject(_ context.Context, id, idp, subject string, ev link.Event) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a, ok := d.accounts[id]
	if !ok || !a.SSO || a.Subject != "" {
		return false, nil
	}
	a.IDP, a.Subject = idp, subject
	d.accounts[id] = a
	d.events = append(d.events, ev)
	return true, nil
}

// GroupRoles implements link.Directory.
func (d *Directory) GroupRoles(_ context.Context, org, idp string, groups []string) ([]link.GroupRole, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []link.GroupRole
	for _, m := range d.groupRoles {
		if m.Org == org && m.IDP == idp && slices.Contains(groups, m.Group) {
			out = append(out, m)
		}
	}
	return out, nil
}

// ApplySync implements link.Directory.
func (d *Directory) ApplySync(_ context.Context, plan link.SyncPlan) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	a, ok := d.accounts[plan.UserID]
	if !ok {
		return link.ErrNotFound
	}
	d.groups[plan.UserID+"|"+plan.IDP] = slices.Clone(plan.Groups)
	for _, g := range plan.Remove {
		a.Grants = slices.DeleteFunc(a.Grants, func(x link.Grant) bool { return x.ID == g.ID })
	}
	a.Grants = append(a.Grants, plan.Add...)
	d.accounts[plan.UserID] = a
	d.events = append(d.events, plan.Events...)
	return nil
}

// TouchLogin implements link.Directory.
func (d *Directory) TouchLogin(_ context.Context, id string, at time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lastLogin[id] = at
	return nil
}

// AppendEvent implements link.Directory.
func (d *Directory) AppendEvent(_ context.Context, ev link.Event) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, ev)
	return nil
}

func (d *Directory) ids() []string {
	ids := make([]string, 0, len(d.accounts))
	for id := range d.accounts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func clone(a link.Account) link.Account {
	a.Grants = slices.Clone(a.Grants)
	return a
}

// ErrDuplicateIDP is a second enabled provider for one idp.
var ErrDuplicateIDP = errors.New("memstore: an enabled provider already holds this idp")

// Providers is provider.Store in memory.
type Providers struct {
	mu   sync.Mutex
	rows map[string]provider.Provider
}

// NewProviders returns an empty provider store.
func NewProviders() *Providers { return &Providers{rows: map[string]provider.Provider{}} }

var _ provider.Store = (*Providers)(nil)

// List implements provider.Store, ordered by ID.
func (p *Providers) List(context.Context) ([]provider.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]provider.Provider, 0, len(p.rows))
	for _, r := range p.rows {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Get implements provider.Store.
func (p *Providers) Get(_ context.Context, id string) (provider.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.rows[id]
	if !ok {
		return provider.Provider{}, provider.ErrNotFound
	}
	return r, nil
}

// Put implements provider.Store.
func (p *Providers) Put(_ context.Context, row provider.Provider) (provider.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if row.Enabled {
		for id, r := range p.rows {
			if id != row.ID && r.Enabled && r.IDP == row.IDP {
				return provider.Provider{}, ErrDuplicateIDP
			}
		}
	}
	p.rows[row.ID] = row
	return row, nil
}

// EnabledByIDP implements provider.Store.
func (p *Providers) EnabledByIDP(_ context.Context, idp string) (provider.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, r := range p.rows {
		if r.Enabled && r.IDP == idp {
			return r, nil
		}
	}
	return provider.Provider{}, provider.ErrNotFound
}
