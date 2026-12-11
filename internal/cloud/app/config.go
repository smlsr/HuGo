package app

import (
	"bufio"
	"context"
	"crypto/tls"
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
}

// ConfigFlags captures CLI flag overrides taking highest precedence over
// environment variables, config/<env>.env, and defaults (CONFIG-KEYS.md).
type ConfigFlags struct {
	Role       string
	ListenAddr string
	EnvName    string
	EnvFile    string
}

// LoadConfig resolves hugo-cloud configuration with precedence:
// flag > environment > config/<env>.env > default (docs/spec/CONFIG-KEYS.md).
func LoadConfig(ctx context.Context, flags ConfigFlags, lookupEnv func(string) (string, bool)) (Config, ports.Secrets, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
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

	secretsStore, err := buildSecretsStore(envName, gcpProject, secretIDs, lookupEnv, fileVals)
	if err != nil {
		return Config{}, nil, err
	}

	dbURL, _ := secretsStore.Get(ctx, "env:DATABASE_URL")
	redisURL, _ := secretsStore.Get(ctx, "env:REDIS_URL")
	if redisURL == "" {
		if host := get("REDIS_HOST", ""); host != "" {
			port := get("REDIS_PORT", "6379")
			redisURL = "redis://" + net.JoinHostPort(host, port) + "/0"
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
	}

	return cfg, secretsStore, nil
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
) (ports.Secrets, error) {
	envStore := secretsenv.New(
		secretsenv.WithLookupFunc(lookupEnv),
		secretsenv.WithDefaults(fileVals),
		secretsenv.WithFallbackSchemes(ports.SecretSchemeGSM),
	)

	if envName == "local" || gcpProject == "" {
		return envStore, nil
	}

	gsmStore, err := secretsgsm.New(secretsgsm.Config{
		Project:      gcpProject,
		SecretIDs:    secretIDs,
		StrictScheme: true,
	})
	if err != nil {
		return nil, err
	}

	return &routingSecrets{
		envStore: envStore,
		gsmStore: gsmStore,
	}, nil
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
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config: &tls.Config{
				ServerName: host,
				MinVersion: tls.VersionTLS12,
			},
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
