// Package link signs a validated sso.Identity in to the host's accounts: it matches the identity to
// accounts (bound IdP subject first, then a verified e-mail), binds the subject on first login,
// and syncs the IdP groups to the grants the host's mappings give. Nobody is provisioned.
//
// The host owns every table; it implements Directory and a ScopePolicy. Issuing the session token
// for the accounts Link returns is the host's job.
package link

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ttec-digital-humanify/ssokit"
)

// ErrNotFound is what a Directory read returns when there is no such account.
var ErrNotFound = errors.New("link: not found")

// Refusals of Link. A host answers each as invalid credentials (401) and opens no session.
var (
	// ErrUnknownUser: no account matches the identity. Link has appended ActionUnknownUser.
	ErrUnknownUser = errors.New("link: no account matches the identity")
	// ErrNoActiveAccount: every matched account is inactive.
	ErrNoActiveAccount = errors.New("link: no active account matches the identity")
	// ErrBindRace: another login bound a different subject to the account first.
	ErrBindRace = errors.New("link: the account was bound to another subject")
)

// Audit actions Link writes.
const (
	ActionBound       = "sso_bound"
	ActionUnknownUser = "sso_unknown_user"
	ActionGranted     = "role_granted"
	ActionRevoked     = "role_revoked"
)

// GrantedByPrefix starts the GrantedBy of every grant the sync owns: "sso:<idp>".
const GrantedByPrefix = "sso:"

// GrantedBy is the GrantedBy of the grants synced from idp.
func GrantedBy(idp string) string { return GrantedByPrefix + idp }

// Grant is one role a user holds at one scope. Role and ScopeType are the host's vocabulary.
type Grant struct {
	ID        string
	Role      string
	ScopeType string
	ScopeID   string
	// GrantedBy is who made the grant; the sync only touches grants whose GrantedBy is GrantedBy(idp).
	GrantedBy string
	GrantedAt time.Time
}

// Account is what Link reads about one host account.
type Account struct {
	ID string
	// Org is the account's top-level owner (enterprise, customer); audit rows are filed under it
	// and group mappings are read for it.
	Org string
	// Tenant, when set, is copied onto the account's audit rows.
	Tenant string
	Active bool
	// SSO is true when the account signs in through an IdP (it may be matched by e-mail).
	SSO bool
	// IDP and Subject are the bound IdP identity; "" while unbound.
	IDP     string
	Subject string
	Grants  []Grant
	// Host is an opaque value the Directory attaches (its own account record); Link never reads it.
	Host any
}

// GroupRole maps an IdP group of an org to one grant.
type GroupRole struct {
	Org       string
	IDP       string
	Group     string
	Role      string
	ScopeType string
	ScopeID   string
}

// Event is one audit row. UserID is the account it is about ("unknown" for ActionUnknownUser).
// Before and After are small string maps a host stores as JSON.
type Event struct {
	ID     string
	Org    string
	Tenant string
	UserID string
	Action string
	Actor  string
	At     time.Time
	Before map[string]string
	After  map[string]string
}

// SyncPlan is one user's group sync. ApplySync applies all of it in one transaction.
type SyncPlan struct {
	UserID string
	IDP    string
	// Groups replace the user's stored groups at IDP.
	Groups []string
	Add    []Grant
	// Remove are grants by ID.
	Remove []Grant
	// Events are the audit rows of Add and Remove.
	Events []Event
}

// Directory is what Link reads and writes. A missing account is ErrNotFound.
type Directory interface {
	// AccountBySubject reads the account bound to (idp, subject).
	AccountBySubject(ctx context.Context, idp, subject string) (Account, error)
	// AccountsByLogin lists the SSO accounts whose login or e-mail is login (case-insensitive)
	// and whose IDP is idp or not yet set, active or not.
	AccountsByLogin(ctx context.Context, idp, login string) ([]Account, error)
	// Account reads one account.
	Account(ctx context.Context, id string) (Account, error)
	// BindSubject sets idp and subject on an SSO account whose subject is still empty and appends
	// ev in the same transaction; false (and nothing written) when another login bound it first.
	BindSubject(ctx context.Context, id, idp, subject string, ev Event) (bool, error)
	// GroupRoles lists the mappings of org for idp and any of groups.
	GroupRoles(ctx context.Context, org, idp string, groups []string) ([]GroupRole, error)
	// ApplySync applies plan in one transaction.
	ApplySync(ctx context.Context, plan SyncPlan) error
	// TouchLogin stamps the account's last login.
	TouchLogin(ctx context.Context, id string, at time.Time) error
	// AppendEvent writes one audit row.
	AppendEvent(ctx context.Context, ev Event) error
}

// ScopePolicy decides whether mapping m may grant a user of org. It is the guard against a
// mapping row that reaches outside the user's org (a platform-wide role, another customer's
// tenant). An error aborts the login.
type ScopePolicy func(ctx context.Context, org string, m GroupRole) (bool, error)

// AllowAll is a ScopePolicy for a host whose mappings cannot reach outside an org.
func AllowAll(context.Context, string, GroupRole) (bool, error) { return true, nil }

// Config are the Linker's collaborators. Directory and Policy are required.
type Config struct {
	Directory Directory
	Policy    ScopePolicy
	// Org, when set, restricts the login to accounts of that org and is the org an unknown-user
	// audit row is filed under; "" means every org (the row is filed under "*").
	Org string
	// Now is the clock. Nil is time.Now.
	Now func() time.Time
	// NewID mints grant and event ids. Nil is 16 random bytes in hex.
	NewID func(time.Time) string
}

// Linker runs Link.
type Linker struct {
	dir    Directory
	policy ScopePolicy
	org    string
	clock  func() time.Time
	newID  func(time.Time) string
}

// New returns a Linker over c.
func New(c Config) (*Linker, error) {
	if c.Directory == nil || c.Policy == nil {
		return nil, errors.New("link: New needs a Directory and a Policy")
	}
	l := &Linker{dir: c.Directory, policy: c.Policy, org: c.Org, clock: c.Now, newID: c.NewID}
	if l.clock == nil {
		l.clock = time.Now
	}
	if l.newID == nil {
		l.newID = randomID
	}
	return l, nil
}

// Link matches id to accounts, binds the subject where this login is the first, syncs id.Groups
// to grants, stamps the last login and returns every active matched account as re-read after the
// sync, in match order. Several accounts mean the person holds several; the host lets them pick.
func (l *Linker) Link(ctx context.Context, id sso.Identity) ([]Account, error) {
	found, err := l.match(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		if err := l.unknownUser(ctx, id); err != nil {
			return nil, err
		}
		return nil, ErrUnknownUser
	}
	found = slices.DeleteFunc(found, func(m matched) bool { return !m.acct.Active })
	if len(found) == 0 {
		return nil, ErrNoActiveAccount
	}
	now := l.clock()
	out := make([]Account, 0, len(found))
	for _, m := range found {
		if m.bind {
			if err := l.bind(ctx, m.acct, id); err != nil {
				return nil, err
			}
		}
		if err := l.syncGroups(ctx, m.acct, id.IDP, id.Groups); err != nil {
			return nil, err
		}
		if err := l.dir.TouchLogin(ctx, m.acct.ID, now); err != nil {
			return nil, fmt.Errorf("link: last login of %s: %w", m.acct.ID, err)
		}
		fresh, err := l.dir.Account(ctx, m.acct.ID)
		if err != nil {
			return nil, fmt.Errorf("link: account %s: %w", m.acct.ID, err)
		}
		out = append(out, fresh)
	}
	return out, nil
}

// matched is an account an identity may sign in to; bind is true when it has no subject yet and
// this login binds it.
type matched struct {
	acct Account
	bind bool
}

// match finds the accounts id signs in to: the account bound to (idp, sub) first, then the SSO
// accounts of the identity's verified e-mail at this idp (or none yet) whose subject is empty or
// already this one. An account bound to another subject is never matched by e-mail.
func (l *Linker) match(ctx context.Context, id sso.Identity) ([]matched, error) {
	var out []matched
	seen := map[string]bool{}
	add := func(a Account, bind bool) {
		if seen[a.ID] || (l.org != "" && a.Org != l.org) {
			return
		}
		seen[a.ID] = true
		out = append(out, matched{acct: a, bind: bind})
	}
	a, err := l.dir.AccountBySubject(ctx, id.IDP, id.Subject)
	switch {
	case err == nil:
		add(a, false)
	case !errors.Is(err, ErrNotFound):
		return nil, fmt.Errorf("link: account by subject: %w", err)
	}
	if id.Email == "" || !id.EmailTrusted {
		return out, nil
	}
	byLogin, err := l.dir.AccountsByLogin(ctx, id.IDP, id.Email)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("link: accounts by login: %w", err)
	}
	for _, c := range byLogin {
		if !c.SSO || (c.IDP != "" && c.IDP != id.IDP) {
			continue
		}
		if c.Subject == "" {
			add(c, true)
		} else if c.Subject == id.Subject {
			add(c, false)
		}
	}
	return out, nil
}

func (l *Linker) unknownUser(ctx context.Context, id sso.Identity) error {
	org := l.org
	if org == "" {
		org = "*"
	}
	ev := l.event(org, "", "unknown", ActionUnknownUser, "anonymous", l.clock())
	ev.After = map[string]string{"idp": id.IDP, "idp_subject": id.Subject}
	if err := l.dir.AppendEvent(ctx, ev); err != nil {
		return fmt.Errorf("link: audit unknown user: %w", err)
	}
	return nil
}

func (l *Linker) bind(ctx context.Context, a Account, id sso.Identity) error {
	ev := l.event(a.Org, a.Tenant, a.ID, ActionBound, a.ID, l.clock())
	ev.After = map[string]string{"idp": id.IDP, "idp_subject": id.Subject}
	ok, err := l.dir.BindSubject(ctx, a.ID, id.IDP, id.Subject, ev)
	if err != nil {
		return fmt.Errorf("link: bind subject of %s: %w", a.ID, err)
	}
	if !ok {
		return ErrBindRace
	}
	return nil
}

func (l *Linker) event(org, tenant, userID, action, actor string, at time.Time) Event {
	return Event{ID: l.newID(at), Org: org, Tenant: tenant, UserID: userID, Action: action, Actor: actor, At: at}
}

func randomID(time.Time) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
