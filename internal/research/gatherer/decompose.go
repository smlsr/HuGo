package gatherer

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	numberedListPrefixRe = regexp.MustCompile(`^\s*(?:\d+[.)]|[-*•])\s+`)
	whitespaceCollapseRe = regexp.MustCompile(`\s+`)
)

// HeuristicDecomposer deterministically decomposes a research prompt into
// focused sub-questions without requiring an external LLM round-trip.
type HeuristicDecomposer struct {
	MaxSubQuestions int
}

var _ Decomposer = (*HeuristicDecomposer)(nil)

// Decompose returns cleaned explicit sub-questions when provided, or decomposes
// query into bounded analytical sub-questions.
func (d *HeuristicDecomposer) Decompose(ctx context.Context, query string, explicit []string) ([]string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	limit := DefaultMaxSubQuestions
	if d != nil && d.MaxSubQuestions > 0 {
		limit = d.MaxSubQuestions
	}

	if cleaned := dedupeSubQuestions(explicit, limit); len(cleaned) > 0 {
		return cleaned, nil
	}

	q := normalizeSpaces(query)
	if q == "" {
		return nil, fmt.Errorf("%w: query is required", ports.ErrInvalidInput)
	}

	// 1. Split explicit multi-line or multi-question prompts.
	if parts := splitExplicitQuestions(q); len(parts) >= 2 {
		return dedupeSubQuestions(parts, limit), nil
	}

	// 2. Split clause-delimited requests (semicolons or "and" clauses on long prompts).
	if parts := splitClauses(q); len(parts) >= 2 {
		return dedupeSubQuestions(parts, limit), nil
	}

	// 3. Broad single-sentence research topic: expand into complementary research facets.
	topic := strings.TrimRight(q, "?!. ")
	facets := []string{
		fmt.Sprintf("Core overview, key facts, and primary claims regarding: %s", topic),
		fmt.Sprintf("Quantitative figures, pricing, or benchmarks for: %s", topic),
		fmt.Sprintf("Independent comparisons, risks, and trade-offs for: %s", topic),
		fmt.Sprintf("Recent developments, discrepancies, and primary-source verification for: %s", topic),
	}
	return dedupeSubQuestions(facets, limit), nil
}

func splitExplicitQuestions(q string) []string {
	// Split on newlines first if multi-line list.
	if strings.Contains(q, "\n") {
		lines := strings.Split(q, "\n")
		var out []string
		for _, line := range lines {
			cleaned := normalizeSpaces(numberedListPrefixRe.ReplaceAllString(line, ""))
			if len(cleaned) >= 5 {
				out = append(out, cleaned)
			}
		}
		if len(out) >= 2 {
			return out
		}
	}

	// Split on '?' boundaries when multiple questions exist.
	if strings.Count(q, "?") >= 2 {
		raw := strings.Split(q, "?")
		var out []string
		for _, seg := range raw {
			cleaned := normalizeSpaces(numberedListPrefixRe.ReplaceAllString(seg, ""))
			if len(cleaned) >= 5 {
				out = append(out, cleaned+"?")
			}
		}
		if len(out) >= 2 {
			return out
		}
	}
	return nil
}

func splitClauses(q string) []string {
	if strings.Contains(q, ";") {
		parts := strings.Split(q, ";")
		var out []string
		for _, p := range parts {
			cleaned := normalizeSpaces(numberedListPrefixRe.ReplaceAllString(p, ""))
			if len(cleaned) >= 5 {
				out = append(out, cleaned)
			}
		}
		if len(out) >= 2 {
			return out
		}
	}

	lower := strings.ToLower(q)
	if strings.Contains(lower, " vs ") || strings.Contains(lower, " versus ") {
		topic := strings.TrimRight(q, "?!. ")
		return []string{
			fmt.Sprintf("Feature and architecture comparison for: %s", topic),
			fmt.Sprintf("Pricing, performance, and scale metrics for: %s", topic),
			fmt.Sprintf("Security, compliance, and operational trade-offs for: %s", topic),
		}
	}
	return nil
}

func dedupeSubQuestions(items []string, limit int) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, min(len(items), limit))
	for _, raw := range items {
		cleaned := normalizeSpaces(numberedListPrefixRe.ReplaceAllString(raw, ""))
		if cleaned == "" {
			continue
		}
		key := strings.ToLower(cleaned)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, cleaned)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func normalizeSpaces(s string) string {
	return strings.TrimSpace(whitespaceCollapseRe.ReplaceAllString(strings.ReplaceAll(s, "\r\n", "\n"), " "))
}
