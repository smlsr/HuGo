package sso

import (
	"context"
	"time"

	"bitbucket.org/ttec/humanifyos/internal/core/auth"
	"bitbucket.org/ttec/humanifyos/pkg/common/models"
)

// Repo is what the SSO login reads and writes. A missing row is store.ErrNotFound. *StoreRepo is
// the Postgres implementation; tests use an in-memory one.
type Repo interface {
	// AccountBySubject reads the account whose core_user_auth holds (idp, subject).
	AccountBySubject(ctx context.Context, idp, subject string) (auth.Account, error)
	// AccountsByLogin lists the accounts of auth_type sso whose sso_login or e-mail is login
	// (case-insensitive) and whose idp is idp or not yet set, active or not.
	AccountsByLogin(ctx context.Context, idp, login string) ([]auth.Account, error)
	// Account reads one account.
	Account(ctx context.Context, userID string) (auth.Account, error)
	// BindSubject sets idp and idp_subject on an account whose subject is still empty and writes
	// the audit row c in the same transaction; false when another login bound it first.
	BindSubject(ctx context.Context, userID, idp, subject string, c models.CoreChangeLog) (bool, error)
	// GroupRoles lists the core_sso_group_role mappings of enterpriseID for idp and any of groups.
	GroupRoles(ctx context.Context, enterpriseID, idp string, groups []string) ([]models.CoreSSOGroupRole, error)
	// ApplySync replaces the user's core_user_sso_group rows at plan.IDP, adds plan.Add, removes
	// plan.Remove and appends plan.Changes, all in one transaction.
	ApplySync(ctx context.Context, plan SyncPlan) error
	// TouchLogin stamps core_user_auth.last_login_at.
	TouchLogin(ctx context.Context, userID string, at time.Time) error
	// TenantEnterprise reads the enterprise_id of the Client whose tenant is tid.
	TenantEnterprise(ctx context.Context, tid string) (string, error)
	// TeamLOB reads the LOB of a team of tenant tid.
	TeamLOB(ctx context.Context, tid, teamID string) (models.CoreLob, error)
	// AppendChange writes one core_change_log row.
	AppendChange(ctx context.Context, c models.CoreChangeLog) error
}
