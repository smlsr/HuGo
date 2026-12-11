package oidc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	testAudience = "hos-core-test"
	oktaIssuer   = "https://acme.okta.test"
	entraIssuer  = "https://login.entra.test/acme/v2.0"
	testNonce    = "n-0S6_WzA2Mj"
)

// fixedNow is inside the validity window of the recorded tokens (testdata/gen.go).
var fixedNow = time.Date(2026, 9, 21, 11, 45, 0, 0, time.UTC)

func tokenFile(t testing.TB, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// jwksServer serves testdata/jwks.json.
func jwksServer(t testing.TB) *httptest.Server {
	t.Helper()
	jwks, err := os.ReadFile(filepath.Join("testdata", "jwks.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwks)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func testIssuers(t testing.TB) Issuers {
	keys := jwksServer(t).URL + "/keys"
	return Issuers{
		"okta":  {Issuer: oktaIssuer, Audience: testAudience, GroupsClaim: "groups", JWKSURL: keys},
		"entra": {Issuer: entraIssuer, Audience: testAudience, GroupsClaim: "roles", JWKSURL: keys},
	}
}

func Test_validate_accepts_a_good_token_and_reads_its_identity(t *testing.T) {
	v := NewValidator(testIssuers(t), WithClock(func() time.Time { return fixedNow }))
	id, err := v.Validate(context.Background(), "okta", tokenFile(t, "okta_agent1.jwt"), testNonce)
	if err != nil {
		t.Fatal(err)
	}
	if id.IDP != "okta" || id.Subject != "00u1agent1" || id.Email != "agent1@acme.example" || !id.EmailTrusted ||
		!slices.Equal(id.Groups, []string{"HOS-Acme-Agents"}) {
		t.Fatalf("identity = %+v", id)
	}
	entra, err := v.Validate(context.Background(), "entra", tokenFile(t, "entra_agent1.jwt"), "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(entra.Groups, []string{"HOS-Acme-Agents"}) {
		t.Fatalf("groups from the configured roles claim = %v", entra.Groups)
	}
}

func Test_validate_refuses_every_bad_token(t *testing.T) {
	v := NewValidator(testIssuers(t), WithClock(func() time.Time { return fixedNow }))
	cases := map[string]struct{ idp, file, nonce string }{
		"bad signature":   {"okta", "okta_agent1_bad_sig.jwt", testNonce},
		"expired":         {"okta", "okta_agent1_expired.jwt", testNonce},
		"wrong audience":  {"okta", "okta_agent1_wrong_aud.jwt", testNonce},
		"wrong issuer":    {"okta", "okta_agent1_wrong_issuer.jwt", testNonce},
		"nonce mismatch":  {"okta", "okta_agent1.jwt", "another-nonce"},
		"unknown idp":     {"nope", "okta_agent1.jwt", testNonce},
		"issuer mismatch": {"entra", "okta_agent1.jwt", ""},
	}
	for name, c := range cases {
		if _, err := v.Validate(context.Background(), c.idp, tokenFile(t, c.file), c.nonce); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: %v, want ErrInvalidToken", name, err)
		}
	}
}

func Test_validate_marks_an_unverified_email_untrusted(t *testing.T) {
	v := NewValidator(testIssuers(t), WithClock(func() time.Time { return fixedNow }))
	id, err := v.Validate(context.Background(), "okta", tokenFile(t, "okta_unverified_email.jwt"), "")
	if err != nil {
		t.Fatal(err)
	}
	if id.EmailTrusted {
		t.Fatal("email_verified false was trusted")
	}
}

func Test_lookup_is_consulted_before_the_static_map_and_a_store_error_is_not_invalid_token(t *testing.T) {
	iss := testIssuers(t)
	row := iss["okta"]
	now := WithClock(func() time.Time { return fixedNow })
	v := NewValidator(Issuers{}, now, WithIssuerLookup(func(_ context.Context, idp string) (IssuerConfig, bool, error) {
		return row, idp == "okta", nil
	}))
	if _, err := v.Validate(context.Background(), "okta", tokenFile(t, "okta_agent1.jwt"), testNonce); err != nil {
		t.Fatalf("stored provider: %v", err)
	}
	down := NewValidator(iss, now, WithIssuerLookup(func(context.Context, string) (IssuerConfig, bool, error) {
		return IssuerConfig{}, false, errors.New("database down")
	}))
	if _, err := down.Validate(context.Background(), "okta", tokenFile(t, "okta_agent1.jwt"), testNonce); err == nil || errors.Is(err, ErrInvalidToken) {
		t.Fatalf("lookup failure = %v, want a store error that is not ErrInvalidToken", err)
	}
}

func Test_hung_discovery_of_one_issuer_does_not_block_another(t *testing.T) {
	release := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); hung.Close() })
	iss := testIssuers(t)
	iss["hung"] = IssuerConfig{Issuer: hung.URL, Audience: testAudience}
	v := NewValidator(iss, WithClock(func() time.Time { return fixedNow }))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := v.Validate(ctx, "hung", tokenFile(t, "okta_agent1.jwt"), "")
		done <- err
	}()
	if _, err := v.Validate(context.Background(), "okta", tokenFile(t, "okta_agent1.jwt"), testNonce); err != nil {
		t.Fatalf("okta login while another issuer hangs: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("the hung discovery returned %v, want ErrInvalidToken", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("discovery ignored the request context")
	}
}

func Test_default_http_client_has_a_timeout(t *testing.T) {
	if v := NewValidator(Issuers{}); v.client.Timeout <= 0 {
		t.Fatal("the default discovery/JWKS client has no timeout")
	}
}

func Test_parse_issuers(t *testing.T) {
	got, err := ParseIssuers(`{"okta":{"issuer":"https://acme.okta.test","audience":"c1"}}`)
	if err != nil || got["okta"].GroupsClaim != DefaultGroupsClaim {
		t.Fatalf("ParseIssuers = %+v, %v", got, err)
	}
	if got, err := ParseIssuers("  "); err != nil || len(got) != 0 {
		t.Fatalf("blank = %+v, %v", got, err)
	}
	for _, bad := range []string{`{"okta":{"issuer":"x"}}`, `not json`, `{"":{"issuer":"x","audience":"y"}}`} {
		if _, err := ParseIssuers(bad); err == nil {
			t.Errorf("ParseIssuers(%s) accepted", bad)
		}
	}
}

func Test_groupsOf(t *testing.T) {
	cases := []struct {
		in   any
		want []string
	}{
		{[]any{"b", "a", "a", " "}, []string{"a", "b"}},
		{"solo", []string{"solo"}},
		{nil, nil},
		{[]any{1, "x"}, []string{"x"}},
		{42, nil},
	}
	for _, tc := range cases {
		if got := groupsOf(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("groupsOf(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
