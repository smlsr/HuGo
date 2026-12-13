package platform

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// PolicyNotifier is the minimal post-commit hook on *authzenforcer.Enforcer to
// refresh in-memory policy state and broadcast PostgreSQL LISTEN/NOTIFY reloads.
type PolicyNotifier interface {
	ReloadPolicy(ctx context.Context) error
	NotifyChange(ctx context.Context) error
}

// StoreGrantSyncer synchronizes canonical `users` rows and Casbin `casbin_rule`
// wildcard platform bindings (`g, user:<id>, role:operator, *`) inside the same
// SQL transaction as `platform_admins` mutations.
type StoreGrantSyncer struct {
	store    *platformadmin.Store
	notifier PolicyNotifier
	clock    ports.Clock
}

var _ GrantSyncer = (*StoreGrantSyncer)(nil)

// NewStoreGrantSyncer constructs a GrantSyncer backed by platformadmin.Store's
// shared SQL handle (which shares the cloud DB with `users` and `casbin_rule`).
func NewStoreGrantSyncer(store *platformadmin.Store, notifier PolicyNotifier, clk ports.Clock) *StoreGrantSyncer {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &StoreGrantSyncer{
		store:    store,
		notifier: notifier,
		clock:    clk,
	}
}

// EnsurePlatformAdminUser looks up an existing `users` row by email or creates
// one inside the active SQL transaction when `users` is present in the schema.
// It fails closed with ErrUserIDEmailMismatch whenever a non-empty
// requestedUserID disagrees with an existing user's email/id mapping in either
// direction, preventing cross-user `role:operator` grants or PK collisions.
func (s *StoreGrantSyncer) EnsurePlatformAdminUser(ctx context.Context, email, displayName, requestedUserID string) (string, error) {
	reqUID := strings.TrimSpace(requestedUserID)
	if s == nil || s.store == nil {
		return reqUID, nil
	}
	tx := s.store.TxDB(ctx)
	if !s.store.HasTable(ctx, "users") {
		if reqUID != "" {
			if !isValidULID(reqUID) {
				return "", &ValidationError{
					Fields: []ValidationField{{
						Pointer: "/user_id",
						Message: "must be a valid 26-character Crockford Base32 ULID",
					}},
				}
			}
			return reqUID, nil
		}
		return platformadmin.NewULID(s.clock), nil
	}

	normEmail := strings.ToLower(strings.TrimSpace(email))
	var existing corestore.User
	err := tx.Where("LOWER(email) = ?", normEmail).First(&existing).Error
	if err == nil {
		existingID := strings.TrimSpace(existing.ID)
		if reqUID != "" && existingID != reqUID {
			return "", fmt.Errorf("%w: requested user_id does not match existing user for email", ErrUserIDEmailMismatch)
		}
		return existingID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", fmt.Errorf("platform: lookup user by email: %w", err)
	}

	if reqUID != "" {
		var existingByID corestore.User
		if idErr := tx.Where("id = ?", reqUID).First(&existingByID).Error; idErr == nil {
			return "", fmt.Errorf("%w: requested user_id already belongs to another user", ErrUserIDEmailMismatch)
		} else if !errors.Is(idErr, gorm.ErrRecordNotFound) {
			return "", fmt.Errorf("platform: lookup user by id: %w", idErr)
		}
		if !isValidULID(reqUID) {
			return "", &ValidationError{
				Fields: []ValidationField{{
					Pointer: "/user_id",
					Message: "must be a valid 26-character Crockford Base32 ULID",
				}},
			}
		}
	}

	uid := reqUID
	if uid == "" {
		uid = platformadmin.NewULID(s.clock)
	}
	now := time.Now().UTC()
	if s.clock != nil {
		now = s.clock.Now().UTC()
	}
	var dn *string
	if trimmed := strings.TrimSpace(displayName); trimmed != "" {
		dn = &trimmed
	}
	u := corestore.User{
		ID:          uid,
		Email:       normEmail,
		DisplayName: dn,
		AuthType:    "sso",
		Status:      "active",
		CreatedAt:   now.Truncate(time.Microsecond),
	}
	if err := tx.Create(&u).Error; err != nil {
		return "", fmt.Errorf("platform: create platform admin user: %w", err)
	}
	return uid, nil
}

// GrantPlatformOperator inserts the canonical Casbin grouping policy
// `g, user:<userID>, role:operator, *` idempotently inside the active SQL tx.
func (s *StoreGrantSyncer) GrantPlatformOperator(ctx context.Context, userID string) error {
	if s == nil || s.store == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	tx := s.store.TxDB(ctx)
	if !s.store.HasTable(ctx, "casbin_rule") {
		return nil
	}
	sub := authzenforcer.SubjectForUser(userID)
	roleSub := "role:" + platformadmin.CanonicalPlatformRole
	dom := authzenforcer.PlatformDomain

	var count int64
	if err := tx.Model(&corestore.CasbinRule{}).
		Where("ptype = ? AND v0 = ? AND v1 = ? AND v2 = ?", "g", sub, roleSub, dom).
		Count(&count).Error; err != nil {
		return fmt.Errorf("platform: check casbin platform grant: %w", err)
	}
	if count > 0 {
		return nil
	}
	rule := corestore.CasbinRule{
		PType: "g",
		V0:    strPtr(sub),
		V1:    strPtr(roleSub),
		V2:    strPtr(dom),
	}
	if err := tx.Create(&rule).Error; err != nil {
		return fmt.Errorf("platform: insert casbin platform grant: %w", err)
	}
	return nil
}

// RevokePlatformOperator removes all canonical `role:operator` Casbin bindings
// for `user:<userID>` across `*` and any `acct:*` domains (plus any matching
// `grants` rows) inside the active SQL transaction so revocation takes effect
// across all domains and survives `grants.Backfill`.
func (s *StoreGrantSyncer) RevokePlatformOperator(ctx context.Context, userID string) error {
	uid := strings.TrimSpace(userID)
	if s == nil || s.store == nil || uid == "" {
		return nil
	}
	tx := s.store.TxDB(ctx)
	if s.store.HasTable(ctx, "casbin_rule") {
		sub := authzenforcer.SubjectForUser(uid)
		roleSub := "role:" + platformadmin.CanonicalPlatformRole

		if err := tx.Where("ptype = ? AND v0 = ? AND v1 = ?", "g", sub, roleSub).
			Delete(&corestore.CasbinRule{}).Error; err != nil {
			return fmt.Errorf("platform: delete casbin platform grant: %w", err)
		}
	}
	if s.store.HasTable(ctx, "grants") {
		if err := tx.Where("user_id = ? AND role = ?", uid, platformadmin.CanonicalPlatformRole).
			Delete(&corestore.Grant{}).Error; err != nil {
			return fmt.Errorf("platform: delete platform operator grants: %w", err)
		}
	}
	return nil
}

// NotifyPolicyChanged triggers a best-effort post-commit Casbin policy reload
// and PostgreSQL LISTEN/NOTIFY broadcast across replicas.
func (s *StoreGrantSyncer) NotifyPolicyChanged(ctx context.Context) {
	if s == nil || s.notifier == nil {
		return
	}
	_ = s.notifier.ReloadPolicy(ctx)
	_ = s.notifier.NotifyChange(ctx)
}

func strPtr(v string) *string {
	s := v
	return &s
}

// isValidULID reports whether s is a canonical 26-character Crockford Base32
// ULID (first character '0'-'7', remaining 25 characters in 0-9A-HJKMNP-TV-Z).
func isValidULID(s string) bool {
	if len(s) != 26 {
		return false
	}
	if s[0] < '0' || s[0] > '7' {
		return false
	}
	for i := 1; i < 26; i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isUpper := c >= 'A' && c <= 'Z' && c != 'I' && c != 'L' && c != 'O' && c != 'U'
		if !isDigit && !isUpper {
			return false
		}
	}
	return true
}
