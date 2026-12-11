// Package engine defines shared sentinel and structured errors returned by
// implementations of ports.Driver across provider drivers and test doubles.
package engine

import (
	"errors"
	"fmt"
	"time"
)

var (
	// ErrAuth indicates that the model provider rejected credentials (HTTP 401/403).
	// Implementations must never include raw API keys or tokens in the error string or logs.
	ErrAuth = errors.New("engine: authentication failed")

	// ErrRateLimited indicates that the model provider rate-limited the request (HTTP 429).
	// Drivers carrying a Retry-After hint should wrap this sentinel via RateLimitError.
	ErrRateLimited = errors.New("engine: rate limited")

	// ErrNoToolSupport indicates that the selected model or endpoint does not support tool calls
	// when TurnRequest.Tools is non-empty.
	ErrNoToolSupport = errors.New("engine: model does not support tool calls")

	// ErrNoCredit indicates that HUGO Inference rejected the turn with 402 insufficient_credit.
	ErrNoCredit = errors.New("engine: insufficient credit")

	// ErrDisabled indicates that an engine or provider is disabled by configuration flag.
	ErrDisabled = errors.New("engine: driver disabled")
)

// RateLimitError wraps ErrRateLimited and carries the Retry-After delay reported by a provider.
type RateLimitError struct {
	// RetryAfter is the suggested backoff duration before retrying the request.
	RetryAfter time.Duration
	// Message provides optional non-secret provider detail.
	Message string
}

// Error implements error without exposing sensitive credentials.
func (e *RateLimitError) Error() string {
	switch {
	case e.RetryAfter > 0 && e.Message != "":
		return fmt.Sprintf("%s (retry after %s): %s", ErrRateLimited.Error(), e.RetryAfter, e.Message)
	case e.RetryAfter > 0:
		return fmt.Sprintf("%s (retry after %s)", ErrRateLimited.Error(), e.RetryAfter)
	case e.Message != "":
		return fmt.Sprintf("%s: %s", ErrRateLimited.Error(), e.Message)
	default:
		return ErrRateLimited.Error()
	}
}

// Unwrap allows errors.Is(err, engine.ErrRateLimited) to match RateLimitError.
func (e *RateLimitError) Unwrap() error {
	return ErrRateLimited
}
