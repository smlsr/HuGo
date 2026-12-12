package prodcap

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// --- 1. ClientVersionPolicyRepo (global table: client_version_policies) ---

// ClientVersionPolicyRepo manages global client_version_policies rows and
// satisfies pkg/ports/prodcap.VersionPolicyStore.
type ClientVersionPolicyRepo struct {
	store *Store
}

var _ portprodcap.VersionPolicyStore = (*ClientVersionPolicyRepo)(nil)

func rowToClientVersionPolicy(r ClientVersionPolicyRow) portprodcap.ClientVersionPolicy {
	return portprodcap.ClientVersionPolicy{
		Platform:            portprodcap.Platform(r.Platform),
		MinSupportedVersion: r.MinSupportedVersion,
		RecommendedVersion:  r.RecommendedVersion,
		ForceUpdate:         r.ForceUpdate,
		UpdateURL:           r.UpdateURL,
		ReleaseNotesURL:     derefStr(r.ReleaseNotesURL),
		Message:             derefStr(r.Message),
		UpdatedBy:           r.UpdatedBy,
		UpdatedAt:           normalizeTime(r.UpdatedAt),
	}
}

// GetPolicy fetches the global policy for platform.
func (r *ClientVersionPolicyRepo) GetPolicy(ctx context.Context, platform portprodcap.Platform) (portprodcap.ClientVersionPolicy, error) {
	if !platform.Valid() {
		return portprodcap.ClientVersionPolicy{}, fmt.Errorf("%w: invalid platform %q", ports.ErrInvalidInput, platform)
	}
	var row ClientVersionPolicyRow
	err := r.store.dbFor(ctx).Where("platform = ?", string(platform)).First(&row).Error
	if err != nil {
		return portprodcap.ClientVersionPolicy{}, mapDBError(err)
	}
	return rowToClientVersionPolicy(row), nil
}

// UpsertPolicy inserts or updates the global policy for policy.Platform.
func (r *ClientVersionPolicyRepo) UpsertPolicy(ctx context.Context, policy portprodcap.ClientVersionPolicy) error {
	if !policy.Platform.Valid() {
		return fmt.Errorf("%w: invalid platform %q", ports.ErrInvalidInput, policy.Platform)
	}
	cmp, err := portprodcap.CompareVersions(policy.MinSupportedVersion, policy.RecommendedVersion)
	if err != nil {
		return err
	}
	if cmp > 0 {
		return fmt.Errorf("%w: min_supported_version %q cannot exceed recommended_version %q", ports.ErrInvalidInput, policy.MinSupportedVersion, policy.RecommendedVersion)
	}
	if strings.TrimSpace(policy.UpdateURL) == "" {
		return fmt.Errorf("%w: update_url is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(policy.UpdatedBy) == "" {
		return fmt.Errorf("%w: updated_by is required", ports.ErrInvalidInput)
	}
	updatedAt := normalizeTime(policy.UpdatedAt)
	if updatedAt.IsZero() {
		updatedAt = r.store.now()
	}

	row := ClientVersionPolicyRow{
		Platform:            string(policy.Platform),
		MinSupportedVersion: strings.TrimSpace(policy.MinSupportedVersion),
		RecommendedVersion:  strings.TrimSpace(policy.RecommendedVersion),
		ForceUpdate:         policy.ForceUpdate,
		UpdateURL:           strings.TrimSpace(policy.UpdateURL),
		ReleaseNotesURL:     ptrStr(policy.ReleaseNotesURL),
		Message:             ptrStr(policy.Message),
		UpdatedBy:           strings.TrimSpace(policy.UpdatedBy),
		UpdatedAt:           updatedAt,
	}

	err = r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "platform"}},
		DoUpdates: clause.Assignments(map[string]any{
			"min_supported_version": row.MinSupportedVersion,
			"recommended_version":   row.RecommendedVersion,
			"force_update":          row.ForceUpdate,
			"update_url":            row.UpdateURL,
			"release_notes_url":     row.ReleaseNotesURL,
			"message":               row.Message,
			"updated_by":            row.UpdatedBy,
			"updated_at":            row.UpdatedAt,
		}),
	}).Create(&row).Error
	if err != nil {
		return mapDBError(err)
	}
	r.store.logEvent(ctx, "", "", "", "ok", "client_version_policies", "upsert")
	return nil
}

// ListPolicies returns all configured global client version policies ordered by platform.
func (r *ClientVersionPolicyRepo) ListPolicies(ctx context.Context) ([]portprodcap.ClientVersionPolicy, error) {
	var rows []ClientVersionPolicyRow
	if err := r.store.dbFor(ctx).Order("platform ASC").Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	out := make([]portprodcap.ClientVersionPolicy, 0, len(rows))
	for _, row := range rows {
		out = append(out, rowToClientVersionPolicy(row))
	}
	return out, nil
}

// EvaluateClient evaluates clientVersion against the stored policy for platform.
func (r *ClientVersionPolicyRepo) EvaluateClient(ctx context.Context, platform portprodcap.Platform, clientVersion string) (portprodcap.ClientVersionEvaluation, error) {
	pol, err := r.GetPolicy(ctx, platform)
	if err != nil {
		return portprodcap.ClientVersionEvaluation{}, err
	}
	return portprodcap.EvaluatePolicy(pol, clientVersion)
}

// DeletePolicy deletes a platform policy row.
func (r *ClientVersionPolicyRepo) DeletePolicy(ctx context.Context, platform portprodcap.Platform) error {
	if !platform.Valid() {
		return fmt.Errorf("%w: invalid platform %q", ports.ErrInvalidInput, platform)
	}
	res := r.store.dbFor(ctx).Where("platform = ?", string(platform)).Delete(&ClientVersionPolicyRow{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, "", "", "", "ok", "client_version_policies", "delete")
	return nil
}

// --- 2. KnownConnectorDirectoryRepo (global table: known_connector_directory) ---

// KnownConnectorDirectoryRepo manages global signed connector directory entries.
type KnownConnectorDirectoryRepo struct {
	store *Store
}

var _ ports.Repo[KnownConnectorEntry] = (*KnownConnectorDirectoryRepo)(nil)

func (r *KnownConnectorDirectoryRepo) Get(ctx context.Context, id string) (KnownConnectorEntry, error) {
	if strings.TrimSpace(id) == "" {
		return KnownConnectorEntry{}, ports.ErrNotFound
	}
	var row KnownConnectorEntry
	if err := r.store.dbFor(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return KnownConnectorEntry{}, mapDBError(err)
	}
	return row, nil
}

func (r *KnownConnectorDirectoryRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[KnownConnectorEntry], error) {
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[KnownConnectorEntry]{}, err
	}
	q := r.store.dbFor(ctx).Model(&KnownConnectorEntry{})
	if v := opts.Filter["connector_kind"]; v != "" {
		q = q.Where("connector_kind = ?", v)
	}
	if v := opts.Filter["trust_tier"]; v != "" {
		q = q.Where("trust_tier = ?", v)
	}
	if v := opts.Filter["vendor_name"]; v != "" {
		q = q.Where("vendor_name = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []KnownConnectorEntry
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[KnownConnectorEntry]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[KnownConnectorEntry]{Items: rows, NextCursor: next}, nil
}

func (r *KnownConnectorDirectoryRepo) Put(ctx context.Context, v KnownConnectorEntry) error {
	v.ID = strings.TrimSpace(v.ID)
	if v.ID == "" {
		return fmt.Errorf("%w: id is required", ports.ErrInvalidInput)
	}
	v.DomainPattern = normalizeDomain(v.DomainPattern)
	v.VendorName = strings.TrimSpace(v.VendorName)
	v.EndpointURL = strings.TrimSpace(v.EndpointURL)
	v.Signature = strings.TrimSpace(v.Signature)
	if v.DomainPattern == "" || v.VendorName == "" || v.EndpointURL == "" || v.Signature == "" {
		return fmt.Errorf("%w: domain_pattern, vendor_name, endpoint_url, and signature are required", ports.ErrInvalidInput)
	}
	if !portprodcap.ConnectorKind(v.ConnectorKind).Valid() {
		return fmt.Errorf("%w: invalid connector_kind %q", ports.ErrInvalidInput, v.ConnectorKind)
	}
	if !portprodcap.ConnectorTransport(v.Transport).Valid() {
		return fmt.Errorf("%w: invalid transport %q", ports.ErrInvalidInput, v.Transport)
	}
	if !portprodcap.ConnectorAuthMethod(v.AuthMethod).Valid() {
		return fmt.Errorf("%w: invalid auth_method %q", ports.ErrInvalidInput, v.AuthMethod)
	}
	if !portprodcap.ConnectorTrustTier(v.TrustTier).Valid() {
		return fmt.Errorf("%w: invalid trust_tier %q", ports.ErrInvalidInput, v.TrustTier)
	}
	caps, err := normalizeJSON(v.Capabilities, "[]")
	if err != nil {
		return fmt.Errorf("%w: capabilities: %v", ports.ErrInvalidInput, err)
	}
	v.Capabilities = caps
	if v.UpdatedAt.IsZero() {
		v.UpdatedAt = r.store.now()
	} else {
		v.UpdatedAt = normalizeTime(v.UpdatedAt)
	}

	err = r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"domain_pattern": v.DomainPattern,
			"vendor_name":    v.VendorName,
			"connector_kind": v.ConnectorKind,
			"endpoint_url":   v.EndpointURL,
			"transport":      v.Transport,
			"auth_method":    v.AuthMethod,
			"trust_tier":     v.TrustTier,
			"capabilities":   v.Capabilities,
			"signature":      v.Signature,
			"updated_at":     v.UpdatedAt,
		}),
	}).Create(&v).Error
	if err != nil {
		return mapDBError(err)
	}
	r.store.logEvent(ctx, "", "", "", "ok", "known_connector_directory", "put")
	return nil
}

func (r *KnownConnectorDirectoryRepo) Delete(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ?", id).Delete(&KnownConnectorEntry{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, "", "", "", "ok", "known_connector_directory", "delete")
	return nil
}

// FindByDomain returns directory entries whose domain_pattern matches domain
// (exact match or leading "*." wildcard suffix match).
func (r *KnownConnectorDirectoryRepo) FindByDomain(ctx context.Context, domain string) ([]KnownConnectorEntry, error) {
	norm := normalizeDomain(domain)
	if norm == "" {
		return nil, fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	var all []KnownConnectorEntry
	if err := r.store.dbFor(ctx).Order("id ASC").Find(&all).Error; err != nil {
		return nil, mapDBError(err)
	}
	var out []KnownConnectorEntry
	for _, entry := range all {
		if matchDomainPattern(entry.DomainPattern, norm) {
			out = append(out, entry)
		}
	}
	return out, nil
}

func matchDomainPattern(pattern, domain string) bool {
	p := normalizeDomain(pattern)
	if p == domain {
		return true
	}
	if strings.HasPrefix(p, "*.") {
		suffix := p[1:] // ".example.com"
		return strings.HasSuffix(domain, suffix) && len(domain) > len(suffix)
	}
	return false
}
