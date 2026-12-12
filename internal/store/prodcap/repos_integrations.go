package prodcap

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// --- 12. IntegrationDomainPolicyRepo (tenant + bot, RLS: integration_domain_policies) ---

// IntegrationDomainPolicyRepo manages tenant-scoped digital-vs-browser domain routing policies.
type IntegrationDomainPolicyRepo struct {
	store *Store
}

var _ ports.Repo[IntegrationDomainPolicy] = (*IntegrationDomainPolicyRepo)(nil)

func (r *IntegrationDomainPolicyRepo) Get(ctx context.Context, id string) (IntegrationDomainPolicy, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return IntegrationDomainPolicy{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return IntegrationDomainPolicy{}, ports.ErrNotFound
	}
	var row IntegrationDomainPolicy
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return IntegrationDomainPolicy{}, mapDBError(err)
	}
	return row, nil
}

// LookupByDomain resolves the most specific domain routing policy for (account, botID, domain),
// preferring a bot-scoped policy over an account-wide (bot_id IS NULL) policy.
func (r *IntegrationDomainPolicyRepo) LookupByDomain(ctx context.Context, botID, domain string) (IntegrationDomainPolicy, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return IntegrationDomainPolicy{}, err
	}
	norm := normalizeDomain(domain)
	if norm == "" {
		return IntegrationDomainPolicy{}, fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	if botID != "" {
		var botRow IntegrationDomainPolicy
		err := r.store.dbFor(ctx).
			Where("account_id = ? AND bot_id = ? AND domain = ?", acct, botID, norm).
			First(&botRow).Error
		if err == nil {
			return botRow, nil
		}
		if mapped := mapDBError(err); !errors.Is(mapped, ports.ErrNotFound) {
			return IntegrationDomainPolicy{}, mapped
		}
	}
	var acctRow IntegrationDomainPolicy
	if err := r.store.dbFor(ctx).
		Where("account_id = ? AND bot_id IS NULL AND domain = ?", acct, norm).
		First(&acctRow).Error; err != nil {
		return IntegrationDomainPolicy{}, mapDBError(err)
	}
	return acctRow, nil
}

func (r *IntegrationDomainPolicyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[IntegrationDomainPolicy], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[IntegrationDomainPolicy]{}, err
	}
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[IntegrationDomainPolicy]{}, err
	}
	q := r.store.dbFor(ctx).Model(&IntegrationDomainPolicy{}).Where("account_id = ?", acct)
	if v := opts.Filter["domain"]; v != "" {
		q = q.Where("domain = ?", normalizeDomain(v))
	}
	if v := opts.Filter["bot_id"]; v != "" {
		q = q.Where("bot_id = ?", v)
	}
	if v := opts.Filter["routing_mode"]; v != "" {
		q = q.Where("routing_mode = ?", v)
	}
	if v := opts.Filter["reason"]; v != "" {
		q = q.Where("reason = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []IntegrationDomainPolicy
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[IntegrationDomainPolicy]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[IntegrationDomainPolicy]{Items: rows, NextCursor: next}, nil
}

func (r *IntegrationDomainPolicyRepo) Put(ctx context.Context, v IntegrationDomainPolicy) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if v.ID == "" {
		v.ID = NewULID()
	}
	if err := validateChar26("id", v.ID, true); err != nil {
		return err
	}
	if err := validateChar26Ptr("bot_id", v.BotID); err != nil {
		return err
	}
	v.Domain = normalizeDomain(v.Domain)
	if v.Domain == "" {
		return fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	if !portprodcap.RoutingMode(v.RoutingMode).Valid() {
		return fmt.Errorf("%w: invalid routing_mode %q", ports.ErrInvalidInput, v.RoutingMode)
	}
	if strings.TrimSpace(v.UpdatedBy) == "" {
		return fmt.Errorf("%w: updated_by is required", ports.ErrInvalidInput)
	}
	if v.DeniedConnectors, err = normalizeJSON(v.DeniedConnectors, "[]"); err != nil {
		return fmt.Errorf("%w: denied_connectors: %v", ports.ErrInvalidInput, err)
	}
	if v.ApprovedConnectors, err = normalizeJSON(v.ApprovedConnectors, "[]"); err != nil {
		return fmt.Errorf("%w: approved_connectors: %v", ports.ErrInvalidInput, err)
	}
	v.AccountID = acct
	if v.UpdatedAt.IsZero() {
		v.UpdatedAt = r.store.now()
	} else {
		v.UpdatedAt = normalizeTime(v.UpdatedAt)
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"bot_id":              v.BotID,
			"domain":              v.Domain,
			"routing_mode":        v.RoutingMode,
			"denied_connectors":   v.DeniedConnectors,
			"approved_connectors": v.ApprovedConnectors,
			"reason":              v.Reason,
			"updated_by":          v.UpdatedBy,
			"updated_at":          v.UpdatedAt,
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "integration_domain_policies.account_id = ?", Vars: []any{acct}},
			},
		},
	}).Create(&v)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: integration_domain_policy owned by another tenant", ports.ErrConflict)
	}
	r.store.logEvent(ctx, acct, derefStr(v.BotID), "", "ok", "integration_domain_policies", "put")
	return nil
}

func (r *IntegrationDomainPolicyRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&IntegrationDomainPolicy{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "integration_domain_policies", "delete")
	return nil
}

// --- 13. DiscoveredIntegrationRepo (tenant + bot, RLS: discovered_integrations) ---

// DiscoveredIntegrationRepo manages tenant-scoped cached discovery results.
type DiscoveredIntegrationRepo struct {
	store *Store
}

var _ ports.Repo[DiscoveredIntegration] = (*DiscoveredIntegrationRepo)(nil)

func (r *DiscoveredIntegrationRepo) Get(ctx context.Context, id string) (DiscoveredIntegration, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return DiscoveredIntegration{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return DiscoveredIntegration{}, ports.ErrNotFound
	}
	var row DiscoveredIntegration
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return DiscoveredIntegration{}, mapDBError(err)
	}
	return row, nil
}

func (r *DiscoveredIntegrationRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[DiscoveredIntegration], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[DiscoveredIntegration]{}, err
	}
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[DiscoveredIntegration]{}, err
	}
	q := r.store.dbFor(ctx).Model(&DiscoveredIntegration{}).Where("account_id = ?", acct)
	if v := opts.Filter["domain"]; v != "" {
		q = q.Where("domain = ?", normalizeDomain(v))
	}
	if v := opts.Filter["protocol"]; v != "" {
		q = q.Where("protocol = ?", v)
	}
	if v := opts.Filter["status"]; v != "" {
		q = q.Where("status = ?", v)
	}
	if v := opts.Filter["endpoint_url"]; v != "" {
		q = q.Where("endpoint_url = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []DiscoveredIntegration
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[DiscoveredIntegration]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[DiscoveredIntegration]{Items: rows, NextCursor: next}, nil
}

// ListByDomain returns non-expired (or all if activeAt.IsZero()) discovered
// integrations for domain within the caller's tenant.
func (r *DiscoveredIntegrationRepo) ListByDomain(ctx context.Context, domain string, activeAt time.Time) ([]DiscoveredIntegration, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	norm := normalizeDomain(domain)
	if norm == "" {
		return nil, fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	q := r.store.dbFor(ctx).Where("account_id = ? AND domain = ?", acct, norm)
	if !activeAt.IsZero() {
		q = q.Where("expires_at > ?", normalizeTime(activeAt))
	}
	var rows []DiscoveredIntegration
	if err := q.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

// PruneExpired deletes expired discovered_integrations rows within the caller's tenant.
func (r *DiscoveredIntegrationRepo) PruneExpired(ctx context.Context, before time.Time) (int64, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return 0, err
	}
	if before.IsZero() {
		before = r.store.now()
	} else {
		before = normalizeTime(before)
	}
	res := r.store.dbFor(ctx).
		Where("account_id = ? AND expires_at <= ?", acct, before).
		Delete(&DiscoveredIntegration{})
	if res.Error != nil {
		return 0, mapDBError(res.Error)
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "discovered_integrations", "prune_expired")
	return res.RowsAffected, nil
}

func (r *DiscoveredIntegrationRepo) Put(ctx context.Context, v DiscoveredIntegration) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if v.ID == "" {
		v.ID = NewULID()
	}
	if err := validateChar26("id", v.ID, true); err != nil {
		return err
	}
	v.Domain = normalizeDomain(v.Domain)
	if v.Domain == "" || strings.TrimSpace(v.EndpointURL) == "" || strings.TrimSpace(v.TrustTier) == "" {
		return fmt.Errorf("%w: domain, endpoint_url, and trust_tier are required", ports.ErrInvalidInput)
	}
	if !portprodcap.DiscoveryProtocol(v.Protocol).Valid() {
		return fmt.Errorf("%w: invalid protocol %q", ports.ErrInvalidInput, v.Protocol)
	}
	if !portprodcap.DiscoveryStatus(v.Status).Valid() {
		return fmt.Errorf("%w: invalid status %q", ports.ErrInvalidInput, v.Status)
	}
	if v.Metadata, err = normalizeJSON(v.Metadata, "{}"); err != nil {
		return fmt.Errorf("%w: metadata: %v", ports.ErrInvalidInput, err)
	}
	now := r.store.now()
	v.AccountID = acct
	if v.DiscoveredAt.IsZero() {
		v.DiscoveredAt = now
	} else {
		v.DiscoveredAt = normalizeTime(v.DiscoveredAt)
	}
	if v.ExpiresAt.IsZero() {
		v.ExpiresAt = v.DiscoveredAt.Add(15 * time.Minute)
	} else {
		v.ExpiresAt = normalizeTime(v.ExpiresAt)
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"domain":          v.Domain,
			"protocol":        v.Protocol,
			"endpoint_url":    v.EndpointURL,
			"origin_verified": v.OriginVerified,
			"dnssec_valid":    v.DNSSECValid,
			"trust_tier":      v.TrustTier,
			"status":          v.Status,
			"metadata":        v.Metadata,
			"discovered_at":   v.DiscoveredAt,
			"expires_at":      v.ExpiresAt,
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "discovered_integrations.account_id = ?", Vars: []any{acct}},
			},
		},
	}).Create(&v)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: discovered_integration owned by another tenant", ports.ErrConflict)
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "discovered_integrations", "put")
	return nil
}

func (r *DiscoveredIntegrationRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&DiscoveredIntegration{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "discovered_integrations", "delete")
	return nil
}
