package googlejit_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	sso "github.com/ttec-digital-humanify/ssokit"

	"github.com/hugo-ai/hugo/internal/auth/googlejit"
)

func makeSyntheticJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdr, err := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(hdr) + "." +
		base64.RawURLEncoding.EncodeToString(payload) + "." +
		base64.RawURLEncoding.EncodeToString([]byte("sig"))
}

func TestExtractVerifiedClaimsRejectsMissingEmailWithPreferredUsernameFallback(t *testing.T) {
	tests := []struct {
		name    string
		claims  map[string]any
		ident   sso.Identity
		wantErr error
	}{
		{
			name: "omitted_email_with_preferred_username_and_email_verified_true",
			claims: map[string]any{
				"iss":                "https://accounts.google.com",
				"sub":                "google-sub-attacker",
				"preferred_username": "attacker@gmail.com",
				"email_verified":     true,
			},
			ident: sso.Identity{
				IDP:          "google",
				Subject:      "google-sub-attacker",
				Email:        "attacker@gmail.com",
				EmailTrusted: true,
			},
			wantErr: googlejit.ErrInvalidClaims,
		},
		{
			name: "empty_email_with_preferred_username_and_email_verified_true",
			claims: map[string]any{
				"iss":                "https://accounts.google.com",
				"sub":                "google-sub-attacker",
				"email":              "",
				"preferred_username": "attacker@gmail.com",
				"email_verified":     true,
			},
			ident: sso.Identity{
				IDP:          "google",
				Subject:      "google-sub-attacker",
				Email:        "attacker@gmail.com",
				EmailTrusted: true,
			},
			wantErr: googlejit.ErrInvalidClaims,
		},
		{
			name: "whitespace_email_with_preferred_username",
			claims: map[string]any{
				"iss":                "https://accounts.google.com",
				"sub":                "google-sub-attacker",
				"email":              "   ",
				"preferred_username": "attacker@gmail.com",
				"email_verified":     true,
			},
			ident: sso.Identity{
				IDP:          "google",
				Subject:      "google-sub-attacker",
				Email:        "attacker@gmail.com",
				EmailTrusted: true,
			},
			wantErr: googlejit.ErrInvalidClaims,
		},
		{
			name: "mismatched_raw_email_and_identity_email",
			claims: map[string]any{
				"iss":            "https://accounts.google.com",
				"sub":            "google-sub-1",
				"email":          "victim@gmail.com",
				"email_verified": true,
			},
			ident: sso.Identity{
				IDP:          "google",
				Subject:      "google-sub-1",
				Email:        "attacker@gmail.com",
				EmailTrusted: true,
			},
			wantErr: googlejit.ErrInvalidClaims,
		},
		{
			name: "missing_raw_sub",
			claims: map[string]any{
				"iss":            "https://accounts.google.com",
				"email":          "user@gmail.com",
				"email_verified": true,
			},
			ident: sso.Identity{
				IDP:          "google",
				Subject:      "google-sub-1",
				Email:        "user@gmail.com",
				EmailTrusted: true,
			},
			wantErr: googlejit.ErrInvalidClaims,
		},
		{
			name: "missing_email_verified_claim",
			claims: map[string]any{
				"iss":   "https://accounts.google.com",
				"sub":   "google-sub-1",
				"email": "user@gmail.com",
			},
			ident: sso.Identity{
				IDP:          "google",
				Subject:      "google-sub-1",
				Email:        "user@gmail.com",
				EmailTrusted: true,
			},
			wantErr: googlejit.ErrUnverifiedEmail,
		},
		{
			name: "email_verified_false",
			claims: map[string]any{
				"iss":            "https://accounts.google.com",
				"sub":            "google-sub-1",
				"email":          "user@gmail.com",
				"email_verified": false,
			},
			ident: sso.Identity{
				IDP:          "google",
				Subject:      "google-sub-1",
				Email:        "user@gmail.com",
				EmailTrusted: false,
			},
			wantErr: googlejit.ErrUnverifiedEmail,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			jwt := makeSyntheticJWT(t, tc.claims)
			_, err := googlejit.ExtractVerifiedClaims(jwt, tc.ident)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ExtractVerifiedClaims() err = %v, want %v", err, tc.wantErr)
			}
		})
	}

	t.Run("valid_explicit_email_and_email_verified_true", func(t *testing.T) {
		jwt := makeSyntheticJWT(t, map[string]any{
			"iss":            "https://accounts.google.com",
			"sub":            "google-sub-ok",
			"email":          "  NewGoogle@Gmail.Test ",
			"email_verified": true,
			"name":           "New Google User",
			"picture":        "https://lh3.googleusercontent.com/avatar.png",
			"locale":         "en-US",
		})
		got, err := googlejit.ExtractVerifiedClaims(jwt, sso.Identity{
			IDP:          "google",
			Subject:      "google-sub-ok",
			Email:        "NewGoogle@Gmail.Test",
			EmailTrusted: true,
		})
		if err != nil {
			t.Fatalf("ExtractVerifiedClaims valid: %v", err)
		}
		if got.Email != "newgoogle@gmail.test" || !got.EmailVerified || got.Subject != "google-sub-ok" {
			t.Fatalf("unexpected verified claims: %+v", got)
		}
	})
}
