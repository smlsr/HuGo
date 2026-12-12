package accounts

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

type fakeTxConnPool struct {
	execQueries []string
	execArgs    [][]any
	execErr     error
	isTx        bool
}

func (f *fakeTxConnPool) PrepareContext(_ context.Context, _ string) (*sql.Stmt, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeTxConnPool) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.execQueries = append(f.execQueries, query)
	f.execArgs = append(f.execArgs, args)
	if f.execErr != nil {
		return nil, f.execErr
	}
	return nil, nil
}

func (f *fakeTxConnPool) QueryContext(_ context.Context, _ string, _ ...any) (*sql.Rows, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeTxConnPool) QueryRowContext(_ context.Context, _ string, _ ...any) *sql.Row {
	return nil
}

type fakeTxCommitterConnPool struct {
	*fakeTxConnPool
}

func (f fakeTxCommitterConnPool) Commit() error   { return nil }
func (f fakeTxCommitterConnPool) Rollback() error { return nil }

func TestPostgresAdvisoryXactLockCallbackRunsOnTxConnOnly(t *testing.T) {
	ctx := context.Background()
	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "cb-test.db"),
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := ensurePostgresAdvisoryLockCallback(store.DB()); err != nil {
		t.Fatalf("ensurePostgresAdvisoryLockCallback: %v", err)
	}
	// Idempotent second registration must succeed.
	if err := ensurePostgresAdvisoryLockCallback(store.DB()); err != nil {
		t.Fatalf("second ensurePostgresAdvisoryLockCallback: %v", err)
	}

	cb := store.DB().Callback().Query().Get(pgAdvisoryXactLockCallbackName)
	if cb == nil {
		t.Fatal("advisory xact lock callback not registered")
	}

	const acctID = "01J00000000000000000000001"
	wantKey := accountAdvisoryLockKey(acctID)

	// 1. Non-transaction ConnPool must NOT execute pg_advisory_xact_lock.
	nonTxPool := &fakeTxConnPool{}
	nonTxState := &pgAdvisoryXactLockState{key: wantKey}
	nonTxDB := &gorm.DB{
		Statement: &gorm.Statement{
			Context:  context.WithValue(ctx, pgAdvisoryXactLockKey{}, nonTxState),
			ConnPool: nonTxPool,
		},
	}
	cb(nonTxDB)
	if nonTxState.acquired || len(nonTxPool.execQueries) != 0 {
		t.Fatalf("non-tx pool unexpectedly ran xact lock: acquired=%v queries=%v", nonTxState.acquired, nonTxPool.execQueries)
	}

	// 2. Active transaction ConnPool executes SELECT pg_advisory_xact_lock($1) ONCE on the same tx conn.
	txPool := &fakeTxConnPool{isTx: true}
	txState := &pgAdvisoryXactLockState{key: wantKey}
	txDB := &gorm.DB{
		Statement: &gorm.Statement{
			Context:  context.WithValue(ctx, pgAdvisoryXactLockKey{}, txState),
			ConnPool: fakeTxCommitterConnPool{txPool},
		},
	}
	cb(txDB)
	cb(txDB) // Second call in same tx is a no-op because state.acquired is true.
	if !txState.acquired {
		t.Fatal("expected txState.acquired == true")
	}
	if len(txPool.execQueries) != 1 || txPool.execQueries[0] != "SELECT pg_advisory_xact_lock($1)" {
		t.Fatalf("execQueries = %v, want [SELECT pg_advisory_xact_lock($1)]", txPool.execQueries)
	}
	if len(txPool.execArgs[0]) != 1 || txPool.execArgs[0][0] != wantKey {
		t.Fatalf("execArgs = %v, want [%d]", txPool.execArgs[0], wantKey)
	}
	if txDB.Error != nil {
		t.Fatalf("unexpected txDB.Error: %v", txDB.Error)
	}

	// 3. ExecContext failure attaches error to txDB and leaves acquired == false.
	failPool := &fakeTxConnPool{execErr: errors.New("lock wait timeout")}
	failState := &pgAdvisoryXactLockState{key: wantKey}
	failDB := &gorm.DB{
		Config: &gorm.Config{},
		Statement: &gorm.Statement{
			Context:  context.WithValue(ctx, pgAdvisoryXactLockKey{}, failState),
			ConnPool: fakeTxCommitterConnPool{failPool},
		},
	}
	cb(failDB)
	if failState.acquired {
		t.Fatal("expected failState.acquired == false on exec error")
	}
	if failDB.Error == nil || !strings.Contains(failDB.Error.Error(), "lock wait timeout") {
		t.Fatalf("failDB.Error = %v, want lock wait timeout", failDB.Error)
	}
}

func TestGORMDeviceListerPropagatesErrorsAndHandlesMissingTable(t *testing.T) {
	ctx := context.Background()
	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "dev-lister.db"),
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	lister := newGORMDeviceLister(store.DB(), store.Dialect())

	// 1. Genuine missing devices table returns (nil, nil).
	ids, err := lister.ListAccountDeviceIDs(ctx, "01J00000000000000000000001")
	if err != nil || len(ids) != 0 {
		t.Fatalf("missing devices table = (%v, %v), want (nil, nil)", ids, err)
	}

	// 2. Canceled context MUST propagate error (never swallowed as missing table).
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := lister.ListAccountDeviceIDs(canceledCtx, "01J00000000000000000000001"); err == nil {
		t.Fatal("expected error on canceled context, got nil")
	}

	// 3. isMissingTableError matches PostgreSQL 42P01 and SQLite no-such-table only.
	if !isMissingTableError(&pgconn.PgError{Code: "42P01", Message: `relation "devices" does not exist`}) {
		t.Fatal("expected PostgreSQL 42P01 to match isMissingTableError")
	}
	if isMissingTableError(&pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}) {
		t.Fatal("statement timeout 57014 must NOT match isMissingTableError")
	}
	if isMissingTableError(context.DeadlineExceeded) {
		t.Fatal("context.DeadlineExceeded must NOT match isMissingTableError")
	}
}
