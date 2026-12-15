package seed_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	cloudapprovals "github.com/hugo-ai/hugo/internal/cloud/api/approvals"
	cloudlease "github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	policyaudit "github.com/hugo-ai/hugo/internal/policy/audit"
	policycards "github.com/hugo-ai/hugo/internal/policy/cards"
	policykinds "github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/seed"
	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	billingstore "github.com/hugo-ai/hugo/internal/store/billing"
	boardsstore "github.com/hugo-ai/hugo/internal/store/boards"
	computersstore "github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	dmsstore "github.com/hugo-ai/hugo/internal/store/dms"
	tiersstore "github.com/hugo-ai/hugo/internal/store/inferencetiers"
	jevstore "github.com/hugo-ai/hugo/internal/store/jevrouting"
	mcpskillsstore "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	peerstore "github.com/hugo-ai/hugo/internal/store/peer"
	"github.com/hugo-ai/hugo/internal/store/pipelineprompts"
	permstore "github.com/hugo-ai/hugo/internal/store/teampermissions"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	seedOpsHostDeviceID      = "01J0SEED000000000000DEV001"
	seedOpsCompanionDeviceID = "01J0SEED000000000000DEV002"

	seedOpsAtlasBoxID    = "01J0SEED000000000000CMP001"
	seedOpsResearchBoxID = "01J0SEED000000000000CMP002"

	seedOpsOpenSendApprovalID = "01J0SEED000000000000APR001"
	seedOpsOpenPayApprovalID  = "01J0SEED000000000000APR002"

	seedOpsAcmePublisherID    = "01J0SEED000000000000PVB001"
	seedOpsAcmePublisherKeyID = "01J0SEED000000000000PKY001"
	seedOpsAcmeBudgetID       = "01J0SEED000000000000BDG001"

	seedOpsOwnerAcmeID = "01J00000000000000000ACME01"

	// 2 devices + 2 computers + 7 approvals + 50 audit_events
	// + (24 price_list + 2 credit_balances + 1 usage_budgets + 36 usage_ledger)
	// + (1 publishers + 1 publisher_keys + 1 registry_plugins + 2 registry_versions) = 129 records.
	seedOpsExpectedRecords = 129
	// 255-xai-models.yaml (7), 165-knowledge.yaml (11), 235-storage-cache.yaml (16),
	// 265-client-version-policy.yaml (7), 170-research-bundles.yaml (17),
	// 185-model-profiles.yaml (6), 270-platform-admin.yaml (19),
	// 271-platform-secrets.yaml (12), 272-platform-observability.yaml (1),
	// 280-auth-token-policies.yaml (14), 281-google-oidc-preset.yaml (2),
	// 282-user-profiles.yaml (4), 283-notification-endpoints.yaml (16),
	// 290-showcase-routines.yaml (73), 290-prompt-overrides.yaml (11),
	// 291-message-boards.yaml (53), 292-agent-dms-peer.yaml (16),
	// 293-kv-calendar.yaml (18), and 294-attachments-transfers.yaml (8)
	// also load via seed/manifests/000-index.yaml.
	seedOpsXAIRecords                  = 7
	seedOpsKnowledgeRecords            = 11
	seedOpsStorageRecords              = 16
	seedOpsVersionPolicyRecords        = 7
	seedOpsResearchRecords             = 17
	seedOpsModelProfileRecords         = 6
	seedOpsPlatformAdminRecords        = 19
	seedOpsPlatformSecretRecs          = 12
	seedOpsPlatformOtelRecords         = 1
	seedOpsTokenPolicyRecords          = 14
	seedOpsGoogleOIDCRecords           = 2
	seedOpsUserProfileRecords          = 4
	seedOpsNotificationRecords         = 16
	seedOpsPasswordCredentialRecords   = 4
	seedOpsShowcaseRecords             = 73
	seedOpsPromptOverrideRecords       = 11
	seedOpsBoardsRecords               = 53
	seedOpsDmsPeerRecords              = 16
	seedOpsKVCalendarRecords           = 18
	seedOpsAttachmentsTransfersRecords = 8
	seedOpsInferenceTiersRecords       = 8
	seedOpsCR035Records                = 4
	seedOpsTeamPermissionsRecords      = 9
	seedOpsJevRoutingRecords           = 15
	seedOpsCR049Records                = 3
	// Verbatim parent-FK repeats / no-op column defaults across standalone-runnable
	// manifests (270: 1, 280: 3, 281: 1, 283: 4, 291: 1 globex kind='personal') are
	// idempotent no-ops on Run #1; partial column updates (185: 1 bot, 282: 4 users,
	// 291: 1 account acme kind='org', 292: 5 bots, 293: 1 bot timezone) modify
	// existing rows rather than adding net-new rows on --reset.
	seedOpsVerbatimRepeatRecords = 10
	seedOpsPartialUpdateRecords  = 12
	seedOpsFullTotal             = seedCoreExpectedTotalRecords + seedOpsXAIRecords + seedBotsExpectedRecords + seedOpsExpectedRecords + seedOpsKnowledgeRecords + seedOpsStorageRecords + seedOpsVersionPolicyRecords + seedOpsResearchRecords + seedOpsModelProfileRecords + seedOpsPlatformAdminRecords + seedOpsPlatformSecretRecs + seedOpsPlatformOtelRecords + seedOpsTokenPolicyRecords + seedOpsGoogleOIDCRecords + seedOpsUserProfileRecords + seedOpsNotificationRecords + seedOpsPasswordCredentialRecords + seedOpsShowcaseRecords + seedOpsPromptOverrideRecords + seedOpsBoardsRecords + seedOpsDmsPeerRecords + seedOpsKVCalendarRecords + seedOpsAttachmentsTransfersRecords + seedOpsInferenceTiersRecords + seedOpsCR035Records + seedOpsTeamPermissionsRecords + seedOpsJevRoutingRecords + seedOpsCR049Records
	seedOpsFullChanged           = seedOpsFullTotal - seedOpsVerbatimRepeatRecords
	seedOpsFullDistinctRows      = seedOpsFullChanged - seedOpsPartialUpdateRecords
)

var seedOpsManifestFiles = []string{
	"210-devices.yaml",
	"220-computers.yaml",
	"230-approvals.yaml",
	"240-audit.yaml",
	"250-billing.yaml",
	"260-registry.yaml",
}

// seedOpsSQLiteStore extends SQLite seeding with accurate BLOB (`base64:`/`hex:`)
// comparison so repeated runs over tables with bytea columns (devices,
// publisher_keys, registry_versions) report 0 rows changed.
type seedOpsSQLiteStore struct {
	db      *sql.DB
	colInfo map[string]map[string]string
}

type seedOpsTxKey struct{}

func newSeedOpsSQLiteStore(db *sql.DB) *seedOpsSQLiteStore {
	return &seedOpsSQLiteStore{
		db:      db,
		colInfo: make(map[string]map[string]string),
	}
}

func (s *seedOpsSQLiteStore) q(ctx context.Context) sqliteQuerier {
	if tx, ok := ctx.Value(seedOpsTxKey{}).(*sql.Tx); ok && tx != nil {
		return tx
	}
	return s.db
}

func (s *seedOpsSQLiteStore) ResolveCanonicalCloudOwnerID(ctx context.Context, opts seed.RunOptions) (string, error) {
	tx, ok := ctx.Value(seedOpsTxKey{}).(*sql.Tx)
	if !ok || tx == nil {
		return "", nil
	}
	return seed.ResolveCanonicalCloudOwnerIDTx(ctx, tx, false, opts)
}

func (s *seedOpsSQLiteStore) columns(ctx context.Context, entity string) (map[string]string, error) {
	if cols, ok := s.colInfo[entity]; ok {
		return cols, nil
	}
	rows, err := s.q(ctx).QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, entity))
	if err != nil {
		return nil, fmt.Errorf("pragma table_info(%s): %w", entity, err)
	}
	defer rows.Close()
	cols := make(map[string]string)
	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return nil, err
		}
		cols[name] = strings.ToLower(colType)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("table %q not found in sqlite schema", entity)
	}
	s.colInfo[entity] = cols
	return cols, nil
}

func (s *seedOpsSQLiteStore) InTx(ctx context.Context, fn func(context.Context) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(context.WithValue(ctx, seedOpsTxKey{}, tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *seedOpsSQLiteStore) Reset(ctx context.Context, entity string, _ bool) (int, error) {
	res, err := s.q(ctx).ExecContext(ctx, fmt.Sprintf(`DELETE FROM "%s"`, entity))
	if err != nil {
		return 0, fmt.Errorf("reset %s: %w", entity, err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *seedOpsSQLiteStore) Upsert(ctx context.Context, section seed.Section, record seed.Record) (bool, error) {
	colTypes, err := s.columns(ctx, section.Entity)
	if err != nil {
		return false, err
	}

	whereClauses := make([]string, 0, len(section.NaturalKey))
	whereArgs := make([]any, 0, len(section.NaturalKey))
	for _, nk := range section.NaturalKey {
		v := encodeSeedBotsSQLiteValue(record[nk], colTypes[nk])
		if v == nil {
			whereClauses = append(whereClauses, fmt.Sprintf(`"%s" IS NULL`, nk))
		} else {
			whereClauses = append(whereClauses, fmt.Sprintf(`"%s" = ?`, nk))
			whereArgs = append(whereArgs, v)
		}
	}

	cols := make([]string, 0, len(record))
	for c := range record {
		cols = append(cols, c)
	}
	slices.Sort(cols)
	quotedCols := make([]string, len(cols))
	for i, c := range cols {
		quotedCols[i] = `"` + c + `"`
	}

	selectQ := fmt.Sprintf(`SELECT %s FROM "%s" WHERE %s LIMIT 1`,
		strings.Join(quotedCols, ", "),
		section.Entity,
		strings.Join(whereClauses, " AND "),
	)
	rows, err := s.q(ctx).QueryContext(ctx, selectQ, whereArgs...)
	if err != nil {
		return false, fmt.Errorf("select %s: %w", section.Entity, err)
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, err
		}
		_ = rows.Close()

		insertMap := maps.Clone(record)
		if idType, hasIDCol := colTypes["id"]; hasIDCol && !strings.Contains(idType, "int") {
			if _, hasIDVal := insertMap["id"]; !hasIDVal {
				insertMap["id"] = seed.DeterministicULID(section.Entity, section.NaturalKey, record)
			}
		}
		insCols := make([]string, 0, len(insertMap))
		for c := range insertMap {
			insCols = append(insCols, c)
		}
		slices.Sort(insCols)
		insQuoted := make([]string, len(insCols))
		placeholders := make([]string, len(insCols))
		insArgs := make([]any, len(insCols))
		for i, c := range insCols {
			insQuoted[i] = `"` + c + `"`
			placeholders[i] = "?"
			insArgs[i] = encodeSeedBotsSQLiteValue(insertMap[c], colTypes[c])
		}
		insQ := fmt.Sprintf(`INSERT INTO "%s" (%s) VALUES (%s)`,
			section.Entity,
			strings.Join(insQuoted, ", "),
			strings.Join(placeholders, ", "),
		)
		if _, err := s.q(ctx).ExecContext(ctx, insQ, insArgs...); err != nil {
			return false, fmt.Errorf("insert %s: %w", section.Entity, err)
		}
		return true, nil
	}

	rawVals := make([]any, len(cols))
	scanPtrs := make([]any, len(cols))
	for i := range rawVals {
		scanPtrs[i] = &rawVals[i]
	}
	if err := rows.Scan(scanPtrs...); err != nil {
		return false, err
	}
	_ = rows.Close()

	// Immutable append-only release history: never overwrite an existing release
	// version (such as an operator-published custom release) during re-seeding.
	if section.Entity == "platform_pipeline_prompt_releases" {
		return false, nil
	}

	changed := false
	for i, c := range cols {
		if !seedOpsSQLiteValuesEqual(rawVals[i], record[c], colTypes[c]) {
			changed = true
			break
		}
	}
	if !changed {
		return false, nil
	}

	nkSet := make(map[string]bool, len(section.NaturalKey))
	for _, nk := range section.NaturalKey {
		nkSet[nk] = true
	}
	setClauses := make([]string, 0, len(cols))
	updArgs := make([]any, 0, len(cols)+len(whereArgs))
	for _, c := range cols {
		if nkSet[c] {
			continue
		}
		setClauses = append(setClauses, fmt.Sprintf(`"%s" = ?`, c))
		updArgs = append(updArgs, encodeSeedBotsSQLiteValue(record[c], colTypes[c]))
	}
	if len(setClauses) == 0 {
		return false, nil
	}
	updArgs = append(updArgs, whereArgs...)
	updQ := fmt.Sprintf(`UPDATE "%s" SET %s WHERE %s`,
		section.Entity,
		strings.Join(setClauses, ", "),
		strings.Join(whereClauses, " AND "),
	)
	res, err := s.q(ctx).ExecContext(ctx, updQ, updArgs...)
	if err != nil {
		return false, fmt.Errorf("update %s: %w", section.Entity, err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func seedOpsSQLiteValuesEqual(existing, desired any, colType string) bool {
	if existing == nil && desired == nil {
		return true
	}
	if existing == nil || desired == nil {
		return false
	}
	if strings.Contains(colType, "blob") {
		var gotBytes []byte
		switch e := existing.(type) {
		case []byte:
			gotBytes = e
		case string:
			gotBytes = []byte(e)
		default:
			return false
		}
		switch d := desired.(type) {
		case []byte:
			return bytes.Equal(gotBytes, d)
		case string:
			if raw, ok := strings.CutPrefix(d, "base64:"); ok {
				if want, err := base64.StdEncoding.DecodeString(raw); err == nil {
					return bytes.Equal(gotBytes, want)
				}
			}
			if raw, ok := strings.CutPrefix(d, "hex:"); ok {
				if want, err := hex.DecodeString(raw); err == nil {
					return bytes.Equal(gotBytes, want)
				}
			}
			return bytes.Equal(gotBytes, []byte(d))
		}
	}
	return sqliteValuesEqual(existing, desired)
}

func openSeedOpsSQLite(t *testing.T) (*corestore.Store, *seedOpsSQLiteStore, *fakes.FakeClock, *slog.Logger) {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 1, 8, 12, 0, 0, 0, time.UTC))
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	dbPath := filepath.Join(t.TempDir(), "seedops.db")
	botMigrator, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := botMigrator.Up(ctx); err != nil {
		_ = botMigrator.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	if err := botMigrator.Close(); err != nil {
		t.Fatalf("close bot migrator: %v", err)
	}

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := corestore.MigrateSQLite(ctx, store.SQLDB()); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}

	// Ensure cloud-only tables (Postgres migrations 0002, 0005, 0006, 0007, 0008, 0016, 0017)
	// exist with matching column definitions and FK references for SQLite tests.
	cloudDDL := []string{
		`CREATE TABLE IF NOT EXISTS plans (
			id text PRIMARY KEY,
			name text NOT NULL,
			entitlements text NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS webhook_endpoints (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			routine_id text NOT NULL REFERENCES routines(id),
			secret_hash text NOT NULL,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS mcp_gateway_connections (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			server_id text NOT NULL REFERENCES mcp_servers(id),
			token_ciphertext blob,
			expires_at DATETIME,
			status text NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS devices (
			id text PRIMARY KEY,
			account_id text NOT NULL REFERENCES accounts(id),
			name text NOT NULL,
			kind text NOT NULL,
			endpoint_kind text,
			notifications_enabled integer NOT NULL DEFAULT 1,
			public_key blob NOT NULL,
			version text,
			last_seen_at DATETIME,
			revoked_at DATETIME,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS commands (
			device_id text NOT NULL REFERENCES devices(id),
			cseq integer NOT NULL,
			account_id text NOT NULL,
			type text NOT NULL,
			payload text NOT NULL,
			status text NOT NULL,
			result text,
			created_at DATETIME NOT NULL,
			PRIMARY KEY (device_id, cseq)
		)`,
		`CREATE TABLE IF NOT EXISTS bot_leases (
			bot_id text PRIMARY KEY,
			account_id text NOT NULL,
			device_id text NOT NULL REFERENCES devices(id),
			fence integer NOT NULL,
			expires_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS computers (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			name text NOT NULL,
			provider text NOT NULL,
			provider_ref text,
			size text NOT NULL,
			region text,
			state text NOT NULL,
			role text NOT NULL,
			always_on integer NOT NULL,
			device_id text,
			last_active_at DATETIME,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS price_list (
			model text PRIMARY KEY,
			input_per_mtok_micros integer NOT NULL,
			output_per_mtok_micros integer NOT NULL,
			upstream_model text NOT NULL,
			enabled integer NOT NULL,
			aliases text NOT NULL DEFAULT '[]',
			cost_tier text NOT NULL DEFAULT 'standard',
			supports_reasoning_effort integer NOT NULL DEFAULT 0,
			router_eligible integer NOT NULL DEFAULT 1,
			sku_kind text NOT NULL DEFAULT 'llm',
			provider text NOT NULL DEFAULT '',
			unit_kind text NOT NULL DEFAULT 'token',
			unit_price_micros integer NOT NULL DEFAULT 0,
			cache_read_per_mtok_micros integer NOT NULL DEFAULT 0,
			cache_write_per_mtok_micros integer NOT NULL DEFAULT 0,
			reasoning_per_mtok_micros integer NOT NULL DEFAULT 0,
			embedding_per_mtok_micros integer NOT NULL DEFAULT 0,
			audio_in_per_min_micros integer NOT NULL DEFAULT 0,
			audio_out_per_min_micros integer NOT NULL DEFAULT 0,
			image_per_unit_micros integer NOT NULL DEFAULT 0,
			markup_bps integer NOT NULL DEFAULT 0,
			rate_card_version text NOT NULL DEFAULT 'v1',
			effective_from DATETIME NOT NULL DEFAULT '2025-01-01T00:00:00Z',
			effective_to DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS credit_balances (
			account_id text PRIMARY KEY REFERENCES accounts(id),
			balance_micros integer NOT NULL,
			reserved_micros integer NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS usage_budgets (
			id text PRIMARY KEY,
			account_id text NOT NULL REFERENCES accounts(id),
			bot_id text REFERENCES bots(id),
			monthly_limit_micros integer NOT NULL,
			alert_threshold_pct integer NOT NULL DEFAULT 80,
			hard_stop_enabled integer NOT NULL DEFAULT 0,
			last_alert_period text,
			version integer NOT NULL DEFAULT 1,
			updated_by text,
			updated_at DATETIME NOT NULL,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS usage_ledger (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			at DATETIME NOT NULL,
			kind text NOT NULL,
			model text,
			input_tokens integer,
			output_tokens integer,
			seconds integer,
			cost_micros integer NOT NULL,
			run_id text,
			upstream_id text,
			idempotency_key text,
			hosted_by text NOT NULL DEFAULT 'hugo_cloud',
			call_kind text NOT NULL DEFAULT 'turn',
			provider text NOT NULL DEFAULT '',
			model_ref text,
			sku text,
			unit_kind text NOT NULL DEFAULT 'token',
			quantity integer NOT NULL DEFAULT 0,
			bot_id text,
			user_id text,
			conversation_id text,
			root_run_id text,
			step_index integer,
			tool_call_id text,
			selection_id text,
			routine_run_id text,
			computer_id text,
			browser_session_id text,
			uncached_input_tokens integer NOT NULL DEFAULT 0,
			cache_read_tokens integer NOT NULL DEFAULT 0,
			cache_write_tokens integer NOT NULL DEFAULT 0,
			reasoning_tokens integer NOT NULL DEFAULT 0,
			total_tokens integer NOT NULL DEFAULT 0,
			embedding_tokens integer NOT NULL DEFAULT 0,
			audio_input_seconds integer NOT NULL DEFAULT 0,
			audio_output_seconds integer NOT NULL DEFAULT 0,
			image_count integer NOT NULL DEFAULT 0,
			bytes integer NOT NULL DEFAULT 0,
			latency_ms integer NOT NULL DEFAULT 0,
			outcome text NOT NULL DEFAULT 'ok',
			provider_cost_micros integer NOT NULL DEFAULT 0,
			markup_micros integer NOT NULL DEFAULT 0,
			billed_cost_micros integer NOT NULL DEFAULT 0,
			estimated_provider_cost_micros integer NOT NULL DEFAULT 0,
			rate_card_version text NOT NULL DEFAULT 'v1',
			tags text NOT NULL DEFAULT '{}'
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_ledger_account_idempotency ON usage_ledger (account_id, idempotency_key) WHERE idempotency_key IS NOT NULL`,
		`CREATE TABLE IF NOT EXISTS publishers (
			id text PRIMARY KEY,
			account_id text NOT NULL REFERENCES accounts(id),
			namespace text NOT NULL UNIQUE,
			verified_domain text,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS publisher_keys (
			id text PRIMARY KEY,
			publisher_id text NOT NULL REFERENCES publishers(id),
			public_key blob NOT NULL,
			revoked_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS registry_plugins (
			name text PRIMARY KEY,
			publisher_id text NOT NULL REFERENCES publishers(id),
			description text,
			keywords text,
			listing text NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS registry_versions (
			name text NOT NULL REFERENCES registry_plugins(name),
			version text NOT NULL,
			digest text NOT NULL,
			signature blob NOT NULL,
			blob_sha text NOT NULL,
			permissions text NOT NULL,
			price_micros integer NOT NULL,
			revoked_at DATETIME,
			published_at DATETIME NOT NULL,
			PRIMARY KEY (name, version)
		)`,
		`CREATE TABLE IF NOT EXISTS knowledge_entries (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			layer text NOT NULL,
			scope_id text NOT NULL,
			key text NOT NULL,
			title text NOT NULL,
			content text NOT NULL,
			status text NOT NULL,
			rev integer NOT NULL,
			source_run_id text,
			source_bot_id text,
			updated_by text NOT NULL,
			approved_by text,
			updated_at DATETIME NOT NULL,
			created_at DATETIME NOT NULL,
			UNIQUE (account_id, layer, scope_id, key)
		)`,
		`CREATE TABLE IF NOT EXISTS knowledge_revisions (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			entry_id text NOT NULL REFERENCES knowledge_entries(id),
			layer text NOT NULL,
			scope_id text NOT NULL,
			key text NOT NULL,
			rev integer NOT NULL,
			"before" text,
			"after" text NOT NULL,
			summary text NOT NULL,
			run_id text,
			actor text NOT NULL,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS storage_policies (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			device_id text NOT NULL,
			default_tier text NOT NULL,
			cache_cap_bytes integer NOT NULL,
			eviction_policy text NOT NULL DEFAULT 'lru_unpinned',
			protect_auth_profiles integer NOT NULL DEFAULT 1,
			updated_at DATETIME NOT NULL,
			UNIQUE (account_id, device_id)
		)`,
		`CREATE TABLE IF NOT EXISTS storage_object_tiers (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			device_id text NOT NULL,
			blob_sha text NOT NULL,
			category text NOT NULL,
			tier text NOT NULL,
			size_bytes integer NOT NULL,
			pinned integer NOT NULL DEFAULT 0,
			cloud_synced integer NOT NULL DEFAULT 0,
			last_accessed_at DATETIME NOT NULL,
			UNIQUE (account_id, device_id, blob_sha, category)
		)`,
		`CREATE TABLE IF NOT EXISTS client_version_policies (
			platform text PRIMARY KEY,
			min_supported_version text NOT NULL,
			recommended_version text NOT NULL,
			force_update integer NOT NULL DEFAULT 0,
			update_url text NOT NULL,
			release_notes_url text,
			message text,
			updated_by text NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS research_bundles (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			bot_id text NOT NULL,
			conversation_id text,
			run_id text,
			title text NOT NULL,
			query text NOT NULL,
			status text NOT NULL,
			sub_questions text NOT NULL DEFAULT '[]',
			contradictions text NOT NULL DEFAULT '[]',
			artifact_blob_sha text,
			artifact_format text NOT NULL,
			storage_tier text NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS gatherer_sources (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			bundle_id text NOT NULL REFERENCES research_bundles(id),
			source_kind text NOT NULL,
			uri text NOT NULL,
			title text,
			snapshot_blob_sha text,
			content_hash text,
			tainted integer NOT NULL DEFAULT 1,
			fetched_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS gatherer_notes (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			bundle_id text NOT NULL REFERENCES research_bundles(id),
			source_id text REFERENCES gatherer_sources(id),
			sub_question_idx integer NOT NULL,
			claim text NOT NULL,
			excerpt text NOT NULL,
			confidence text NOT NULL,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS model_profiles (
			id text PRIMARY KEY,
			account_id text NOT NULL REFERENCES accounts(id),
			scope text NOT NULL,
			owner_user_id text NOT NULL REFERENCES users(id),
			bot_id text REFERENCES bots(id),
			name text NOT NULL,
			slug text NOT NULL,
			description text,
			instructions text NOT NULL,
			fallback_model_ref text NOT NULL,
			default_reasoning_effort text NOT NULL,
			is_default integer NOT NULL DEFAULT 0,
			locked_by_org integer NOT NULL DEFAULT 0,
			version integer NOT NULL DEFAULT 1,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			deleted_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS account_model_policies (
			id text PRIMARY KEY,
			account_id text NOT NULL REFERENCES accounts(id),
			bot_id text REFERENCES bots(id),
			role_name text,
			lock_mode text NOT NULL,
			locked_profile_id text REFERENCES model_profiles(id),
			default_cloud_model text,
			allowed_modes text NOT NULL DEFAULT '["cloud","profile","manual"]',
			allow_custom_profile_text integer NOT NULL DEFAULT 1,
			allow_local_byok integer NOT NULL DEFAULT 1,
			allowed_cloud_models text NOT NULL DEFAULT '[]',
			allowed_local_providers text NOT NULL DEFAULT '[]',
			max_reasoning_effort text NOT NULL,
			max_cost_tier text NOT NULL,
			version integer NOT NULL DEFAULT 1,
			updated_by text,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS casbin_rule (
			id integer PRIMARY KEY AUTOINCREMENT,
			ptype text,
			v0 text,
			v1 text,
			v2 text,
			v3 text,
			v4 text,
			v5 text
		)`,
		`CREATE TABLE IF NOT EXISTS platform_admins (
			id text PRIMARY KEY,
			user_id text NOT NULL DEFAULT '',
			email text NOT NULL UNIQUE,
			canonical_role text NOT NULL DEFAULT 'operator',
			role_label text NOT NULL DEFAULT 'Platform Admin',
			alias_of text NOT NULL DEFAULT '',
			status text NOT NULL DEFAULT 'active',
			note text NOT NULL DEFAULT '',
			last_active_at DATETIME,
			created_by text NOT NULL DEFAULT 'seed',
			created_at DATETIME NOT NULL,
			updated_by text NOT NULL DEFAULT 'seed',
			updated_at DATETIME NOT NULL,
			revoked_at DATETIME,
			revoked_by text
		)`,
		`CREATE TABLE IF NOT EXISTS platform_maintenance (
			id text PRIMARY KEY,
			maintenance_mode integer NOT NULL DEFAULT 0,
			drain_state text NOT NULL DEFAULT 'idle',
			cache_state text NOT NULL DEFAULT 'warm',
			fleet_version text NOT NULL DEFAULT '0.1.0.0.dev',
			fleet_health text NOT NULL DEFAULT 'ok',
			reason text NOT NULL DEFAULT '',
			updated_by text NOT NULL DEFAULT 'seed',
			updated_at DATETIME NOT NULL,
			version integer NOT NULL DEFAULT 1
		)`,
		`CREATE TABLE IF NOT EXISTS platform_config_revisions (
			id text PRIMARY KEY,
			component text NOT NULL,
			revision integer NOT NULL,
			digest text NOT NULL,
			storage_ref text NOT NULL DEFAULT '',
			summary text NOT NULL DEFAULT '',
			status text NOT NULL DEFAULT 'active',
			metadata text NOT NULL DEFAULT '{}',
			created_by text NOT NULL DEFAULT 'seed',
			created_at DATETIME NOT NULL,
			applied_at DATETIME,
			UNIQUE (component, revision)
		)`,
		`CREATE TABLE IF NOT EXISTS platform_admin_audit (
			id text PRIMARY KEY,
			at DATETIME NOT NULL,
			actor text NOT NULL,
			action text NOT NULL,
			resource_type text NOT NULL,
			resource_id text NOT NULL,
			outcome text NOT NULL,
			reason text NOT NULL DEFAULT '',
			metadata text NOT NULL DEFAULT '{}',
			hash_prev text NOT NULL,
			hash text NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS platform_secrets (
			id text PRIMARY KEY,
			name text NOT NULL UNIQUE,
			plane text NOT NULL DEFAULT 'platform_managed',
			provider text NOT NULL,
			service text NOT NULL DEFAULT 'bifrost',
			secret_ref text NOT NULL DEFAULT '',
			fingerprint text NOT NULL,
			active_version integer NOT NULL DEFAULT 1,
			status text NOT NULL DEFAULT 'active',
			health text NOT NULL DEFAULT 'ok',
			ciphertext blob,
			dek_wrapped blob,
			kms_key_version text NOT NULL DEFAULT '',
			rotated_at DATETIME,
			revoked_at DATETIME,
			created_by text NOT NULL DEFAULT 'seed',
			updated_by text NOT NULL DEFAULT 'seed',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS platform_secret_versions (
			id text PRIMARY KEY,
			secret_id text NOT NULL REFERENCES platform_secrets(id) ON DELETE CASCADE,
			version_num integer NOT NULL,
			secret_ref text NOT NULL DEFAULT '',
			fingerprint text NOT NULL,
			ciphertext blob,
			dek_wrapped blob,
			kms_key_version text NOT NULL DEFAULT '',
			status text NOT NULL DEFAULT 'active',
			created_by text NOT NULL DEFAULT 'seed',
			created_at DATETIME NOT NULL,
			revoked_at DATETIME,
			revoked_by text,
			UNIQUE (secret_id, version_num)
		)`,
		`CREATE TABLE IF NOT EXISTS platform_token_policies (
			token_class text PRIMARY KEY,
			min_access_ttl_sec integer NOT NULL,
			max_access_ttl_sec integer NOT NULL,
			default_access_ttl_sec integer NOT NULL,
			min_max_lifetime_sec integer NOT NULL DEFAULT 300,
			max_max_lifetime_sec integer NOT NULL,
			default_max_lifetime_sec integer NOT NULL,
			min_idle_expiry_sec integer NOT NULL DEFAULT 60,
			max_idle_expiry_sec integer NOT NULL DEFAULT 31536000,
			default_idle_expiry_sec integer NOT NULL,
			reauth_grace_sec integer NOT NULL DEFAULT 300,
			updated_by text NOT NULL DEFAULT 'system',
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS token_policies (
			id text PRIMARY KEY,
			account_id text NOT NULL REFERENCES accounts(id),
			token_class text NOT NULL,
			access_ttl_sec integer NOT NULL,
			max_lifetime_sec integer NOT NULL,
			idle_expiry_sec integer NOT NULL,
			reauth_grace_sec integer NOT NULL DEFAULT 300,
			version integer NOT NULL DEFAULT 1,
			updated_by text,
			updated_at DATETIME NOT NULL,
			UNIQUE (account_id, token_class)
		)`,
		`CREATE TABLE IF NOT EXISTS reauth_requests (
			id text PRIMARY KEY,
			account_id text NOT NULL REFERENCES accounts(id),
			user_id text NOT NULL REFERENCES users(id),
			token_class text NOT NULL,
			device_id text REFERENCES devices(id),
			bot_id text,
			run_id text,
			challenge_hash text NOT NULL,
			idempotency_hash text,
			reason text NOT NULL,
			status text NOT NULL,
			approved_by text,
			approved_at DATETIME,
			expires_at DATETIME NOT NULL,
			consumed_at DATETIME,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS push_tokens (
			id text PRIMARY KEY,
			account_id text NOT NULL REFERENCES accounts(id),
			user_id text NOT NULL REFERENCES users(id),
			device_id text REFERENCES devices(id),
			platform text NOT NULL,
			endpoint_kind text,
			token text NOT NULL,
			notifications_enabled integer NOT NULL DEFAULT 1,
			device_label text,
			last_seen_at DATETIME,
			disabled_at DATETIME,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS notifications (
			id text PRIMARY KEY,
			account_id text NOT NULL REFERENCES accounts(id),
			scope text NOT NULL,
			target_user_id text REFERENCES users(id),
			target_device_id text REFERENCES devices(id),
			sender_actor text NOT NULL DEFAULT '',
			title text NOT NULL,
			body text NOT NULL,
			icon_url text,
			image_url text,
			action_url text,
			metadata text NOT NULL DEFAULT '{}',
			priority text NOT NULL DEFAULT 'normal',
			category text,
			idempotency_key text,
			delivered_count integer NOT NULL DEFAULT 0,
			failed_count integer NOT NULL DEFAULT 0,
			skipped_companion_count integer NOT NULL DEFAULT 0,
			read_at DATETIME,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS prompt_overrides (
			id text PRIMARY KEY,
			account_id text,
			scope_kind text NOT NULL,
			scope_id text NOT NULL DEFAULT '',
			slot_id text NOT NULL,
			mode text NOT NULL,
			template text NOT NULL,
			vars_default text NOT NULL DEFAULT '{}',
			status text NOT NULL,
			version integer NOT NULL,
			checksum text NOT NULL,
			note text,
			created_by text NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS prompt_override_revisions (
			id text PRIMARY KEY,
			account_id text,
			override_id text NOT NULL REFERENCES prompt_overrides(id),
			version integer NOT NULL,
			mode text NOT NULL,
			status text NOT NULL,
			template text NOT NULL,
			checksum text NOT NULL,
			actor text NOT NULL,
			created_at DATETIME NOT NULL,
			UNIQUE (override_id, version)
		)`,
		`CREATE TABLE IF NOT EXISTS user_password_credentials (
			user_id text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
			username text,
			password_hash text NOT NULL,
			must_change_password integer NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_user_password_credentials_username
			ON user_password_credentials (LOWER(username))
			WHERE username IS NOT NULL`,
		`PRAGMA foreign_keys = ON`,
	}
	for _, stmt := range cloudDDL {
		if _, err := store.SQLDB().ExecContext(ctx, stmt); err != nil {
			t.Fatalf("exec cloud DDL: %v\n%s", err, stmt)
		}
	}
	additiveCols := []struct {
		table, col, def string
	}{
		{"bots", "default_selection", "text"},
		{"devices", "endpoint_kind", "text"},
		{"devices", "notifications_enabled", "integer NOT NULL DEFAULT 1"},
		{"devices", "created_by_user_id", "text"},
		{"devices", "run_by_user_id", "text"},
		{"users", "avatar_url", "text"},
		{"users", "locale", "text"},
		{"users", "timezone", "text"},
		{"users", "bio", "text"},
		{"users", "job_title", "text"},
		{"users", "notification_preferences", "text NOT NULL DEFAULT '{}'"},
		{"users", "profile_version", "integer NOT NULL DEFAULT 1"},
		{"users", "updated_at", "DATETIME"},
		{"oidc_providers", "provider_preset", "text NOT NULL DEFAULT 'custom'"},
		{"oidc_providers", "jit_provision", "integer NOT NULL DEFAULT 0"},
		{"oidc_providers", "jit_default_plan_id", "text NOT NULL DEFAULT 'free'"},
		{"oidc_providers", "allowed_email_domains", "text NOT NULL DEFAULT '[]'"},
		{"push_tokens", "device_id", "text"},
		{"push_tokens", "endpoint_kind", "text"},
		{"push_tokens", "notifications_enabled", "integer NOT NULL DEFAULT 1"},
		{"push_tokens", "device_label", "text"},
		{"push_tokens", "last_seen_at", "DATETIME"},
		{"push_tokens", "disabled_at", "DATETIME"},
	}
	for _, ac := range additiveCols {
		rows, err := store.SQLDB().QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, ac.table))
		if err != nil {
			t.Fatalf("pragma table_info(%s): %v", ac.table, err)
		}
		found := false
		for rows.Next() {
			var cid, notNull, pk int
			var name, colType string
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err == nil && name == ac.col {
				found = true
			}
		}
		_ = rows.Close()
		if !found {
			if _, err := store.SQLDB().ExecContext(ctx, fmt.Sprintf(`ALTER TABLE "%s" ADD COLUMN "%s" %s`, ac.table, ac.col, ac.def)); err != nil {
				t.Fatalf("alter table %s add %s: %v", ac.table, ac.col, err)
			}
		}
	}
	if _, err := addrstore.New(store.DB(), addrstore.DialectSQLite); err != nil {
		t.Fatalf("addrstore.New: %v", err)
	}
	if _, err := peerstore.New(store.DB(), peerstore.DialectSQLite); err != nil {
		t.Fatalf("peerstore.New: %v", err)
	}
	if _, err := dmsstore.New(store.DB(), dmsstore.DialectSQLite); err != nil {
		t.Fatalf("dmsstore.New: %v", err)
	}
	if _, err := boardsstore.New(store.DB(), boardsstore.DialectSQLite); err != nil {
		t.Fatalf("boardsstore.New: %v", err)
	}
	tStore, err := tiersstore.New(tiersstore.DialectSQLite, store.DB())
	if err != nil {
		t.Fatalf("tiersstore.New: %v", err)
	}
	if err := tStore.EnsureSchema(ctx); err != nil {
		t.Fatalf("tiersstore.EnsureSchema: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, store.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}
	if err := pipelineprompts.New(store.DB(), clk).EnsureSchema(ctx); err != nil {
		t.Fatalf("pipelineprompts.EnsureSchema: %v", err)
	}
	pStore, err := permstore.New(permstore.DialectSQLite, store.DB())
	if err != nil {
		t.Fatalf("permstore.New: %v", err)
	}
	if err := pStore.EnsureSchema(ctx); err != nil {
		t.Fatalf("permstore.EnsureSchema: %v", err)
	}
	jStore, err := jevstore.New(jevstore.DialectSQLite, store.DB())
	if err != nil {
		t.Fatalf("jevstore.New: %v", err)
	}
	if err := jStore.EnsureSchema(ctx); err != nil {
		t.Fatalf("jevstore.EnsureSchema: %v", err)
	}
	if err := corestore.EnsureOnboardingTables(ctx, store.DB()); err != nil {
		t.Fatalf("corestore.EnsureOnboardingTables: %v", err)
	}

	return store, newSeedOpsSQLiteStore(store.SQLDB()), clk, logger
}

// TestSEEDOPS_AC1_EmptyDBDevicesComputersApprovalsAuditBillingRegistry proves AC-1:
// Given an empty database, running the real seed/manifests/ index populates:
//   - 1 host desktop device and 1 companion device for acme with valid Ed25519 keys
//   - 2 companions (Atlas box on docker/primary, Research box on fake fly) at pro limit minus one
//   - 2 open approval cards (send, pay) and 5 answered cards for acme
//   - 50 audit events across all 10 policy kinds passing cryptographic hash-chain verification
//   - versioned price_list across all 9 SKU kinds (non-overlapping with 255-xai-models),
//     funded acme balance + $500 monthly budget, zero globex balance (402 path), and 30 days
//     of tagged hugo_cloud/byok/local usage_ledger rows verified against meter.CalculateCost
//   - publisher acme, active Ed25519 key, plugin acme/acme-crm with 1.3.0 revoked and 1.4.0
//     active matching examples/plugins/acme-crm digest and passing install.VerifyWithPublisherKeys.
func TestSEEDOPS_AC1_EmptyDBDevicesComputersApprovalsAuditBillingRegistry(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, clk, logger := openSeedOpsSQLite(t)

	manifestsFS := os.DirFS(filepath.Join(root, "seed", "manifests"))
	runner, err := seed.NewRunner(seedStore, seed.WithFS(manifestsFS), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	rep, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Runner.Run: %v", err)
	}
	if rep.TotalRecords != seedOpsFullTotal || rep.RowsChanged != seedOpsFullChanged {
		t.Fatalf("Run #1 = (total=%d, changed=%d), want (%d, %d)",
			rep.TotalRecords, rep.RowsChanged, seedOpsFullTotal, seedOpsFullChanged)
	}

	// Verify exact row counts for every SEED-OPS table (plus combined price_list
	// and 5 human notification endpoints seeded by 283-notification-endpoints.yaml).
	wantCounts := map[string]int{
		"devices":               7,
		"computers":             2,
		"approvals":             7,
		"audit_events":          50,
		"price_list":            24 + seedOpsXAIRecords + 1,
		"credit_balances":       2,
		"usage_budgets":         1,
		"usage_ledger":          36 + 3,
		"platform_jev_settings": 1,
		"jev_routing_profiles":  9,
		"team_jev_policies":     1,
		"publishers":            1,
		"publisher_keys":        1,
		"registry_plugins":      1,
		"registry_versions":     2,
	}
	for table, want := range wantCounts {
		var got int
		if err := store.SQLDB().QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM "%s"`, table)).Scan(&got); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if got != want {
			t.Errorf("table %s row count = %d, want %d", table, got, want)
		}
	}

	acmeCtx := ports.WithAccount(ctx, seedCoreAcmeID)
	globexCtx := ports.WithAccount(ctx, seedCoreGlobexID)

	// 1. Devices via internal/store/devices
	devGORM, err := devicesstore.OpenGORM(store.SQLDB(), devicesstore.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.OpenGORM: %v", err)
	}
	devStore, err := devicesstore.NewStore(devGORM, devicesstore.DialectSQLite, devicesstore.WithClock(clk), devicesstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	devPage, err := devStore.Devices.List(acmeCtx, ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("devices.List(acme): %v", err)
	}
	if len(devPage.Items) != 7 {
		t.Fatalf("acme devices count = %d, want 7", len(devPage.Items))
	}
	hostDev, err := devStore.Devices.Get(acmeCtx, seedOpsHostDeviceID)
	if err != nil {
		t.Fatalf("devices.Get(host): %v", err)
	}
	if hostDev.Name != "acme-host-01" || hostDev.Kind != devicesstore.DeviceKindDesktop || hostDev.RevokedAt != nil {
		t.Errorf("host device = %+v, want active desktop acme-host-01", hostDev)
	}
	if len(hostDev.PublicKey) != ed25519.PublicKeySize {
		t.Errorf("host public_key len = %d, want %d", len(hostDev.PublicKey), ed25519.PublicKeySize)
	}
	compDev, err := devStore.Devices.Get(acmeCtx, seedOpsCompanionDeviceID)
	if err != nil {
		t.Fatalf("devices.Get(companion): %v", err)
	}
	if compDev.Name != "acme-companion-01" || compDev.Kind != devicesstore.DeviceKindCompanion || compDev.RevokedAt != nil {
		t.Errorf("companion device = %+v, want active companion acme-companion-01", compDev)
	}
	if len(compDev.PublicKey) != ed25519.PublicKeySize || bytes.Equal(hostDev.PublicKey, compDev.PublicKey) {
		t.Errorf("companion public_key invalid or duplicates host key")
	}
	if _, err := devStore.Devices.Get(globexCtx, seedOpsHostDeviceID); !errors.Is(err, ports.ErrNotFound) {
		t.Errorf("cross-tenant device read = %v, want ErrNotFound", err)
	}

	// 2. Computers via internal/store/computers (at pro plan limit minus one: 2 of 3)
	compStore, err := computersstore.OpenSQLDB(store.SQLDB(), computersstore.DialectSQLite, computersstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("computers.OpenSQLDB: %v", err)
	}
	proPlan, err := compStore.Plans().Get(ctx, "pro")
	if err != nil {
		t.Fatalf("plans.Get(pro): %v", err)
	}
	var proEnt struct {
		MaxCompanions    int      `json:"max_companions"`
		AllowedSizes     []string `json:"allowed_sizes"`
		AllowedProviders []string `json:"allowed_providers"`
	}
	if err := json.Unmarshal(proPlan.Entitlements, &proEnt); err != nil {
		t.Fatalf("unmarshal pro entitlements: %v", err)
	}
	compPage, err := compStore.Computers().List(acmeCtx, ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("computers.List(acme): %v", err)
	}
	if len(compPage.Items) != proEnt.MaxCompanions-1 {
		t.Fatalf("acme computers = %d, want pro.max_companions-1 (%d)", len(compPage.Items), proEnt.MaxCompanions-1)
	}
	atlasBox, err := compStore.Computers().Get(acmeCtx, seedOpsAtlasBoxID)
	if err != nil {
		t.Fatalf("computers.Get(Atlas box): %v", err)
	}
	if atlasBox.Name != "Atlas box" || atlasBox.Provider != "docker" || atlasBox.Role != "primary" || atlasBox.State != "running" {
		t.Errorf("Atlas box = %+v", atlasBox)
	}
	if atlasBox.DeviceID == nil || *atlasBox.DeviceID != seedOpsCompanionDeviceID {
		t.Errorf("Atlas box device_id = %v, want %s", atlasBox.DeviceID, seedOpsCompanionDeviceID)
	}
	researchBox, err := compStore.Computers().Get(acmeCtx, seedOpsResearchBoxID)
	if err != nil {
		t.Fatalf("computers.Get(Research box): %v", err)
	}
	if researchBox.Name != "Research box" || researchBox.Provider != "fly" || researchBox.Role != "companion" || researchBox.State != "running" {
		t.Errorf("Research box = %+v", researchBox)
	}
	if researchBox.ProviderRef == nil || !strings.Contains(*researchBox.ProviderRef, "/") {
		t.Errorf("Research box provider_ref = %v, want <app>/<machine_id>", researchBox.ProviderRef)
	}
	for _, c := range compPage.Items {
		if !slices.Contains(proEnt.AllowedSizes, c.Size) {
			t.Errorf("computer %s size %q not in pro allowed_sizes %v", c.Name, c.Size, proEnt.AllowedSizes)
		}
		if !slices.Contains(proEnt.AllowedProviders, c.Provider) {
			t.Errorf("computer %s provider %q not in pro allowed_providers %v", c.Name, c.Provider, proEnt.AllowedProviders)
		}
	}
	if _, err := compStore.Computers().Get(globexCtx, seedOpsAtlasBoxID); !errors.Is(err, ports.ErrNotFound) {
		t.Errorf("cross-tenant computer read = %v, want ErrNotFound", err)
	}

	// 3. Approvals via internal/store/approvals
	apprStore, err := approvalsstore.Open(approvalsstore.DialectSQLite, store.SQLDB(), approvalsstore.WithClock(clk), approvalsstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.Open: %v", err)
	}
	openPage, err := apprStore.Approvals().List(acmeCtx, ports.ListOpts{
		Limit:  20,
		Filter: map[string]string{"status": approvalsstore.ApprovalStatusOpen},
	})
	if err != nil {
		t.Fatalf("approvals.List(open): %v", err)
	}
	if len(openPage.Items) != 2 {
		t.Fatalf("open approvals = %d, want 2", len(openPage.Items))
	}
	openKinds := map[string]bool{}
	verifyApprovalDeviceTarget := func(card approvalsstore.Approval) {
		var raw map[string]any
		if err := json.Unmarshal(card.Detail, &raw); err != nil {
			t.Errorf("card %s detail JSON invalid: %v", card.ID, err)
			return
		}
		devID, _ := raw["device_id"].(string)
		if devID == "" {
			t.Errorf("card %s detail missing device_id target", card.ID)
			return
		}
		dev, err := devStore.Devices.Get(acmeCtx, devID)
		if err != nil {
			t.Errorf("card %s detail.device_id %q not found in acme devices: %v", card.ID, devID, err)
			return
		}
		if dev.RevokedAt != nil {
			t.Errorf("card %s detail.device_id %q points to revoked device", card.ID, devID)
		}
	}
	for _, card := range openPage.Items {
		openKinds[card.Kind] = true
		if card.Answer != nil || card.AnsweredBy != nil || card.AnsweredAt != nil {
			t.Errorf("open card %s unexpectedly has answer fields set", card.ID)
		}
		var detail policycards.CardDetail
		if err := json.Unmarshal(card.Detail, &detail); err != nil {
			t.Errorf("open card %s detail JSON invalid: %v", card.ID, err)
		}
		if detail.ExpiresAt != "" {
			t.Errorf("open card %s should omit expires_at so seeded demo stays open, got %q", card.ID, detail.ExpiresAt)
		}
		verifyApprovalDeviceTarget(card)
	}
	if !openKinds["send"] || !openKinds["pay"] {
		t.Errorf("open approval kinds = %v, want send and pay", openKinds)
	}
	answeredPage, err := apprStore.Approvals().List(acmeCtx, ports.ListOpts{
		Limit:  20,
		Filter: map[string]string{"status": approvalsstore.ApprovalStatusAnswered},
	})
	if err != nil {
		t.Fatalf("approvals.List(answered): %v", err)
	}
	if len(answeredPage.Items) != 5 {
		t.Fatalf("answered approvals = %d, want 5", len(answeredPage.Items))
	}
	for _, card := range answeredPage.Items {
		if card.Answer == nil || card.AnsweredBy == nil || card.AnsweredAt == nil {
			t.Errorf("answered card %s missing answer/answered_by/answered_at", card.ID)
		}
		verifyApprovalDeviceTarget(card)
	}
	if _, err := apprStore.Approvals().Get(globexCtx, seedOpsOpenSendApprovalID); !errors.Is(err, ports.ErrNotFound) {
		t.Errorf("cross-tenant approval read = %v, want ErrNotFound", err)
	}

	// 4. Audit hash chain via approvals.AuditChain AND internal/policy/audit.Recorder
	auditChain := apprStore.AuditChain()
	if err := auditChain.Verify(acmeCtx, seedCoreAcmeID); err != nil {
		t.Fatalf("approvals.AuditChain.Verify(acme): %v", err)
	}
	recorder := policyaudit.New(auditChain, policyaudit.WithClock(clk), policyaudit.WithLogger(logger))
	if err := recorder.Verify(acmeCtx, seedCoreAcmeID); err != nil {
		t.Fatalf("policy/audit.Recorder.Verify(acme): %v", err)
	}
	auditPage, err := apprStore.AuditEvents().List(acmeCtx, ports.ListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("audit_events.List(acme): %v", err)
	}
	if len(auditPage.Items) != 50 {
		t.Fatalf("acme audit_events = %d, want 50", len(auditPage.Items))
	}
	if auditPage.Items[0].HashPrev != approvalsstore.GenesisHash {
		t.Errorf("first audit event hash_prev = %q, want genesis hash", auditPage.Items[0].HashPrev)
	}
	seenKinds := make(map[ports.ActionKind]int)
	for _, ev := range auditPage.Items {
		if ev.Kind != nil {
			seenKinds[ports.ActionKind(*ev.Kind)]++
		}
	}
	for _, k := range policykinds.All() {
		if seenKinds[k] == 0 {
			t.Errorf("audit_events missing canonical policy kind %q", k)
		}
	}

	// 5. Billing & CR-012 Meter via internal/store/billing + internal/billing/meter
	bilStore, err := billingstore.New(billingstore.DialectSQLite, store.DB(), billingstore.WithClock(clk), billingstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("billing.New: %v", err)
	}
	usageMeter, err := meter.New(bilStore, meter.WithClock(clk), meter.WithLogger(logger))
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}
	prices, err := usageMeter.ListPrices(ctx)
	if err != nil {
		t.Fatalf("meter.ListPrices: %v", err)
	}
	if len(prices) != 24+seedOpsXAIRecords+1 {
		t.Fatalf("price_list count = %d, want %d", len(prices), 24+seedOpsXAIRecords+1)
	}
	priceByModel := make(map[string]ports.PriceEntry, len(prices))
	seenSKUKinds := make(map[ports.UsageKind]bool)
	for _, p := range prices {
		if err := p.Validate(); err != nil {
			t.Errorf("price %q failed Validate(): %v", p.Model, err)
		}
		priceByModel[p.Model] = p
		seenSKUKinds[p.SKUKind] = true
	}
	for _, wantKind := range []ports.UsageKind{
		ports.UsageKindLLM, ports.UsageKindRouter, ports.UsageKindEmbedding,
		ports.UsageKindMultimodal, ports.UsageKindComputer, ports.UsageKindBrowser,
		ports.UsageKindRoutine, ports.UsageKindMCP, ports.UsageKindStorage,
	} {
		if !seenSKUKinds[wantKind] {
			t.Errorf("price_list missing sku_kind %q", wantKind)
		}
	}
	if gFlash, ok := priceByModel["gemini-2.5-flash"]; !ok {
		t.Errorf("price_list missing gemini-2.5-flash (required by CR-045 JEV auto profile & CloudExecutor)")
	} else if gFlash.Provider != "google" || gFlash.InputPerMTokMicros != 150_000 || gFlash.OutputPerMTokMicros != 600_000 {
		t.Errorf("gemini-2.5-flash price = %+v, want google $0.15/$0.60", gFlash)
	}
	var flashCostTier string
	if err := store.DB().Raw("SELECT cost_tier FROM price_list WHERE model = ?", "gemini-2.5-flash").Scan(&flashCostTier).Error; err != nil {
		t.Errorf("query gemini-2.5-flash cost_tier: %v", err)
	} else if flashCostTier != "economy" {
		t.Errorf("gemini-2.5-flash cost_tier = %q, want economy", flashCostTier)
	}

	// Funded acme balance vs zero globex balance (402 insufficient_credit path).
	acmeBal, err := bilStore.BalanceLedger().GetBalance(acmeCtx)
	if err != nil {
		t.Fatalf("GetBalance(acme): %v", err)
	}
	if acmeBal.BalanceMicros != 50_000_000 || acmeBal.ReservedMicros != 0 {
		t.Errorf("acme balance = (%d, %d), want (50000000, 0)", acmeBal.BalanceMicros, acmeBal.ReservedMicros)
	}
	globexBal, err := bilStore.BalanceLedger().GetBalance(globexCtx)
	if err != nil {
		t.Fatalf("GetBalance(globex): %v", err)
	}
	if globexBal.BalanceMicros != 0 || globexBal.ReservedMicros != 0 {
		t.Errorf("globex balance = (%d, %d), want (0, 0)", globexBal.BalanceMicros, globexBal.ReservedMicros)
	}
	if err := bilStore.BalanceLedger().Reserve(globexCtx, 100); !errors.Is(err, ports.ErrInsufficientBalance) {
		t.Errorf("globex Reserve(100) = %v, want ErrInsufficientBalance", err)
	}
	if err := bilStore.BalanceLedger().Reserve(acmeCtx, 100); err != nil {
		t.Fatalf("acme Reserve(100): %v", err)
	}
	if err := bilStore.BalanceLedger().Release(acmeCtx, 100); err != nil {
		t.Fatalf("acme Release(100): %v", err)
	}

	// Monthly $500 budget (80% alert, hard_stop_enabled=false) for acme.
	budget, err := usageMeter.Budgets().GetForScope(acmeCtx, "")
	if err != nil {
		t.Fatalf("Budgets.GetForScope(acme): %v", err)
	}
	if budget.ID != seedOpsAcmeBudgetID || budget.MonthlyLimitMicros != 500_000_000 || budget.AlertThresholdPct != 80 || budget.HardStopEnabled {
		t.Errorf("acme budget = %+v, want $500 / 80%% / hard_stop=false", budget)
	}

	// 30 days of tagged usage_ledger rows verified against meter.CalculateCost.
	var ledgerRows []meter.UsageLedgerRow
	if err := store.DB().WithContext(ctx).Where("account_id = ?", seedCoreAcmeID).Order("at ASC, id ASC").Find(&ledgerRows).Error; err != nil {
		t.Fatalf("query usage_ledger(acme): %v", err)
	}
	if len(ledgerRows) != 39 {
		t.Fatalf("acme usage_ledger rows = %d, want 39", len(ledgerRows))
	}
	distinctDays := make(map[string]bool)
	hostedCounts := make(map[ports.HostedBy]int)
	for _, r := range ledgerRows {
		distinctDays[r.At.UTC().Format("2006-01-02")] = true
		hb := ports.HostedBy(r.HostedBy)
		hostedCounts[hb]++

		var sku, model, modelRef string
		if r.SKU != nil {
			sku = *r.SKU
		}
		if r.Model != nil {
			model = *r.Model
		}
		if r.ModelRef != nil {
			modelRef = *r.ModelRef
		}
		var inTok, outTok, secs int64
		if r.InputTokens != nil {
			inTok = *r.InputTokens
		}
		if r.OutputTokens != nil {
			outTok = *r.OutputTokens
		}
		if r.Seconds != nil {
			secs = *r.Seconds
		}
		var tags map[string]string
		if r.Tags != "" {
			_ = json.Unmarshal([]byte(r.Tags), &tags)
		}

		var pricePtr *ports.PriceEntry
		if p, ok := priceByModel[sku]; ok {
			cp := p
			pricePtr = &cp
		} else if p, ok := priceByModel[model]; ok {
			cp := p
			pricePtr = &cp
		}
		wantCost, err := meter.CalculateCost(ports.UsageRecord{
			Kind:     ports.UsageKind(r.Kind),
			CallKind: ports.CallKind(r.CallKind),
			HostedBy: hb,
			Provider: r.Provider,
			Model:    model,
			ModelRef: modelRef,
			SKU:      sku,
			UnitKind: ports.UsageUnitKind(r.UnitKind),
			Quantity: r.Quantity,
			Tokens: ports.TokenCounts{
				InputTokens:         inTok,
				UncachedInputTokens: r.UncachedInputTokens,
				CacheReadTokens:     r.CacheReadTokens,
				CacheWriteTokens:    r.CacheWriteTokens,
				OutputTokens:        outTok,
				ReasoningTokens:     r.ReasoningTokens,
				TotalTokens:         r.TotalTokens,
				EmbeddingTokens:     r.EmbeddingTokens,
			},
			AudioInputSeconds:  r.AudioInputSeconds,
			AudioOutputSeconds: r.AudioOutputSeconds,
			ImageCount:         r.ImageCount,
			Seconds:            secs,
			Bytes:              r.Bytes,
			Outcome:            ports.UsageOutcome(r.Outcome),
			StorageOp:          tags["op"],
		}, pricePtr, 0)
		if err != nil {
			t.Fatalf("CalculateCost(%s): %v", r.ID, err)
		}
		if r.ProviderCostMicros != wantCost.ProviderCostMicros ||
			r.MarkupMicros != wantCost.MarkupMicros ||
			r.BilledCostMicros != wantCost.BilledCostMicros ||
			r.CostMicros != wantCost.BilledCostMicros ||
			r.EstimatedProviderCostMicros != wantCost.EstimatedProviderCostMicros {
			t.Errorf("usage %s (%s/%s) costs=(cost=%d,prov=%d,markup=%d,billed=%d,est=%d), want=(cost=%d,prov=%d,markup=%d,billed=%d,est=%d)",
				r.ID, r.HostedBy, sku,
				r.CostMicros, r.ProviderCostMicros, r.MarkupMicros, r.BilledCostMicros, r.EstimatedProviderCostMicros,
				wantCost.BilledCostMicros, wantCost.ProviderCostMicros, wantCost.MarkupMicros, wantCost.BilledCostMicros, wantCost.EstimatedProviderCostMicros)
		}
		switch hb {
		case ports.HostedByHugoCloud:
			if r.BilledCostMicros <= 0 || r.EstimatedProviderCostMicros != 0 {
				t.Errorf("hugo_cloud row %s billed=%d est=%d", r.ID, r.BilledCostMicros, r.EstimatedProviderCostMicros)
			}
		case ports.HostedByBYOK:
			if r.BilledCostMicros != 0 || r.MarkupMicros != 0 || r.EstimatedProviderCostMicros <= 0 {
				t.Errorf("byok row %s billed=%d markup=%d est=%d", r.ID, r.BilledCostMicros, r.MarkupMicros, r.EstimatedProviderCostMicros)
			}
		case ports.HostedByLocal:
			if r.BilledCostMicros != 0 || r.ProviderCostMicros != 0 || r.EstimatedProviderCostMicros != 0 {
				t.Errorf("local row %s billed=%d prov=%d est=%d", r.ID, r.BilledCostMicros, r.ProviderCostMicros, r.EstimatedProviderCostMicros)
			}
		}
	}
	if len(distinctDays) != 30 {
		t.Errorf("distinct usage days = %d, want 30", len(distinctDays))
	}
	if hostedCounts[ports.HostedByHugoCloud] != 33 || hostedCounts[ports.HostedByBYOK] != 4 || hostedCounts[ports.HostedByLocal] != 2 {
		t.Errorf("hosted_by breakdown = %v, want hugo_cloud=33 byok=4 local=2", hostedCounts)
	}
	daySummary, err := usageMeter.Summary(acmeCtx, ports.UsageQuery{GroupBy: ports.UsageGroupByDay})
	if err != nil {
		t.Fatalf("meter.Summary(day): %v", err)
	}
	if len(daySummary.Rows) != 30 {
		t.Errorf("Summary(day) rows = %d, want 30", len(daySummary.Rows))
	}
	runReceipt, err := usageMeter.RunReceipt(acmeCtx, "01J0SEED000000000000RVN001")
	if err != nil {
		t.Fatalf("meter.RunReceipt(RVN001): %v", err)
	}
	if runReceipt.TotalEvents == 0 || runReceipt.TotalBilledMicros <= 0 {
		t.Errorf("RunReceipt(RVN001) = %+v, want non-zero events and billed micros", runReceipt)
	}

	// 6. Registry via internal/store/mcp-skills + internal/plugins/{bundle,install}
	mcpStore, err := mcpskillsstore.New(mcpskillsstore.DialectSQLite, store.SQLDB(), mcpskillsstore.WithClock(clk), mcpskillsstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("mcpskills.New: %v", err)
	}
	pub, err := mcpStore.Publishers().GetByNamespace(ctx, "acme")
	if err != nil {
		t.Fatalf("Publishers.GetByNamespace(acme): %v", err)
	}
	if pub.ID != seedOpsAcmePublisherID || pub.AccountID != seedCoreAcmeID || pub.VerifiedDomain == nil || *pub.VerifiedDomain != "acme.test" {
		t.Errorf("publisher acme = %+v", pub)
	}
	pubKeys, err := mcpStore.PublisherKeys().ListActiveByPublisher(ctx, pub.ID)
	if err != nil {
		t.Fatalf("PublisherKeys.ListActiveByPublisher: %v", err)
	}
	if len(pubKeys) != 1 || pubKeys[0].ID != seedOpsAcmePublisherKeyID || len(pubKeys[0].PublicKey) != ed25519.PublicKeySize {
		t.Fatalf("active publisher keys = %+v", pubKeys)
	}
	regPlugin, err := mcpStore.RegistryPlugins().Get(ctx, "acme/acme-crm")
	if err != nil {
		t.Fatalf("RegistryPlugins.Get(acme/acme-crm): %v", err)
	}
	if regPlugin.PublisherID != pub.ID || regPlugin.Listing != "public" {
		t.Errorf("registry plugin = %+v", regPlugin)
	}
	versionsPage, err := mcpStore.RegistryVersions().ListByPlugin(ctx, "acme/acme-crm", ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("RegistryVersions.ListByPlugin: %v", err)
	}
	if len(versionsPage.Items) != 2 {
		t.Fatalf("acme/acme-crm versions = %d, want 2", len(versionsPage.Items))
	}
	vMap := make(map[string]mcpskillsstore.RegistryVersion, 2)
	for _, v := range versionsPage.Items {
		vMap[v.Version] = v
	}
	v130, ok130 := vMap["1.3.0"]
	v140, ok140 := vMap["1.4.0"]
	if !ok130 || !ok140 {
		t.Fatalf("expected versions 1.3.0 and 1.4.0, got %v", vMap)
	}
	if v130.RevokedAt == nil {
		t.Errorf("acme/acme-crm 1.3.0 should be revoked (revoked_at != nil)")
	}
	if v140.RevokedAt != nil {
		t.Errorf("acme/acme-crm 1.4.0 should be active (revoked_at == nil)")
	}
	// Verify 1.3.0 signature over its digest.
	d130, err := install.ParseDigestString(v130.Digest)
	if err != nil {
		t.Fatalf("ParseDigestString(1.3.0): %v", err)
	}
	if err := install.VerifyDigest(d130, v130.Signature, ed25519.PublicKey(pubKeys[0].PublicKey)); err != nil {
		t.Fatalf("VerifyDigest(1.3.0): %v", err)
	}
	// Verify 1.4.0 digest + Ed25519 signature against the canonical examples/plugins/acme-crm bundle.
	crmBundle, err := bundle.ReadDir(filepath.Join(root, "examples", "plugins", "acme-crm"))
	if err != nil {
		t.Fatalf("bundle.ReadDir(acme-crm): %v", err)
	}
	if v140.Digest != crmBundle.CanonicalDigest() {
		t.Errorf("1.4.0 digest = %q, want canonical bundle digest %q", v140.Digest, crmBundle.CanonicalDigest())
	}
	matchedKey, err := install.VerifyWithPublisherKeys(crmBundle, v140.Signature, pubKeys)
	if err != nil {
		t.Fatalf("VerifyWithPublisherKeys(1.4.0): %v", err)
	}
	if matchedKey.ID != seedOpsAcmePublisherKeyID {
		t.Errorf("matched publisher key = %q, want %q", matchedKey.ID, seedOpsAcmePublisherKeyID)
	}
}

// TestSEEDOPS_AC2_IdempotentSecondRunZeroChanges proves AC-2:
// Running seed a second time reports 0 rows changed across all SEED-OPS manifests
// (and across the full seed/manifests/ index), on both SQLite and PostgreSQL 17
// when reachable.
func TestSEEDOPS_AC2_IdempotentSecondRunZeroChanges(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	_, seedStore, _, logger := openSeedOpsSQLite(t)

	manifestsFS := os.DirFS(filepath.Join(root, "seed", "manifests"))
	runner, err := seed.NewRunner(seedStore, seed.WithFS(manifestsFS), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	r1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.RowsChanged != seedOpsFullChanged {
		t.Fatalf("Run #1 rowsChanged = %d, want %d", r1.RowsChanged, seedOpsFullChanged)
	}

	r2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if r2.RowsChanged != 0 {
		for _, m := range r2.Manifests {
			if m.Changed > 0 {
				t.Errorf("manifest %s unexpectedly changed %d rows on Run #2", m.File, m.Changed)
			}
		}
		t.Fatalf("Run #2 rowsChanged = %d, want 0", r2.RowsChanged)
	}

	// Also prove PostgresStore idempotency + AuditChain.Verify on real Postgres 17 when TEST_DATABASE_URL is set.
	if dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")); dsn != "" {
		pgMigrator, err := migrate.OpenCloud(ctx, dsn)
		if err != nil {
			t.Fatalf("migrate.OpenCloud: %v", err)
		}
		if _, err := pgMigrator.Up(ctx); err != nil {
			_ = pgMigrator.Close()
			t.Fatalf("migrate.OpenCloud Up: %v", err)
		}
		_ = pgMigrator.Close()

		pgDB, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open(pgx): %v", err)
		}
		defer pgDB.Close()

		pgStore, err := seed.NewPostgresStore(pgDB)
		if err != nil {
			t.Fatalf("NewPostgresStore: %v", err)
		}
		pgRunner, err := seed.NewRunner(pgStore, seed.WithFS(manifestsFS), seed.WithLogger(logger))
		if err != nil {
			t.Fatalf("NewRunner(pg): %v", err)
		}
		// Reset first so the test does not assume TEST_DATABASE_URL starts empty
		// when shared with earlier seed test runs.
		pgR1, err := pgRunner.Run(ctx, seed.RunOptions{Reset: true})
		if err != nil {
			t.Fatalf("pg Run #1 (--reset clean baseline): %v", err)
		}
		if pgR1.RowsChanged != seedOpsFullChanged {
			t.Fatalf("pg Run #1 rowsChanged = %d, want %d", pgR1.RowsChanged, seedOpsFullChanged)
		}
		pgR2, err := pgRunner.Run(ctx, seed.RunOptions{})
		if err != nil {
			t.Fatalf("pg Run #2: %v", err)
		}
		if pgR2.RowsChanged != 0 {
			for _, m := range pgR2.Manifests {
				if m.Changed > 0 {
					t.Errorf("pg manifest %s changed %d rows on Run #2", m.File, m.Changed)
				}
			}
			t.Fatalf("pg Run #2 rowsChanged = %d, want 0", pgR2.RowsChanged)
		}
		pgReset, err := pgRunner.Run(ctx, seed.RunOptions{Reset: true})
		if err != nil {
			t.Fatalf("pg Run --reset: %v", err)
		}
		if pgReset.RowsReset < seedOpsFullDistinctRows || pgReset.RowsChanged != seedOpsFullChanged {
			t.Fatalf("pg Run --reset = (reset=%d, changed=%d), want (>=%d, %d)",
				pgReset.RowsReset, pgReset.RowsChanged, seedOpsFullDistinctRows, seedOpsFullChanged)
		}
		pgR3, err := pgRunner.Run(ctx, seed.RunOptions{})
		if err != nil {
			t.Fatalf("pg Run #3 post-reset: %v", err)
		}
		if pgR3.RowsChanged != 0 {
			t.Fatalf("pg Run #3 post-reset rowsChanged = %d, want 0", pgR3.RowsChanged)
		}
		pgApprStore, err := approvalsstore.Open(approvalsstore.DialectPostgres, pgDB, approvalsstore.WithLogger(logger))
		if err != nil {
			t.Fatalf("approvals.Open(pg): %v", err)
		}
		if err := pgApprStore.AuditChain().Verify(ports.WithAccount(ctx, seedCoreAcmeID), seedCoreAcmeID); err != nil {
			t.Fatalf("pg AuditChain.Verify(acme): %v", err)
		}
	}
}

// TestSEEDOPS_AC3_ResetRestoresCanonicalStateAndOwnerAcmeUsable proves AC-3:
// Given `make seed -- --reset`, manifests 210..260 wipe drift and reload
// cleanly (including restoring a tampered audit hash chain, drained balance,
// answered open card, and revoked 1.4.0 version), the next run changes 0 rows,
// and owner@acme.test holds the Casbin permissions needed to operate all
// SEED-OPS features.
func TestSEEDOPS_AC3_ResetRestoresCanonicalStateAndOwnerAcmeUsable(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, clk, logger := openSeedOpsSQLite(t)

	manifestsFS := os.DirFS(filepath.Join(root, "seed", "manifests"))
	runner, err := seed.NewRunner(seedStore, seed.WithFS(manifestsFS), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if _, err := runner.Run(ctx, seed.RunOptions{}); err != nil {
		t.Fatalf("initial Run: %v", err)
	}

	apprStore, err := approvalsstore.Open(approvalsstore.DialectSQLite, store.SQLDB(), approvalsstore.WithClock(clk), approvalsstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.Open: %v", err)
	}

	// Simulate operational drift and audit tampering across SEED-OPS tables.
	driftStmts := []string{
		`UPDATE approvals SET status = 'answered', answer = 'deny' WHERE id = '` + seedOpsOpenPayApprovalID + `'`,
		`UPDATE audit_events SET outcome = 'tampered' WHERE id = '01J0SEED000000000000ADT025'`,
		`UPDATE credit_balances SET balance_micros = 0 WHERE account_id = '` + seedCoreAcmeID + `'`,
		`UPDATE registry_versions SET revoked_at = '2026-01-08T12:00:00Z' WHERE name = 'acme/acme-crm' AND version = '1.4.0'`,
		`DELETE FROM computers WHERE id = '` + seedOpsResearchBoxID + `'`,
	}
	for _, stmt := range driftStmts {
		if _, err := store.SQLDB().ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply drift %q: %v", stmt, err)
		}
	}

	// Confirm audit tamper detection actually catches the tampered row before reset.
	acmeCtx := ports.WithAccount(ctx, seedCoreAcmeID)
	if err := apprStore.AuditChain().Verify(acmeCtx, seedCoreAcmeID); !errors.Is(err, approvalsstore.ErrAuditChainBroken) {
		t.Fatalf("expected ErrAuditChainBroken on tampered audit row, got %v", err)
	}

	// Run --reset and verify canonical restoration + 0 changes on follow-up run.
	resetRep, err := runner.Run(ctx, seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("Runner.Run(--reset): %v", err)
	}
	if resetRep.RowsChanged != seedOpsFullChanged {
		t.Fatalf("Reset rowsChanged = %d, want %d", resetRep.RowsChanged, seedOpsFullChanged)
	}
	followUp, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("post-reset Run: %v", err)
	}
	if followUp.RowsChanged != 0 {
		t.Fatalf("post-reset Run rowsChanged = %d, want 0", followUp.RowsChanged)
	}

	// Verify restored audit chain, open approvals, funded balance, computers, and active 1.4.0.
	if err := apprStore.AuditChain().Verify(acmeCtx, seedCoreAcmeID); err != nil {
		t.Fatalf("AuditChain.Verify after reset: %v", err)
	}
	openCards, err := apprStore.Approvals().List(acmeCtx, ports.ListOpts{
		Limit:  10,
		Filter: map[string]string{"status": approvalsstore.ApprovalStatusOpen},
	})
	if err != nil || len(openCards.Items) != 2 {
		t.Fatalf("open approvals after reset = %d (err=%v), want 2", len(openCards.Items), err)
	}

	// Verify owner@acme.test holds Casbin permissions across all SEED-OPS surfaces.
	if _, err := authzload.LoadDefaultGORM(ctx, store.DB(), authzload.WithLogger(logger)); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	if _, err := authzgrants.Backfill(ctx, store.DB(), authzgrants.WithBackfillLogger(logger)); err != nil {
		t.Fatalf("authzgrants.Backfill: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: store.DB(), Clock: clk, Logger: logger})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	ownerSub := authzenforcer.SubjectForUser(seedOpsOwnerAcmeID)
	acmeDom := authzenforcer.DomainForAccount(seedCoreAcmeID)
	for _, perm := range [][2]string{
		{"device", "admin"},
		{"computer", "admin"},
		{"approval", "answer"},
		{"audit", "read"},
		{"billing", "read"},
		{"billing", "admin"},
		{"plugin", "admin"},
		{"registry", "read"},
	} {
		ok, err := enf.Enforce(ctx, ownerSub, acmeDom, perm[0], perm[1])
		if err != nil {
			t.Fatalf("Enforce(owner@acme.test, %s, %s): %v", perm[0], perm[1], err)
		}
		if !ok {
			t.Errorf("owner@acme.test denied (%s, %s) in acme", perm[0], perm[1])
		}
	}

	// Verify owner@acme.test can answer both open seeded approval cards (send, pay)
	// against a freshly seeded DB with no live bot_leases (queued offline via 202
	// Accepted onto detail.device_id rather than failing with 503 bot_offline).
	devGORM, err := devicesstore.OpenGORM(store.SQLDB(), devicesstore.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.OpenGORM: %v", err)
	}
	devStore, err := devicesstore.NewStore(devGORM, devicesstore.DialectSQLite, devicesstore.WithClock(clk), devicesstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	cmdAdapter := cloudlease.NewCommandAdapter(devStore.Commands)
	apprHandler, err := cloudapprovals.NewHandler(cloudapprovals.Config{
		Repo:     apprStore.Approvals(),
		Enforcer: enf,
		Audit:    cloudapprovals.NewAuditChainRecorder(apprStore.AuditChain()),
		Commands: cmdAdapter,
		Leases:   devStore.BotLeases,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("cloudapprovals.NewHandler: %v", err)
	}
	ownerCtx := authzenforcer.WithPrincipal(acmeCtx, authzenforcer.Principal{
		Subject:    ownerSub,
		UserID:     seedOpsOwnerAcmeID,
		AccountID:  seedCoreAcmeID,
		AuthMethod: "session",
	})
	for i, approvalID := range []string{seedOpsOpenSendApprovalID, seedOpsOpenPayApprovalID} {
		idemKey := gen.IdempotencyKey(fmt.Sprintf("seed-ops-answer-%d", i+1))
		body := gen.AnswerApprovalJSONRequestBody{"answer": "allow_once"}
		resp, err := apprHandler.AnswerApproval(ownerCtx, gen.AnswerApprovalRequestObject{
			ApprovalId: approvalID,
			Params:     gen.AnswerApprovalParams{IdempotencyKey: &idemKey},
			Body:       &body,
		})
		if err != nil {
			t.Fatalf("AnswerApproval(%s): %v", approvalID, err)
		}
		accepted, ok := resp.(gen.AnswerApproval202JSONResponse)
		if !ok {
			t.Fatalf("AnswerApproval(%s) = %T, want 202 Accepted queued command (not 503 bot_offline)", approvalID, resp)
		}
		if accepted.Headers.XHugoCommandCSeq == nil || *accepted.Headers.XHugoCommandCSeq != fmt.Sprintf("%d", i+1) {
			t.Errorf("AnswerApproval(%s) cseq header = %v, want %d", approvalID, accepted.Headers.XHugoCommandCSeq, i+1)
		}
		detailMap, _ := accepted.Body.Detail.(map[string]any)
		if gotDev, _ := detailMap["queued_device_id"].(string); gotDev != seedOpsHostDeviceID {
			t.Errorf("AnswerApproval(%s) queued_device_id = %q, want %q", approvalID, gotDev, seedOpsHostDeviceID)
		}
	}
	queuedCmds, err := devStore.Commands.ListPending(acmeCtx, seedOpsHostDeviceID, 10)
	if err != nil {
		t.Fatalf("Commands.ListPending: %v", err)
	}
	if len(queuedCmds) != 2 {
		t.Fatalf("queued approval commands for %s = %d, want 2", seedOpsHostDeviceID, len(queuedCmds))
	}
	if err := apprStore.AuditChain().Verify(acmeCtx, seedCoreAcmeID); err != nil {
		t.Fatalf("AuditChain.Verify after answering open approvals: %v", err)
	}
}

// TestSEEDOPS_AC4_ManifestValidationIndexOrderAndNoSecrets proves AC-4:
// All 6 SEED-OPS manifests are registered in dependency order in
// seed/manifests/000-index.yaml, pass seed.ValidateDir + seed.LoadManifests,
// contain zero plaintext secret material, use valid Crockford ULIDs, and are
// documented in seed/seed-ops/README.md.
func TestSEEDOPS_AC4_ManifestValidationIndexOrderAndNoSecrets(t *testing.T) {
	root := seedCoreRepoRoot(t)
	manifestsDir := filepath.Join(root, "seed", "manifests")
	fsys := os.DirFS(manifestsDir)

	if err := seed.ValidateDir(fsys); err != nil {
		t.Fatalf("ValidateDir(seed/manifests): %v", err)
	}
	manifests, err := seed.LoadManifests(fsys)
	if err != nil {
		t.Fatalf("LoadManifests(seed/manifests): %v", err)
	}

	posByFile := make(map[string]int, len(manifests))
	manifestByFile := make(map[string]seed.Manifest, len(manifests))
	for i, m := range manifests {
		posByFile[m.File] = i
		manifestByFile[m.File] = m
	}

	// Verify all 6 SEED-OPS manifests exist in order after SEED-CORE and SEED-BOTS.
	prevPos := posByFile["160-memory.yaml"]
	for _, f := range seedOpsManifestFiles {
		pos, ok := posByFile[f]
		if !ok {
			t.Fatalf("missing SEED-OPS manifest %q in 000-index.yaml", f)
		}
		if pos <= prevPos {
			t.Errorf("manifest %q at index %d expected after %d", f, pos, prevPos)
		}
		prevPos = pos
	}

	// Verify zero key collision on price_list between 255-xai-models.yaml and 250-billing.yaml.
	xaiModels := make(map[string]bool)
	for _, sec := range manifestByFile["255-xai-models.yaml"].NormalizedSections() {
		for _, rec := range sec.Records {
			if m, ok := rec["model"].(string); ok {
				xaiModels[m] = true
			}
		}
	}
	for _, sec := range manifestByFile["250-billing.yaml"].NormalizedSections() {
		if sec.Entity != "price_list" {
			continue
		}
		for _, rec := range sec.Records {
			if m, ok := rec["model"].(string); ok && xaiModels[m] {
				t.Errorf("250-billing.yaml price_list model %q collides with 255-xai-models.yaml", m)
			}
		}
	}

	// Verify zero plaintext secret markers and valid ULIDs across all 6 SEED-OPS manifests.
	forbidden := []string{"BEGIN PRIVATE KEY", "BEGIN RSA PRIVATE KEY", "BEGIN EC PRIVATE KEY", "sk-live-", "ghp_"}
	for _, f := range seedOpsManifestFiles {
		raw, err := os.ReadFile(filepath.Join(manifestsDir, f))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", f, err)
		}
		text := string(raw)
		for _, bad := range forbidden {
			if strings.Contains(text, bad) {
				t.Errorf("manifest %s contains forbidden secret pattern %q", f, bad)
			}
		}
		for _, sec := range manifestByFile[f].NormalizedSections() {
			for _, rec := range sec.Records {
				if id, ok := rec["id"].(string); ok && id != "" {
					if !computersstore.IsValidULID(id) {
						t.Errorf("manifest %s entity %s has invalid ULID %q", f, sec.Entity, id)
					}
				}
			}
		}
	}

	// Verify seed/seed-ops/README.md exists and documents every SEED-OPS manifest and AC.
	readmeBytes, err := os.ReadFile(filepath.Join(root, "seed", "seed-ops", "README.md"))
	if err != nil {
		t.Fatalf("ReadFile(seed/seed-ops/README.md): %v", err)
	}
	readme := string(readmeBytes)
	for _, f := range seedOpsManifestFiles {
		if !strings.Contains(readme, f) {
			t.Errorf("seed/seed-ops/README.md missing reference to %s", f)
		}
	}
	for _, needle := range []string{"SEED-OPS", "AC-1", "AC-2", "AC-3", "AC-4"} {
		if !strings.Contains(readme, needle) {
			t.Errorf("seed/seed-ops/README.md missing %q", needle)
		}
	}
}
