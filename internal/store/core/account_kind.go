package core

import (
	"context"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// AccountKindPersonal marks a standalone personal workspace (`individual`).
	AccountKindPersonal = "personal"
	// AccountKindOrg marks a shared Team/Org account (`member`).
	AccountKindOrg = "org"

	// MembershipTypeIndividual classifies a standalone user not operating in a shared Org.
	MembershipTypeIndividual = "individual"
	// MembershipTypeMember classifies a user belonging to a shared Team/Org.
	MembershipTypeMember = "member"
)

// NormalizeAccountKind normalizes and validates `accounts.kind` (`personal` or `org`).
func NormalizeAccountKind(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", AccountKindPersonal:
		return AccountKindPersonal, true
	case AccountKindOrg:
		return AccountKindOrg, true
	default:
		return "", false
	}
}

// MembershipTypeForAccountKind maps an account kind to the explicit CR-030
// tenancy classification (`member` for `org`, `individual` for `personal`).
func MembershipTypeForAccountKind(kind string) string {
	if strings.EqualFold(strings.TrimSpace(kind), AccountKindOrg) {
		return MembershipTypeMember
	}
	return MembershipTypeIndividual
}

// GetAccountKind returns `accounts.kind` (`personal` or `org`) for accountID.
// On schemas created strictly from 0001_core.sql before migration 0027 added
// `accounts.kind`, it degrades safely to `personal`.
func (s *Store) GetAccountKind(ctx context.Context, accountID string) (string, error) {
	if s == nil || s.db == nil {
		return AccountKindPersonal, nil
	}
	id := strings.TrimSpace(accountID)
	if id == "" {
		return "", ports.ErrInvalidInput
	}
	var row struct {
		Kind string `gorm:"column:kind"`
	}
	err := s.dbFromCtx(ctx).Table("accounts").Select("kind").Where("id = ?", id).Take(&row).Error
	if err != nil {
		if isMissingKindColumnErr(err) {
			return AccountKindPersonal, nil
		}
		return "", mapDBError(err)
	}
	if norm, ok := NormalizeAccountKind(row.Kind); ok {
		return norm, nil
	}
	return AccountKindPersonal, nil
}

// ListAccountKinds returns a map of account_id -> kind (`personal` | `org`) for
// the requested account IDs (or all accounts when accountIDs is empty).
func (s *Store) ListAccountKinds(ctx context.Context, accountIDs []string) (map[string]string, error) {
	out := make(map[string]string)
	if s == nil || s.db == nil {
		return out, nil
	}
	q := s.dbFromCtx(ctx).Table("accounts").Select("id, kind")
	if len(accountIDs) > 0 {
		q = q.Where("id IN ?", accountIDs)
	}
	var rows []struct {
		ID   string `gorm:"column:id"`
		Kind string `gorm:"column:kind"`
	}
	if err := q.Find(&rows).Error; err != nil {
		if isMissingKindColumnErr(err) {
			return out, nil
		}
		return nil, mapDBError(err)
	}
	for _, r := range rows {
		id := trimBPChar(strings.TrimSpace(r.ID))
		kind, ok := NormalizeAccountKind(r.Kind)
		if !ok {
			kind = AccountKindPersonal
		}
		out[id] = kind
	}
	return out, nil
}

// SetAccountKind updates `accounts.kind` (`personal` or `org`) for accountID.
func (s *Store) SetAccountKind(ctx context.Context, accountID, kind string) error {
	if s == nil || s.db == nil {
		return ports.ErrInvalidInput
	}
	id := strings.TrimSpace(accountID)
	norm, ok := NormalizeAccountKind(kind)
	if id == "" || !ok {
		return ports.ErrInvalidInput
	}
	res := s.dbFromCtx(ctx).Table("accounts").Where("id = ?", id).Update("kind", norm)
	if res.Error != nil {
		if isMissingKindColumnErr(res.Error) {
			return nil
		}
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		var cnt int64
		if err := s.dbFromCtx(ctx).Table("accounts").Where("id = ?", id).Count(&cnt).Error; err != nil {
			return mapDBError(err)
		}
		if cnt == 0 {
			return ports.ErrNotFound
		}
	}
	return nil
}

func isMissingKindColumnErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such column: kind") ||
		strings.Contains(msg, `column "kind" does not exist`) ||
		strings.Contains(msg, "column kind does not exist")
}
