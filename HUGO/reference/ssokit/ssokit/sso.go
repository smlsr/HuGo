// Package sso is a portable single sign-on kit: OIDC login (authorization code + PKCE, id_token
// validation), account linking with IdP group to grant sync, provider records, and the SCIM 2.0
// protocol layer. It owns no database: every read and write goes through the interfaces of its
// sub-packages, and memstore implements all of them in memory.
//
//	oidc      id_token validation, discovery/JWKS cache, the browser relying-party flow, issuer probe
//	link      match a validated Identity to accounts, bind the IdP subject, sync groups to grants
//	provider  the provider record, its validation rules and the Store a host implements
//	scim      SCIM 2.0 schemas, errors, filter and PATCH evaluation (RFC 7643/7644 subset)
//	memstore  in-memory implementations of every interface, for tests and the example
//
// The kit imports only the standard library, github.com/coreos/go-oidc/v3 and golang.org/x/oauth2
// (portable_test.go enforces it). Issuing the host's own session token is the host's job.
package sso

// Identity is what a validated IdP assertion says about the person. Every protocol adapter
// (oidc today) produces it, and link consumes it.
type Identity struct {
	// IDP is the provider name the host configured (e.g. okta, entra).
	IDP string
	// Subject is the IdP's stable user id (the OIDC sub claim).
	Subject string
	Email   string
	// EmailTrusted is false when the IdP says the e-mail is unverified; such an e-mail never matches.
	EmailTrusted bool
	// Groups are the IdP groups, sorted, without duplicates or blanks.
	Groups []string
}
