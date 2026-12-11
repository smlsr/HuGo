package oidc

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const (
	// StateTTL is how long a start may wait for the callback.
	StateTTL = 10 * time.Minute
	// StateCap bounds the pending states one MemoryStates keeps.
	StateCap = 10000
)

// Pending is one started login, kept under its state until the callback spends it. It holds the
// PKCE verifier and, for a confidential client, the resolved client secret: a StateStore outside
// the process must keep it private (encrypted at rest, never logged).
type Pending struct {
	IDP          string
	ReturnTo     string
	Nonce        string
	Verifier     string
	ClientID     string
	ClientSecret string
	Issuer       string
	Scopes       []string
	Expires      time.Time
}

// StateStore keeps started logins. Take is single use: a second Take of the same state, an
// unknown state and an expired one (now not before Expires) are not ok. A Put error that wraps
// ErrProviderUnavailable is returned as is; any other error is wrapped in it. A replicated
// deployment without sticky sessions needs a shared store (Redis, SQL).
type StateStore interface {
	Put(ctx context.Context, state string, p Pending) error
	Take(ctx context.Context, state string, now time.Time) (Pending, bool, error)
}

// MemoryStates is the in-process StateStore: at most StateCap entries, expired ones dropped on
// every Put and Take.
type MemoryStates struct {
	mu      sync.Mutex
	pending map[string]Pending
}

// NewMemoryStates returns an empty in-process store.
func NewMemoryStates() *MemoryStates { return &MemoryStates{pending: map[string]Pending{}} }

var _ StateStore = (*MemoryStates)(nil)

// Put implements StateStore. A full store wraps ErrProviderUnavailable.
func (m *MemoryStates) Put(_ context.Context, state string, p Pending) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dropExpired(p.Expires.Add(-StateTTL))
	if len(m.pending) >= StateCap {
		return fmt.Errorf("%w: too many pending logins", ErrProviderUnavailable)
	}
	m.pending[state] = p
	return nil
}

// Take implements StateStore.
func (m *MemoryStates) Take(_ context.Context, state string, now time.Time) (Pending, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dropExpired(now)
	p, ok := m.pending[state]
	delete(m.pending, state)
	if !ok || !now.Before(p.Expires) {
		return Pending{}, false, nil
	}
	return p, true, nil
}

// Peek returns the pending login of state without spending it.
func (m *MemoryStates) Peek(state string) (Pending, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pending[state]
	return p, ok
}

// Len is the number of pending logins, expired ones included until the next Put or Take.
func (m *MemoryStates) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pending)
}

func (m *MemoryStates) dropExpired(now time.Time) {
	for k, p := range m.pending {
		if !now.Before(p.Expires) {
			delete(m.pending, k)
		}
	}
}
