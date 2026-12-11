package provider_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ttec-digital-humanify/ssokit/memstore"
	"github.com/ttec-digital-humanify/ssokit/oidc"
	"github.com/ttec-digital-humanify/ssokit/provider"
)

func good() provider.Provider {
	return provider.Normalize(provider.Provider{
		ID: "p1", Org: "acme", IDP: "okta", Issuer: "https://acme.okta.com", ClientID: "0oa1",
		RedirectURIs: []string{"https://app.example/sso/callback"}, Enabled: true,
	})
}

func Test_normalize_fills_defaults_and_validate_accepts_a_good_record(t *testing.T) {
	p := good()
	if p.GroupsClaim != "groups" || len(p.Scopes) != 3 || p.Scopes[0] != "openid" {
		t.Fatalf("defaults = %+v", p)
	}
	if err := provider.Validate(p); err != nil {
		t.Fatal(err)
	}
}

func Test_validate_names_the_broken_field(t *testing.T) {
	cases := map[string]func(*provider.Provider){
		"org":           func(p *provider.Provider) { p.Org = "" },
		"idp":           func(p *provider.Provider) { p.IDP = "Okta Prod" },
		"issuer":        func(p *provider.Provider) { p.Issuer = "acme.okta.com" },
		"client_id":     func(p *provider.Provider) { p.ClientID = "a b" },
		"scopes":        func(p *provider.Provider) { p.Scopes = []string{"email"} },
		"groups_claim":  func(p *provider.Provider) { p.GroupsClaim = "1groups" },
		"secret_ref":    func(p *provider.Provider) { p.SecretRef = "has space" },
		"redirect_uris": func(p *provider.Provider) { p.RedirectURIs = []string{"/relative"} },
	}
	for field, mutate := range cases {
		p := good()
		mutate(&p)
		var fe *provider.FieldError
		if err := provider.Validate(p); !errors.As(err, &fe) || fe.Field != field {
			t.Errorf("%s: got %v", field, err)
		}
	}
}

func Test_store_adapters_feed_the_validator_and_the_browser(t *testing.T) {
	s := memstore.NewProviders()
	if _, err := s.Put(context.Background(), good()); err != nil {
		t.Fatal(err)
	}
	dup := good()
	dup.ID = "p2"
	if _, err := s.Put(context.Background(), dup); !errors.Is(err, memstore.ErrDuplicateIDP) {
		t.Fatalf("second enabled okta: %v", err)
	}
	cfg, ok, err := provider.Lookup(s)(context.Background(), "okta")
	if err != nil || !ok || cfg.Issuer != "https://acme.okta.com" || cfg.Audience != "0oa1" || cfg.GroupsClaim != "groups" {
		t.Fatalf("lookup = %+v %v %v", cfg, ok, err)
	}
	if _, ok, err := provider.Lookup(s)(context.Background(), "entra"); ok || err != nil {
		t.Fatalf("lookup of a missing idp = %v %v, want ok false and no error", ok, err)
	}
	party, err := provider.Parties(s).Party(context.Background(), "okta")
	if err != nil || party.ClientID != "0oa1" || len(party.RedirectURIs) != 1 {
		t.Fatalf("party = %+v %v", party, err)
	}
	if _, err := provider.Parties(s).Party(context.Background(), "entra"); !errors.Is(err, oidc.ErrProviderUnavailable) {
		t.Fatalf("missing party: %v", err)
	}
}
