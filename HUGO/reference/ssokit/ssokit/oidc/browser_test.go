package oidc

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const returnTo = "https://app.example/sso/callback"

type staticParties map[string]Party

func (m staticParties) Party(_ context.Context, idp string) (Party, error) {
	p, ok := m[idp]
	if !ok {
		return Party{}, ErrProviderUnavailable
	}
	return p, nil
}

// fakeIDP serves discovery, the JWKS and the token endpoint for issuer, reached by rewriting that
// host onto an httptest server. The id_token a code yields is tokens[code].
type fakeIDP struct {
	issuer string
	tokens map[string]string
	jwks   []byte
	client *http.Client

	mu       sync.Mutex
	verifier string
	secret   string
}

func newFakeIDP(t testing.TB, issuer string, tokens map[string]string) *fakeIDP {
	t.Helper()
	jwks, err := os.ReadFile(filepath.Join("testdata", "jwks.json"))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIDP{issuer: issuer, tokens: tokens, jwks: jwks}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	dest, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, _ := url.Parse(issuer)
	f.client = &http.Client{Timeout: 5 * time.Second, Transport: rewriteTransport{host: host.Host, dest: dest}}
	return f
}

func (f *fakeIDP) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": f.issuer, "authorization_endpoint": f.issuer + "/authorize",
			"token_endpoint": f.issuer + "/token", "jwks_uri": f.issuer + "/keys",
		})
	case "/keys":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(f.jwks)
	case "/token":
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, secret, _ := r.BasicAuth()
		f.mu.Lock()
		f.verifier, f.secret = r.Form.Get("code_verifier"), secret
		raw := f.tokens[r.Form.Get("code")]
		f.mu.Unlock()
		if r.Form.Get("code_verifier") == "" || raw == "" {
			http.Error(w, "missing verifier or code", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "at-test", "token_type": "Bearer", "id_token": raw})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeIDP) exchanged() (verifier, secret string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.verifier, f.secret
}

type rewriteTransport struct {
	host string
	dest *url.URL
}

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != rt.host {
		return nil, errors.New("unexpected host " + req.URL.Host)
	}
	out := req.Clone(req.Context())
	u := *out.URL
	u.Scheme, u.Host = rt.dest.Scheme, rt.dest.Host
	out.URL, out.Host = &u, rt.dest.Host
	return http.DefaultTransport.RoundTrip(out)
}

func oktaParty() Party {
	return Party{IDP: "okta", Issuer: oktaIssuer, ClientID: testAudience, RedirectURIs: []string{returnTo}}
}

func newTestBrowser(idp *fakeIDP, parties PartySource, states StateStore, now *time.Time) *Browser {
	return NewBrowser(BrowserDeps{
		Parties: parties, States: states, Client: idp.client,
		Now:   func() time.Time { return *now },
		Nonce: func() (string, error) { return testNonce, nil },
	})
}

func query(t *testing.T, loc, key string) string {
	t.Helper()
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get(key)
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func Test_browser_round_trip_with_pkce_then_validate(t *testing.T) {
	idp := newFakeIDP(t, oktaIssuer, map[string]string{"c1": tokenFile(t, "okta_agent1.jwt")})
	now := fixedNow
	states := NewMemoryStates()
	b := newTestBrowser(idp, staticParties{"okta": oktaParty()}, states, &now)
	loc, err := b.Start(context.Background(), "okta", returnTo)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(loc, oktaIssuer+"/authorize?") || query(t, loc, "nonce") != testNonce ||
		query(t, loc, "code_challenge_method") != "S256" || query(t, loc, "redirect_uri") != returnTo ||
		query(t, loc, "client_id") != testAudience || query(t, loc, "response_type") != "code" {
		t.Fatalf("authorize URL = %s", loc)
	}
	if query(t, loc, "scope") != "openid email profile" {
		t.Fatalf("default scopes = %q", query(t, loc, "scope"))
	}
	state := query(t, loc, "state")
	pend, ok := states.Peek(state)
	if !ok || pend.Verifier == "" || strings.Contains(loc, pend.Verifier) || query(t, loc, "code_challenge") != challengeOf(pend.Verifier) {
		t.Fatalf("pending = %+v found %v; the verifier must stay server-side and match the challenge", pend, ok)
	}
	cb, err := b.Complete(context.Background(), "c1", state)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := idp.exchanged(); v != pend.Verifier {
		t.Fatal("the code exchange did not send the PKCE verifier from Start")
	}
	if cb.IDP != "okta" || cb.Nonce != testNonce || cb.ReturnTo != returnTo || cb.IDToken == "" {
		t.Fatalf("callback = %+v", cb)
	}
	v := NewValidator(Issuers{"okta": {Issuer: oktaIssuer, Audience: testAudience}}, WithClock(func() time.Time { return fixedNow }), WithHTTPClient(idp.client))
	id, err := v.Validate(context.Background(), cb.IDP, cb.IDToken, cb.Nonce)
	if err != nil || id.Subject != "00u1agent1" {
		t.Fatalf("validate after discovery = %+v, %v", id, err)
	}
	if _, err := b.Complete(context.Background(), "c1", state); !errors.Is(err, ErrBrowserState) {
		t.Fatalf("reused state: %v, want ErrBrowserState", err)
	}
}

func Test_browser_refuses_bad_return_to_unknown_provider_and_bad_state(t *testing.T) {
	idp := newFakeIDP(t, oktaIssuer, map[string]string{"c1": tokenFile(t, "okta_agent1.jwt")})
	now := fixedNow
	states := NewMemoryStates()
	b := newTestBrowser(idp, staticParties{"okta": oktaParty()}, states, &now)
	for _, ret := range []string{"https://evil.example/cb", returnTo + "/extra", ""} {
		if _, err := b.Start(context.Background(), "okta", ret); !errors.Is(err, ErrReturnTo) {
			t.Fatalf("return_to %q: %v, want ErrReturnTo", ret, err)
		}
	}
	if states.Len() != 0 {
		t.Fatal("a refused start stored state")
	}
	if _, err := b.Start(context.Background(), "nope", returnTo); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("unknown provider: %v", err)
	}
	noClient := oktaParty()
	noClient.ClientID = ""
	if _, err := newTestBrowser(idp, staticParties{"okta": noClient}, nil, &now).Start(context.Background(), "okta", returnTo); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("provider without client id: %v", err)
	}
	if _, err := b.Complete(context.Background(), "c1", "missing"); !errors.Is(err, ErrBrowserState) {
		t.Fatalf("unknown state: %v", err)
	}
	loc, err := b.Start(context.Background(), "okta", returnTo)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(StateTTL + time.Second)
	if _, err := b.Complete(context.Background(), "c1", query(t, loc, "state")); !errors.Is(err, ErrBrowserState) {
		t.Fatalf("expired state: %v, want ErrBrowserState", err)
	}
	if v, _ := idp.exchanged(); v != "" {
		t.Fatal("a bad state still exchanged the code")
	}
}

func Test_browser_secret_ref_is_resolved_only_with_a_reader(t *testing.T) {
	idp := newFakeIDP(t, oktaIssuer, map[string]string{"c1": tokenFile(t, "okta_agent1.jwt")})
	now := fixedNow
	party := oktaParty()
	party.SecretRef = "sm://oidc/okta"
	public := NewMemoryStates()
	loc, err := newTestBrowser(idp, staticParties{"okta": party}, public, &now).Start(context.Background(), "okta", returnTo)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := public.Peek(query(t, loc, "state")); p.ClientSecret != "" {
		t.Fatal("no reader, yet a client secret was stored")
	}
	withStates := NewMemoryStates()
	with := NewBrowser(BrowserDeps{
		Parties: staticParties{"okta": party}, States: withStates, Client: idp.client,
		Secrets: func(context.Context, string) (string, error) { return "from-sm", nil },
		Now:     func() time.Time { return now }, Nonce: func() (string, error) { return testNonce, nil },
	})
	loc, err = with.Start(context.Background(), "okta", returnTo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := with.Complete(context.Background(), "c1", query(t, loc, "state")); err != nil {
		t.Fatal(err)
	}
	if _, secret := idp.exchanged(); secret != "from-sm" {
		t.Fatalf("exchange client secret = %q, want the resolved one", secret)
	}
	broken := NewBrowser(BrowserDeps{
		Parties: staticParties{"okta": party}, Client: idp.client,
		Secrets: func(context.Context, string) (string, error) { return "", errors.New("sm down") },
	})
	if _, err := broken.Start(context.Background(), "okta", returnTo); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("reader down: %v, want ErrProviderUnavailable", err)
	}
}

type failingStates struct{}

func (failingStates) Put(context.Context, string, Pending) error { return errors.New("redis down") }
func (failingStates) Take(context.Context, string, time.Time) (Pending, bool, error) {
	return Pending{}, false, errors.New("redis down")
}

func Test_browser_state_store_failure_is_provider_unavailable(t *testing.T) {
	idp := newFakeIDP(t, oktaIssuer, nil)
	now := fixedNow
	b := newTestBrowser(idp, staticParties{"okta": oktaParty()}, failingStates{}, &now)
	if _, err := b.Start(context.Background(), "okta", returnTo); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("Put failure: %v", err)
	}
	if _, err := b.Complete(context.Background(), "c", "s"); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("Take failure: %v", err)
	}
}

func Test_memory_states_cap_and_expiry(t *testing.T) {
	m := NewMemoryStates()
	exp := fixedNow.Add(StateTTL)
	for i := 0; i < StateCap; i++ {
		if err := m.Put(context.Background(), string(rune(i))+"-s", Pending{Expires: exp}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Put(context.Background(), "one-more", Pending{Expires: exp}); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("full store: %v", err)
	}
	if err := m.Put(context.Background(), "later", Pending{Expires: exp.Add(StateTTL + time.Second)}); err != nil {
		t.Fatalf("expired entries were not dropped: %v", err)
	}
	if m.Len() != 1 {
		t.Fatalf("len = %d after expiry sweep", m.Len())
	}
}

func Test_probe_issuer(t *testing.T) {
	idp := newFakeIDP(t, oktaIssuer, nil)
	if err := ProbeIssuer(context.Background(), oktaIssuer, idp.client); err != nil {
		t.Fatal(err)
	}
	if err := ProbeIssuer(context.Background(), "https://down.idp.test", idp.client); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("down issuer: %v", err)
	}
}
