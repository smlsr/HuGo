// Package loopback implements HUGO's web-login-first app authentication
// handoff service (`F30`, ticket CAP-AUTH-WEB-LOOPBACK) with strict
// `127.0.0.1` / `[::1]` loopback callback validation, PKCE S256 verification,
// constant-time state checking, atomic single-use code exchange, and manual
// fallback codes.
package loopback

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

const (
	// LogEventName is the structured slog event name for CAP-AUTH-WEB-LOOPBACK.
	LogEventName = "auth.auth_loopback"

	pkceVerifierBytes = 32
	stateKeyBytes     = 24
	handoffKeyBytes   = 32
	exchangeCodeBytes = 32

	// Unambiguous uppercase base32 alphabet (omits 0, O, 1, I, L) for manual codes.
	manualCodeAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
)

// GeneratePKCE creates a cryptographically random RFC 7636 PKCE verifier and
// its corresponding S256 base64url challenge.
func GeneratePKCE() (verifier string, challenge string, err error) {
	var raw [pkceVerifierBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", fmt.Errorf("auth/loopback: generate pkce verifier: %w", err)
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw[:])
	challenge = ComputeS256Challenge(verifier)
	return verifier, challenge, nil
}

// ComputeS256Challenge computes the RFC 7636 S256 PKCE code challenge
// (`BASE64URL-ENCODE(SHA256(ASCII(verifier)))`).
func ComputeS256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// VerifyPKCES256 validates RFC 7636 verifier syntax and performs a
// constant-time comparison between S256(verifier) and expectedChallenge.
func VerifyPKCES256(verifier, expectedChallenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	for i := 0; i < len(verifier); i++ {
		c := verifier[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		isUnreserved := c == '-' || c == '.' || c == '_' || c == '~'
		if !isAlphaNum && !isUnreserved {
			return false
		}
	}
	if len(expectedChallenge) < 43 || len(expectedChallenge) > 128 {
		return false
	}
	computed := ComputeS256Challenge(verifier)
	return subtle.ConstantTimeCompare([]byte(computed), []byte(expectedChallenge)) == 1
}

// GenerateStateKey generates a random CSRF/handoff correlation `state` (`st_<base64url>`).
func GenerateStateKey() (string, error) {
	var raw [stateKeyBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("auth/loopback: generate state key: %w", err)
	}
	return "st_" + base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// GenerateHandoffKey generates a 256-bit client-side `handoff_key` secret
// (`hk_<base64url>`) and its lowercase hex SHA-256 digest (`handoff_key_hash`).
// Only `handoff_key_hash` is sent on `startAppAuthHandoff`; the plaintext
// `handoff_key` stays client-side via URL fragment `#handoff_key=<key>` ->
// browser `sessionStorage` -> `X-Hugo-Handoff-Key` header and is proven on exchange.
func GenerateHandoffKey() (key string, hash string, err error) {
	var raw [handoffKeyBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", fmt.Errorf("auth/loopback: generate handoff key: %w", err)
	}
	key = "hk_" + base64.RawURLEncoding.EncodeToString(raw[:])
	return key, HashSecret(key), nil
}

// GenerateExchangeCode generates an opaque single-use exchange code bound to handoffID.
func GenerateExchangeCode(handoffID string) (string, error) {
	var raw [exchangeCodeBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("auth/loopback: generate exchange code: %w", err)
	}
	return "hxc_" + strings.TrimSpace(handoffID) + "_" + base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// GenerateManualCode generates a human-copyable single-use fallback code in
// `HUGO-XXXX-XXXX` format using an unambiguous 32-character alphabet (40 bits
// of entropy paired with handoff_id, state_key, and PKCE S256 code_verifier).
func GenerateManualCode() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("auth/loopback: generate manual code: %w", err)
	}
	chars := make([]byte, 8)
	for i, b := range raw {
		chars[i] = manualCodeAlphabet[int(b)%len(manualCodeAlphabet)]
	}
	return "HUGO-" + string(chars[0:4]) + "-" + string(chars[4:8]), nil
}

// NormalizeManualCode trims surrounding whitespace and uppercases a manual
// fallback code so user paste/entry variations still match its stored hash.
func NormalizeManualCode(raw string) string {
	return strings.ToUpper(strings.TrimSpace(raw))
}

// HashSecret returns the lowercase hex SHA-256 digest of a secret or nonce.
func HashSecret(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// ConstantTimeHashEqual compares two hex SHA-256 strings in constant time.
func ConstantTimeHashEqual(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
