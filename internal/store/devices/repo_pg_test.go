//go:build db

package devices_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
)

var (
	pgBaseOnce sync.Once
	pgBaseDSN  string
	pgBaseErr  error
	pgCleanup  func()
)

func TestMain(m *testing.M) {
	code := func() int {
		defer func() {
			if pgCleanup != nil {
				pgCleanup()
			}
		}()
		return m.Run()
	}()
	os.Exit(code)
}

func resolvePostgresBaseDSN() (string, error) {
	pgBaseOnce.Do(func() {
		if explicit := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")); explicit != "" {
			if err := pingPostgres(explicit, 5*time.Second); err != nil {
				pgBaseErr = fmt.Errorf("TEST_DATABASE_URL (%s) unreachable: %w", migrate.RedactDSN(explicit), err)
				return
			}
			pgBaseDSN = explicit
			return
		}

		// Reuse local Compose Postgres (make up) when already running.
		const composeDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
		if err := pingPostgres(composeDSN, 2*time.Second); err == nil {
			pgBaseDSN = composeDSN
			return
		}

		// Clean-checkout fallback: launch an ephemeral postgres:17-alpine container
		// bound strictly to loopback on a kernel-assigned port.
		if _, err := exec.LookPath("docker"); err != nil {
			pgBaseErr = errors.New("no reachable Postgres (set TEST_DATABASE_URL or start docker)")
			return
		}
		var randBytes [4]byte
		_, _ = rand.Read(randBytes[:])
		cname := "hugo-devices-pgtest-" + hex.EncodeToString(randBytes[:])

		out, err := exec.Command("docker", "run", "-d", "--rm",
			"--name", cname,
			"-e", "POSTGRES_USER=hugo",
			"-e", "POSTGRES_PASSWORD=hugo",
			"-e", "POSTGRES_DB=hugo",
			"-p", "127.0.0.1:0:5432",
			"postgres:17-alpine",
		).CombinedOutput()
		if err != nil {
			pgBaseErr = fmt.Errorf("start ephemeral postgres:17-alpine container: %v (%s)", err, strings.TrimSpace(string(out)))
			return
		}
		pgCleanup = func() {
			_ = exec.Command("docker", "rm", "-f", cname).Run()
		}

		portOut, err := exec.Command("docker", "port", cname, "5432/tcp").CombinedOutput()
		if err != nil {
			pgCleanup()
			pgCleanup = nil
			pgBaseErr = fmt.Errorf("inspect postgres container port: %v (%s)", err, strings.TrimSpace(string(portOut)))
			return
		}
		addr := strings.TrimSpace(strings.Split(strings.TrimSpace(string(portOut)), "\n")[0])
		dsn := fmt.Sprintf("postgres://hugo:hugo@%s/hugo?sslmode=disable", addr)

		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if err := pingPostgres(dsn, 1*time.Second); err == nil {
				pgBaseDSN = dsn
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		pgCleanup()
		pgCleanup = nil
		pgBaseErr = errors.New("ephemeral postgres:17-alpine did not become ready within 30s")
	})
	return pgBaseDSN, pgBaseErr
}

func pingPostgres(dsn string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	dbConn, err := sql.Open("pgx", dsn)
	if err != nil {
		return err
	}
	defer dbConn.Close()
	return dbConn.PingContext(ctx)
}

func openTempPostgresStore(t *testing.T, opts ...devices.StoreOption) (*devices.Store, *sql.DB) {
	t.Helper()
	baseDSN, err := resolvePostgresBaseDSN()
	if err != nil {
		t.Fatalf("resolvePostgresBaseDSN: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("sql.Open admin postgres: %v", err)
	}

	var randBytes [4]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("rand.Read: %v", err)
	}
	dbName := "hugo_devtest_" + hex.EncodeToString(randBytes[:])

	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		_ = adminDB.Close()
		t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
	}

	u, err := url.Parse(baseDSN)
	if err != nil {
		_ = adminDB.Close()
		t.Fatalf("url.Parse baseDSN: %v", err)
	}
	u.Path = "/" + dbName
	testDSN := u.String()

	sqlDB, err := sql.Open("pgx", testDSN)
	if err != nil {
		_, _ = adminDB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
		t.Fatalf("sql.Open temp postgres: %v", err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
	})

	runner, err := migrate.NewCloud(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewCloud: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("cloud migrate Up: %v", err)
	}

	// Seed parent accounts required by devices.account_id REFERENCES accounts(id).
	for _, acct := range []struct {
		id, name, slug, plan string
	}{
		{conformance.AcmeAccountID, "Acme Robotics", "acme", "pro"},
		{conformance.GlobexAccountID, "Globex", "globex", "free"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES ($1, $2, $3, $4, NOW()) ON CONFLICT (id) DO NOTHING`,
			acct.id, acct.name, acct.slug, acct.plan,
		); err != nil {
			t.Fatalf("seed account %s: %v", acct.slug, err)
		}
	}

	gormDB, err := devices.OpenGORM(sqlDB, devices.DialectPostgres)
	if err != nil {
		t.Fatalf("OpenGORM(postgres): %v", err)
	}
	store, err := devices.NewStore(gormDB, devices.DialectPostgres, opts...)
	if err != nil {
		t.Fatalf("NewStore(postgres): %v", err)
	}
	return store, sqlDB
}

func TestAC1_ConformancePostgres(t *testing.T) {
	t.Run("all_six_repos", func(t *testing.T) {
		runAllSixConformanceSuites(t, func(t *testing.T) *devices.Store {
			s, _ := openTempPostgresStore(t)
			return s
		})
	})

	t.Run("domain_helpers", func(t *testing.T) {
		runDomainHelpersSuite(t, func(t *testing.T) *devices.Store {
			s, _ := openTempPostgresStore(t)
			return s
		})
	})

	t.Run("rls_enabled_char26_trim_and_concurrent_writes", func(t *testing.T) {
		s, sqlDB := openTempPostgresStore(t)
		ctx := context.Background()
		acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)

		// Verify RLS is enabled on all five tenant tables and disabled on global device_links.
		wantRLS := map[string]bool{
			"devices":       true,
			"device_links":  false,
			"device_events": true,
			"commands":      true,
			"bot_leases":    true,
			"blobs":         true,
		}
		for tbl, want := range wantRLS {
			var got bool
			if err := sqlDB.QueryRowContext(ctx, `SELECT relrowsecurity FROM pg_class WHERE relname = $1 AND relkind = 'r'`, tbl).Scan(&got); err != nil {
				t.Fatalf("query relrowsecurity for %s: %v", tbl, err)
			}
			if got != want {
				t.Fatalf("table %s relrowsecurity = %v, want %v", tbl, got, want)
			}
		}

		// Verify short (<26 byte) IDs stored in Postgres char(26) round-trip without trailing spaces.
		if err := s.Devices.Put(acmeCtx, devices.Device{
			ID:        "dev-short",
			Name:      "short-id-host",
			Kind:      devices.DeviceKindServer,
			PublicKey: []byte{0xde, 0xad, 0xbe, 0xef},
		}); err != nil {
			t.Fatalf("Put short ID device: %v", err)
		}
		gotDev, err := s.Devices.Get(acmeCtx, "dev-short")
		if err != nil {
			t.Fatalf("Get short ID device: %v", err)
		}
		if gotDev.ID != "dev-short" {
			t.Fatalf("char(26) not trimmed: got %q, want %q", gotDev.ID, "dev-short")
		}

		// Concurrent Enqueue calls on Postgres must produce gapless 1..N cseq via FOR UPDATE.
		const workers = 12
		var wg sync.WaitGroup
		cseqs := make(chan int64, workers)
		errs := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				cmd, err := s.Commands.Enqueue(acmeCtx, "dev-short", "bot.update", devices.JSONB(fmt.Sprintf(`{"i":%d}`, idx)))
				if err != nil {
					errs <- err
					return
				}
				cseqs <- cmd.CSeq
			}(i)
		}
		wg.Wait()
		close(cseqs)
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent Enqueue error: %v", err)
		}
		seen := make(map[int64]bool, workers)
		for c := range cseqs {
			seen[c] = true
		}
		for want := int64(1); want <= workers; want++ {
			if !seen[want] {
				t.Fatalf("concurrent Enqueue missing cseq %d (seen=%v)", want, seen)
			}
		}

		// Concurrent AcquireOrTakeover race on Postgres: exactly one device wins initial fence=1.
		seedParentDevices(t, s, conformance.AcmeAccountID, []string{testAcmeHostDeviceID, testAcmeCompDeviceID})
		const raceBotID = "01J0BOTRACE000000000000001"
		t0 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
		type leaseRes struct {
			lease devices.BotLease
			err   error
		}
		resCh := make(chan leaseRes, 2)
		for _, devID := range []string{testAcmeHostDeviceID, testAcmeCompDeviceID} {
			go func(d string) {
				l, err := s.BotLeases.AcquireOrTakeover(acmeCtx, raceBotID, d, t0, t0.Add(45*time.Second))
				resCh <- leaseRes{lease: l, err: err}
			}(devID)
		}
		r1, r2 := <-resCh, <-resCh
		wins := 0
		conflicts := 0
		for _, r := range []leaseRes{r1, r2} {
			switch {
			case r.err == nil:
				wins++
				if r.lease.Fence != 1 {
					t.Fatalf("winning lease fence = %d, want 1", r.lease.Fence)
				}
			case errors.Is(r.err, ports.ErrConflict):
				conflicts++
			default:
				t.Fatalf("unexpected concurrent AcquireOrTakeover error: %v", r.err)
			}
		}
		if wins != 1 || conflicts != 1 {
			t.Fatalf("concurrent AcquireOrTakeover outcomes: wins=%d conflicts=%d, want 1/1", wins, conflicts)
		}
	})
}

func TestAC2_CrossTenantIsolationPostgres(t *testing.T) {
	runCrossTenantSuite(t, func(t *testing.T) *devices.Store {
		s, _ := openTempPostgresStore(t)
		return s
	})
}

func snapshotPostgresDevicesSchema(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	ctx := context.Background()
	var b strings.Builder

	cols, err := sqlDB.QueryContext(ctx, `
SELECT table_name, ordinal_position, column_name, data_type, COALESCE(character_maximum_length, 0), is_nullable
FROM information_schema.columns
WHERE table_schema = 'public'
  AND table_name IN ('devices', 'device_links', 'device_events', 'commands', 'bot_leases', 'blobs')
ORDER BY table_name, ordinal_position`)
	if err != nil {
		t.Fatalf("query information_schema.columns: %v", err)
	}
	defer cols.Close()
	for cols.Next() {
		var tbl, col, dt, nul string
		var pos, maxLen int
		if err := cols.Scan(&tbl, &pos, &col, &dt, &maxLen, &nul); err != nil {
			t.Fatalf("scan columns: %v", err)
		}
		fmt.Fprintf(&b, "COL|%s|%d|%s|%s|%d|%s\n", tbl, pos, col, dt, maxLen, nul)
	}

	idxs, err := sqlDB.QueryContext(ctx, `
SELECT tablename, indexname, indexdef
FROM pg_indexes
WHERE schemaname = 'public'
  AND tablename IN ('devices', 'device_links', 'device_events', 'commands', 'bot_leases', 'blobs')
ORDER BY tablename, indexname`)
	if err != nil {
		t.Fatalf("query pg_indexes: %v", err)
	}
	defer idxs.Close()
	for idxs.Next() {
		var tbl, name, def string
		if err := idxs.Scan(&tbl, &name, &def); err != nil {
			t.Fatalf("scan pg_indexes: %v", err)
		}
		fmt.Fprintf(&b, "IDX|%s|%s|%s\n", tbl, name, def)
	}

	rls, err := sqlDB.QueryContext(ctx, `
SELECT relname, relrowsecurity
FROM pg_class
WHERE relkind = 'r'
  AND relname IN ('devices', 'device_links', 'device_events', 'commands', 'bot_leases', 'blobs')
ORDER BY relname`)
	if err != nil {
		t.Fatalf("query pg_class: %v", err)
	}
	defer rls.Close()
	for rls.Next() {
		var tbl string
		var enabled bool
		if err := rls.Scan(&tbl, &enabled); err != nil {
			t.Fatalf("scan pg_class: %v", err)
		}
		fmt.Fprintf(&b, "RLS|%s|%v\n", tbl, enabled)
	}

	return b.String()
}

func TestAC3_MigrationIdempotentPostgres(t *testing.T) {
	_, sqlDB := openTempPostgresStore(t)
	ctx := context.Background()
	snap1 := snapshotPostgresDevicesSchema(t, sqlDB)

	// 1. Re-run Goose cloud runner.
	runner, err := migrate.NewCloud(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewCloud: %v", err)
	}
	second, err := runner.Up(ctx)
	if err != nil {
		t.Fatalf("second Up: %v", err)
	}
	if len(second.Applied) != 0 {
		t.Fatalf("second Up applied %d migrations, want 0", len(second.Applied))
	}

	// 2. Re-execute the raw Up SQL of 0002_devices_sync.sql directly to prove every
	// DDL statement itself is idempotent.
	upSQL := extractGooseUpSQL(t, db.CloudMigrations(), "0002_devices_sync.sql")
	if _, err := sqlDB.ExecContext(ctx, upSQL); err != nil {
		t.Fatalf("raw re-apply 0002_devices_sync.sql failed: %v", err)
	}

	snap2 := snapshotPostgresDevicesSchema(t, sqlDB)
	if snap1 != snap2 {
		t.Fatalf("Postgres schema changed after re-running 0002_devices_sync.sql\nbefore:\n%s\nafter:\n%s", snap1, snap2)
	}
}
