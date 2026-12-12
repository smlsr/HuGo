//go:build db

package computers_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/migrate"
)

const pgTestsEnabled = true

var (
	pgAdminDSN    string
	pgContainerID string
	pgStartupErr  error
)

func TestMain(m *testing.M) {
	pgAdminDSN, pgContainerID, pgStartupErr = resolveOrStartPostgres()
	code := m.Run()
	if pgContainerID != "" {
		_ = exec.Command("docker", "rm", "-f", pgContainerID).Run()
	}
	os.Exit(code)
}

func resolveOrStartPostgres() (adminDSN string, containerID string, err error) {
	if envDSN := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")); envDSN != "" {
		if pingErr := pingPostgres(envDSN, 5*time.Second); pingErr != nil {
			return "", "", fmt.Errorf("TEST_DATABASE_URL unreachable: %w", pingErr)
		}
		return envDSN, "", nil
	}

	const localDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	if pingPostgres(localDSN, 1500*time.Millisecond) == nil {
		return localDSN, "", nil
	}

	// Spin up an ephemeral Postgres 17 container when running `-tags db` from a
	// clean checkout without `make up` already started.
	runCmd := exec.Command(
		"docker", "run", "-d", "--rm",
		"-p", "127.0.0.1::5432",
		"-e", "POSTGRES_USER=hugo",
		"-e", "POSTGRES_PASSWORD=hugo",
		"-e", "POSTGRES_DB=hugo",
		"postgres:17-alpine",
	)
	out, runErr := runCmd.CombinedOutput()
	if runErr != nil {
		return "", "", fmt.Errorf("start ephemeral postgres:17-alpine: %w (%s)", runErr, strings.TrimSpace(string(out)))
	}
	cid := strings.TrimSpace(string(out))

	portCmd := exec.Command("docker", "port", cid, "5432/tcp")
	portOut, portErr := portCmd.CombinedOutput()
	if portErr != nil {
		_ = exec.Command("docker", "rm", "-f", cid).Run()
		return "", "", fmt.Errorf("inspect ephemeral postgres port: %w (%s)", portErr, strings.TrimSpace(string(portOut)))
	}
	lines := strings.Split(strings.TrimSpace(string(portOut)), "\n")
	hostPort := strings.TrimSpace(lines[0])
	dsn := fmt.Sprintf("postgres://hugo:hugo@%s/hugo?sslmode=disable", hostPort)

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if pingPostgres(dsn, 1*time.Second) == nil {
			return dsn, cid, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = exec.Command("docker", "rm", "-f", cid).Run()
	return "", "", fmt.Errorf("ephemeral postgres:17-alpine did not become ready within 30s")
}

func pingPostgres(dsn string, timeout time.Duration) error {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return db.PingContext(ctx)
}

func openPostgresTestStore(t *testing.T, opts ...computers.StoreOption) (*computers.Store, *sql.DB) {
	t.Helper()
	if pgStartupErr != nil {
		t.Fatalf("postgres unavailable for -tags db run: %v", pgStartupErr)
	}

	adminDB, err := sql.Open("pgx", pgAdminDSN)
	if err != nil {
		t.Fatalf("open admin postgres: %v", err)
	}
	t.Cleanup(func() { _ = adminDB.Close() })

	var randBytes [6]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	dbName := "hugo_comp_" + hex.EncodeToString(randBytes[:])

	ctx := context.Background()
	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf(`CREATE DATABASE "%s"`, dbName)); err != nil {
		t.Fatalf("create temp db %s: %v", dbName, err)
	}

	u, err := url.Parse(pgAdminDSN)
	if err != nil {
		t.Fatalf("parse admin dsn: %v", err)
	}
	u.Path = "/" + dbName

	sqlDB, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatalf("open temp db %s: %v", dbName, err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf(`DROP DATABASE IF EXISTS "%s" WITH (FORCE)`, dbName))
	})

	runner, err := migrate.NewCloud(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewCloud: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("cloud migrate Up: %v", err)
	}

	store, err := computers.OpenSQLDB(sqlDB, computers.DialectPostgres, opts...)
	if err != nil {
		t.Fatalf("OpenSQLDB(postgres): %v", err)
	}
	return store, sqlDB
}
