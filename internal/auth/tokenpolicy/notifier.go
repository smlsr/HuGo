package tokenpolicy

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ReauthAlertScope marks account-wide urgent re-auth notifications (F31/F33).
	ReauthAlertScope = "account"

	// ReauthAlertPriority marks urgent delivery bypassing non-urgent quiet filters.
	ReauthAlertPriority = "urgent"

	// ReauthAlertCategory classifies notifications as re-authorization prompts.
	ReauthAlertCategory = "reauth"

	// BusSubjectReauthRequested is the secret-free event bus subject published
	// when a headless companion or subagent requests owner re-authorization.
	BusSubjectReauthRequested = "auth.reauth.requested"
)

// ReauthAlert describes an urgent account-wide human-endpoint notification
// dispatched when a headless companion_daemon or subagent_worker requires
// owner re-authorization (F31). Never carries poll_secret, proof, or tokens.
type ReauthAlert struct {
	AccountID         string            `json:"account_id"`
	UserID            string            `json:"user_id"`
	RequestID         string            `json:"request_id"`
	TokenClass        gen.TokenClass    `json:"token_class"`
	DeviceID          string            `json:"device_id,omitempty"`
	DeviceName        string            `json:"device_name,omitempty"`
	ParkedRunID       string            `json:"parked_run_id,omitempty"`
	Reason            string            `json:"reason"`
	ApproveURL        string            `json:"approve_url"`
	Scope             string            `json:"scope"`
	Priority          string            `json:"priority"`
	Category          string            `json:"category"`
	ExcludeCompanions bool              `json:"exclude_companions"`
	Title             string            `json:"title"`
	Body              string            `json:"body"`
	Metadata          map[string]string `json:"metadata,omitempty"`
}

// ReauthNotifier delivers urgent account-wide re-authorization alerts strictly
// to human-attended endpoints (`ios`, `macos`, `windows`, `android`, `web`;
// companion daemons are always excluded).
type ReauthNotifier interface {
	NotifyReauthRequested(ctx context.Context, alert ReauthAlert) error
}

// BusReauthNotifier publishes secret-free urgent account-wide re-auth alerts
// onto ports.Bus (and optionally delegates to a bound downstream ReauthNotifier
// such as ports.Notifier once registered).
type BusReauthNotifier struct {
	Bus      ports.Bus
	Delegate ReauthNotifier
}

// NotifyReauthRequested dispatches the alert to Delegate (if bound) and
// publishes a secret-free notification event onto Bus.
func (n *BusReauthNotifier) NotifyReauthRequested(ctx context.Context, alert ReauthAlert) error {
	if n == nil {
		return nil
	}
	if n.Delegate != nil {
		if err := n.Delegate.NotifyReauthRequested(ctx, alert); err != nil {
			return err
		}
	}
	if n.Bus != nil {
		payload, err := json.Marshal(alert)
		if err != nil {
			return fmt.Errorf("tokenpolicy: marshal reauth alert: %w", err)
		}
		if err := n.Bus.Publish(ctx, BusSubjectReauthRequested, payload); err != nil {
			return fmt.Errorf("tokenpolicy: publish reauth alert: %w", err)
		}
	}
	return nil
}

// MemoryReauthNotifier is a thread-safe in-memory ReauthNotifier fake for tests.
type MemoryReauthNotifier struct {
	mu     sync.Mutex
	alerts []ReauthAlert
	err    error
}

// NewMemoryReauthNotifier creates a fresh in-memory alert recorder.
func NewMemoryReauthNotifier() *MemoryReauthNotifier {
	return &MemoryReauthNotifier{}
}

// SetError injects a deterministic delivery error for failure-path tests.
func (m *MemoryReauthNotifier) SetError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = err
}

// NotifyReauthRequested records the alert in memory.
func (m *MemoryReauthNotifier) NotifyReauthRequested(_ context.Context, alert ReauthAlert) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.alerts = append(m.alerts, alert)
	return nil
}

// Alerts returns a snapshot copy of all recorded alerts.
func (m *MemoryReauthNotifier) Alerts() []ReauthAlert {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ReauthAlert, len(m.alerts))
	copy(out, m.alerts)
	return out
}

// Count returns the number of recorded alerts.
func (m *MemoryReauthNotifier) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.alerts)
}
