// Package install implements Ed25519 plugin bundle signing and verification,
// consent-gated transactional plugin installation, permission-diff updates,
// uninstall, and digest revocation sync (ticket PLG-INSTALL, CR-003 / D-041,
// docs/spec/EXTENSIONS.md, docs/spec/DESIGN.md §13, docs/spec/DOMAIN-FLOWS.md F9).
package install

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for PLG-INSTALL.
	LogEvent = "plg.plg_install"

	// SignatureAlgorithmEd25519 identifies Ed25519 signatures over the bundle digest.
	SignatureAlgorithmEd25519 = "ed25519"

	// SignatureEnvelopeVersion is the schema version for JSON .sig files.
	SignatureEnvelopeVersion = 1

	// MaxSignatureFileBytes bounds .sig file reads to prevent memory abuse.
	MaxSignatureFileBytes int64 = 16 * 1024

	// Canonical machine-readable error codes returned by package install.
	CodeBadSignature         = "bad_signature"
	CodeConsentRequired      = "consent_required"
	CodePermissionEscalation = "permission_escalation"
	CodeRevokedDigest        = "revoked_digest"
	CodeAlreadyInstalled     = "already_installed"
	CodeNotInstalled         = "not_installed"
	CodeUntrustedActor       = "untrusted_actor"
	CodeInvalidBundle        = "invalid_bundle"
	CodeUnpackFailed         = "unpack_failed"
)

// CodedError carries a stable machine-readable code while wrapping underlying
// sentinel errors so callers can match with errors.Is and ErrorCode.
type CodedError struct {
	code   string
	msg    string
	causes []error
}

// Code returns the stable machine-readable error code.
func (e *CodedError) Code() string {
	if e == nil {
		return ""
	}
	return e.code
}

// Error returns a concise secret-free message prefixed with the error code.
func (e *CodedError) Error() string {
	if e == nil {
		return ""
	}
	if e.msg == "" {
		return e.code
	}
	return e.code + ": " + e.msg
}

// Unwrap exposes wrapped sentinel errors for errors.Is / errors.As.
func (e *CodedError) Unwrap() []error {
	if e == nil {
		return nil
	}
	return e.causes
}

func newCodedError(code, msg string, causes ...error) *CodedError {
	return &CodedError{
		code:   code,
		msg:    msg,
		causes: causes,
	}
}

// ErrorCode returns the canonical install error code embedded in err, or empty
// string if err is not a CodedError.
func ErrorCode(err error) string {
	var ce *CodedError
	if errors.As(err, &ce) && ce != nil {
		return ce.Code()
	}
	return ""
}

var (
	// ErrBadSignature indicates the plugin bundle's Ed25519 signature failed
	// verification or the bundle files do not match its canonical digest.
	ErrBadSignature = newCodedError(CodeBadSignature, "plugin signature verification failed", ports.ErrInvalidInput)

	// ErrConsentRequired indicates the person has not granted sufficient
	// consent covering the plugin's digest and declared permissions.
	ErrConsentRequired = newCodedError(CodeConsentRequired, "explicit human consent is required", ports.ErrInvalidInput)

	// ErrPermissionEscalation indicates a plugin update requests new
	// permissions or introduces/modifies executable skill scripts, requiring
	// fresh human consent over the permission diff.
	ErrPermissionEscalation = newCodedError(CodePermissionEscalation, "plugin update expands permissions or changes skill script digests", ErrConsentRequired, ports.ErrInvalidInput)

	// ErrRevokedDigest indicates the plugin bundle's digest has been revoked
	// and is refused for installation or update.
	ErrRevokedDigest = newCodedError(CodeRevokedDigest, "plugin digest has been revoked", ports.ErrConflict)

	// ErrAlreadyInstalled indicates a plugin with the same name is already
	// installed in the caller's account.
	ErrAlreadyInstalled = newCodedError(CodeAlreadyInstalled, "plugin is already installed", ports.ErrConflict)

	// ErrNotInstalled indicates no plugin with the requested name is installed
	// in the caller's account.
	ErrNotInstalled = newCodedError(CodeNotInstalled, "plugin is not installed", ports.ErrNotFound)

	// ErrUntrustedActor indicates an untrusted or tainted caller attempted to
	// install, update, uninstall, or grant consent for a plugin (DOMAIN-FLOWS F2).
	ErrUntrustedActor = newCodedError(CodeUntrustedActor, "untrusted or tainted actor cannot manage plugins or grant consent", ports.ErrInvalidInput)
)

// SignatureEnvelope is the optional structured JSON representation of a `.sig`
// sidecar file produced alongside `<name>-<version>.hugoplugin`.
type SignatureEnvelope struct {
	Version   int    `json:"version"`
	Algorithm string `json:"algorithm"`
	Digest    string `json:"digest"`
	Signature string `json:"signature"`
	KeyID     string `json:"key_id,omitempty"`
	Publisher string `json:"publisher,omitempty"`
}

// GenerateKeyPair creates a fresh Ed25519 publisher keypair using crypto/rand.
func GenerateKeyPair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("plugin install: generate ed25519 keypair: %w", err)
	}
	return pub, priv, nil
}

// SignDigest produces the 64-byte Ed25519 signature over a non-zero 32-byte
// canonical bundle digest.
func SignDigest(digest [32]byte, priv ed25519.PrivateKey) ([]byte, error) {
	if isZeroDigest(digest) {
		return nil, fmt.Errorf("%w: bundle digest is empty", ports.ErrInvalidInput)
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: invalid ed25519 private key length", ports.ErrInvalidInput)
	}
	sig := ed25519.Sign(priv, digest[:])
	return sig, nil
}

// VerifyDigest verifies a 64-byte Ed25519 signature over digest using pub.
// Any malformed key, malformed signature, zero digest, or signature mismatch
// fails closed with ErrBadSignature without panicking.
func VerifyDigest(digest [32]byte, sig []byte, pub ed25519.PublicKey) error {
	if isZeroDigest(digest) {
		return newCodedError(CodeBadSignature, "bundle digest is empty", ErrBadSignature)
	}
	if len(pub) != ed25519.PublicKeySize {
		return newCodedError(CodeBadSignature, "invalid ed25519 public key length", ErrBadSignature)
	}
	if len(sig) != ed25519.SignatureSize {
		return newCodedError(CodeBadSignature, "invalid ed25519 signature length", ErrBadSignature)
	}
	if !ed25519.Verify(pub, digest[:], sig) {
		return ErrBadSignature
	}
	return nil
}

// Sign verifies that b's files match its canonical digest and returns the
// 64-byte Ed25519 signature over b.Digest.
func Sign(b *bundle.Bundle, priv ed25519.PrivateKey) ([]byte, error) {
	if b == nil {
		return nil, fmt.Errorf("%w: nil bundle", ports.ErrInvalidInput)
	}
	if err := DigestMatchesBundle(b); err != nil {
		return nil, err
	}
	return SignDigest(b.Digest, priv)
}

// Verify checks that b's files match its canonical digest (detecting in-memory
// tampering) and verifies the Ed25519 signature over b.Digest using pub.
func Verify(b *bundle.Bundle, sig []byte, pub ed25519.PublicKey) error {
	if b == nil {
		return newCodedError(CodeBadSignature, "nil bundle", ErrBadSignature)
	}
	if err := DigestMatchesBundle(b); err != nil {
		return newCodedError(CodeBadSignature, "bundle digest mismatch", ErrBadSignature)
	}
	return VerifyDigest(b.Digest, sig, pub)
}

// VerifyAny verifies sig over b against a list of candidate Ed25519 public
// keys, returning the index of the first matching key or ErrBadSignature.
func VerifyAny(b *bundle.Bundle, sig []byte, keys []ed25519.PublicKey) (int, error) {
	if b == nil || len(keys) == 0 {
		return -1, ErrBadSignature
	}
	if err := DigestMatchesBundle(b); err != nil {
		return -1, newCodedError(CodeBadSignature, "bundle digest mismatch", ErrBadSignature)
	}
	for idx, pub := range keys {
		if VerifyDigest(b.Digest, sig, pub) == nil {
			return idx, nil
		}
	}
	return -1, ErrBadSignature
}

// VerifyWithPublisherKeys verifies sig over b against active (non-revoked)
// publisher keys from DB-MCP-SKILLS (`publisher_keys`), returning the matching
// PublisherKey record or ErrBadSignature.
func VerifyWithPublisherKeys(b *bundle.Bundle, sig []byte, keys []mcpskills.PublisherKey) (mcpskills.PublisherKey, error) {
	if b == nil || len(keys) == 0 {
		return mcpskills.PublisherKey{}, ErrBadSignature
	}
	if err := DigestMatchesBundle(b); err != nil {
		return mcpskills.PublisherKey{}, newCodedError(CodeBadSignature, "bundle digest mismatch", ErrBadSignature)
	}
	for _, k := range keys {
		if k.RevokedAt != nil {
			continue
		}
		if len(k.PublicKey) != ed25519.PublicKeySize {
			continue
		}
		if VerifyDigest(b.Digest, sig, ed25519.PublicKey(k.PublicKey)) == nil {
			return k, nil
		}
	}
	return mcpskills.PublisherKey{}, ErrBadSignature
}

// DigestMatchesBundle recomputes the canonical bundle digest from b.Files (when
// present) and checks it in constant time against b.Digest so in-memory file
// modifications cannot bypass signature verification.
func DigestMatchesBundle(b *bundle.Bundle) error {
	if b == nil {
		return fmt.Errorf("%w: nil bundle", ports.ErrInvalidInput)
	}
	if isZeroDigest(b.Digest) {
		return fmt.Errorf("%w: bundle digest is empty", ports.ErrInvalidInput)
	}
	if len(b.Files) == 0 {
		return nil
	}

	modes := make(map[string]uint32, len(b.Entries))
	for _, e := range b.Entries {
		modes[e.Path] = e.Mode
	}

	entries := make([]bundle.FileEntry, 0, len(b.Files))
	for p, data := range b.Files {
		clean, err := bundle.ValidateBundlePath(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		mode := modes[clean]
		if mode == 0 {
			mode = 0o644
		}
		entries = append(entries, bundle.FileEntry{
			Path:   clean,
			SHA256: hex.EncodeToString(sum[:]),
			Mode:   mode,
			Size:   int64(len(data)),
		})
	}
	recomputed := bundle.ComputeDigest(entries)
	if subtle.ConstantTimeCompare(recomputed[:], b.Digest[:]) != 1 {
		return newCodedError(CodeBadSignature, "bundle contents do not match canonical digest", ErrBadSignature)
	}
	return nil
}

// ParseDigestString parses a canonical `"sha256:<64hex>"` or raw `<64hex>`
// SHA-256 digest string into a 32-byte array.
func ParseDigestString(raw string) ([32]byte, error) {
	var out [32]byte
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "sha256:")
	s = strings.ToLower(s)
	if len(s) != 64 {
		return out, fmt.Errorf("%w: invalid sha256 digest length", ports.ErrInvalidInput)
	}
	decoded, err := hex.DecodeString(s)
	if err != nil || len(decoded) != 32 {
		return out, fmt.Errorf("%w: invalid sha256 digest hex", ports.ErrInvalidInput)
	}
	copy(out[:], decoded)
	return out, nil
}

// NormalizeDigest converts `"sha256:<64hex>"` or raw `<64hex>` into lowercase
// canonical `"sha256:<64hex>"`.
func NormalizeDigest(raw string) (string, error) {
	d, err := ParseDigestString(raw)
	if err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(d[:]), nil
}

// NewSignatureEnvelope builds a SignatureEnvelope for b and its raw 64-byte
// Ed25519 signature.
func NewSignatureEnvelope(b *bundle.Bundle, sig []byte, keyID, publisher string) (SignatureEnvelope, error) {
	if b == nil {
		return SignatureEnvelope{}, fmt.Errorf("%w: nil bundle", ports.ErrInvalidInput)
	}
	if len(sig) != ed25519.SignatureSize {
		return SignatureEnvelope{}, fmt.Errorf("%w: invalid ed25519 signature length", ports.ErrInvalidInput)
	}
	if err := DigestMatchesBundle(b); err != nil {
		return SignatureEnvelope{}, err
	}
	return SignatureEnvelope{
		Version:   SignatureEnvelopeVersion,
		Algorithm: SignatureAlgorithmEd25519,
		Digest:    b.CanonicalDigest(),
		Signature: base64.StdEncoding.EncodeToString(sig),
		KeyID:     strings.TrimSpace(keyID),
		Publisher: strings.TrimSpace(publisher),
	}, nil
}

// MarshalSignatureEnvelope encodes env as canonical indented JSON.
func MarshalSignatureEnvelope(env SignatureEnvelope) ([]byte, error) {
	if env.Version == 0 {
		env.Version = SignatureEnvelopeVersion
	}
	if env.Algorithm == "" {
		env.Algorithm = SignatureAlgorithmEd25519
	}
	if env.Algorithm != SignatureAlgorithmEd25519 {
		return nil, fmt.Errorf("%w: unsupported signature algorithm %q", ports.ErrInvalidInput, env.Algorithm)
	}
	rawSig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Signature))
	if err != nil || len(rawSig) != ed25519.SignatureSize {
		return nil, fmt.Errorf("%w: invalid ed25519 signature encoding", ports.ErrInvalidInput)
	}
	normDigest, err := NormalizeDigest(env.Digest)
	if err != nil {
		return nil, err
	}
	env.Digest = normDigest
	out, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("plugin install: encode signature envelope: %w", err)
	}
	return append(out, '\n'), nil
}

// ParseSignature decodes a 64-byte Ed25519 signature from raw bytes, a JSON
// SignatureEnvelope, base64 text, or hex text.
func ParseSignature(raw []byte) ([]byte, error) {
	if len(raw) == ed25519.SignatureSize {
		cp := make([]byte, ed25519.SignatureSize)
		copy(cp, raw)
		return cp, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, newCodedError(CodeBadSignature, "empty signature", ErrBadSignature)
	}
	if trimmed[0] == '{' {
		var env SignatureEnvelope
		if err := json.Unmarshal(trimmed, &env); err != nil {
			return nil, newCodedError(CodeBadSignature, "invalid signature envelope", ErrBadSignature)
		}
		if env.Algorithm != "" && env.Algorithm != SignatureAlgorithmEd25519 {
			return nil, newCodedError(CodeBadSignature, "unsupported signature algorithm", ErrBadSignature)
		}
		sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Signature))
		if err != nil || len(sig) != ed25519.SignatureSize {
			return nil, newCodedError(CodeBadSignature, "invalid signature bytes in envelope", ErrBadSignature)
		}
		return sig, nil
	}
	s := string(trimmed)
	if len(s) == ed25519.SignatureSize*2 {
		if decoded, err := hex.DecodeString(s); err == nil && len(decoded) == ed25519.SignatureSize {
			return decoded, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(s); err == nil && len(decoded) == ed25519.SignatureSize {
			return decoded, nil
		}
	}
	return nil, newCodedError(CodeBadSignature, "unrecognized signature format", ErrBadSignature)
}

// WriteSignatureFile atomically writes a SignatureEnvelope to path (0644).
func WriteSignatureFile(path string, env SignatureEnvelope) error {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return fmt.Errorf("%w: signature file path is required", ports.ErrInvalidInput)
	}
	data, err := MarshalSignatureEnvelope(env)
	if err != nil {
		return err
	}
	dir := filepath.Dir(clean)
	tmp, err := os.CreateTemp(dir, ".hugo-sig-*")
	if err != nil {
		return fmt.Errorf("plugin install: create temp signature file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("plugin install: chmod signature file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("plugin install: write signature file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("plugin install: close signature file: %w", err)
	}
	if err := os.Rename(tmpPath, clean); err != nil {
		return fmt.Errorf("plugin install: rename signature file: %w", err)
	}
	cleanup = false
	return nil
}

// ReadSignatureFile reads and parses a bounded `.sig` regular file (rejecting
// symlinks and oversized files). When the file contains a SignatureEnvelope,
// env is populated; raw binary/base64/hex `.sig` files return sig with a
// minimal env carrying Algorithm.
func ReadSignatureFile(path string) (SignatureEnvelope, []byte, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return SignatureEnvelope{}, nil, fmt.Errorf("%w: signature file path is required", ports.ErrInvalidInput)
	}
	linfo, err := os.Lstat(clean)
	if err != nil {
		return SignatureEnvelope{}, nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return SignatureEnvelope{}, nil, fmt.Errorf("%w: signature path must be a regular file", ports.ErrInvalidInput)
	}
	if linfo.Size() > MaxSignatureFileBytes {
		return SignatureEnvelope{}, nil, fmt.Errorf("%w: signature file exceeds %d bytes", ports.ErrInvalidInput, MaxSignatureFileBytes)
	}
	f, err := os.Open(clean)
	if err != nil {
		return SignatureEnvelope{}, nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return SignatureEnvelope{}, nil, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return SignatureEnvelope{}, nil, fmt.Errorf("%w: signature file changed during read", ports.ErrInvalidInput)
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxSignatureFileBytes+1))
	if err != nil {
		return SignatureEnvelope{}, nil, err
	}
	if int64(len(raw)) > MaxSignatureFileBytes {
		return SignatureEnvelope{}, nil, fmt.Errorf("%w: signature file exceeds %d bytes", ports.ErrInvalidInput, MaxSignatureFileBytes)
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var env SignatureEnvelope
		if err := json.Unmarshal(trimmed, &env); err != nil {
			return SignatureEnvelope{}, nil, newCodedError(CodeBadSignature, "invalid signature envelope", ErrBadSignature)
		}
		sig, err := ParseSignature(trimmed)
		if err != nil {
			return SignatureEnvelope{}, nil, err
		}
		if env.Digest != "" {
			norm, nerr := NormalizeDigest(env.Digest)
			if nerr != nil {
				return SignatureEnvelope{}, nil, newCodedError(CodeBadSignature, "invalid digest in signature envelope", ErrBadSignature)
			}
			env.Digest = norm
		}
		return env, sig, nil
	}

	sig, err := ParseSignature(raw)
	if err != nil {
		return SignatureEnvelope{}, nil, err
	}
	return SignatureEnvelope{
		Version:   SignatureEnvelopeVersion,
		Algorithm: SignatureAlgorithmEd25519,
		Signature: base64.StdEncoding.EncodeToString(sig),
	}, sig, nil
}

// EncodePublicKeyPEM encodes pub as a SubjectPublicKeyInfo (PKIX) PEM block.
func EncodePublicKeyPEM(pub ed25519.PublicKey) ([]byte, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: invalid ed25519 public key length", ports.ErrInvalidInput)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, fmt.Errorf("plugin install: marshal ed25519 public key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// ParsePublicKey parses an Ed25519 public key from raw 32 bytes, PKIX PEM,
// 64-char hex, or base64 encoding.
func ParsePublicKey(raw []byte) (ed25519.PublicKey, error) {
	if len(raw) == ed25519.PublicKeySize {
		cp := make(ed25519.PublicKey, ed25519.PublicKeySize)
		copy(cp, raw)
		return cp, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty public key", ports.ErrInvalidInput)
	}
	if block, _ := pem.Decode(trimmed); block != nil {
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid public key PEM", ports.ErrInvalidInput)
		}
		pub, ok := parsed.(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("%w: PEM key is not Ed25519", ports.ErrInvalidInput)
		}
		return pub, nil
	}
	s := string(trimmed)
	if len(s) == ed25519.PublicKeySize*2 {
		if decoded, err := hex.DecodeString(s); err == nil && len(decoded) == ed25519.PublicKeySize {
			return ed25519.PublicKey(decoded), nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(s); err == nil && len(decoded) == ed25519.PublicKeySize {
			return ed25519.PublicKey(decoded), nil
		}
	}
	return nil, fmt.Errorf("%w: unsupported ed25519 public key encoding", ports.ErrInvalidInput)
}

// EncodePrivateKeyPEM encodes priv as a PKCS#8 PEM block.
func EncodePrivateKeyPEM(priv ed25519.PrivateKey) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: invalid ed25519 private key length", ports.ErrInvalidInput)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, fmt.Errorf("plugin install: marshal ed25519 private key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// ParsePrivateKey parses an Ed25519 private key from PKCS#8 PEM, raw 64-byte
// private key, raw 32-byte seed, hex (64 or 128 chars), or base64 encoding.
func ParsePrivateKey(raw []byte) (ed25519.PrivateKey, error) {
	if len(raw) == ed25519.PrivateKeySize {
		cp := make(ed25519.PrivateKey, ed25519.PrivateKeySize)
		copy(cp, raw)
		return cp, nil
	}
	if len(raw) == ed25519.SeedSize {
		return ed25519.NewKeyFromSeed(raw), nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty private key", ports.ErrInvalidInput)
	}
	if block, _ := pem.Decode(trimmed); block != nil {
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid private key PEM", ports.ErrInvalidInput)
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok || len(priv) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("%w: PEM key is not Ed25519", ports.ErrInvalidInput)
		}
		return priv, nil
	}
	s := string(trimmed)
	if len(s) == ed25519.SeedSize*2 || len(s) == ed25519.PrivateKeySize*2 {
		if decoded, err := hex.DecodeString(s); err == nil {
			if len(decoded) == ed25519.SeedSize {
				return ed25519.NewKeyFromSeed(decoded), nil
			}
			if len(decoded) == ed25519.PrivateKeySize {
				return ed25519.PrivateKey(decoded), nil
			}
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(s); err == nil {
			if len(decoded) == ed25519.SeedSize {
				return ed25519.NewKeyFromSeed(decoded), nil
			}
			if len(decoded) == ed25519.PrivateKeySize {
				return ed25519.PrivateKey(decoded), nil
			}
		}
	}
	return nil, fmt.Errorf("%w: unsupported ed25519 private key encoding", ports.ErrInvalidInput)
}

func isZeroDigest(d [32]byte) bool {
	var zero [32]byte
	return subtle.ConstantTimeCompare(d[:], zero[:]) == 1
}
