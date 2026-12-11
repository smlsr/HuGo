package ports

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"
)

// ErrUpstreamUnavailable is returned by InferenceUpstream when the LLM gateway
// cannot be reached or fails upstream so the proxy can release reservations and
// return 502 upstream_unavailable.
var ErrUpstreamUnavailable = errors.New("ports: inference upstream unavailable")

// InferenceRequest describes an OpenAI-compatible inference call forwarded to the
// upstream LLM gateway (such as Bifrost) using an account's virtual key.
type InferenceRequest struct {
	AccountID  string
	VirtualKey string
	Method     string
	Path       string
	Model      string
	Stream     bool
	Headers    http.Header
	Body       []byte
}

// InferenceUsage records token and cost accounting reported by the upstream gateway
// when available.
type InferenceUsage struct {
	InputTokens  int64
	OutputTokens int64
	TotalTokens  int64
	CostMicros   int64
}

// InferenceResponse is the raw upstream HTTP response stream returned by
// InferenceUpstream.Do. Callers must close Body when non-nil.
type InferenceResponse struct {
	StatusCode        int
	Headers           http.Header
	Body              io.ReadCloser
	UpstreamRequestID string
	Usage             *InferenceUsage
}

// VirtualKeyCreateRequest specifies parameters for minting a per-account virtual
// key in the upstream gateway governance API.
type VirtualKeyCreateRequest struct {
	AccountID         string
	Name              string
	BudgetMicros      int64
	BudgetResetPeriod string
	AllowedModels     []string
	IdempotencyKey    string
}

// VirtualKey represents a provisioned gateway virtual key bound to an account.
// Secret is sensitive credential material: callers must envelope-encrypt it at
// rest and never log it.
type VirtualKey struct {
	ID           string
	AccountID    string
	Secret       string
	BudgetMicros int64
	CreatedAt    time.Time
}

// VirtualKeyBudgetRequest updates the hard spending cap on an existing upstream
// virtual key.
type VirtualKeyBudgetRequest struct {
	KeyID        string
	AccountID    string
	BudgetMicros int64
	ResetPeriod  string
}

// InferenceUpstream forwards metered HUGO Inference requests to the upstream LLM
// gateway and manages per-account virtual keys and hard budget caps. Bifrost is
// one implementation of this port.
type InferenceUpstream interface {
	Do(ctx context.Context, req InferenceRequest) (InferenceResponse, error)
	CreateVirtualKey(ctx context.Context, req VirtualKeyCreateRequest) (VirtualKey, error)
	SetBudget(ctx context.Context, req VirtualKeyBudgetRequest) error
}
