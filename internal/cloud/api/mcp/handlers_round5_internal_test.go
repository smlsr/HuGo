package mcp

import (
	"log/slog"
	"testing"
	"time"

	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// TestNewHandlerRound5TokenManagerWiring verifies that NewHandler never
// constructs a second disconnected TokenManager when Config.OAuthFlows is
// supplied without Config.OAuthTokens, while wiring a single shared
// TokenManager whenever NewHandler creates FlowManager itself or when both are
// explicitly provided.
func TestNewHandlerRound5TokenManagerWiring(t *testing.T) {
	sec := fakes.NewMemorySecrets()

	t.Run("default_builds_single_shared_token_manager", func(t *testing.T) {
		h := NewHandler(Config{Secrets: sec})
		if h.oauthTokens == nil || h.oauthFlows == nil {
			t.Fatalf("expected unified oauthTokens and oauthFlows, got tokens=%v flows=%v", h.oauthTokens, h.oauthFlows)
		}
	})

	t.Run("custom_oauth_flows_without_oauth_tokens_does_not_fabricate_split_manager", func(t *testing.T) {
		customTM := mcpoauth.NewTokenManager(sec)
		customFlows := mcpoauth.NewFlowManager(customTM)
		t.Cleanup(func() { _ = customFlows.Close() })

		h := NewHandler(Config{
			Secrets:    sec,
			OAuthFlows: customFlows,
		})
		if h.oauthFlows != customFlows {
			t.Fatalf("expected Handler to retain caller's OAuthFlows")
		}
		if h.oauthTokens != nil {
			t.Fatalf("NewHandler must not construct a second disconnected TokenManager when OAuthFlows is provided without OAuthTokens")
		}
	})

	t.Run("paired_oauth_flows_and_oauth_tokens_are_retained", func(t *testing.T) {
		customTM := mcpoauth.NewTokenManager(sec)
		customFlows := mcpoauth.NewFlowManager(customTM)
		t.Cleanup(func() { _ = customFlows.Close() })

		h := NewHandler(Config{
			Secrets:     sec,
			OAuthTokens: customTM,
			OAuthFlows:  customFlows,
		})
		if h.oauthTokens != customTM || h.oauthFlows != customFlows {
			t.Fatalf("expected Handler to retain paired OAuthTokens and OAuthFlows")
		}
	})
}

// TestResolveStdioProbeTimeoutAndOptions verifies custom timeout_ms (> 15s
// DefaultInitTimeout and > 30s DefaultCallTimeout) propagates into both
// probeCfg.Timeout and mcpstdio.WithInitTimeout.
func TestResolveStdioProbeTimeoutAndOptions(t *testing.T) {
	if got := resolveStdioProbeTimeout(30*time.Second, 45*time.Second); got != 45*time.Second {
		t.Fatalf("resolveStdioProbeTimeout(30s, 45s) = %v, want 45s", got)
	}
	if got := resolveStdioProbeTimeout(60*time.Second, 0); got != 60*time.Second {
		t.Fatalf("resolveStdioProbeTimeout(60s, 0) = %v, want 60s", got)
	}
	if got := resolveStdioProbeTimeout(0, 0); got != 0 {
		t.Fatalf("resolveStdioProbeTimeout(0, 0) = %v, want 0", got)
	}

	logger := slog.New(slog.DiscardHandler)
	clk := ports.RealClock{}
	optsDefault := buildStdioProbeDialerOptions(logger, clk, 0)
	optsCustom := buildStdioProbeDialerOptions(logger, clk, 45*time.Second)
	if len(optsDefault) != 2 {
		t.Fatalf("default stdio probe options len = %d, want 2", len(optsDefault))
	}
	if len(optsCustom) != 3 {
		t.Fatalf("custom 45s stdio probe options len = %d, want 3 (includes WithInitTimeout)", len(optsCustom))
	}
}
