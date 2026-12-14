package meter

import (
	"fmt"
	"math"
	"math/big"
	"os"
	"strconv"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// EnvDefaultMarkupBPS configures the default billing markup in basis points
	// applied when a price_list SKU row leaves markup_bps at 0 (CONFIG-KEYS.md).
	EnvDefaultMarkupBPS = "BILLING_DEFAULT_MARKUP_BPS"

	maxMarkupBPS  = 10_000
	tokensPerMTok = 1_000_000
	secsPerMinute = 60
	bytesPerGB    = 1_000_000_000
	bpsDenom      = 10_000
)

// DefaultMarkupBPSFromEnv parses BILLING_DEFAULT_MARKUP_BPS (default 0,
// valid range 0..10000 basis points).
func DefaultMarkupBPSFromEnv() (int, error) {
	raw := strings.TrimSpace(os.Getenv(EnvDefaultMarkupBPS))
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 || v > maxMarkupBPS {
		return 0, fmt.Errorf("%w: %s must be an integer in [0, %d]", ports.ErrInvalidInput, EnvDefaultMarkupBPS, maxMarkupBPS)
	}
	return v, nil
}

// CalculateCost computes the deterministic per-bucket integer micro-dollar cost
// breakdown for rec against price (nil when no rate-card entry exists for a
// non-cloud record). Tokens in rec MUST already be normalized via
// NormalizeTokens (CalculateCost normalizes defensively as well).
//
// Invariants (D-071, D-072):
//   - hosted_by == hugo_cloud: BilledCostMicros = ProviderCostMicros + MarkupMicros;
//     EstimatedProviderCostMicros = 0.
//   - hosted_by == byok: BilledCostMicros = 0, MarkupMicros = 0;
//     EstimatedProviderCostMicros = ProviderCostMicros (reference estimate).
//   - hosted_by == local or platform_included: BilledCostMicros = 0,
//     MarkupMicros = 0, ProviderCostMicros = 0, EstimatedProviderCostMicros = 0.
func CalculateCost(rec ports.UsageRecord, price *ports.PriceEntry, defaultMarkupBPS int) (ports.CostBreakdown, error) {
	if defaultMarkupBPS < 0 || defaultMarkupBPS > maxMarkupBPS {
		return ports.CostBreakdown{}, fmt.Errorf("%w: default markup_bps %d out of range [0, %d]", ports.ErrInvalidInput, defaultMarkupBPS, maxMarkupBPS)
	}

	unitKind := resolveUnitKind(rec, price)
	rateVersion := "v1"
	sku := strings.TrimSpace(rec.SKU)
	if sku == "" {
		sku = strings.TrimSpace(rec.Model)
	}
	if price != nil {
		if strings.TrimSpace(price.RateCardVersion) != "" {
			rateVersion = strings.TrimSpace(price.RateCardVersion)
		}
		if sku == "" {
			sku = strings.TrimSpace(price.Model)
		}
	}

	out := ports.CostBreakdown{
		SKU:             sku,
		UnitKind:        unitKind,
		RateCardVersion: rateVersion,
	}

	// Local and platform_included executions never incur cloud billing or
	// external provider reference estimates.
	if rec.HostedBy == ports.HostedByLocal || rec.HostedBy == ports.HostedByPlatformIncluded {
		return out, nil
	}

	if price == nil {
		return out, nil
	}

	tokens := NormalizeTokens(rec.Tokens, firstNonEmpty(rec.Provider, price.Provider))

	switch rec.Kind {
	case ports.UsageKindLLM, ports.UsageKindRouter, ports.UsageKindEmbedding, ports.UsageKindMultimodal:
		out.UncachedInputMicros = mulDivRoundHalfUp(tokens.UncachedInputTokens, price.InputPerMTokMicros, tokensPerMTok)
		out.CacheReadMicros = mulDivRoundHalfUp(tokens.CacheReadTokens, price.CacheReadPerMTokMicros, tokensPerMTok)
		out.CacheWriteMicros = mulDivRoundHalfUp(tokens.CacheWriteTokens, price.CacheWritePerMTokMicros, tokensPerMTok)
		out.OutputMicros = mulDivRoundHalfUp(tokens.OutputTokens, price.OutputPerMTokMicros, tokensPerMTok)

		reasoningRate := price.ReasoningPerMTokMicros
		if reasoningRate == 0 {
			reasoningRate = price.OutputPerMTokMicros
		}
		out.ReasoningMicros = mulDivRoundHalfUp(tokens.ReasoningTokens, reasoningRate, tokensPerMTok)

		embTokens := tokens.EmbeddingTokens
		if embTokens == 0 && rec.Kind == ports.UsageKindEmbedding {
			embTokens = tokens.InputTokens
		}
		embRate := price.EmbeddingPerMTokMicros
		if embRate == 0 {
			embRate = price.InputPerMTokMicros
		}
		if embTokens > 0 {
			// When Kind == embedding and EmbeddingTokens fell back to InputTokens,
			// avoid double-counting the same tokens under UncachedInputMicros.
			if tokens.EmbeddingTokens == 0 && rec.Kind == ports.UsageKindEmbedding {
				out.UncachedInputMicros = 0
				out.CacheReadMicros = 0
				out.CacheWriteMicros = 0
			}
			out.EmbeddingMicros = mulDivRoundHalfUp(embTokens, embRate, tokensPerMTok)
		}

		out.AudioInputMicros = mulDivRoundHalfUp(rec.AudioInputSeconds, price.AudioInPerMinMicros, secsPerMinute)
		out.AudioOutputMicros = mulDivRoundHalfUp(rec.AudioOutputSeconds, price.AudioOutPerMinMicros, secsPerMinute)

		imgRate := price.ImagePerUnitMicros
		if imgRate == 0 && price.UnitKind == ports.UsageUnitImage {
			imgRate = price.UnitPriceMicros
		}
		out.ImageMicros = mulDivRoundHalfUp(int64(rec.ImageCount), imgRate, 1)

		// Per-decision router execution fee (CR-037 JEV dip SKU: unit_kind=execution
		// combines a fixed per-dip fee with any classifier token inspection usage).
		if rec.Kind == ports.UsageKindRouter && unitKind == ports.UsageUnitExecution && price.UnitPriceMicros > 0 {
			qty := rec.Quantity
			if qty == 0 && (rec.Outcome == "" || rec.Outcome == ports.UsageOutcomeOK) {
				qty = 1
			}
			out.UnitMicros = mulDivRoundHalfUp(qty, price.UnitPriceMicros, 1)
		}

	default:
		// Non-LLM SKUs: computer, browser, mcp, routine, storage.
		out.UnitMicros = calculateNonLLMUnitMicros(rec, *price, unitKind)
	}

	providerTotal, ok := safeSumInt64(
		out.UncachedInputMicros,
		out.CacheReadMicros,
		out.CacheWriteMicros,
		out.OutputMicros,
		out.ReasoningMicros,
		out.EmbeddingMicros,
		out.AudioInputMicros,
		out.AudioOutputMicros,
		out.ImageMicros,
		out.UnitMicros,
	)
	if !ok {
		return ports.CostBreakdown{}, fmt.Errorf("%w: computed provider cost overflows int64", ports.ErrInvalidInput)
	}
	out.ProviderCostMicros = providerTotal

	switch rec.HostedBy {
	case ports.HostedByHugoCloud:
		markupBPS := price.MarkupBPS
		if markupBPS == 0 {
			markupBPS = defaultMarkupBPS
		}
		out.MarkupBPS = markupBPS
		if markupBPS > 0 && providerTotal > 0 {
			out.MarkupMicros = mulDivRoundHalfUp(providerTotal, int64(markupBPS), bpsDenom)
		}
		billed, ok := safeSumInt64(out.ProviderCostMicros, out.MarkupMicros)
		if !ok {
			return ports.CostBreakdown{}, fmt.Errorf("%w: computed billed cost overflows int64", ports.ErrInvalidInput)
		}
		out.BilledCostMicros = billed
		out.EstimatedProviderCostMicros = 0

	case ports.HostedByBYOK:
		out.MarkupBPS = 0
		out.MarkupMicros = 0
		out.BilledCostMicros = 0
		out.EstimatedProviderCostMicros = providerTotal
	}

	return out, nil
}

func calculateNonLLMUnitMicros(rec ports.UsageRecord, price ports.PriceEntry, unitKind ports.UsageUnitKind) int64 {
	switch unitKind {
	case ports.UsageUnitSecond:
		qty := rec.Seconds
		if qty == 0 {
			qty = rec.Quantity
		}
		return mulDivRoundHalfUp(qty, price.UnitPriceMicros, 1)
	case ports.UsageUnitMinute:
		if rec.Seconds > 0 {
			return mulDivRoundHalfUp(rec.Seconds, price.UnitPriceMicros, secsPerMinute)
		}
		return mulDivRoundHalfUp(rec.Quantity, price.UnitPriceMicros, 1)
	case ports.UsageUnitExecution:
		qty := rec.Quantity
		if qty == 0 && (rec.Outcome == "" || rec.Outcome == ports.UsageOutcomeOK) {
			qty = 1
		}
		return mulDivRoundHalfUp(qty, price.UnitPriceMicros, 1)
	case ports.UsageUnitGBEgress, ports.UsageUnitGBMonth:
		if rec.Bytes > 0 {
			return mulDivRoundHalfUp(rec.Bytes, price.UnitPriceMicros, bytesPerGB)
		}
		return mulDivRoundHalfUp(rec.Quantity, price.UnitPriceMicros, 1)
	case ports.UsageUnitImage:
		qty := int64(rec.ImageCount)
		if qty == 0 {
			qty = rec.Quantity
		}
		rate := price.ImagePerUnitMicros
		if rate == 0 {
			rate = price.UnitPriceMicros
		}
		return mulDivRoundHalfUp(qty, rate, 1)
	default:
		return mulDivRoundHalfUp(rec.Quantity, price.UnitPriceMicros, 1)
	}
}

func resolveUnitKind(rec ports.UsageRecord, price *ports.PriceEntry) ports.UsageUnitKind {
	if price != nil && price.UnitKind.Valid() {
		return price.UnitKind
	}
	if rec.UnitKind.Valid() {
		return rec.UnitKind
	}
	switch rec.Kind {
	case ports.UsageKindComputer, ports.UsageKindBrowser:
		return ports.UsageUnitSecond
	case ports.UsageKindRoutine, ports.UsageKindMCP:
		return ports.UsageUnitExecution
	case ports.UsageKindStorage:
		if strings.EqualFold(rec.StorageOp, "egress") {
			return ports.UsageUnitGBEgress
		}
		return ports.UsageUnitGBMonth
	default:
		return ports.UsageUnitToken
	}
}

func resolveQuantity(rec ports.UsageRecord, tokens ports.TokenCounts, unitKind ports.UsageUnitKind) int64 {
	if rec.Quantity > 0 {
		return rec.Quantity
	}
	switch unitKind {
	case ports.UsageUnitToken:
		if tokens.TotalTokens > 0 {
			return tokens.TotalTokens
		}
		return tokens.EmbeddingTokens
	case ports.UsageUnitSecond, ports.UsageUnitMinute:
		return rec.Seconds
	case ports.UsageUnitGBEgress, ports.UsageUnitGBMonth:
		return rec.Bytes
	case ports.UsageUnitImage:
		return int64(rec.ImageCount)
	case ports.UsageUnitExecution:
		if rec.Outcome == "" || rec.Outcome == ports.UsageOutcomeOK {
			return 1
		}
		return 0
	default:
		return 0
	}
}

// candidatePriceKeys returns the ordered list of price_list lookup keys to try
// for rec (exact SKU, exact model, model_ref, stripped provider/model suffix).
func candidatePriceKeys(rec ports.UsageRecord) []string {
	seen := make(map[string]struct{}, 6)
	keys := make([]string, 0, 6)
	add := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" {
			return
		}
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	}

	add(rec.SKU)
	add(rec.Model)
	add(rec.ModelRef)

	// Strip "cloud:" or "local:" namespace prefix and optional "<provider>/"
	// prefix so BYOK references like "local:anthropic/claude-sonnet-4-6" match
	// global rate-card row "claude-sonnet-4-6".
	for _, raw := range []string{rec.ModelRef, rec.Model} {
		s := strings.TrimSpace(raw)
		for _, prefix := range []string{"cloud:", "local:"} {
			if strings.HasPrefix(s, prefix) {
				s = strings.TrimPrefix(s, prefix)
				add(s)
				break
			}
		}
		if idx := strings.IndexByte(s, '/'); idx > 0 && idx+1 < len(s) {
			add(s[idx+1:])
		}
	}
	return keys
}

// hasBillableConsumption reports whether rec recorded any positive token,
// runtime, media, storage, or unit consumption. Zero-consumption error records
// (such as pre-call budget/credit refusals) settle at 0 micros without
// requiring a price_list hit.
func hasBillableConsumption(rec ports.UsageRecord, tokens ports.TokenCounts) bool {
	if tokens.InputTokens > 0 || tokens.UncachedInputTokens > 0 ||
		tokens.CacheReadTokens > 0 || tokens.CacheWriteTokens > 0 ||
		tokens.OutputTokens > 0 || tokens.ReasoningTokens > 0 ||
		tokens.TotalTokens > 0 || tokens.EmbeddingTokens > 0 {
		return true
	}
	if rec.AudioInputSeconds > 0 || rec.AudioOutputSeconds > 0 || rec.ImageCount > 0 ||
		rec.Seconds > 0 || rec.Bytes > 0 || rec.Quantity > 0 {
		return true
	}
	if (rec.Kind == ports.UsageKindRoutine || rec.Kind == ports.UsageKindMCP ||
		(rec.Kind == ports.UsageKindRouter && rec.UnitKind == ports.UsageUnitExecution)) &&
		(rec.Outcome == "" || rec.Outcome == ports.UsageOutcomeOK) {
		return true
	}
	return false
}

// mulDivRoundHalfUp computes round_half_up((a * b) / denom) using arbitrary-
// precision big.Int arithmetic to prevent int64 overflow on large token counts.
func mulDivRoundHalfUp(a, b, denom int64) int64 {
	if a <= 0 || b <= 0 || denom <= 0 {
		return 0
	}
	num := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	den := big.NewInt(denom)
	half := new(big.Int).Rsh(den, 1)
	num.Add(num, half)
	q := new(big.Int).Quo(num, den)
	if !q.IsInt64() {
		return math.MaxInt64
	}
	return q.Int64()
}

func safeSumInt64(vals ...int64) (int64, bool) {
	var total int64
	for _, v := range vals {
		if v > 0 && total > math.MaxInt64-v {
			return 0, false
		}
		if v < 0 && total < math.MinInt64-v {
			return 0, false
		}
		total += v
	}
	return total, true
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
