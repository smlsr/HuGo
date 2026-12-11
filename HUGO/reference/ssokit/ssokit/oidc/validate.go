// Package oidc validates IdP id_tokens with coreos/go-oidc and runs the browser relying-party
// round trip (authorization code + PKCE + nonce) with golang.org/x/oauth2.
package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/ttec-digital-humanify/ssokit"
)

// DefaultGroupsClaim is the group claim of an issuer that names none (Okta).
const DefaultGroupsClaim = "groups"

// ErrInvalidToken wraps every refusal of an id_token: signature, issuer, audience, expiry, nonce,
// or an IDP that is not configured.
var ErrInvalidToken = errors.New("oidc: invalid id_token")

// IssuerConfig is one configured identity provider.
type IssuerConfig struct {
	Issuer      string `json:"issuer"`
	Audience    string `json:"audience"`
	GroupsClaim string `json:"groups_claim,omitempty"`
	// JWKSURL, when set, is where the signing keys are fetched and discovery is skipped.
	JWKSURL string `json:"jwks_uri,omitempty"`
}

// Issuers maps an idp name (okta, entra) to its issuer config.
type Issuers map[string]IssuerConfig

// ParseIssuers reads an Issuers JSON object; every entry needs an issuer and an audience. Blank is
// an empty map.
func ParseIssuers(raw string) (Issuers, error) {
	out := Issuers{}
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("oidc: issuers: %w", err)
	}
	for idp, c := range out {
		if idp == "" || c.Issuer == "" || c.Audience == "" {
			return nil, fmt.Errorf("oidc: issuers: %q needs an issuer and an audience", idp)
		}
		if c.GroupsClaim == "" {
			c.GroupsClaim = DefaultGroupsClaim
			out[idp] = c
		}
	}
	return out, nil
}

// TokenValidator validates an IDP id_token.
type TokenValidator interface {
	// Validate checks rawIDToken against the issuer configured for idp (signature, issuer,
	// audience, expiry, and nonce when it is not empty) and returns its identity. Every refusal
	// wraps ErrInvalidToken.
	Validate(ctx context.Context, idp, rawIDToken, nonce string) (sso.Identity, error)
}

// DiscoveryTimeout bounds one OIDC discovery request, and is the timeout of the default HTTP
// client used for discovery and JWKS requests.
const DiscoveryTimeout = 10 * time.Second

// IssuerLookup resolves a stored, enabled provider for idp. ok false means there is none; err is a
// store failure and is not ErrInvalidToken. The static Issuers map is used only when ok is false.
type IssuerLookup func(ctx context.Context, idp string) (IssuerConfig, bool, error)

// Validator is TokenValidator over go-oidc. Provider discovery and JWKS are cached per idp.
// Discovery of one idp never blocks a login through another: each idp has its own entry, and a
// caller waiting on an entry gives up with its own context. The lookup is consulted before the
// static Issuers map.
type Validator struct {
	issuers Issuers
	lookup  IssuerLookup
	now     func() time.Time
	client  *http.Client
	mu      sync.Mutex
	entries map[string]*verifierEntry
}

// verifierEntry caches the verifier of one idp. gate is a one-slot semaphore (not a mutex) so a
// waiter can stop waiting when its context ends. key is the issuer, audience and JWKS URL the
// cached verifier was built from, so a changed config is discovered again.
type verifierEntry struct {
	gate chan struct{}
	ver  *oidc.IDTokenVerifier
	key  string
}

// ValidatorOption adjusts a Validator.
type ValidatorOption func(*Validator)

// WithClock sets the clock the expiry check reads.
func WithClock(now func() time.Time) ValidatorOption {
	return func(v *Validator) { v.now = now }
}

// WithHTTPClient sets the client for discovery and JWKS requests.
func WithHTTPClient(c *http.Client) ValidatorOption {
	return func(v *Validator) { v.client = c }
}

// WithIssuerLookup consults a stored provider before the static Issuers map.
func WithIssuerLookup(fn IssuerLookup) ValidatorOption {
	return func(v *Validator) { v.lookup = fn }
}

// NewValidator returns a validator for issuers.
func NewValidator(issuers Issuers, opts ...ValidatorOption) *Validator {
	v := &Validator{
		issuers: issuers, now: time.Now,
		client:  &http.Client{Timeout: DiscoveryTimeout},
		entries: make(map[string]*verifierEntry, len(issuers)),
	}
	for _, o := range opts {
		o(v)
	}
	for idp := range issuers {
		v.entries[idp] = &verifierEntry{gate: make(chan struct{}, 1)}
	}
	return v
}

var _ TokenValidator = (*Validator)(nil)

func (v *Validator) issuerConfig(ctx context.Context, idp string) (IssuerConfig, error) {
	if v.lookup != nil {
		cfg, ok, err := v.lookup(ctx, idp)
		if err != nil {
			return IssuerConfig{}, err
		}
		if ok {
			if cfg.Issuer == "" || cfg.Audience == "" {
				return IssuerConfig{}, fmt.Errorf("%w: idp %q row has no issuer or audience", ErrInvalidToken, idp)
			}
			if cfg.GroupsClaim == "" {
				cfg.GroupsClaim = DefaultGroupsClaim
			}
			return cfg, nil
		}
	}
	cfg, ok := v.issuers[idp]
	if !ok {
		return IssuerConfig{}, fmt.Errorf("%w: idp %q is not configured", ErrInvalidToken, idp)
	}
	return cfg, nil
}

func (v *Validator) entry(idp string) *verifierEntry {
	v.mu.Lock()
	defer v.mu.Unlock()
	e := v.entries[idp]
	if e == nil {
		e = &verifierEntry{gate: make(chan struct{}, 1)}
		v.entries[idp] = e
	}
	return e
}

func (v *Validator) verifier(ctx context.Context, idp string) (*oidc.IDTokenVerifier, IssuerConfig, error) {
	cfg, err := v.issuerConfig(ctx, idp)
	if err != nil {
		return nil, IssuerConfig{}, err
	}
	e := v.entry(idp)
	select {
	case e.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, IssuerConfig{}, fmt.Errorf("%w: waiting for discovery of %q: %v", ErrInvalidToken, idp, ctx.Err())
	}
	defer func() { <-e.gate }()
	key := cfg.Issuer + "\n" + cfg.Audience + "\n" + cfg.JWKSURL
	if e.ver != nil && e.key == key {
		return e.ver, cfg, nil
	}
	oc := &oidc.Config{ClientID: cfg.Audience, Now: v.now}
	var ver *oidc.IDTokenVerifier
	if cfg.JWKSURL != "" {
		// The key set outlives the request, so it takes a context of its own, not the caller's.
		ver = oidc.NewVerifier(cfg.Issuer, oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), v.client), cfg.JWKSURL), oc)
	} else {
		dctx, cancel := context.WithTimeout(ctx, DiscoveryTimeout)
		defer cancel()
		p, err := oidc.NewProvider(oidc.ClientContext(dctx, v.client), cfg.Issuer)
		if err != nil {
			return nil, IssuerConfig{}, fmt.Errorf("%w: discovery of %q: %v", ErrInvalidToken, idp, err)
		}
		ver = p.Verifier(oc)
	}
	e.ver, e.key = ver, key
	return ver, cfg, nil
}

// Validate implements TokenValidator.
func (v *Validator) Validate(ctx context.Context, idp, rawIDToken, nonce string) (sso.Identity, error) {
	ver, cfg, err := v.verifier(ctx, idp)
	if err != nil {
		return sso.Identity{}, err
	}
	tok, err := ver.Verify(oidc.ClientContext(ctx, v.client), rawIDToken)
	if err != nil {
		return sso.Identity{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if nonce != "" && tok.Nonce != nonce {
		return sso.Identity{}, fmt.Errorf("%w: nonce mismatch", ErrInvalidToken)
	}
	if tok.Subject == "" {
		return sso.Identity{}, fmt.Errorf("%w: no subject", ErrInvalidToken)
	}
	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return sso.Identity{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	email, _ := claims["email"].(string)
	if email == "" {
		if u, _ := claims["preferred_username"].(string); strings.Contains(u, "@") {
			email = u
		}
	}
	verified, hasVerified := claims["email_verified"].(bool)
	return sso.Identity{
		IDP: idp, Subject: tok.Subject, Email: strings.TrimSpace(email),
		EmailTrusted: !hasVerified || verified,
		Groups:       groupsOf(claims[cfg.GroupsClaim]),
	}, nil
}

// groupsOf reads a group claim: a JSON array of strings, or one string. The result is sorted and
// without duplicates or blanks.
func groupsOf(v any) []string {
	var out []string
	switch g := v.(type) {
	case string:
		out = append(out, g)
	case []any:
		for _, e := range g {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	}
	out = slices.DeleteFunc(out, func(s string) bool { return strings.TrimSpace(s) == "" })
	slices.Sort(out)
	return slices.Compact(out)
}
