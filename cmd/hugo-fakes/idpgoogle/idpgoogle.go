// Package idpgoogle implements the deterministic fake Google/Gmail OIDC
// Identity Provider mounted at /fake/idp/google in hugo-fakes
// (CAP-AUTH-GMAIL-JIT, docs/spec/AUTH-TENANCY.md §9.3, docs/spec/FIXTURES.md).
//
// Endpoints served (both at root when prefix-stripped by mountFake and under
// /fake/idp/google when invoked directly):
//   - GET  /.well-known/openid-configuration
//   - GET  /jwks (and /.well-known/jwks.json)
//   - GET/POST /authorize (PKCE S256, nonce, login_hint persona selection)
//   - POST /token (single-use auth code, redirect_uri, PKCE S256, Google claims)
//   - GET/POST /userinfo (validates Bearer access_token)
package idpgoogle

import (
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
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/internal/buildinfo"
)

const (
	// DefaultIssuer is the canonical local ingress issuer for the fake Google IdP.
	DefaultIssuer = "https://hugo.localtest.me/fake/idp/google"
	// DefaultAudience is the default client_id / aud for the seeded Google preset.
	DefaultAudience = "hugo-web-google"
	// DefaultMountPath is the ingress path prefix where the fake Google IdP is mounted.
	DefaultMountPath = "/fake/idp/google"
	// DefaultScope is the standard Google OIDC scope string.
	DefaultScope = "openid email profile"
	// DefaultCodeTTL is the lifetime of an issued authorization code.
	DefaultCodeTTL = 10 * time.Minute
	// DefaultTokenTTL is the lifetime of issued id_token and access_token JWTs.
	DefaultTokenTTL = 1 * time.Hour

	envIssuer         = "FAKE_GOOGLE_IDP_ISSUER"
	primaryKeySeed    = "hugo-fake-google-idp-rs256-signing-key-v1"
	maxTokenBodyBytes = 1 << 20
)

// User represents a Google/Gmail persona loaded from fixtures/data/idp/google_users.yaml.
type User struct {
	Sub           string `yaml:"sub" json:"sub"`
	Email         string `yaml:"email" json:"email"`
	EmailVerified bool   `yaml:"email_verified" json:"email_verified"`
	Name          string `yaml:"name" json:"name"`
	Picture       string `yaml:"picture,omitempty" json:"picture,omitempty"`
	Locale        string `yaml:"locale,omitempty" json:"locale,omitempty"`
	HD            string `yaml:"hd,omitempty" json:"hd,omitempty"`
}

// Directory holds the fake Google IdP user catalog from google_users.yaml.
type Directory struct {
	DefaultAudience string `yaml:"default_audience"`
	Users           []User `yaml:"users"`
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

// LoadDirectory parses fixtures/data/idp/google_users.yaml.
func LoadDirectory(path string) (*Directory, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("idpgoogle: read %s: %w", path, err)
	}
	return ParseDirectory(raw)
}

// ParseDirectory parses YAML bytes into a Directory.
func ParseDirectory(raw []byte) (*Directory, error) {
	var dir Directory
	if err := yaml.Unmarshal(raw, &dir); err != nil {
		return nil, fmt.Errorf("idpgoogle: parse google_users.yaml: %w", err)
	}
	if strings.TrimSpace(dir.DefaultAudience) == "" {
		dir.DefaultAudience = DefaultAudience
	}
	dir.byEmail = make(map[string]User, len(dir.Users))
	dir.bySub = make(map[string]User, len(dir.Users))
	for i := range dir.Users {
		u := dir.Users[i]
		u.Sub = strings.TrimSpace(u.Sub)
		u.Email = strings.TrimSpace(u.Email)
		u.Name = strings.TrimSpace(u.Name)
		u.Picture = strings.TrimSpace(u.Picture)
		u.Locale = strings.TrimSpace(u.Locale)
		u.HD = strings.TrimSpace(u.HD)
		if u.Sub == "" || u.Email == "" {
			return nil, fmt.Errorf("idpgoogle: user %d missing sub or email", i)
		}
		dir.Users[i] = u
		dir.byEmail[strings.ToLower(u.Email)] = u
		dir.bySub[u.Sub] = u
	}
	if len(dir.Users) == 0 {
		return nil, errors.New("idpgoogle: google_users.yaml contains no users")
	}
	return &dir, nil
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

// Config configures a fake Google OIDC IdP Handler.
type Config struct {
	Directory *Directory
	Issuer    string
	Audience  string
	Now       func() time.Time
	Key       *rsa.PrivateKey
	Kid       string
}

type authCode struct {
	User                User
	ClientID            string
	RedirectURI         string
	Scope               string
	Nonce               string
	CodeChallenge       string
	CodeChallengeMethod string
	ExpiresAt           time.Time
}

type issuedToken struct {
	User      User
	ExpiresAt time.Time
}

// Handler serves the fake Google OIDC provider HTTP endpoints.
type Handler struct {
	dir      *Directory
	issuer   string
	audience string
	now      func() time.Time
	key      *rsa.PrivateKey
	kid      string
	pubJWK   PublicJWK

	mu     sync.Mutex
	codes  map[string]authCode
	tokens map[string]issuedToken
}

// NewHandlerFromDir loads `<fixturesDir>/idp/google_users.yaml` and constructs
// a Handler suitable for mounting at `/fake/idp/google` in hugo-fakes.
func NewHandlerFromDir(fixturesDir string) (*Handler, error) {
	path := filepath.Join(fixturesDir, "idp", "google_users.yaml")
	dir, err := LoadDirectory(path)
	if err != nil {
		return nil, err
	}
	issuer := strings.TrimRight(strings.TrimSpace(os.Getenv(envIssuer)), "/")
	if issuer == "" {
		issuer = DefaultIssuer
	}
	return NewHandler(Config{
		Directory: dir,
		Issuer:    issuer,
		Audience:  dir.DefaultAudience,
	})
}

// NewHandler constructs a fake Google OIDC IdP Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Directory == nil {
		return nil, errors.New("idpgoogle: directory is required")
	}
	issuer := strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	if issuer == "" {
		issuer = DefaultIssuer
	}
	aud := strings.TrimSpace(cfg.Audience)
	if aud == "" {
		aud = cfg.Directory.DefaultAudience
	}
	if aud == "" {
		aud = DefaultAudience
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	key := cfg.Key
	if key == nil {
		var err error
		key, err = deterministicRSAKey(primaryKeySeed)
		if err != nil {
			return nil, fmt.Errorf("idpgoogle: generate signing key: %w", err)
		}
	}
	kid := strings.TrimSpace(cfg.Kid)
	if kid == "" {
		kid = computeKID(&key.PublicKey)
	}
	return &Handler{
		dir:      cfg.Directory,
		issuer:   issuer,
		audience: aud,
		now:      nowFn,
		key:      key,
		kid:      kid,
		pubJWK:   toPublicJWK(&key.PublicKey, kid),
		codes:    make(map[string]authCode),
		tokens:   make(map[string]issuedToken),
	}, nil
}

// Issuer returns the configured OIDC issuer URL.
func (h *Handler) Issuer() string { return h.issuer }

// ServeHTTP dispatches OIDC discovery, JWKS, authorize, token, and userinfo routes.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Hugo-Version", buildinfo.FullVersion())
	w.Header().Set("X-Hugo-Commit", buildinfo.ShortHash())

	path := r.URL.Path
	if strings.HasPrefix(path, DefaultMountPath) {
		path = strings.TrimPrefix(path, DefaultMountPath)
		if path == "" {
			path = "/"
		}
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
		writeOAuthError(w, http.StatusNotFound, "not_found", "unknown fake google idp route")
	}
}

func (h *Handler) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "GET required")
		return
	}
	iss := h.issuer
	doc := map[string]any{
		"issuer":                                iss,
		"authorization_endpoint":                iss + "/authorize",
		"token_endpoint":                        iss + "/token",
		"userinfo_endpoint":                     iss + "/userinfo",
		"jwks_uri":                              iss + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"scopes_supported":                      []string{"openid", "email", "profile"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		"code_challenge_methods_supported":      []string{"S256"},
		"claims_supported":                      []string{"iss", "sub", "aud", "exp", "iat", "nonce", "email", "email_verified", "name", "picture", "locale", "hd"},
	}
	writeJSON(w, http.StatusOK, doc)
}

func (h *Handler) handleJWKS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "GET required")
		return
	}
	writeJSON(w, http.StatusOK, JWKS{Keys: []PublicJWK{h.pubJWK}})
}

func (h *Handler) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "GET or POST required")
		return
	}
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "invalid form parameters")
		return
	}

	responseType := strings.TrimSpace(r.FormValue("response_type"))
	clientID := strings.TrimSpace(r.FormValue("client_id"))
	redirectURI := strings.TrimSpace(r.FormValue("redirect_uri"))
	state := strings.TrimSpace(r.FormValue("state"))
	nonce := strings.TrimSpace(r.FormValue("nonce"))
	scope := strings.TrimSpace(r.FormValue("scope"))
	if scope == "" {
		scope = DefaultScope
	}
	challenge := strings.TrimSpace(r.FormValue("code_challenge"))
	challengeMethod := strings.TrimSpace(r.FormValue("code_challenge_method"))
	loginHint := strings.TrimSpace(r.FormValue("login_hint"))

	if responseType != "code" {
		writeOAuthError(w, http.StatusBadRequest, "unsupported_response_type", "response_type must be code")
		return
	}
	if clientID == "" || redirectURI == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "client_id and redirect_uri are required")
		return
	}
	parsedRedirect, err := url.Parse(redirectURI)
	if err != nil || (parsedRedirect.Scheme != "http" && parsedRedirect.Scheme != "https") || parsedRedirect.Host == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "redirect_uri must be a valid http(s) URL")
		return
	}
	if challenge != "" && challengeMethod != "" && challengeMethod != "S256" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "code_challenge_method must be S256")
		return
	}

	user, ok := h.resolveUser(loginHint)
	if !ok {
		writeOAuthError(w, http.StatusBadRequest, "access_denied", "unknown fake google persona")
		return
	}

	code, err := randomURLToken(24)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to mint auth code")
		return
	}

	now := h.now().UTC()
	h.mu.Lock()
	h.pruneExpiredLocked(now)
	h.codes[code] = authCode{
		User:                user,
		ClientID:            clientID,
		RedirectURI:         redirectURI,
		Scope:               scope,
		Nonce:               nonce,
		CodeChallenge:       challenge,
		CodeChallengeMethod: challengeMethod,
		ExpiresAt:           now.Add(DefaultCodeTTL),
	}
	h.mu.Unlock()

	q := parsedRedirect.Query()
	q.Set("code", code)
	if state != "" {
		q.Set("state", state)
	}
	parsedRedirect.RawQuery = q.Encode()
	http.Redirect(w, r, parsedRedirect.String(), http.StatusFound)
}

func (h *Handler) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "POST required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTokenBodyBytes)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "invalid form body")
		return
	}

	grantType := strings.TrimSpace(r.FormValue("grant_type"))
	if grantType != "authorization_code" {
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "authorization_code required")
		return
	}
	code := strings.TrimSpace(r.FormValue("code"))
	redirectURI := strings.TrimSpace(r.FormValue("redirect_uri"))
	verifier := strings.TrimSpace(r.FormValue("code_verifier"))
	clientID := strings.TrimSpace(r.FormValue("client_id"))
	if basicUser, _, hasBasic := r.BasicAuth(); hasBasic && strings.TrimSpace(basicUser) != "" {
		if clientID == "" {
			clientID = strings.TrimSpace(basicUser)
		}
	}

	if code == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "code is required")
		return
	}

	now := h.now().UTC()
	h.mu.Lock()
	h.pruneExpiredLocked(now)
	rec, ok := h.codes[code]
	if ok {
		delete(h.codes, code)
	}
	h.mu.Unlock()

	if !ok || now.After(rec.ExpiresAt) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "authorization code is invalid or expired")
		return
	}
	if clientID != "" && clientID != rec.ClientID {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "client_id mismatch")
		return
	}
	if redirectURI != "" && redirectURI != rec.RedirectURI {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri mismatch")
		return
	}
	if rec.CodeChallenge != "" {
		if verifier == "" || !verifyPKCES256(verifier, rec.CodeChallenge) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid PKCE code_verifier")
			return
		}
	}

	aud := rec.ClientID
	if aud == "" {
		aud = h.audience
	}
	idToken, err := h.SignIDToken(rec.User, aud, rec.Nonce, now, now.Add(DefaultTokenTTL))
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to sign id_token")
		return
	}

	accessToken, err := randomURLToken(24)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to mint access_token")
		return
	}

	h.mu.Lock()
	h.tokens[accessToken] = issuedToken{
		User:      rec.User,
		ExpiresAt: now.Add(DefaultTokenTTL),
	}
	h.mu.Unlock()

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": accessToken,
		"token_type":   "Bearer",
		"expires_in":   int(DefaultTokenTTL.Seconds()),
		"scope":        rec.Scope,
		"id_token":     idToken,
	})
}

func (h *Handler) handleUserInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "GET or POST required")
		return
	}
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_token", "bearer token required")
		return
	}
	tok := strings.TrimSpace(authz[len("Bearer "):])
	now := h.now().UTC()
	h.mu.Lock()
	rec, ok := h.tokens[tok]
	h.mu.Unlock()
	if !ok || now.After(rec.ExpiresAt) {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_token", "access token is invalid or expired")
		return
	}
	out := map[string]any{
		"sub":            rec.User.Sub,
		"email":          rec.User.Email,
		"email_verified": rec.User.EmailVerified,
		"name":           rec.User.Name,
	}
	if rec.User.Picture != "" {
		out["picture"] = rec.User.Picture
	}
	if rec.User.Locale != "" {
		out["locale"] = rec.User.Locale
	}
	if rec.User.HD != "" {
		out["hd"] = rec.User.HD
	}
	writeJSON(w, http.StatusOK, out)
}

// SignIDToken signs a Google-shaped OIDC ID token for user using RS256.
func (h *Handler) SignIDToken(user User, aud, nonce string, issuedAt, expiresAt time.Time) (string, error) {
	header := map[string]any{
		"alg": "RS256",
		"typ": "JWT",
		"kid": h.kid,
	}
	claims := map[string]any{
		"iss":            h.issuer,
		"sub":            user.Sub,
		"aud":            aud,
		"iat":            issuedAt.UTC().Unix(),
		"exp":            expiresAt.UTC().Unix(),
		"email":          user.Email,
		"email_verified": user.EmailVerified,
		"name":           user.Name,
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	if user.Picture != "" {
		claims["picture"] = user.Picture
	}
	if user.Locale != "" {
		claims["locale"] = user.Locale
	}
	if user.HD != "" {
		claims["hd"] = user.HD
	}
	return signJWT(header, claims, h.key)
}

func (h *Handler) resolveUser(loginHint string) (User, bool) {
	if strings.TrimSpace(loginHint) != "" {
		return h.dir.Lookup(loginHint)
	}
	if u, ok := h.dir.Lookup("newgoogle@gmail.test"); ok {
		return u, true
	}
	if len(h.dir.Users) > 0 {
		return h.dir.Users[0], true
	}
	return User{}, false
}

func (h *Handler) pruneExpiredLocked(now time.Time) {
	for k, v := range h.codes {
		if now.After(v.ExpiresAt) {
			delete(h.codes, k)
		}
	}
	for k, v := range h.tokens {
		if now.After(v.ExpiresAt) {
			delete(h.tokens, k)
		}
	}
}

func verifyPKCES256(verifier, expectedChallenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(expectedChallenge)) == 1
}

func signJWT(header, claims map[string]any, key *rsa.PrivateKey) (string, error) {
	hBytes, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	cBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hBytes) + "." + base64.RawURLEncoding.EncodeToString(cBytes)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func deterministicRSAKey(seed string) (*rsa.PrivateKey, error) {
	return rsa.GenerateKey(&sha256Stream{seed: []byte(seed)}, 2048)
}

type sha256Stream struct {
	seed    []byte
	counter uint64
	buf     []byte
}

func (s *sha256Stream) Read(p []byte) (int, error) {
	written := 0
	for written < len(p) {
		if len(s.buf) == 0 {
			h := sha256.New()
			_, _ = h.Write(s.seed)
			var ctr [8]byte
			binary.BigEndian.PutUint64(ctr[:], s.counter)
			s.counter++
			_, _ = h.Write(ctr[:])
			s.buf = h.Sum(nil)
		}
		n := copy(p[written:], s.buf)
		s.buf = s.buf[n:]
		written += n
	}
	return written, nil
}

func computeKID(pub *rsa.PublicKey) string {
	nEnc := base64.RawURLEncoding.EncodeToString(pub.N.Bytes())
	eEnc := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())
	sum := sha256.Sum256([]byte(nEnc + ":" + eEnc))
	return "google-fake-" + base64.RawURLEncoding.EncodeToString(sum[:8])
}

func toPublicJWK(pub *rsa.PublicKey, kid string) PublicJWK {
	return PublicJWK{
		Kty: "RSA",
		Use: "sig",
		Alg: "RS256",
		Kid: kid,
		N:   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}
}

func randomURLToken(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeOAuthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{
		"error":             code,
		"error_description": desc,
	})
}
