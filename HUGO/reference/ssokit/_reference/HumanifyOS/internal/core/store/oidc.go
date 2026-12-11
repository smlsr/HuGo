package store

import (
	"context"
	"errors"
	"time"

	"github.com/lib/pq"
	"gorm.io/gorm"

	"bitbucket.org/ttec/humanifyos/pkg/lib/util/ulid"
)

// OIDCProvider is one core_oidc_provider row. Audience is the OIDC client id (the id_token
// audience). SecretRef is a Secret Manager reference and is never part of an API response.
// There is no client-secret column.
type OIDCProvider struct {
	ID           string         `gorm:"column:id;primaryKey" json:"id"`
	EnterpriseID string         `gorm:"column:enterprise_id" json:"enterprise_id"`
	ClientID     *string        `gorm:"column:client_id" json:"client_id,omitempty"`
	IDP          string         `gorm:"column:idp" json:"idp"`
	Issuer       string         `gorm:"column:issuer" json:"issuer"`
	Audience     string         `gorm:"column:audience" json:"audience"`
	Scopes       pq.StringArray `gorm:"column:scopes;type:text[]" json:"scopes"`
	GroupsClaim  string         `gorm:"column:groups_claim" json:"groups_claim"`
	RedirectURIs pq.StringArray `gorm:"column:redirect_uris;type:text[]" json:"redirect_uris"`
	SecretRef    *string        `gorm:"column:secret_ref" json:"-"`
	SecretSet    bool           `gorm:"column:secret_set" json:"secret_set"`
	Enabled      bool           `gorm:"column:enabled" json:"enabled"`
	CreatedAt    time.Time      `gorm:"column:created_at" json:"-"`
	UpdatedAt    time.Time      `gorm:"column:updated_at" json:"-"`
}

// TableName is the migration's table.
func (OIDCProvider) TableName() string { return "core_oidc_provider" }

// ErrNoDatabase is a provider call made with no database.
var ErrNoDatabase = errors.New("store: database is not configured")

func (s *Store) noDB() error {
	if s == nil || s.db == nil {
		return ErrNoDatabase
	}
	return nil
}

// ListOIDCProviders returns every provider row, oldest first.
func (s *Store) ListOIDCProviders(ctx context.Context) ([]OIDCProvider, error) {
	if err := s.noDB(); err != nil {
		return nil, err
	}
	var rows []OIDCProvider
	err := s.WithAdmin(ctx, func(_ context.Context, tx *gorm.DB) error {
		return tx.Order("created_at, id").Find(&rows).Error
	})
	return rows, classify(err)
}

// GetOIDCProvider returns the row id, or ErrNotFound.
func (s *Store) GetOIDCProvider(ctx context.Context, id string) (OIDCProvider, error) {
	if err := s.noDB(); err != nil {
		return OIDCProvider{}, err
	}
	var row OIDCProvider
	err := s.WithAdmin(ctx, func(_ context.Context, tx *gorm.DB) error {
		return tx.Where("id = ?", id).Take(&row).Error
	})
	if err != nil {
		return OIDCProvider{}, classify(err)
	}
	return row, nil
}

// CreateOIDCProvider inserts row. An empty ID is filled with a ULID.
func (s *Store) CreateOIDCProvider(ctx context.Context, row OIDCProvider) (OIDCProvider, error) {
	if err := s.noDB(); err != nil {
		return OIDCProvider{}, err
	}
	if row.ID == "" {
		row.ID = ulid.New()
	}
	now := time.Now().UTC()
	if row.CreatedAt.IsZero() {
		row.CreatedAt = now
	}
	row.UpdatedAt = now
	if row.Scopes == nil {
		row.Scopes = pq.StringArray{}
	}
	if row.RedirectURIs == nil {
		row.RedirectURIs = pq.StringArray{}
	}
	err := s.WithAdmin(ctx, func(_ context.Context, tx *gorm.DB) error {
		return tx.Create(&row).Error
	})
	if err != nil {
		return OIDCProvider{}, classify(err)
	}
	return row, nil
}

// PatchOIDCProvider updates the named columns of id and returns the row. Unknown id is ErrNotFound.
func (s *Store) PatchOIDCProvider(ctx context.Context, id string, fields map[string]any) (OIDCProvider, error) {
	if err := s.noDB(); err != nil {
		return OIDCProvider{}, err
	}
	if len(fields) == 0 {
		return s.GetOIDCProvider(ctx, id)
	}
	fields["updated_at"] = time.Now().UTC()
	var row OIDCProvider
	err := s.WithAdmin(ctx, func(_ context.Context, tx *gorm.DB) error {
		res := tx.Model(&OIDCProvider{}).Where("id = ?", id).Updates(fields)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return tx.Where("id = ?", id).Take(&row).Error
	})
	if err != nil {
		return OIDCProvider{}, classify(err)
	}
	return row, nil
}

// EnabledOIDCByIDP returns the one enabled row for idp. None, a store with no database, or a
// database where migration 0040 has not created core_oidc_provider (SQLSTATE 42P01) is ErrNotFound,
// so a caller can fall through to CORE_OIDC_ISSUERS. Any other database error is returned.
func (s *Store) EnabledOIDCByIDP(ctx context.Context, idp string) (OIDCProvider, error) {
	if s == nil || s.db == nil {
		return OIDCProvider{}, ErrNotFound
	}
	var row OIDCProvider
	err := s.WithAdmin(ctx, func(_ context.Context, tx *gorm.DB) error {
		return tx.Where("idp = ? AND enabled", idp).Take(&row).Error
	})
	if err != nil {
		if errors.Is(classify(err), ErrNotFound) || missingOIDCRelation(err) {
			return OIDCProvider{}, ErrNotFound
		}
		return OIDCProvider{}, classify(err)
	}
	return row, nil
}

// missingOIDCRelation reports PostgreSQL undefined_table (42P01). That is migration 0040 not
// applied yet, which login treats as no provider row.
func missingOIDCRelation(err error) bool {
	var st sqlStater
	return errors.As(err, &st) && st.SQLState() == "42P01"
}
