package ports_test

import (
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestNotificationEndpointKindHumanAttendedInvariant(t *testing.T) {
	humanKinds := []struct {
		kind ports.NotificationEndpointKind
		plat ports.PushPlatform
	}{
		{ports.NotificationEndpointKindIOS, ports.PushPlatformAPNs},
		{ports.NotificationEndpointKindMacOS, ports.PushPlatformAPNs},
		{ports.NotificationEndpointKindWindows, ports.PushPlatformWeb},
		{ports.NotificationEndpointKindAndroid, ports.PushPlatformFCM},
		{ports.NotificationEndpointKindWeb, ports.PushPlatformWeb},
	}

	for _, tc := range humanKinds {
		if !tc.kind.Valid() {
			t.Errorf("kind %q should be Valid()", tc.kind)
		}
		if !tc.kind.IsHumanAttended() {
			t.Errorf("kind %q should be IsHumanAttended()", tc.kind)
		}
		if got := tc.kind.PushPlatform(); got != tc.plat {
			t.Errorf("kind %q PushPlatform() = %q, want %q", tc.kind, got, tc.plat)
		}
	}

	if !ports.NotificationEndpointKindCompanion.Valid() {
		t.Error("companion should be Valid()")
	}
	if ports.NotificationEndpointKindCompanion.IsHumanAttended() {
		t.Error("companion MUST NOT be IsHumanAttended()")
	}
	if got := ports.NotificationEndpointKindCompanion.PushPlatform(); got != "" {
		t.Errorf("companion PushPlatform() = %q, want empty", got)
	}
	if ports.NotificationEndpointKind("unknown").Valid() {
		t.Error("unknown kind should not be Valid()")
	}
}

func TestNotificationEnumsValid(t *testing.T) {
	for _, s := range []ports.NotificationScope{ports.NotificationScopeAccount, ports.NotificationScopeDevice} {
		if !s.Valid() {
			t.Errorf("scope %q should be Valid()", s)
		}
	}
	if ports.NotificationScope("global").Valid() {
		t.Error("global scope should not be Valid()")
	}

	for _, p := range []ports.NotificationPriority{
		ports.NotificationPriorityLow,
		ports.NotificationPriorityNormal,
		ports.NotificationPriorityHigh,
		ports.NotificationPriorityUrgent,
	} {
		if !p.Valid() {
			t.Errorf("priority %q should be Valid()", p)
		}
	}
	if ports.NotificationPriority("critical").Valid() {
		t.Error("critical priority should not be Valid()")
	}

	for _, st := range []ports.NotificationDeliveryStatus{
		ports.NotificationDeliveryStatusQueued,
		ports.NotificationDeliveryStatusDelivered,
		ports.NotificationDeliveryStatusFailed,
		ports.NotificationDeliveryStatusSkippedCompanion,
		ports.NotificationDeliveryStatusRead,
	} {
		if !st.Valid() {
			t.Errorf("delivery status %q should be Valid()", st)
		}
	}
	if ports.NotificationDeliveryStatus("unknown").Valid() {
		t.Error("unknown delivery status should not be Valid()")
	}
}
