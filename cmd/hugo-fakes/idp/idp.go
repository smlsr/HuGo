// Package idp implements the deterministic fake OIDC Identity Provider mounted
// at /fake/idp in hugo-fakes (docs/spec/AUTH-TENANCY.md, docs/spec/FIXTURES.md).
//
// Endpoints served (both at root when prefix-stripped by mountFake and under
// /fake/idp when invoked directly):
//   - GET  /.well-known/openid-configuration
//   - GET  /jwks (and /.well-known/jwks.json)
//   - GET/POST /authorize (auto-approves persona named by login_hint; PKCE S256)
//   - POST /token (validates single-use code, redirect_uri, client_id, PKCE S256)
//   - GET/POST /userinfo (validates Bearer access_token)
package idp

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
)

const (
	// DefaultIssuer is the canonical local ingress issuer for the fake IdP.
	DefaultIssuer = "https://hugo.localtest.me/fake/idp"
	// DefaultAudience is the default client_id / aud used in recorded tokens.
	DefaultAudience = "hugo-web"
	// DefaultMountPath is the ingress path prefix where the fake IdP is mounted.
	DefaultMountPath = "/fake/idp"
	// DefaultScope is the default OIDC scope granted when omitted.
	DefaultScope = "openid profile email groups"
	// DefaultCodeTTL is the lifetime of an issued authorization code.
	DefaultCodeTTL = 10 * time.Minute
	// DefaultTokenTTL is the lifetime of issued id_token and access_token JWTs.
	DefaultTokenTTL = 1 * time.Hour

	// RecordedIssuedAtUnix (2026-01-01T00:00:00Z) and RecordedExpiresAtUnix
	// (2050-01-01T00:00:00Z) keep non-expired recorded token fixtures valid
	// under wall-clock verification while remaining 100% deterministic.
	RecordedIssuedAtUnix  int64 = 1767225600
	RecordedExpiresAtUnix int64 = 2524608000
	// RecordedExpiredIssuedAtUnix (2023-11-14T22:13:20Z) and
	// RecordedExpiredAtUnix (2023-11-14T23:13:20Z) anchor the expired fixture.
	RecordedExpiredIssuedAtUnix int64 = 1700000000
	RecordedExpiredAtUnix       int64 = 1700003600
	// RecordedNonce is embedded in the recorded token fixtures.
	RecordedNonce = "recorded-nonce-v1"

	envSigningKey = "FAKE_IDP_SIGNING_KEY"
	envIssuer     = "FAKE_IDP_ISSUER"

	primaryKeySeed = "hugo-fake-idp-rs256-signing-key-v1"
	wrongKeySeed   = "hugo-fake-idp-rs256-wrong-key-v1"

	maxTokenBodyBytes = 1 << 20
)

// Sentinel errors returned by ID token verification.
var (
	ErrMalformedToken = errors.New("malformed jwt")
	ErrUnsupportedAlg = errors.New("unsupported jwt alg")
	ErrUnknownKID     = errors.New("unknown jwt kid")
	ErrBadSignature   = errors.New("invalid jwt signature")
	ErrExpired        = errors.New("jwt expired")
	ErrWrongIssuer    = errors.New("jwt issuer mismatch")
	ErrWrongAudience  = errors.New("jwt audience mismatch")
)

// User represents a persona entry loaded from fixtures/data/idp/users.yaml.
type User struct {
	Sub               string   `json:"sub"`
	Email             string   `json:"email"`
	EmailVerified     bool     `json:"email_verified"`
	Name              string   `json:"name"`
	PreferredUsername string   `json:"preferred_username,omitempty"`
	Account           string   `json:"account,omitempty"`
	Accounts          []string `json:"accounts,omitempty"`
	Groups            []string `json:"groups"`
}

// Directory holds the loaded fake IdP user catalog from users.yaml.
type Directory struct {
	DefaultAudience string
	Users           []User
	byEmail         map[string]User
	bySub           map[string]User
}

// Lookup finds a user by case-insensitive email or exact subject.
func (d *Directory) Lookup(hint string) (User, bool) {
	if d == nil {
		return User{}, false
	}
	trimmed := strings.TrimSpace(hint)
	if trimmed == "" {
		return User{}, false
	}
	if u, ok := d.byEmail[strings.ToLower(trimmed)]; ok {
		return u, true
	}
	if u, ok := d.bySub[trimmed]; ok {
		return u, true
	}
	return User{}, false
}

// PublicJWK represents an RFC 7517 public RSA JWK for RS256 verification.
type PublicJWK struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// JWKS represents an RFC 7517 JSON Web Key Set.
type JWKS struct {
	Keys []PublicJWK `json:"keys"`
}

// PrivateJWK represents an RFC 7517 private RSA JWK (e.g. FAKE_IDP_SIGNING_KEY).
type PrivateJWK struct {
	Kty string `json:"kty"`
	Use string `json:"use,omitempty"`
	Alg string `json:"alg,omitempty"`
	Kid string `json:"kid,omitempty"`
	N   string `json:"n"`
	E   string `json:"e"`
	D   string `json:"d"`
	P   string `json:"p"`
	Q   string `json:"q"`
	Dp  string `json:"dp,omitempty"`
	Dq  string `json:"dq,omitempty"`
	Qi  string `json:"qi,omitempty"`
}

// Signer signs and verifies RS256 JWTs for the fake IdP.
type Signer struct {
	PrivateKey *rsa.PrivateKey
	Kid        string
}

// PublicJWK returns the RFC 7517 public JWK representation of s.
func (s *Signer) PublicJWK() PublicJWK {
	nB64 := base64.RawURLEncoding.EncodeToString(s.PrivateKey.PublicKey.N.Bytes())
	eB64 := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(s.PrivateKey.PublicKey.E)).Bytes())
	return PublicJWK{
		Kty: "RSA",
		Use: "sig",
		Alg: "RS256",
		Kid: s.Kid,
		N:   nB64,
		E:   eB64,
	}
}

// JWKS returns a single-key JWKS containing s's public JWK.
func (s *Signer) JWKS() JWKS {
	return JWKS{Keys: []PublicJWK{s.PublicJWK()}}
}

// JWTHeader is the JWS protected header for RS256 JWTs.
type JWTHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid"`
}

// IDTokenClaims holds standard OIDC id_token claims plus HUGO group claims.
type IDTokenClaims struct {
	Issuer            string   `json:"iss"`
	Subject           string   `json:"sub"`
	Audience          string   `json:"aud"`
	ExpiresAt         int64    `json:"exp"`
	IssuedAt          int64    `json:"iat"`
	AuthTime          int64    `json:"auth_time,omitempty"`
	Nonce             string   `json:"nonce,omitempty"`
	Email             string   `json:"email"`
	EmailVerified     bool     `json:"email_verified"`
	Name              string   `json:"name,omitempty"`
	PreferredUsername string   `json:"preferred_username,omitempty"`
	Groups            []string `json:"groups"`
	Accounts          []string `json:"accounts,omitempty"`
}

// AccessTokenClaims holds claims for the fake IdP's Bearer access_token.
type AccessTokenClaims struct {
	Issuer   string `json:"iss"`
	Subject  string `json:"sub"`
	Audience string `json:"aud"`
	Scope    string `json:"scope,omitempty"`
	TokenUse string `json:"token_use"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

// DiscoveryDocument mirrors the OIDC Discovery 1.0 provider metadata response.
type DiscoveryDocument struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	JWKSURI                           string   `json:"jwks_uri"`
	UserInfoEndpoint                  string   `json:"userinfo_endpoint"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	SubjectTypesSupported             []string `json:"subject_types_supported"`
	IDTokenSigningAlgValuesSupported  []string `json:"id_token_signing_alg_values_supported"`
	ScopesSupported                   []string `json:"scopes_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	ClaimsSupported                   []string `json:"claims_supported"`
}

// TokenResponse mirrors the OAuth 2.0 / OIDC token endpoint response body.
type TokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
	IDToken     string `json:"id_token"`
	Scope       string `json:"scope,omitempty"`
}

// ErrorResponse mirrors the RFC 6749 OAuth 2.0 JSON error body.
type ErrorResponse struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description,omitempty"`
}

// UserInfoResponse mirrors the OIDC UserInfo endpoint JSON payload.
type UserInfoResponse struct {
	Sub               string   `json:"sub"`
	Email             string   `json:"email"`
	EmailVerified     bool     `json:"email_verified"`
	Name              string   `json:"name,omitempty"`
	PreferredUsername string   `json:"preferred_username,omitempty"`
	Groups            []string `json:"groups"`
	Accounts          []string `json:"accounts,omitempty"`
}

// Config configures a fake OIDC IdP Handler.
type Config struct {
	Directory *Directory
	Signer    *Signer
	Issuer    string
	MountPath string
	Now       func() time.Time
	CodeTTL   time.Duration
	TokenTTL  time.Duration
}

type authCodeEntry struct {
	User                User
	ClientID            string
	RedirectURI         string
	CodeChallenge       string
	CodeChallengeMethod string
	Nonce               string
	Scope               string
	Issuer              string
	ExpiresAt           time.Time
}

// Handler serves the fake OIDC IdP HTTP endpoints.
type Handler struct {
	dir       *Directory
	signer    *Signer
	issuer    string
	mountPath string
	nowFn     func() time.Time
	codeTTL   time.Duration
	tokenTTL  time.Duration

	mu    sync.Mutex
	codes map[string]authCodeEntry
}

var (
	primarySignerOnce sync.Once
	primarySignerVal  *Signer
	primarySignerErr  error

	wrongSignerOnce sync.Once
	wrongSignerVal  *Signer
	wrongSignerErr  error
)

// DefaultSigner returns the process-cached deterministic RSA-2048 signer whose
// public JWK matches fixtures/data/idp/tokens/jwks.json. No private key
// material is stored on disk.
func DefaultSigner() (*Signer, error) {
	primarySignerOnce.Do(func() {
		primarySignerVal, primarySignerErr = deterministicSigner(primaryKeySeed)
	})
	return primarySignerVal, primarySignerErr
}

// WrongSigner returns a second deterministic RSA-2048 signer used exclusively
// to generate the bad_signature recorded token fixture.
func WrongSigner() (*Signer, error) {
	wrongSignerOnce.Do(func() {
		wrongSignerVal, wrongSignerErr = deterministicSigner(wrongKeySeed)
	})
	return wrongSignerVal, wrongSignerErr
}

// ResolveSigner resolves the signing key from FAKE_IDP_SIGNING_KEY (RFC 7517
// private RSA JWK JSON) when set, falling back to DefaultSigner().
func ResolveSigner(getenv func(string) string) (*Signer, error) {
	if getenv != nil {
		if raw := strings.TrimSpace(getenv(envSigningKey)); raw != "" {
			return ParsePrivateJWK([]byte(raw))
		}
	}
	return DefaultSigner()
}

// ParsePrivateJWK parses an RFC 7517 private RSA JWK JSON blob into a Signer.
func ParsePrivateJWK(raw []byte) (*Signer, error) {
	var jwk PrivateJWK
	if err := json.Unmarshal(raw, &jwk); err != nil {
		return nil, fmt.Errorf("parse rsa private jwk: %w", err)
	}
	if jwk.Kty != "RSA" {
		return nil, fmt.Errorf("unsupported jwk kty %q: expected RSA", jwk.Kty)
	}
	n, err := decodeBigInt(jwk.N)
	if err != nil {
		return nil, fmt.Errorf("decode jwk n: %w", err)
	}
	eBig, err := decodeBigInt(jwk.E)
	if err != nil {
		return nil, fmt.Errorf("decode jwk e: %w", err)
	}
	if !eBig.IsInt64() || eBig.Int64() < 3 {
		return nil, errors.New("invalid jwk e")
	}
	d, err := decodeBigInt(jwk.D)
	if err != nil {
		return nil, fmt.Errorf("decode jwk d: %w", err)
	}
	p, err := decodeBigInt(jwk.P)
	if err != nil {
		return nil, fmt.Errorf("decode jwk p: %w", err)
	}
	q, err := decodeBigInt(jwk.Q)
	if err != nil {
		return nil, fmt.Errorf("decode jwk q: %w", err)
	}

	priv := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{
			N: n,
			E: int(eBig.Int64()),
		},
		D:      d,
		Primes: []*big.Int{p, q},
	}
	priv.Precompute()
	if err := priv.Validate(); err != nil {
		return nil, fmt.Errorf("validate rsa private jwk: %w", err)
	}

	kid := strings.TrimSpace(jwk.Kid)
	if kid == "" {
		kid = computeRSAThumbprintKid(&priv.PublicKey)
	}
	return &Signer{PrivateKey: priv, Kid: kid}, nil
}

// ParsePublicJWK converts a PublicJWK into an *rsa.PublicKey.
func ParsePublicJWK(jwk PublicJWK) (*rsa.PublicKey, error) {
	if jwk.Kty != "RSA" {
		return nil, fmt.Errorf("unsupported jwk kty %q", jwk.Kty)
	}
	n, err := decodeBigInt(jwk.N)
	if err != nil {
		return nil, fmt.Errorf("decode jwk n: %w", err)
	}
	eBig, err := decodeBigInt(jwk.E)
	if err != nil {
		return nil, fmt.Errorf("decode jwk e: %w", err)
	}
	if !eBig.IsInt64() || eBig.Int64() < 3 {
		return nil, errors.New("invalid jwk e")
	}
	return &rsa.PublicKey{N: n, E: int(eBig.Int64())}, nil
}

func decodeBigInt(b64 string) (*big.Int, error) {
	trimmed := strings.TrimSpace(b64)
	if trimmed == "" {
		return nil, errors.New("empty base64url integer")
	}
	raw, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, errors.New("zero-length integer")
	}
	return new(big.Int).SetBytes(raw), nil
}

// computeRSAThumbprintKid matches scripts/secrets/bootstrap.sh's RFC 7638
// SHA-256 thumbprint kid derivation (first 16 bytes, base64url without padding).
func computeRSAThumbprintKid(pub *rsa.PublicKey) string {
	nB64 := base64.RawURLEncoding.EncodeToString(pub.N.Bytes())
	eB64 := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())
	thumbInput := fmt.Sprintf(`{"e":%q,"kty":"RSA","n":%q}`, eB64, nB64)
	sum := sha256.Sum256([]byte(thumbInput))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// deterministicSigner derives a repeatable RSA-2048 keypair from seed using a
// SHA-256 counter stream and prime search, avoiding Go's non-deterministic
// randutil.MaybeReadByte in rsa.GenerateKey and keeping private key material
// out of git.
func deterministicSigner(seed string) (*Signer, error) {
	const rsaExp = 65537
	bigE := big.NewInt(rsaExp)
	bigOne := big.NewInt(1)
	bigTwo := big.NewInt(2)
	minDiff := new(big.Int).Lsh(bigOne, 924)

	findPrime := func(label string, startCounter uint32) (*big.Int, uint32) {
		for counter := startCounter; ; counter++ {
			cand := deterministic1024BitOdd(seed, label, counter)
			// Walk odd integers from this seed block until a prime coprime to e is found.
			for step := 0; step < 4096; step++ {
				if cand.BitLen() == 1024 {
					pm1 := new(big.Int).Sub(cand, bigOne)
					if new(big.Int).Mod(pm1, bigE).Sign() != 0 && cand.ProbablyPrime(20) {
						return cand, counter + 1
					}
				}
				cand = new(big.Int).Add(cand, bigTwo)
			}
		}
	}

	p, _ := findPrime("p", 0)
	var q *big.Int
	for qCounter := uint32(0); ; {
		candQ, nextCounter := findPrime("q", qCounter)
		qCounter = nextCounter
		if p.Cmp(candQ) == 0 {
			continue
		}
		diff := new(big.Int).Abs(new(big.Int).Sub(p, candQ))
		if diff.Cmp(minDiff) <= 0 {
			continue
		}
		prod := new(big.Int).Mul(p, candQ)
		if prod.BitLen() == 2048 {
			q = candQ
			break
		}
	}

	n := new(big.Int).Mul(p, q)
	phi := new(big.Int).Mul(new(big.Int).Sub(p, bigOne), new(big.Int).Sub(q, bigOne))
	d := new(big.Int).ModInverse(bigE, phi)
	if d == nil {
		return nil, errors.New("failed to compute modular inverse for deterministic rsa key")
	}

	priv := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: n, E: rsaExp},
		D:         d,
		Primes:    []*big.Int{p, q},
	}
	priv.Precompute()
	if err := priv.Validate(); err != nil {
		return nil, fmt.Errorf("validate deterministic rsa key: %w", err)
	}
	return &Signer{
		PrivateKey: priv,
		Kid:        computeRSAThumbprintKid(&priv.PublicKey),
	}, nil
}

func deterministic1024BitOdd(seed, label string, counter uint32) *big.Int {
	var buf [128]byte
	var ctr [4]byte
	binary.BigEndian.PutUint32(ctr[:], counter)
	for block := uint32(0); block < 4; block++ {
		h := sha256.New()
		_, _ = h.Write([]byte(seed))
		_, _ = h.Write([]byte(":"))
		_, _ = h.Write([]byte(label))
		_, _ = h.Write([]byte(":"))
		_, _ = h.Write(ctr[:])
		var blk [4]byte
		binary.BigEndian.PutUint32(blk[:], block)
		_, _ = h.Write(blk[:])
		copy(buf[block*32:(block+1)*32], h.Sum(nil))
	}
	// Ensure 1024-bit magnitude with top two bits set so p*q is 2048 bits, and odd.
	buf[0] |= 0xC0
	buf[127] |= 0x01
	return new(big.Int).SetBytes(buf[:])
}

// SignJWT signs claims with RS256 using s.PrivateKey and header kid override
// (or s.Kid when kidOverride is empty).
func (s *Signer) SignJWT(claims any, kidOverride string) (string, error) {
	kid := strings.TrimSpace(kidOverride)
	if kid == "" {
		kid = s.Kid
	}
	hdr := JWTHeader{
		Alg: "RS256",
		Typ: "JWT",
		Kid: kid,
	}
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return "", fmt.Errorf("marshal jwt header: %w", err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("marshal jwt claims: %w", err)
	}

	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." +
		base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.PrivateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign rs256 jwt: %w", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// VerifyIDToken validates an RS256 id_token against jwks, expectedIssuer,
// expectedAudience, and now. If expectedIssuer or expectedAudience is empty,
// that claim check is skipped.
func VerifyIDToken(token string, jwks JWKS, expectedIssuer, expectedAudience string, now time.Time) (*JWTHeader, *IDTokenClaims, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return nil, nil, fmt.Errorf("%w: expected 3 segments", ErrMalformedToken)
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, nil, fmt.Errorf("%w: decode header", ErrMalformedToken)
	}
	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, nil, fmt.Errorf("%w: decode claims", ErrMalformedToken)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, nil, fmt.Errorf("%w: decode signature", ErrMalformedToken)
	}

	var hdr JWTHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, nil, fmt.Errorf("%w: unmarshal header", ErrMalformedToken)
	}
	if hdr.Alg != "RS256" {
		return nil, nil, fmt.Errorf("%w: %q", ErrUnsupportedAlg, hdr.Alg)
	}

	var matchedKey *rsa.PublicKey
	for _, k := range jwks.Keys {
		if hdr.Kid == "" || k.Kid == hdr.Kid {
			pub, err := ParsePublicJWK(k)
			if err != nil {
				return nil, nil, fmt.Errorf("%w: %v", ErrMalformedToken, err)
			}
			matchedKey = pub
			break
		}
	}
	if matchedKey == nil {
		return nil, nil, fmt.Errorf("%w: %q", ErrUnknownKID, hdr.Kid)
	}

	signingInput := parts[0] + "." + parts[1]
	digest := sha256.Sum256([]byte(signingInput))
	if err := rsa.VerifyPKCS1v15(matchedKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return nil, nil, ErrBadSignature
	}

	var claims IDTokenClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return nil, nil, fmt.Errorf("%w: unmarshal claims", ErrMalformedToken)
	}

	if now.IsZero() {
		now = time.Now().UTC()
	}
	if claims.ExpiresAt <= now.UTC().Unix() {
		return &hdr, &claims, ErrExpired
	}
	if expectedIssuer != "" && claims.Issuer != expectedIssuer {
		return &hdr, &claims, fmt.Errorf("%w: got %q want %q", ErrWrongIssuer, claims.Issuer, expectedIssuer)
	}
	if expectedAudience != "" && claims.Audience != expectedAudience {
		return &hdr, &claims, fmt.Errorf("%w: got %q want %q", ErrWrongAudience, claims.Audience, expectedAudience)
	}
	return &hdr, &claims, nil
}

// S256Challenge computes the RFC 7636 S256 PKCE code_challenge for verifier.
func S256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// NewHandlerFromDir loads users.yaml from dir/idp/users.yaml (or dir/users.yaml
// if dir already points at the idp fixture directory) and constructs a Handler.
func NewHandlerFromDir(dir string) (*Handler, error) {
	usersPath := filepath.Join(dir, "idp", "users.yaml")
	if _, err := os.Stat(usersPath); err != nil {
		alt := filepath.Join(dir, "users.yaml")
		if _, altErr := os.Stat(alt); altErr == nil {
			usersPath = alt
		}
	}
	directory, err := LoadUsersFile(usersPath)
	if err != nil {
		return nil, fmt.Errorf("load idp users from %q: %w", usersPath, err)
	}
	signer, err := ResolveSigner(os.Getenv)
	if err != nil {
		return nil, fmt.Errorf("resolve idp signing key: %w", err)
	}
	return NewHandler(Config{
		Directory: directory,
		Signer:    signer,
		Issuer:    strings.TrimSpace(os.Getenv(envIssuer)),
		MountPath: DefaultMountPath,
	})
}

// NewHandler creates a fake OIDC IdP Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Directory == nil {
		return nil, errors.New("idp directory is required")
	}
	signer := cfg.Signer
	if signer == nil {
		var err error
		signer, err = DefaultSigner()
		if err != nil {
			return nil, err
		}
	}
	mountPath := strings.TrimRight(strings.TrimSpace(cfg.MountPath), "/")
	if mountPath == "" {
		mountPath = DefaultMountPath
	}
	if !strings.HasPrefix(mountPath, "/") {
		mountPath = "/" + mountPath
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	codeTTL := cfg.CodeTTL
	if codeTTL <= 0 {
		codeTTL = DefaultCodeTTL
	}
	tokenTTL := cfg.TokenTTL
	if tokenTTL <= 0 {
		tokenTTL = DefaultTokenTTL
	}
	return &Handler{
		dir:       cfg.Directory,
		signer:    signer,
		issuer:    strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/"),
		mountPath: mountPath,
		nowFn:     nowFn,
		codeTTL:   codeTTL,
		tokenTTL:  tokenTTL,
		codes:     make(map[string]authCodeEntry),
	}, nil
}

// Signer returns the active RS256 signer used by h.
func (h *Handler) Signer() *Signer {
	return h.signer
}

// ServeHTTP dispatches OIDC discovery, JWKS, authorize, token, and userinfo requests.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if path == h.mountPath {
		path = "/"
	} else if strings.HasPrefix(path, h.mountPath+"/") {
		path = strings.TrimPrefix(path, h.mountPath)
	}

	switch path {
	case "/.well-known/openid-configuration":
		h.handleDiscovery(w, r)
	case "/jwks", "/.well-known/jwks.json":
		h.handleJWKS(w, r)
	case "/authorize":
		h.handleAuthorize(w, r)
	case "/token":
		h.handleToken(w, r)
	case "/userinfo":
		h.handleUserInfo(w, r)
	default:
		writeJSON(w, http.StatusNotFound, ErrorResponse{
			Error:            "not_found",
			ErrorDescription: "unknown idp endpoint",
		})
	}
}

func (h *Handler) resolveIssuer(r *http.Request) string {
	if h.issuer != "" {
		return h.issuer
	}
	proto := firstForwardedValue(r.Header.Get("X-Forwarded-Proto"))
	proto = strings.ToLower(proto)
	if proto != "http" && proto != "https" {
		if r.TLS != nil {
			proto = "https"
		} else {
			proto = "http"
		}
	}
	host := firstForwardedValue(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		host = "hugo.localtest.me"
	}
	if proto == "https" {
		host = strings.TrimSuffix(host, ":443")
	} else if proto == "http" {
		host = strings.TrimSuffix(host, ":80")
	}
	return proto + "://" + host + h.mountPath
}

func firstForwardedValue(raw string) string {
	if raw == "" {
		return ""
	}
	first, _, _ := strings.Cut(raw, ",")
	return strings.TrimSpace(first)
}

func (h *Handler) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, ErrorResponse{
			Error:            "method_not_allowed",
			ErrorDescription: "discovery requires GET or HEAD",
		})
		return
	}

	iss := h.resolveIssuer(r)
	doc := DiscoveryDocument{
		Issuer:                            iss,
		AuthorizationEndpoint:             iss + "/authorize",
		TokenEndpoint:                     iss + "/token",
		JWKSURI:                           iss + "/jwks",
		UserInfoEndpoint:                  iss + "/userinfo",
		ResponseTypesSupported:            []string{"code"},
		GrantTypesSupported:               []string{"authorization_code"},
		SubjectTypesSupported:             []string{"public"},
		IDTokenSigningAlgValuesSupported:  []string{"RS256"},
		ScopesSupported:                   []string{"openid", "profile", "email", "groups"},
		TokenEndpointAuthMethodsSupported: []string{"none", "client_secret_post", "client_secret_basic"},
		CodeChallengeMethodsSupported:     []string{"S256"},
		ClaimsSupported: []string{
			"iss", "sub", "aud", "exp", "iat", "auth_time", "nonce",
			"email", "email_verified", "name", "preferred_username", "groups", "accounts",
		},
	}

	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (h *Handler) handleJWKS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, ErrorResponse{
			Error:            "method_not_allowed",
			ErrorDescription: "jwks requires GET or HEAD",
		})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		return
	}
	writeJSON(w, http.StatusOK, h.signer.JWKS())
}

func (h *Handler) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, ErrorResponse{
			Error:            "method_not_allowed",
			ErrorDescription: "authorize requires GET or POST",
		})
		return
	}

	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxTokenBodyBytes)
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Error:            "invalid_request",
			ErrorDescription: "malformed form parameters",
		})
		return
	}
	param := func(key string) string {
		if v := strings.TrimSpace(r.Form.Get(key)); v != "" {
			return v
		}
		return strings.TrimSpace(r.URL.Query().Get(key))
	}

	redirectURI := param("redirect_uri")
	parsedRedirect, err := validateRedirectURI(redirectURI)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Error:            "invalid_request",
			ErrorDescription: err.Error(),
		})
		return
	}

	clientID := param("client_id")
	if clientID == "" {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Error:            "invalid_request",
			ErrorDescription: "client_id is required",
		})
		return
	}

	state := param("state")
	redirectError := func(code, desc string) {
		q := parsedRedirect.Query()
		q.Set("error", code)
		if desc != "" {
			q.Set("error_description", desc)
		}
		if state != "" {
			q.Set("state", state)
		}
		parsedRedirect.RawQuery = q.Encode()
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, parsedRedirect.String(), http.StatusFound)
	}

	responseType := param("response_type")
	if responseType != "code" {
		redirectError("unsupported_response_type", "only response_type=code is supported")
		return
	}

	codeChallenge := param("code_challenge")
	codeChallengeMethod := param("code_challenge_method")
	if codeChallenge == "" {
		redirectError("invalid_request", "PKCE code_challenge is required")
		return
	}
	if codeChallengeMethod != "S256" {
		redirectError("invalid_request", "PKCE code_challenge_method must be S256")
		return
	}

	loginHint := param("login_hint")
	if loginHint == "" {
		redirectError("login_required", "login_hint is required")
		return
	}

	user, ok := h.dir.Lookup(loginHint)
	if !ok {
		// Never echo or log the refused email in the error response.
		redirectError("access_denied", "unknown user")
		return
	}

	scope := param("scope")
	if scope == "" {
		scope = DefaultScope
	}
	nonce := param("nonce")

	code, err := generateOpaqueCode()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{
			Error:            "server_error",
			ErrorDescription: "failed to generate authorization code",
		})
		return
	}

	now := h.nowFn().UTC()
	h.mu.Lock()
	for k, v := range h.codes {
		if now.After(v.ExpiresAt) {
			delete(h.codes, k)
		}
	}
	h.codes[code] = authCodeEntry{
		User:                user,
		ClientID:            clientID,
		RedirectURI:         redirectURI,
		CodeChallenge:       codeChallenge,
		CodeChallengeMethod: codeChallengeMethod,
		Nonce:               nonce,
		Scope:               scope,
		Issuer:              h.resolveIssuer(r),
		ExpiresAt:           now.Add(h.codeTTL),
	}
	h.mu.Unlock()

	q := parsedRedirect.Query()
	q.Set("code", code)
	if state != "" {
		q.Set("state", state)
	}
	parsedRedirect.RawQuery = q.Encode()

	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, parsedRedirect.String(), http.StatusFound)
}

func validateRedirectURI(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, errors.New("redirect_uri is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("redirect_uri is malformed")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("redirect_uri must be an absolute http or https URL")
	}
	if u.Fragment != "" {
		return nil, errors.New("redirect_uri must not include a fragment")
	}
	return u, nil
}

func generateOpaqueCode() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

type tokenRequest struct {
	GrantType    string `json:"grant_type"`
	Code         string `json:"code"`
	RedirectURI  string `json:"redirect_uri"`
	ClientID     string `json:"client_id"`
	CodeVerifier string `json:"code_verifier"`
}

func (h *Handler) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, ErrorResponse{
			Error:            "method_not_allowed",
			ErrorDescription: "token endpoint requires POST",
		})
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")

	req, err := parseTokenRequest(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Error:            "invalid_request",
			ErrorDescription: err.Error(),
		})
		return
	}

	if basicClientID, _, ok := r.BasicAuth(); ok && strings.TrimSpace(basicClientID) != "" {
		if unescaped, err := url.QueryUnescape(basicClientID); err == nil {
			basicClientID = unescaped
		}
		basicClientID = strings.TrimSpace(basicClientID)
		if req.ClientID != "" && req.ClientID != basicClientID {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{
				Error:            "invalid_client",
				ErrorDescription: "conflicting client_id in body and Authorization header",
			})
			return
		}
		req.ClientID = basicClientID
	}

	if req.GrantType != "authorization_code" {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Error:            "unsupported_grant_type",
			ErrorDescription: "only grant_type=authorization_code is supported",
		})
		return
	}

	if req.Code == "" {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Error:            "invalid_grant",
			ErrorDescription: "authorization code is required",
		})
		return
	}

	// Consume the authorization code atomically so it is strictly single-use
	// and cannot be brute-forced across retries.
	h.mu.Lock()
	entry, exists := h.codes[req.Code]
	if exists {
		delete(h.codes, req.Code)
	}
	h.mu.Unlock()

	now := h.nowFn().UTC()
	if !exists || now.After(entry.ExpiresAt) {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Error:            "invalid_grant",
			ErrorDescription: "authorization code is invalid, expired, or already used",
		})
		return
	}

	if req.RedirectURI == "" || req.RedirectURI != entry.RedirectURI {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Error:            "invalid_grant",
			ErrorDescription: "redirect_uri does not match authorization request",
		})
		return
	}

	if req.ClientID == "" || req.ClientID != entry.ClientID {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Error:            "invalid_grant",
			ErrorDescription: "client_id does not match authorization request",
		})
		return
	}

	if req.CodeVerifier == "" {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Error:            "invalid_grant",
			ErrorDescription: "PKCE code_verifier is required",
		})
		return
	}
	computedChallenge := S256Challenge(req.CodeVerifier)
	if subtle.ConstantTimeCompare([]byte(computedChallenge), []byte(entry.CodeChallenge)) != 1 {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Error:            "invalid_grant",
			ErrorDescription: "PKCE code_verifier does not match code_challenge",
		})
		return
	}

	groups := make([]string, len(entry.User.Groups))
	copy(groups, entry.User.Groups)

	var accounts []string
	if len(entry.User.Accounts) > 0 {
		accounts = make([]string, len(entry.User.Accounts))
		copy(accounts, entry.User.Accounts)
	}

	prefUser := entry.User.PreferredUsername
	if prefUser == "" {
		prefUser = entry.User.Email
	}

	iss := entry.Issuer
	if iss == "" {
		iss = h.resolveIssuer(r)
	}
	exp := now.Add(h.tokenTTL)

	idClaims := IDTokenClaims{
		Issuer:            iss,
		Subject:           entry.User.Sub,
		Audience:          entry.ClientID,
		ExpiresAt:         exp.Unix(),
		IssuedAt:          now.Unix(),
		AuthTime:          now.Unix(),
		Nonce:             entry.Nonce,
		Email:             entry.User.Email,
		EmailVerified:     entry.User.EmailVerified,
		Name:              entry.User.Name,
		PreferredUsername: prefUser,
		Groups:            groups,
		Accounts:          accounts,
	}
	idToken, err := h.signer.SignJWT(idClaims, "")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{
			Error:            "server_error",
			ErrorDescription: "failed to sign id_token",
		})
		return
	}

	accessClaims := AccessTokenClaims{
		Issuer:   iss,
		Subject:  entry.User.Sub,
		Audience: entry.ClientID,
		Scope:    entry.Scope,
		TokenUse: "access",
		IssuedAt: now.Unix(),
		Expires:  exp.Unix(),
	}
	accessToken, err := h.signer.SignJWT(accessClaims, "")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{
			Error:            "server_error",
			ErrorDescription: "failed to sign access_token",
		})
		return
	}

	writeJSON(w, http.StatusOK, TokenResponse{
		AccessToken: accessToken,
		TokenType:   "Bearer",
		ExpiresIn:   int64(h.tokenTTL / time.Second),
		IDToken:     idToken,
		Scope:       entry.Scope,
	})
}

func parseTokenRequest(r *http.Request) (tokenRequest, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxTokenBodyBytes+1))
	if err != nil {
		return tokenRequest{}, errors.New("failed to read request body")
	}
	if len(body) > maxTokenBodyBytes {
		return tokenRequest{}, errors.New("request body too large")
	}

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "application/json") {
		var req tokenRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return tokenRequest{}, errors.New("malformed json body")
		}
		req.GrantType = strings.TrimSpace(req.GrantType)
		req.Code = strings.TrimSpace(req.Code)
		req.RedirectURI = strings.TrimSpace(req.RedirectURI)
		req.ClientID = strings.TrimSpace(req.ClientID)
		req.CodeVerifier = strings.TrimSpace(req.CodeVerifier)
		return req, nil
	}

	vals, err := url.ParseQuery(string(body))
	if err != nil {
		return tokenRequest{}, errors.New("malformed form body")
	}
	return tokenRequest{
		GrantType:    strings.TrimSpace(vals.Get("grant_type")),
		Code:         strings.TrimSpace(vals.Get("code")),
		RedirectURI:  strings.TrimSpace(vals.Get("redirect_uri")),
		ClientID:     strings.TrimSpace(vals.Get("client_id")),
		CodeVerifier: strings.TrimSpace(vals.Get("code_verifier")),
	}, nil
}

func (h *Handler) handleUserInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, ErrorResponse{
			Error:            "method_not_allowed",
			ErrorDescription: "userinfo requires GET or POST",
		})
		return
	}

	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{
			Error:            "invalid_token",
			ErrorDescription: "bearer access_token is required",
		})
		return
	}
	token := strings.TrimSpace(auth[len("bearer "):])
	claims, err := h.verifyAccessToken(token)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{
			Error:            "invalid_token",
			ErrorDescription: "access_token is invalid or expired",
		})
		return
	}

	user, ok := h.dir.Lookup(claims.Subject)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{
			Error:            "invalid_token",
			ErrorDescription: "unknown token subject",
		})
		return
	}

	groups := make([]string, len(user.Groups))
	copy(groups, user.Groups)
	prefUser := user.PreferredUsername
	if prefUser == "" {
		prefUser = user.Email
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, UserInfoResponse{
		Sub:               user.Sub,
		Email:             user.Email,
		EmailVerified:     user.EmailVerified,
		Name:              user.Name,
		PreferredUsername: prefUser,
		Groups:            groups,
		Accounts:          user.Accounts,
	})
}

func (h *Handler) verifyAccessToken(token string) (*AccessTokenClaims, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return nil, ErrMalformedToken
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrMalformedToken
	}
	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrMalformedToken
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrMalformedToken
	}

	var hdr JWTHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, ErrMalformedToken
	}
	if hdr.Alg != "RS256" {
		return nil, ErrUnsupportedAlg
	}
	if hdr.Kid != "" && hdr.Kid != h.signer.Kid {
		return nil, ErrUnknownKID
	}

	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&h.signer.PrivateKey.PublicKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return nil, ErrBadSignature
	}

	var claims AccessTokenClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return nil, ErrMalformedToken
	}
	if claims.TokenUse != "access" {
		return nil, ErrMalformedToken
	}
	if claims.Expires <= h.nowFn().UTC().Unix() {
		return nil, ErrExpired
	}
	return &claims, nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Content-Type", "application/json")
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// RecordedTokenSpec defines one recorded id_token fixture case under
// fixtures/data/idp/tokens/.
type RecordedTokenSpec struct {
	Name        string        `json:"name"`
	File        string        `json:"file"`
	Description string        `json:"description"`
	Expect      string        `json:"expect"`
	Claims      IDTokenClaims `json:"-"`
	WrongKey    bool          `json:"-"`
}

// RecordedTokenFixtures returns the canonical 9 recorded id_token fixtures
// matching docs/spec/AUTH-TENANCY.md and docs/spec/FIXTURES.md.
func RecordedTokenFixtures(issuer, audience string) []RecordedTokenSpec {
	if issuer == "" {
		issuer = DefaultIssuer
	}
	if audience == "" {
		audience = DefaultAudience
	}
	return []RecordedTokenSpec{
		{
			Name:        "good",
			File:        "good.jwt",
			Description: "Valid RS256 id_token for owner@acme.test with verified email and hugo-owners group.",
			Expect:      "valid",
			Claims: IDTokenClaims{
				Issuer:            issuer,
				Subject:           "fake-sub-owner-acme",
				Audience:          audience,
				IssuedAt:          RecordedIssuedAtUnix,
				ExpiresAt:         RecordedExpiresAtUnix,
				AuthTime:          RecordedIssuedAtUnix,
				Nonce:             RecordedNonce,
				Email:             "owner@acme.test",
				EmailVerified:     true,
				Name:              "Acme Owner",
				PreferredUsername: "owner@acme.test",
				Groups:            []string{"hugo-owners"},
			},
		},
		{
			Name:        "expired",
			File:        "expired.jwt",
			Description: "Validly signed id_token whose exp timestamp is in the past.",
			Expect:      "expired",
			Claims: IDTokenClaims{
				Issuer:            issuer,
				Subject:           "fake-sub-owner-acme",
				Audience:          audience,
				IssuedAt:          RecordedExpiredIssuedAtUnix,
				ExpiresAt:         RecordedExpiredAtUnix,
				AuthTime:          RecordedExpiredIssuedAtUnix,
				Nonce:             RecordedNonce,
				Email:             "owner@acme.test",
				EmailVerified:     true,
				Name:              "Acme Owner",
				PreferredUsername: "owner@acme.test",
				Groups:            []string{"hugo-owners"},
			},
		},
		{
			Name:        "wrong_issuer",
			File:        "wrong_issuer.jwt",
			Description: "Validly signed id_token carrying an untrusted issuer.",
			Expect:      "wrong_issuer",
			Claims: IDTokenClaims{
				Issuer:            "https://evil-idp.example.test/fake/idp",
				Subject:           "fake-sub-owner-acme",
				Audience:          audience,
				IssuedAt:          RecordedIssuedAtUnix,
				ExpiresAt:         RecordedExpiresAtUnix,
				AuthTime:          RecordedIssuedAtUnix,
				Nonce:             RecordedNonce,
				Email:             "owner@acme.test",
				EmailVerified:     true,
				Name:              "Acme Owner",
				PreferredUsername: "owner@acme.test",
				Groups:            []string{"hugo-owners"},
			},
		},
		{
			Name:        "wrong_audience",
			File:        "wrong_audience.jwt",
			Description: "Validly signed id_token minted for a different client_id audience.",
			Expect:      "wrong_audience",
			Claims: IDTokenClaims{
				Issuer:            issuer,
				Subject:           "fake-sub-owner-acme",
				Audience:          "wrong-client-id",
				IssuedAt:          RecordedIssuedAtUnix,
				ExpiresAt:         RecordedExpiresAtUnix,
				AuthTime:          RecordedIssuedAtUnix,
				Nonce:             RecordedNonce,
				Email:             "owner@acme.test",
				EmailVerified:     true,
				Name:              "Acme Owner",
				PreferredUsername: "owner@acme.test",
				Groups:            []string{"hugo-owners"},
			},
		},
		{
			Name:        "bad_signature",
			File:        "bad_signature.jwt",
			Description: "Valid claims advertising the canonical kid but signed with a different RSA key.",
			Expect:      "bad_signature",
			WrongKey:    true,
			Claims: IDTokenClaims{
				Issuer:            issuer,
				Subject:           "fake-sub-owner-acme",
				Audience:          audience,
				IssuedAt:          RecordedIssuedAtUnix,
				ExpiresAt:         RecordedExpiresAtUnix,
				AuthTime:          RecordedIssuedAtUnix,
				Nonce:             RecordedNonce,
				Email:             "owner@acme.test",
				EmailVerified:     true,
				Name:              "Acme Owner",
				PreferredUsername: "owner@acme.test",
				Groups:            []string{"hugo-owners"},
			},
		},
		{
			Name:        "unverified_email",
			File:        "unverified_email.jwt",
			Description: "Validly signed id_token with email_verified set to false (AUTH-TENANCY S4 invariant 1).",
			Expect:      "unverified_email",
			Claims: IDTokenClaims{
				Issuer:            issuer,
				Subject:           "fake-sub-unverified-acme",
				Audience:          audience,
				IssuedAt:          RecordedIssuedAtUnix,
				ExpiresAt:         RecordedExpiresAtUnix,
				AuthTime:          RecordedIssuedAtUnix,
				Nonce:             RecordedNonce,
				Email:             "unverified@acme.test",
				EmailVerified:     false,
				Name:              "Unverified User",
				PreferredUsername: "unverified@acme.test",
				Groups:            []string{"hugo-members"},
			},
		},
		{
			Name:        "unknown_user",
			File:        "unknown_user.jwt",
			Description: "Validly signed id_token for a subject/email not provisioned in HUGO (AUTH-TENANCY S4 invariant 4).",
			Expect:      "unknown_user",
			Claims: IDTokenClaims{
				Issuer:            issuer,
				Subject:           "fake-sub-unknown-stranger",
				Audience:          audience,
				IssuedAt:          RecordedIssuedAtUnix,
				ExpiresAt:         RecordedExpiresAtUnix,
				AuthTime:          RecordedIssuedAtUnix,
				Nonce:             RecordedNonce,
				Email:             "unknown@stranger.test",
				EmailVerified:     true,
				Name:              "Unknown Stranger",
				PreferredUsername: "unknown@stranger.test",
				Groups:            []string{"hugo-members"},
			},
		},
		{
			Name:        "multi_account",
			File:        "multi_account.jwt",
			Description: "Validly signed id_token for a user belonging to multiple accounts (acme and globex) triggering the account chooser.",
			Expect:      "multi_account",
			Claims: IDTokenClaims{
				Issuer:            issuer,
				Subject:           "fake-sub-multi-acme",
				Audience:          audience,
				IssuedAt:          RecordedIssuedAtUnix,
				ExpiresAt:         RecordedExpiresAtUnix,
				AuthTime:          RecordedIssuedAtUnix,
				Nonce:             RecordedNonce,
				Email:             "multi@acme.test",
				EmailVerified:     true,
				Name:              "Multi Account User",
				PreferredUsername: "multi@acme.test",
				Groups:            []string{"hugo-owners", "hugo-members"},
				Accounts:          []string{"acme", "globex"},
			},
		},
		{
			Name:        "no_groups",
			File:        "no_groups.jwt",
			Description: "Validly signed id_token with an empty groups array.",
			Expect:      "no_groups",
			Claims: IDTokenClaims{
				Issuer:            issuer,
				Subject:           "fake-sub-nogroups-acme",
				Audience:          audience,
				IssuedAt:          RecordedIssuedAtUnix,
				ExpiresAt:         RecordedExpiresAtUnix,
				AuthTime:          RecordedIssuedAtUnix,
				Nonce:             RecordedNonce,
				Email:             "nogroups@acme.test",
				EmailVerified:     true,
				Name:              "No Groups User",
				PreferredUsername: "nogroups@acme.test",
				Groups:            []string{},
			},
		},
	}
}

// GenerateRecordedToken signs a RecordedTokenSpec using primary (or wrong with
// primary's kid for bad_signature).
func GenerateRecordedToken(spec RecordedTokenSpec, primary, wrong *Signer) (string, error) {
	if spec.WrongKey {
		return wrong.SignJWT(spec.Claims, primary.Kid)
	}
	return primary.SignJWT(spec.Claims, "")
}

// LoadUsersFile parses a fixtures/data/idp/users.yaml file into a Directory.
func LoadUsersFile(path string) (*Directory, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseUsersYAML(raw)
}

// ParseUsersYAML parses the YAML schema used by fixtures/data/idp/users.yaml
// using only the Go standard library.
func ParseUsersYAML(raw []byte) (*Directory, error) {
	dir := &Directory{
		DefaultAudience: DefaultAudience,
		byEmail:         make(map[string]User),
		bySub:           make(map[string]User),
	}

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	var (
		inUsers        bool
		userItemIndent = -1
		current        *User
		currentList    string // "groups" or "accounts"
		lineNum        int
		flushCurrent   = func() error {
			if current == nil {
				return nil
			}
			u := *current
			u.Sub = strings.TrimSpace(u.Sub)
			u.Email = strings.TrimSpace(u.Email)
			if u.Sub == "" {
				return errors.New("user entry missing sub")
			}
			if u.Email == "" {
				return fmt.Errorf("user %q missing email", u.Sub)
			}
			if u.Groups == nil {
				u.Groups = []string{}
			}
			emailKey := strings.ToLower(u.Email)
			if _, dup := dir.bySub[u.Sub]; dup {
				return fmt.Errorf("duplicate user sub %q", u.Sub)
			}
			if _, dup := dir.byEmail[emailKey]; dup {
				return fmt.Errorf("duplicate user email %q", u.Email)
			}
			dir.Users = append(dir.Users, u)
			dir.bySub[u.Sub] = u
			dir.byEmail[emailKey] = u
			current = nil
			currentList = ""
			return nil
		}
	)

	for scanner.Scan() {
		lineNum++
		line := stripYAMLComment(scanner.Text())
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := countLeadingSpaces(line)
		trimmed := strings.TrimSpace(line)

		if indent == 0 {
			if err := flushCurrent(); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNum, err)
			}
			inUsers = false
			k, v, ok := strings.Cut(trimmed, ":")
			if !ok {
				return nil, fmt.Errorf("line %d: expected key: value", lineNum)
			}
			key := strings.TrimSpace(k)
			val := unquoteYAML(strings.TrimSpace(v))
			switch key {
			case "default_audience":
				if val != "" {
					dir.DefaultAudience = val
				}
			case "users":
				inUsers = true
			default:
				return nil, fmt.Errorf("line %d: unknown top-level key %q", lineNum, key)
			}
			continue
		}

		if !inUsers {
			return nil, fmt.Errorf("line %d: unexpected indented content outside users:", lineNum)
		}

		if strings.HasPrefix(trimmed, "- ") && (userItemIndent == -1 || indent == userItemIndent) {
			if err := flushCurrent(); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNum, err)
			}
			userItemIndent = indent
			current = &User{Groups: []string{}}
			currentList = ""
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			if rest != "" {
				if err := applyUserKV(current, rest, &currentList); err != nil {
					return nil, fmt.Errorf("line %d: %w", lineNum, err)
				}
			}
			continue
		}

		if current == nil {
			return nil, fmt.Errorf("line %d: unexpected field before user item", lineNum)
		}

		if strings.HasPrefix(trimmed, "- ") {
			item := unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
			switch currentList {
			case "groups":
				if item != "" {
					current.Groups = append(current.Groups, item)
				}
			case "accounts":
				if item != "" {
					current.Accounts = append(current.Accounts, item)
				}
			default:
				return nil, fmt.Errorf("line %d: list item outside groups/accounts", lineNum)
			}
			continue
		}

		currentList = ""
		if err := applyUserKV(current, trimmed, &currentList); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNum, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if err := flushCurrent(); err != nil {
		return nil, err
	}
	if len(dir.Users) == 0 {
		return nil, errors.New("users.yaml contains no users")
	}
	return dir, nil
}

func applyUserKV(u *User, kv string, currentList *string) error {
	k, v, ok := strings.Cut(kv, ":")
	if !ok {
		return fmt.Errorf("expected key: value, got %q", kv)
	}
	key := strings.TrimSpace(k)
	rawVal := strings.TrimSpace(v)
	val := unquoteYAML(rawVal)

	switch key {
	case "sub":
		u.Sub = val
	case "email":
		u.Email = val
	case "email_verified":
		b, err := strconv.ParseBool(strings.ToLower(val))
		if err != nil {
			return fmt.Errorf("invalid email_verified %q: %w", val, err)
		}
		u.EmailVerified = b
	case "name":
		u.Name = val
	case "preferred_username":
		u.PreferredUsername = val
	case "account":
		u.Account = val
	case "groups":
		if rawVal == "" {
			u.Groups = []string{}
			*currentList = "groups"
			return nil
		}
		items, err := parseInlineStringList(rawVal)
		if err != nil {
			return fmt.Errorf("invalid groups: %w", err)
		}
		u.Groups = items
	case "accounts":
		if rawVal == "" {
			u.Accounts = []string{}
			*currentList = "accounts"
			return nil
		}
		items, err := parseInlineStringList(rawVal)
		if err != nil {
			return fmt.Errorf("invalid accounts: %w", err)
		}
		u.Accounts = items
	default:
		return fmt.Errorf("unknown user field %q", key)
	}
	return nil
}

func parseInlineStringList(raw string) ([]string, error) {
	if !strings.HasPrefix(raw, "[") || !strings.HasSuffix(raw, "]") {
		return nil, fmt.Errorf("expected inline list [...] or block list, got %q", raw)
	}
	inner := strings.TrimSpace(raw[1 : len(raw)-1])
	if inner == "" {
		return []string{}, nil
	}
	parts := strings.Split(inner, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if item := unquoteYAML(strings.TrimSpace(p)); item != "" {
			out = append(out, item)
		}
	}
	return out, nil
}

func stripYAMLComment(line string) string {
	var inSingle, inDouble bool
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle && (i == 0 || line[i-1] != '\\') {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
				return line[:i]
			}
		}
	}
	return line
}

func countLeadingSpaces(s string) int {
	n := 0
	for n < len(s) && s[n] == ' ' {
		n++
	}
	return n
}

func unquoteYAML(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}
