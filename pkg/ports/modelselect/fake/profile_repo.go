package fake

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

var _ modelselect.ModelProfileRepo = (*ModelProfileRepo)(nil)

type profileSlugKey struct {
	accountID   string
	scope       modelselect.ProfileScope
	botID       string
	ownerUserID string
	slug        string
}

// ProfileLockChecker reports whether a profile ID is currently referenced as
// locked_profile_id by an active policy in the caller's account.
type ProfileLockChecker interface {
	IsProfileLocked(ctx context.Context, profileID string) (bool, error)
}

// ModelProfileRepoOption configures a ModelProfileRepo fake.
type ModelProfileRepoOption func(*ModelProfileRepo)

// WithProfileLockChecker attaches a policy lock checker (such as
// *AccountModelPolicyRepo) so Delete refuses deleting locked profiles with
// modelselect.ErrProfileInUse.
func WithProfileLockChecker(checker ProfileLockChecker) ModelProfileRepoOption {
	return func(r *ModelProfileRepo) {
		r.lockChecker = checker
	}
}

// ModelProfileRepo is a thread-safe, tenant-isolated in-memory implementation
// of modelselect.ModelProfileRepo.
type ModelProfileRepo struct {
	mu          sync.RWMutex
	clock       ports.Clock
	lockChecker ProfileLockChecker
	items       map[string]map[string]modelselect.ModelProfile
	bySlug      map[profileSlugKey]string
}

// NewModelProfileRepo constructs an empty in-memory ModelProfileRepo.
func NewModelProfileRepo(clock ports.Clock, opts ...ModelProfileRepoOption) *ModelProfileRepo {
	if clock == nil {
		clock = ports.RealClock{}
	}
	r := &ModelProfileRepo{
		clock:  clock,
		items:  make(map[string]map[string]modelselect.ModelProfile),
		bySlug: make(map[profileSlugKey]string),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// Get retrieves an active profile by ID scoped to the caller's account.
func (r *ModelProfileRepo) Get(ctx context.Context, id string) (modelselect.ModelProfile, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return modelselect.ModelProfile{}, err
	}
	if strings.TrimSpace(id) == "" {
		return modelselect.ModelProfile{}, ports.ErrNotFound
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.items[acct][id]
	if !ok || item.DeletedAt != nil {
		return modelselect.ModelProfile{}, ports.ErrNotFound
	}
	return cloneProfile(item), nil
}

// GetBySlug retrieves an active profile by its natural scope key within the caller's account.
func (r *ModelProfileRepo) GetBySlug(ctx context.Context, scope modelselect.ProfileScope, botID, ownerUserID, slug string) (modelselect.ModelProfile, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return modelselect.ModelProfile{}, err
	}
	if !scope.Valid() || strings.TrimSpace(slug) == "" {
		return modelselect.ModelProfile{}, ports.ErrInvalidInput
	}
	key := makeProfileSlugKey(acct, scope, botID, ownerUserID, slug)
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.bySlug[key]
	if !ok {
		return modelselect.ModelProfile{}, ports.ErrNotFound
	}
	item, ok := r.items[acct][id]
	if !ok || item.DeletedAt != nil {
		return modelselect.ModelProfile{}, ports.ErrNotFound
	}
	return cloneProfile(item), nil
}

// List returns cursor-paginated active profiles owned by the caller's account sorted by ID.
func (r *ModelProfileRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[modelselect.ModelProfile], error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.Page[modelselect.ModelProfile]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[modelselect.ModelProfile]{}, err
	}

	r.mu.RLock()
	acctItems := r.items[acct]
	ids := make([]string, 0, len(acctItems))
	for id, item := range acctItems {
		if item.DeletedAt != nil {
			continue
		}
		if afterID != "" && id <= afterID {
			continue
		}
		if len(opts.Filter) > 0 && !matchProfileFilter(item, opts.Filter) {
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

	out := make([]modelselect.ModelProfile, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneProfile(acctItems[id]))
	}
	r.mu.RUnlock()

	var nextCursor string
	if hasMore && len(ids) > 0 {
		nextCursor = encodeCursor(ids[len(ids)-1])
	}
	return ports.Page[modelselect.ModelProfile]{
		Items:      out,
		NextCursor: nextCursor,
	}, nil
}

// ListVisible returns active profiles visible to actorUserID for optional botID.
func (r *ModelProfileRepo) ListVisible(ctx context.Context, actorUserID, botID string) ([]modelselect.ModelProfile, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return nil, err
	}
	actor := strings.TrimSpace(actorUserID)
	bot := strings.TrimSpace(botID)

	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []modelselect.ModelProfile
	for _, item := range r.items[acct] {
		if item.DeletedAt != nil {
			continue
		}
		switch item.Scope {
		case modelselect.ProfileScopeAccount:
			out = append(out, cloneProfile(item))
		case modelselect.ProfileScopeBot:
			if bot != "" && item.BotID == bot {
				out = append(out, cloneProfile(item))
			}
		case modelselect.ProfileScopeUser:
			if actor != "" && item.OwnerUserID == actor {
				out = append(out, cloneProfile(item))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Put inserts or replaces a profile in the caller's account.
func (r *ModelProfileRepo) Put(ctx context.Context, item modelselect.ModelProfile) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if err := modelselect.ValidateModelProfile(item); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.clock.Now().UTC()
	cp := normalizeProfile(acct, item, now)
	if cp.DeletedAt != nil && r.lockChecker != nil {
		locked, checkErr := r.lockChecker.IsProfileLocked(ctx, cp.ID)
		if checkErr != nil {
			return checkErr
		}
		if locked {
			return modelselect.ErrProfileInUse
		}
	}
	slugKey := makeProfileSlugKey(acct, cp.Scope, cp.BotID, cp.OwnerUserID, cp.Slug)
	if cp.DeletedAt == nil {
		if ownerID, exists := r.bySlug[slugKey]; exists && ownerID != cp.ID {
			return ports.ErrConflict
		}
	}

	if existing, exists := r.items[acct][cp.ID]; exists && existing.DeletedAt == nil {
		if cp.Version > 0 && cp.Version < existing.Version {
			return ports.ErrConflict
		}
		if cp.Version == 0 {
			cp.Version = existing.Version
		}
		if cp.CreatedAt.IsZero() {
			cp.CreatedAt = existing.CreatedAt
		}
		oldSlugKey := makeProfileSlugKey(acct, existing.Scope, existing.BotID, existing.OwnerUserID, existing.Slug)
		if oldSlugKey != slugKey || cp.DeletedAt != nil {
			delete(r.bySlug, oldSlugKey)
		}
	} else {
		if cp.Version == 0 {
			cp.Version = 1
		}
		if cp.CreatedAt.IsZero() {
			cp.CreatedAt = now
		}
	}

	if r.items[acct] == nil {
		r.items[acct] = make(map[string]modelselect.ModelProfile)
	}
	r.items[acct][cp.ID] = cp
	if cp.DeletedAt == nil {
		r.bySlug[slugKey] = cp.ID
	}
	return nil
}

// PutIfVersion performs an optimistic compare-and-swap write scoped to the caller's account.
func (r *ModelProfileRepo) PutIfVersion(ctx context.Context, item modelselect.ModelProfile, baseVersion int64) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if err := modelselect.ValidateModelProfile(item); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.clock.Now().UTC()
	cp := normalizeProfile(acct, item, now)
	if cp.DeletedAt != nil && r.lockChecker != nil {
		locked, checkErr := r.lockChecker.IsProfileLocked(ctx, cp.ID)
		if checkErr != nil {
			return checkErr
		}
		if locked {
			return modelselect.ErrProfileInUse
		}
	}
	slugKey := makeProfileSlugKey(acct, cp.Scope, cp.BotID, cp.OwnerUserID, cp.Slug)
	if cp.DeletedAt == nil {
		if ownerID, exists := r.bySlug[slugKey]; exists && ownerID != cp.ID {
			return ports.ErrConflict
		}
	}

	existing, exists := r.items[acct][cp.ID]
	active := exists && existing.DeletedAt == nil
	if !active {
		if baseVersion != 0 {
			return ports.ErrConflict
		}
		if cp.CreatedAt.IsZero() {
			cp.CreatedAt = now
		}
	} else {
		if existing.Version != baseVersion {
			return ports.ErrConflict
		}
		if cp.CreatedAt.IsZero() {
			cp.CreatedAt = existing.CreatedAt
		}
		oldSlugKey := makeProfileSlugKey(acct, existing.Scope, existing.BotID, existing.OwnerUserID, existing.Slug)
		if oldSlugKey != slugKey || cp.DeletedAt != nil {
			delete(r.bySlug, oldSlugKey)
		}
	}

	cp.Version = baseVersion + 1
	if r.items[acct] == nil {
		r.items[acct] = make(map[string]modelselect.ModelProfile)
	}
	r.items[acct][cp.ID] = cp
	if cp.DeletedAt == nil {
		r.bySlug[slugKey] = cp.ID
	}
	return nil
}

// Delete removes a profile from the caller's account, returning
// modelselect.ErrProfileInUse when referenced by an active policy's locked_profile_id.
func (r *ModelProfileRepo) Delete(ctx context.Context, id string) error {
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
	if !ok || existing.DeletedAt != nil {
		return ports.ErrNotFound
	}

	if r.lockChecker != nil {
		locked, checkErr := r.lockChecker.IsProfileLocked(ctx, id)
		if checkErr != nil {
			return checkErr
		}
		if locked {
			return modelselect.ErrProfileInUse
		}
	}

	oldSlugKey := makeProfileSlugKey(acct, existing.Scope, existing.BotID, existing.OwnerUserID, existing.Slug)
	delete(r.bySlug, oldSlugKey)
	delete(r.items[acct], id)
	return nil
}

func makeProfileSlugKey(acct string, scope modelselect.ProfileScope, botID, ownerUserID, slug string) profileSlugKey {
	owner := ""
	if scope == modelselect.ProfileScopeUser {
		owner = strings.TrimSpace(ownerUserID)
	}
	return profileSlugKey{
		accountID:   acct,
		scope:       scope,
		botID:       strings.TrimSpace(botID),
		ownerUserID: owner,
		slug:        strings.TrimSpace(slug),
	}
}

func normalizeProfile(acct string, item modelselect.ModelProfile, now time.Time) modelselect.ModelProfile {
	cp := cloneProfile(item)
	cp.AccountID = acct
	cp.OwnerUserID = strings.TrimSpace(cp.OwnerUserID)
	cp.BotID = strings.TrimSpace(cp.BotID)
	cp.Name = strings.TrimSpace(cp.Name)
	cp.Slug = strings.TrimSpace(cp.Slug)
	if !cp.CreatedAt.IsZero() {
		cp.CreatedAt = cp.CreatedAt.UTC()
	}
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = now.UTC()
	} else {
		cp.UpdatedAt = cp.UpdatedAt.UTC()
	}
	return cp
}

func cloneProfile(p modelselect.ModelProfile) modelselect.ModelProfile {
	cp := p
	if p.DeletedAt != nil {
		t := p.DeletedAt.UTC()
		cp.DeletedAt = &t
	}
	return cp
}

func matchProfileFilter(item modelselect.ModelProfile, filter map[string]string) bool {
	for k, v := range filter {
		switch k {
		case "scope":
			if string(item.Scope) != v {
				return false
			}
		case "bot_id":
			if item.BotID != v {
				return false
			}
		case "owner_user_id":
			if item.OwnerUserID != v {
				return false
			}
		case "slug":
			if item.Slug != v {
				return false
			}
		case "name":
			if item.Name != v {
				return false
			}
		case "is_default":
			if strconv.FormatBool(item.IsDefault) != v {
				return false
			}
		case "locked_by_org":
			if strconv.FormatBool(item.LockedByOrg) != v {
				return false
			}
		default:
			return false
		}
	}
	return true
}
