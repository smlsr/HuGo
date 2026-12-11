package sso

import (
	"context"
	"net/http"
	"time"

	"bitbucket.org/ttec/humanifyos/internal/core/auth"
	"bitbucket.org/ttec/humanifyos/pkg/lib/sso/oidc"
)

// ErrProviderUnavailable is an unknown or disabled provider, or a discovery or code exchange
// that did not complete. The handler answers 503 upstream_unavailable.
var ErrProviderUnavailable = oidc.ErrProviderUnavailable

// ErrReturnTo is a return_to that is not on the provider's redirect allowlist.
var ErrReturnTo = oidc.ErrReturnTo

// ErrBrowserState is a missing, unknown, expired or already used state.
var ErrBrowserState = oidc.ErrBrowserState

// Party is one enabled identity provider the browser flow can start.
type Party = oidc.Party

// PartySource loads the enabled provider named by the idp query. An unknown or disabled idp
// is ErrProviderUnavailable.
type PartySource = oidc.PartySource

// Login is the login the callback calls. *Service implements it.
type Login interface {
	LoginSSO(ctx context.Context, req Request) (auth.LoginResult, error)
}

// BrowserDeps are the browser flow's collaborators. Parties and Login are required.
type BrowserDeps struct {
	Parties PartySource
	Login   Login
	// Client is the HTTP client for discovery and the code exchange. Nil uses a client
	// bounded by DiscoveryTimeout.
	Client *http.Client
	// Secrets resolves Party.SecretRef. Nil leaves the reference unresolved and the
	// client is a public PKCE client. A wired reader that fails is ErrProviderUnavailable.
	// shortcut: no Secret Manager client, wire one when confidential-client secrets must be read at exchange time.
	Secrets func(ctx context.Context, ref string) (string, error)
	// Now is the clock. Nil is time.Now.
	Now func() time.Time
	// Nonce, when set, supplies the nonce instead of a random one. Tests pin the value a
	// recorded id_token carries.
	Nonce func() (string, error)
}

// Browser is the relying-party round trip of pkg/lib/sso/oidc with CORE's login on the callback.
// Pending logins are kept in this process.
type Browser struct {
	rp     *oidc.Browser
	login  Login
	states *oidc.MemoryStates
}

// NewBrowser returns the browser flow over d.
func NewBrowser(d BrowserDeps) *Browser {
	states := oidc.NewMemoryStates()
	return &Browser{
		rp: oidc.NewBrowser(oidc.BrowserDeps{
			Parties: d.Parties, States: states, Client: d.Client, Secrets: d.Secrets, Now: d.Now, Nonce: d.Nonce,
		}),
		login: d.Login, states: states,
	}
}

// Start stores state, a nonce and a PKCE code verifier and returns the provider's authorize URL.
// returnTo must equal one of the provider's redirect URIs; it is the OIDC redirect_uri.
// An unknown or disabled provider, or a discovery failure, is ErrProviderUnavailable.
func (b *Browser) Start(ctx context.Context, idp, returnTo string) (string, error) {
	if b == nil || b.login == nil {
		return "", ErrProviderUnavailable
	}
	return b.rp.Start(ctx, idp, returnTo)
}

// Complete checks state, exchanges code and calls LoginSSO with the id_token and the nonce from
// Start. A bad or reused state is ErrBrowserState.
func (b *Browser) Complete(ctx context.Context, code, state string) (auth.LoginResult, error) {
	if b == nil || b.login == nil {
		return auth.LoginResult{}, ErrBrowserState
	}
	cb, err := b.rp.Complete(ctx, code, state)
	if err != nil {
		return auth.LoginResult{}, err
	}
	return b.login.LoginSSO(ctx, Request{IDP: cb.IDP, IDToken: cb.IDToken, Nonce: cb.Nonce})
}
