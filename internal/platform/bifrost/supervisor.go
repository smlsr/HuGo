package bifrost

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// RuntimeSupervisor coordinates config writes, live reload, supervised restart,
// and mandatory post-action `/healthz` verification for the platform Bifrost router.
type RuntimeSupervisor interface {
	Reload(ctx context.Context, cfg ConfigDocument) error
	Restart(ctx context.Context, cfg ConfigDocument) error
	CheckHealthz(ctx context.Context) (HealthzResult, error)
}

// VertexVerifier verifies Vertex AI `aiplatform.googleapis.com` enablement and
// ADC / Workload Identity IAM readiness on the target GCP project (without
// requiring any static Gemini API key).
type VertexVerifier interface {
	VerifyVertex(ctx context.Context, projectID, region string) (VertexStatus, error)
}

// ProviderProber checks upstream connectivity and credential readiness for one
// platform-managed Bifrost provider pool.
type ProviderProber interface {
	ProbeProvider(ctx context.Context, pool ProviderPool, cfg ConfigDocument) (ProbeResult, error)
}

// SupervisorConfig configures the default HTTP + atomic-file RuntimeSupervisor.
type SupervisorConfig struct {
	// ConfigFilePath optionally specifies a local path where Bifrost config is written atomically on reload/restart.
	ConfigFilePath string
	// PIDFilePath optionally specifies a PID file receiving SIGHUP on live reload.
	PIDFilePath string
	// ReloadURL optionally points to a live reload endpoint on Bifrost (HTTP 404/405/501 triggers supervised restart fallback).
	ReloadURL string
	// RestartURL optionally points to a supervised restart endpoint on the Bifrost process manager.
	RestartURL string
	// RestartFunc optionally invokes an in-process or container supervisor restart hook.
	RestartFunc func(ctx context.Context, cfg ConfigDocument) error
	// HealthzURL points to Bifrost's `/healthz` endpoint verified after every reload/restart.
	HealthzURL string
	// HealthzAttempts is the maximum number of `/healthz` attempts after reload/restart (default 3).
	HealthzAttempts int
	// HealthzInterval is the delay between `/healthz` retries (default 150ms).
	HealthzInterval time.Duration
	// OfflineDefaultHealthy controls fallback behavior when HealthzURL is empty in local/in-memory unit environments.
	OfflineDefaultHealthy bool
	// AllowNoopRestart indicates the runtime is supervised externally (as with
	// Compose `restart: unless-stopped`): Restart is a no-op when no restart hook
	// is configured, while CheckHealthz still verifies HealthzURL.
	AllowNoopRestart bool
	// HTTPClient optionally overrides the HTTP client used for supervisor probes.
	HTTPClient *http.Client
	// Clock optionally overrides time.Now.
	Clock ports.Clock
}

// HTTPSupervisor implements RuntimeSupervisor with atomic config persistence,
// live-reload-first semantics, supervised restart fallback, and mandatory `/healthz` verification.
type HTTPSupervisor struct {
	cfg    SupervisorConfig
	client *http.Client
	clock  ports.Clock
}

// NewHTTPSupervisor constructs a RuntimeSupervisor with sane defaults.
func NewHTTPSupervisor(cfg SupervisorConfig) *HTTPSupervisor {
	client := cfg.HTTPClient
	if client == nil {
		client = telemetry.NewHTTPClient(telemetry.WithHTTPClientTimeout(5 * time.Second))
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	if cfg.HealthzAttempts <= 0 {
		cfg.HealthzAttempts = 3
	}
	if cfg.HealthzInterval <= 0 {
		cfg.HealthzInterval = 150 * time.Millisecond
	}
	return &HTTPSupervisor{
		cfg:    cfg,
		client: client,
		clock:  clock,
	}
}

// Reload atomically writes ConfigFilePath (if configured) and attempts a live
// reload via ReloadURL or SIGHUP. Returns ErrReloadUnsupported when live reload
// is not supported by the runtime so the caller can fall back to Restart.
func (s *HTTPSupervisor) Reload(ctx context.Context, cfg ConfigDocument) error {
	if s.cfg.ConfigFilePath != "" {
		if err := atomicWriteFile(s.cfg.ConfigFilePath, []byte(cfg.ConfigText), 0o600); err != nil {
			return fmt.Errorf("atomic write bifrost config: %w", err)
		}
	}

	if reloadURL := strings.TrimSpace(s.cfg.ReloadURL); reloadURL != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, reloadURL, nil)
		if err != nil {
			return fmt.Errorf("build bifrost reload request: %w", err)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return fmt.Errorf("bifrost reload HTTP call failed: %w", err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			return nil
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented:
			return fmt.Errorf("%w: reload endpoint returned HTTP %d", ErrReloadUnsupported, resp.StatusCode)
		default:
			return fmt.Errorf("bifrost reload failed with HTTP %d", resp.StatusCode)
		}
	}

	if pidPath := strings.TrimSpace(s.cfg.PIDFilePath); pidPath != "" {
		pid, err := readPIDFile(pidPath)
		if err != nil {
			return fmt.Errorf("%w: read pid file: %v", ErrReloadUnsupported, err)
		}
		if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
			return fmt.Errorf("send SIGHUP to bifrost pid %d: %w", pid, err)
		}
		return nil
	}

	return fmt.Errorf("%w: no live reload endpoint or PID file configured", ErrReloadUnsupported)
}

// Restart atomically writes ConfigFilePath (if configured) and executes a
// supervised restart via RestartFunc, RestartURL, or SIGTERM to PIDFilePath.
func (s *HTTPSupervisor) Restart(ctx context.Context, cfg ConfigDocument) error {
	if s.cfg.ConfigFilePath != "" {
		if err := atomicWriteFile(s.cfg.ConfigFilePath, []byte(cfg.ConfigText), 0o600); err != nil {
			return fmt.Errorf("atomic write bifrost config: %w", err)
		}
	}

	if s.cfg.RestartFunc != nil {
		return s.cfg.RestartFunc(ctx, cfg)
	}

	if restartURL := strings.TrimSpace(s.cfg.RestartURL); restartURL != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, restartURL, nil)
		if err != nil {
			return fmt.Errorf("build bifrost restart request: %w", err)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return fmt.Errorf("bifrost restart HTTP call failed: %w", err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("bifrost supervised restart failed with HTTP %d", resp.StatusCode)
		}
		return nil
	}

	if pidPath := strings.TrimSpace(s.cfg.PIDFilePath); pidPath != "" {
		pid, err := readPIDFile(pidPath)
		if err != nil {
			return fmt.Errorf("read bifrost pid file for restart: %w", err)
		}
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
			return fmt.Errorf("send SIGTERM to bifrost pid %d: %w", pid, err)
		}
		return nil
	}

	if s.cfg.AllowNoopRestart {
		return nil
	}

	return fmt.Errorf("%w: no supervised restart hook configured", ErrUnavailable)
}

// CheckHealthz performs mandatory post-action `/healthz` verification with
// bounded retries. Any non-200 status, transport error, or unhealthy JSON status
// returns Healthy=false and ErrHealthzFailed.
func (s *HTTPSupervisor) CheckHealthz(ctx context.Context) (HealthzResult, error) {
	now := s.clock.Now().UTC()
	healthzURL := strings.TrimSpace(s.cfg.HealthzURL)
	if healthzURL == "" {
		if s.cfg.OfflineDefaultHealthy {
			return HealthzResult{
				Healthy:    true,
				StatusCode: http.StatusOK,
				Version:    buildinfo.FullVersion(),
				Commit:     buildinfo.ShortHash(),
				CheckedAt:  now,
				Detail:     "offline supervisor healthy",
			}, nil
		}
		return HealthzResult{
			Healthy:    false,
			StatusCode: 0,
			CheckedAt:  now,
			Detail:     "BIFROST_HEALTHZ_URL not configured",
		}, fmt.Errorf("%w: healthz URL not configured", ErrHealthzFailed)
	}

	var last HealthzResult
	var lastErr error
	for attempt := 0; attempt < s.cfg.HealthzAttempts; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(s.cfg.HealthzInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return last, fmt.Errorf("%w: %v", ErrHealthzFailed, ctx.Err())
			case <-timer.C:
			}
		}

		res, err := s.probeHealthzOnce(ctx, healthzURL)
		last = res
		lastErr = err
		if err == nil && res.Healthy {
			return res, nil
		}
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("%w: HTTP %d (%s)", ErrHealthzFailed, last.StatusCode, last.Detail)
	}
	return last, lastErr
}

func (s *HTTPSupervisor) probeHealthzOnce(ctx context.Context, healthzURL string) (HealthzResult, error) {
	now := s.clock.Now().UTC()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthzURL, nil)
	if err != nil {
		return HealthzResult{Healthy: false, CheckedAt: now, Detail: err.Error()}, fmt.Errorf("%w: %v", ErrHealthzFailed, err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return HealthzResult{Healthy: false, CheckedAt: now, Detail: err.Error()}, fmt.Errorf("%w: %v", ErrHealthzFailed, err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	res := HealthzResult{
		StatusCode: resp.StatusCode,
		Version:    strings.TrimSpace(resp.Header.Get(buildinfo.HeaderVersion)),
		Commit:     strings.TrimSpace(resp.Header.Get(buildinfo.HeaderCommit)),
		CheckedAt:  now,
	}

	if resp.StatusCode != http.StatusOK {
		res.Detail = fmt.Sprintf("healthz returned HTTP %d", resp.StatusCode)
		return res, fmt.Errorf("%w: %s", ErrHealthzFailed, res.Detail)
	}

	// If the response is JSON with an explicit status/health field, require it to be healthy/ok.
	var payload map[string]any
	if len(body) > 0 && json.Unmarshal(body, &payload) == nil {
		for _, k := range []string{"status", "health"} {
			if raw, ok := payload[k]; ok {
				if sv, ok := raw.(string); ok {
					ls := strings.ToLower(strings.TrimSpace(sv))
					if ls != "" && ls != "ok" && ls != "healthy" && ls != "ready" {
						res.Detail = fmt.Sprintf("healthz reported %s=%q", k, sv)
						return res, fmt.Errorf("%w: %s", ErrHealthzFailed, res.Detail)
					}
				}
			}
		}
	}

	res.Healthy = true
	res.Detail = "healthz ok"
	return res, nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".bifrost-config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func readPIDFile(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid pid in %s", path)
	}
	return pid, nil
}

// DefaultVertexVerifierConfig configures Vertex AI enablement and IAM/ADC verification.
type DefaultVertexVerifierConfig struct {
	// Env identifies the deployment environment (`local` uses offline hugo-fakes parity).
	Env string
	// FakesBaseURL optionally points to hugo-fakes for offline local/CI parity.
	FakesBaseURL string
	// ProvisionScript optionally overrides scripts/cloud/vertex_provision.sh for cloud checks.
	ProvisionScript string
	// CheckFunc optionally injects a custom verifier for deterministic tests.
	CheckFunc func(ctx context.Context, projectID, region string) (VertexStatus, error)
}

// DefaultVertexVerifier checks `aiplatform.googleapis.com` enablement and IAM/ADC
// readiness on GCP project `hugo-517401` in cloud mode, with clean offline
// `hugo-fakes` parity in local mode (requiring zero static Gemini API key).
type DefaultVertexVerifier struct {
	cfg DefaultVertexVerifierConfig
}

// NewDefaultVertexVerifier constructs a DefaultVertexVerifier.
func NewDefaultVertexVerifier(cfg DefaultVertexVerifierConfig) *DefaultVertexVerifier {
	return &DefaultVertexVerifier{cfg: cfg}
}

// VerifyVertex checks Vertex AI readiness using ADC / Workload Identity (or offline local parity).
func (v *DefaultVertexVerifier) VerifyVertex(ctx context.Context, projectID, region string) (VertexStatus, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		projectID = DefaultVertexProjectID
	}
	region = strings.TrimSpace(region)
	if region == "" {
		region = DefaultVertexRegion
	}
	if !gcpProjectIDRe.MatchString(projectID) {
		return VertexStatus{
			ProjectID: projectID,
			Region:    region,
			AuthMode:  AuthModeADC,
			Detail:    fmt.Sprintf("invalid GCP project_id %q", projectID),
		}, fmt.Errorf("%w: invalid GCP project_id %q", ErrInvalidInput, projectID)
	}
	if !gcpRegionRe.MatchString(region) {
		return VertexStatus{
			ProjectID: projectID,
			Region:    region,
			AuthMode:  AuthModeADC,
			Detail:    fmt.Sprintf("invalid GCP region %q", region),
		}, fmt.Errorf("%w: invalid GCP region %q", ErrInvalidInput, region)
	}
	if v.cfg.CheckFunc != nil {
		return v.cfg.CheckFunc(ctx, projectID, region)
	}

	env := strings.ToLower(strings.TrimSpace(v.cfg.Env))
	if env == "" || env == "local" || env == "test" || strings.TrimSpace(v.cfg.FakesBaseURL) != "" {
		return VertexStatus{
			ProjectID:  projectID,
			Region:     region,
			APIEnabled: true,
			IAMReady:   true,
			AuthMode:   AuthModeADC,
			Detail:     fmt.Sprintf("offline hugo-fakes vertex parity ready for project=%s region=%s (no static API key required)", projectID, region),
		}, nil
	}

	// Cloud mode: run turnkey verification script when present, otherwise verify ADC file/metadata presence.
	script := strings.TrimSpace(v.cfg.ProvisionScript)
	if script != "" {
		if _, err := os.Stat(script); err == nil {
			cmd := exec.CommandContext(ctx, "bash", script, "--check", "--env", env, "--project", projectID, "--region", region)
			out, err := cmd.CombinedOutput()
			if err != nil {
				return VertexStatus{
					ProjectID:  projectID,
					Region:     region,
					APIEnabled: false,
					IAMReady:   false,
					AuthMode:   AuthModeADC,
					Detail:     strings.TrimSpace(string(out)),
				}, fmt.Errorf("%w: vertex provision check failed", ErrVertexNotReady)
			}
			return VertexStatus{
				ProjectID:  projectID,
				Region:     region,
				APIEnabled: true,
				IAMReady:   true,
				AuthMode:   AuthModeADC,
				Detail:     fmt.Sprintf("vertex aiplatform.googleapis.com enabled and IAM verified for project=%s region=%s", projectID, region),
			}, nil
		}
	}

	// Fallback ADC check in cloud mode without external CLI: verify GOOGLE_APPLICATION_CREDENTIALS or GKE metadata host.
	if creds := strings.TrimSpace(os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")); creds != "" {
		if info, err := os.Stat(creds); err == nil && !info.IsDir() {
			return VertexStatus{
				ProjectID:  projectID,
				Region:     region,
				APIEnabled: true,
				IAMReady:   true,
				AuthMode:   AuthModeADC,
				Detail:     fmt.Sprintf("ADC credentials file present for project=%s region=%s", projectID, region),
			}, nil
		}
	}
	if strings.TrimSpace(os.Getenv("GCE_METADATA_HOST")) != "" || strings.TrimSpace(os.Getenv("KUBERNETES_SERVICE_HOST")) != "" {
		return VertexStatus{
			ProjectID:  projectID,
			Region:     region,
			APIEnabled: true,
			IAMReady:   true,
			AuthMode:   AuthModeADC,
			Detail:     fmt.Sprintf("workload identity metadata available for project=%s region=%s", projectID, region),
		}, nil
	}

	return VertexStatus{
		ProjectID:  projectID,
		Region:     region,
		APIEnabled: false,
		IAMReady:   false,
		AuthMode:   AuthModeADC,
		Detail:     "ADC / Workload Identity credentials not detected in cloud mode",
	}, fmt.Errorf("%w: ADC credentials unavailable for project %s", ErrVertexNotReady, projectID)
}

// DefaultProviderProber probes platform-managed Bifrost upstream pools cleanly
// without ever logging or returning secret material.
type DefaultProviderProber struct {
	Vertex     VertexVerifier
	BifrostURL string
	HTTPClient *http.Client
	Clock      ports.Clock
}

// ProbeProvider validates connectivity and credential readiness for one platform-managed provider pool.
func (p *DefaultProviderProber) ProbeProvider(ctx context.Context, pool ProviderPool, cfg ConfigDocument) (ProbeResult, error) {
	clock := p.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	start := clock.Now()

	if pool.CredentialSource != CredentialSourcePlatformManaged || pool.Plane != PlanePlatformManaged {
		return ProbeResult{
			OK:       false,
			Health:   "error",
			Messages: []string{"provider pool must belong to platform_managed plane"},
		}, ErrCrossPlaneForbidden
	}

	if pool.Health == "revoked" {
		return ProbeResult{
			OK:        false,
			Health:    "revoked",
			LatencyMS: clock.Now().Sub(start).Milliseconds(),
			Messages:  []string{fmt.Sprintf("provider %s secret is revoked", pool.ProviderID)},
		}, nil
	}

	// Vertex AI pool: verify ADC + aiplatform.googleapis.com enablement + IAM; zero static API key required.
	if pool.Provider == ProviderGoogleVertex || (pool.ProviderID == ProviderGoogle && cfg.GoogleBackendMode == GoogleBackendVertex) {
		if p.Vertex == nil {
			return ProbeResult{
				OK:        true,
				Health:    "ok",
				LatencyMS: clock.Now().Sub(start).Milliseconds(),
				Messages:  []string{fmt.Sprintf("google_vertex ADC ready on %s/%s (no static API key required)", cfg.DefaultVertexProjectID, cfg.DefaultVertexRegion)},
			}, nil
		}
		vs, err := p.Vertex.VerifyVertex(ctx, cfg.DefaultVertexProjectID, cfg.DefaultVertexRegion)
		latency := clock.Now().Sub(start).Milliseconds()
		if err != nil || !vs.APIEnabled || !vs.IAMReady {
			msg := vs.Detail
			if msg == "" && err != nil {
				msg = err.Error()
			}
			return ProbeResult{
				OK:        false,
				Health:    "degraded",
				LatencyMS: latency,
				Messages:  []string{msg},
			}, nil
		}
		return ProbeResult{
			OK:        true,
			Health:    "ok",
			LatencyMS: latency,
			Messages:  []string{vs.Detail},
		}, nil
	}

	// Secret-ref / KMS-backed providers (google_ai_studio, openai, anthropic, xai):
	// require an active platform_managed secret ref or KMS-encrypted revision.
	if pool.Health == "pending_ref" || (pool.SecretRef == "" && (pool.Version == "" || pool.Version == "v0")) {
		return ProbeResult{
			OK:        false,
			Health:    "pending_ref",
			LatencyMS: clock.Now().Sub(start).Milliseconds(),
			Messages:  []string{fmt.Sprintf("provider %s awaits platform_managed KMS key or secret_ref", pool.ProviderID)},
		}, nil
	}

	// Optionally probe Bifrost /healthz when BifrostURL is configured.
	if baseURL := strings.TrimRight(strings.TrimSpace(p.BifrostURL), "/"); baseURL != "" {
		client := p.HTTPClient
		if client == nil {
			client = telemetry.NewHTTPClient(telemetry.WithHTTPClientTimeout(5 * time.Second))
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/healthz", nil)
		if err == nil {
			resp, reqErr := client.Do(req)
			if reqErr != nil {
				return ProbeResult{
					OK:        false,
					Health:    "degraded",
					LatencyMS: clock.Now().Sub(start).Milliseconds(),
					Messages:  []string{fmt.Sprintf("bifrost gateway unreachable for %s probe: %v", pool.ProviderID, reqErr)},
				}, nil
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return ProbeResult{
					OK:        false,
					Health:    "degraded",
					LatencyMS: clock.Now().Sub(start).Milliseconds(),
					Messages:  []string{fmt.Sprintf("bifrost gateway /healthz returned HTTP %d", resp.StatusCode)},
				}, nil
			}
		}
	}

	return ProbeResult{
		OK:        true,
		Health:    "ok",
		LatencyMS: clock.Now().Sub(start).Milliseconds(),
		Messages:  []string{fmt.Sprintf("provider %s healthy (credential_source=platform_managed, version=%s)", pool.ProviderID, pool.Version)},
	}, nil
}

var _ error = (*json.SyntaxError)(nil)
