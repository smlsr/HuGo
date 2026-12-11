package ports

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

// SecretScheme identifies the backing secret provider encoded in a secret
// reference URI ("<scheme>:<key>").
type SecretScheme string

const (
	// SecretSchemeKeychain addresses a secret stored in the local OS keychain
	// (for example "keychain:mcp/github/token").
	SecretSchemeKeychain SecretScheme = "keychain"

	// SecretSchemeGSM addresses a secret stored in Google Cloud Secret Manager
	// (for example "gsm:SESSION_SIGNING_KEY").
	SecretSchemeGSM SecretScheme = "gsm"

	// SecretSchemeEnv addresses a secret sourced from an environment variable
	// (for example "env:DATABASE_URL").
	SecretSchemeEnv SecretScheme = "env"
)

// ErrInvalidSecretRef is returned when a secret reference string is empty,
// lacks a supported scheme (keychain:, gsm:, env:), or has an invalid key.
// It wraps ErrInvalidInput so callers can match either sentinel with errors.Is.
var ErrInvalidSecretRef = fmt.Errorf("%w: invalid secret reference", ErrInvalidInput)

// SecretRef is a parsed secret reference locator consisting of a supported
// SecretScheme and a non-empty backend key. SecretRef never carries a secret
// value.
type SecretRef struct {
	Scheme SecretScheme
	Key    string
}

// String formats SecretRef into its canonical "<scheme>:<key>" form.
func (r SecretRef) String() string {
	return string(r.Scheme) + ":" + r.Key
}

// ParseSecretRef parses and validates a secret reference string with one of the
// supported schemes: "keychain:", "gsm:", or "env:".
func ParseSecretRef(raw string) (SecretRef, error) {
	schemeRaw, key, ok := strings.Cut(raw, ":")
	if !ok || key == "" {
		return SecretRef{}, ErrInvalidSecretRef
	}

	scheme := SecretScheme(schemeRaw)
	switch scheme {
	case SecretSchemeKeychain, SecretSchemeGSM, SecretSchemeEnv:
	default:
		return SecretRef{}, ErrInvalidSecretRef
	}

	for _, r := range key {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return SecretRef{}, ErrInvalidSecretRef
		}
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." {
			return SecretRef{}, ErrInvalidSecretRef
		}
	}

	return SecretRef{Scheme: scheme, Key: key}, nil
}

// Secrets reads and writes secret values addressed by SecretRef strings
// ("keychain:<key>", "gsm:<key>", "env:<key>").
//
// Implementations MUST NEVER log secret values or embed secret values in error
// messages. Get returns ErrNotFound when the referenced secret does not exist,
// and ErrInvalidSecretRef when ref is malformed or uses an unsupported scheme.
type Secrets interface {
	Get(ctx context.Context, ref string) (string, error)
	Put(ctx context.Context, ref string, value string) error
}
