package app

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/httpx"
	secretsenv "github.com/hugo-ai/hugo/internal/secrets/env"
	secretsgsm "github.com/hugo-ai/hugo/internal/secrets/gsm"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Role identifies one of the four deployable hugo-cloud process roles.
type Role string

const (
	RoleAPI       Role = "api"
	RoleHub       Role = "hub"
	RoleScheduler Role = "scheduler"
	RoleWorker    Role = "worker"
)

const (
	defaultEnv              = "local"
	defaultListenAddr       = ":8080"
	defaultBaseURL          = "https://hugo.localtest.me"
	defaultOTLPEndpoint     = "http://hugo-otel-collector:4317"
	defaultBifrostURL       = "http://hugo-bifrost:8080"
	defaultBifrostVKHeader  = "x-bf-vk"
	defaultShutdownTimeout  = 15 * time.Second
	defaultReadinessTimeout = 2 * time.Second
)

// ErrInvalidRole is returned when a role flag or HUGO_ROLE value is missing or
// unknown. Its message is fixed text so a mistyped secret or DSN passed as
// --role is never echoed to stderr.
var ErrInvalidRole = errors.New("invalid role (valid roles: api, hub, scheduler, worker)")

var validRoles = []Role{RoleAPI, RoleHub, RoleScheduler, RoleWorker}

// ValidRoles returns the ordered list of valid hugo-cloud roles.
func ValidRoles() []Role {
	out := make([]Role, len(validRoles))
	copy(out, validRoles)
	return out
}

// ValidRoleNames returns the ordered string names of valid hugo-cloud roles.
func ValidRoleNames() []string {
	out := make([]string, len(validRoles))
	for i, r := range validRoles {
		out[i] = string(r)
	}
	return out
}

// ParseRole validates and normalizes a hugo-cloud role string.
func ParseRole(raw string) (Role, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(RoleAPI):
		return RoleAPI, nil
	case string(RoleHub):
		return RoleHub, nil
	case string(RoleScheduler):
		return RoleScheduler, nil
	case string(RoleWorker):
		return RoleWorker, nil
	default:
		return "", ErrInvalidRole
	}
}

// ServiceName returns the canonical fleet service name for r (VERSIONING.md V4).
func (r Role) ServiceName() string {
	return "hugo-cloud-" + string(r)
}

// UsesPostgres reports whether r connects to the cloud Postgres database
// (aligned with scripts/secrets/manifest.yaml consumers).
func (r Role) UsesPostgres() bool {
	switch r {
	case RoleAPI, RoleScheduler, RoleWorker:
		return true
	default:
		return false
	}
}

// Config holds resolved runtime configuration for a hugo-cloud process.
// Secret fields (DatabaseURL, RedisURL) are resolved via ports.Secrets and
// excluded from JSON serialization so they cannot leak into diagnostics.
type Config struct {
	Role               Role
	ServiceName        string
	Env                string
	ListenAddr         string
	BaseURL            string
	OTLPEndpoint       string
	OTLPInsecure       *bool
	BlobsBucket        string
	ReleasesBucket     string
	PluginsBucket      string
	HealthPublicDetail bool
	FleetEndpointsRaw  string
	BifrostURL         string
	BifrostVKHeader    string
	SeedDemo           bool
	MaxBodyBytes       int64
	RateLimitRequests  int
	RateLimitWindow    time.Duration
	ShutdownTimeout    time.Duration
	ReadinessTimeout   time.Duration
	GCPProject         string
	SecretIDs          map[string]string
	DatabaseURL        string `json:"-"`
	RedisURL           string `json:"-"`
	RedisTLSCAFile     string
	RedisTLSCAPEM      string `json:"-"`
}

// ConfigFlags captures CLI flag overrides taking highest precedence over
// environment variables, config/<env>.env, and defaults (CONFIG-KEYS.md).
type ConfigFlags struct {
	Role       string
	ListenAddr string
	EnvName    string
	EnvFile    string
}

// LoadOption customizes LoadConfigWithOptions (primarily for injecting fake
// Secret Manager backends or secret stores in hermetic tests).
type LoadOption func(*loadOptions)

type loadOptions struct {
	gsmBackend   secretsgsm.Backend
	secretsStore ports.Secrets
}

// WithGSMBackend injects a secretsgsm.Backend for Secret Manager lookups.
func WithGSMBackend(b secretsgsm.Backend) LoadOption {
	return func(o *loadOptions) {
		o.gsmBackend = b
	}
}

// WithLoadSecretsStore overrides the constructed ports.Secrets store during LoadConfigWithOptions.
func WithLoadSecretsStore(s ports.Secrets) LoadOption {
	return func(o *loadOptions) {
		o.secretsStore = s
	}
}

var (
	databaseURLAliases = []string{"DATABASE_URL", "postgres_url", "hugo-database-url", "hugo-postgres-url"}
	redisURLAliases    = []string{"REDIS_URL", "redis_url", "hugo-redis-url"}
	redisCACertAliases = []string{"REDIS_CA_CERT", "REDIS_CA_PEM", "redis_ca_cert", "redis_ca_pem", "hugo-redis-ca-cert"}
)

const gsmResolutionErrorSentinel = "gsm-resolution-failed://invalid"

// DatabaseURLLookup wraps an environment lookup function so lazy requests for
// "DATABASE_URL" transparently resolve explicit gsm:<id> references and
// HUGO_SECRET_IDS_JSON mappings through Secret Manager without invoking GSM
// until "DATABASE_URL" is actually requested.
type DatabaseURLLookup struct {
	ctx       context.Context
	lookupEnv func(string) (string, bool)
	envName   string
	envFile   string
	opts      []LoadOption

	mu       sync.Mutex
	resolved bool
	val      string
	ok       bool
	err      error
}

// NewDatabaseURLLookup creates a lazy Secret Manager-aware lookupEnv wrapper
// for hugo-cloud CLI commands that consume DATABASE_URL (migrate, seed).
// Optional envName and envFile mirror CLI --env / --env-file flags.
func NewDatabaseURLLookup(
	ctx context.Context,
	lookupEnv func(string) (string, bool),
	envName string,
	envFile string,
	opts ...LoadOption,
) *DatabaseURLLookup {
	if ctx == nil {
		ctx = context.Background()
	}
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	return &DatabaseURLLookup{
		ctx:       ctx,
		lookupEnv: lookupEnv,
		envName:   strings.TrimSpace(envName),
		envFile:   strings.TrimSpace(envFile),
		opts:      opts,
	}
}

// Lookup implements os.LookupEnv, delegating every key except "DATABASE_URL"
// directly to the underlying environment lookup without touching Secret Manager.
func (d *DatabaseURLLookup) Lookup(key string) (string, bool) {
	if key != "DATABASE_URL" {
		return d.lookupEnv(key)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.resolved {
		return d.val, d.ok
	}
	d.resolved = true

	resolved, fromPlaintextFile, fileVals, err := resolveDatabaseURL(d.ctx, d.lookupEnv, d.envName, d.envFile, d.opts...)
	if err != nil {
		d.err = err
		d.val = gsmResolutionErrorSentinel
		d.ok = true
		return d.val, d.ok
	}
	// Preserve migrate.ResolveDSN's POSTGRES_* precedence (caller POSTGRES_* >
	// host-local envFile POSTGRES_* > envFile plaintext DATABASE_URL) so
	// config/local.env's in-network Compose DATABASE_URL does not override host
	// POSTGRES_* settings when caller DATABASE_URL is unset.
	if fromPlaintextFile && (callerHasPostgresEnv(d.lookupEnv) || fileHasPostgresEnv(fileVals)) {
		d.val = ""
		d.ok = false
		return "", false
	}
	if strings.TrimSpace(resolved) == "" {
		d.val = ""
		d.ok = false
		return "", false
	}
	d.val = strings.TrimSpace(resolved)
	d.ok = true
	return d.val, true
}

// Err returns any Secret Manager error encountered while lazily resolving
// DATABASE_URL.
func (d *DatabaseURLLookup) Err() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.err
}

// ResolveDatabaseURL resolves DATABASE_URL using the same plaintext, dotenv
// (envFileOverride -> HUGO_ENV_FILE -> config/<env>.env), explicit gsm:<id>,
// and HUGO_SECRET_IDS_JSON rules as LoadConfigWithOptions. Unset environment
// defaults to "local" (never falling back to GSM unless DATABASE_URL is an
// explicit gsm:<id> reference). Returns ("", nil) when no DATABASE_URL or
// mapped GSM secret is configured.
func ResolveDatabaseURL(
	ctx context.Context,
	lookupEnv func(string) (string, bool),
	envOverride string,
	envFileOverride string,
	opts ...LoadOption,
) (string, error) {
	resolved, _, _, err := resolveDatabaseURL(ctx, lookupEnv, envOverride, envFileOverride, opts...)
	return resolved, err
}

func resolveDatabaseURL(
	ctx context.Context,
	lookupEnv func(string) (string, bool),
	envOverride string,
	envFileOverride string,
	opts ...LoadOption,
) (string, bool, map[string]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	var lo loadOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&lo)
		}
	}

	rawEnvDB := ""
	if v, ok := lookupEnv("DATABASE_URL"); ok {
		rawEnvDB = strings.TrimSpace(v)
	}
	envHasExplicitGSM := hasSchemePrefix(rawEnvDB, string(ports.SecretSchemeGSM))
	if rawEnvDB != "" && !envHasExplicitGSM {
		return rawEnvDB, false, nil, nil
	}

	flagEnv := strings.TrimSpace(envOverride)
	callerEnv := ""
	if v, ok := lookupEnv("HUGO_ENV"); ok {
		callerEnv = strings.TrimSpace(v)
	}
	candidateEnv := flagEnv
	if candidateEnv == "" {
		candidateEnv = callerEnv
	}

	explicitEnvFile := strings.TrimSpace(envFileOverride)
	if explicitEnvFile == "" {
		if v, ok := lookupEnv("HUGO_ENV_FILE"); ok && strings.TrimSpace(v) != "" {
			explicitEnvFile = strings.TrimSpace(v)
		}
	}

	fileVals, err := loadDotenvValues(explicitEnvFile, candidateEnv)
	if err != nil {
		if !(errors.Is(err, os.ErrNotExist) && callerHasPostgresEnv(lookupEnv)) {
			return "", false, nil, err
		}
		fileVals = map[string]string{}
	}

	get := func(key string) string {
		if v, ok := lookupEnv(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		if v := strings.TrimSpace(fileVals[key]); v != "" {
			return v
		}
		return ""
	}

	effectiveEnv := strings.ToLower(flagEnv)
	if effectiveEnv == "" {
		effectiveEnv = strings.ToLower(get("HUGO_ENV"))
	}
	if effectiveEnv == "" {
		effectiveEnv = defaultEnv
	}

	rawFileDB := strings.TrimSpace(fileVals["DATABASE_URL"])
	fileHasExplicitGSM := rawEnvDB == "" && hasSchemePrefix(rawFileDB, string(ports.SecretSchemeGSM))
	if rawEnvDB == "" && rawFileDB != "" && !fileHasExplicitGSM {
		return rawFileDB, true, fileVals, nil
	}

	explicitGSMRef := envHasExplicitGSM || fileHasExplicitGSM
	gcpProject := get("HUGO_SECRET_PROJECT")
	if gcpProject == "" {
		gcpProject = get("GOOGLE_CLOUD_PROJECT")
	}
	secretIDs := parseSecretIDs(get("HUGO_SECRET_IDS_JSON"))

	if !explicitGSMRef && len(secretIDs) == 0 && lo.secretsStore == nil {
		return "", false, fileVals, nil
	}

	var secretsStore ports.Secrets
	var gsmActive bool
	switch {
	case lo.secretsStore != nil:
		secretsStore = lo.secretsStore
		gsmActive = explicitGSMRef || !strings.EqualFold(effectiveEnv, defaultEnv)
	case explicitGSMRef:
		if gcpProject == "" {
			return "", false, fileVals, errors.New("resolve secret DATABASE_URL from gsm reference: GOOGLE_CLOUD_PROJECT or HUGO_SECRET_PROJECT is required")
		}
		secretsStore, gsmActive, err = buildSecretsStore("cloud", gcpProject, secretIDs, lookupEnv, fileVals, lo.gsmBackend)
		if err != nil {
			return "", false, fileVals, err
		}
	default:
		if strings.EqualFold(effectiveEnv, defaultEnv) || gcpProject == "" {
			return "", false, fileVals, nil
		}
		secretsStore, gsmActive, err = buildSecretsStore(effectiveEnv, gcpProject, secretIDs, lookupEnv, fileVals, lo.gsmBackend)
		if err != nil {
			return "", false, fileVals, err
		}
	}

	resolved, err := resolveSecretConfigValue(ctx, secretsStore, "DATABASE_URL", secretIDs, gsmActive, databaseURLAliases)
	return resolved, false, fileVals, err
}

var postgresEnvKeys = []string{
	"POSTGRES_HOST",
	"POSTGRES_PORT",
	"POSTGRES_USER",
	"POSTGRES_PASSWORD",
	"POSTGRES_DB",
	"POSTGRES_SSLMODE",
}

func callerHasPostgresEnv(lookupEnv func(string) (string, bool)) bool {
	for _, k := range postgresEnvKeys {
		if v, ok := lookupEnv(k); ok && (k == "POSTGRES_PASSWORD" && v != "" || strings.TrimSpace(v) != "") {
			return true
		}
	}
	return false
}

func fileHasPostgresEnv(fileVals map[string]string) bool {
	for _, k := range postgresEnvKeys {
		v := fileVals[k]
		if k == "POSTGRES_PASSWORD" && v != "" || strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// LoadConfig resolves hugo-cloud configuration with precedence:
// flag > environment > config/<env>.env > default (docs/spec/CONFIG-KEYS.md).
func LoadConfig(ctx context.Context, flags ConfigFlags, lookupEnv func(string) (string, bool)) (Config, ports.Secrets, error) {
	return LoadConfigWithOptions(ctx, flags, lookupEnv)
}

// LoadConfigWithOptions resolves hugo-cloud configuration while allowing
// optional secret-store / GSM-backend injection.
func LoadConfigWithOptions(
	ctx context.Context,
	flags ConfigFlags,
	lookupEnv func(string) (string, bool),
	opts ...LoadOption,
) (Config, ports.Secrets, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	var lo loadOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&lo)
		}
	}

	envName := strings.TrimSpace(flags.EnvName)
	if envName == "" {
		if v, ok := lookupEnv("HUGO_ENV"); ok && strings.TrimSpace(v) != "" {
			envName = strings.TrimSpace(v)
		}
	}

	fileVals, err := loadDotenvValues(flags.EnvFile, envName)
	if err != nil {
		return Config{}, nil, err
	}

	get := func(key, fallback string) string {
		if v, ok := lookupEnv(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		if v := strings.TrimSpace(fileVals[key]); v != "" {
			return v
		}
		return fallback
	}

	if envName == "" {
		envName = get("HUGO_ENV", defaultEnv)
	}
	envName = strings.ToLower(envName)

	rawRole := strings.TrimSpace(flags.Role)
	if rawRole == "" {
		rawRole = get("HUGO_ROLE", "")
	}
	role, err := ParseRole(rawRole)
	if err != nil {
		return Config{}, nil, err
	}

	serviceName := get("HUGO_SERVICE_NAME", "")
	if serviceName == "" {
		serviceName = role.ServiceName()
	}

	listenAddr := strings.TrimSpace(flags.ListenAddr)
	if listenAddr == "" {
		listenAddr = get("LISTEN_ADDR", "")
	}
	if listenAddr == "" {
		if port := get("PORT", ""); port != "" {
			if strings.HasPrefix(port, ":") || strings.Contains(port, ":") {
				listenAddr = port
			} else {
				listenAddr = ":" + port
			}
		}
	}
	if listenAddr == "" {
		listenAddr = defaultListenAddr
	}

	var otlpInsecure *bool
	if raw := get("OTEL_EXPORTER_OTLP_INSECURE", ""); raw != "" {
		if b, parseErr := strconv.ParseBool(raw); parseErr == nil {
			otlpInsecure = &b
		}
	}

	defaultHealthDetail := envName != "prod" && envName != "production"
	healthDetail := parseBoolDefault(get("HEALTH_PUBLIC_DETAIL", ""), defaultHealthDetail)

	defaultSeedDemo := envName == "local" || envName == "dev"
	seedDemo := parseBoolDefault(get("SEED_DEMO", ""), defaultSeedDemo)

	gcpProject := get("HUGO_SECRET_PROJECT", "")
	if gcpProject == "" {
		gcpProject = get("GOOGLE_CLOUD_PROJECT", "")
	}

	secretIDs := parseSecretIDs(get("HUGO_SECRET_IDS_JSON", ""))

	var secretsStore ports.Secrets
	var gsmActive bool
	if lo.secretsStore != nil {
		secretsStore = lo.secretsStore
		gsmActive = true
	} else {
		secretsStore, gsmActive, err = buildSecretsStore(envName, gcpProject, secretIDs, lookupEnv, fileVals, lo.gsmBackend)
		if err != nil {
			return Config{}, nil, err
		}
	}

	dbURL, err := resolveSecretConfigValue(ctx, secretsStore, "DATABASE_URL", secretIDs, gsmActive && role.UsesPostgres(), databaseURLAliases)
	if err != nil {
		return Config{}, nil, err
	}

	redisURL, err := resolveSecretConfigValue(ctx, secretsStore, "REDIS_URL", secretIDs, gsmActive, redisURLAliases)
	if err != nil {
		return Config{}, nil, err
	}
	if redisURL == "" {
		if host := get("REDIS_HOST", ""); host != "" {
			port := get("REDIS_PORT", "6379")
			redisURL = "redis://" + net.JoinHostPort(host, port) + "/0"
		}
	}

	redisCAFile := get("REDIS_TLS_CA_FILE", "")
	redisCAPEM, err := resolveSecretConfigValue(ctx, secretsStore, "REDIS_CA_CERT", nil, false, nil)
	if err != nil {
		return Config{}, nil, err
	}
	if redisCAPEM == "" {
		redisCAPEM, err = resolveSecretConfigValue(ctx, secretsStore, "REDIS_CA_PEM", secretIDs, gsmActive, redisCACertAliases)
		if err != nil {
			return Config{}, nil, err
		}
	}

	cfg := Config{
		Role:               role,
		ServiceName:        serviceName,
		Env:                envName,
		ListenAddr:         listenAddr,
		BaseURL:            get("HUGO_BASE_URL", defaultBaseURL),
		OTLPEndpoint:       get("OTEL_EXPORTER_OTLP_ENDPOINT", defaultOTLPEndpoint),
		OTLPInsecure:       otlpInsecure,
		BlobsBucket:        get("BLOBS_BUCKET", "blobs"),
		ReleasesBucket:     get("RELEASES_BUCKET", "releases"),
		PluginsBucket:      get("PLUGINS_BUCKET", "plugins"),
		HealthPublicDetail: healthDetail,
		FleetEndpointsRaw:  get("FLEET_ENDPOINTS", ""),
		BifrostURL:         get("INFERENCE_BIFROST_URL", defaultBifrostURL),
		BifrostVKHeader:    get("INFERENCE_VK_HEADER", defaultBifrostVKHeader),
		SeedDemo:           seedDemo,
		MaxBodyBytes:       httpx.DefaultMaxBodyBytes,
		ShutdownTimeout:    defaultShutdownTimeout,
		ReadinessTimeout:   defaultReadinessTimeout,
		GCPProject:         gcpProject,
		SecretIDs:          secretIDs,
		DatabaseURL:        dbURL,
		RedisURL:           redisURL,
		RedisTLSCAFile:     redisCAFile,
		RedisTLSCAPEM:      redisCAPEM,
	}

	return cfg, secretsStore, nil
}

// resolveSecretConfigValue resolves envKey from envStore first. If the value
// is an explicit gsm:<secret_id> reference it is resolved through store. When
// the env value is absent and allowGSMFallback is true, it looks up envKey (or
// one of its manifest aliases) in secretIDs (HUGO_SECRET_IDS_JSON) and fetches
// gsm:<secret_id> via store.
func resolveSecretConfigValue(
	ctx context.Context,
	store ports.Secrets,
	envKey string,
	secretIDs map[string]string,
	allowGSMFallback bool,
	aliases []string,
) (string, error) {
	val, err := store.Get(ctx, "env:"+envKey)
	if err == nil && strings.TrimSpace(val) != "" {
		trimmed := strings.TrimSpace(val)
		if hasSchemePrefix(trimmed, string(ports.SecretSchemeGSM)) {
			resolved, gsmErr := store.Get(ctx, trimmed)
			if gsmErr != nil {
				return "", fmt.Errorf("resolve secret %s from gsm reference: %w", envKey, gsmErr)
			}
			return strings.TrimSpace(resolved), nil
		}
		return trimmed, nil
	}

	if !allowGSMFallback || len(secretIDs) == 0 {
		return "", nil
	}

	secretID, ok := lookupMappedSecretID(secretIDs, aliases)
	if !ok {
		return "", nil
	}

	ref := secretID
	if !hasSchemePrefix(ref, string(ports.SecretSchemeGSM)) {
		ref = string(ports.SecretSchemeGSM) + ":" + ref
	}
	resolved, gsmErr := store.Get(ctx, ref)
	if gsmErr != nil {
		return "", fmt.Errorf("resolve secret %s from Secret Manager: %w", envKey, gsmErr)
	}
	return strings.TrimSpace(resolved), nil
}

func hasSchemePrefix(val, scheme string) bool {
	prefix := scheme + ":"
	return len(val) > len(prefix) && strings.EqualFold(val[:len(prefix)], prefix)
}

func lookupMappedSecretID(secretIDs map[string]string, candidates []string) (string, bool) {
	// Exact key match first so canonical manifest keys (DATABASE_URL, REDIS_URL) win deterministically.
	for _, key := range candidates {
		if id, ok := secretIDs[key]; ok && strings.TrimSpace(id) != "" {
			return strings.TrimSpace(id), true
		}
	}
	// Case-insensitive fallback across map keys.
	for _, key := range candidates {
		for k, v := range secretIDs {
			if strings.EqualFold(strings.TrimSpace(k), key) && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v), true
			}
		}
	}
	return "", false
}

func loadDotenvValues(explicitPath, envName string) (map[string]string, error) {
	if trimmed := strings.TrimSpace(explicitPath); trimmed != "" {
		return secretsenv.ParseEnvFile(trimmed)
	}
	candidateEnv := strings.TrimSpace(envName)
	if candidateEnv == "" {
		candidateEnv = defaultEnv
	}
	candidatePath := filepath.Join("config", strings.ToLower(candidateEnv)+".env")
	vals, err := secretsenv.ParseEnvFile(candidatePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	return vals, nil
}

func parseBoolDefault(raw string, fallback bool) bool {
	if raw == "" {
		return fallback
	}
	b, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return b
}

func parseSecretIDs(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func buildSecretsStore(
	envName string,
	gcpProject string,
	secretIDs map[string]string,
	lookupEnv func(string) (string, bool),
	fileVals map[string]string,
	gsmBackend secretsgsm.Backend,
) (ports.Secrets, bool, error) {
	envStore := secretsenv.New(
		secretsenv.WithLookupFunc(lookupEnv),
		secretsenv.WithDefaults(fileVals),
		secretsenv.WithFallbackSchemes(ports.SecretSchemeGSM),
	)

	if envName == "local" || gcpProject == "" {
		return envStore, false, nil
	}

	gsmStore, err := secretsgsm.New(secretsgsm.Config{
		Project:      gcpProject,
		Backend:      gsmBackend,
		SecretIDs:    secretIDs,
		StrictScheme: true,
	})
	if err != nil {
		return nil, false, err
	}

	return &routingSecrets{
		envStore: envStore,
		gsmStore: gsmStore,
	}, true, nil
}

// routingSecrets routes gsm: references to Google Cloud Secret Manager and
// env: references to the environment/dotenv store.
type routingSecrets struct {
	envStore ports.Secrets
	gsmStore ports.Secrets
}

func (r *routingSecrets) Get(ctx context.Context, ref string) (string, error) {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Scheme == ports.SecretSchemeGSM && r.gsmStore != nil {
		return r.gsmStore.Get(ctx, ref)
	}
	return r.envStore.Get(ctx, ref)
}

func (r *routingSecrets) Put(ctx context.Context, ref string, value string) error {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	if parsed.Scheme == ports.SecretSchemeGSM && r.gsmStore != nil {
		return r.gsmStore.Put(ctx, ref, value)
	}
	return r.envStore.Put(ctx, ref, value)
}

// pingRedis performs a lightweight RESP PING against a redis:// or rediss://
// endpoint without logging or returning credentials.
func pingRedis(ctx context.Context, rawURL string) error {
	return pingRedisWithTLS(ctx, rawURL, "", "")
}

// pingRedisWithTLS performs a lightweight RESP PING against a redis:// or
// rediss:// endpoint, supporting custom private CA certificates (such as GCP
// Memorystore SERVER_AUTHENTICATION CAs) via env vars or URL query parameters
// (cacert, sslrootcert, servername) without logging or returning credentials.
func pingRedisWithTLS(ctx context.Context, rawURL, defaultCAFile, defaultCAPEM string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return errors.New("redis: invalid endpoint configuration")
	}

	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "6379"
	}
	addr := net.JoinHostPort(host, port)

	dialer := &net.Dialer{Timeout: 2 * time.Second}
	var conn net.Conn
	if strings.EqualFold(u.Scheme, "rediss") {
		tlsCfg, tlsErr := buildRedisTLSConfig(host, u.Query(), defaultCAFile, defaultCAPEM)
		if tlsErr != nil {
			return tlsErr
		}
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config:    tlsCfg,
		}
		conn, err = tlsDialer.DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return errors.New("redis: connection failed")
	}
	defer func() { _ = conn.Close() }()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	}

	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
	if u.User != nil {
		if pass, hasPass := u.User.Password(); hasPass && pass != "" {
			user := u.User.Username()
			if user != "" {
				if err := writeRESPCommand(rw, "AUTH", user, pass); err != nil {
					return errors.New("redis: auth write failed")
				}
			} else {
				if err := writeRESPCommand(rw, "AUTH", pass); err != nil {
					return errors.New("redis: auth write failed")
				}
			}
			line, err := rw.ReadString('\n')
			if err != nil || !strings.HasPrefix(line, "+OK") {
				return errors.New("redis: auth rejected")
			}
		}
	}

	if err := writeRESPCommand(rw, "PING"); err != nil {
		return errors.New("redis: ping write failed")
	}
	line, err := rw.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "+PONG") {
		return errors.New("redis: unexpected ping response")
	}
	return nil
}

func buildRedisTLSConfig(host string, q url.Values, defaultCAFile, defaultCAPEM string) (*tls.Config, error) {
	serverName := strings.TrimSpace(q.Get("servername"))
	if serverName == "" {
		serverName = host
	}

	tlsCfg := &tls.Config{
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
	}

	var explicitInsecureSkip bool
	if raw := strings.TrimSpace(q.Get("insecure_skip_verify")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, errors.New("redis: invalid insecure_skip_verify parameter")
		}
		explicitInsecureSkip = parsed
	}
	sslMode := strings.ToLower(strings.TrimSpace(q.Get("sslmode")))

	queryCA := strings.TrimSpace(q.Get("cacert"))
	if queryCA == "" {
		queryCA = strings.TrimSpace(q.Get("sslrootcert"))
	}
	queryCAPEM := strings.TrimSpace(q.Get("cacert_pem"))
	queryCAB64 := strings.TrimSpace(q.Get("cacert_b64"))
	envCAFile := strings.TrimSpace(defaultCAFile)
	envCAPEM := strings.TrimSpace(defaultCAPEM)

	hasCustomCA := queryCA != "" || queryCAPEM != "" || queryCAB64 != "" || envCAFile != "" || envCAPEM != ""

	var pool *x509.CertPool
	if hasCustomCA || sslMode == "verify-ca" {
		var err error
		pool, err = x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
	}

	if queryCA != "" {
		if err := appendQueryCA(pool, queryCA); err != nil {
			return nil, err
		}
	}
	if queryCAPEM != "" {
		if !pool.AppendCertsFromPEM([]byte(normalizePEM(queryCAPEM))) {
			return nil, errors.New("redis: invalid TLS CA certificate in cacert_pem")
		}
	}
	if queryCAB64 != "" {
		decoded, ok := decodeBase64PEM(queryCAB64)
		if !ok || !pool.AppendCertsFromPEM(decoded) {
			return nil, errors.New("redis: invalid TLS CA certificate in cacert_b64")
		}
	}
	if envCAFile != "" {
		pemBytes, readErr := os.ReadFile(envCAFile)
		if readErr != nil {
			return nil, errors.New("redis: failed to read TLS CA file")
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, errors.New("redis: invalid TLS CA certificate file")
		}
	}
	if envCAPEM != "" {
		if !appendInlineOrBase64PEM(pool, envCAPEM) {
			return nil, errors.New("redis: invalid TLS CA certificate PEM")
		}
	}

	if pool != nil {
		tlsCfg.RootCAs = pool
	}

	switch {
	case explicitInsecureSkip:
		tlsCfg.InsecureSkipVerify = true
	case sslMode == "require":
		if !hasCustomCA {
			tlsCfg.InsecureSkipVerify = true
		}
	case sslMode == "verify-ca":
		tlsCfg.InsecureSkipVerify = true
		tlsCfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("redis: server presented no TLS certificate")
			}
			certs := make([]*x509.Certificate, len(rawCerts))
			for i, raw := range rawCerts {
				c, err := x509.ParseCertificate(raw)
				if err != nil {
					return errors.New("redis: invalid server TLS certificate")
				}
				certs[i] = c
			}
			intermediates := x509.NewCertPool()
			for _, c := range certs[1:] {
				intermediates.AddCert(c)
			}
			_, err := certs[0].Verify(x509.VerifyOptions{
				Roots:         pool,
				Intermediates: intermediates,
				KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			})
			return err
		}
	case sslMode == "" || sslMode == "verify-full":
	default:
		return nil, errors.New("redis: unsupported sslmode parameter")
	}

	return tlsCfg, nil
}

func appendQueryCA(pool *x509.CertPool, raw string) error {
	normalized := normalizePEM(raw)
	if strings.Contains(normalized, "-----BEGIN ") {
		if !pool.AppendCertsFromPEM([]byte(normalized)) {
			return errors.New("redis: invalid inline TLS CA certificate")
		}
		return nil
	}

	if info, err := os.Stat(raw); err == nil && !info.IsDir() {
		pemBytes, readErr := os.ReadFile(raw)
		if readErr != nil {
			return errors.New("redis: failed to read TLS CA file")
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return errors.New("redis: invalid TLS CA certificate file")
		}
		return nil
	}

	if decoded, ok := decodeBase64PEM(raw); ok {
		if !pool.AppendCertsFromPEM(decoded) {
			return errors.New("redis: invalid base64 TLS CA certificate")
		}
		return nil
	}

	return errors.New("redis: failed to read TLS CA file")
}

func appendInlineOrBase64PEM(pool *x509.CertPool, raw string) bool {
	normalized := normalizePEM(raw)
	if strings.Contains(normalized, "-----BEGIN ") {
		return pool.AppendCertsFromPEM([]byte(normalized))
	}
	if decoded, ok := decodeBase64PEM(raw); ok {
		return pool.AppendCertsFromPEM(decoded)
	}
	return false
}

func normalizePEM(raw string) string {
	return strings.ReplaceAll(strings.TrimSpace(raw), `\n`, "\n")
}

func decodeBase64PEM(raw string) ([]byte, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	stripWS := func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}
	candidates := []string{strings.Map(stripWS, trimmed)}
	if strings.Contains(trimmed, " ") {
		// Unescaped '+' in URL query strings decodes to a space.
		candidates = append(candidates, strings.Map(stripWS, strings.ReplaceAll(trimmed, " ", "+")))
	}
	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	for _, cand := range candidates {
		for _, enc := range encodings {
			decoded, err := enc.DecodeString(cand)
			if err != nil || len(decoded) == 0 {
				continue
			}
			normalized := normalizePEM(string(decoded))
			if strings.Contains(normalized, "-----BEGIN ") {
				return []byte(normalized), true
			}
		}
	}
	return nil, false
}

func writeRESPCommand(rw *bufio.ReadWriter, args ...string) error {
	if _, err := fmt.Fprintf(rw, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, arg := range args {
		if _, err := fmt.Fprintf(rw, "$%d\r\n%s\r\n", len(arg), arg); err != nil {
			return err
		}
	}
	return rw.Flush()
}
