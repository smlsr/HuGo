package mcpskills

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// sqliteCloudOnlyTestDDL creates SQLite-equivalent tables for the 5 cloud-only
// tables in 0006_mcp_skills_plugins.sql (plus minimal accounts table for
// publishers.account_id FK) so all 10 repositories can be verified on SQLite
// alongside the 5 TB tables created by real db.BotMigrations() (0001_bot.sql).
const sqliteCloudOnlyTestDDL = `
CREATE TABLE IF NOT EXISTS accounts (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  slug TEXT NOT NULL UNIQUE,
  plan_id TEXT NOT NULL,
  created_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS mcp_gateway_connections (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL,
  server_id TEXT NOT NULL REFERENCES mcp_servers(id),
  token_ciphertext BLOB,
  expires_at DATETIME,
  status TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mcp_gateway_connections_account ON mcp_gateway_connections (account_id);
CREATE TABLE IF NOT EXISTS publishers (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES accounts(id),
  namespace TEXT NOT NULL UNIQUE,
  verified_domain TEXT,
  created_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS publisher_keys (
  id TEXT PRIMARY KEY,
  publisher_id TEXT NOT NULL REFERENCES publishers(id),
  public_key BLOB NOT NULL,
  revoked_at DATETIME
);
CREATE TABLE IF NOT EXISTS registry_plugins (
  name TEXT PRIMARY KEY,
  publisher_id TEXT NOT NULL REFERENCES publishers(id),
  description TEXT,
  keywords TEXT,
  listing TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS registry_versions (
  name TEXT REFERENCES registry_plugins(name),
  version TEXT,
  digest TEXT NOT NULL,
  signature BLOB NOT NULL,
  blob_sha TEXT NOT NULL,
  permissions TEXT NOT NULL,
  price_micros INTEGER NOT NULL,
  revoked_at DATETIME,
  published_at DATETIME NOT NULL,
  PRIMARY KEY (name, version)
);
`

func strPtr(s string) *string { return &s }

type testBackend struct {
	name    string
	dialect Dialect
	open    func(t *testing.T) *Store
}

func seedTestAccounts(t *testing.T, sqlDB *sql.DB, dialect Dialect) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	accounts := []struct {
		id, name, slug, plan string
	}{
		{conformance.AcmeAccountID, "Acme Robotics", "acme", "pro"},
		{conformance.GlobexAccountID, "Globex", "globex", "free"},
	}
	for _, a := range accounts {
		var err error
		if dialect == DialectPostgres {
			_, err = sqlDB.ExecContext(ctx,
				`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (id) DO NOTHING`,
				a.id, a.name, a.slug, a.plan, now,
			)
		} else {
			_, err = sqlDB.ExecContext(ctx,
				`INSERT OR IGNORE INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?)`,
				a.id, a.name, a.slug, a.plan, now.Format(time.RFC3339),
			)
		}
		if err != nil {
			t.Fatalf("seed test account %s (%s): %v", a.slug, dialect, err)
		}
	}
}

func openSQLiteTestStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	ctx := context.Background()
	store, err := Open(ctx, DialectSQLite, ":memory:", opts...)
	if err != nil {
		t.Fatalf("Open sqlite :memory:: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	runner, err := migrate.NewBot(store.sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("bot migrate Up: %v", err)
	}
	if _, err := store.sqlDB.ExecContext(ctx, sqliteCloudOnlyTestDDL); err != nil {
		t.Fatalf("apply sqlite cloud-only test DDL: %v", err)
	}
	seedTestAccounts(t, store.sqlDB, DialectSQLite)
	return store
}

// openTempPostgresDSN connects to TEST_DATABASE_URL (or default local Compose
// Postgres on 127.0.0.1:5432 if reachable), creates an isolated temp DB, and
// drops it in t.Cleanup. Returns ("", false) when -tags db is not enabled or
// when no local Postgres is reachable and TEST_DATABASE_URL is unset.
func openTempPostgresDSN(t *testing.T) (string, bool) {
	t.Helper()
	if !postgresDBTestsEnabled {
		return "", false
	}
	baseDSN := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	explicit := baseDSN != ""
	if baseDSN == "" {
		baseDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		if explicit {
			t.Fatalf("open TEST_DATABASE_URL (%s): %v", migrate.RedactDSN(baseDSN), err)
		}
		return "", false
	}
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		if explicit {
			t.Fatalf("ping TEST_DATABASE_URL (%s): %v", migrate.RedactDSN(baseDSN), err)
		}
		return "", false
	}

	var randBytes [4]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("rand.Read: %v", err)
	}
	dbName := "hugo_mcpskills_" + hex.EncodeToString(randBytes[:])

	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		_ = adminDB.Close()
		t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
	}

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
	})

	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse base postgres DSN: %v", err)
	}
	u.Path = "/" + dbName
	return u.String(), true
}

func openPostgresTestStore(t *testing.T, opts ...Option) (*Store, bool) {
	t.Helper()
	dsn, ok := openTempPostgresDSN(t)
	if !ok {
		return nil, false
	}
	ctx := context.Background()
	runner, err := migrate.OpenCloud(ctx, dsn)
	if err != nil {
		t.Fatalf("migrate.OpenCloud: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("cloud migrate Up: %v", err)
	}
	_ = runner.Close()

	store, err := Open(ctx, DialectPostgres, dsn, opts...)
	if err != nil {
		t.Fatalf("Open postgres: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedTestAccounts(t, store.sqlDB, DialectPostgres)
	return store, true
}

func activeBackends(t *testing.T) []testBackend {
	t.Helper()
	backends := []testBackend{
		{
			name:    "sqlite",
			dialect: DialectSQLite,
			open: func(t *testing.T) *Store {
				return openSQLiteTestStore(t)
			},
		},
	}
	if postgresDBTestsEnabled {
		backends = append(backends, testBackend{
			name:    "postgres",
			dialect: DialectPostgres,
			open: func(t *testing.T) *Store {
				s, ok := openPostgresTestStore(t)
				if !ok {
					t.Skip("local Postgres not reachable and TEST_DATABASE_URL unset; skipping Postgres subtest")
				}
				return s
			},
		})
	}
	return backends
}

// ============================================================================
// AC-1: Given the migration is applied, when the conformance suite runs on
// Postgres and on SQLite, then every case passes on both.
// ============================================================================

func TestAC1_ConformanceSuitesOnPostgresAndSQLite(t *testing.T) {
	for _, b := range activeBackends(t) {
		b := b
		t.Run(b.name, func(t *testing.T) {
			t.Run("MCPServerRepo_Conformance", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[MCPServer] {
					s := b.open(t)
					return conformance.RepoFixture[MCPServer]{
						Repo: s.MCPServers(),
						Tx:   s,
						NewItem: func(id, label string) MCPServer {
							return MCPServer{
								ID:        id,
								Name:      label,
								Transport: "streamable-http",
								URL:       strPtr("https://mcp.example.test/" + id),
								Args:      NullableJSONRaw(`["--stdio"]`),
								RunsOn:    "cloud",
								Scope:     "account",
								Source:    "manual",
								Enabled:   true,
								Sampling:  false,
								Tools:     NullableJSONRaw(`[{"name":"search"}]`),
								Health:    strPtr("healthy"),
								Version:   1,
							}
						},
						IDOf:         func(m MCPServer) string { return m.ID },
						LabelOf:      func(m MCPServer) string { return m.Name },
						FilterKey:    "name",
						TenantScoped: true,
					}
				})
			})

			t.Run("MCPServerRepo_VersionedConformance", func(t *testing.T) {
				conformance.RunVersionedRepoSuite(t, func(t *testing.T) conformance.VersionedRepoFixture[MCPServer] {
					s := b.open(t)
					return conformance.VersionedRepoFixture[MCPServer]{
						Repo: s.MCPServers(),
						Tx:   s,
						NewItem: func(id, label string, version int64) MCPServer {
							return MCPServer{
								ID:        id,
								Name:      label,
								Transport: "stdio",
								Command:   strPtr("npx"),
								RunsOn:    "host",
								Scope:     "account",
								Source:    "manual",
								Enabled:   true,
								Version:   version,
							}
						},
						IDOf:         func(m MCPServer) string { return m.ID },
						LabelOf:      func(m MCPServer) string { return m.Name },
						VersionOf:    func(m MCPServer) int64 { return m.Version },
						TenantScoped: true,
					}
				})
			})

			t.Run("MCPGatewayConnectionRepo_Conformance", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[MCPGatewayConnection] {
					s := b.open(t)
					acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
					const serverID = "01J0MCPSRV0000000000000001"
					if err := s.MCPServers().Put(acmeCtx, MCPServer{
						ID:        serverID,
						Name:      "fixture-oauth",
						Transport: "streamable-http",
						URL:       strPtr("https://oauth.example.test/mcp"),
						RunsOn:    "cloud",
						Scope:     "account",
						Source:    "manual",
						Enabled:   true,
						Version:   1,
					}); err != nil {
						t.Fatalf("seed parent mcp_server: %v", err)
					}
					exp := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
					return conformance.RepoFixture[MCPGatewayConnection]{
						Repo: s.MCPGatewayConnections(),
						Tx:   s,
						NewItem: func(id, label string) MCPGatewayConnection {
							return MCPGatewayConnection{
								ID:              id,
								ServerID:        serverID,
								TokenCiphertext: []byte("enc-token-" + id),
								ExpiresAt:       &exp,
								Status:          label,
							}
						},
						IDOf:         func(m MCPGatewayConnection) string { return m.ID },
						LabelOf:      func(m MCPGatewayConnection) string { return m.Status },
						FilterKey:    "status",
						TenantScoped: true,
					}
				})
			})

			t.Run("SkillRepo_Conformance", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Skill] {
					s := b.open(t)
					return conformance.RepoFixture[Skill]{
						Repo: s.Skills(),
						Tx:   s,
						NewItem: func(id, label string) Skill {
							return Skill{
								ID:          id,
								BotID:       strPtr("01J0BOT0000000000000000001"),
								Name:        label,
								Description: "Skill description for " + label,
								Source:      "manual",
								Revision:    1,
								Digest:      "sha256:" + id,
								ContentRef:  "blob:" + id,
								Enabled:     true,
							}
						},
						IDOf:         func(m Skill) string { return m.ID },
						LabelOf:      func(m Skill) string { return m.Name },
						FilterKey:    "name",
						TenantScoped: true,
					}
				})
			})

			t.Run("SkillRepo_VersionedConformance", func(t *testing.T) {
				conformance.RunVersionedRepoSuite(t, func(t *testing.T) conformance.VersionedRepoFixture[Skill] {
					s := b.open(t)
					return conformance.VersionedRepoFixture[Skill]{
						Repo: s.Skills(),
						Tx:   s,
						NewItem: func(id, label string, version int64) Skill {
							return Skill{
								ID:          id,
								Name:        label,
								Description: "Versioned skill " + label,
								Source:      "bot",
								Revision:    int(version),
								Digest:      "sha256:" + label,
								ContentRef:  "blob:" + label,
								Enabled:     true,
							}
						},
						IDOf:         func(m Skill) string { return m.ID },
						LabelOf:      func(m Skill) string { return m.Name },
						VersionOf:    func(m Skill) int64 { return int64(m.Revision) },
						TenantScoped: true,
					}
				})
			})

			t.Run("TeachRecordingRepo_Conformance", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[TeachRecording] {
					s := b.open(t)
					started := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
					return conformance.RepoFixture[TeachRecording]{
						Repo: s.TeachRecordings(),
						Tx:   s,
						NewItem: func(id, label string) TeachRecording {
							return TeachRecording{
								ID:        id,
								BotID:     "01J0BOT0000000000000000001",
								Goal:      "Record " + id,
								Status:    label,
								EventsRef: strPtr("blob:events/" + id),
								StartedAt: started,
							}
						},
						IDOf:         func(m TeachRecording) string { return m.ID },
						LabelOf:      func(m TeachRecording) string { return m.Status },
						FilterKey:    "status",
						TenantScoped: true,
					}
				})
			})

			t.Run("PluginInstallRepo_Conformance", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[PluginInstalled] {
					s := b.open(t)
					installed := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)
					return conformance.RepoFixture[PluginInstalled]{
						Repo: s.PluginsInstalled(),
						Tx:   s,
						NewItem: func(id, label string) PluginInstalled {
							return PluginInstalled{
								Name:        id,
								Version:     label,
								Digest:      "sha256:plg-" + id,
								Publisher:   strPtr("acme"),
								SignatureOK: true,
								Consent:     JSONRaw(`{"sites":["crm.acme.test"]}`),
								InstalledAt: installed,
							}
						},
						IDOf:         func(m PluginInstalled) string { return m.Name },
						LabelOf:      func(m PluginInstalled) string { return m.Version },
						FilterKey:    "version",
						TenantScoped: true,
					}
				})
			})

			t.Run("PublisherRepo_Conformance", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Publisher] {
					s := b.open(t)
					created := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
					return conformance.RepoFixture[Publisher]{
						Repo: s.Publishers(),
						Tx:   s,
						NewItem: func(id, label string) Publisher {
							return Publisher{
								ID:             id,
								AccountID:      conformance.AcmeAccountID,
								Namespace:      "ns-" + id,
								VerifiedDomain: strPtr(label),
								CreatedAt:      created,
							}
						},
						IDOf:         func(m Publisher) string { return m.ID },
						LabelOf:      func(m Publisher) string { return derefString(m.VerifiedDomain) },
						FilterKey:    "verified_domain",
						TenantScoped: false,
					}
				})
			})

			t.Run("PublisherKeyRepo_Conformance", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[PublisherKey] {
					s := b.open(t)
					const pubID = "01J0PUB0000000000000000001"
					if err := s.Publishers().Put(context.Background(), Publisher{
						ID:        pubID,
						AccountID: conformance.AcmeAccountID,
						Namespace: "acme",
						CreatedAt: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC),
					}); err != nil {
						t.Fatalf("seed publisher: %v", err)
					}
					return conformance.RepoFixture[PublisherKey]{
						Repo: s.PublisherKeys(),
						Tx:   s,
						NewItem: func(id, label string) PublisherKey {
							return PublisherKey{
								ID:          id,
								PublisherID: pubID,
								PublicKey:   []byte(label),
							}
						},
						IDOf:         func(m PublisherKey) string { return m.ID },
						LabelOf:      func(m PublisherKey) string { return string(m.PublicKey) },
						TenantScoped: false,
					}
				})
			})

			t.Run("RegistryPluginRepo_Conformance", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[RegistryPlugin] {
					s := b.open(t)
					const pubID = "01J0PUB0000000000000000002"
					if err := s.Publishers().Put(context.Background(), Publisher{
						ID:        pubID,
						AccountID: conformance.AcmeAccountID,
						Namespace: "acme-reg",
						CreatedAt: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC),
					}); err != nil {
						t.Fatalf("seed publisher: %v", err)
					}
					return conformance.RepoFixture[RegistryPlugin]{
						Repo: s.RegistryPlugins(),
						Tx:   s,
						NewItem: func(id, label string) RegistryPlugin {
							return RegistryPlugin{
								Name:        id,
								PublisherID: pubID,
								Description: strPtr("Plugin " + id),
								Keywords:    NullableJSONRaw(`["crm","acme"]`),
								Listing:     label,
							}
						},
						IDOf:         func(m RegistryPlugin) string { return m.Name },
						LabelOf:      func(m RegistryPlugin) string { return m.Listing },
						FilterKey:    "listing",
						TenantScoped: false,
					}
				})
			})

			t.Run("CompositeReposAndDomainHelpers", func(t *testing.T) {
				s := b.open(t)
				ctx := context.Background()
				acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)

				// Seed skill + multiple revisions (including rev 1, 2, 10 to verify integer ordering).
				const skillID = "01J0SKL0000000000000000001"
				if err := s.Skills().Put(acmeCtx, Skill{
					ID:          skillID,
					BotID:       strPtr("01J0BOT0000000000000000001"),
					Name:        "linkedin-post",
					Description: "Draft a LinkedIn post",
					Source:      "manual",
					Revision:    1,
					Digest:      "sha256:rev1",
					ContentRef:  "blob:rev1",
					Enabled:     true,
				}); err != nil {
					t.Fatalf("Put skill: %v", err)
				}

				for _, rev := range []int{1, 2, 10} {
					if err := s.SkillRevisions().Put(acmeCtx, SkillRevision{
						SkillID:    skillID,
						Revision:   rev,
						Digest:     fmt.Sprintf("sha256:rev%d", rev),
						ContentRef: fmt.Sprintf("blob:rev%d", rev),
						Author:     "owner@acme.test",
						CreatedAt:  time.Date(2026, 12, 12, 10, rev, 0, 0, time.UTC),
					}); err != nil {
						t.Fatalf("Put skill revision %d: %v", rev, err)
					}
				}

				// Get by composite ID and missing/unparseable ID.
				if _, err := s.SkillRevisions().Get(acmeCtx, "not-composite"); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("SkillRevision Get non-composite: want ErrNotFound, got %v", err)
				}
				rev2, err := s.SkillRevisions().Get(acmeCtx, EncodeSkillRevisionID(skillID, 2))
				if err != nil || rev2.Digest != "sha256:rev2" {
					t.Fatalf("SkillRevision Get rev2: got=%+v err=%v", rev2, err)
				}
				latest, err := s.SkillRevisions().LatestRevision(acmeCtx, skillID)
				if err != nil || latest.Revision != 10 {
					t.Fatalf("LatestRevision: got=%+v err=%v", latest, err)
				}

				// Cursor pagination over skill revisions preserves integer revision order: 1, 2, 10.
				var gotRevs []int
				cursor := ""
				for {
					p, err := s.SkillRevisions().ListBySkill(acmeCtx, skillID, ports.ListOpts{Cursor: cursor, Limit: 2})
					if err != nil {
						t.Fatalf("ListBySkill: %v", err)
					}
					for _, item := range p.Items {
						gotRevs = append(gotRevs, item.Revision)
					}
					if p.NextCursor == "" {
						break
					}
					cursor = p.NextCursor
				}
				if !reflect.DeepEqual(gotRevs, []int{1, 2, 10}) {
					t.Fatalf("ListBySkill revision order = %v, want [1 2 10]", gotRevs)
				}
				if err := s.SkillRevisions().Delete(acmeCtx, EncodeSkillRevisionID(skillID, 2)); err != nil {
					t.Fatalf("SkillRevision Delete: %v", err)
				}
				if _, err := s.SkillRevisions().GetRevision(acmeCtx, skillID, 2); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("GetRevision after Delete: want ErrNotFound, got %v", err)
				}

				// Gateway connection GetByServerID.
				const srvID = "01J0SRV0000000000000000009"
				if err := s.MCPServers().Put(acmeCtx, MCPServer{
					ID: srvID, Name: "gw", Transport: "streamable-http",
					RunsOn: "cloud", Scope: "account", Source: "manual", Enabled: true, Version: 1,
				}); err != nil {
					t.Fatalf("Put mcp_server: %v", err)
				}
				if err := s.MCPGatewayConnections().Put(acmeCtx, MCPGatewayConnection{
					ID: "01J0GW00000000000000000001", ServerID: srvID,
					TokenCiphertext: []byte("opaque-cipher"), Status: "connected",
				}); err != nil {
					t.Fatalf("Put gateway connection: %v", err)
				}
				gw, err := s.MCPGatewayConnections().GetByServerID(acmeCtx, srvID)
				if err != nil || gw.ID != "01J0GW00000000000000000001" {
					t.Fatalf("GetByServerID: got=%+v err=%v", gw, err)
				}

				// TeachRecording ListByBot.
				const botA = "01J0BOTA000000000000000001"
				const botB = "01J0BOTB000000000000000002"
				for _, rec := range []TeachRecording{
					{ID: "01J0TCH0000000000000000001", BotID: botA, Goal: "invoice", Status: "draft"},
					{ID: "01J0TCH0000000000000000002", BotID: botB, Goal: "triage", Status: "recording"},
				} {
					if err := s.TeachRecordings().Put(acmeCtx, rec); err != nil {
						t.Fatalf("Put teach recording: %v", err)
					}
				}
				botAPage, err := s.TeachRecordings().ListByBot(acmeCtx, botA, ports.ListOpts{})
				if err != nil || len(botAPage.Items) != 1 || botAPage.Items[0].BotID != botA {
					t.Fatalf("ListByBot(botA): got=%+v err=%v", botAPage, err)
				}

				// PluginInstalled ListByDigest.
				if err := s.PluginsInstalled().Put(acmeCtx, PluginInstalled{
					Name: "acme/acme-crm", Version: "1.0.0", Digest: "sha256:revoked-digest",
					SignatureOK: true, Consent: JSONRaw(`{"actionKinds":["read"]}`),
				}); err != nil {
					t.Fatalf("Put plugin installed: %v", err)
				}
				byDigest, err := s.PluginsInstalled().ListByDigest(acmeCtx, "sha256:revoked-digest")
				if err != nil || len(byDigest) != 1 || byDigest[0].Name != "acme/acme-crm" {
					t.Fatalf("ListByDigest: got=%+v err=%v", byDigest, err)
				}

				// Publisher + PublisherKey + RegistryPlugin + RegistryVersion lifecycle & revocation.
				const pubID = "01J0PUB0000000000000000099"
				if err := s.Publishers().Put(ctx, Publisher{
					ID: pubID, AccountID: conformance.AcmeAccountID, Namespace: "acme-official",
					VerifiedDomain: strPtr("acme.test"),
				}); err != nil {
					t.Fatalf("Put publisher: %v", err)
				}
				// Duplicate namespace on different publisher ID -> ErrConflict.
				if err := s.Publishers().Put(ctx, Publisher{
					ID: "01J0PUB0000000000000000100", AccountID: conformance.GlobexAccountID, Namespace: "acme-official",
				}); !errors.Is(err, ports.ErrConflict) {
					t.Fatalf("duplicate publisher namespace: want ErrConflict, got %v", err)
				}
				pubByNS, err := s.Publishers().GetByNamespace(ctx, "acme-official")
				if err != nil || pubByNS.ID != pubID {
					t.Fatalf("GetByNamespace: got=%+v err=%v", pubByNS, err)
				}
				pubByAcct, err := s.Publishers().GetByAccount(ctx, conformance.AcmeAccountID)
				if err != nil || pubByAcct.ID != pubID {
					t.Fatalf("GetByAccount: got=%+v err=%v", pubByAcct, err)
				}

				const keyActive = "01J0KEY0000000000000000001"
				const keyRevoked = "01J0KEY0000000000000000002"
				for _, k := range []PublisherKey{
					{ID: keyActive, PublisherID: pubID, PublicKey: []byte("ed25519-pub-1")},
					{ID: keyRevoked, PublisherID: pubID, PublicKey: []byte("ed25519-pub-2")},
				} {
					if err := s.PublisherKeys().Put(ctx, k); err != nil {
						t.Fatalf("Put publisher key: %v", err)
					}
				}
				revokeTime := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
				if err := s.PublisherKeys().Revoke(ctx, keyRevoked, revokeTime); err != nil {
					t.Fatalf("Revoke publisher key: %v", err)
				}
				activeKeys, err := s.PublisherKeys().ListActiveByPublisher(ctx, pubID)
				if err != nil || len(activeKeys) != 1 || activeKeys[0].ID != keyActive {
					t.Fatalf("ListActiveByPublisher: got=%+v err=%v", activeKeys, err)
				}

				// RegistryPlugin search with LIKE wildcard escaping.
				for _, rp := range []RegistryPlugin{
					{Name: "acme/acme-crm", PublisherID: pubID, Description: strPtr("100% native CRM_sync"), Listing: "public"},
					{Name: "acme/billing-kit", PublisherID: pubID, Description: strPtr("Invoice helper"), Listing: "public"},
				} {
					if err := s.RegistryPlugins().Put(ctx, rp); err != nil {
						t.Fatalf("Put registry plugin: %v", err)
					}
				}
				searchPage, err := s.RegistryPlugins().List(ctx, ports.ListOpts{
					Filter: map[string]string{"q": "100% native crm_sync"},
				})
				if err != nil || len(searchPage.Items) != 1 || searchPage.Items[0].Name != "acme/acme-crm" {
					t.Fatalf("RegistryPlugins q search: got=%+v err=%v", searchPage, err)
				}
				// Combining listing + q must AND both clauses (never leak public rows under listing=private).
				emptyCombined, err := s.RegistryPlugins().List(ctx, ports.ListOpts{
					Filter: map[string]string{"listing": "private", "q": "100% native crm_sync"},
				})
				if err != nil || len(emptyCombined.Items) != 0 {
					t.Fatalf("RegistryPlugins combined listing+q: got=%+v err=%v", emptyCombined, err)
				}
				// Empty filter IDs on ListBy* helpers must return empty pages, not all rows.
				if p, err := s.SkillRevisions().ListBySkill(acmeCtx, "", ports.ListOpts{}); err != nil || len(p.Items) != 0 {
					t.Fatalf("ListBySkill(empty): got=%+v err=%v", p, err)
				}
				if p, err := s.TeachRecordings().ListByBot(acmeCtx, "", ports.ListOpts{}); err != nil || len(p.Items) != 0 {
					t.Fatalf("ListByBot(empty): got=%+v err=%v", p, err)
				}
				if p, err := s.RegistryVersions().ListByPlugin(ctx, "", ports.ListOpts{}); err != nil || len(p.Items) != 0 {
					t.Fatalf("ListByPlugin(empty): got=%+v err=%v", p, err)
				}

				// RegistryVersion CRUD, pagination, revocation, and InTx rollback.
				for _, ver := range []string{"1.0.0", "1.1.0", "2.0.0"} {
					if err := s.RegistryVersions().Put(ctx, RegistryVersion{
						Name:        "acme/acme-crm",
						Version:     ver,
						Digest:      "sha256:crm-" + ver,
						Signature:   []byte("sig-" + ver),
						BlobSHA:     strings.Repeat("a", 64),
						Permissions: JSONRaw(`{"sites":["crm.acme.test"]}`),
						PriceMicros: 0,
						PublishedAt: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC),
					}); err != nil {
						t.Fatalf("Put registry version %s: %v", ver, err)
					}
				}
				if err := s.RegistryVersions().RevokeVersion(ctx, "acme/acme-crm", "1.0.0", revokeTime); err != nil {
					t.Fatalf("RevokeVersion: %v", err)
				}
				revokedPage, err := s.RegistryVersions().ListByPlugin(ctx, "acme/acme-crm", ports.ListOpts{
					Filter: map[string]string{"revoked": "true"},
				})
				if err != nil || len(revokedPage.Items) != 1 || revokedPage.Items[0].Version != "1.0.0" {
					t.Fatalf("ListByPlugin(revoked=true): got=%+v err=%v", revokedPage, err)
				}
				var allVers []string
				cursor = ""
				for {
					p, err := s.RegistryVersions().ListByPlugin(ctx, "acme/acme-crm", ports.ListOpts{Cursor: cursor, Limit: 2})
					if err != nil {
						t.Fatalf("ListByPlugin paginated: %v", err)
					}
					for _, rv := range p.Items {
						allVers = append(allVers, rv.Version)
					}
					if p.NextCursor == "" {
						break
					}
					cursor = p.NextCursor
				}
				if !reflect.DeepEqual(allVers, []string{"1.0.0", "1.1.0", "2.0.0"}) {
					t.Fatalf("RegistryVersions paginated = %v, want [1.0.0 1.1.0 2.0.0]", allVers)
				}

				// Verify seed.NewTypedRepoAdapter round-trip + idempotent upsert with MCPServerRepo.
				adapter := seed.NewTypedRepoAdapter[MCPServer](s.MCPServers(), seed.TypedRepoConfig[MCPServer]{
					TenantScoped:  true,
					KnownAccounts: []string{conformance.AcmeAccountID},
					GetID:         func(m MCPServer) string { return m.ID },
					FromRecord: func(r seed.Record) (MCPServer, error) {
						raw, err := json.Marshal(r)
						if err != nil {
							return MCPServer{}, err
						}
						var m MCPServer
						if err := json.Unmarshal(raw, &m); err != nil {
							return MCPServer{}, err
						}
						return m, nil
					},
					ToRecord: func(m MCPServer) seed.Record {
						return seed.Record{
							"id":         m.ID,
							"account_id": m.AccountID,
							"name":       m.Name,
							"transport":  m.Transport,
							"url":        derefString(m.URL),
							"runs_on":    m.RunsOn,
							"scope":      m.Scope,
							"source":     m.Source,
							"enabled":    m.Enabled,
							"sampling":   m.Sampling,
							"version":    float64(m.Version),
						}
					},
				})
				rec := seed.Record{
					"id":         "01J0SEED000000000000000001",
					"account_id": conformance.AcmeAccountID,
					"name":       "fixture",
					"transport":  "streamable-http",
					"url":        "https://hugo.localtest.me/fake/mcp",
					"runs_on":    "cloud",
					"scope":      "account",
					"source":     "manual",
					"enabled":    true,
					"sampling":   false,
					"version":    float64(1),
				}
				changed, err := adapter.Upsert(acmeCtx, "mcp_servers", []string{"account_id", "name"}, rec)
				if err != nil || !changed {
					t.Fatalf("seed adapter first Upsert: changed=%v err=%v", changed, err)
				}
				changed2, err := adapter.Upsert(acmeCtx, "mcp_servers", []string{"account_id", "name"}, rec)
				if err != nil || changed2 {
					t.Fatalf("seed adapter second Upsert: changed=%v err=%v", changed2, err)
				}
				gotSeed, err := s.MCPServers().Get(acmeCtx, "01J0SEED000000000000000001")
				if err != nil || gotSeed.Name != "fixture" {
					t.Fatalf("Get after seed adapter Upsert: got=%+v err=%v", gotSeed, err)
				}
			})
		})
	}
}

// ============================================================================
// AC-2: Given a context for account globex, when a repository reads an acme
// row by id, then it returns ports.ErrNotFound.
// ============================================================================

func TestAC2_CrossTenantReadReturnsErrNotFound(t *testing.T) {
	for _, b := range activeBackends(t) {
		b := b
		t.Run(b.name, func(t *testing.T) {
			s := b.open(t)
			noAcct := context.Background()
			acmeCtx := ports.WithAccount(noAcct, conformance.AcmeAccountID)
			globexCtx := ports.WithAccount(noAcct, conformance.GlobexAccountID)

			// Seed one acme row in every one of the 6 tenant-scoped tables.
			const (
				acmeServerID = "01J0ACMESRV000000000000001"
				acmeGWID     = "01J0ACMEGW0000000000000001"
				acmeSkillID  = "01J0ACMESKL000000000000001"
				acmeTeachID  = "01J0ACMETCH000000000000001"
				acmePlugin   = "acme/acme-crm"
				acmeBotID    = "01J0ACMEBOT000000000000001"
			)

			if err := s.MCPServers().Put(acmeCtx, MCPServer{
				ID: acmeServerID, Name: "acme-mcp", Transport: "streamable-http",
				RunsOn: "cloud", Scope: "account", Source: "manual", Enabled: true, Version: 1,
			}); err != nil {
				t.Fatalf("seed acme mcp_server: %v", err)
			}
			if err := s.MCPGatewayConnections().Put(acmeCtx, MCPGatewayConnection{
				ID: acmeGWID, ServerID: acmeServerID,
				TokenCiphertext: []byte("acme-secret-ciphertext"), Status: "connected",
			}); err != nil {
				t.Fatalf("seed acme mcp_gateway_connection: %v", err)
			}
			if err := s.Skills().Put(acmeCtx, Skill{
				ID: acmeSkillID, BotID: strPtr(acmeBotID), Name: "acme-skill",
				Description: "private acme skill", Source: "manual", Revision: 1,
				Digest: "sha256:acme1", ContentRef: "blob:acme1", Enabled: true,
			}); err != nil {
				t.Fatalf("seed acme skill: %v", err)
			}
			if err := s.SkillRevisions().Put(acmeCtx, SkillRevision{
				SkillID: acmeSkillID, Revision: 1, Digest: "sha256:acme1",
				ContentRef: "blob:acme1", Author: "owner@acme.test",
			}); err != nil {
				t.Fatalf("seed acme skill_revision: %v", err)
			}
			if err := s.TeachRecordings().Put(acmeCtx, TeachRecording{
				ID: acmeTeachID, BotID: acmeBotID, Goal: "acme workflow", Status: "draft",
			}); err != nil {
				t.Fatalf("seed acme teach_recording: %v", err)
			}
			if err := s.PluginsInstalled().Put(acmeCtx, PluginInstalled{
				Name: acmePlugin, Version: "1.0.0", Digest: "sha256:acme-plg",
				SignatureOK: true, Consent: JSONRaw(`{"sites":["crm.acme.test"]}`),
			}); err != nil {
				t.Fatalf("seed acme plugin_installed: %v", err)
			}

			// 1. Globex Get on every acme row must return ports.ErrNotFound.
			if _, err := s.MCPServers().Get(globexCtx, acmeServerID); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex MCPServers.Get(acme): want ErrNotFound, got %v", err)
			}
			if _, err := s.MCPGatewayConnections().Get(globexCtx, acmeGWID); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex MCPGatewayConnections.Get(acme): want ErrNotFound, got %v", err)
			}
			if _, err := s.MCPGatewayConnections().GetByServerID(globexCtx, acmeServerID); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex MCPGatewayConnections.GetByServerID(acme): want ErrNotFound, got %v", err)
			}
			if _, err := s.Skills().Get(globexCtx, acmeSkillID); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex Skills.Get(acme): want ErrNotFound, got %v", err)
			}
			if _, err := s.SkillRevisions().Get(globexCtx, EncodeSkillRevisionID(acmeSkillID, 1)); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex SkillRevisions.Get(acme): want ErrNotFound, got %v", err)
			}
			if _, err := s.SkillRevisions().GetRevision(globexCtx, acmeSkillID, 1); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex SkillRevisions.GetRevision(acme): want ErrNotFound, got %v", err)
			}
			if _, err := s.SkillRevisions().LatestRevision(globexCtx, acmeSkillID); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex SkillRevisions.LatestRevision(acme): want ErrNotFound, got %v", err)
			}
			if _, err := s.TeachRecordings().Get(globexCtx, acmeTeachID); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex TeachRecordings.Get(acme): want ErrNotFound, got %v", err)
			}
			if _, err := s.PluginsInstalled().Get(globexCtx, acmePlugin); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex PluginsInstalled.Get(acme): want ErrNotFound, got %v", err)
			}

			// 2. Globex List on every tenant table must return 0 items.
			if p, err := s.MCPServers().List(globexCtx, ports.ListOpts{}); err != nil || len(p.Items) != 0 {
				t.Errorf("globex MCPServers.List: got %d items, err=%v", len(p.Items), err)
			}
			if p, err := s.MCPGatewayConnections().List(globexCtx, ports.ListOpts{}); err != nil || len(p.Items) != 0 {
				t.Errorf("globex MCPGatewayConnections.List: got %d items, err=%v", len(p.Items), err)
			}
			if p, err := s.Skills().List(globexCtx, ports.ListOpts{}); err != nil || len(p.Items) != 0 {
				t.Errorf("globex Skills.List: got %d items, err=%v", len(p.Items), err)
			}
			if p, err := s.SkillRevisions().ListBySkill(globexCtx, acmeSkillID, ports.ListOpts{}); err != nil || len(p.Items) != 0 {
				t.Errorf("globex SkillRevisions.ListBySkill: got %d items, err=%v", len(p.Items), err)
			}
			if p, err := s.TeachRecordings().ListByBot(globexCtx, acmeBotID, ports.ListOpts{}); err != nil || len(p.Items) != 0 {
				t.Errorf("globex TeachRecordings.ListByBot: got %d items, err=%v", len(p.Items), err)
			}
			if p, err := s.PluginsInstalled().List(globexCtx, ports.ListOpts{}); err != nil || len(p.Items) != 0 {
				t.Errorf("globex PluginsInstalled.List: got %d items, err=%v", len(p.Items), err)
			}
			if items, err := s.PluginsInstalled().ListByDigest(globexCtx, "sha256:acme-plg"); err != nil || len(items) != 0 {
				t.Errorf("globex PluginsInstalled.ListByDigest: got %d items, err=%v", len(items), err)
			}

			// 3. Globex Delete on every acme row must return ports.ErrNotFound.
			if err := s.MCPServers().Delete(globexCtx, acmeServerID); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex MCPServers.Delete(acme): want ErrNotFound, got %v", err)
			}
			if err := s.MCPGatewayConnections().Delete(globexCtx, acmeGWID); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex MCPGatewayConnections.Delete(acme): want ErrNotFound, got %v", err)
			}
			if err := s.Skills().Delete(globexCtx, acmeSkillID); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex Skills.Delete(acme): want ErrNotFound, got %v", err)
			}
			if err := s.SkillRevisions().DeleteRevision(globexCtx, acmeSkillID, 1); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex SkillRevisions.DeleteRevision(acme): want ErrNotFound, got %v", err)
			}
			if err := s.TeachRecordings().Delete(globexCtx, acmeTeachID); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex TeachRecordings.Delete(acme): want ErrNotFound, got %v", err)
			}
			if err := s.PluginsInstalled().Delete(globexCtx, acmePlugin); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex PluginsInstalled.Delete(acme): want ErrNotFound, got %v", err)
			}

			// 4. Globex cross-tenant FK links (new child ID pointing at acme parent) must be refused.
			if err := s.MCPGatewayConnections().Put(globexCtx, MCPGatewayConnection{
				ID: "01J0GLBXGW0000000000000001", ServerID: acmeServerID, Status: "connected",
			}); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex gateway conn referencing acme server_id: want ErrNotFound, got %v", err)
			}
			if err := s.SkillRevisions().Put(globexCtx, SkillRevision{
				SkillID: acmeSkillID, Revision: 2, Digest: "sha256:hijack",
				ContentRef: "blob:hijack", Author: "owner@globex.test",
			}); !errors.Is(err, ports.ErrNotFound) {
				t.Errorf("globex skill revision referencing acme skill_id: want ErrNotFound, got %v", err)
			}
			// Cross-tenant PK collision on existing skill_revision (skill_id, revision=1) -> ErrConflict.
			if err := s.SkillRevisions().Put(globexCtx, SkillRevision{
				SkillID: acmeSkillID, Revision: 1, Digest: "sha256:hijack",
				ContentRef: "blob:hijack", Author: "owner@globex.test",
			}); !errors.Is(err, ports.ErrConflict) {
				t.Errorf("globex skill revision colliding with acme PK: want ErrConflict, got %v", err)
			}

			// 5. Missing account context must always refuse with ports.ErrMissingAccount.
			if _, err := s.MCPServers().Get(noAcct, acmeServerID); !errors.Is(err, ports.ErrMissingAccount) {
				t.Errorf("noAcct MCPServers.Get: want ErrMissingAccount, got %v", err)
			}
			if _, err := s.MCPGatewayConnections().Get(noAcct, acmeGWID); !errors.Is(err, ports.ErrMissingAccount) {
				t.Errorf("noAcct MCPGatewayConnections.Get: want ErrMissingAccount, got %v", err)
			}
			if _, err := s.Skills().Get(noAcct, acmeSkillID); !errors.Is(err, ports.ErrMissingAccount) {
				t.Errorf("noAcct Skills.Get: want ErrMissingAccount, got %v", err)
			}
			if _, err := s.SkillRevisions().GetRevision(noAcct, acmeSkillID, 1); !errors.Is(err, ports.ErrMissingAccount) {
				t.Errorf("noAcct SkillRevisions.GetRevision: want ErrMissingAccount, got %v", err)
			}
			if _, err := s.TeachRecordings().Get(noAcct, acmeTeachID); !errors.Is(err, ports.ErrMissingAccount) {
				t.Errorf("noAcct TeachRecordings.Get: want ErrMissingAccount, got %v", err)
			}
			if _, err := s.PluginsInstalled().Get(noAcct, acmePlugin); !errors.Is(err, ports.ErrMissingAccount) {
				t.Errorf("noAcct PluginsInstalled.Get: want ErrMissingAccount, got %v", err)
			}

			// 6. Acme rows remain intact.
			if got, err := s.MCPServers().Get(acmeCtx, acmeServerID); err != nil || got.Name != "acme-mcp" {
				t.Errorf("acme MCPServer altered: got=%+v err=%v", got, err)
			}
			if got, err := s.Skills().Get(acmeCtx, acmeSkillID); err != nil || got.Name != "acme-skill" {
				t.Errorf("acme Skill altered: got=%+v err=%v", got, err)
			}
			if got, err := s.SkillRevisions().GetRevision(acmeCtx, acmeSkillID, 1); err != nil || got.Digest != "sha256:acme1" {
				t.Errorf("acme SkillRevision altered: got=%+v err=%v", got, err)
			}
		})
	}
}

// ============================================================================
// AC-3: Given the migration runs twice, when it finishes, then no error is
// raised and the schema is unchanged.
// ============================================================================

func extractGooseUpSQL(t *testing.T, fsys fs.FS, name string) string {
	t.Helper()
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatalf("read migration %s: %v", name, err)
	}
	text := string(raw)
	upIdx := strings.Index(text, "-- +goose Up")
	if upIdx < 0 {
		t.Fatalf("migration %s missing -- +goose Up", name)
	}
	body := text[upIdx+len("-- +goose Up"):]
	if downIdx := strings.Index(body, "-- +goose Down"); downIdx >= 0 {
		body = body[:downIdx]
	}
	return strings.TrimSpace(body)
}

func snapshotSQLiteSchema(t *testing.T, sqlDB *sql.DB, tables []string) string {
	t.Helper()
	ctx := context.Background()
	var b strings.Builder
	sorted := append([]string(nil), tables...)
	sort.Strings(sorted)
	for _, tbl := range sorted {
		rows, err := sqlDB.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", tbl))
		if err != nil {
			t.Fatalf("PRAGMA table_info(%s): %v", tbl, err)
		}
		fmt.Fprintf(&b, "TABLE %s\n", tbl)
		for rows.Next() {
			var cid, notnull, pk int
			var name, typ string
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
				_ = rows.Close()
				t.Fatalf("scan table_info(%s): %v", tbl, err)
			}
			fmt.Fprintf(&b, "  %d:%s:%s:nn=%d:dflt=%s:pk=%d\n", cid, name, typ, notnull, dflt.String, pk)
		}
		_ = rows.Close()
	}

	idxRows, err := sqlDB.QueryContext(ctx,
		`SELECT name, tbl_name, COALESCE(sql, '') FROM sqlite_master WHERE type = 'index' AND tbl_name IN ('mcp_servers','skills','skill_revisions','teach_recordings','plugins_installed') ORDER BY name`,
	)
	if err != nil {
		t.Fatalf("query sqlite indexes: %v", err)
	}
	defer idxRows.Close()
	for idxRows.Next() {
		var name, tbl, ddl string
		if err := idxRows.Scan(&name, &tbl, &ddl); err != nil {
			t.Fatalf("scan sqlite index: %v", err)
		}
		fmt.Fprintf(&b, "INDEX %s ON %s: %s\n", name, tbl, ddl)
	}
	return b.String()
}

func snapshotPostgresSchema(t *testing.T, sqlDB *sql.DB, tables []string) (string, map[string]bool) {
	t.Helper()
	ctx := context.Background()
	var b strings.Builder
	sorted := append([]string(nil), tables...)
	sort.Strings(sorted)
	rlsFlags := make(map[string]bool, len(sorted))

	for _, tbl := range sorted {
		rows, err := sqlDB.QueryContext(ctx, `
			SELECT ordinal_position, column_name, data_type, COALESCE(character_maximum_length, 0), is_nullable, COALESCE(column_default, '')
			FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = $1
			ORDER BY ordinal_position
		`, tbl)
		if err != nil {
			t.Fatalf("query columns for %s: %v", tbl, err)
		}
		fmt.Fprintf(&b, "TABLE %s\n", tbl)
		colCount := 0
		for rows.Next() {
			var pos, maxLen int
			var col, dataType, nullable, dflt string
			if err := rows.Scan(&pos, &col, &dataType, &maxLen, &nullable, &dflt); err != nil {
				_ = rows.Close()
				t.Fatalf("scan column %s: %v", tbl, err)
			}
			colCount++
			fmt.Fprintf(&b, "  %d:%s:%s(%d):null=%s:dflt=%s\n", pos, col, dataType, maxLen, nullable, dflt)
		}
		_ = rows.Close()
		if colCount == 0 {
			t.Fatalf("table %s missing from public schema", tbl)
		}

		idxRows, err := sqlDB.QueryContext(ctx, `
			SELECT indexname, indexdef FROM pg_indexes WHERE schemaname = 'public' AND tablename = $1 ORDER BY indexname
		`, tbl)
		if err != nil {
			t.Fatalf("query pg_indexes for %s: %v", tbl, err)
		}
		for idxRows.Next() {
			var idxName, idxDef string
			if err := idxRows.Scan(&idxName, &idxDef); err != nil {
				_ = idxRows.Close()
				t.Fatalf("scan pg_indexes %s: %v", tbl, err)
			}
			fmt.Fprintf(&b, "  INDEX %s: %s\n", idxName, idxDef)
		}
		_ = idxRows.Close()

		var rls bool
		if err := sqlDB.QueryRowContext(ctx, `
			SELECT c.relrowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'public' AND c.relname = $1
		`, tbl).Scan(&rls); err != nil {
			t.Fatalf("query relrowsecurity for %s: %v", tbl, err)
		}
		rlsFlags[tbl] = rls
		fmt.Fprintf(&b, "  RLS=%v\n", rls)
	}
	return b.String(), rlsFlags
}

func TestAC3_MigrationRunsTwiceSchemaUnchanged(t *testing.T) {
	ctx := context.Background()

	t.Run("sqlite_bot_migration_twice", func(t *testing.T) {
		store, err := Open(ctx, DialectSQLite, ":memory:")
		if err != nil {
			t.Fatalf("Open sqlite: %v", err)
		}
		defer store.Close()

		runner, err := migrate.NewBot(store.sqlDB)
		if err != nil {
			t.Fatalf("migrate.NewBot: %v", err)
		}
		res1, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("first bot Up: %v", err)
		}
		if len(res1.Applied) < 1 || res1.CurrentVersion != res1.TargetVersion {
			t.Fatalf("first bot Up applied %d (v%d/v%d), want >= 1 at target", len(res1.Applied), res1.CurrentVersion, res1.TargetVersion)
		}

		botTables := []string{"mcp_servers", "skills", "skill_revisions", "teach_recordings", "plugins_installed"}
		before := snapshotSQLiteSchema(t, store.sqlDB, botTables)

		// Second Goose Up must be a no-op with zero error.
		res2, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second bot Up: %v", err)
		}
		if len(res2.Applied) != 0 || res2.Pending != 0 {
			t.Fatalf("second bot Up applied=%d pending=%d, want 0/0", len(res2.Applied), res2.Pending)
		}

		// Direct re-execution of raw -- +goose Up SQL must also succeed idempotently.
		rawUp := extractGooseUpSQL(t, db.BotMigrations(), "0001_bot.sql")
		if _, err := store.sqlDB.ExecContext(ctx, rawUp); err != nil {
			t.Fatalf("raw re-execution of 0001_bot.sql failed: %v", err)
		}

		after := snapshotSQLiteSchema(t, store.sqlDB, botTables)
		if before != after {
			t.Fatalf("SQLite schema changed after second migration run:\nBEFORE:\n%s\nAFTER:\n%s", before, after)
		}
	})

	if postgresDBTestsEnabled {
		t.Run("postgres_0006_migration_twice", func(t *testing.T) {
			dsn, ok := openTempPostgresDSN(t)
			if !ok {
				t.Skip("local Postgres unreachable and TEST_DATABASE_URL unset; skipping live Postgres AC-3 subtest")
			}

			runner, err := migrate.OpenCloud(ctx, dsn)
			if err != nil {
				t.Fatalf("migrate.OpenCloud: %v", err)
			}
			defer runner.Close()

			res1, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("first cloud Up: %v", err)
			}
			if len(res1.Applied) < 8 || res1.CurrentVersion != res1.TargetVersion {
				t.Fatalf("first cloud Up applied %d (v%d/v%d), want >= 8 at target", len(res1.Applied), res1.CurrentVersion, res1.TargetVersion)
			}

			pgDB, err := sql.Open("pgx", dsn)
			if err != nil {
				t.Fatalf("sql.Open pgx: %v", err)
			}
			defer pgDB.Close()

			all10Tables := []string{
				"mcp_servers", "mcp_gateway_connections", "skills", "skill_revisions",
				"teach_recordings", "plugins_installed", "publishers", "publisher_keys",
				"registry_plugins", "registry_versions",
			}
			before, rlsBefore := snapshotPostgresSchema(t, pgDB, all10Tables)

			tenantTables := []string{
				"mcp_servers", "mcp_gateway_connections", "skills",
				"skill_revisions", "teach_recordings", "plugins_installed",
			}
			for _, tbl := range tenantTables {
				if !rlsBefore[tbl] {
					t.Errorf("tenant table %s does not have RLS enabled", tbl)
				}
			}

			// Second Goose Up must apply 0 migrations without error.
			res2, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("second cloud Up: %v", err)
			}
			if len(res2.Applied) != 0 || res2.Pending != 0 {
				t.Fatalf("second cloud Up applied=%d pending=%d, want 0/0", len(res2.Applied), res2.Pending)
			}

			// Direct re-execution of 0006_mcp_skills_plugins.sql -- +goose Up must succeed with identical schema.
			rawUp := extractGooseUpSQL(t, db.CloudMigrations(), "0006_mcp_skills_plugins.sql")
			if _, err := pgDB.ExecContext(ctx, rawUp); err != nil {
				t.Fatalf("raw re-execution of 0006_mcp_skills_plugins.sql failed: %v", err)
			}

			after, _ := snapshotPostgresSchema(t, pgDB, all10Tables)
			if before != after {
				t.Fatalf("Postgres schema changed after second migration run:\nBEFORE:\n%s\nAFTER:\n%s", before, after)
			}
		})
	}
}

// ============================================================================
// AC-4: Clean checkout contracts, ULID/char(26)/zero-value semantics,
// structured logging (`db.db_mcp_skills`), secret redaction, and wiring.
// ============================================================================

func TestAC4_CleanCheckoutContractsLoggingAndSecurity(t *testing.T) {
	ctx := context.Background()

	t.Run("ulid_monotonic_and_before_create", func(t *testing.T) {
		prev := ""
		for i := 0; i < 64; i++ {
			id := NewULID()
			if len(id) != ulidCharLen {
				t.Fatalf("NewULID length = %d, want %d", len(id), ulidCharLen)
			}
			if prev != "" && id <= prev {
				t.Fatalf("NewULID not strictly monotonic: %q <= %q", id, prev)
			}
			prev = id
		}

		s := openSQLiteTestStore(t)
		m := MCPServer{
			AccountID: conformance.AcmeAccountID,
			Name:      "auto-ulid",
			Transport: "stdio",
			RunsOn:    "host",
			Scope:     "account",
			Source:    "manual",
			Enabled:   true,
			Version:   1,
		}
		if err := s.DB().Create(&m).Error; err != nil {
			t.Fatalf("GORM Create with empty ID: %v", err)
		}
		if len(m.ID) != ulidCharLen {
			t.Fatalf("BeforeCreate ULID length = %d, want %d", len(m.ID), ulidCharLen)
		}
	})

	t.Run("zero_value_booleans_and_input_validation", func(t *testing.T) {
		for _, b := range activeBackends(t) {
			b := b
			t.Run(b.name, func(t *testing.T) {
				s := b.open(t)
				acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)

				// Short non-26-byte ID ("plugin/github") must round-trip cleanly without Postgres char(26) space padding.
				const shortID = "plugin/github"
				if err := s.MCPServers().PutIfVersion(acmeCtx, MCPServer{
					ID: shortID, Name: "gh", Transport: "streamable-http",
					RunsOn: "cloud", Scope: "account", Source: "plugin",
					Enabled: true, Sampling: true, Version: 1,
				}, 0); err != nil {
					t.Fatalf("PutIfVersion initial short ID: %v", err)
				}
				got, err := s.MCPServers().Get(acmeCtx, shortID)
				if err != nil || got.ID != shortID || !got.Enabled || !got.Sampling {
					t.Fatalf("Get short ID after insert: got=%+v err=%v", got, err)
				}

				// Update booleans from true -> false via PutIfVersion (must not drop zero values).
				if err := s.MCPServers().PutIfVersion(acmeCtx, MCPServer{
					ID: shortID, Name: "gh-disabled", Transport: "streamable-http",
					RunsOn: "cloud", Scope: "account", Source: "plugin",
					Enabled: false, Sampling: false, Version: 2,
				}, 1); err != nil {
					t.Fatalf("PutIfVersion false booleans: %v", err)
				}
				got, err = s.MCPServers().Get(acmeCtx, shortID)
				if err != nil || got.ID != shortID || got.Enabled || got.Sampling || got.Version != 2 {
					t.Fatalf("Get after disabling booleans: got=%+v err=%v", got, err)
				}

				// Same false-boolean check on SkillRepo.PutIfVersion.
				if err := s.Skills().PutIfVersion(acmeCtx, Skill{
					ID: "short-skill", Name: "s1", Description: "d1", Source: "manual",
					Revision: 1, Digest: "sha256:1", ContentRef: "blob:1", Enabled: true,
				}, 0); err != nil {
					t.Fatalf("Skill PutIfVersion initial: %v", err)
				}
				if err := s.Skills().PutIfVersion(acmeCtx, Skill{
					ID: "short-skill", Name: "s1", Description: "d2", Source: "manual",
					Revision: 2, Digest: "sha256:2", ContentRef: "blob:2", Enabled: false,
				}, 1); err != nil {
					t.Fatalf("Skill PutIfVersion disable: %v", err)
				}
				gotSkill, err := s.Skills().Get(acmeCtx, "short-skill")
				if err != nil || gotSkill.ID != "short-skill" || gotSkill.Enabled || gotSkill.Revision != 2 {
					t.Fatalf("Skill Get after disable: got=%+v err=%v", gotSkill, err)
				}

				// Validation edge cases -> ports.ErrInvalidInput.
				if err := s.MCPServers().Put(acmeCtx, MCPServer{
					ID: strings.Repeat("X", 27), Name: "too-long", Transport: "stdio",
					RunsOn: "host", Scope: "account", Source: "manual", Version: 1,
				}); !errors.Is(err, ports.ErrInvalidInput) {
					t.Errorf("27-byte ID: want ErrInvalidInput, got %v", err)
				}
				if err := s.MCPServers().Put(acmeCtx, MCPServer{
					ID: "01J0NEGVER0000000000000001", Name: "neg-ver", Transport: "stdio",
					RunsOn: "host", Scope: "account", Source: "manual", Version: -1,
				}); !errors.Is(err, ports.ErrInvalidInput) {
					t.Errorf("negative version: want ErrInvalidInput, got %v", err)
				}
				if err := s.MCPServers().Put(acmeCtx, MCPServer{
					ID: "01J0BADJSON000000000000001", Name: "bad-json", Transport: "stdio",
					Args: NullableJSONRaw(`{not json`), RunsOn: "host", Scope: "account", Source: "manual", Version: 1,
				}); !errors.Is(err, ports.ErrInvalidInput) {
					t.Errorf("invalid JSON args: want ErrInvalidInput, got %v", err)
				}
				if _, err := s.MCPServers().List(acmeCtx, ports.ListOpts{Cursor: "!!!not-base64!!!"}); !errors.Is(err, ports.ErrInvalidInput) {
					t.Errorf("malformed cursor: want ErrInvalidInput, got %v", err)
				}
				if err := s.PublisherKeys().Put(ctx, PublisherKey{
					ID: "01J0EMPTYKEY00000000000001", PublisherID: "01J0PUB0000000000000000001", PublicKey: nil,
				}); !errors.Is(err, ports.ErrInvalidInput) {
					t.Errorf("empty public_key: want ErrInvalidInput, got %v", err)
				}
				if err := s.RegistryVersions().Put(ctx, RegistryVersion{
					Name: "acme/x", Version: "1.0.0", Digest: "sha256:x",
					Signature: nil, BlobSHA: strings.Repeat("a", 64), PriceMicros: 0,
				}); !errors.Is(err, ports.ErrInvalidInput) {
					t.Errorf("empty signature: want ErrInvalidInput, got %v", err)
				}
				if err := s.RegistryVersions().Put(ctx, RegistryVersion{
					Name: "acme/x", Version: "1.0.0", Digest: "sha256:x",
					Signature: []byte("sig"), BlobSHA: strings.Repeat("a", 64), PriceMicros: -5,
				}); !errors.Is(err, ports.ErrInvalidInput) {
					t.Errorf("negative price_micros: want ErrInvalidInput, got %v", err)
				}
			})
		}
	})

	t.Run("structured_logging_and_no_secret_leakage", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
		s := openSQLiteTestStore(t, WithLogger(logger), WithClock(clk))
		acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)

		const (
			secretCiphertext = "SUPER_SECRET_TOKEN_CIPHERTEXT_99999"
			secretPubKey     = "SUPER_SECRET_PUBKEY_BYTES_88888"
			secretSig        = "SUPER_SECRET_SIGNATURE_BYTES_77777"
		)
		const srvID = "01J0LOGSRV0000000000000001"
		if err := s.MCPServers().Put(acmeCtx, MCPServer{
			ID: srvID, Name: "logged-mcp", Transport: "streamable-http",
			RunsOn: "cloud", Scope: "account", Source: "manual", Enabled: true, Version: 1,
		}); err != nil {
			t.Fatalf("Put mcp_server: %v", err)
		}
		if err := s.MCPGatewayConnections().Put(acmeCtx, MCPGatewayConnection{
			ID: "01J0LOGGW00000000000000001", ServerID: srvID,
			TokenCiphertext: []byte(secretCiphertext), Status: "connected",
		}); err != nil {
			t.Fatalf("Put gateway connection: %v", err)
		}
		if err := s.Publishers().Put(ctx, Publisher{
			ID: "01J0LOGPUB0000000000000001", AccountID: conformance.AcmeAccountID, Namespace: "logged-pub",
		}); err != nil {
			t.Fatalf("Put publisher: %v", err)
		}
		if err := s.PublisherKeys().Put(ctx, PublisherKey{
			ID: "01J0LOGKEY0000000000000001", PublisherID: "01J0LOGPUB0000000000000001",
			PublicKey: []byte(secretPubKey),
		}); err != nil {
			t.Fatalf("Put publisher key: %v", err)
		}
		if err := s.RegistryPlugins().Put(ctx, RegistryPlugin{
			Name: "logged-pub/p1", PublisherID: "01J0LOGPUB0000000000000001", Listing: "public",
		}); err != nil {
			t.Fatalf("Put registry plugin: %v", err)
		}
		if err := s.RegistryVersions().Put(ctx, RegistryVersion{
			Name: "logged-pub/p1", Version: "1.0.0", Digest: "sha256:d",
			Signature: []byte(secretSig), BlobSHA: strings.Repeat("b", 64),
			Permissions: JSONRaw(`{}`), PriceMicros: 0,
		}); err != nil {
			t.Fatalf("Put registry version: %v", err)
		}

		// Also verify LogValue redaction on sensitive structs directly.
		logger.Info("redaction-check",
			slog.Any("conn", MCPGatewayConnection{ID: "c1", TokenCiphertext: []byte(secretCiphertext), Status: "connected"}),
			slog.Any("key", PublisherKey{ID: "k1", PublicKey: []byte(secretPubKey)}),
			slog.Any("ver", RegistryVersion{Name: "p", Version: "1", Signature: []byte(secretSig)}),
		)

		rawLogs := buf.String()
		for _, secret := range []string{secretCiphertext, secretPubKey, secretSig} {
			if strings.Contains(rawLogs, secret) {
				t.Fatalf("structured logs leaked sensitive material %q:\n%s", secret, rawLogs)
			}
		}

		// Parse first db.db_mcp_skills line and assert required fields.
		var foundEvent bool
		for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid JSON log line %q: %v", line, err)
			}
			if rec["msg"] != LogEvent {
				continue
			}
			foundEvent = true
			for _, field := range []string{"account_id", "bot_id", "run_id", "outcome", "version", "commit"} {
				if _, ok := rec[field]; !ok {
					t.Errorf("db.db_mcp_skills log missing required field %q: %s", field, line)
				}
			}
			if rec["version"] != buildinfo.FullVersion() {
				t.Errorf("log version = %v, want %q", rec["version"], buildinfo.FullVersion())
			}
			if rec["commit"] != buildinfo.ShortHash() {
				t.Errorf("log commit = %v, want %q", rec["commit"], buildinfo.ShortHash())
			}
		}
		if !foundEvent {
			t.Fatalf("no %q log event emitted", LogEvent)
		}

		// Ensure JSON marshaling of MCPGatewayConnection omits TokenCiphertext.
		marshaled, err := json.Marshal(MCPGatewayConnection{
			ID: "c1", AccountID: conformance.AcmeAccountID, ServerID: srvID,
			TokenCiphertext: []byte(secretCiphertext), Status: "connected",
		})
		if err != nil {
			t.Fatalf("json.Marshal MCPGatewayConnection: %v", err)
		}
		if strings.Contains(string(marshaled), secretCiphertext) {
			t.Fatalf("json.Marshal leaked TokenCiphertext: %s", string(marshaled))
		}
	})

	t.Run("dsn_redaction_and_db_ownership", func(t *testing.T) {
		const secret = "superSecretPgPass98765"
		badDSNs := []string{
			"postgres://hugo:" + secret + "@127.0.0.1:1/hugo?sslmode=disable",
			"postgres://hugo:p%ss" + secret + "@127.0.0.1:1/hugo",
			"host=127.0.0.1 port=1 user=hugo password=" + secret + " dbname=hugo",
		}
		for _, dsn := range badDSNs {
			shortCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, err := Open(shortCtx, DialectPostgres, dsn)
			cancel()
			if err == nil {
				t.Fatalf("Open(%q) unexpectedly succeeded", dsn)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("Open error leaked password %q: %v", secret, err)
			}
		}

		if _, err := Open(ctx, Dialect("mysql"), ":memory:"); !errors.Is(err, ErrUnsupportedDialect) {
			t.Errorf("Open(mysql): want ErrUnsupportedDialect, got %v", err)
		}
		if _, err := New(DialectSQLite, nil); !errors.Is(err, ports.ErrInvalidInput) {
			t.Errorf("New(nil): want ErrInvalidInput, got %v", err)
		}
		if _, err := NewFromGORM(DialectSQLite, nil); !errors.Is(err, ports.ErrInvalidInput) {
			t.Errorf("NewFromGORM(nil): want ErrInvalidInput, got %v", err)
		}

		// File-backed SQLite DB ownership: Open owns & closes; New borrows & leaves open.
		dbPath := filepath.Join(t.TempDir(), "mcpskills.db")
		owned, err := Open(ctx, DialectSQLite, dbPath)
		if err != nil {
			t.Fatalf("Open file sqlite: %v", err)
		}
		if err := owned.Close(); err != nil {
			t.Fatalf("owned.Close: %v", err)
		}

		rawDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("sql.Open sqlite: %v", err)
		}
		defer rawDB.Close()
		borrowed, err := New(DialectSQLite, rawDB)
		if err != nil {
			t.Fatalf("New borrowed sqlite: %v", err)
		}
		if err := borrowed.Close(); err != nil {
			t.Fatalf("borrowed.Close: %v", err)
		}
		if err := rawDB.PingContext(ctx); err != nil {
			t.Errorf("borrowed sql.DB closed by Store.Close(): %v", err)
		}
	})

	t.Run("cross_store_tx_isolation", func(t *testing.T) {
		storeA := openSQLiteTestStore(t)
		storeB := openSQLiteTestStore(t)
		acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)

		rollbackErr := errors.New("rollback storeA")
		err := storeA.InTx(acmeCtx, func(txCtx context.Context) error {
			if err := storeA.MCPServers().Put(txCtx, MCPServer{
				ID: "01J0TXA0000000000000000001", Name: "only-in-A", Transport: "stdio",
				RunsOn: "host", Scope: "account", Source: "manual", Enabled: true, Version: 1,
			}); err != nil {
				return err
			}
			// storeB must use its own DB handle rather than storeA's transaction.
			if err := storeB.MCPServers().Put(txCtx, MCPServer{
				ID: "01J0TXB0000000000000000001", Name: "only-in-B", Transport: "stdio",
				RunsOn: "host", Scope: "account", Source: "manual", Enabled: true, Version: 1,
			}); err != nil {
				return err
			}
			return rollbackErr
		})
		if !errors.Is(err, rollbackErr) {
			t.Fatalf("storeA.InTx: want rollbackErr, got %v", err)
		}
		if _, err := storeA.MCPServers().Get(acmeCtx, "01J0TXA0000000000000000001"); !errors.Is(err, ports.ErrNotFound) {
			t.Errorf("storeA rolled-back row still visible: %v", err)
		}
		if got, err := storeB.MCPServers().Get(acmeCtx, "01J0TXB0000000000000000001"); err != nil || got.Name != "only-in-B" {
			t.Errorf("storeB row lost or hijacked by storeA tx: got=%+v err=%v", got, err)
		}
	})

	t.Run("wire_cloud_noop_without_dsn_and_live_with_postgres", func(t *testing.T) {
		a, err := app.New(ctx, app.Config{
			Role:        app.RoleAPI,
			ServiceName: "hugo-cloud-api",
			Env:         "local",
			ListenAddr:  "127.0.0.1:0",
		}, app.WithRegistrations(WireCloud))
		if err != nil {
			t.Fatalf("app.New without DatabaseURL: %v", err)
		}
		defer func() { _ = a.Close(ctx) }()
		if _, ok := a.Repos.Lookup(RepoNameMCPServers); ok {
			t.Errorf("expected WireCloud to no-op without DatabaseURL")
		}

		dsn, ok := openTempPostgresDSN(t)
		if !ok {
			return
		}
		runner, err := migrate.OpenCloud(ctx, dsn)
		if err != nil {
			t.Fatalf("migrate.OpenCloud: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			_ = runner.Close()
			t.Fatalf("cloud Up: %v", err)
		}
		_ = runner.Close()

		wiredApp, err := app.New(ctx, app.Config{
			Role:        app.RoleAPI,
			ServiceName: "hugo-cloud-api",
			Env:         "local",
			ListenAddr:  "127.0.0.1:0",
			DatabaseURL: dsn,
		}, app.WithRegistrations(WireCloud))
		if err != nil {
			t.Fatalf("app.New with Postgres DatabaseURL: %v", err)
		}
		defer func() { _ = wiredApp.Close(ctx) }()

		if wiredApp.Tx == nil {
			t.Fatalf("expected WireCloud to populate App.Tx")
		}
		for _, name := range []string{
			RepoNameMCPServers, RepoNameMCPGatewayConnections, RepoNameSkills,
			RepoNameSkillRevisions, RepoNameTeachRecordings, RepoNamePluginsInstalled,
			RepoNamePublishers, RepoNamePublisherKeys, RepoNameRegistryPlugins,
			RepoNameRegistryVersions,
		} {
			if _, ok := wiredApp.Repos.Lookup(name); !ok {
				t.Errorf("WireCloud did not register repo %q", name)
			}
		}
	})
}
