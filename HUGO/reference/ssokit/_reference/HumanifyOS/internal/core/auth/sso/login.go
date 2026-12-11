package sso

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"bitbucket.org/ttec/humanifyos/internal/core/auth"
	"bitbucket.org/ttec/humanifyos/internal/core/authz"
	"bitbucket.org/ttec/humanifyos/pkg/common"
	"bitbucket.org/ttec/humanifyos/pkg/lib/obs"
	"bitbucket.org/ttec/humanifyos/pkg/lib/sso/link"
	"bitbucket.org/ttec/humanifyos/pkg/lib/util/clock"
	"bitbucket.org/ttec/humanifyos/pkg/lib/util/ulid"
)

// AuthType is the auth_type label of core_auth_login_total for this login.
const AuthType = "sso"

// Issuer signs the session token; *auth.Service is the one implementation.
type Issuer interface {
	Issue(ctx context.Context, userID, tid, pid, sid, clientRef string) (auth.Issued, error)
}

// Deps are the service's collaborators. Repo, Validator and Issuer are required.
type Deps struct {
	Repo      Repo
	Validator TokenValidator
	Issuer    Issuer
	// TicketKey seals the choose-step ticket; it is the key of the auth.Service that redeems it
	// (auth.Deps.TicketKey, or *auth.HMACSigner's TicketKey).
	TicketKey []byte
	// Enterprise, when set, restricts the login to the accounts of that enterprise and is the
	// enterprise an unknown-user audit row is filed under; "" means every enterprise.
	Enterprise string
	// Now is the clock; nil means pkg/lib/util/clock.Now.
	Now func() time.Time
}

// Service runs CORE's SSO login: pkg/lib/sso/link matches and syncs, CORE issues the token.
type Service struct {
	repo      Repo
	validator TokenValidator
	issuer    Issuer
	ticketKey []byte
	linker    *link.Linker
	clock     func() time.Time

	mu     sync.Mutex
	counts map[string]int64
}

// New returns the service over d.
func New(d Deps) (*Service, error) {
	if d.Repo == nil || d.Validator == nil || d.Issuer == nil {
		return nil, errors.New("sso: New needs a Repo, a Validator and an Issuer")
	}
	if len(d.TicketKey) == 0 {
		return nil, errors.New("sso: New needs the TicketKey of the auth service")
	}
	s := &Service{
		repo: d.Repo, validator: d.Validator, issuer: d.Issuer, ticketKey: slices.Clone(d.TicketKey),
		clock: d.Now, counts: map[string]int64{},
	}
	var err error
	s.linker, err = link.New(link.Config{
		Directory: directory{repo: d.Repo}, Policy: s.scopeAllowed, Org: d.Enterprise, Now: s.now, NewID: ulid.NewAt,
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return clock.Now()
}

// Request is an SSO login: the id_token the IDP issued, for the idp named in CORE_OIDC_ISSUERS.
// Nonce is the one sent with the authorization request; it is checked when not empty.
type Request struct {
	IDP     string
	IDToken string
	Nonce   string
}

// LoginSSO validates the id_token, matches it to an account, syncs the IDP groups to grants and
// issues a token at the account's primary-team level. A person with several SSO accounts gets the
// choose step (a ticket SelectAccount redeems) instead. A token that does not validate, or that
// matches no active account, is 401 invalid_credentials and opens no session; a token for an
// unknown user is also audited as sso_unknown_user, and nobody is provisioned.
func (s *Service) LoginSSO(ctx context.Context, req Request) (auth.LoginResult, error) {
	id, err := s.validator.Validate(ctx, req.IDP, req.IDToken, req.Nonce)
	if err != nil {
		s.count(ctx, auth.OutcomeInvalid)
		if errors.Is(err, ErrInvalidToken) {
			return auth.LoginResult{}, common.ErrInvalidCredentials()
		}
		return auth.LoginResult{}, fmt.Errorf("sso: validate id_token: %w", err)
	}
	linked, err := s.linker.Link(ctx, id)
	switch {
	case errors.Is(err, link.ErrUnknownUser), errors.Is(err, link.ErrNoActiveAccount), errors.Is(err, link.ErrBindRace):
		s.count(ctx, auth.OutcomeInvalid)
		return auth.LoginResult{}, common.ErrInvalidCredentials()
	case err != nil:
		return auth.LoginResult{}, fmt.Errorf("sso: %w", err)
	}
	accounts := make([]auth.Account, 0, len(linked))
	for _, a := range linked {
		accounts = append(accounts, a.Host.(auth.Account))
	}
	now := s.now()
	if len(accounts) == 1 && !needsTenant(accounts[0]) {
		iss, err := s.issue(ctx, accounts[0])
		if err != nil {
			return auth.LoginResult{}, err
		}
		s.count(ctx, auth.OutcomeOK)
		return auth.LoginResult{Issued: &iss}, nil
	}
	return s.choose(ctx, accounts, now)
}

// issue signs the token of a at its primary-team level; when its grants do not cover that level
// the token takes the lowest level they cover.
func (s *Service) issue(ctx context.Context, a auth.Account) (auth.Issued, error) {
	lvl, err := s.loginLevel(ctx, a)
	if err != nil {
		return auth.Issued{}, err
	}
	if lvl != (auth.Level{}) {
		iss, err := s.issuer.Issue(ctx, a.User.UserID, lvl.Tenant, lvl.Program, lvl.SubTenant, "")
		if err == nil || !errors.Is(err, common.ErrSidNotAllowed()) {
			return iss, err
		}
	}
	return s.issuer.Issue(ctx, a.User.UserID, "", "", "", "")
}

func (s *Service) choose(ctx context.Context, accounts []auth.Account, now time.Time) (auth.LoginResult, error) {
	choose := make([]auth.AccountChoice, 0, len(accounts))
	ids := make([]string, 0, len(accounts))
	for _, a := range accounts {
		ids = append(ids, a.User.UserID)
		choose = append(choose, auth.AccountChoice{
			UserID: a.User.UserID, EnterpriseID: a.User.EnterpriseID, ClientID: derefStr(a.User.ClientID),
			Tenant: a.Tenant, Domain: derefStr(a.User.Domain), Roles: roleNames(a),
		})
	}
	ticket, err := sealTicket(s.ticketKey, loginTicket{Users: ids, JTI: ulid.NewAt(now), Exp: now.Add(auth.LoginTicketTTL).UnixMilli()})
	if err != nil {
		return auth.LoginResult{}, err
	}
	s.count(ctx, auth.OutcomeSelect)
	return auth.LoginResult{Ticket: ticket, Choose: choose}, nil
}

// roleNames are the distinct roles of a's grants (is_admin expanded), sorted.
func roleNames(a auth.Account) []string {
	grants := authz.GrantsFor(authz.User{
		UserID: a.User.UserID, EnterpriseID: a.User.EnterpriseID, ClientTenant: a.Tenant,
		IsAdmin: a.User.IsAdmin, Active: a.Active(), Found: a.User.UserID != "",
	}, a.Roles)
	var out []string
	for _, g := range grants {
		out = append(out, string(g.Role))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (s *Service) count(ctx context.Context, outcome string) {
	s.mu.Lock()
	s.counts[outcome]++
	s.mu.Unlock()
	c, err := obs.Meter().Int64Counter(auth.MetricLoginTotal, metric.WithDescription("logins by auth type and outcome"))
	if err != nil {
		return
	}
	c.Add(ctx, 1, metric.WithAttributes(attribute.String("auth_type", AuthType), attribute.String("outcome", outcome)))
}

// LoginTotal is this service's core_auth_login_total{auth_type=sso, outcome}.
func (s *Service) LoginTotal(outcome string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[outcome]
}
