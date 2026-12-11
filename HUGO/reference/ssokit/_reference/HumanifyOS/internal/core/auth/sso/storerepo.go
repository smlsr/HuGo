package sso

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"bitbucket.org/ttec/humanifyos/internal/core/auth"
	"bitbucket.org/ttec/humanifyos/internal/core/store"
	"bitbucket.org/ttec/humanifyos/pkg/common/models"
)

// StoreRepo is Repo over internal/core/store.
type StoreRepo struct {
	S *store.Store
}

var _ Repo = StoreRepo{}

var _ PartySource = StoreRepo{}

func (r StoreRepo) accounts() auth.StoreRepo { return auth.StoreRepo{S: r.S} }

func (r StoreRepo) accountsOf(ctx context.Context, ids []string) ([]auth.Account, error) {
	out := make([]auth.Account, 0, len(ids))
	for _, id := range ids {
		a, err := r.accounts().Account(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// AccountBySubject implements Repo.
func (r StoreRepo) AccountBySubject(ctx context.Context, idp, subject string) (auth.Account, error) {
	var ids []string
	err := r.S.WithAdmin(ctx, func(_ context.Context, tx *gorm.DB) error {
		return tx.Model(&models.CoreUserAuth{}).
			Where("auth_type = 'sso' AND idp = ? AND idp_subject = ?", idp, subject).Limit(1).Pluck("user_id", &ids).Error
	})
	if err != nil {
		return auth.Account{}, err
	}
	if len(ids) == 0 {
		return auth.Account{}, store.ErrNotFound
	}
	return r.accounts().Account(ctx, ids[0])
}

// AccountsByLogin implements Repo.
func (r StoreRepo) AccountsByLogin(ctx context.Context, idp, login string) ([]auth.Account, error) {
	var ids []string
	err := r.S.WithAdmin(ctx, func(_ context.Context, tx *gorm.DB) error {
		return tx.Table("core_user_auth AS a").Joins("JOIN core_user u ON u.user_id = a.user_id").
			Where("a.auth_type = 'sso' AND (a.idp IS NULL OR a.idp = ?)", idp).
			Where("lower(u.sso_login) = lower(?) OR lower(u.email) = lower(?)", login, login).
			Order("u.user_id").Pluck("u.user_id", &ids).Error
	})
	if err != nil {
		return nil, err
	}
	return r.accountsOf(ctx, ids)
}

// Account implements Repo.
func (r StoreRepo) Account(ctx context.Context, userID string) (auth.Account, error) {
	return r.accounts().Account(ctx, userID)
}

// BindSubject implements Repo.
func (r StoreRepo) BindSubject(ctx context.Context, userID, idp, subject string, c models.CoreChangeLog) (bool, error) {
	bound := false
	err := r.S.WithAdmin(ctx, func(ctx context.Context, tx *gorm.DB) error {
		res := tx.Exec(`UPDATE core_user_auth SET idp = ?, idp_subject = ?
			WHERE user_id = ? AND auth_type = 'sso' AND (idp_subject IS NULL OR idp_subject = '')`, idp, subject, userID)
		if res.Error != nil {
			return res.Error
		}
		if bound = res.RowsAffected > 0; !bound {
			return nil
		}
		_, err := r.S.AppendChange(ctx, c)
		return err
	})
	return bound, err
}

// GroupRoles implements Repo.
func (r StoreRepo) GroupRoles(ctx context.Context, enterpriseID, idp string, groups []string) ([]models.CoreSSOGroupRole, error) {
	if len(groups) == 0 {
		return nil, nil
	}
	rows, err := r.S.ListSSOGroupRoles(ctx, enterpriseID, idp, groups...)
	if err != nil || len(rows) > 0 || idp != "sso" {
		return rows, err
	}
	return r.S.ListSSOGroupRoles(ctx, enterpriseID, "", groups...)
}

// ApplySync implements Repo.
func (r StoreRepo) ApplySync(ctx context.Context, plan SyncPlan) error {
	return r.S.WithAdmin(ctx, func(ctx context.Context, tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM core_user_sso_group WHERE user_id = ? AND idp = ?", plan.UserID, plan.IDP).Error; err != nil {
			return err
		}
		for _, g := range plan.Groups {
			row := models.CoreUserSSOGroup{UserID: plan.UserID, Idp: plan.IDP, GroupName: g}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
		}
		for _, g := range plan.Remove {
			if err := tx.Exec("DELETE FROM core_user_role WHERE grant_id = ?", g.GrantID).Error; err != nil {
				return err
			}
		}
		for _, g := range plan.Add {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&g).Error; err != nil {
				return err
			}
		}
		for _, c := range plan.Changes {
			if _, err := r.S.AppendChange(ctx, c); err != nil {
				return err
			}
		}
		return nil
	})
}

// TouchLogin implements Repo.
func (r StoreRepo) TouchLogin(ctx context.Context, userID string, at time.Time) error {
	return r.S.WithAdmin(ctx, func(_ context.Context, tx *gorm.DB) error {
		return tx.Exec("UPDATE core_user_auth SET last_login_at = ? WHERE user_id = ?", at, userID).Error
	})
}

// TenantEnterprise implements Repo.
func (r StoreRepo) TenantEnterprise(ctx context.Context, tid string) (string, error) {
	return r.accounts().TenantEnterprise(ctx, tid)
}

// EnabledIssuer is the enabled core_oidc_provider row for idp, as the validator's lookup.
// No row (and a store with no database) is ok false and a nil error, so CORE_OIDC_ISSUERS still applies.
func (r StoreRepo) EnabledIssuer(ctx context.Context, idp string) (IssuerConfig, bool, error) {
	if r.S == nil {
		return IssuerConfig{}, false, nil
	}
	row, err := r.S.EnabledOIDCByIDP(ctx, idp)
	if errors.Is(err, store.ErrNotFound) {
		return IssuerConfig{}, false, nil
	}
	if err != nil {
		return IssuerConfig{}, false, err
	}
	claim := row.GroupsClaim
	if claim == "" {
		claim = DefaultGroupsClaim
	}
	return IssuerConfig{Issuer: row.Issuer, Audience: row.Audience, GroupsClaim: claim}, true, nil
}

// Party is the enabled provider row for idp. No row is ErrProviderUnavailable.
func (r StoreRepo) Party(ctx context.Context, idp string) (Party, error) {
	if r.S == nil {
		return Party{}, ErrProviderUnavailable
	}
	row, err := r.S.EnabledOIDCByIDP(ctx, idp)
	if errors.Is(err, store.ErrNotFound) {
		return Party{}, ErrProviderUnavailable
	}
	if err != nil {
		return Party{}, err
	}
	if row.Issuer == "" || row.Audience == "" {
		return Party{}, ErrProviderUnavailable
	}
	var ref string
	if row.SecretRef != nil {
		ref = *row.SecretRef
	}
	return Party{
		IDP: row.IDP, Issuer: row.Issuer, ClientID: row.Audience,
		Scopes: append([]string(nil), row.Scopes...), RedirectURIs: append([]string(nil), row.RedirectURIs...),
		SecretRef: ref,
	}, nil
}

// TeamLOB implements Repo.
func (r StoreRepo) TeamLOB(ctx context.Context, tid, teamID string) (models.CoreLob, error) {
	return r.accounts().TeamLOB(ctx, tid, teamID)
}

// AppendChange implements Repo.
func (r StoreRepo) AppendChange(ctx context.Context, c models.CoreChangeLog) error {
	_, err := r.S.AppendChange(ctx, c)
	return err
}
