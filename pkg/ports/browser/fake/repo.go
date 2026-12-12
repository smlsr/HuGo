package fake

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// BackendConfigRepo is a thread-safe, tenant-isolated in-memory implementation of ports.BrowserBackendConfigRepo.
type BackendConfigRepo struct {
	mu      sync.RWMutex
	items   map[string]map[string]ports.BrowserBackendConfig
	secrets map[string]map[string][]byte
}

// NewBackendConfigRepo constructs an empty in-memory BackendConfigRepo.
func NewBackendConfigRepo() *BackendConfigRepo {
	return &BackendConfigRepo{
		items:   make(map[string]map[string]ports.BrowserBackendConfig),
		secrets: make(map[string]map[string][]byte),
	}
}

// Get implements ports.Repo[ports.BrowserBackendConfig].
func (r *BackendConfigRepo) Get(ctx context.Context, id string) (ports.BrowserBackendConfig, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserBackendConfig{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.BrowserBackendConfig{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.items[accountID][id]
	if !ok {
		return ports.BrowserBackendConfig{}, ports.ErrNotFound
	}
	return cloneBackendConfig(item), nil
}

// List implements ports.Repo[ports.BrowserBackendConfig].
func (r *BackendConfigRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[ports.BrowserBackendConfig], error) {
	if err := ctx.Err(); err != nil {
		return ports.Page[ports.BrowserBackendConfig]{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[ports.BrowserBackendConfig]{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	acctItems := r.items[accountID]
	ids := make([]string, 0, len(acctItems))
	for id, item := range acctItems {
		if !matchBackendFilter(item, opts.Filter) {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)

	start := 0
	if opts.Cursor != "" {
		if idx, err := strconv.Atoi(opts.Cursor); err == nil && idx >= 0 {
			start = idx
		} else {
			return ports.Page[ports.BrowserBackendConfig]{}, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
		}
	}
	if start > len(ids) {
		start = len(ids)
	}
	limit := opts.NormalizeLimit()
	end := start + limit
	var nextCursor string
	if end < len(ids) {
		nextCursor = strconv.Itoa(end)
	} else {
		end = len(ids)
	}

	out := make([]ports.BrowserBackendConfig, 0, end-start)
	for _, id := range ids[start:end] {
		out = append(out, cloneBackendConfig(acctItems[id]))
	}
	return ports.Page[ports.BrowserBackendConfig]{
		Items:      out,
		NextCursor: nextCursor,
	}, nil
}

// Put implements ports.Repo[ports.BrowserBackendConfig].
func (r *BackendConfigRepo) Put(ctx context.Context, item ports.BrowserBackendConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		return fmt.Errorf("%w: backend id is required", ports.ErrInvalidInput)
	}
	if err := ports.ValidateBrowserBackendConfig(item); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.items[accountID] == nil {
		r.items[accountID] = make(map[string]ports.BrowserBackendConfig)
	}
	cp := cloneBackendConfig(item)
	cp.AccountID = accountID
	if len(r.secrets[accountID][cp.ID]) > 0 {
		cp.HasSecret = true
	}
	r.items[accountID][cp.ID] = cp
	return nil
}

// PutIfVersion implements ports.VersionedRepo[ports.BrowserBackendConfig].
func (r *BackendConfigRepo) PutIfVersion(ctx context.Context, item ports.BrowserBackendConfig, baseVersion int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		return fmt.Errorf("%w: backend id is required", ports.ErrInvalidInput)
	}
	if err := ports.ValidateBrowserBackendConfig(item); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, exists := r.items[accountID][item.ID]
	if !exists {
		if baseVersion != 0 {
			return ports.ErrConflict
		}
	} else if existing.Version != baseVersion {
		return ports.ErrConflict
	}
	if r.items[accountID] == nil {
		r.items[accountID] = make(map[string]ports.BrowserBackendConfig)
	}
	cp := cloneBackendConfig(item)
	cp.AccountID = accountID
	cp.Version = baseVersion + 1
	if len(r.secrets[accountID][cp.ID]) > 0 {
		cp.HasSecret = true
	}
	r.items[accountID][cp.ID] = cp
	return nil
}

// Delete implements ports.Repo[ports.BrowserBackendConfig].
func (r *BackendConfigRepo) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[accountID][id]; !ok {
		return ports.ErrNotFound
	}
	delete(r.items[accountID], id)
	delete(r.secrets[accountID], id)
	return nil
}

// ListByKind implements ports.BrowserBackendConfigRepo.
func (r *BackendConfigRepo) ListByKind(ctx context.Context, kind ports.BrowserBackendKind) ([]ports.BrowserBackendConfig, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []ports.BrowserBackendConfig
	for _, item := range r.items[accountID] {
		if item.Kind == kind {
			out = append(out, cloneBackendConfig(item))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// SetEncryptedSecret implements ports.BrowserBackendConfigRepo.
func (r *BackendConfigRepo) SetEncryptedSecret(ctx context.Context, id string, ciphertext []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.items[accountID][id]
	if !ok {
		return ports.ErrNotFound
	}
	if r.secrets[accountID] == nil {
		r.secrets[accountID] = make(map[string][]byte)
	}
	if len(ciphertext) == 0 {
		delete(r.secrets[accountID], id)
		item.HasSecret = false
	} else {
		r.secrets[accountID][id] = append([]byte(nil), ciphertext...)
		item.HasSecret = true
	}
	r.items[accountID][id] = item
	return nil
}

// GetEncryptedSecret implements ports.BrowserBackendConfigRepo.
func (r *BackendConfigRepo) GetEncryptedSecret(ctx context.Context, id string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if _, ok := r.items[accountID][id]; !ok {
		return nil, ports.ErrNotFound
	}
	ct, ok := r.secrets[accountID][id]
	if !ok || len(ct) == 0 {
		return nil, ports.ErrNotFound
	}
	return append([]byte(nil), ct...), nil
}

func matchBackendFilter(item ports.BrowserBackendConfig, filter map[string]string) bool {
	for k, v := range filter {
		switch k {
		case "kind":
			if string(item.Kind) != v {
				return false
			}
		case "enabled":
			if strconv.FormatBool(item.Enabled) != v {
				return false
			}
		case "runs_on":
			if string(item.RunsOn) != v {
				return false
			}
		}
	}
	return true
}

func cloneBackendConfig(c ports.BrowserBackendConfig) ports.BrowserBackendConfig {
	cp := c
	if c.Config != nil {
		cp.Config = maps.Clone(c.Config)
	}
	if c.LastProbedAt != nil {
		t := *c.LastProbedAt
		cp.LastProbedAt = &t
	}
	return cp
}

// RoutingRepo is a thread-safe, tenant-isolated in-memory implementation of ports.BrowserRoutingRepo.
type RoutingRepo struct {
	mu          sync.RWMutex
	orgPolicies map[string]ports.BrowserRoutingPolicy
	botPolicies map[string]map[string]ports.BrowserRoutingPolicy
	policyOwner map[string]string
	rules       map[string]map[string][]ports.BrowserRoutingRule
}

// NewRoutingRepo constructs an empty in-memory RoutingRepo.
func NewRoutingRepo() *RoutingRepo {
	return &RoutingRepo{
		orgPolicies: make(map[string]ports.BrowserRoutingPolicy),
		botPolicies: make(map[string]map[string]ports.BrowserRoutingPolicy),
		policyOwner: make(map[string]string),
		rules:       make(map[string]map[string][]ports.BrowserRoutingRule),
	}
}

// GetOrgPolicy implements ports.BrowserRoutingRepo.
func (r *RoutingRepo) GetOrgPolicy(ctx context.Context) (ports.BrowserRoutingPolicy, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserRoutingPolicy{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.BrowserRoutingPolicy{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.orgPolicies[accountID]
	if !ok {
		return ports.BrowserRoutingPolicy{}, ports.ErrNotFound
	}
	return cloneRoutingPolicy(p), nil
}

// PutOrgPolicy implements ports.BrowserRoutingRepo.
func (r *RoutingRepo) PutOrgPolicy(ctx context.Context, policy ports.BrowserRoutingPolicy, baseVersion int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if err := ports.ValidateBrowserRoutingPolicy(policy); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, exists := r.orgPolicies[accountID]
	if !exists {
		if baseVersion != 0 {
			return ports.ErrConflict
		}
	} else if existing.Version != baseVersion {
		return ports.ErrConflict
	}
	cp := cloneRoutingPolicy(policy)
	cp.AccountID = accountID
	cp.BotID = ""
	if cp.ID == "" {
		cp.ID = "pol-org-" + accountID
	}
	if owner, owned := r.policyOwner[cp.ID]; owned && owner != accountID {
		return ports.ErrConflict
	}
	cp.Version = baseVersion + 1
	r.orgPolicies[accountID] = cp
	r.policyOwner[cp.ID] = accountID
	return nil
}

// GetBotPolicy implements ports.BrowserRoutingRepo.
func (r *RoutingRepo) GetBotPolicy(ctx context.Context, botID string) (ports.BrowserRoutingPolicy, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserRoutingPolicy{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.BrowserRoutingPolicy{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.botPolicies[accountID][botID]
	if !ok {
		return ports.BrowserRoutingPolicy{}, ports.ErrNotFound
	}
	return cloneRoutingPolicy(p), nil
}

// PutBotPolicy implements ports.BrowserRoutingRepo.
func (r *RoutingRepo) PutBotPolicy(ctx context.Context, policy ports.BrowserRoutingPolicy, baseVersion int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(policy.BotID) == "" {
		return fmt.Errorf("%w: bot_id is required for bot routing policy", ports.ErrInvalidInput)
	}
	if err := ports.ValidateBrowserRoutingPolicy(policy); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, exists := r.botPolicies[accountID][policy.BotID]
	if !exists {
		if baseVersion != 0 {
			return ports.ErrConflict
		}
	} else if existing.Version != baseVersion {
		return ports.ErrConflict
	}
	cp := cloneRoutingPolicy(policy)
	cp.AccountID = accountID
	if cp.ID == "" {
		cp.ID = "pol-bot-" + accountID + "-" + cp.BotID
	}
	if owner, owned := r.policyOwner[cp.ID]; owned && owner != accountID {
		return ports.ErrConflict
	}
	cp.Version = baseVersion + 1
	if r.botPolicies[accountID] == nil {
		r.botPolicies[accountID] = make(map[string]ports.BrowserRoutingPolicy)
	}
	r.botPolicies[accountID][cp.BotID] = cp
	r.policyOwner[cp.ID] = accountID
	return nil
}

// DeleteBotPolicy implements ports.BrowserRoutingRepo.
func (r *RoutingRepo) DeleteBotPolicy(ctx context.Context, botID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.botPolicies[accountID][botID]
	if !ok {
		return ports.ErrNotFound
	}
	delete(r.botPolicies[accountID], botID)
	delete(r.rules[accountID], p.ID)
	delete(r.policyOwner, p.ID)
	return nil
}

// ListRules implements ports.BrowserRoutingRepo.
func (r *RoutingRepo) ListRules(ctx context.Context, policyID string) ([]ports.BrowserRoutingRule, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if owner, ok := r.policyOwner[policyID]; !ok || owner != accountID {
		return nil, ports.ErrNotFound
	}
	stored := r.rules[accountID][policyID]
	out := make([]ports.BrowserRoutingRule, len(stored))
	for i, rule := range stored {
		out[i] = cloneRoutingRule(rule)
	}
	return out, nil
}

// ReplaceRules implements ports.BrowserRoutingRepo.
func (r *RoutingRepo) ReplaceRules(ctx context.Context, policyID string, rules []ports.BrowserRoutingRule) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		if err := ports.ValidateBrowserRoutingRule(rule); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if owner, ok := r.policyOwner[policyID]; !ok || owner != accountID {
		return ports.ErrNotFound
	}
	cp := make([]ports.BrowserRoutingRule, len(rules))
	for i, rule := range rules {
		c := cloneRoutingRule(rule)
		c.AccountID = accountID
		c.PolicyID = policyID
		cp[i] = c
	}
	sort.Slice(cp, func(i, j int) bool {
		if cp[i].Priority != cp[j].Priority {
			return cp[i].Priority < cp[j].Priority
		}
		return cp[i].ID < cp[j].ID
	})
	if r.rules[accountID] == nil {
		r.rules[accountID] = make(map[string][]ports.BrowserRoutingRule)
	}
	r.rules[accountID][policyID] = cp
	return nil
}

func cloneRoutingPolicy(p ports.BrowserRoutingPolicy) ports.BrowserRoutingPolicy {
	cp := p
	if len(p.BackendOrder) > 0 {
		cp.BackendOrder = append([]ports.BrowserBackendKind(nil), p.BackendOrder...)
	}
	return cp
}

func cloneRoutingRule(r ports.BrowserRoutingRule) ports.BrowserRoutingRule {
	cp := r
	if len(r.BackendOrder) > 0 {
		cp.BackendOrder = append([]ports.BrowserBackendKind(nil), r.BackendOrder...)
	}
	return cp
}
