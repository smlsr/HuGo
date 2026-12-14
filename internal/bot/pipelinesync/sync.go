// Package pipelinesync automatically polls hugo-cloud's versioned Platform
// Pipeline & Prompts endpoint (`GET /api/v1/runtime/pipeline-prompts/latest`)
// so every companion and hugod bot server node always holds the latest verified
// pipeline config and multi-stage prompts (CR-035).
package pipelinesync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/store/pipelineprompts"
)

const (
	// CacheFilename is the local verified release snapshot persisted under hugod's DataDir.
	CacheFilename = "pipeline-prompts.json"

	// DefaultPollInterval bounds background sync cadence when the server does not specify one.
	DefaultPollInterval = 60 * time.Second
	minPollInterval     = 15 * time.Second
	maxResponseBytes    = 2 << 20 // 2 MiB
)

// Client fetches, verifies (SHA-256), caches in memory, and atomically persists
// the latest platform pipeline & prompts release for hugod and companions.
type Client struct {
	baseURL    string
	tokenFn    func() string
	cachePath  string
	httpClient *http.Client
	logger     *slog.Logger

	mu      sync.RWMutex
	current *pipelineprompts.Release
	etag    string
}

// Config configures a pipelinesync.Client.
type Config struct {
	BaseURL    string
	TokenFn    func() string
	DataDir    string
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// NewClient creates a Client and loads any previously cached verified release
// from `<DataDir>/pipeline-prompts.json`.
func NewClient(cfg Config) *Client {
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	cachePath := ""
	if strings.TrimSpace(cfg.DataDir) != "" {
		cachePath = filepath.Join(strings.TrimSpace(cfg.DataDir), CacheFilename)
	}
	c := &Client{
		baseURL:    strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		tokenFn:    cfg.TokenFn,
		cachePath:  cachePath,
		httpClient: hc,
		logger:     logger,
	}
	c.loadFromDisk()
	return c
}

// Current returns the latest verified cached release, or false when none has
// been synced yet.
func (c *Client) Current() (pipelineprompts.Release, bool) {
	if c == nil {
		return pipelineprompts.Release{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.current == nil {
		return pipelineprompts.Release{}, false
	}
	cp := *c.current
	cp.Stages = append([]pipelineprompts.Stage(nil), c.current.Stages...)
	return cp, true
}

// RenderStage interpolates the cached stage prompt identified by stageKey using
// human-readable identity variables (preferring bot display_name over raw IDs
// and guaranteeing zero `<no value>` or unresolved `{{...}}` placeholders).
func (c *Client) RenderStage(stageKey string, vars pipelineprompts.RenderVars) (string, bool) {
	rel, ok := c.Current()
	if !ok {
		return "", false
	}
	want := strings.ToLower(strings.TrimSpace(stageKey))
	for _, st := range rel.Stages {
		if strings.ToLower(strings.TrimSpace(st.Key)) == want {
			if vars.StageName == "" {
				vars.StageName = st.Title
			}
			return pipelineprompts.RenderPrompt(st.SystemPrompt, vars), true
		}
	}
	return "", false
}

// SyncOnce polls `GET /api/v1/runtime/pipeline-prompts/latest` with
// `since_version` and `If-None-Match`. It returns `(release, updated, err)`.
// On HTTP 304 Not Modified, `updated` is false and the cached release is returned.
func (c *Client) SyncOnce(ctx context.Context) (pipelineprompts.Release, bool, error) {
	if c == nil || c.baseURL == "" {
		return pipelineprompts.Release{}, false, errors.New("pipelinesync: base URL not configured")
	}

	c.mu.RLock()
	var sinceVer int64
	if c.current != nil {
		sinceVer = c.current.Version
	}
	etag := c.etag
	c.mu.RUnlock()

	endpoint := c.baseURL + "/api/v1/runtime/pipeline-prompts/latest"
	if sinceVer > 0 {
		endpoint += "?since_version=" + strconv.FormatInt(sinceVer, 10)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return pipelineprompts.Release{}, false, err
	}
	req.Header.Set("Accept", "application/json")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if c.tokenFn != nil {
		if tok := strings.TrimSpace(c.tokenFn()); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return pipelineprompts.Release{}, false, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotModified {
		cur, _ := c.Current()
		return cur, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return pipelineprompts.Release{}, false, fmt.Errorf("pipelinesync: unexpected status %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return pipelineprompts.Release{}, false, err
	}
	var rel pipelineprompts.Release
	if err := json.Unmarshal(raw, &rel); err != nil {
		return pipelineprompts.Release{}, false, fmt.Errorf("pipelinesync: decode release: %w", err)
	}
	if rel.Version < 1 {
		return pipelineprompts.Release{}, false, errors.New("pipelinesync: invalid release version")
	}
	stages, err := pipelineprompts.NormalizeAndValidateStages(rel.Stages)
	if err != nil {
		return pipelineprompts.Release{}, false, fmt.Errorf("pipelinesync: invalid stages: %w", err)
	}
	rel.Stages = stages
	expected := pipelineprompts.CanonicalSHA256(rel.PipelineConfig, rel.Stages)
	if !strings.EqualFold(strings.TrimSpace(rel.SHA256), expected) {
		return pipelineprompts.Release{}, false, fmt.Errorf("pipelinesync: sha256 mismatch (got %q, want %q)", rel.SHA256, expected)
	}

	newETag := strings.TrimSpace(resp.Header.Get("ETag"))
	if newETag == "" {
		newETag = pipelineprompts.ETag(rel)
	}

	c.mu.Lock()
	if c.current != nil && rel.Version < c.current.Version {
		cur := *c.current
		c.mu.Unlock()
		return cur, false, nil
	}
	c.current = &rel
	c.etag = newETag
	c.mu.Unlock()

	if err := c.persistToDisk(rel); err != nil {
		c.logger.Warn("pipelinesync: persist cache failed", slog.String("error", err.Error()))
	}
	return rel, true, nil
}

// Start launches a periodic background sync loop until ctx is canceled.
func (c *Client) Start(ctx context.Context) {
	if c == nil || c.baseURL == "" {
		return
	}
	go func() {
		interval := DefaultPollInterval
		if rel, _, err := c.SyncOnce(ctx); err == nil {
			if rel.Version > 0 && rel.PipelineConfig.SyncIntervalSeconds >= int(minPollInterval.Seconds()) {
				interval = time.Duration(rel.PipelineConfig.SyncIntervalSeconds) * time.Second
			}
		} else if cur, ok := c.Current(); ok && cur.PipelineConfig.SyncIntervalSeconds >= int(minPollInterval.Seconds()) {
			interval = time.Duration(cur.PipelineConfig.SyncIntervalSeconds) * time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				rel, updated, err := c.SyncOnce(ctx)
				if err != nil {
					continue
				}
				if (updated || rel.Version > 0) && rel.PipelineConfig.SyncIntervalSeconds >= int(minPollInterval.Seconds()) {
					next := time.Duration(rel.PipelineConfig.SyncIntervalSeconds) * time.Second
					if next != interval {
						interval = next
						ticker.Reset(interval)
					}
				}
			}
		}
	}()
}

func (c *Client) loadFromDisk() {
	if c.cachePath == "" {
		return
	}
	raw, err := os.ReadFile(c.cachePath)
	if err != nil {
		return
	}
	var rel pipelineprompts.Release
	if err := json.Unmarshal(raw, &rel); err != nil || rel.Version < 1 {
		return
	}
	stages, err := pipelineprompts.NormalizeAndValidateStages(rel.Stages)
	if err != nil {
		return
	}
	rel.Stages = stages
	if !strings.EqualFold(strings.TrimSpace(rel.SHA256), pipelineprompts.CanonicalSHA256(rel.PipelineConfig, rel.Stages)) {
		return
	}
	c.current = &rel
	c.etag = pipelineprompts.ETag(rel)
}

var (
	defaultClientMu sync.RWMutex
	defaultClient   *Client
)

// DefaultClient returns the active hugod Pipeline & Prompts sync client
// registered by Wire, or nil when running offline without cloud sync.
func DefaultClient() *Client {
	defaultClientMu.RLock()
	defer defaultClientMu.RUnlock()
	return defaultClient
}

// SetDefaultClient installs or clears the process-wide hugod sync client.
func SetDefaultClient(c *Client) {
	defaultClientMu.Lock()
	defaultClient = c
	defaultClientMu.Unlock()
}

func (c *Client) persistToDisk(rel pipelineprompts.Release) error {
	if c.cachePath == "" {
		return nil
	}
	dir := filepath.Dir(c.cachePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(rel, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".pipeline-prompts-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, c.cachePath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// Wire registers the versioned Pipeline & Prompts auto-sync client onto hugod
// when a cloud API base URL and bearer token are present in the environment.
func Wire(a *app.App) error {
	if a == nil {
		return nil
	}
	baseURL := strings.TrimSpace(os.Getenv("HUGO_CLOUD_URL"))
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("HUGO_CLOUD_API_URL"))
	}
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("HUGO_API_BASE_URL"))
	}
	token := strings.TrimSpace(os.Getenv("HUGO_DEVICE_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("HUGO_API_TOKEN"))
	}
	if baseURL == "" || token == "" {
		return nil
	}
	client := NewClient(Config{
		BaseURL: baseURL,
		TokenFn: func() string { return token },
		DataDir: a.Config.DataDir,
		Logger:  a.Logger,
	})
	SetDefaultClient(client)
	ctx, cancel := context.WithCancel(context.Background())
	client.Start(ctx)
	a.AddCloseHook(func(context.Context) error {
		cancel()
		defaultClientMu.Lock()
		if defaultClient == client {
			defaultClient = nil
		}
		defaultClientMu.Unlock()
		return nil
	})
	return nil
}
