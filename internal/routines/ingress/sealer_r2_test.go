package ingress

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
)

func generatePKCS8PEMWithEqualsPadding(t *testing.T) string {
	t.Helper()
	// ECDSA P-384 PKCS#8 DER is 185 bytes (185 % 3 == 2), so base64 encoding
	// always ends with '=' padding right before "-----END PRIVATE KEY-----".
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey(P384): %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("x509.MarshalPKCS8PrivateKey: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: der,
	})
	pemStr := string(pemBytes)
	if !strings.Contains(pemStr, "=\n-----END PRIVATE KEY-----") {
		t.Fatalf("expected PKCS#8 PEM body to contain '=' padding before PEM footer, got:\n%s", pemStr)
	}
	return pemStr
}

// TestBugbotR2_4_KeyringParserPreservesPEMPrivateKeyEntropy verifies Round 2 Finding 4:
// parseSealerKeyMaterial / newSecretSealerFromKeyRing must NOT split multi-line
// PKCS#8 PEM private keys on base64 '=' padding before "-----END PRIVATE KEY-----",
// and two distinct PEM keys sharing the identical PEM footer MUST derive completely
// different AES-256-GCM sealing keys.
func TestBugbotR2_4_KeyringParserPreservesPEMPrivateKeyEntropy(t *testing.T) {
	pem1 := generatePKCS8PEMWithEqualsPadding(t)
	pem2 := generatePKCS8PEMWithEqualsPadding(t)
	if pem1 == pem2 {
		t.Fatalf("expected two distinct generated PKCS#8 PEM keys")
	}

	entries1 := parseSealerKeyMaterial(strings.TrimSpace(pem1))
	entries2 := parseSealerKeyMaterial(strings.TrimSpace(pem2))
	if len(entries1) != 1 || len(entries2) != 1 {
		t.Fatalf("expected single whole-key entry for each PEM, got len1=%d len2=%d", len(entries1), len(entries2))
	}
	if string(entries1[0]) != strings.TrimSpace(pem1) {
		t.Fatalf("PEM 1 material was truncated/altered by parseSealerKeyMaterial")
	}
	if string(entries2[0]) != strings.TrimSpace(pem2) {
		t.Fatalf("PEM 2 material was truncated/altered by parseSealerKeyMaterial")
	}

	sealer1, err := newSecretSealerFromKeyRing(pem1, sealerPurposeFromSession)
	if err != nil {
		t.Fatalf("newSecretSealerFromKeyRing(pem1): %v", err)
	}
	sealer1Copy, err := newSecretSealerFromKeyRing(pem1, sealerPurposeFromSession)
	if err != nil {
		t.Fatalf("newSecretSealerFromKeyRing(pem1 copy): %v", err)
	}
	sealer2, err := newSecretSealerFromKeyRing(pem2, sealerPurposeFromSession)
	if err != nil {
		t.Fatalf("newSecretSealerFromKeyRing(pem2): %v", err)
	}

	const (
		acctID    = "01J9ACME000000000000000001"
		epID      = "01J9WEBEP00000000000000001"
		routineID = "01J9RTN0000000000000000001"
		secret    = "whsec_pem_entropy_test_secret_0123456789abcdef"
	)

	ct1, err := sealer1.Seal(acctID, epID, routineID, secret)
	if err != nil {
		t.Fatalf("sealer1.Seal: %v", err)
	}
	ct2, err := sealer2.Seal(acctID, epID, routineID, secret)
	if err != nil {
		t.Fatalf("sealer2.Seal: %v", err)
	}
	if ct1 == ct2 {
		t.Fatalf("two distinct PEM keys produced identical sealed ciphertext")
	}

	// Same PEM key on another pod must unseal cleanly.
	got1, err := sealer1Copy.Unseal(acctID, epID, routineID, ct1)
	if err != nil || got1 != secret {
		t.Fatalf("sealer1Copy.Unseal = (%q, %v), want (%q, nil)", got1, err, secret)
	}

	// Distinct PEM key with the exact same "-----END PRIVATE KEY-----" footer MUST FAIL to unseal!
	if _, err := sealer2.Unseal(acctID, epID, routineID, ct1); !errors.Is(err, ErrSecretCorrupt) {
		t.Fatalf("sealer2.Unseal(ct1) error = %v, want ErrSecretCorrupt (keys must NOT collide on PEM footer!)", err)
	}
	if _, err := sealer1.Unseal(acctID, epID, routineID, ct2); !errors.Is(err, ErrSecretCorrupt) {
		t.Fatalf("sealer1.Unseal(ct2) error = %v, want ErrSecretCorrupt", err)
	}

	t.Run("valid_keyring_formats_still_parse_and_rotate", func(t *testing.T) {
		// Explicit keyring: prefix and standard comma-separated v2=...,v1=... both work.
		for _, ring := range []string{
			"keyring:v2=second-secret-material,v1=first-secret-material",
			"v2=second-secret-material,v1=first-secret-material",
		} {
			entries := parseSealerKeyMaterial(ring)
			if len(entries) != 2 || string(entries[0]) != "second-secret-material" || string(entries[1]) != "first-secret-material" {
				t.Fatalf("parseSealerKeyMaterial(%q) = %q, want [second-secret-material first-secret-material]", ring, entries)
			}
			oldSealer, err := newSecretSealerFromKeyRing("v1=first-secret-material", sealerPurposeFromKMS)
			if err != nil {
				t.Fatalf("oldSealer: %v", err)
			}
			rotatedSealer, err := newSecretSealerFromKeyRing(ring, sealerPurposeFromKMS)
			if err != nil {
				t.Fatalf("rotatedSealer: %v", err)
			}
			sealedOld, err := oldSealer.Seal(acctID, epID, routineID, secret)
			if err != nil {
				t.Fatalf("oldSealer.Seal: %v", err)
			}
			unsealed, err := rotatedSealer.Unseal(acctID, epID, routineID, sealedOld)
			if err != nil || unsealed != secret {
				t.Fatalf("rotatedSealer.Unseal(old) = (%q, %v), want (%q, nil)", unsealed, err, secret)
			}
		}
	})

	t.Run("raw_base64_and_slash_plus_tokens_not_split", func(t *testing.T) {
		rawB64 := base64.StdEncoding.EncodeToString([]byte("short-raw-16byte")) // ends with ==
		if got := parseSealerKeyMaterial(rawB64); len(got) != 1 || string(got[0]) != rawB64 {
			t.Fatalf("raw base64 %q was split: %q", rawB64, got)
		}
		slashTok := "abc/def+ghi=jklmnopqrstuvwxyz"
		if got := parseSealerKeyMaterial(slashTok); len(got) != 1 || string(got[0]) != slashTok {
			t.Fatalf("token with '/' and '+' before '=' was split: %q", got)
		}
	})
}
