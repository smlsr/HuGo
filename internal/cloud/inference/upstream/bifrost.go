// Package upstream implements ports.InferenceUpstream over Bifrost and manages
// per-account envelope-encrypted virtual keys stored in virtual_keys.
package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultBifrostURL is the default private-network Bifrost endpoint
	// (docs/spec/CONFIG-KEYS.md: inference.bifrost_url).
	DefaultBifrostURL = "http://hugo-bifrost:8080"

	// DefaultVKHeader is the verified Bifrost v2.9.0 virtual-key header name
	// (docs/spec/CONFIG-KEYS.md: inference.vk_header, D-021).
	DefaultVKHeader = "x-bf-vk"

	// DefaultAdminUsername is the Bifrost governance HTTP Basic Auth username
	// configured in deploy/compose/bifrost/config.json and deploy/bifrost/config.tmpl.json.
	DefaultAdminUsername = "admin"

	// DefaultGovernanceVirtualKeysPath is Bifrost v2.9.0's virtual-key
	// governance collection endpoint.
	DefaultGovernanceVirtualKeysPath = "/api/governance/virtual-keys"

	// DefaultInferencePath is the OpenAI-compatible chat completions endpoint.
	DefaultInferencePath = "/v1/chat/completions"

	// DefaultBudgetResetPeriod is the default positive duration required by
	// Bifrost v2.9.0 governance budgets.
	DefaultBudgetResetPeriod = "1M"

	// DefaultAdminKeySecretRef is the default ports.Secrets reference for the
	// Bifrost governance admin password.
	DefaultAdminKeySecretRef = "env:BIFROST_ADMIN_KEY"

	microsPerUSD      = 1_000_000.0
	maxJSONPeekBytes  = 20 << 20 // 20 MiB cap for non-streaming usage peek
	maxGovBodyBytes   = 4 << 20  // 4 MiB cap for governance responses
	maxGovListPages   = 50       // safety cap on paginated governance list calls
	defaultAdminTime  = 10 * time.Second
	defaultDialTime   = 5 * time.Second
	defaultHeaderTime = 30 * time.Second
)

// SupportedProviders enumerates the first-class Bifrost upstream providers
// routed by HUGO Inference, including xAI (Grok) per CR-008 / D-050.
var SupportedProviders = []string{
	"openai",
	"anthropic",
	"google",
	"vertex",
	"xai",
}

// ParseUpstreamModel splits a canonical "<provider>/<model>" upstream model ID
// (for example "openai/fake-fast", "vertex/gemini-2.5-pro", or "xai/grok-4").
func ParseUpstreamModel(upstreamModel string) (provider, modelID string, ok bool) {
	trimmed := strings.TrimSpace(upstreamModel)
	provider, modelID, ok = strings.Cut(trimmed, "/")
	if !ok || provider == "" || modelID == "" {
		return "", "", false
	}
	return strings.ToLower(provider), modelID, true
}

// IsSupportedProvider reports whether provider is a recognized first-class
// Bifrost upstream provider.
func IsSupportedProvider(provider string) bool {
	return slices.Contains(SupportedProviders, strings.ToLower(strings.TrimSpace(provider)))
}

// Config configures a BifrostClient implementing ports.InferenceUpstream.
// Keep virtual-key headers and governance endpoints configurable so upgrades
// to newer Bifrost releases require only config changes.
type Config struct {
	BaseURL                   string
	VKHeader                  string
	AdminUsername             string
	AdminKey                  string
	AdminKeyRef               string
	Secrets                   ports.Secrets
	GovernanceVirtualKeysPath string
	DefaultBudgetResetPeriod  string
	HTTPClient                *http.Client
	AdminHTTPClient           *http.Client
	Logger                    *slog.Logger
	Clock                     ports.Clock
	ServiceName               string
}

// BifrostClient implements ports.InferenceUpstream over Bifrost's OpenAI-compatible
// inference endpoints and /api/governance/virtual-keys management API.
type BifrostClient struct {
	baseURL         *url.URL
	vkHeader        string
	adminUsername   string
	adminKey        string
	adminKeyRef     string
	secrets         ports.Secrets
	govVKPath       string
	defaultReset    string
	httpClient      *http.Client
	adminHTTPClient *http.Client
	logger          *slog.Logger
	clock           ports.Clock
	serviceName     string
}

var (
	_ ports.InferenceUpstream = (*BifrostClient)(nil)
	_ VirtualKeyRevoker       = (*BifrostClient)(nil)
	_ VirtualKeyLister        = (*BifrostClient)(nil)
)

// NewBifrostClient constructs a validated BifrostClient.
func NewBifrostClient(cfg Config) (*BifrostClient, error) {
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		rawBase = DefaultBifrostURL
	}
	parsed, err := url.Parse(rawBase)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("%w: invalid bifrost base url", ports.ErrInvalidInput)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w: bifrost base url must not embed credentials", ports.ErrInvalidInput)
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawQuery = ""
	parsed.Fragment = ""

	vkHeader := strings.TrimSpace(cfg.VKHeader)
	if vkHeader == "" {
		vkHeader = DefaultVKHeader
	}
	adminUser := strings.TrimSpace(cfg.AdminUsername)
	if adminUser == "" {
		adminUser = DefaultAdminUsername
	}
	govPath := strings.TrimSpace(cfg.GovernanceVirtualKeysPath)
	if govPath == "" {
		govPath = DefaultGovernanceVirtualKeysPath
	}
	if !strings.HasPrefix(govPath, "/") {
		govPath = "/" + govPath
	}
	govPath = strings.TrimRight(govPath, "/")

	defaultReset := strings.TrimSpace(cfg.DefaultBudgetResetPeriod)
	if defaultReset == "" {
		defaultReset = DefaultBudgetResetPeriod
	}

	adminKeyRef := strings.TrimSpace(cfg.AdminKeyRef)
	if adminKeyRef == "" {
		adminKeyRef = DefaultAdminKeySecretRef
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = defaultInferenceHTTPClient()
	}
	adminClient := cfg.AdminHTTPClient
	if adminClient == nil {
		if cfg.HTTPClient != nil {
			adminClient = cfg.HTTPClient
		} else {
			adminClient = defaultAdminHTTPClient()
		}
	}

	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	svc := strings.TrimSpace(cfg.ServiceName)
	if svc == "" {
		svc = "hugo-cloud-api"
	}

	return &BifrostClient{
		baseURL:         parsed,
		vkHeader:        vkHeader,
		adminUsername:   adminUser,
		adminKey:        cfg.AdminKey,
		adminKeyRef:     adminKeyRef,
		secrets:         cfg.Secrets,
		govVKPath:       govPath,
		defaultReset:    defaultReset,
		httpClient:      httpClient,
		adminHTTPClient: adminClient,
		logger:          log,
		clock:           clk,
		serviceName:     svc,
	}, nil
}

func defaultInferenceHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = defaultHeaderTime
	tr.TLSHandshakeTimeout = defaultDialTime
	// No total Timeout on the streaming inference client so long SSE streams
	// complete cleanly under the caller's request context.
	return &http.Client{Transport: tr}
}

func defaultAdminHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = defaultAdminTime
	tr.TLSHandshakeTimeout = defaultDialTime
	return &http.Client{
		Transport: tr,
		Timeout:   defaultAdminTime,
	}
}

// VKHeader returns the configured Bifrost virtual-key HTTP header name.
func (c *BifrostClient) VKHeader() string { return c.vkHeader }

// Do forwards req to Bifrost with the account's virtual key in the configured
// header. Transport failures and 502/503/504 responses return
// ports.ErrUpstreamUnavailable so the inference proxy releases reservations
// and replies 502 upstream_unavailable.
func (c *BifrostClient) Do(ctx context.Context, req ports.InferenceRequest) (ports.InferenceResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.InferenceResponse{}, err
	}
	if strings.TrimSpace(req.VirtualKey) == "" {
		return ports.InferenceResponse{}, fmt.Errorf("%w: missing virtual key", ports.ErrInvalidInput)
	}

	targetPath, err := sanitizeInferencePath(req.Path)
	if err != nil {
		return ports.InferenceResponse{}, err
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodPost
	}

	targetURL := c.endpointURL(targetPath)
	var bodyReader io.Reader
	if len(req.Body) > 0 {
		bodyReader = bytes.NewReader(req.Body)
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return ports.InferenceResponse{}, fmt.Errorf("%w: build upstream request", ports.ErrInvalidInput)
	}

	copySafeInferenceHeaders(httpReq.Header, req.Headers, c.vkHeader)
	if len(req.Body) > 0 && httpReq.Header.Get("Content-Type") == "" {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	httpReq.Header.Set(c.vkHeader, req.VirtualKey)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return ports.InferenceResponse{}, ctx.Err()
		}
		c.logEvent(ctx, slog.LevelWarn, req.AccountID, "", req.Headers.Get("X-Hugo-Run"), "upstream_unavailable")
		return ports.InferenceResponse{}, fmt.Errorf("bifrost: upstream request failed: %w", ports.ErrUpstreamUnavailable)
	}

	if isUpstreamUnavailableStatus(resp.StatusCode) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		c.logEvent(ctx, slog.LevelWarn, req.AccountID, "", req.Headers.Get("X-Hugo-Run"), "upstream_unavailable")
		return ports.InferenceResponse{}, fmt.Errorf("bifrost: upstream status %d: %w", resp.StatusCode, ports.ErrUpstreamUnavailable)
	}

	upID := extractUpstreamRequestID(resp.Header)
	isSSE := req.Stream || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")

	if isSSE {
		c.logEvent(ctx, slog.LevelInfo, req.AccountID, "", req.Headers.Get("X-Hugo-Run"), "forwarded_stream")
		return ports.InferenceResponse{
			StatusCode:        resp.StatusCode,
			Headers:           resp.Header.Clone(),
			Body:              resp.Body,
			UpstreamRequestID: upID,
		}, nil
	}

	// Non-streaming response: peek JSON usage and request id while returning the
	// exact raw bytes to the caller without losing any payload fields.
	var usage *ports.InferenceUsage
	body := resp.Body
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxJSONPeekBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			if ctx.Err() != nil {
				return ports.InferenceResponse{}, ctx.Err()
			}
			c.logEvent(ctx, slog.LevelWarn, req.AccountID, "", req.Headers.Get("X-Hugo-Run"), "upstream_unavailable")
			return ports.InferenceResponse{}, fmt.Errorf("bifrost: read upstream response failed: %w", ports.ErrUpstreamUnavailable)
		}
		if len(raw) > maxJSONPeekBytes {
			c.logEvent(ctx, slog.LevelWarn, req.AccountID, "", req.Headers.Get("X-Hugo-Run"), "upstream_unavailable")
			return ports.InferenceResponse{}, fmt.Errorf("bifrost: upstream response exceeded size limit: %w", ports.ErrUpstreamUnavailable)
		}
		bodyID, parsedUsage := parseJSONUsageAndID(raw)
		if upID == "" {
			upID = bodyID
		}
		usage = parsedUsage
		body = io.NopCloser(bytes.NewReader(raw))
	}

	c.logEvent(ctx, slog.LevelInfo, req.AccountID, "", req.Headers.Get("X-Hugo-Run"), "forwarded")
	return ports.InferenceResponse{
		StatusCode:        resp.StatusCode,
		Headers:           resp.Header.Clone(),
		Body:              body,
		UpstreamRequestID: upID,
		Usage:             usage,
	}, nil
}

// CreateVirtualKey provisions a per-account virtual key through Bifrost's
// governance API (/api/governance/virtual-keys). On HTTP 409 (duplicate key
// name from an idempotent retry), it resolves and returns the existing active
// virtual key matching the requested name.
func (c *BifrostClient) CreateVirtualKey(ctx context.Context, req ports.VirtualKeyCreateRequest) (ports.VirtualKey, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.VirtualKey{}, err
	}
	acctID := strings.TrimSpace(req.AccountID)
	if acctID == "" {
		return ports.VirtualKey{}, fmt.Errorf("%w: account_id is required", ports.ErrInvalidInput)
	}
	if req.BudgetMicros < 0 {
		return ports.VirtualKey{}, fmt.Errorf("%w: budget_micros must be >= 0", ports.ErrInvalidInput)
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = defaultVirtualKeyName(acctID)
	}

	payload := bifrostCreateVKPayload{
		Name:              name,
		Description:       "HUGO account virtual key",
		IsActive:          true,
		AllowAllProviders: len(req.AllowedModels) == 0,
	}
	if len(req.AllowedModels) > 0 {
		configs, cfgErr := buildProviderConfigs(req.AllowedModels)
		if cfgErr != nil {
			return ports.VirtualKey{}, cfgErr
		}
		payload.ProviderConfigs = configs
	}
	if req.BudgetMicros > 0 {
		reset := strings.TrimSpace(req.BudgetResetPeriod)
		if reset == "" {
			reset = c.defaultReset
		}
		payload.Budgets = []bifrostBudgetSpec{
			{
				MaxLimit:      microsToUSD(req.BudgetMicros),
				ResetDuration: reset,
			},
		}
	}

	rawBody, err := json.Marshal(payload)
	if err != nil {
		return ports.VirtualKey{}, fmt.Errorf("bifrost: encode create virtual key payload: %w", err)
	}

	extraHeaders := make(http.Header)
	if key := strings.TrimSpace(req.IdempotencyKey); key != "" {
		extraHeaders.Set("Idempotency-Key", key)
	}

	status, respBody, err := c.doGovernanceJSON(ctx, http.MethodPost, c.govVKPath, rawBody, extraHeaders)
	if err != nil {
		return ports.VirtualKey{}, err
	}

	if status == http.StatusConflict {
		existing, lookupErr := c.findVirtualKeyByName(ctx, name, acctID)
		if lookupErr != nil {
			return ports.VirtualKey{}, lookupErr
		}
		c.logEvent(ctx, slog.LevelInfo, acctID, "", "", "vk_reused_on_conflict")
		return existing, nil
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return ports.VirtualKey{}, mapGovernanceStatus(status, "create virtual key")
	}

	vk, err := decodeVirtualKeyResponse(respBody, acctID, req.BudgetMicros, c.clock.Now().UTC())
	if err != nil {
		return ports.VirtualKey{}, err
	}
	c.logEvent(ctx, slog.LevelInfo, acctID, "", "", "vk_created")
	return vk, nil
}

// SetBudget updates the hard budget cap on an existing Bifrost virtual key via
// PUT /api/governance/virtual-keys/{id}.
func (c *BifrostClient) SetBudget(ctx context.Context, req ports.VirtualKeyBudgetRequest) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	keyID := strings.TrimSpace(req.KeyID)
	if keyID == "" {
		return fmt.Errorf("%w: key_id is required", ports.ErrInvalidInput)
	}
	if req.BudgetMicros <= 0 {
		return fmt.Errorf("%w: budget_micros must be > 0", ports.ErrInvalidInput)
	}

	reset := strings.TrimSpace(req.ResetPeriod)
	if reset == "" {
		reset = c.defaultReset
	}
	payload := bifrostUpdateVKPayload{
		Budgets: []bifrostBudgetSpec{
			{
				MaxLimit:      microsToUSD(req.BudgetMicros),
				ResetDuration: reset,
			},
		},
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("bifrost: encode budget update payload: %w", err)
	}

	endpoint := c.govVKPath + "/" + url.PathEscape(keyID)
	status, _, err := c.doGovernanceJSON(ctx, http.MethodPut, endpoint, rawBody, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return mapGovernanceStatus(status, "set virtual key budget")
	}
	c.logEvent(ctx, slog.LevelInfo, req.AccountID, "", "", "vk_budget_updated")
	return nil
}

// RevokeVirtualKey deactivates an existing Bifrost virtual key during rotation.
// Missing keys (404) are treated as already revoked for idempotency.
func (c *BifrostClient) RevokeVirtualKey(ctx context.Context, accountID, keyID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	keyID = strings.TrimSpace(keyID)
	if keyID == "" {
		return fmt.Errorf("%w: key_id is required", ports.ErrInvalidInput)
	}
	isActive := false
	rawBody, err := json.Marshal(bifrostUpdateVKPayload{IsActive: &isActive})
	if err != nil {
		return fmt.Errorf("bifrost: encode revoke payload: %w", err)
	}
	endpoint := c.govVKPath + "/" + url.PathEscape(keyID)
	status, _, err := c.doGovernanceJSON(ctx, http.MethodPut, endpoint, rawBody, nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return nil
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return mapGovernanceStatus(status, "revoke virtual key")
	}
	c.logEvent(ctx, slog.LevelInfo, accountID, "", "", "vk_revoked")
	return nil
}

// ListVirtualKeys returns all virtual keys currently registered in Bifrost's
// governance store via GET /api/governance/virtual-keys (which always answers
// HTTP 200 without emitting 401/404 governance warnings). When Bifrost returns
// a paginated response (total_count > len and limit > 0), subsequent pages are
// fetched deterministically up to maxGovListPages.
func (c *BifrostClient) ListVirtualKeys(ctx context.Context) ([]LiveVirtualKey, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	now := c.clock.Now().UTC()
	var (
		all        []LiveVirtualKey
		seenID     = make(map[string]struct{})
		offset     = 0
		limit      = 0
		totalCount = 0
	)
	for page := 0; page < maxGovListPages; page++ {
		rawQuery := ""
		if page > 0 && limit > 0 {
			q := url.Values{}
			q.Set("limit", fmt.Sprintf("%d", limit))
			q.Set("offset", fmt.Sprintf("%d", offset))
			rawQuery = q.Encode()
		}
		status, respBody, err := c.doGovernanceJSONQuery(ctx, http.MethodGet, c.govVKPath, rawQuery, nil, nil)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, mapGovernanceStatus(status, "list virtual keys")
		}

		var list bifrostListVKResponse
		if err := json.Unmarshal(respBody, &list); err != nil {
			return nil, fmt.Errorf("bifrost: decode virtual keys list: %w", ports.ErrUpstreamUnavailable)
		}
		if list.TotalCount > totalCount {
			totalCount = list.TotalCount
		}
		added := 0
		for _, item := range list.VirtualKeys {
			if item.ID != "" {
				if _, dup := seenID[item.ID]; dup {
					continue
				}
				seenID[item.ID] = struct{}{}
			}
			all = append(all, toLiveVirtualKey(item, now))
			added++
		}
		if totalCount <= 0 || len(all) >= totalCount {
			return all, nil
		}
		if added == 0 || len(list.VirtualKeys) == 0 || list.Limit <= 0 {
			break
		}
		limit = list.Limit
		offset += len(list.VirtualKeys)
	}
	if totalCount > 0 && len(all) < totalCount {
		return nil, fmt.Errorf("bifrost: incomplete virtual keys list (%d of %d): %w", len(all), totalCount, ports.ErrUpstreamUnavailable)
	}
	return all, nil
}

func (c *BifrostClient) findVirtualKeyByName(ctx context.Context, name, accountID string) (ports.VirtualKey, error) {
	liveKeys, err := c.ListVirtualKeys(ctx)
	if err != nil {
		return ports.VirtualKey{}, err
	}
	for _, item := range liveKeys {
		if item.Name == name && item.IsActive && item.ID != "" && item.Secret != "" {
			return ports.VirtualKey{
				ID:           item.ID,
				AccountID:    accountID,
				Secret:       item.Secret,
				BudgetMicros: item.BudgetMicros,
				CreatedAt:    item.CreatedAt,
			}, nil
		}
	}
	return ports.VirtualKey{}, ports.ErrConflict
}

func (c *BifrostClient) doGovernanceJSON(
	ctx context.Context,
	method string,
	endpointPath string,
	body []byte,
	extraHeaders http.Header,
) (int, []byte, error) {
	return c.doGovernanceJSONQuery(ctx, method, endpointPath, "", body, extraHeaders)
}

func (c *BifrostClient) doGovernanceJSONQuery(
	ctx context.Context,
	method string,
	endpointPath string,
	rawQuery string,
	body []byte,
	extraHeaders http.Header,
) (int, []byte, error) {
	adminKey, err := c.resolveAdminKey(ctx)
	if err != nil {
		return 0, nil, err
	}

	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpointURLWithQuery(endpointPath, rawQuery), bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: build governance request", ports.ErrInvalidInput)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, vals := range extraHeaders {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Authorization", basicAuthHeader(c.adminUsername, adminKey))

	resp, err := c.adminHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		return 0, nil, fmt.Errorf("bifrost: governance request failed: %w", ports.ErrUpstreamUnavailable)
	}
	defer resp.Body.Close()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxGovBodyBytes))
	if readErr != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		return 0, nil, fmt.Errorf("bifrost: read governance response failed: %w", ports.ErrUpstreamUnavailable)
	}
	if isUpstreamUnavailableStatus(resp.StatusCode) {
		return resp.StatusCode, nil, fmt.Errorf("bifrost: governance status %d: %w", resp.StatusCode, ports.ErrUpstreamUnavailable)
	}
	return resp.StatusCode, raw, nil
}

func (c *BifrostClient) resolveAdminKey(ctx context.Context) (string, error) {
	if c.adminKey != "" {
		if strings.HasPrefix(c.adminKey, "__GENERATE") {
			return "", fmt.Errorf("bifrost: admin key placeholder not replaced: %w", ports.ErrUpstreamUnavailable)
		}
		return c.adminKey, nil
	}
	if c.secrets == nil {
		return "", fmt.Errorf("bifrost: admin key not configured: %w", ports.ErrUpstreamUnavailable)
	}
	val, err := c.secrets.Get(ctx, c.adminKeyRef)
	trimmed := strings.TrimSpace(val)
	if err == nil && trimmed != "" {
		if strings.HasPrefix(trimmed, "__GENERATE") {
			return "", fmt.Errorf("bifrost: admin key unavailable: %w", ports.ErrUpstreamUnavailable)
		}
		const gsmPrefix = string(ports.SecretSchemeGSM) + ":"
		if len(trimmed) >= len(gsmPrefix) && strings.EqualFold(trimmed[:len(gsmPrefix)], gsmPrefix) {
			gsmRef := gsmPrefix + strings.TrimSpace(trimmed[len(gsmPrefix):])
			resolved, gsmErr := c.secrets.Get(ctx, gsmRef)
			gsmTrimmed := strings.TrimSpace(resolved)
			if gsmErr != nil || gsmTrimmed == "" || strings.HasPrefix(gsmTrimmed, "__GENERATE") {
				return "", fmt.Errorf("bifrost: admin key unavailable: %w", ports.ErrUpstreamUnavailable)
			}
			return gsmTrimmed, nil
		}
		return trimmed, nil
	}
	if c.adminKeyRef == DefaultAdminKeySecretRef {
		if resolved, gsmErr := c.secrets.Get(ctx, string(ports.SecretSchemeGSM)+":BIFROST_ADMIN_KEY"); gsmErr == nil {
			if gsmTrimmed := strings.TrimSpace(resolved); gsmTrimmed != "" && !strings.HasPrefix(gsmTrimmed, "__GENERATE") {
				return gsmTrimmed, nil
			}
		}
	}
	return "", fmt.Errorf("bifrost: admin key unavailable: %w", ports.ErrUpstreamUnavailable)
}

func (c *BifrostClient) endpointURL(relPath string) string {
	return c.endpointURLWithQuery(relPath, "")
}

func (c *BifrostClient) endpointURLWithQuery(relPath, rawQuery string) string {
	u := *c.baseURL
	u.Path = c.baseURL.Path + relPath
	u.RawQuery = rawQuery
	return u.String()
}

func (c *BifrostClient) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string) {
	if c.logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("service", c.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("account_id", accountID),
		slog.String("outcome", outcome),
	}
	if botID != "" {
		attrs = append(attrs, slog.String("bot_id", botID))
	}
	if runID != "" {
		attrs = append(attrs, slog.String("run_id", runID))
	}
	c.logger.LogAttrs(ctx, level, "infer.infer_bifrost", attrs...)
}

func sanitizeInferencePath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultInferencePath, nil
	}
	if strings.Contains(trimmed, "://") || strings.HasPrefix(trimmed, "//") || strings.ContainsAny(trimmed, `?#\`) {
		return "", fmt.Errorf("%w: invalid inference path", ports.ErrInvalidInput)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f {
			return "", fmt.Errorf("%w: invalid inference path", ports.ErrInvalidInput)
		}
	}
	if !strings.HasPrefix(trimmed, "/") {
		trimmed = "/" + trimmed
	}
	cleaned := path.Clean(trimmed)
	if !strings.HasPrefix(cleaned, "/v1/") {
		return "", fmt.Errorf("%w: inference path must target /v1/*", ports.ErrInvalidInput)
	}
	return cleaned, nil
}

func copySafeInferenceHeaders(dst, src http.Header, vkHeader string) {
	if src == nil {
		return
	}
	for k, vals := range src {
		canon := http.CanonicalHeaderKey(k)
		if strings.EqualFold(k, vkHeader) {
			continue
		}
		switch canon {
		case "Authorization", "Cookie", "Set-Cookie", "Host", "Content-Length",
			"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
			"Te", "Trailer", "Transfer-Encoding", "Upgrade":
			continue
		}
		for _, v := range vals {
			dst.Add(canon, v)
		}
	}
}

func isUpstreamUnavailableStatus(status int) bool {
	return status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable ||
		status == http.StatusGatewayTimeout
}

func mapGovernanceStatus(status int, op string) error {
	switch status {
	case http.StatusNotFound:
		return ports.ErrNotFound
	case http.StatusConflict:
		return ports.ErrConflict
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return fmt.Errorf("%w: bifrost rejected %s (status %d)", ports.ErrInvalidInput, op, status)
	default:
		return fmt.Errorf("bifrost: %s failed (status %d): %w", op, status, ports.ErrUpstreamUnavailable)
	}
}

func extractUpstreamRequestID(h http.Header) string {
	if h == nil {
		return ""
	}
	for _, key := range []string{"X-Bifrost-Request-Id", "X-Request-Id", "Openai-Request-Id"} {
		if v := strings.TrimSpace(h.Get(key)); v != "" {
			return v
		}
	}
	return ""
}

func parseJSONUsageAndID(raw []byte) (string, *ports.InferenceUsage) {
	var envelope struct {
		ID    string `json:"id"`
		Usage *struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
			InputTokens      int64 `json:"input_tokens"`
			OutputTokens     int64 `json:"output_tokens"`
			TotalTokens      int64 `json:"total_tokens"`
			CostMicros       int64 `json:"cost_micros"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return "", nil
	}
	if envelope.Usage == nil {
		return envelope.ID, nil
	}
	inTok := envelope.Usage.PromptTokens
	if inTok == 0 {
		inTok = envelope.Usage.InputTokens
	}
	outTok := envelope.Usage.CompletionTokens
	if outTok == 0 {
		outTok = envelope.Usage.OutputTokens
	}
	totTok := envelope.Usage.TotalTokens
	if totTok == 0 && (inTok > 0 || outTok > 0) {
		totTok = inTok + outTok
	}
	return envelope.ID, &ports.InferenceUsage{
		InputTokens:  inTok,
		OutputTokens: outTok,
		TotalTokens:  totTok,
		CostMicros:   envelope.Usage.CostMicros,
	}
}

func basicAuthHeader(username, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+password))
}

func defaultVirtualKeyName(accountID string) string {
	return "hugo-acct-" + accountID
}

func microsToUSD(micros int64) float64 {
	return float64(micros) / microsPerUSD
}

func usdToMicros(usd float64) int64 {
	if usd <= 0 {
		return 0
	}
	return int64(usd*microsPerUSD + 0.5)
}

func buildProviderConfigs(allowedModels []string) ([]bifrostProviderConfig, error) {
	byProvider := make(map[string][]string)
	var order []string
	for _, entry := range allowedModels {
		provider, model, ok := ParseUpstreamModel(entry)
		if !ok {
			return nil, fmt.Errorf("%w: allowed model must use <provider>/<model> format", ports.ErrInvalidInput)
		}
		if _, exists := byProvider[provider]; !exists {
			order = append(order, provider)
		}
		if !slices.Contains(byProvider[provider], model) {
			byProvider[provider] = append(byProvider[provider], model)
		}
	}
	out := make([]bifrostProviderConfig, 0, len(order))
	for _, provider := range order {
		out = append(out, bifrostProviderConfig{
			Provider:      provider,
			AllowedModels: byProvider[provider],
			Weight:        1.0,
		})
	}
	return out, nil
}

func decodeVirtualKeyResponse(raw []byte, accountID string, requestedBudget int64, fallbackNow time.Time) (ports.VirtualKey, error) {
	var wrapped struct {
		VirtualKey *bifrostVKObject `json:"virtual_key"`
		ID         string           `json:"id"`
		Name       string           `json:"name"`
		Value      string           `json:"value"`
		IsActive   bool             `json:"is_active"`
		Budgets    []bifrostBudget  `json:"budgets"`
		CreatedAt  string           `json:"created_at"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return ports.VirtualKey{}, fmt.Errorf("bifrost: decode virtual key response: %w", ports.ErrUpstreamUnavailable)
	}
	var obj bifrostVKObject
	if wrapped.VirtualKey != nil {
		obj = *wrapped.VirtualKey
	} else {
		obj = bifrostVKObject{
			ID:        wrapped.ID,
			Name:      wrapped.Name,
			Value:     wrapped.Value,
			IsActive:  wrapped.IsActive,
			Budgets:   wrapped.Budgets,
			CreatedAt: wrapped.CreatedAt,
		}
	}
	if strings.TrimSpace(obj.ID) == "" || strings.TrimSpace(obj.Value) == "" {
		return ports.VirtualKey{}, fmt.Errorf("bifrost: governance response missing virtual key id or value: %w", ports.ErrUpstreamUnavailable)
	}
	return toPortsVirtualKey(obj, accountID, requestedBudget, fallbackNow), nil
}

func toLiveVirtualKey(obj bifrostVKObject, fallbackNow time.Time) LiveVirtualKey {
	createdAt := fallbackNow.UTC()
	if obj.CreatedAt != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, obj.CreatedAt); err == nil {
			createdAt = parsed.UTC()
		}
	}
	var budgetMicros int64
	if len(obj.Budgets) > 0 && obj.Budgets[0].MaxLimit > 0 {
		budgetMicros = usdToMicros(obj.Budgets[0].MaxLimit)
	}
	return LiveVirtualKey{
		ID:           strings.TrimSpace(obj.ID),
		Name:         strings.TrimSpace(obj.Name),
		Secret:       strings.TrimSpace(obj.Value),
		IsActive:     obj.IsActive,
		BudgetMicros: budgetMicros,
		CreatedAt:    createdAt,
	}
}

func toPortsVirtualKey(obj bifrostVKObject, accountID string, fallbackBudget int64, fallbackNow time.Time) ports.VirtualKey {
	createdAt := fallbackNow.UTC()
	if obj.CreatedAt != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, obj.CreatedAt); err == nil {
			createdAt = parsed.UTC()
		}
	}
	budgetMicros := fallbackBudget
	if len(obj.Budgets) > 0 && obj.Budgets[0].MaxLimit > 0 {
		budgetMicros = usdToMicros(obj.Budgets[0].MaxLimit)
	}
	return ports.VirtualKey{
		ID:           obj.ID,
		AccountID:    accountID,
		Secret:       obj.Value,
		BudgetMicros: budgetMicros,
		CreatedAt:    createdAt,
	}
}

// Bifrost v2.9.0 governance API wire types (empirically verified against maximhq/bifrost:v2.9.0).
type bifrostCreateVKPayload struct {
	Name              string                  `json:"name"`
	Description       string                  `json:"description,omitempty"`
	IsActive          bool                    `json:"is_active"`
	AllowAllProviders bool                    `json:"allow_all_providers"`
	ProviderConfigs   []bifrostProviderConfig `json:"provider_configs,omitempty"`
	Budgets           []bifrostBudgetSpec     `json:"budgets,omitempty"`
}

type bifrostUpdateVKPayload struct {
	IsActive *bool               `json:"is_active,omitempty"`
	Budgets  []bifrostBudgetSpec `json:"budgets,omitempty"`
}

type bifrostProviderConfig struct {
	Provider      string   `json:"provider"`
	AllowedModels []string `json:"allowed_models,omitempty"`
	Weight        float64  `json:"weight,omitempty"`
}

type bifrostBudgetSpec struct {
	MaxLimit      float64 `json:"max_limit"`
	ResetDuration string  `json:"reset_duration"`
}

type bifrostBudget struct {
	ID            string  `json:"id"`
	MaxLimit      float64 `json:"max_limit"`
	ResetDuration string  `json:"reset_duration"`
}

type bifrostVKObject struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Value     string          `json:"value"`
	IsActive  bool            `json:"is_active"`
	Budgets   []bifrostBudget `json:"budgets"`
	CreatedAt string          `json:"created_at"`
}

type bifrostListVKResponse struct {
	VirtualKeys []bifrostVKObject `json:"virtual_keys"`
	Count       int               `json:"count,omitempty"`
	TotalCount  int               `json:"total_count,omitempty"`
	Limit       int               `json:"limit,omitempty"`
	Offset      int               `json:"offset,omitempty"`
}
