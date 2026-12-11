package app

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

	var dbURL string
	dbAliases := []string{"DATABASE_URL", "postgres_url", "hugo-database-url", "hugo-postgres-url"}
	dbURL, err = resolveSecretConfigValue(ctx, secretsStore, "DATABASE_URL", secretIDs, gsmActive && role.UsesPostgres(), dbAliases)
	if err != nil {
		return Config{}, nil, err
	}

	redisAliases := []string{"REDIS_URL", "redis_url", "hugo-redis-url"}
	redisURL, err := resolveSecretConfigValue(ctx, secretsStore, "REDIS_URL", secretIDs, gsmActive, redisAliases)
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
	redisCAPEM := get("REDIS_CA_CERT", "")
	if redisCAPEM == "" {
		redisCAPEM = get("REDIS_CA_PEM", "")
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

	caFile := strings.TrimSpace(q.Get("cacert"))
	if caFile == "" {
		caFile = strings.TrimSpace(q.Get("sslrootcert"))
	}
	if caFile == "" {
		caFile = strings.TrimSpace(defaultCAFile)
	}
	caPEM := strings.TrimSpace(defaultCAPEM)

	tlsCfg := &tls.Config{
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
	}

	if caFile == "" && caPEM == "" {
		return tlsCfg, nil
	}

	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}

	if caFile != "" {
		pemBytes, readErr := os.ReadFile(caFile)
		if readErr != nil {
			return nil, errors.New("redis: failed to read TLS CA file")
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, errors.New("redis: invalid TLS CA certificate file")
		}
	}

	if caPEM != "" {
		normalized := strings.ReplaceAll(caPEM, `\n`, "\n")
		if !pool.AppendCertsFromPEM([]byte(normalized)) {
			return nil, errors.New("redis: invalid TLS CA certificate PEM")
		}
	}

	tlsCfg.RootCAs = pool
	return tlsCfg, nil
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
