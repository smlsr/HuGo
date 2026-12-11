//go:build ignore

// gen writes the recorded id_tokens and the test JWKS of the oidc tests. Run it from the oidc
// package directory:
//
//	go run testdata/gen.go
//
// The signing key is thrown away after the run; only its public half (jwks.json) is kept.
package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

const (
	oktaIssuer  = "https://acme.okta.test"
	entraIssuer = "https://login.entra.test/acme/v2.0"
	audience    = "hos-core-test"
	kid         = "test-key-1"
)

var (
	iat = time.Date(2026, 9, 21, 11, 30, 0, 0, time.UTC)
	exp = iat.Add(time.Hour)
)

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func sign(key *rsa.PrivateKey, claims map[string]any) string {
	hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	body, _ := json.Marshal(claims)
	in := b64(hdr) + "." + b64(body)
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		log.Fatal(err)
	}
	return in + "." + b64(sig)
}

func claims(over map[string]any) map[string]any {
	c := map[string]any{
		"iss": oktaIssuer, "aud": audience, "sub": "00u1agent1", "email": "agent1@acme.example", "email_verified": true,
		"groups": []string{"HOS-Acme-Agents"}, "nonce": "n-0S6_WzA2Mj", "iat": iat.Unix(), "exp": exp.Unix(),
	}
	for k, v := range over {
		if v == nil {
			delete(c, k)
			continue
		}
		c[k] = v
	}
	return c
}

func main() {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	dir := "testdata"
	jwks, _ := json.MarshalIndent(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid,
		"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes()),
	}}}, "", "  ")
	write(filepath.Join(dir, "jwks.json"), string(jwks)+"\n")
	tokens := map[string]string{
		"okta_agent1.jwt":              sign(key, claims(nil)),
		"okta_agent1_nogroups.jwt":     sign(key, claims(map[string]any{"groups": []string{}})),
		"okta_agent1_wrong_aud.jwt":    sign(key, claims(map[string]any{"aud": "someone-else"})),
		"okta_agent1_wrong_issuer.jwt": sign(key, claims(map[string]any{"iss": "https://evil.okta.test"})),
		"okta_agent1_expired.jwt":      sign(key, claims(map[string]any{"iat": iat.Add(-2 * time.Hour).Unix(), "exp": iat.Add(-time.Hour).Unix()})),
		"okta_agent1_bad_sig.jwt":      sign(other, claims(nil)),
		"okta_unknown_user.jwt":        sign(key, claims(map[string]any{"sub": "00u1nobody", "email": "nobody@acme.example"})),
		"okta_unbound.jwt":             sign(key, claims(map[string]any{"sub": "00u1unbound", "email": "unbound@acme.example"})),
		"okta_unverified_email.jwt":    sign(key, claims(map[string]any{"sub": "00u1evil", "email": "unbound@acme.example", "email_verified": false})),
		"okta_multi.jwt":               sign(key, claims(map[string]any{"sub": "00u1multi", "email": "multi@acme.example"})),
		"entra_agent1.jwt": sign(key, claims(map[string]any{
			"iss": entraIssuer, "groups": nil, "roles": []string{"HOS-Acme-Agents"}, "sub": "entra-agent1", "email": "agent1@acme.example",
		})),
	}
	for name, tok := range tokens {
		write(filepath.Join(dir, name), tok+"\n")
	}
}

func write(path, s string) {
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil { //nolint:gosec // test data
		log.Fatal(err)
	}
}
