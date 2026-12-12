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
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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
	defaultEnv                    = "local"
	defaultListenAddr             = ":8080"
	defaultBaseURL                = "https://hugo.localtest.me"
	defaultPublicPortalURL        = "https://hugoai.smldev.net"
	defaultPublicDownloadsBaseURL = "https://downloads.hugoai.smldev.net"
	defaultPublicCORSOrigins      = "https://hugo.smldev.net"
	defaultOTLPEndpoint           = "http://hugo-otel-collector:4317"
	defaultBifrostURL             = "http://hugo-bifrost:8080"
	defaultBifrostVKHeader        = "x-bf-vk"
	defaultShutdownTimeout        = 15 * time.Second
	defaultReadinessTimeout       = 2 * time.Second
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

// UsesRedis reports whether r connects to Redis (aligned with
// scripts/secrets/manifest.yaml REDIS_URL consumers).
func (r Role) UsesRedis() bool {
	switch r {
	case RoleHub, RoleAPI, RoleScheduler, RoleWorker:
		return true
	default:
		return false
	}
}

// Config holds resolved runtime configuration for a hugo-cloud process.
// Secret fields (DatabaseURL, RedisURL) are resolved via ports.Secrets and
// excluded from JSON serialization so they cannot leak into diagnostics.
type Config struct {
	Role                   Role
	ServiceName            string
	Env                    string
	ListenAddr             string
	BaseURL                string
	PublicPortalURL        string
	PublicDownloadsBaseURL string
	PublicCORSOrigins      string
	ReleasesManifestPath   string
	OTLPEndpoint           string
	OTLPInsecure           *bool
	BlobsBucket            string
	ReleasesBucket         string
	PluginsBucket          string
	HealthPublicDetail     bool
	FleetEndpointsRaw      string
	BifrostURL             string
	BifrostVKHeader        string
	SeedDemo               bool
	MaxBodyBytes           int64
	RateLimitRequests      int
	RateLimitWindow        time.Duration
	ShutdownTimeout        time.Duration
	ReadinessTimeout       time.Duration
	GCPProject             string
	SecretIDs              map[string]string
	DatabaseURL            string `json:"-"`
	RedisURL               string `json:"-"`
	RedisTLSCAFile         string
	RedisTLSCAPEM          string `json:"-"`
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
	gsmBackend        secretsgsm.Backend
	secretsStore      ports.Secrets
	ignorePostgresEnv bool
}

// WithoutPostgresEnvPrecedence makes ResolveDatabaseURL ignore POSTGRES_*
// keys, for dialects such as SQLite that cannot be configured by them, so a
// gsm: DATABASE_URL is still expanded (or rejected) instead of skipped.
func WithoutPostgresEnvPrecedence() LoadOption {
	return func(o *loadOptions) {
		o.ignorePostgresEnv = true
	}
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

	resolved, err := resolveDatabaseURL(d.ctx, d.lookupEnv, d.envName, d.envFile, d.opts...)
	if err != nil {
		d.err = err
		d.val = gsmResolutionErrorSentinel
		d.ok = true
		return d.val, d.ok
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

// ResolveDatabaseURL resolves DATABASE_URL for hugo-cloud CLI commands
// (migrate, seed) feeding migrate.ResolveDSN. Precedence after an explicit
// --dsn (handled by ResolveDSN before this lookup runs):
//
//  1. caller DATABASE_URL (a gsm:<id> reference is expanded);
//  2. any non-empty caller POSTGRES_* key: returns "" so ResolveDSN builds the
//     DSN from POSTGRES_*, never reading dotenv DATABASE_URL or Secret Manager;
//  3. dotenv DATABASE_URL that is an explicit gsm:<id> reference;
//  4. dotenv POSTGRES_*: returns "" so ResolveDSN builds the DSN from them
//     (a plaintext dotenv DATABASE_URL, such as config/local.env's in-network
//     Compose host, yields to them);
//  5. plaintext dotenv DATABASE_URL;
//  6. HUGO_SECRET_IDS_JSON Secret Manager fallback, only when the effective
//     environment (envOverride, HUGO_ENV, else "local") is not local.
//
// The dotenv file is ResolveEnvFile(envFileOverride, envOverride, lookupEnv),
// the same file hugo-cloud passes to ResolveDSN. A gsm: reference without a
// GCP project or injected store, or a value that is still a gsm: reference
// after resolution, is an error. WithoutPostgresEnvPrecedence drops tiers 2
// and 4 for non-Postgres dialects.
func ResolveDatabaseURL(
	ctx context.Context,
	lookupEnv func(string) (string, bool),
	envOverride string,
	envFileOverride string,
	opts ...LoadOption,
) (string, error) {
	return resolveDatabaseURL(ctx, lookupEnv, envOverride, envFileOverride, opts...)
}

// ResolveEnvFile returns the dotenv path hugo-cloud CLI commands read:
// envFileFlag, then HUGO_ENV_FILE, then config/<envFlag>.env, then
// config/<HUGO_ENV or "local">.env. The last tier is returned only when the
// file exists, so containers without a config directory read no dotenv file.
func ResolveEnvFile(envFileFlag, envFlag string, lookupEnv func(string) (string, bool)) string {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if v := strings.TrimSpace(envFileFlag); v != "" {
		return v
	}
	if v, ok := lookupEnv("HUGO_ENV_FILE"); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if v := strings.TrimSpace(envFlag); v != "" {
		return filepath.Join("config", strings.ToLower(v)+".env")
	}
	env := defaultEnv
	if v, ok := lookupEnv("HUGO_ENV"); ok && strings.TrimSpace(v) != "" {
		env = strings.TrimSpace(v)
	}
	path := filepath.Join("config", strings.ToLower(env)+".env")
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return path
	}
	return ""
}

func resolveDatabaseURL(
	ctx context.Context,
	lookupEnv func(string) (string, bool),
	envOverride string,
	envFileOverride string,
	opts ...LoadOption,
) (string, error) {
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
		return rawEnvDB, nil
	}
	usePostgresEnv := !lo.ignorePostgresEnv
	if rawEnvDB == "" && usePostgresEnv && callerHasPostgresEnv(lookupEnv) {
		return "", nil
	}

	flagEnv := strings.TrimSpace(envOverride)
	fileVals, err := loadCLIDotenv(envFileOverride, flagEnv, lookupEnv)
	if err != nil {
		return "", err
	}

	get := func(key string) string {
		if v, ok := lookupEnv(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return strings.TrimSpace(fileVals[key])
	}

	effectiveEnv := strings.ToLower(flagEnv)
	if effectiveEnv == "" {
		effectiveEnv = strings.ToLower(get("HUGO_ENV"))
	}
	if effectiveEnv == "" {
		effectiveEnv = defaultEnv
	}
	isLocal := strings.EqualFold(effectiveEnv, defaultEnv)

	rawFileDB := ""
	if rawEnvDB == "" {
		rawFileDB = strings.TrimSpace(fileVals["DATABASE_URL"])
	}
	explicitGSMRef := envHasExplicitGSM || hasSchemePrefix(rawFileDB, string(ports.SecretSchemeGSM))
	if !explicitGSMRef {
		if usePostgresEnv && fileHasPostgresEnv(fileVals) {
			return "", nil
		}
		if rawFileDB != "" {
			return rawFileDB, nil
		}
	}

	gcpProject := get("HUGO_SECRET_PROJECT")
	if gcpProject == "" {
		gcpProject = get("GOOGLE_CLOUD_PROJECT")
	}
	secretIDs, err := parseSecretIDs(get("HUGO_SECRET_IDS_JSON"))
	if err != nil {
		return "", err
	}

	if !explicitGSMRef && lo.secretsStore == nil && (isLocal || len(secretIDs) == 0) {
		return "", nil
	}

	secretsStore, gsmCapable, err := selectSecretsStore(lo, gcpProject, secretIDs, lookupEnv, fileVals, true)
	if err != nil {
		return "", err
	}
	if explicitGSMRef && !gsmCapable {
		return "", errMissingGSMProject("DATABASE_URL")
	}
	if !gsmCapable {
		return "", nil
	}

	resolved, err := resolveSecretConfigValue(ctx, secretsStore, "DATABASE_URL", secretIDs, !isLocal, databaseURLAliases)
	if err != nil {
		return "", err
	}
	if err := rejectUnexpandedGSM("DATABASE_URL", resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

// selectSecretsStore returns the injected store when present, otherwise a
// Secret Manager router when wantGSM and a GCP project are set, otherwise the
// env/dotenv store. The bool reports whether gsm: references reach Secret
// Manager.
func selectSecretsStore(
	lo loadOptions,
	gcpProject string,
	secretIDs map[string]string,
	lookupEnv func(string) (string, bool),
	fileVals map[string]string,
	wantGSM bool,
) (ports.Secrets, bool, error) {
	if lo.secretsStore != nil {
		return &injectedSecrets{injected: lo.secretsStore, envStore: newEnvSecretsStore(lookupEnv, fileVals)}, true, nil
	}
	if !wantGSM || gcpProject == "" {
		return buildSecretsStore(defaultEnv, "", nil, lookupEnv, fileVals, nil)
	}
	return buildSecretsStore("cloud", gcpProject, secretIDs, lookupEnv, fileVals, lo.gsmBackend)
}

func errMissingGSMProject(key string) error {
	return fmt.Errorf("resolve secret %s from gsm reference: GOOGLE_CLOUD_PROJECT or HUGO_SECRET_PROJECT is required", key)
}

// rejectUnexpandedGSM refuses a value that is still a gsm: reference so a
// literal "gsm:<id>" never reaches a database or Redis driver.
func rejectUnexpandedGSM(key, val string) error {
	if hasSchemePrefix(strings.TrimSpace(val), string(ports.SecretSchemeGSM)) {
		return fmt.Errorf("resolve secret %s: value is an unresolved gsm reference", key)
	}
	return nil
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

	fileVals, err := loadCLIDotenv(flags.EnvFile, flags.EnvName, lookupEnv)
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
		b, parseErr := parseBoolConfig("OTEL_EXPORTER_OTLP_INSECURE", raw, false)
		if parseErr != nil {
			return Config{}, nil, parseErr
		}
		otlpInsecure = &b
	}

	defaultHealthDetail := envName != "prod" && envName != "production"
	healthDetail, err := parseBoolConfig("HEALTH_PUBLIC_DETAIL", get("HEALTH_PUBLIC_DETAIL", ""), defaultHealthDetail)
	if err != nil {
		return Config{}, nil, err
	}

	defaultSeedDemo := envName == "local" || envName == "dev"
	seedDemo, err := parseBoolConfig("SEED_DEMO", get("SEED_DEMO", ""), defaultSeedDemo)
	if err != nil {
		return Config{}, nil, err
	}

	gcpProject := get("HUGO_SECRET_PROJECT", "")
	if gcpProject == "" {
		gcpProject = get("GOOGLE_CLOUD_PROJECT", "")
	}

	secretIDs, err := parseSecretIDs(get("HUGO_SECRET_IDS_JSON", ""))
	if err != nil {
		return Config{}, nil, err
	}

	processVal := func(key string) string {
		v, _ := lookupEnv(key)
		return strings.TrimSpace(v)
	}
	// A caller REDIS_HOST outranks a dotenv REDIS_URL, and a caller
	// REDIS_CA_PEM a dotenv REDIS_CA_CERT: the environment beats the file.
	// Without a dotenv REDIS_URL, a mapped Secret Manager REDIS_URL still
	// beats a plaintext REDIS_HOST.
	redisHostFromProcess := processVal("REDIS_URL") == "" && processVal("REDIS_HOST") != "" &&
		strings.TrimSpace(fileVals["REDIS_URL"]) != ""
	redisCAKeys := []string{"REDIS_CA_CERT", "REDIS_CA_PEM"}
	if processVal("REDIS_CA_CERT") == "" && processVal("REDIS_CA_PEM") != "" {
		redisCAKeys = []string{"REDIS_CA_PEM", "REDIS_CA_CERT"}
	}

	var secretKeys []string
	if role.UsesPostgres() {
		secretKeys = append(secretKeys, "DATABASE_URL")
	}
	if role.UsesRedis() {
		if !redisHostFromProcess {
			secretKeys = append(secretKeys, "REDIS_URL")
		}
		secretKeys = append(secretKeys, "REDIS_CA_CERT", "REDIS_CA_PEM")
	}
	var explicitGSMKeys []string
	for _, key := range secretKeys {
		if hasSchemePrefix(get(key, ""), string(ports.SecretSchemeGSM)) {
			explicitGSMKeys = append(explicitGSMKeys, key)
		}
	}

	isLocal := strings.EqualFold(envName, defaultEnv)
	secretsStore, gsmCapable, err := selectSecretsStore(lo, gcpProject, secretIDs, lookupEnv, fileVals, len(explicitGSMKeys) > 0 || !isLocal)
	if err != nil {
		return Config{}, nil, err
	}
	if len(explicitGSMKeys) > 0 && !gsmCapable {
		return Config{}, nil, errMissingGSMProject(strings.Join(explicitGSMKeys, ", "))
	}
	allowGSMFallback := gsmCapable && !isLocal

	resolve := func(key string, ids map[string]string, fallback bool, aliases []string) (string, error) {
		val, err := resolveSecretConfigValue(ctx, secretsStore, key, ids, fallback, aliases)
		if err != nil {
			return "", err
		}
		return val, rejectUnexpandedGSM(key, val)
	}

	var dbURL string
	if role.UsesPostgres() {
		dbURL, err = resolve("DATABASE_URL", secretIDs, allowGSMFallback, databaseURLAliases)
		if err != nil {
			return Config{}, nil, err
		}
	}

	var redisURL, redisCAFile, redisCAPEM string
	if role.UsesRedis() {
		redisCAFile = get("REDIS_TLS_CA_FILE", "")
		for _, key := range redisCAKeys {
			if key == "REDIS_CA_PEM" {
				redisCAPEM, err = resolve(key, secretIDs, allowGSMFallback, redisCACertAliases)
			} else {
				redisCAPEM, err = resolve(key, nil, false, nil)
			}
			if err != nil {
				return Config{}, nil, err
			}
			if redisCAPEM != "" {
				break
			}
		}

		if !redisHostFromProcess {
			redisURL, err = resolve("REDIS_URL", secretIDs, allowGSMFallback, redisURLAliases)
			if err != nil {
				return Config{}, nil, err
			}
		}
		if redisURL == "" {
			if host := get("REDIS_HOST", ""); host != "" {
				redisURL, err = synthesizeRedisURL(host, get("REDIS_PORT", "6379"), get("REDIS_SSLMODE", ""), redisCAFile != "" || redisCAPEM != "")
				if err != nil {
					return Config{}, nil, err
				}
			}
		}
	}

	cfg := Config{
		Role:                   role,
		ServiceName:            serviceName,
		Env:                    envName,
		ListenAddr:             listenAddr,
		BaseURL:                get("HUGO_BASE_URL", defaultBaseURL),
		PublicPortalURL:        get("HUGO_PUBLIC_PORTAL_URL", defaultPublicPortalURL),
		PublicDownloadsBaseURL: get("HUGO_PUBLIC_DOWNLOADS_BASE_URL", defaultPublicDownloadsBaseURL),
		PublicCORSOrigins:      get("HUGO_PUBLIC_CORS_ORIGINS", defaultPublicCORSOrigins),
		ReleasesManifestPath:   get("HUGO_RELEASES_MANIFEST_PATH", ""),
		OTLPEndpoint:           get("OTEL_EXPORTER_OTLP_ENDPOINT", defaultOTLPEndpoint),
		OTLPInsecure:           otlpInsecure,
		BlobsBucket:            get("BLOBS_BUCKET", "blobs"),
		ReleasesBucket:         get("RELEASES_BUCKET", "releases"),
		PluginsBucket:          get("PLUGINS_BUCKET", "plugins"),
		HealthPublicDetail:     healthDetail,
		FleetEndpointsRaw:      get("FLEET_ENDPOINTS", ""),
		BifrostURL:             get("INFERENCE_BIFROST_URL", defaultBifrostURL),
		BifrostVKHeader:        get("INFERENCE_VK_HEADER", defaultBifrostVKHeader),
		SeedDemo:               seedDemo,
		MaxBodyBytes:           httpx.DefaultMaxBodyBytes,
		ShutdownTimeout:        defaultShutdownTimeout,
		ReadinessTimeout:       defaultReadinessTimeout,
		GCPProject:             gcpProject,
		SecretIDs:              secretIDs,
		DatabaseURL:            dbURL,
		RedisURL:               redisURL,
		RedisTLSCAFile:         redisCAFile,
		RedisTLSCAPEM:          redisCAPEM,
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
	if err != nil && !errors.Is(err, ports.ErrNotFound) {
		return "", newSecretResolveError(envKey, "environment", err)
	}
	if err == nil && strings.TrimSpace(val) != "" {
		trimmed := strings.TrimSpace(val)
		if hasSchemePrefix(trimmed, string(ports.SecretSchemeGSM)) {
			ref, ok := normalizeGSMRef(trimmed)
			if !ok {
				return "", newSecretResolveError(envKey, "gsm reference", ports.ErrInvalidSecretRef)
			}
			resolved, gsmErr := store.Get(ctx, ref)
			if gsmErr != nil {
				return "", newSecretResolveError(envKey, "gsm reference", gsmErr)
			}
			if strings.TrimSpace(resolved) == "" {
				return "", newSecretResolveError(envKey, "gsm reference", errEmptySecret)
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
	ref, ok = normalizeGSMRef(ref)
	if !ok {
		return "", newSecretResolveError(envKey, "Secret Manager", ports.ErrInvalidSecretRef)
	}
	resolved, gsmErr := store.Get(ctx, ref)
	if gsmErr != nil {
		return "", newSecretResolveError(envKey, "Secret Manager", gsmErr)
	}
	if strings.TrimSpace(resolved) == "" {
		return "", newSecretResolveError(envKey, "Secret Manager", errEmptySecret)
	}
	return strings.TrimSpace(resolved), nil
}

// hasSchemePrefix reports whether val starts with "<scheme>:" in any case,
// including a bare "gsm:" with no secret id.
func hasSchemePrefix(val, scheme string) bool {
	prefix := scheme + ":"
	return len(val) >= len(prefix) && strings.EqualFold(val[:len(prefix)], prefix)
}

// normalizeGSMRef lowercases the gsm: scheme and trims the secret id so
// "GSM: id" resolves like "gsm:id". It reports false for a bare "gsm:".
func normalizeGSMRef(ref string) (string, bool) {
	prefix := string(ports.SecretSchemeGSM) + ":"
	id := strings.TrimSpace(strings.TrimSpace(ref)[len(prefix):])
	if id == "" {
		return "", false
	}
	return prefix + id, true
}

// secretResolveError names only the config key, the source and a fixed
// reason. Store and backend errors can embed the raw reference (a mistyped
// "gsm:postgres://user:pass@..."), secret ids or backend payloads, so their
// text is never kept; only sentinel categories survive for errors.Is.
type secretResolveError struct {
	key      string
	source   string
	reason   string
	sentinel error
}

func (e *secretResolveError) Error() string {
	return "resolve secret " + e.key + " from " + e.source + ": " + e.reason
}

func (e *secretResolveError) Unwrap() error { return e.sentinel }

// errEmptySecret marks a Secret Manager payload that is empty or whitespace.
var errEmptySecret = fmt.Errorf("%w: empty secret value", ports.ErrInvalidInput)

func newSecretResolveError(key, source string, err error) error {
	e := &secretResolveError{key: key, source: source}
	switch {
	case errors.Is(err, errEmptySecret):
		e.reason, e.sentinel = "empty secret value", ports.ErrInvalidInput
	case errors.Is(err, ports.ErrInvalidSecretRef):
		e.reason, e.sentinel = "invalid secret reference", ports.ErrInvalidSecretRef
	case errors.Is(err, ports.ErrNotFound):
		e.reason, e.sentinel = "secret not found", ports.ErrNotFound
	case errors.Is(err, context.DeadlineExceeded):
		e.reason, e.sentinel = "timed out", context.DeadlineExceeded
	case errors.Is(err, context.Canceled):
		e.reason, e.sentinel = "canceled", context.Canceled
	case errors.Is(err, ports.ErrInvalidInput):
		e.reason, e.sentinel = "invalid input", ports.ErrInvalidInput
	default:
		e.reason = "access failed"
	}
	return e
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

// loadCLIDotenv parses ResolveEnvFile(envFileFlag, envFlag, lookupEnv). A
// missing --env-file or HUGO_ENV_FILE is an error; a missing
// config/<--env>.env yields no values.
func loadCLIDotenv(envFileFlag, envFlag string, lookupEnv func(string) (string, bool)) (map[string]string, error) {
	path := ResolveEnvFile(envFileFlag, envFlag, lookupEnv)
	if path == "" {
		return map[string]string{}, nil
	}
	vals, err := secretsenv.ParseEnvFile(path)
	if err == nil {
		return vals, nil
	}
	hugoEnvFile, _ := lookupEnv("HUGO_ENV_FILE")
	explicitFile := strings.TrimSpace(envFileFlag) != "" || strings.TrimSpace(hugoEnvFile) != ""
	if explicitFile || !errors.Is(err, os.ErrNotExist) {
		return nil, newDotenvError(err)
	}
	return map[string]string{}, nil
}

// ReadDotenvFile parses the dotenv file at path. Its errors are the fixed
// text of newDotenvError and unwrap to fs.ErrNotExist, fs.ErrPermission or
// ports.ErrInvalidInput.
func ReadDotenvFile(path string) (map[string]string, error) {
	vals, err := secretsenv.ParseEnvFile(path)
	if err != nil {
		return nil, newDotenvError(err)
	}
	return vals, nil
}

var plainEnvNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// PlainEnvName reports whether an --env value is safe to turn into
// config/<env>.env and to show: letters, digits, '_' and '-' only, and not
// shaped like a token. It is checked before the value is lowercased, which
// would hide the mixed case of a pasted secret.
func PlainEnvName(name string) bool {
	return plainEnvNameRe.MatchString(name) && !looksLikeToken(name)
}

// dotenvError replaces a dotenv parse or open error, whose text can quote a
// mistyped path or a key that is really a pasted secret, with fixed text. It
// unwraps only to the sentinel, never to the raw error.
type dotenvError struct {
	msg      string
	sentinel error
}

func (e *dotenvError) Error() string { return e.msg }
func (e *dotenvError) Unwrap() error { return e.sentinel }

var dotenvLineRe = regexp.MustCompile(`\bline ([0-9]+)\b`)

func newDotenvError(err error) error {
	var pathErr *fs.PathError
	switch {
	case errors.As(err, &pathErr):
		path := redactedMarker
		if isSafePath(pathErr.Path) {
			path = pathErr.Path
		}
		var sentinel error
		for _, s := range []error{fs.ErrNotExist, fs.ErrPermission} {
			if errors.Is(err, s) {
				sentinel = s
			}
		}
		return &dotenvError{msg: fmt.Sprintf("env file: open %q: %s", path, ScrubText(pathErr.Err.Error())), sentinel: sentinel}
	case errors.Is(err, ports.ErrInvalidInput):
		msg := "env file: invalid content"
		if m := dotenvLineRe.FindStringSubmatch(err.Error()); m != nil {
			msg = "env file: invalid line " + m[1]
		}
		return &dotenvError{msg: msg, sentinel: ports.ErrInvalidInput}
	default:
		return &dotenvError{msg: "env file: read failed"}
	}
}

// parseBoolConfig fails closed on a non-blank value strconv.ParseBool does
// not accept, naming only the key.
func parseBoolConfig(key, raw string, fallback bool) (bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s: not a boolean (use true or false)", key)
	}
	return b, nil
}

// synthesizeRedisURL builds REDIS_URL from REDIS_HOST/REDIS_PORT. A TLS CA or
// a REDIS_SSLMODE other than disable selects rediss://, so a configured CA is
// never paired with a plaintext connection that sends AUTH in the clear.
func synthesizeRedisURL(host, port, sslMode string, hasCA bool) (string, error) {
	u := url.URL{Scheme: "redis", Host: net.JoinHostPort(host, port), Path: "/0"}
	switch mode := strings.ToLower(strings.TrimSpace(sslMode)); mode {
	case "", "disable":
	case "require", "verify-ca", "verify-full":
		u.RawQuery = url.Values{"sslmode": {mode}}.Encode()
		hasCA = true
	default:
		return "", errors.New("REDIS_SSLMODE: unsupported value (use disable, require, verify-ca or verify-full)")
	}
	if hasCA {
		u.Scheme = "rediss"
	}
	return u.String(), nil
}

// errInvalidSecretIDs never quotes the raw value or the JSON decoder's
// message, either of which can carry a pasted secret.
var errInvalidSecretIDs = errors.New(`HUGO_SECRET_IDS_JSON: not a JSON object of {"KEY": "secret-id"} strings`)

// parseSecretIDs fails closed: a non-blank value that does not decode is an
// error, never an empty map that would skip Secret Manager checks.
func parseSecretIDs(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, errInvalidSecretIDs
	}
	return out, nil
}

func buildSecretsStore(
	envName string,
	gcpProject string,
	secretIDs map[string]string,
	lookupEnv func(string) (string, bool),
	fileVals map[string]string,
	gsmBackend secretsgsm.Backend,
) (ports.Secrets, bool, error) {
	envStore := newEnvSecretsStore(lookupEnv, fileVals)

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

// newEnvSecretsStore serves env: references from lookupEnv, then fileVals. A
// whitespace-only process value counts as unset so the dotenv value applies,
// matching the get() helpers in LoadConfigWithOptions and resolveDatabaseURL.
func newEnvSecretsStore(lookupEnv func(string) (string, bool), fileVals map[string]string) ports.Secrets {
	return secretsenv.New(
		secretsenv.WithLookupFunc(func(key string) (string, bool) {
			v, ok := lookupEnv(key)
			if !ok || strings.TrimSpace(v) == "" {
				return "", false
			}
			return v, true
		}),
		secretsenv.WithDefaults(fileVals),
		secretsenv.WithFallbackSchemes(ports.SecretSchemeGSM),
	)
}

// injectedSecrets pairs a WithLoadSecretsStore store with the env/dotenv
// store. gsm: references go to the injected store. env: references are read
// from lookupEnv and fileVals first, and reach the injected store only when
// neither holds the key and the injected store is not a Secret Manager store:
// a non-strict secretsgsm.Store would otherwise query "env--<KEY>" secrets for
// every unset optional key and fail startup on IAM or transport errors.
// Writes route by scheme like routingSecrets.
type injectedSecrets struct {
	injected ports.Secrets
	envStore ports.Secrets
}

func (s *injectedSecrets) Get(ctx context.Context, ref string) (string, error) {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Scheme == ports.SecretSchemeGSM {
		return s.injected.Get(ctx, ref)
	}
	val, envErr := s.envStore.Get(ctx, ref)
	if envErr == nil && strings.TrimSpace(val) != "" {
		return val, nil
	}
	if envErr != nil && !errors.Is(envErr, ports.ErrNotFound) {
		return "", envErr
	}
	if _, isGSM := s.injected.(*secretsgsm.Store); isGSM {
		return "", fmt.Errorf("secret %s: %w", parsed.Scheme, ports.ErrNotFound)
	}
	val, err = s.injected.Get(ctx, ref)
	switch {
	case err == nil && strings.TrimSpace(val) != "":
		return val, nil
	case err == nil, errors.Is(err, ports.ErrNotFound), errors.Is(err, ports.ErrInvalidInput):
		return "", fmt.Errorf("secret %s: %w", parsed.Scheme, ports.ErrNotFound)
	default:
		return "", err
	}
}

func (s *injectedSecrets) Put(ctx context.Context, ref string, value string) error {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	if parsed.Scheme == ports.SecretSchemeGSM {
		return s.injected.Put(ctx, ref, value)
	}
	return s.envStore.Put(ctx, ref, value)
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
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return errors.New("redis: invalid endpoint configuration")
	}
	if !strings.EqualFold(u.Scheme, "redis") && !strings.EqualFold(u.Scheme, "rediss") {
		return errors.New("redis: unsupported URL scheme (use redis:// or rediss://)")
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

	// require with a custom CA and verify-ca check the chain against RootCAs
	// but not the hostname, so InsecureSkipVerify only hands verification to
	// VerifyPeerCertificate.
	switch {
	case explicitInsecureSkip:
		tlsCfg.InsecureSkipVerify = true
	case sslMode == "require" && !hasCustomCA:
		tlsCfg.InsecureSkipVerify = true
	case sslMode == "require" || sslMode == "verify-ca":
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
