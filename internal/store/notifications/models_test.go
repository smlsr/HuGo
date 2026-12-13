package notifications

import (
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestClassifyEndpointKind(t *testing.T) {
	strPtr := func(s string) *string { return &s }

	cases := []struct {
		name           string
		deviceKind     string
		deviceEndpoint *string
		tokenEndpoint  *string
		pushPlatform   string
		want           ports.NotificationEndpointKind
	}{
		{
			name:          "apns with nil token kind resolves to ios",
			deviceKind:    "desktop",
			tokenEndpoint: nil,
			pushPlatform:  "apns",
			want:          ports.NotificationEndpointKindIOS,
		},
		{
			name:          "apns with mismatched web token kind falls back to ios",
			deviceKind:    "desktop",
			tokenEndpoint: strPtr("web"),
			pushPlatform:  "apns",
			want:          ports.NotificationEndpointKindIOS,
		},
		{
			name:          "apns with explicit macos token kind preserves macos",
			deviceKind:    "desktop",
			tokenEndpoint: strPtr("macos"),
			pushPlatform:  "apns",
			want:          ports.NotificationEndpointKindMacOS,
		},
		{
			name:          "fcm with nil token kind resolves to android",
			deviceKind:    "desktop",
			tokenEndpoint: nil,
			pushPlatform:  "fcm",
			want:          ports.NotificationEndpointKindAndroid,
		},
		{
			name:          "fcm with mismatched web token kind falls back to android",
			deviceKind:    "desktop",
			tokenEndpoint: strPtr("web"),
			pushPlatform:  "fcm",
			want:          ports.NotificationEndpointKindAndroid,
		},
		{
			name:          "web with explicit windows token kind preserves windows",
			deviceKind:    "desktop",
			tokenEndpoint: strPtr("windows"),
			pushPlatform:  "web",
			want:          ports.NotificationEndpointKindWindows,
		},
		{
			name:           "device endpoint_kind companion overrides any token kind",
			deviceKind:     "desktop",
			deviceEndpoint: strPtr("companion"),
			tokenEndpoint:  strPtr("ios"),
			pushPlatform:   "apns",
			want:           ports.NotificationEndpointKindCompanion,
		},
		{
			name:           "device kind companion overrides any token kind",
			deviceKind:     "companion",
			deviceEndpoint: strPtr("macos"),
			tokenEndpoint:  strPtr("ios"),
			pushPlatform:   "apns",
			want:           ports.NotificationEndpointKindCompanion,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyEndpointKind(tc.deviceKind, tc.deviceEndpoint, tc.tokenEndpoint, tc.pushPlatform)
			if got != tc.want {
				t.Fatalf("classifyEndpointKind(%q, %v, %v, %q) = %q, want %q",
					tc.deviceKind, tc.deviceEndpoint, tc.tokenEndpoint, tc.pushPlatform, got, tc.want)
			}
		})
	}
}
