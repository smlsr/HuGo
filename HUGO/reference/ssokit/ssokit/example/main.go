// Command example is the whole kit in one net/http server over the in-memory stores: one OIDC
// provider from the flags, one pre-created account, and the browser round trip.
//
//	go run ./example -issuer https://acme.okta.com -client-id 0oa1 \
//	  -redirect-uri http://localhost:8080/sso/callback -email ann@acme.example \
//	  [-client-secret-file ./secret.txt] [-group HOS-Acme-Agents]
//
// Register -redirect-uri with the IdP, open http://localhost:8080 and sign in as -email. Without
// -client-secret-file the client is a public PKCE client. -group maps that IdP group to the role
// "agent" so the group sync shows up in the result.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ttec-digital-humanify/ssokit/link"
	"github.com/ttec-digital-humanify/ssokit/memstore"
	"github.com/ttec-digital-humanify/ssokit/oidc"
	"github.com/ttec-digital-humanify/ssokit/provider"
)

const idp = "demo"

func main() {
	issuer := flag.String("issuer", "", "OIDC issuer URL (required)")
	clientID := flag.String("client-id", "", "OIDC client id, also the id_token audience (required)")
	redirect := flag.String("redirect-uri", "", "redirect URI registered with the IdP, served here at /sso/callback (required)")
	email := flag.String("email", "", "e-mail of the pre-created account the IdP user must match")
	secretFile := flag.String("client-secret-file", "", "file holding the client secret; empty for a public PKCE client")
	group := flag.String("group", "", "IdP group mapped to the role agent")
	addr := flag.String("addr", ":8080", "listen address")
	flag.Parse()
	if *issuer == "" || *clientID == "" || *redirect == "" {
		flag.Usage()
		os.Exit(2)
	}

	// secret_ref is the file path here; a real host stores a secret-manager reference and reads it.
	p := provider.Normalize(provider.Provider{
		ID: "p1", Org: "acme", IDP: idp, Issuer: *issuer, ClientID: *clientID,
		RedirectURIs: []string{*redirect}, SecretRef: *secretFile, Enabled: true,
	})
	if err := provider.Validate(p); err != nil {
		log.Fatal(err)
	}
	providers := memstore.NewProviders()
	if _, err := providers.Put(context.Background(), p); err != nil {
		log.Fatal(err)
	}

	dir := memstore.NewDirectory()
	dir.PutAccount(link.Account{ID: "u1", Org: "acme", Tenant: "acme", Active: true, SSO: true}, *email)
	if *group != "" {
		dir.PutGroupRole(link.GroupRole{Org: "acme", IDP: idp, Group: *group, Role: "agent", ScopeType: "org", ScopeID: "acme"})
	}

	browser := oidc.NewBrowser(oidc.BrowserDeps{
		Parties: provider.Parties(providers),
		Secrets: func(_ context.Context, ref string) (string, error) {
			b, err := os.ReadFile(ref) // #nosec G304 -- the operator names the file on the command line
			return strings.TrimSpace(string(b)), err
		},
	})
	validator := oidc.NewValidator(nil, oidc.WithIssuerLookup(provider.Lookup(providers)))
	linker, err := link.New(link.Config{Directory: dir, Policy: link.AllowAll, Org: "acme"})
	if err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<a href="/sso/start">Sign in with SSO</a>`)
	})
	mux.HandleFunc("GET /sso/start", func(w http.ResponseWriter, r *http.Request) {
		url, err := browser.Start(r.Context(), idp, *redirect)
		if err != nil {
			writeErr(w, err)
			return
		}
		http.Redirect(w, r, url, http.StatusFound)
	})
	mux.HandleFunc("GET /sso/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		cb, err := browser.Complete(r.Context(), q.Get("code"), q.Get("state"))
		if err != nil {
			writeErr(w, err)
			return
		}
		id, err := validator.Validate(r.Context(), cb.IDP, cb.IDToken, cb.Nonce)
		if err != nil {
			writeErr(w, err)
			return
		}
		accounts, err := linker.Link(r.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}
		// A real host issues its own session token for accounts[0] (or lets the user choose) here.
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"identity": id, "accounts": accounts, "audit": dir.Events()})
	})

	srv := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("listening on %s", *addr)
	log.Fatal(srv.ListenAndServe())
}

// writeErr maps the kit's errors to the HTTP answers SPEC.md lists.
func writeErr(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, oidc.ErrProviderUnavailable):
		status = http.StatusServiceUnavailable
	case errors.Is(err, oidc.ErrReturnTo):
		status = http.StatusUnprocessableEntity
	case errors.Is(err, oidc.ErrBrowserState), errors.Is(err, oidc.ErrInvalidToken), errors.Is(err, link.ErrUnknownUser),
		errors.Is(err, link.ErrNoActiveAccount), errors.Is(err, link.ErrBindRace):
		status = http.StatusUnauthorized
	}
	log.Printf("sso: %v", err)
	http.Error(w, http.StatusText(status), status)
}
