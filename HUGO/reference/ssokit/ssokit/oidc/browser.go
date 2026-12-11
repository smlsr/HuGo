package oidc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// ErrProviderUnavailable is an unknown or disabled provider, or a discovery, state store or code
// exchange that did not complete. A handler answers 503.
var ErrProviderUnavailable = errors.New("oidc: provider unavailable")

// ErrReturnTo is a return_to that is not on the provider's redirect allowlist.
var ErrReturnTo = errors.New("oidc: return_to rejected")

// ErrBrowserState is a missing, unknown, expired or already used state.
var ErrBrowserState = errors.New("oidc: invalid state")

// Party is one enabled identity provider the browser flow can start.
// ClientSecret is sent on the code exchange when it is set. SecretRef is a secret-store
// reference that Browser resolves when BrowserDeps.Secrets is set; the value is never logged.
// With no reader the reference stays unresolved and the client is public PKCE.
type Party struct {
	IDP          string
	Issuer       string
	ClientID     string
	Scopes       []string
	RedirectURIs []string
	ClientSecret string
	SecretRef    string
}

// PartySource loads the enabled provider named by idp. An unknown or disabled idp is
// ErrProviderUnavailable.
type PartySource interface {
	Party(ctx context.Context, idp string) (Party, error)
}

// BrowserDeps are the browser flow's collaborators. Parties is required.
type BrowserDeps struct {
	Parties PartySource
	// States keeps started logins. Nil is a new MemoryStates.
	States StateStore
	// Client is the HTTP client for discovery and the code exchange. Nil uses a client
	// bounded by DiscoveryTimeout.
	Client *http.Client
	// Secrets resolves Party.SecretRef. Nil leaves the reference unresolved and the client is
	// a public PKCE client. A wired reader that fails is ErrProviderUnavailable.
	Secrets func(ctx context.Context, ref string) (string, error)
	// Now is the clock. Nil is time.Now.
	Now func() time.Time
	// Nonce, when set, supplies the nonce instead of a random one. Tests pin the value a
	// recorded id_token carries.
	Nonce func() (string, error)
}

// Callback is a completed round trip: the id_token the token endpoint returned and the nonce
// Start sent. The caller validates it (TokenValidator.Validate with Nonce) and signs the user in.
type Callback struct {
	IDP      string
	IDToken  string
	Nonce    string
	ReturnTo string
}

// Browser is the relying-party round trip: Start stores state, a nonce and a PKCE verifier and
// redirects to the authorization endpoint discovery returned; Complete spends that state and
// exchanges the code with golang.org/x/oauth2.
type Browser struct {
	parties  PartySource
	states   StateStore
	client   *http.Client
	secrets  func(context.Context, string) (string, error)
	clock    func() time.Time
	newNonce func() (string, error)
}

// NewBrowser returns the browser flow over d.
func NewBrowser(d BrowserDeps) *Browser {
	b := &Browser{
		parties: d.Parties, states: d.States, client: d.Client, secrets: d.Secrets,
		clock: d.Now, newNonce: d.Nonce,
	}
	if b.states == nil {
		b.states = NewMemoryStates()
	}
	if b.client == nil {
		b.client = &http.Client{Timeout: DiscoveryTimeout}
	}
	return b
}

func (b *Browser) now() time.Time {
	if b.clock != nil {
		return b.clock()
	}
	return time.Now()
}

// Start stores state, a nonce and a PKCE code verifier and returns the provider's authorize URL.
// returnTo must equal one of the provider's redirect URIs; it is the OIDC redirect_uri.
// An unknown or disabled provider, or a discovery failure, is ErrProviderUnavailable.
func (b *Browser) Start(ctx context.Context, idp, returnTo string) (string, error) {
	if b == nil || b.parties == nil {
		return "", ErrProviderUnavailable
	}
	party, err := b.parties.Party(ctx, idp)
	if err != nil {
		if errors.Is(err, ErrProviderUnavailable) {
			return "", err
		}
		return "", fmt.Errorf("oidc: provider %s: %w", idp, err)
	}
	if party.Issuer == "" || party.ClientID == "" {
		return "", ErrProviderUnavailable
	}
	if !allowedReturn(party.RedirectURIs, returnTo) {
		return "", ErrReturnTo
	}
	secret, err := b.clientSecret(ctx, party)
	if err != nil {
		return "", err
	}
	p, err := b.discover(ctx, party.Issuer)
	if err != nil {
		return "", err
	}
	if p.Endpoint().AuthURL == "" {
		return "", fmt.Errorf("%w: discovery has no authorization_endpoint", ErrProviderUnavailable)
	}
	state, err := randToken()
	if err != nil {
		return "", err
	}
	nonce, err := b.nonce()
	if err != nil {
		return "", err
	}
	verifier := oauth2.GenerateVerifier()
	scopes := loginScopes(party.Scopes)
	if err := b.states.Put(ctx, state, Pending{
		IDP: idp, ReturnTo: returnTo, Nonce: nonce, Verifier: verifier,
		ClientID: party.ClientID, ClientSecret: secret, Issuer: party.Issuer, Scopes: scopes,
		Expires: b.now().Add(StateTTL),
	}); err != nil {
		if errors.Is(err, ErrProviderUnavailable) {
			return "", err
		}
		return "", fmt.Errorf("%w: state store: %v", ErrProviderUnavailable, err)
	}
	cfg := oauth2.Config{
		ClientID: party.ClientID, ClientSecret: secret, Endpoint: p.Endpoint(),
		RedirectURL: returnTo, Scopes: scopes,
	}
	return cfg.AuthCodeURL(state, oauth2.SetAuthURLParam("nonce", nonce), oauth2.S256ChallengeOption(verifier)), nil
}

// Complete checks state and exchanges code for the id_token. A bad or reused state is
// ErrBrowserState; a failed exchange or a token response without id_token is
// ErrProviderUnavailable. The id_token is not validated here: pass Callback to
// TokenValidator.Validate with its Nonce.
func (b *Browser) Complete(ctx context.Context, code, state string) (Callback, error) {
	if b == nil || code == "" || state == "" {
		return Callback{}, ErrBrowserState
	}
	pend, ok, err := b.states.Take(ctx, state, b.now())
	if err != nil {
		return Callback{}, fmt.Errorf("%w: state store: %v", ErrProviderUnavailable, err)
	}
	if !ok {
		return Callback{}, ErrBrowserState
	}
	p, err := b.discover(ctx, pend.Issuer)
	if err != nil {
		return Callback{}, err
	}
	cfg := oauth2.Config{
		ClientID: pend.ClientID, ClientSecret: pend.ClientSecret, Endpoint: p.Endpoint(),
		RedirectURL: pend.ReturnTo, Scopes: pend.Scopes,
	}
	tok, err := cfg.Exchange(b.httpCtx(ctx), code, oauth2.VerifierOption(pend.Verifier))
	if err != nil {
		return Callback{}, fmt.Errorf("%w: code exchange: %v", ErrProviderUnavailable, err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return Callback{}, fmt.Errorf("%w: token response has no id_token", ErrProviderUnavailable)
	}
	return Callback{IDP: pend.IDP, IDToken: raw, Nonce: pend.Nonce, ReturnTo: pend.ReturnTo}, nil
}

func (b *Browser) nonce() (string, error) {
	if b.newNonce != nil {
		return b.newNonce()
	}
	return randToken()
}

func (b *Browser) clientSecret(ctx context.Context, party Party) (string, error) {
	if party.ClientSecret != "" {
		return party.ClientSecret, nil
	}
	if party.SecretRef == "" || b.secrets == nil {
		return "", nil
	}
	secret, err := b.secrets(ctx, party.SecretRef)
	if err != nil || secret == "" {
		return "", fmt.Errorf("%w: client secret: %v", ErrProviderUnavailable, err)
	}
	return secret, nil
}

func (b *Browser) discover(ctx context.Context, issuer string) (*oidc.Provider, error) {
	dctx, cancel := context.WithTimeout(ctx, DiscoveryTimeout)
	defer cancel()
	p, err := oidc.NewProvider(b.httpCtx(dctx), issuer)
	if err != nil {
		return nil, fmt.Errorf("%w: discovery: %v", ErrProviderUnavailable, err)
	}
	return p, nil
}

func (b *Browser) httpCtx(ctx context.Context) context.Context {
	if b.client == nil {
		return ctx
	}
	return oidc.ClientContext(ctx, b.client)
}

func allowedReturn(uris []string, returnTo string) bool {
	return returnTo != "" && slices.Contains(uris, returnTo)
}

func loginScopes(in []string) []string {
	if len(in) == 0 {
		return []string{oidc.ScopeOpenID, "email", "profile"}
	}
	if slices.Contains(in, oidc.ScopeOpenID) {
		return slices.Clone(in)
	}
	return append([]string{oidc.ScopeOpenID}, in...)
}

func randToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("oidc: random: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
