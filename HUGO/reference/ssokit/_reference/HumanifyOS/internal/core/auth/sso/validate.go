package sso

import (
	"fmt"
	"net/http"
	"time"

	ssokit "bitbucket.org/ttec/humanifyos/pkg/lib/sso"
	"bitbucket.org/ttec/humanifyos/pkg/lib/sso/oidc"
)

// DefaultGroupsClaim is the group claim of an issuer that names none (Okta).
const DefaultGroupsClaim = oidc.DefaultGroupsClaim

// ErrInvalidToken wraps every refusal of an id_token: signature, issuer, audience, expiry, nonce,
// or an IDP that is not configured.
var ErrInvalidToken = oidc.ErrInvalidToken

// IssuerConfig is one entry of CORE_OIDC_ISSUERS.
type IssuerConfig = oidc.IssuerConfig

// Issuers is CORE_OIDC_ISSUERS: idp name (okta, entra) → its issuer config.
type Issuers = oidc.Issuers

// ParseIssuers reads the CORE_OIDC_ISSUERS JSON; every entry needs an issuer and an audience.
func ParseIssuers(raw string) (Issuers, error) {
	out, err := oidc.ParseIssuers(raw)
	if err != nil {
		return nil, fmt.Errorf("sso: CORE_OIDC_ISSUERS: %w", err)
	}
	return out, nil
}

// Identity is what a validated id_token says about the person.
type Identity = ssokit.Identity

// TokenValidator validates an IDP id_token.
type TokenValidator = oidc.TokenValidator

// DiscoveryTimeout bounds one OIDC discovery request, and is the timeout of the default HTTP
// client used for discovery and JWKS requests.
const DiscoveryTimeout = oidc.DiscoveryTimeout

// IssuerLookup resolves an enabled core_oidc_provider row for idp. ok false means there is no
// enabled row; err is a store failure and is not ErrInvalidToken. The static CORE_OIDC_ISSUERS
// map is used only when ok is false.
type IssuerLookup = oidc.IssuerLookup

// OIDCValidator is TokenValidator over go-oidc (pkg/lib/sso/oidc).
type OIDCValidator = oidc.Validator

// ValidatorOption adjusts an OIDCValidator.
type ValidatorOption = oidc.ValidatorOption

// WithClock sets the clock the expiry check reads.
func WithClock(now func() time.Time) ValidatorOption { return oidc.WithClock(now) }

// WithHTTPClient sets the client for discovery and JWKS requests.
func WithHTTPClient(c *http.Client) ValidatorOption { return oidc.WithHTTPClient(c) }

// WithIssuerLookup consults an enabled core_oidc_provider row before CORE_OIDC_ISSUERS.
func WithIssuerLookup(fn IssuerLookup) ValidatorOption { return oidc.WithIssuerLookup(fn) }

// NewOIDCValidator returns a validator for issuers.
func NewOIDCValidator(issuers Issuers, opts ...ValidatorOption) *OIDCValidator {
	return oidc.NewValidator(issuers, opts...)
}
