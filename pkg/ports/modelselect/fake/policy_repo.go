// Package fake provides deterministic, concurrency-safe in-memory fakes for
// every port defined in pkg/ports/modelselect using injectable ports.Clock.
package fake

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

var _ modelselect.AccountModelPolicyRepo = (*AccountModelPolicyRepo)(nil)

type policyScopeKey struct {
	accountID string
	botID     string
	roleName  string
}

// AccountModelPolicyRepo is a thread-safe, tenant-isolated in-memory
// implementation of modelselect.AccountModelPolicyRepo.
type AccountModelPolicyRepo struct {
	mu      sync.RWMutex
	clock   ports.Clock
	items   map[string]map[string]modelselect.AccountModelPolicy
	byScope map[policyScopeKey]string
}

// NewAccountModelPolicyRepo constructs an empty in-memory AccountModelPolicyRepo.
func NewAccountModelPolicyRepo(clock ports.Clock) *AccountModelPolicyRepo {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &AccountModelPolicyRepo{
		clock:   clock,
		items:   make(map[string]map[string]modelselect.AccountModelPolicy),
		byScope: make(map[policyScopeKey]string),
	}
}

// Get retrieves a policy by ID scoped to the caller's account.
func (r *AccountModelPolicyRepo) Get(ctx context.Context, id string) (modelselect.AccountModelPolicy, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return modelselect.AccountModelPolicy{}, err
	}
	if strings.TrimSpace(id) == "" {
		return modelselect.AccountModelPolicy{}, ports.ErrNotFound
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.items[acct][id]
	if !ok {
		return modelselect.AccountModelPolicy{}, ports.ErrNotFound
	}
	return clonePolicy(item), nil
}

// List returns cursor-paginated policies owned by the caller's account sorted by ID.
func (r *AccountModelPolicyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[modelselect.AccountModelPolicy], error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.Page[modelselect.AccountModelPolicy]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[modelselect.AccountModelPolicy]{}, err
	}

	r.mu.RLock()
	acctItems := r.items[acct]
	ids := make([]string, 0, len(acctItems))
	for id, item := range acctItems {
		if afterID != "" && id <= afterID {
			continue
		}
		if len(opts.Filter) > 0 && !matchPolicyFilter(item, opts.Filter) {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)

	limit := opts.NormalizeLimit()
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}

	out := make([]modelselect.AccountModelPolicy, 0, len(ids))
	for _, id := range ids {
		out = append(out, clonePolicy(acctItems[id]))
	}
	r.mu.RUnlock()

	var nextCursor string
	if hasMore && len(ids) > 0 {
		nextCursor = encodeCursor(ids[len(ids)-1])
	}
	return ports.Page[modelselect.AccountModelPolicy]{
		Items:      out,
		NextCursor: nextCursor,
	}, nil
}

// Put inserts or replaces a policy in the caller's account.
func (r *AccountModelPolicyRepo) Put(ctx context.Context, item modelselect.AccountModelPolicy) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if err := modelselect.ValidateAccountModelPolicy(item); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	cp := normalizePolicy(acct, item, r.clock)
	scopeKey := policyScopeKey{accountID: acct, botID: cp.BotID, roleName: cp.RoleName}
	if ownerID, exists := r.byScope[scopeKey]; exists && ownerID != cp.ID {
		return ports.ErrConflict
	}

	if existing, exists := r.items[acct][cp.ID]; exists {
		if cp.Version > 0 && cp.Version < existing.Version {
			return ports.ErrConflict
		}
		if cp.Version == 0 {
			cp.Version = existing.Version
		}
		oldScope := policyScopeKey{accountID: acct, botID: existing.BotID, roleName: existing.RoleName}
		if oldScope != scopeKey {
			delete(r.byScope, oldScope)
		}
	} else if cp.Version == 0 {
		cp.Version = 1
	}

	if r.items[acct] == nil {
		r.items[acct] = make(map[string]modelselect.AccountModelPolicy)
	}
	r.items[acct][cp.ID] = cp
	r.byScope[scopeKey] = cp.ID
	return nil
}

// PutIfVersion performs an optimistic compare-and-swap write scoped to the caller's account.
func (r *AccountModelPolicyRepo) PutIfVersion(ctx context.Context, item modelselect.AccountModelPolicy, baseVersion int64) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if err := modelselect.ValidateAccountModelPolicy(item); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	cp := normalizePolicy(acct, item, r.clock)
	scopeKey := policyScopeKey{accountID: acct, botID: cp.BotID, roleName: cp.RoleName}
	if ownerID, exists := r.byScope[scopeKey]; exists && ownerID != cp.ID {
		return ports.ErrConflict
	}

	existing, exists := r.items[acct][cp.ID]
	if !exists {
		if baseVersion != 0 {
			return ports.ErrConflict
		}
	} else if existing.Version != baseVersion {
		return ports.ErrConflict
	}

	if exists {
		oldScope := policyScopeKey{accountID: acct, botID: existing.BotID, roleName: existing.RoleName}
		if oldScope != scopeKey {
			delete(r.byScope, oldScope)
		}
	}

	cp.Version = baseVersion + 1
	if r.items[acct] == nil {
		r.items[acct] = make(map[string]modelselect.AccountModelPolicy)
	}
	r.items[acct][cp.ID] = cp
	r.byScope[scopeKey] = cp.ID
	return nil
}

// Delete removes a policy by ID from the caller's account.
func (r *AccountModelPolicyRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, ok := r.items[acct][id]
	if !ok {
		return ports.ErrNotFound
	}
	delete(r.items[acct], id)
	delete(r.byScope, policyScopeKey{accountID: acct, botID: existing.BotID, roleName: existing.RoleName})
	return nil
}

// GetAccountDefault returns the account-wide default policy (bot_id="" and role_name="").
func (r *AccountModelPolicyRepo) GetAccountDefault(ctx context.Context) (modelselect.AccountModelPolicy, error) {
	return r.GetByScope(ctx, "", "")
}

// GetByScope returns the exact policy matching (botID, roleName) in the caller's account.
func (r *AccountModelPolicyRepo) GetByScope(ctx context.Context, botID, roleName string) (modelselect.AccountModelPolicy, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return modelselect.AccountModelPolicy{}, err
	}
	key := policyScopeKey{
		accountID: acct,
		botID:     strings.TrimSpace(botID),
		roleName:  strings.ToLower(strings.TrimSpace(roleName)),
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.byScope[key]
	if !ok {
		return modelselect.AccountModelPolicy{}, ports.ErrNotFound
	}
	item, ok := r.items[acct][id]
	if !ok {
		return modelselect.AccountModelPolicy{}, ports.ErrNotFound
	}
	return clonePolicy(item), nil
}

// ResolveEffectivePolicy computes the strictest-wins intersection of the account
// default, role override, bot override, and bot+role override for the caller's account.
func (r *AccountModelPolicyRepo) ResolveEffectivePolicy(ctx context.Context, botID, roleName string) (modelselect.EffectiveModelPolicy, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return modelselect.EffectiveModelPolicy{}, err
	}
	normBot := strings.TrimSpace(botID)
	normRole := strings.ToLower(strings.TrimSpace(roleName))

	r.mu.RLock()
	var layers []modelselect.AccountModelPolicy
	appendLayer := func(b, role string) {
		id, ok := r.byScope[policyScopeKey{accountID: acct, botID: b, roleName: role}]
		if !ok {
			return
		}
		if item, exists := r.items[acct][id]; exists {
			layers = append(layers, clonePolicy(item))
		}
	}

	// Precedence order: broadest -> narrowest.
	appendLayer("", "")
	if normRole != "" {
		appendLayer("", normRole)
	}
	if normBot != "" {
		appendLayer(normBot, "")
	}
	if normBot != "" && normRole != "" {
		appendLayer(normBot, normRole)
	}
	r.mu.RUnlock()

	return modelselect.IntersectPolicies(acct, normBot, normRole, layers...), nil
}

// IsProfileLocked reports whether profileID is referenced as locked_profile_id
// by any policy row in the caller's account.
func (r *AccountModelPolicyRepo) IsProfileLocked(ctx context.Context, profileID string) (bool, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return false, err
	}
	target := strings.TrimSpace(profileID)
	if target == "" {
		return false, nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, p := range r.items[acct] {
		if p.LockedProfileID == target {
			return true, nil
		}
	}
	return false, nil
}

func normalizePolicy(acct string, item modelselect.AccountModelPolicy, clock ports.Clock) modelselect.AccountModelPolicy {
	cp := clonePolicy(item)
	cp.AccountID = acct
	cp.BotID = strings.TrimSpace(cp.BotID)
	cp.RoleName = strings.ToLower(strings.TrimSpace(cp.RoleName))
	cp.LockedProfileID = strings.TrimSpace(cp.LockedProfileID)
	cp.DefaultCloudModel = strings.TrimSpace(cp.DefaultCloudModel)
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = clock.Now().UTC()
	} else {
		cp.UpdatedAt = cp.UpdatedAt.UTC()
	}
	return cp
}

func clonePolicy(p modelselect.AccountModelPolicy) modelselect.AccountModelPolicy {
	cp := p
	if p.AllowedModes != nil {
		cp.AllowedModes = slices.Clone(p.AllowedModes)
	}
	if p.AllowedCloudModels != nil {
		cp.AllowedCloudModels = slices.Clone(p.AllowedCloudModels)
	}
	if p.AllowedLocalProviders != nil {
		cp.AllowedLocalProviders = slices.Clone(p.AllowedLocalProviders)
	}
	return cp
}

func matchPolicyFilter(item modelselect.AccountModelPolicy, filter map[string]string) bool {
	for k, v := range filter {
		switch k {
		case "bot_id":
			if item.BotID != v {
				return false
			}
		case "role_name":
			if item.RoleName != strings.ToLower(strings.TrimSpace(v)) {
				return false
			}
		case "lock_mode":
			if string(item.LockMode) != v {
				return false
			}
		case "locked_profile_id":
			if item.LockedProfileID != v {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func requireAccount(ctx context.Context) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return ports.RequireAccount(ctx)
}

func encodeCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeCursor(cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(b) == 0 {
		return "", fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	return string(b), nil
}
