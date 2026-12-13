package mcp

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// TestTenantScopedSecretsRound4CandidateRefs directly verifies Round 4
// Finding #4 invariants on tenantScopedSecrets:
//   - LocalMode (!cloudMode) allows tenant-scoped gsm:<acct>/<name> on Get,
//     while keeping Put strictly rejected with ports.ErrInvalidSecretRef.
//   - Both keychain:tenants/<acct>/(vault|secret)/<name> (plural) and
//     keychain:tenant/<acct>/(vault|secret)/<name> (singular) resolve cleanly on
//     Get in both LocalMode and CloudMode, while cross-tenant refs are rejected.
func TestTenantScopedSecretsRound4CandidateRefs(t *testing.T) {
	const (
		acctA = "acct-alpha"
		acctB = "acct-beta"
	)
	ctxA := ports.WithAccount(context.Background(), acctA)

	t.Run("local_mode_gsm_get_allowed_put_rejected", func(t *testing.T) {
		inner := fakes.NewMemorySecrets()
		_ = inner.Put(context.Background(), "gsm:tenants/"+acctA+"/api_key", "local-gsm-val")
		_ = inner.Put(context.Background(), "gsm:"+acctA+"/direct_key", "local-gsm-direct")
		_ = inner.Put(context.Background(), "gsm:tenants/"+acctB+"/api_key", "other-tenant-secret")

		scoped := wrapTenantSecrets(inner, false)

		got, err := scoped.Get(ctxA, "gsm:"+acctA+"/api_key")
		if err != nil || got != "local-gsm-val" {
			t.Fatalf("LocalMode Get gsm tenants fallback = (%q, %v), want (local-gsm-val, nil)", got, err)
		}
		gotDirect, err := scoped.Get(ctxA, "gsm:"+acctA+"/direct_key")
		if err != nil || gotDirect != "local-gsm-direct" {
			t.Fatalf("LocalMode Get gsm direct = (%q, %v), want (local-gsm-direct, nil)", gotDirect, err)
		}

		// Put MUST remain rejected on gsm: in LocalMode!
		if err := scoped.Put(ctxA, "gsm:"+acctA+"/api_key", "should-not-write"); !errors.Is(err, ports.ErrInvalidSecretRef) {
			t.Fatalf("LocalMode Put gsm: err = %v, want ErrInvalidSecretRef", err)
		}

		// Cross-tenant gsm: MUST remain rejected on Get!
		if _, err := scoped.Get(ctxA, "gsm:"+acctB+"/api_key"); !errors.Is(err, ports.ErrInvalidSecretRef) {
			t.Fatalf("LocalMode cross-tenant Get gsm: err = %v, want ErrInvalidSecretRef", err)
		}
	})

	t.Run("plural_and_singular_keychain_prefixes_resolve_on_get", func(t *testing.T) {
		for _, cloudMode := range []bool{false, true} {
			name := "local"
			if cloudMode {
				name = "cloud"
			}
			t.Run(name, func(t *testing.T) {
				inner := fakes.NewMemorySecrets()
				_ = inner.Put(context.Background(), "keychain:tenants/"+acctA+"/vault/only_plural", "plural-val")
				_ = inner.Put(context.Background(), "keychain:tenant/"+acctA+"/secret/only_singular", "singular-val")
				_ = inner.Put(context.Background(), "keychain:tenants/"+acctB+"/vault/only_plural", "cross-tenant-val")

				scoped := wrapTenantSecrets(inner, cloudMode)

				// Plural ref resolves plural-stored key AND singular-stored key.
				if got, err := scoped.Get(ctxA, "keychain:tenants/"+acctA+"/vault/only_plural"); err != nil || got != "plural-val" {
					t.Fatalf("Get plural ref -> plural key = (%q, %v), want plural-val", got, err)
				}
				if got, err := scoped.Get(ctxA, "keychain:tenants/"+acctA+"/secret/only_singular"); err != nil || got != "singular-val" {
					t.Fatalf("Get plural ref -> singular key = (%q, %v), want singular-val", got, err)
				}
				// Singular ref resolves singular-stored key AND plural-stored key.
				if got, err := scoped.Get(ctxA, "keychain:tenant/"+acctA+"/vault/only_plural"); err != nil || got != "plural-val" {
					t.Fatalf("Get singular ref -> plural key = (%q, %v), want plural-val", got, err)
				}
				if got, err := scoped.Get(ctxA, "keychain:tenant/"+acctA+"/secret/only_singular"); err != nil || got != "singular-val" {
					t.Fatalf("Get singular ref -> singular key = (%q, %v), want singular-val", got, err)
				}
				// Vault/secret shorthand also resolves plural-stored key.
				if got, err := scoped.Get(ctxA, "vault:only_plural"); err != nil || got != "plural-val" {
					t.Fatalf("Get vault: shorthand -> plural key = (%q, %v), want plural-val", got, err)
				}
				// Cross-tenant plural keychain ref MUST be rejected.
				if _, err := scoped.Get(ctxA, "keychain:tenants/"+acctB+"/vault/only_plural"); !errors.Is(err, ports.ErrInvalidSecretRef) {
					t.Fatalf("cross-tenant plural keychain Get err = %v, want ErrInvalidSecretRef", err)
				}
			})
		}
	})
}

// TestDeriveOAuthStateSigningKeyRound4Direct directly asserts key derivation
// behavior for env gsm: dereferencing, mapped SecretIDs, and __GENERATE*__
// placeholder rejection.
func TestDeriveOAuthStateSigningKeyRound4Direct(t *testing.T) {
	t.Run("mapped_secret_id_for_SESSION_SIGNING_KEY", func(t *testing.T) {
		sec := fakes.NewMemorySecrets()
		_ = sec.Put(context.Background(), "gsm:hugo-staging-session-signing-key", "staging-master-secret")

		got := deriveOAuthStateSigningKey(sec, map[string]string{
			"SESSION_SIGNING_KEY": "hugo-staging-session-signing-key",
		})
		want := deriveOAuthStateKeyFromMaster("staging-master-secret")
		if !bytes.Equal(got, want) {
			t.Fatalf("derived key mismatch for mapped SecretIDs[SESSION_SIGNING_KEY]")
		}
	})

	t.Run("rejects_chained_gsm_indirection_and_placeholders", func(t *testing.T) {
		sec := fakes.NewMemorySecrets()
		_ = sec.Put(context.Background(), "env:HUGO_MCP_OAUTH_STATE_KEY", "__GENERATE_HEX32__")
		_ = sec.Put(context.Background(), "env:SESSION_SIGNING_KEY", "gsm:ptr-a")
		_ = sec.Put(context.Background(), "gsm:ptr-a", "gsm:ptr-b")
		_ = sec.Put(context.Background(), "gsm:ptr-b", "should-not-follow-chained-gsm")

		if got := deriveOAuthStateSigningKey(sec, nil); got != nil {
			t.Fatalf("expected nil when only placeholders and chained gsm: pointers exist, got len=%d", len(got))
		}
	})

	t.Run("env_HUGO_MCP_OAUTH_STATE_KEY_dereferences_gsm_pointer", func(t *testing.T) {
		sec := fakes.NewMemorySecrets()
		_ = sec.Put(context.Background(), "env:HUGO_MCP_OAUTH_STATE_KEY", "gsm:explicit-oauth-state-key")
		_ = sec.Put(context.Background(), "gsm:explicit-oauth-state-key", "0123456789abcdef-explicit-key")

		got := deriveOAuthStateSigningKey(sec, nil)
		if string(got) != "0123456789abcdef-explicit-key" {
			t.Fatalf("got %q, want dereferenced explicit key", string(got))
		}
	})
}
