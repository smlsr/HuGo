// Package provider is the identity-provider record a host stores, the rules a record must meet,
// and adapters that feed a Store to oidc.Validator (IssuerLookup) and oidc.Browser (PartySource).
package provider

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/ttec-digital-humanify/ssokit/oidc"
)

// Field rules every Provider meets.
var (
	// IDPPattern is the idp name: a short lowercase slug.
	IDPPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	// ClaimPattern is a claim name (groups_claim).
	ClaimPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,63}$`)
	// SecretRefPattern is a secret-store reference: a resource name or key, never a raw secret
	// sent in a request body.
	SecretRefPattern = regexp.MustCompile(`^\S{1,512}$`)
)

// DefaultGroupsClaim is the groups_claim of a record that names none.
const DefaultGroupsClaim = oidc.DefaultGroupsClaim

// DefaultScopes are the scopes of a record that names none.
func DefaultScopes() []string { return []string{"openid", "email", "profile"} }

// ErrNotFound is what a Store read returns when there is no such record.
var ErrNotFound = errors.New("provider: not found")

// Provider is one identity provider of an org, optionally narrowed to one sub-scope of it.
// ClientID is the OIDC client id: the authorize client_id and the id_token audience. There is no
// secret field: SecretRef names the secret in the host's secret store.
type Provider struct {
	ID  string
	Org string
	// Scope, when set, narrows the provider to one part of Org (a tenant, a client).
	Scope        string
	IDP          string
	Issuer       string
	ClientID     string
	Scopes       []string
	GroupsClaim  string
	RedirectURIs []string
	SecretRef    string
	Enabled      bool
}

// FieldError is a record that breaks a rule. Field is the JSON field, Message is safe to show.
type FieldError struct {
	Field   string
	Message string
}

func (e *FieldError) Error() string { return e.Message }

func fieldErr(field, msg string) error { return &FieldError{Field: field, Message: msg} }

// IsHTTPURL reports whether raw is an absolute http(s) URL with a host.
func IsHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http")
}

// Normalize fills the defaults (scopes, groups claim) and trims the text fields.
func Normalize(p Provider) Provider {
	p.IDP, p.Issuer, p.ClientID = strings.TrimSpace(p.IDP), strings.TrimSpace(p.Issuer), strings.TrimSpace(p.ClientID)
	p.GroupsClaim, p.SecretRef = strings.TrimSpace(p.GroupsClaim), strings.TrimSpace(p.SecretRef)
	if p.Scopes == nil {
		p.Scopes = DefaultScopes()
	}
	if p.GroupsClaim == "" {
		p.GroupsClaim = DefaultGroupsClaim
	}
	return p
}

// Validate checks a normalized record. The first broken rule is a *FieldError.
func Validate(p Provider) error {
	switch {
	case p.Org == "":
		return fieldErr("org", "org is required")
	case !IDPPattern.MatchString(p.IDP):
		return fieldErr("idp", "idp must be a short lowercase slug")
	case !IsHTTPURL(p.Issuer):
		return fieldErr("issuer", "issuer must be an absolute http(s) URL")
	case p.ClientID == "" || strings.ContainsAny(p.ClientID, " \t\n"):
		return fieldErr("client_id", "client_id is the OIDC client id")
	case !slices.Contains(p.Scopes, "openid"):
		return fieldErr("scopes", "scopes must include openid")
	case !ClaimPattern.MatchString(p.GroupsClaim):
		return fieldErr("groups_claim", "groups_claim must be a claim name")
	case p.SecretRef != "" && !SecretRefPattern.MatchString(p.SecretRef):
		return fieldErr("secret_ref", "secret_ref must not contain whitespace")
	}
	for _, u := range p.RedirectURIs {
		if !IsHTTPURL(u) {
			return fieldErr("redirect_uris", "redirect_uris must be an absolute http(s) URL")
		}
	}
	return nil
}

// Store is the provider table a host implements. At most one enabled record per IDP.
type Store interface {
	List(ctx context.Context) ([]Provider, error)
	Get(ctx context.Context, id string) (Provider, error)
	// Put creates or replaces the record with p.ID. A second enabled record for p.IDP is an error.
	Put(ctx context.Context, p Provider) (Provider, error)
	// EnabledByIDP reads the enabled record of idp; none is ErrNotFound.
	EnabledByIDP(ctx context.Context, idp string) (Provider, error)
}

// IssuerConfig is p as the validator reads it.
func (p Provider) IssuerConfig() oidc.IssuerConfig {
	claim := p.GroupsClaim
	if claim == "" {
		claim = DefaultGroupsClaim
	}
	return oidc.IssuerConfig{Issuer: p.Issuer, Audience: p.ClientID, GroupsClaim: claim}
}

// Party is p as the browser flow reads it.
func (p Provider) Party() oidc.Party {
	return oidc.Party{
		IDP: p.IDP, Issuer: p.Issuer, ClientID: p.ClientID, SecretRef: p.SecretRef,
		Scopes: slices.Clone(p.Scopes), RedirectURIs: slices.Clone(p.RedirectURIs),
	}
}

// Lookup is the validator's IssuerLookup over s: the enabled record of idp, or ok false.
func Lookup(s Store) oidc.IssuerLookup {
	return func(ctx context.Context, idp string) (oidc.IssuerConfig, bool, error) {
		p, err := s.EnabledByIDP(ctx, idp)
		if errors.Is(err, ErrNotFound) {
			return oidc.IssuerConfig{}, false, nil
		}
		if err != nil {
			return oidc.IssuerConfig{}, false, err
		}
		return p.IssuerConfig(), true, nil
	}
}

// Parties is the browser flow's PartySource over s. No enabled record, or one without an issuer
// or client id, is oidc.ErrProviderUnavailable.
func Parties(s Store) oidc.PartySource { return parties{s} }

type parties struct{ s Store }

func (p parties) Party(ctx context.Context, idp string) (oidc.Party, error) {
	row, err := p.s.EnabledByIDP(ctx, idp)
	if errors.Is(err, ErrNotFound) {
		return oidc.Party{}, oidc.ErrProviderUnavailable
	}
	if err != nil {
		return oidc.Party{}, fmt.Errorf("provider: %s: %w", idp, err)
	}
	if row.Issuer == "" || row.ClientID == "" {
		return oidc.Party{}, oidc.ErrProviderUnavailable
	}
	return row.Party(), nil
}
