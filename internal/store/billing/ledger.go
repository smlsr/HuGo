package billing

import (
	"context"
	"errors"
	"log/slog"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// BalanceLedger implements ports.BalanceLedger with single-transaction row
// locking (SELECT ... FOR UPDATE on Postgres; serialized connection on SQLite).
type BalanceLedger struct {
	store *Store
}

// Reserve atomically locks the context account's credit_balances row and
// reserves amountMicros (> 0) from available balance (balance_micros - reserved_micros).
// Returns ports.ErrInsufficientBalance when the account has no balance row or
// insufficient available credit.
func (l *BalanceLedger) Reserve(ctx context.Context, amountMicros int64) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if amountMicros <= 0 {
		return ports.ErrInvalidInput
	}

	err = l.runTx(ctx, func(tx *gorm.DB) error {
		bal, found, err := l.lockBalanceRow(tx, acct)
		if err != nil {
			return err
		}
		if !found {
			return ports.ErrInsufficientBalance
		}
		if bal.ReservedMicros < 0 || bal.BalanceMicros <= bal.ReservedMicros {
			return ports.ErrInsufficientBalance
		}
		available := bal.BalanceMicros - bal.ReservedMicros
		if available < amountMicros {
			return ports.ErrInsufficientBalance
		}
		nextReserved, ok := safeAddInt64(bal.ReservedMicros, amountMicros)
		if !ok {
			return ports.ErrInsufficientBalance
		}
		return tx.Model(&CreditBalance{}).
			Where("account_id = ?", acct).
			Updates(map[string]any{
				"reserved_micros": nextReserved,
				"updated_at":      l.store.nowUTC(),
			}).Error
	})
	if err != nil {
		if errors.Is(err, ports.ErrInsufficientBalance) {
			l.store.logEvent(ctx, slog.LevelInfo, acct, "", "reserve_insufficient")
		}
		return mapDBError(err)
	}
	l.store.logEvent(ctx, slog.LevelInfo, acct, "", "reserved")
	return nil
}

// Settle atomically locks the context account's credit_balances row, releases
// reservedMicros (>= 0) from reserved_micros, and debits actualMicros (>= 0)
// from balance_micros. Returns ports.ErrConflict if reservedMicros exceeds the
// currently reserved amount.
func (l *BalanceLedger) Settle(ctx context.Context, reservedMicros, actualMicros int64) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if reservedMicros < 0 || actualMicros < 0 {
		return ports.ErrInvalidInput
	}

	err = l.runTx(ctx, func(tx *gorm.DB) error {
		bal, found, err := l.lockBalanceRow(tx, acct)
		if err != nil {
			return err
		}
		if !found {
			if reservedMicros > 0 {
				return ports.ErrConflict
			}
			if actualMicros == 0 {
				return nil
			}
			return ports.ErrNotFound
		}
		if bal.ReservedMicros < reservedMicros {
			return ports.ErrConflict
		}
		nextBalance, ok := safeSubInt64(bal.BalanceMicros, actualMicros)
		if !ok {
			return ports.ErrInvalidInput
		}
		nextReserved := bal.ReservedMicros - reservedMicros
		return tx.Model(&CreditBalance{}).
			Where("account_id = ?", acct).
			Updates(map[string]any{
				"balance_micros":  nextBalance,
				"reserved_micros": nextReserved,
				"updated_at":      l.store.nowUTC(),
			}).Error
	})
	if err != nil {
		return mapDBError(err)
	}
	l.store.logEvent(ctx, slog.LevelInfo, acct, "", "settled")
	return nil
}

// Release atomically locks the context account's credit_balances row and frees
// amountMicros (> 0) of a previously held reservation without debiting
// balance_micros. Returns ports.ErrConflict if amountMicros exceeds reserved_micros.
func (l *BalanceLedger) Release(ctx context.Context, amountMicros int64) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if amountMicros <= 0 {
		return ports.ErrInvalidInput
	}

	err = l.runTx(ctx, func(tx *gorm.DB) error {
		bal, found, err := l.lockBalanceRow(tx, acct)
		if err != nil {
			return err
		}
		if !found || bal.ReservedMicros < amountMicros {
			return ports.ErrConflict
		}
		nextReserved := bal.ReservedMicros - amountMicros
		return tx.Model(&CreditBalance{}).
			Where("account_id = ?", acct).
			Updates(map[string]any{
				"reserved_micros": nextReserved,
				"updated_at":      l.store.nowUTC(),
			}).Error
	})
	if err != nil {
		return mapDBError(err)
	}
	l.store.logEvent(ctx, slog.LevelInfo, acct, "", "released")
	return nil
}

// Credit atomically adds amountMicros (> 0) to the context account's credit
// balance, creating the credit_balances row if one does not exist yet.
func (l *BalanceLedger) Credit(ctx context.Context, amountMicros int64) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if amountMicros <= 0 {
		return ports.ErrInvalidInput
	}

	err = l.runTx(ctx, func(tx *gorm.DB) error {
		bal, found, err := l.lockBalanceRow(tx, acct)
		if err != nil {
			return err
		}
		now := l.store.nowUTC()
		if !found {
			row := CreditBalance{
				AccountID:      acct,
				BalanceMicros:  amountMicros,
				ReservedMicros: 0,
				UpdatedAt:      now,
			}
			return tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{{Name: "account_id"}},
				DoUpdates: clause.Assignments(map[string]any{
					"balance_micros": gorm.Expr("credit_balances.balance_micros + ?", amountMicros),
					"updated_at":     now,
				}),
			}).Create(&row).Error
		}
		nextBalance, ok := safeAddInt64(bal.BalanceMicros, amountMicros)
		if !ok {
			return ports.ErrInvalidInput
		}
		return tx.Model(&CreditBalance{}).
			Where("account_id = ?", acct).
			Updates(map[string]any{
				"balance_micros": nextBalance,
				"updated_at":     now,
			}).Error
	})
	if err != nil {
		return mapDBError(err)
	}
	l.store.logEvent(ctx, slog.LevelInfo, acct, "", "credited")
	return nil
}

// GetBalance retrieves the context account's current credit_balances row.
func (l *BalanceLedger) GetBalance(ctx context.Context) (CreditBalance, error) {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return CreditBalance{}, err
	}
	var row CreditBalance
	if err := l.store.dbFor(ctx).Where("account_id = ?", acct).Take(&row).Error; err != nil {
		return CreditBalance{}, mapDBError(err)
	}
	return normalizeCreditBalance(row), nil
}

func (l *BalanceLedger) runTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	if activeTx, ok := l.store.inActiveTx(ctx); ok {
		return fn(activeTx.WithContext(ctx))
	}
	return l.store.db.WithContext(ctx).Transaction(fn)
}

func (l *BalanceLedger) lockBalanceRow(tx *gorm.DB, accountID string) (CreditBalance, bool, error) {
	q := tx.Where("account_id = ?", accountID)
	if l.store.dialect == DialectPostgres {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var bal CreditBalance
	err := q.Take(&bal).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return CreditBalance{}, false, nil
	}
	if err != nil {
		return CreditBalance{}, false, err
	}
	return normalizeCreditBalance(bal), true, nil
}
