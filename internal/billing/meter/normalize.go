// Package meter implements HUGO's shared in-process usage tagging, token
// normalization, per-bucket micro-dollar costing, idempotent settlement,
// monthly budget evaluation, structured slog logging, and OpenTelemetry
// metering over internal/store/billing and internal/telemetry (CR-012 / D-070..D-073).
//
// It runs strictly in-process inside hugo-cloud and hugod with zero additional
// runtime service, VM, container, or daemon.
package meter

import (
	"fmt"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// NormalizeTokens normalizes raw provider token counts into canonical buckets
// satisfying:
//
//   - InputTokens == UncachedInputTokens + CacheReadTokens + CacheWriteTokens
//   - TotalTokens >= InputTokens + OutputTokens + ReasoningTokens + EmbeddingTokens
//
// Disjoint-input providers (Anthropic Messages API) report InputTokens as
// uncached input separately from cache_read_input_tokens and
// cache_creation_input_tokens. Inclusive-input providers (OpenAI, Google
// Gemini, Vertex, xAI Grok, Bifrost, OpenAI-compatible) include cached input
// inside InputTokens.
//
// NormalizeTokens is strictly idempotent: calling it on already-normalized
// TokenCounts returns the same values without shifting or double-counting.
func NormalizeTokens(in ports.TokenCounts, provider string) ports.TokenCounts {
	out := ports.TokenCounts{
		InputTokens:         clampNonNegative(in.InputTokens),
		UncachedInputTokens: clampNonNegative(in.UncachedInputTokens),
		CacheReadTokens:     clampNonNegative(in.CacheReadTokens),
		CacheWriteTokens:    clampNonNegative(in.CacheWriteTokens),
		OutputTokens:        clampNonNegative(in.OutputTokens),
		ReasoningTokens:     clampNonNegative(in.ReasoningTokens),
		TotalTokens:         clampNonNegative(in.TotalTokens),
		EmbeddingTokens:     clampNonNegative(in.EmbeddingTokens),
	}

	cached := out.CacheReadTokens + out.CacheWriteTokens
	if out.UncachedInputTokens > 0 {
		out.InputTokens = out.UncachedInputTokens + cached
	} else if isDisjointInputProvider(provider) {
		out.UncachedInputTokens = out.InputTokens
		out.InputTokens = out.UncachedInputTokens + cached
	} else {
		if out.InputTokens >= cached {
			out.UncachedInputTokens = out.InputTokens - cached
		} else {
			out.UncachedInputTokens = 0
			out.InputTokens = cached
		}
	}

	// OpenAI and Anthropic Responses/Messages payloads sometimes report
	// output_tokens inclusive of reasoning_tokens alongside an explicit
	// total_tokens == input_tokens + output_tokens. Split visible output from
	// reasoning output so reasoning tokens are never double-charged when
	// reasoning_per_mtok_micros is priced separately. Because after splitting
	// input + output != total (instead input + output + reasoning == total),
	// a second NormalizeTokens call is a strict no-op.
	if out.ReasoningTokens > 0 && out.TotalTokens > 0 &&
		out.OutputTokens >= out.ReasoningTokens &&
		out.TotalTokens == out.InputTokens+out.OutputTokens {
		out.OutputTokens -= out.ReasoningTokens
	}

	minTotal := out.InputTokens + out.OutputTokens + out.ReasoningTokens + out.EmbeddingTokens
	if out.TotalTokens < minTotal {
		out.TotalTokens = minTotal
	}
	return out
}

func isDisjointInputProvider(provider string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	return p == "anthropic" || p == "claude" || strings.Contains(p, "anthropic")
}

func clampNonNegative(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

// Natural idempotency key builders per docs/spec/DOMAIN-FLOWS.md#F29 and D-072.

func InferenceIdempotencyKey(upstreamID string) string {
	return "infer:" + strings.TrimSpace(upstreamID)
}

func RouterIdempotencyKey(selectionID string) string {
	return "router:" + strings.TrimSpace(selectionID)
}

func LocalUsageIdempotencyKey(deviceID, runID string, stepIndex int, callKind ports.CallKind) string {
	return fmt.Sprintf("local:%s:%s:%d:%s",
		strings.TrimSpace(deviceID),
		strings.TrimSpace(runID),
		stepIndex,
		strings.TrimSpace(string(callKind)),
	)
}

func ComputeIdempotencyKey(computerID string, windowStart time.Time) string {
	return fmt.Sprintf("compute:%s:%s",
		strings.TrimSpace(computerID),
		windowStart.UTC().Format(time.RFC3339),
	)
}

func BrowserIdempotencyKey(browserSessionID string) string {
	return fmt.Sprintf("browser:%s:close", strings.TrimSpace(browserSessionID))
}

func RoutineIdempotencyKey(fireID, stepKey string) string {
	return fmt.Sprintf("routine:%s:%s", strings.TrimSpace(fireID), strings.TrimSpace(stepKey))
}

func StorageIdempotencyKey(accountID, sha256Hex, op string) string {
	return fmt.Sprintf("storage:%s:%s:%s",
		strings.TrimSpace(accountID),
		strings.TrimSpace(sha256Hex),
		strings.TrimSpace(op),
	)
}

// ReconciliationDriftBPS computes the absolute drift in basis points
// (100 bps = 1%) between usage_ledger totals and upstream provider totals,
// rounded half-up. When both totals are zero it returns 0; when providerMicros
// is zero and ledgerMicros is non-zero it returns 10000 (100%).
func ReconciliationDriftBPS(ledgerMicros, providerMicros int64) int64 {
	diff := ledgerMicros - providerMicros
	if diff < 0 {
		diff = -diff
	}
	if diff == 0 {
		return 0
	}
	denom := providerMicros
	if denom < 0 {
		denom = -denom
	}
	if denom == 0 {
		return 10_000
	}
	return mulDivRoundHalfUp(diff, 10_000, denom)
}
