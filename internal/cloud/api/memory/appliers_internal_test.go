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
}
