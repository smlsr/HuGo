package cloudmcp

import (
	"context"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ContextStore persists and retrieves remote browser context IDs keyed by
// (accountID, botID, siteOrigin) so persistent sessions survive across
// BrowserSession lifecycles and sign-in handoffs.
type ContextStore interface {
	GetContext(ctx context.Context, accountID, botID, siteOrigin string) (string, error)
	PutContext(ctx context.Context, accountID, botID, siteOrigin, remoteContextID string) error
}

// MemoryContextStore is a concurrency-safe in-memory ContextStore.
type MemoryContextStore struct {
	mu    sync.RWMutex
	items map[string]string
}

// NewMemoryContextStore returns an initialized MemoryContextStore.
func NewMemoryContextStore() *MemoryContextStore {
	return &MemoryContextStore{
		items: make(map[string]string),
	}
}

func contextStoreKey(accountID, botID, siteOrigin string) string {
	return strings.TrimSpace(accountID) + "\x00" + strings.TrimSpace(botID) + "\x00" + strings.ToLower(strings.TrimSpace(siteOrigin))
}

// GetContext returns the cached remote context ID for (accountID, botID, siteOrigin).
func (m *MemoryContextStore) GetContext(_ context.Context, accountID, botID, siteOrigin string) (string, error) {
	if m == nil || strings.TrimSpace(botID) == "" || strings.TrimSpace(siteOrigin) == "" {
		return "", nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.items[contextStoreKey(accountID, botID, siteOrigin)], nil
}

// PutContext stores remoteContextID for (accountID, botID, siteOrigin).
func (m *MemoryContextStore) PutContext(_ context.Context, accountID, botID, siteOrigin, remoteContextID string) error {
	if m == nil || strings.TrimSpace(botID) == "" || strings.TrimSpace(siteOrigin) == "" || strings.TrimSpace(remoteContextID) == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = make(map[string]string)
	}
	m.items[contextStoreKey(accountID, botID, siteOrigin)] = strings.TrimSpace(remoteContextID)
	return nil
}

// LatestContextFinder matches browserbackends.BrowserSessionRepo.FindLatestContext.
type LatestContextFinder interface {
	FindLatestContext(ctx context.Context, botID, siteOrigin string) (browserbackends.BrowserSessionRecord, error)
}

// RepoContextStore layers a LatestContextFinder (such as
// *browserbackends.BrowserSessionRepo) behind an in-memory cache so persistent
// remote_context_id reuse survives process restarts.
type RepoContextStore struct {
	finder LatestContextFinder
	cache  *MemoryContextStore
}

// NewRepoContextStore wraps finder with a local cache.
func NewRepoContextStore(finder LatestContextFinder) *RepoContextStore {
	return &RepoContextStore{
		finder: finder,
		cache:  NewMemoryContextStore(),
	}
}

// GetContext checks the in-memory cache first, then falls back to the database
// session repository for the latest persisted remote_context_id.
func (r *RepoContextStore) GetContext(ctx context.Context, accountID, botID, siteOrigin string) (string, error) {
	if r == nil || strings.TrimSpace(botID) == "" || strings.TrimSpace(siteOrigin) == "" {
		return "", nil
	}
	if cached, _ := r.cache.GetContext(ctx, accountID, botID, siteOrigin); cached != "" {
		return cached, nil
	}
	if r.finder == nil {
		return "", nil
	}
	lookupCtx := ctx
	if _, ok := ports.AccountFromContext(lookupCtx); !ok && strings.TrimSpace(accountID) != "" {
		lookupCtx = ports.WithAccount(lookupCtx, strings.TrimSpace(accountID))
	}
	rec, err := r.finder.FindLatestContext(lookupCtx, botID, siteOrigin)
	if err != nil {
		return "", nil
	}
	var ctxID string
	if rec.RemoteContextID != nil {
		ctxID = strings.TrimSpace(*rec.RemoteContextID)
	}
	if ctxID != "" {
		_ = r.cache.PutContext(ctx, accountID, botID, siteOrigin, ctxID)
	}
	return ctxID, nil
}

// PutContext updates the in-memory cache with the newly allocated remoteContextID.
func (r *RepoContextStore) PutContext(ctx context.Context, accountID, botID, siteOrigin, remoteContextID string) error {
	if r == nil {
		return nil
	}
	return r.cache.PutContext(ctx, accountID, botID, siteOrigin, remoteContextID)
}
