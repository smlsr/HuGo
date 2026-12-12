package selection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/engine/hugoinference"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// ErrUnavailable indicates that a required cloud or local selection dependency
// (such as hugo-cloud connectivity, ENG-CATALOG registry, or local run loop)
// is currently unavailable.
var ErrUnavailable = errors.New("selection: dependency unavailable")

const (
	defaultCloudHTTPTimeout = 30 * time.Second
	maxCloudResponseBytes   = 4 << 20 // 4 MiB
	maxCloudErrorBytes      = 64 << 10
)

// CloudHTTPError represents a structured HTTP error response returned by
// hugo-cloud during F22 selection, staged execution, or eviction.
type CloudHTTPError struct {
	StatusCode int
	Code       string
	Detail     string
	Cause      error
}

func (e *CloudHTTPError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" && e.Detail != "" {
		return fmt.Sprintf("selection cloud http %d (%s): %s", e.StatusCode, e.Code, e.Detail)
	}
	if e.Code != "" {
		return fmt.Sprintf("selection cloud http %d (%s)", e.StatusCode, e.Code)
	}
	return fmt.Sprintf("selection cloud http %d", e.StatusCode)
}

func (e *CloudHTTPError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// CloudClientConfig configures the HTTP transport adapter used by hugod to talk
// to hugo-cloud's F22 selection, run execution, and stage eviction endpoints.
type CloudClientConfig struct {
	// BaseURL is hugo-cloud's origin URL (defaults to hugoinference.DefaultBaseURL).
	BaseURL string

	// Token is an optional static bearer token (never logged or included in errors).
	Token string

	// TokenProvider dynamically resolves a bearer token per request when non-nil.
	TokenProvider hugoinference.TokenFunc

	// HTTPClient overrides the HTTP client (defaults to a 30s timeout client).
	HTTPClient *http.Client
}

// CloudClient implements modelselect.ModelSelector, CloudRunExecutor, and
// StagedSelectionEvictor over HTTP against hugo-cloud.
type CloudClient struct {
	baseURL       string
	token         string
	tokenProvider hugoinference.TokenFunc
	httpClient    *http.Client
}

var (
	_ modelselect.ModelSelector = (*CloudClient)(nil)
	_ CloudRunExecutor          = (*CloudClient)(nil)
	_ StagedSelectionEvictor    = (*CloudClient)(nil)
)

// NewCloudClient constructs a validated CloudClient.
func NewCloudClient(cfg CloudClientConfig) (*CloudClient, error) {
	rawURL := strings.TrimSpace(cfg.BaseURL)
	if rawURL == "" {
		rawURL = hugoinference.DefaultBaseURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid cloud base URL", ports.ErrInvalidInput)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery = ""
	u.Fragment = ""

	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: defaultCloudHTTPTimeout}
	}

	return &CloudClient{
		baseURL:       u.String(),
		token:         strings.TrimSpace(cfg.Token),
		tokenProvider: cfg.TokenProvider,
		httpClient:    hc,
	}, nil
}

// SelectAndStage calls POST /api/v1/bots/{botId}/runs/select (F22 Step 1).
func (c *CloudClient) SelectAndStage(ctx context.Context, req modelselect.SelectRequest) (modelselect.SelectDecision, error) {
	botID := strings.TrimSpace(req.BotID)
	if botID == "" {
		return modelselect.SelectDecision{}, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	endpoint := fmt.Sprintf("%s/api/v1/bots/%s/runs/select", c.baseURL, url.PathEscape(botID))

	var decision modelselect.SelectDecision
	if err := c.doJSON(ctx, http.MethodPost, endpoint, req.IdempotencyKey, req, &decision); err != nil {
		return modelselect.SelectDecision{}, err
	}
	return decision, nil
}

// TestProfile calls POST /api/v1/model-profiles/test for dry-run profile testing.
func (c *CloudClient) TestProfile(ctx context.Context, req modelselect.TestProfileRequest) (modelselect.SelectDecision, error) {
	endpoint := c.baseURL + "/api/v1/model-profiles/test"

	var decision modelselect.SelectDecision
	if err := c.doJSON(ctx, http.MethodPost, endpoint, "", req, &decision); err != nil {
		return modelselect.SelectDecision{}, err
	}
	return decision, nil
}

type cloudRunWireRequest struct {
	SelectionID   string                      `json:"selection_id"`
	PromptPayload []byte                      `json:"prompt_payload,omitempty"`
	ContentType   string                      `json:"content_type,omitempty"`
	Selection     *modelselect.ModelSelection `json:"selection,omitempty"`
}

// ExecuteCloudRun calls POST /api/v1/bots/{botId}/conversations/{conversationId}/runs
// (F22 Step 2A). On the staged path, PromptPayload is omitted so only
// {"selection_id":"..."} is transmitted (zero prompt re-upload). On a single
// transparent fallback after 410 stage_expired, PromptPayload is included.
func (c *CloudClient) ExecuteCloudRun(ctx context.Context, req CloudRunRequest) (*CloudRunResult, error) {
	botID := strings.TrimSpace(req.BotID)
	convID := strings.TrimSpace(req.ConversationID)
	if botID == "" || convID == "" {
		return nil, fmt.Errorf("%w: bot_id and conversation_id are required", ports.ErrInvalidInput)
	}

	wireReq := cloudRunWireRequest{
		SelectionID: strings.TrimSpace(req.SelectionID),
	}
	if len(req.PromptPayload) > 0 {
		wireReq.PromptPayload = req.PromptPayload
		wireReq.ContentType = strings.TrimSpace(req.ContentType)
		selCopy := req.Selection
		wireReq.Selection = &selCopy
	}

	endpoint := fmt.Sprintf(
		"%s/api/v1/bots/%s/conversations/%s/runs",
		c.baseURL,
		url.PathEscape(botID),
		url.PathEscape(convID),
	)

	var res CloudRunResult
	if err := c.doJSON(ctx, http.MethodPost, endpoint, req.IdempotencyKey, wireReq, &res); err != nil {
		return nil, err
	}
	if res.ConversationID == "" {
		res.ConversationID = convID
	}
	if res.SelectionID == "" {
		res.SelectionID = wireReq.SelectionID
	}
	return &res, nil
}

// EvictStagedSelection calls DELETE /api/v1/inference/selections/{selectionId}
// (F22 Step 2B). HTTP 200, 204, 404, and 410 are treated as idempotent success.
func (c *CloudClient) EvictStagedSelection(ctx context.Context, selectionID string) error {
	selID := strings.TrimSpace(selectionID)
	if selID == "" {
		return nil
	}
	endpoint := fmt.Sprintf("%s/api/v1/inference/selections/%s", c.baseURL, url.PathEscape(selID))
	err := c.doJSON(ctx, http.MethodDelete, endpoint, "", nil, nil)
	if err == nil {
		return nil
	}
	if errors.Is(err, ports.ErrNotFound) || errors.Is(err, modelselect.ErrStageExpired) || errors.Is(err, modelselect.ErrStageConsumed) {
		return nil
	}
	return err
}

func (c *CloudClient) resolveToken(ctx context.Context) (string, error) {
	if c.tokenProvider != nil {
		tok, err := c.tokenProvider(ctx)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(tok), nil
	}
	return c.token, nil
}

func (c *CloudClient) doJSON(
	ctx context.Context,
	method, endpoint, idempotencyKey string,
	reqBody any,
	respOut any,
) error {
	if ctx == nil {
		ctx = context.Background()
	}

	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("selection cloud marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return fmt.Errorf("selection cloud build request: %w", err)
	}
	httpReq.Header.Set("Accept", "application/json")
	if reqBody != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if key := strings.TrimSpace(idempotencyKey); key != "" {
		httpReq.Header.Set("Idempotency-Key", key)
	}

	tok, err := c.resolveToken(ctx)
	if err != nil {
		return fmt.Errorf("%w: resolve cloud bearer token: %w", engine.ErrAuth, err)
	}
	if tok != "" {
		httpReq.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("%w: cloud request failed", ErrUnavailable)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeCloudHTTPError(resp.StatusCode, resp.Body)
	}

	if respOut == nil || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxCloudErrorBytes))
		return nil
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudResponseBytes))
	if err != nil {
		return fmt.Errorf("selection cloud read response: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, respOut); err != nil {
		return fmt.Errorf("selection cloud decode response: %w", err)
	}
	return nil
}

func decodeCloudHTTPError(statusCode int, body io.Reader) error {
	raw, _ := io.ReadAll(io.LimitReader(body, maxCloudErrorBytes))
	var prob struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
		Title  string `json:"title"`
	}
	_ = json.Unmarshal(raw, &prob)

	code := strings.ToLower(strings.TrimSpace(prob.Code))
	detail := strings.TrimSpace(prob.Detail)
	if detail == "" {
		detail = strings.TrimSpace(prob.Title)
	}

	var cause error
	switch statusCode {
	case http.StatusGone:
		if code == "stage_already_consumed" {
			cause = modelselect.ErrStageConsumed
		} else {
			cause = modelselect.ErrStageExpired
		}
	case http.StatusForbidden:
		if code == "model_policy_violation" || code == "" {
			cause = modelselect.ErrModelPolicyViolation
		} else if code == "model_not_allowed" {
			cause = modelselect.ErrModelNotAllowed
		} else {
			cause = engine.ErrAuth
		}
	case http.StatusUnauthorized:
		cause = engine.ErrAuth
	case http.StatusNotFound:
		cause = ports.ErrNotFound
	case http.StatusRequestEntityTooLarge:
		cause = modelselect.ErrStagePayloadTooLarge
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		cause = ports.ErrInvalidInput
	case http.StatusTooManyRequests:
		cause = engine.ErrRateLimited
	default:
		cause = ErrUnavailable
	}

	return &CloudHTTPError{
		StatusCode: statusCode,
		Code:       code,
		Detail:     detail,
		Cause:      cause,
	}
}
