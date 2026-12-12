package browser_test

import (
	"errors"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestAC2_LocalOnlyWithCloudStealthFallbackRejected verifies AC2:
// Given a local_only routing rule (or policy, or private/local domain pattern) combined with
// fallback_cloud_stealth, when validated by shared contract helpers, then ErrInvalidInput is
// returned deterministically.
func TestAC2_LocalOnlyWithCloudStealthFallbackRejected(t *testing.T) {
	ruleCases := []struct {
		name string
		rule ports.BrowserRoutingRule
	}{
		{
			name: "local_only_rule_with_cloud_stealth_fallback",
			rule: ports.BrowserRoutingRule{
				ID:              "r-1",
				DomainPattern:   "*.corp.acme.test",
				Mode:            ports.BrowserRoutingModeLocalOnly,
				OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
			},
		},
		{
			name: "rfc1918_pattern_with_cloud_stealth_fallback",
			rule: ports.BrowserRoutingRule{
				ID:              "r-2",
				DomainPattern:   "10.0.4.12",
				Mode:            ports.BrowserRoutingModeAuto,
				OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
			},
		},
		{
			name: "dot_internal_pattern_with_cloud_stealth_fallback",
			rule: ports.BrowserRoutingRule{
				ID:              "r-3",
				DomainPattern:   "*.internal",
				Mode:            ports.BrowserRoutingModeAuto,
				OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
			},
		},
		{
			name: "dot_local_pattern_with_cloud_stealth_fallback",
			rule: ports.BrowserRoutingRule{
				ID:              "r-4",
				DomainPattern:   "printer.local",
				Mode:            ports.BrowserRoutingModeAuto,
				OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
			},
		},
	}

	for _, tc := range ruleCases {
		t.Run(tc.name, func(t *testing.T) {
			err := ports.ValidateBrowserRoutingRule(tc.rule)
			if !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("ValidateBrowserRoutingRule() error = %v, want ErrInvalidInput", err)
			}
		})
	}

	t.Run("local_only_policy_with_cloud_stealth_fallback", func(t *testing.T) {
		pol := ports.BrowserRoutingPolicy{
			Mode:            ports.BrowserRoutingModeLocalOnly,
			OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
			ScreenshotMode:  ports.BrowserScreenshotOnDemand,
		}
		if err := ports.ValidateBrowserRoutingPolicy(pol); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("ValidateBrowserRoutingPolicy() error = %v, want ErrInvalidInput", err)
		}
	})

	t.Run("valid_local_only_with_queue_and_notify_passes", func(t *testing.T) {
		rule := ports.BrowserRoutingRule{
			ID:              "r-ok",
			DomainPattern:   "*.corp.acme.test",
			Mode:            ports.BrowserRoutingModeLocalOnly,
			BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightPersistentMCP},
			OfflineFallback: ports.BrowserOfflineQueueAndNotify,
			Locked:          true,
		}
		if err := ports.ValidateBrowserRoutingRule(rule); err != nil {
			t.Fatalf("ValidateBrowserRoutingRule(valid) unexpected error = %v", err)
		}
	})
}

func TestLoopbackDevToolsAndSensitiveSiteHelpers(t *testing.T) {
	for _, allowed := range []string{"", "pipe", "--remote-debugging-pipe", "http://127.0.0.1:9222", "ws://[::1]:9222/devtools/browser", "http://localhost:9222"} {
		if err := ports.ValidateLoopbackDevToolsEndpoint(allowed); err != nil {
			t.Errorf("ValidateLoopbackDevToolsEndpoint(%q) unexpected error = %v", allowed, err)
		}
	}
	for _, refused := range []string{"http://0.0.0.0:9222", "http://10.0.0.5:9222", "http://192.168.1.20:9222", "https://remote.example.com:9222", "http://[::]:9222"} {
		if err := ports.ValidateLoopbackDevToolsEndpoint(refused); !errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
			t.Errorf("ValidateLoopbackDevToolsEndpoint(%q) error = %v, want ErrNonLoopbackDevToolsRefused", refused, err)
		}
	}

	for _, sensitive := range []string{
		"chrome://settings",
		"chrome-extension://abc/index.html",
		"file:///etc/hosts",
		"https://vault.bitwarden.com",
		"https://secure.chase.com/login",
		"https://mychart.hospital.org",
		"view-source:https://secure.chase.com/login",
		"view-source:chrome://settings",
		"CHASE.com",
		"my.1password.com/vault",
	} {
		if !ports.IsSensitiveBrowserURL(sensitive) {
			t.Errorf("IsSensitiveBrowserURL(%q) = false, want true", sensitive)
		}
	}
	for _, benign := range []string{"https://portal.acme.test/login", "https://docs.example.com/guide"} {
		if ports.IsSensitiveBrowserURL(benign) {
			t.Errorf("IsSensitiveBrowserURL(%q) = true, want false", benign)
		}
	}
}
