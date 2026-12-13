package memory

import (
	"context"
	"log/slog"
	"testing"

	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
)

type stubAllowAllLocalAuthz struct {
	called bool
}

func (s *stubAllowAllLocalAuthz) Can(_ context.Context, _, _, _, _ string) (bool, error) {
	s.called = true
	return true, nil
}

// TestBugbotR3_AuthorizerDomainAndActorInvariants directly exercises the
// internal invariants of hugodCasbinAuthorizer.Can and localAuthorizerEnforcer.Enforce
// for PlatformDomain rejection, mixed-case role: subjects, and tunnel actor/domain binding.
func TestBugbotR3_AuthorizerDomainAndActorInvariants(t *testing.T) {
	ctx := context.Background()
	enf, store, err := newLocalCasbinEnforcer(ctx, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatalf("newLocalCasbinEnforcer: %v", err)
	}
	if store != nil {
		t.Cleanup(func() { _ = store.Close() })
	}
	authz := &hugodCasbinAuthorizer{enforcer: enf}

	tunnelCtx := botapp.WithTransport(ctx, botapp.TransportTunnel)
	tunnelCtx = localapi.WithIdentity(tunnelCtx, localapi.Identity{
		Actor:     "user:alice",
		AccountID: "acme",
		Transport: botapp.TransportTunnel,
		IsOwner:   false,
		Scopes:    []string{"memory:read", "memory:write"},
	})

	// 1. Matching actor + account domain succeeds on verified TransportTunnel.
	if ok, err := authz.Can(tunnelCtx, "user:alice", "acme", "memory", "write"); err != nil || !ok {
		t.Fatalf("matching tunnel user = (%v, %v), want (true, nil)", ok, err)
	}

	// 2. PlatformDomain ("*") is rejected immediately even for role:owner and tunnel users.
	if ok, err := authz.Can(tunnelCtx, "role:owner", authzenforcer.PlatformDomain, "memory", "read"); err != nil || ok {
		t.Fatalf("hugodCasbinAuthorizer PlatformDomain role:owner = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := authz.Can(tunnelCtx, "user:alice", authzenforcer.PlatformDomain, "memory", "read"); err != nil || ok {
		t.Fatalf("hugodCasbinAuthorizer PlatformDomain user = (%v, %v), want (false, nil)", ok, err)
	}

	// 3. Mixed-case role:* subjects are rejected before tunnel fallback.
	for _, sub := range []string{"Role:viewer", "ROLE:owner", "Role:member"} {
		if ok, err := authz.Can(tunnelCtx, sub, "acme", "memory", "write"); err != nil || ok {
			t.Fatalf("mixed-case role subject %q = (%v, %v), want (false, nil)", sub, ok, err)
		}
	}

	// 4. Mismatched sub != ident.Actor is rejected in tunnel delegation fallback.
	if ok, err := authz.Can(tunnelCtx, "user:mallory", "acme", "memory", "write"); err != nil || ok {
		t.Fatalf("mismatched sub != ident.Actor = (%v, %v), want (false, nil)", ok, err)
	}

	// 5. Mismatched domain != ident.AccountID is rejected in tunnel delegation fallback.
	if ok, err := authz.Can(tunnelCtx, "user:alice", "globex", "memory", "write"); err != nil || ok {
		t.Fatalf("mismatched dom != ident.AccountID = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := authz.Can(tunnelCtx, "user:alice", "acct:globex", "memory", "write"); err != nil || ok {
		t.Fatalf("mismatched acct:dom != ident.AccountID = (%v, %v), want (false, nil)", ok, err)
	}

	// 6. localAuthorizerEnforcer rejects PlatformDomain immediately without calling Authorizer.Can.
	spy := &stubAllowAllLocalAuthz{}
	adapter := localAuthorizerEnforcer{authorizer: spy}
	if ok, err := adapter.Enforce(tunnelCtx, "role:owner", authzenforcer.PlatformDomain, "memory", "read"); err != nil || ok {
		t.Fatalf("localAuthorizerEnforcer PlatformDomain = (%v, %v), want (false, nil)", ok, err)
	}
	if spy.called {
		t.Fatalf("localAuthorizerEnforcer must not call Authorizer.Can for PlatformDomain")
	}

	// 7. Round 4 Item 3: parseStrictAccountID & all local authorizer entry points fail closed
	//    on empty, whitespace, wildcard, and prefixed-empty/wildcard domains.
	badDomains := []string{
		"", "   ", "*",
		"acct:", "acct: ", "acct:*", "acct: *", "acct:acct:*", "acct:acct:acme",
		"account:", "account: ", "account:*", "acct:a b", "acme\tglobex",
	}
	casbinAuth := NewCasbinLocalAuthorizer(enf)
	for _, badDom := range badDomains {
		if id, ok := parseStrictAccountID(badDom); ok || id != "" {
			t.Fatalf("parseStrictAccountID(%q) = (%q, %v), want (\"\", false)", badDom, id, ok)
		}
		if sameAccountDomain(badDom, badDom) || sameAccountDomain(badDom, "acme") {
			t.Fatalf("sameAccountDomain(%q, ...) must be false", badDom)
		}
		if ok, err := casbinAuth.Can(tunnelCtx, "role:owner", badDom, "memory", "read"); err != nil || ok {
			t.Fatalf("CasbinLocalAuthorizer.Can(%q) = (%v, %v), want (false, nil)", badDom, ok, err)
		}
		if ok, err := authz.Can(tunnelCtx, "role:owner", badDom, "memory", "read"); err != nil || ok {
			t.Fatalf("hugodCasbinAuthorizer.Can(%q) = (%v, %v), want (false, nil)", badDom, ok, err)
		}
		spy.called = false
		if ok, err := adapter.Enforce(tunnelCtx, "role:owner", badDom, "memory", "read"); err != nil || ok || spy.called {
			t.Fatalf("localAuthorizerEnforcer.Enforce(%q) = (%v, %v, called=%v), want (false, nil, false)", badDom, ok, err, spy.called)
		}
	}
	for _, valid := range []struct {
		in   string
		want string
	}{
		{"acme", "acme"},
		{"  acme  ", "acme"},
		{"acct:acme", "acme"},
		{"acct: 01J0000000000000000000ACME ", "01J0000000000000000000ACME"},
	} {
		got, ok := parseStrictAccountID(valid.in)
		if !ok || got != valid.want {
			t.Fatalf("parseStrictAccountID(%q) = (%q, %v), want (%q, true)", valid.in, got, ok, valid.want)
		}
	}
}
