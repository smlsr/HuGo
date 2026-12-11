// Package dev implements developer and CI helper commands for the hugo CLI,
// including local/CI/dev session test token minting (`hugo dev token`).
package dev

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultAccount is the default tenant account slug per docs/spec/SEED.md.
	DefaultAccount = "acme"
	// DefaultTTL is the default access token lifetime per docs/spec/AUTH-TENANCY.md.
	DefaultTTL = 15 * time.Minute
	// MaxTTL bounds test token lifetime to prevent accidentally minting long-lived tokens.
	MaxTTL = 24 * time.Hour
	// DefaultEnv is the default HUGO_ENV value per docs/spec/CONFIG-KEYS.md.
	DefaultEnv = "local"
	// DefaultIssuer is the default JWT issuer matching HUGO_BASE_URL in docs/spec/CONFIG-KEYS.md.
	DefaultIssuer = "https://hugo.localtest.me"
	// DefaultAudience is the JWT audience for HUGO API requests.
	DefaultAudience = "hugo-api"
	// TokenUseTestSession identifies tokens minted by `hugo dev token`.
	TokenUseTestSession = "test_session"

	envHugoEnv           = "HUGO_ENV"
	envHugoBaseURL       = "HUGO_BASE_URL"
	envSessionSigningKey = "SESSION_SIGNING_KEY"
	placeholderHex32     = "__GENERATE_HEX32__"
	defaultLocalKeySeed  = "hugo-local-dev-session-signing-key-v1"
)

// Sentinel errors returned by MintToken and VerifyToken.
var (
	ErrEnvRefused     = errors.New("environment not allowed for dev token minting")
	ErrInvalidUser    = errors.New("invalid user email")
	ErrInvalidAccount = errors.New("invalid account")
	ErrInvalidTTL     = errors.New("invalid ttl")
	ErrInvalidKey     = errors.New("invalid session signing key")
	ErrInvalidToken   = errors.New("invalid token")
	ErrExpiredToken   = errors.New("token expired")
)

// Header is the JWS header for EdDSA session JWTs.
type Header struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid"`
}

// Claims represents the JWT payload for a HUGO session test token.
// It includes the core session claims from docs/spec/AUTH-TENANCY.md (`sub`, `acct`, `sid`)
// alongside standard JWT claims (`iss`, `aud`, `iat`, `exp`) and persona metadata (`email`, `account`, `env`, `token_use`).
type Claims struct {
	Issuer   string `json:"iss"`
	Audience string `json:"aud"`
	Subject  string `json:"sub"`
	Account  string `json:"account"`
	Acct     string `json:"acct"`
	Session  string `json:"sid"`
	Email    string `json:"email"`
	Env      string `json:"env"`
	TokenUse string `json:"token_use"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

// MintOptions configures MintToken.
type MintOptions struct {
	User       string
	Account    string
	TTL        time.Duration
	Env        string
	Issuer     string
	SigningKey string
	WorkDir    string
	Now        func() time.Time
	SessionID  string
}

// IsAllowedEnv reports whether env is permitted to mint test tokens (`local`, `ci`, or `dev`).
func IsAllowedEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "local", "ci", "dev":
		return true
	default:
		return false
	}
}

// ResolveEnv returns the normalized HUGO_ENV value from envMap, defaulting to "local" when unset or empty.
func ResolveEnv(envMap map[string]string) string {
	if envMap == nil {
		return DefaultEnv
	}
	v := strings.ToLower(strings.TrimSpace(envMap[envHugoEnv]))
	if v == "" {
		return DefaultEnv
	}
	return v
}

// DefaultLocalSigningKey returns the deterministic Ed25519 private key used in
// local/ci/dev environments when SESSION_SIGNING_KEY is not configured.
func DefaultLocalSigningKey() ed25519.PrivateKey {
	seed := sha256.Sum256([]byte(defaultLocalKeySeed))
	return ed25519.NewKeyFromSeed(seed[:])
}

// KeyID returns the deterministic JWS key identifier (first 16 lowercase hex chars of SHA-256(pub)).
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

// ParseSigningKey parses SESSION_SIGNING_KEY into an Ed25519 private key.
// Supported encodings:
//   - 64-char hex string (32-byte Ed25519 seed, matching config/local.env __GENERATE_HEX32__)
//   - 128-char hex string (64-byte Ed25519 private key)
//   - PKCS#8 PEM-encoded Ed25519 private key
//   - Standard or RawURL base64-encoded 32-byte seed or 64-byte private key
//   - Any other non-empty secret string (SHA-256 derived to a 32-byte Ed25519 seed)
func ParseSigningKey(raw string) (ed25519.PrivateKey, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == placeholderHex32 {
		return nil, ErrInvalidKey
	}

	if strings.Contains(s, "-----BEGIN ") {
		block, _ := pem.Decode([]byte(s))
		if block == nil {
			return nil, fmt.Errorf("%w: invalid PEM block", ErrInvalidKey)
		}
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: parse PKCS8 private key: %v", ErrInvalidKey, err)
		}
		priv, ok := key.(ed25519.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("%w: PEM key is not Ed25519", ErrInvalidKey)
		}
		return priv, nil
	}

	if len(s) == ed25519.SeedSize*2 || len(s) == ed25519.PrivateKeySize*2 {
		if b, err := hex.DecodeString(s); err == nil {
			return ed25519FromBytes(b)
		}
	}

	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.StdEncoding, base64.RawStdEncoding} {
		if b, err := enc.DecodeString(s); err == nil && (len(b) == ed25519.SeedSize || len(b) == ed25519.PrivateKeySize) {
			return ed25519FromBytes(b)
		}
	}

	sum := sha256.Sum256([]byte(s))
	return ed25519.NewKeyFromSeed(sum[:]), nil
}

func ed25519FromBytes(b []byte) (ed25519.PrivateKey, error) {
	switch len(b) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	case ed25519.PrivateKeySize:
		priv := ed25519.PrivateKey(append([]byte(nil), b...))
		expected := ed25519.NewKeyFromSeed(priv.Seed())
		if !priv.Equal(expected) {
			return nil, fmt.Errorf("%w: Ed25519 key public component mismatch", ErrInvalidKey)
		}
		return priv, nil
	default:
		return nil, fmt.Errorf("%w: unexpected key length %d", ErrInvalidKey, len(b))
	}
}

// ResolveSigningKey resolves the Ed25519 signing key following CONFIG-KEYS.md precedence:
// explicit key > SESSION_SIGNING_KEY env > config/<env>.env > deterministic local fallback.
func ResolveSigningKey(explicit, env string, envMap map[string]string, workDir string) (ed25519.PrivateKey, error) {
	if s := strings.TrimSpace(explicit); s != "" && s != placeholderHex32 {
		return ParseSigningKey(s)
	}
	if envMap != nil {
		if s := strings.TrimSpace(envMap[envSessionSigningKey]); s != "" && s != placeholderHex32 {
			return ParseSigningKey(s)
		}
	}
	if fileKey := readEnvFileKey(workDir, env, envSessionSigningKey); fileKey != "" && fileKey != placeholderHex32 {
		return ParseSigningKey(fileKey)
	}
	return DefaultLocalSigningKey(), nil
}

func readEnvFileKey(workDir, env, key string) string {
	if workDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return ""
		}
		workDir = wd
	}
	relPath := filepath.Join("config", env+".env")
	dir := filepath.Clean(workDir)
	for {
		candidate := filepath.Join(dir, relPath)
		if val, ok := parseDotEnvKey(candidate, key); ok {
			return val
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func parseDotEnvKey(path, targetKey string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if strings.TrimSpace(k) != targetKey {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		return v, true
	}
	return "", false
}

func normalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || strings.ContainsAny(email, " \t\r\n") {
		return "", ErrInvalidUser
	}
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "@") {
		return "", ErrInvalidUser
	}
	return email, nil
}

func normalizeAccount(raw string) (string, error) {
	acct := strings.ToLower(strings.TrimSpace(raw))
	if acct == "" {
		return DefaultAccount, nil
	}
	if strings.ContainsAny(acct, " \t\r\n") {
		return "", ErrInvalidAccount
	}
	return acct, nil
}

func generateSessionID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	return "dev_sid_" + hex.EncodeToString(b[:]), nil
}

// MintToken creates and signs an EdDSA session JWT for local, ci, or dev use.
// It refuses to mint when opts.Env is not one of local, ci, or dev.
func MintToken(opts MintOptions) (string, error) {
	env := strings.ToLower(strings.TrimSpace(opts.Env))
	if env == "" {
		env = DefaultEnv
	}
	if !IsAllowedEnv(env) {
		return "", fmt.Errorf("%w: %s (allowed: local, ci, dev)", ErrEnvRefused, env)
	}

	email, err := normalizeEmail(opts.User)
	if err != nil {
		return "", err
	}

	account, err := normalizeAccount(opts.Account)
	if err != nil {
		return "", err
	}

	ttl := opts.TTL
	if ttl == 0 {
		ttl = DefaultTTL
	}
	if ttl < time.Second || ttl > MaxTTL {
		return "", fmt.Errorf("%w: must be between 1s and %s", ErrInvalidTTL, MaxTTL)
	}

	priv, err := ResolveSigningKey(opts.SigningKey, env, nil, opts.WorkDir)
	if err != nil {
		return "", err
	}

	issuer := strings.TrimRight(strings.TrimSpace(opts.Issuer), "/")
	if issuer == "" {
		issuer = strings.TrimRight(strings.TrimSpace(readEnvFileKey(opts.WorkDir, env, envHugoBaseURL)), "/")
	}
	if issuer == "" {
		issuer = DefaultIssuer
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	sid := strings.TrimSpace(opts.SessionID)
	if sid == "" {
		sid, err = generateSessionID()
		if err != nil {
			return "", err
		}
	}

	pub := priv.Public().(ed25519.PublicKey)
	hdr := Header{
		Alg: "EdDSA",
		Typ: "JWT",
		Kid: KeyID(pub),
	}
	claims := Claims{
		Issuer:   issuer,
		Audience: DefaultAudience,
		Subject:  "user:" + email,
		Account:  account,
		Acct:     account,
		Session:  sid,
		Email:    email,
		Env:      env,
		TokenUse: TokenUseTestSession,
		IssuedAt: now.Unix(),
		Expires:  now.Add(ttl).Unix(),
	}

	return signJWT(hdr, claims, priv)
}

func signJWT(hdr Header, claims Claims, priv ed25519.PrivateKey) (string, error) {
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return "", fmt.Errorf("marshal jwt header: %w", err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("marshal jwt claims: %w", err)
	}

	encodedHdr := base64.RawURLEncoding.EncodeToString(hdrJSON)
	encodedClaims := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := encodedHdr + "." + encodedClaims
	sig := ed25519.Sign(priv, []byte(signingInput))
	encodedSig := base64.RawURLEncoding.EncodeToString(sig)

	return signingInput + "." + encodedSig, nil
}

// VerifyToken verifies an EdDSA session JWT signature and expiration time.
func VerifyToken(token string, pub ed25519.PublicKey, now time.Time) (*Header, *Claims, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, nil, fmt.Errorf("%w: invalid public key length %d", ErrInvalidKey, len(pub))
	}

	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return nil, nil, fmt.Errorf("%w: expected 3 segments", ErrInvalidToken)
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, nil, fmt.Errorf("%w: decode header", ErrInvalidToken)
	}
	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, nil, fmt.Errorf("%w: decode claims", ErrInvalidToken)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, nil, fmt.Errorf("%w: decode signature", ErrInvalidToken)
	}

	var hdr Header
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, nil, fmt.Errorf("%w: unmarshal header", ErrInvalidToken)
	}
	if hdr.Alg != "EdDSA" {
		return nil, nil, fmt.Errorf("%w: unsupported alg %q", ErrInvalidToken, hdr.Alg)
	}

	signingInput := parts[0] + "." + parts[1]
	if !ed25519.Verify(pub, []byte(signingInput), sigBytes) {
		return nil, nil, fmt.Errorf("%w: signature verification failed", ErrInvalidToken)
	}

	var claims Claims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return nil, nil, fmt.Errorf("%w: unmarshal claims", ErrInvalidToken)
	}

	if now.IsZero() {
		now = time.Now().UTC()
	}
	if claims.Expires <= now.UTC().Unix() {
		return nil, nil, ErrExpiredToken
	}

	return &hdr, &claims, nil
}

// EnvMapFromEnviron converts an os.Environ()-style slice into a key/value map.
func EnvMapFromEnviron(environ []string) map[string]string {
	m := make(map[string]string, len(environ))
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		m[k] = v
	}
	return m
}

// RunToken executes the `hugo dev token` subcommand and returns the process exit code.
// It never writes tokens, secrets, or refused user emails to stderr.
func RunToken(ctx context.Context, args []string, stdout, stderr io.Writer, env map[string]string) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "hugo dev token: %v\n", err)
		return 1
	}

	// Enforce the environment guard before parsing user/key inputs so disallowed
	// environments fail closed without touching signing keys or printing emails.
	hugoEnv := ResolveEnv(env)
	if !IsAllowedEnv(hugoEnv) {
		fmt.Fprintf(stderr, "hugo dev token: refused in HUGO_ENV=%s (allowed: local, ci, dev)\n", hugoEnv)
		return 1
	}

	fs := flag.NewFlagSet("hugo dev token", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		user    string
		account string
		ttlStr  string
	)
	fs.StringVar(&user, "user", "", "email of the user to mint a test token for (required)")
	fs.StringVar(&account, "account", DefaultAccount, "account slug (default acme)")
	fs.StringVar(&ttlStr, "ttl", DefaultTTL.String(), "token time-to-live duration (default 15m)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "hugo dev token: unexpected positional arguments")
		return 1
	}
	if strings.TrimSpace(user) == "" {
		fmt.Fprintln(stderr, "hugo dev token: --user is required")
		return 1
	}

	ttl, err := time.ParseDuration(strings.TrimSpace(ttlStr))
	if err != nil {
		fmt.Fprintln(stderr, "hugo dev token: invalid --ttl duration")
		return 1
	}
	if ttl < time.Second || ttl > MaxTTL {
		fmt.Fprintf(stderr, "hugo dev token: --ttl must be between 1s and %s\n", MaxTTL)
		return 1
	}

	var explicitKey, issuer string
	if env != nil {
		explicitKey = env[envSessionSigningKey]
		issuer = env[envHugoBaseURL]
	}

	token, err := MintToken(MintOptions{
		User:       user,
		Account:    account,
		TTL:        ttl,
		Env:        hugoEnv,
		Issuer:     issuer,
		SigningKey: explicitKey,
	})
	if err != nil {
		// Never include email, token, or signing key material in error output.
		switch {
		case errors.Is(err, ErrEnvRefused):
			fmt.Fprintf(stderr, "hugo dev token: refused in HUGO_ENV=%s (allowed: local, ci, dev)\n", hugoEnv)
		case errors.Is(err, ErrInvalidUser):
			fmt.Fprintln(stderr, "hugo dev token: --user must be a valid email address")
		case errors.Is(err, ErrInvalidAccount):
			fmt.Fprintln(stderr, "hugo dev token: --account is invalid")
		case errors.Is(err, ErrInvalidTTL):
			fmt.Fprintf(stderr, "hugo dev token: --ttl must be between 1s and %s\n", MaxTTL)
		case errors.Is(err, ErrInvalidKey):
			fmt.Fprintln(stderr, "hugo dev token: invalid SESSION_SIGNING_KEY")
		default:
			fmt.Fprintln(stderr, "hugo dev token: failed to mint token")
		}
		return 1
	}

	if _, err := fmt.Fprintln(stdout, token); err != nil {
		fmt.Fprintln(stderr, "hugo dev token: failed to write token")
		return 1
	}
	return 0
}
