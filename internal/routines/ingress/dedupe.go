package ingress

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// HeaderTimestamp is the canonical optional provider delivery timestamp
	// header preserved in untrusted event metadata and used for minute-bucketed
	// fallback deduplication when no explicit delivery ID header is present.
	HeaderTimestamp = "X-Hugo-Timestamp"

	// HeaderWebhookTimestamp is an alternate sender delivery timestamp header.
	HeaderWebhookTimestamp = "X-Webhook-Timestamp"

	ingressDedupeItemKeyPrefix = "__ingress_dedupe__:"
	redisDedupeKeyPrefix       = "hugo:rtn:dedupe:"
	deliveryFinalizeTimeout    = 5 * time.Second
	redisIOTimeout             = 2 * time.Second
)

func detachedPersistContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(ctx), deliveryFinalizeTimeout)
}

// --- Secret Resolution Helpers (Bugbot R1-1, R1-2, R2-3) ---

// isUnreplacedPlaceholder reports whether val contains an unreplaced
// `__GENERATE*__` config template sentinel (such as `__GENERATE_HEX32__` or
// `__GENERATE_ED25519__` from config/local.env.example).
func isUnreplacedPlaceholder(val string) bool {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return false
	}
	return strings.Contains(strings.ToUpper(trimmed), "__GENERATE")
}

// resolveAppSecret resolves a named secret from a.Config.SecretIDs (if mapped,
// normalizing bare secret IDs to "gsm:<id>"), then "env:<key>" through
// a.Secrets, and finally os.Getenv(key). It never passes a bare schemeless
// key to a.Secrets.Get, never treats an unexpanded "gsm:"/"keychain:"/"env:"
// reference string as literal secret material, and rejects unreplaced
// "__GENERATE*__" placeholders across every resolution path.
func resolveAppSecret(ctx context.Context, a *app.App, keys ...string) string {
	if ctx == nil {
		ctx = context.Background()
	}
	var secrets ports.Secrets
	var secretIDs map[string]string
	if a != nil {
		secrets = a.Secrets
		secretIDs = a.Config.SecretIDs
	}

	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}

		// 1. Mapped SecretIDs entry (e.g. HUGO_SECRET_IDS_JSON -> gsm:<id> or env:<id>).
		if secrets != nil && len(secretIDs) > 0 {
			if mapped, ok := lookupMappedSecretID(secretIDs, key); ok {
				if !isUnreplacedPlaceholder(mapped) {
					if ref, ok := normalizeSecretRef(mapped, ports.SecretSchemeGSM); ok {
						if val, err := secrets.Get(ctx, ref); err == nil {
							if resolved := expandSecretValue(ctx, secrets, val); resolved != "" {
								return resolved
							}
						}
					}
				}
			}
		}

		// 2. Explicit schemed env:<key> lookup through ports.Secrets.
		// If secrets.Get returns an explicit non-ErrNotFound refusal (such as
		// a validation/placeholder error) or a placeholder value, fail closed
		// for this key instead of falling through to os.Getenv.
		if secrets != nil {
			val, err := secrets.Get(ctx, string(ports.SecretSchemeEnv)+":"+key)
			if err == nil {
				if isUnreplacedPlaceholder(val) {
					continue
				}
				if resolved := expandSecretValue(ctx, secrets, val); resolved != "" {
					return resolved
				}
				continue
			}
			if !errors.Is(err, ports.ErrNotFound) {
				continue
			}
		}

		// 3. Process environment fallback (rejecting __GENERATE*__ placeholders
		// and expanding gsm:/keychain:/env: refs if present).
		if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
			if isUnreplacedPlaceholder(raw) {
				continue
			}
			if resolved := expandSecretValue(ctx, secrets, raw); resolved != "" {
				return resolved
			}
		}
	}
	return ""
}

func lookupMappedSecretID(secretIDs map[string]string, key string) (string, bool) {
	if val := strings.TrimSpace(secretIDs[key]); val != "" {
		return val, true
	}
	for k, v := range secretIDs {
		if strings.EqualFold(strings.TrimSpace(k), key) {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed, true
			}
		}
	}
	return "", false
}

func expandSecretValue(ctx context.Context, secrets ports.Secrets, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || isUnreplacedPlaceholder(trimmed) {
		return ""
	}
	scheme, hasScheme := detectSecretScheme(trimmed)
	if !hasScheme {
		return trimmed
	}
	if secrets == nil {
		return ""
	}
	ref, ok := normalizeSecretRef(trimmed, scheme)
	if !ok {
		return ""
	}
	resolved, err := secrets.Get(ctx, ref)
	if err != nil {
		return ""
	}
	resolved = strings.TrimSpace(resolved)
	if resolved == "" || isUnreplacedPlaceholder(resolved) {
		return ""
	}
	// Never treat an unexpanded nested secret reference as literal key material.
	if _, nested := detectSecretScheme(resolved); nested {
		return ""
	}
	return resolved
}

func detectSecretScheme(val string) (ports.SecretScheme, bool) {
	for _, scheme := range []ports.SecretScheme{
		ports.SecretSchemeGSM,
		ports.SecretSchemeEnv,
		ports.SecretSchemeKeychain,
	} {
		prefix := string(scheme) + ":"
		if len(val) >= len(prefix) && strings.EqualFold(val[:len(prefix)], prefix) {
			return scheme, true
		}
	}
	return "", false
}

func normalizeSecretRef(raw string, defaultScheme ports.SecretScheme) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	scheme, hasScheme := detectSecretScheme(trimmed)
	var rest string
	if hasScheme {
		rest = strings.TrimSpace(trimmed[len(scheme)+1:])
	} else {
		scheme = defaultScheme
		rest = trimmed
	}
	if rest == "" {
		return "", false
	}
	ref := string(scheme) + ":" + rest
	if _, err := ports.ParseSecretRef(ref); err != nil {
		return "", false
	}
	return ref, true
}

// --- Provider Timestamp Metadata Extraction (Bugbot R2-1, R3-2) ---

const (
	// maxUnixSecondsYear9999 is 9999-12-31T23:59:59Z in Unix seconds.
	maxUnixSecondsYear9999 int64 = 253_402_300_799
	// minUnixMillisThreshold distinguishes 13+ digit Unix millisecond epochs
	// (2001-09-09T01:46:40Z+) from standard 10-digit Unix second epochs.
	minUnixMillisThreshold int64 = 1_000_000_000_000
	// maxUnixMillisYear9999 is 9999-12-31T23:59:59.999Z in Unix milliseconds.
	maxUnixMillisYear9999 int64 = 253_402_300_799_999
)

// isValidJSONTimestamp reports whether ts has a UTC year strictly within
// [1970, 9999] so time.Time.MarshalJSON and SQL timestamptz/DATETIME writes
// can never fail on out-of-range years.
func isValidJSONTimestamp(ts time.Time) bool {
	if ts.IsZero() {
		return false
	}
	y := ts.UTC().Year()
	return y >= 1970 && y <= 9999
}

// extractProviderTimestamp parses an optional provider-supplied timestamp
// (inbound email received_at or X-Hugo-Timestamp / X-Webhook-Timestamp) for
// preservation in event metadata and minute-bucketed fallback deduplication
// when no delivery/message ID header exists. It is NEVER used as ScheduledAt
// so delayed webhook/email deliveries are not falsely dropped as skipped_late,
// and it strictly enforces UTC year in [1970, 9999] so JSON marshaling never
// fails on out-of-range timestamps.
func extractProviderTimestamp(r *http.Request, providerTime time.Time) *time.Time {
	if isValidJSONTimestamp(providerTime) {
		ts := providerTime.UTC()
		return &ts
	}
	if r != nil {
		for _, hdr := range []string{HeaderTimestamp, HeaderWebhookTimestamp} {
			raw := strings.TrimSpace(r.Header.Get(hdr))
			if raw == "" {
				continue
			}
			if parsed, ok := parseDeliveryTimestamp(raw); ok {
				ts := parsed.UTC()
				return &ts
			}
		}
	}
	return nil
}

func parseDeliveryTimestamp(raw string) (time.Time, bool) {
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		if isValidJSONTimestamp(ts) {
			return ts.UTC(), true
		}
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		if isValidJSONTimestamp(ts) {
			return ts.UTC(), true
		}
		return time.Time{}, false
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
		var ts time.Time
		switch {
		case n <= maxUnixSecondsYear9999:
			ts = time.Unix(n, 0).UTC()
		case n >= minUnixMillisThreshold && n <= maxUnixMillisYear9999:
			ts = time.UnixMilli(n).UTC()
		default:
			return time.Time{}, false
		}
		if isValidJSONTimestamp(ts) {
			return ts, true
		}
	}
	return time.Time{}, false
}

// --- Cross-Pod & Cross-Restart Delivery Deduplication (Bugbot R1-3, R2-2, R2-6) ---

type deliveryClaimStatus int

const (
	deliveryClaimAcquired deliveryClaimStatus = iota
	deliveryClaimDuplicate
)

type deliveryDedupeClaimer interface {
	ClaimDelivery(ctx context.Context, scopeID, dedupeKey string, now time.Time, ttl time.Duration) (deliveryClaimStatus, deliveryReceipt, error)
	CompleteDelivery(ctx context.Context, scopeID, dedupeKey string, receipt deliveryReceipt, ttl time.Duration) error
	ReleaseDelivery(ctx context.Context, scopeID, dedupeKey string) error
}

func resolveDeliveryDedupe(a *app.App, core *corestore.Store) ports.Repo[httpx.IdempotencyRecord] {
	if a != nil && a.Repos != nil {
		if raw, ok := a.Repos.Lookup("routines.delivery_dedupe"); ok {
			if repo, ok := raw.(ports.Repo[httpx.IdempotencyRecord]); ok && repo != nil {
				return repo
			}
		}
	}

	var clk ports.Clock
	if a != nil {
		clk = a.Clock
	}
	if clk == nil {
		clk = ports.RealClock{}
	}

	var sqlStore *sqlDeliveryDedupe
	if core != nil && core.DB() != nil {
		if sqlDB, err := core.DB().DB(); err == nil && sqlDB != nil {
			sqlStore = newSQLDeliveryDedupe(sqlDB, core.Dialect() == corestore.DialectPostgres, clk)
		}
	}

	var redisStore *redisDeliveryDedupe
	if a != nil && strings.TrimSpace(a.Config.RedisURL) != "" {
		if rs, err := newRedisDeliveryDedupe(
			a.Config.RedisURL,
			a.Config.RedisTLSCAFile,
			a.Config.RedisTLSCAPEM,
			clk,
		); err == nil {
			redisStore = rs
		}
	}

	if sqlStore == nil && redisStore == nil {
		return newMemoryRecordRepo(clk, defaultMaxDedupeEntries)
	}

	layered := &layeredDeliveryDedupe{
		redis: redisStore,
		sql:   sqlStore,
		mem:   newMemoryRecordRepo(clk, defaultMaxDedupeEntries),
		clock: clk,
	}
	if a != nil && a.Repos != nil {
		a.Repos.Register("routines.delivery_dedupe", layered)
	}
	return layered
}

// layeredDeliveryDedupe combines fast cross-pod atomic Redis SET NX PX with
// durable SQL persistence in routine_items (surviving pod restarts and Redis
// flushes) and an in-process L1 receipt cache.
type layeredDeliveryDedupe struct {
	redis *redisDeliveryDedupe
	sql   *sqlDeliveryDedupe
	mem   *memoryRecordRepo
	clock ports.Clock
}

var (
	_ ports.Repo[httpx.IdempotencyRecord] = (*layeredDeliveryDedupe)(nil)
	_ deliveryDedupeClaimer               = (*layeredDeliveryDedupe)(nil)
)

func (d *layeredDeliveryDedupe) ClaimDelivery(ctx context.Context, scopeID, dedupeKey string, now time.Time, ttl time.Duration) (deliveryClaimStatus, deliveryReceipt, error) {
	nowUTC := now.UTC()
	redisAcquired := false
	if d.redis != nil {
		status, rec, err := d.redis.ClaimDelivery(ctx, scopeID, dedupeKey, nowUTC, ttl)
		if err == nil {
			if status == deliveryClaimDuplicate {
				return deliveryClaimDuplicate, rec, nil
			}
			redisAcquired = true
		}
		// If Redis is transiently unreachable and SQL is available, fall through
		// to durable SQL deduplication so ingress remains both available and safe.
		if err != nil && d.sql == nil {
			return deliveryClaimAcquired, deliveryReceipt{}, err
		}
	}

	if d.sql != nil {
		status, rec, err := d.sql.ClaimDelivery(ctx, scopeID, dedupeKey, nowUTC, ttl)
		if err != nil {
			if redisAcquired && d.redis != nil {
				releaseCtx, cancel := detachedPersistContext(ctx)
				_ = d.redis.ReleaseDelivery(releaseCtx, scopeID, dedupeKey)
				cancel()
			}
			return deliveryClaimAcquired, deliveryReceipt{}, err
		}
		if status == deliveryClaimDuplicate {
			if d.mem != nil {
				if memRec, ok := readReceiptFromRepo(ctx, d.mem, dedupeKey, nowUTC); ok {
					rec = memRec
				}
			}
			if redisAcquired && d.redis != nil {
				persistCtx, cancel := detachedPersistContext(ctx)
				_ = d.redis.CompleteDelivery(persistCtx, scopeID, dedupeKey, rec, ttl)
				cancel()
			}
			return deliveryClaimDuplicate, rec, nil
		}
	}

	return deliveryClaimAcquired, deliveryReceipt{}, nil
}

func (d *layeredDeliveryDedupe) CompleteDelivery(ctx context.Context, scopeID, dedupeKey string, receipt deliveryReceipt, ttl time.Duration) error {
	if d.mem != nil {
		writeReceiptToRepo(ctx, d.mem, dedupeKey, receipt, d.clock.Now().UTC(), ttl)
	}
	if d.redis != nil {
		_ = d.redis.CompleteDelivery(ctx, scopeID, dedupeKey, receipt, ttl)
	}
	if d.sql != nil {
		return d.sql.CompleteDelivery(ctx, scopeID, dedupeKey, receipt, ttl)
	}
	return nil
}

func (d *layeredDeliveryDedupe) ReleaseDelivery(ctx context.Context, scopeID, dedupeKey string) error {
	if d.mem != nil {
		_ = d.mem.Delete(ctx, dedupeKey)
	}
	var firstErr error
	if d.redis != nil {
		if err := d.redis.ReleaseDelivery(ctx, scopeID, dedupeKey); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if d.sql != nil {
		if err := d.sql.ReleaseDelivery(ctx, scopeID, dedupeKey); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (d *layeredDeliveryDedupe) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	if d.redis != nil {
		if rec, err := d.redis.Get(ctx, id); err == nil {
			return rec, nil
		}
	}
	if d.mem != nil {
		if rec, err := d.mem.Get(ctx, id); err == nil {
			return rec, nil
		}
	}
	if d.sql != nil {
		return d.sql.Get(ctx, id)
	}
	return httpx.IdempotencyRecord{}, ports.ErrNotFound
}

func (d *layeredDeliveryDedupe) List(ctx context.Context, opts ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	if d.mem != nil {
		return d.mem.List(ctx, opts)
	}
	return ports.Page[httpx.IdempotencyRecord]{}, nil
}

func (d *layeredDeliveryDedupe) Put(ctx context.Context, item httpx.IdempotencyRecord) error {
	if d.mem != nil {
		_ = d.mem.Put(ctx, item)
	}
	if d.redis != nil {
		_ = d.redis.Put(ctx, item)
	}
	if d.sql != nil {
		return d.sql.Put(ctx, item)
	}
	return nil
}

func (d *layeredDeliveryDedupe) Delete(ctx context.Context, id string) error {
	if d.mem != nil {
		_ = d.mem.Delete(ctx, id)
	}
	if d.redis != nil {
		_ = d.redis.Delete(ctx, id)
	}
	if d.sql != nil {
		return d.sql.Delete(ctx, id)
	}
	return nil
}

func readReceiptFromRepo(ctx context.Context, repo ports.Repo[httpx.IdempotencyRecord], dedupeKey string, now time.Time) (deliveryReceipt, bool) {
	rec, err := repo.Get(ctx, dedupeKey)
	if err != nil {
		return deliveryReceipt{}, false
	}
	if !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
		return deliveryReceipt{}, false
	}
	var out deliveryReceipt
	if err := json.Unmarshal(rec.Body, &out); err != nil {
		return deliveryReceipt{}, false
	}
	return out, true
}

func writeReceiptToRepo(ctx context.Context, repo ports.Repo[httpx.IdempotencyRecord], dedupeKey string, receipt deliveryReceipt, now time.Time, ttl time.Duration) {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return
	}
	acct, _ := ports.RequireAccount(ctx)
	_ = repo.Put(ctx, httpx.IdempotencyRecord{
		ID:         dedupeKey,
		AccountID:  acct,
		Key:        dedupeKey,
		Method:     http.MethodPost,
		Path:       dedupeKey,
		StatusCode: http.StatusOK,
		Body:       raw,
		CreatedAt:  now,
		ExpiresAt:  now.Add(ttl),
	})
}

// --- SQL-Backed Durable Atomic Delivery Deduplication (routine_items) ---

// sqlDeliveryDedupe persists delivery deduplication claims in the existing
// routine_items table across PostgreSQL and SQLite using atomic
// INSERT ... ON CONFLICT (routine_id, item_key) DO NOTHING. It namespaces
// routine_id with a 26-char lowercase "ig" + hex24 digest and item_key with
// "__ingress_dedupe__:" so ingress dedupe rows never collide with RTN-RUN
// remembered items.
type sqlDeliveryDedupe struct {
	db         *sql.DB
	isPostgres bool
	clock      ports.Clock
}

var (
	_ ports.Repo[httpx.IdempotencyRecord] = (*sqlDeliveryDedupe)(nil)
	_ deliveryDedupeClaimer               = (*sqlDeliveryDedupe)(nil)
)

func newSQLDeliveryDedupe(db *sql.DB, isPostgres bool, clk ports.Clock) *sqlDeliveryDedupe {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &sqlDeliveryDedupe{
		db:         db,
		isPostgres: isPostgres,
		clock:      clk,
	}
}

func ingressScopeRoutineID(accountID, scopeID string) string {
	sum := sha256.Sum256([]byte("hugo:ingress_dedupe_scope:v1|" + accountID + "|" + scopeID))
	return "ig" + hex.EncodeToString(sum[:12])
}

func ingressItemKey(dedupeKey string) string {
	return ingressDedupeItemKeyPrefix + dedupeKey
}

func scopeFromDedupeKey(dedupeKey string) string {
	// dedupeKey has form "<kind>:<scopeID>:<eventID>"
	parts := strings.SplitN(dedupeKey, ":", 3)
	if len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" {
		return parts[1]
	}
	return dedupeKey
}

func (s *sqlDeliveryDedupe) ClaimDelivery(ctx context.Context, scopeID, dedupeKey string, now time.Time, ttl time.Duration) (deliveryClaimStatus, deliveryReceipt, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return deliveryClaimAcquired, deliveryReceipt{}, err
	}
	if ttl <= 0 {
		ttl = DefaultDedupeTTL
	}
	// Always persist actual ingestion wall-clock time (nowUTC) in routine_items.seen_at
	// so TTL evaluation (nowUTC.Sub(existingSeen) < ttl) never expires prematurely on
	// delayed provider timestamps.
	nowUTC := now.UTC()
	routineKey := ingressScopeRoutineID(acct, scopeID)
	itemKey := ingressItemKey(dedupeKey)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return deliveryClaimAcquired, deliveryReceipt{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if s.isPostgres {
		if _, err := tx.ExecContext(ctx, "SELECT set_config('app.account_id', $1, true)", acct); err != nil {
			return deliveryClaimAcquired, deliveryReceipt{}, err
		}
	}

	var insertSQL string
	var seenParam any
	if s.isPostgres {
		insertSQL = `INSERT INTO routine_items (routine_id, item_key, account_id, seen_at) VALUES ($1, $2, $3, $4) ON CONFLICT (routine_id, item_key) DO NOTHING`
		seenParam = nowUTC
	} else {
		insertSQL = `INSERT INTO routine_items (routine_id, item_key, account_id, seen_at) VALUES (?, ?, ?, ?) ON CONFLICT (routine_id, item_key) DO NOTHING`
		seenParam = nowUTC.Format(time.RFC3339Nano)
	}

	res, err := tx.ExecContext(ctx, insertSQL, routineKey, itemKey, acct, seenParam)
	if err != nil {
		return deliveryClaimAcquired, deliveryReceipt{}, err
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 1 {
		if err := tx.Commit(); err != nil {
			return deliveryClaimAcquired, deliveryReceipt{}, err
		}
		committed = true
		return deliveryClaimAcquired, deliveryReceipt{}, nil
	}

	// Row already exists: inspect seen_at to decide duplicate vs expired CAS refresh.
	var selectSQL string
	if s.isPostgres {
		selectSQL = `SELECT seen_at FROM routine_items WHERE routine_id = $1 AND item_key = $2 AND account_id = $3`
	} else {
		// CAST(seen_at AS TEXT) preserves the exact serialized timestamp stored in
		// SQLite's DATETIME column so the expired CAS UPDATE matches verbatim.
		selectSQL = `SELECT CAST(seen_at AS TEXT) FROM routine_items WHERE routine_id = ? AND item_key = ? AND account_id = ?`
	}

	var rawSeen any
	if err := tx.QueryRowContext(ctx, selectSQL, routineKey, itemKey, acct).Scan(&rawSeen); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// Concurrent ReleaseDelivery deleted the row between INSERT and SELECT;
			// attempt one re-insert before conceding duplicate.
			retryRes, rErr := tx.ExecContext(ctx, insertSQL, routineKey, itemKey, acct, seenParam)
			if rErr != nil {
				return deliveryClaimAcquired, deliveryReceipt{}, rErr
			}
			if rAff, aErr := retryRes.RowsAffected(); aErr == nil && rAff == 1 {
				if err := tx.Commit(); err != nil {
					return deliveryClaimAcquired, deliveryReceipt{}, err
				}
				committed = true
				return deliveryClaimAcquired, deliveryReceipt{}, nil
			}
			return deliveryClaimDuplicate, deliveryReceipt{CreatedAt: nowUTC}, nil
		}
		return deliveryClaimAcquired, deliveryReceipt{}, err
	}

	existingSeen, parseErr := parseSQLTime(rawSeen)
	if parseErr != nil {
		existingSeen = nowUTC
	}

	if nowUTC.Sub(existingSeen) < ttl {
		if err := tx.Commit(); err != nil {
			return deliveryClaimAcquired, deliveryReceipt{}, err
		}
		committed = true
		return deliveryClaimDuplicate, deliveryReceipt{CreatedAt: existingSeen.UTC()}, nil
	}

	// Expired record: atomically refresh with compare-and-swap on old seen_at.
	var updateSQL string
	var oldParam any
	if s.isPostgres {
		updateSQL = `UPDATE routine_items SET seen_at = $1 WHERE routine_id = $2 AND item_key = $3 AND account_id = $4 AND seen_at = $5`
		oldParam = existingSeen.UTC()
	} else {
		updateSQL = `UPDATE routine_items SET seen_at = ? WHERE routine_id = ? AND item_key = ? AND account_id = ? AND CAST(seen_at AS TEXT) = ?`
		oldParam = rawSeen
	}

	uRes, err := tx.ExecContext(ctx, updateSQL, seenParam, routineKey, itemKey, acct, oldParam)
	if err != nil {
		return deliveryClaimAcquired, deliveryReceipt{}, err
	}
	uAffected, err := uRes.RowsAffected()
	if err := tx.Commit(); err != nil {
		return deliveryClaimAcquired, deliveryReceipt{}, err
	}
	committed = true

	if err == nil && uAffected == 1 {
		return deliveryClaimAcquired, deliveryReceipt{}, nil
	}
	return deliveryClaimDuplicate, deliveryReceipt{CreatedAt: existingSeen.UTC()}, nil
}

func (s *sqlDeliveryDedupe) CompleteDelivery(_ context.Context, _, _ string, _ deliveryReceipt, _ time.Duration) error {
	// The durable routine_items row was already written atomically in ClaimDelivery.
	return nil
}

func (s *sqlDeliveryDedupe) ReleaseDelivery(ctx context.Context, scopeID, dedupeKey string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	routineKey := ingressScopeRoutineID(acct, scopeID)
	itemKey := ingressItemKey(dedupeKey)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var deleteSQL string
	if s.isPostgres {
		if _, err := tx.ExecContext(ctx, "SELECT set_config('app.account_id', $1, true)", acct); err != nil {
			return err
		}
		deleteSQL = `DELETE FROM routine_items WHERE routine_id = $1 AND item_key = $2 AND account_id = $3`
	} else {
		deleteSQL = `DELETE FROM routine_items WHERE routine_id = ? AND item_key = ? AND account_id = ?`
	}
	if _, err := tx.ExecContext(ctx, deleteSQL, routineKey, itemKey, acct); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

func (s *sqlDeliveryDedupe) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	routineKey := ingressScopeRoutineID(acct, scopeFromDedupeKey(id))
	itemKey := ingressItemKey(id)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var selectSQL string
	if s.isPostgres {
		if _, err := tx.ExecContext(ctx, "SELECT set_config('app.account_id', $1, true)", acct); err != nil {
			return httpx.IdempotencyRecord{}, err
		}
		selectSQL = `SELECT seen_at FROM routine_items WHERE routine_id = $1 AND item_key = $2 AND account_id = $3`
	} else {
		selectSQL = `SELECT seen_at FROM routine_items WHERE routine_id = ? AND item_key = ? AND account_id = ?`
	}

	var rawSeen any
	if err := tx.QueryRowContext(ctx, selectSQL, routineKey, itemKey, acct).Scan(&rawSeen); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return httpx.IdempotencyRecord{}, ports.ErrNotFound
		}
		return httpx.IdempotencyRecord{}, err
	}
	seenAt, err := parseSQLTime(rawSeen)
	if err != nil {
		seenAt = s.clock.Now().UTC()
	}
	body, _ := json.Marshal(deliveryReceipt{CreatedAt: seenAt.UTC()})
	return httpx.IdempotencyRecord{
		ID:         id,
		AccountID:  acct,
		Key:        id,
		Method:     http.MethodPost,
		Path:       id,
		StatusCode: http.StatusOK,
		Body:       body,
		CreatedAt:  seenAt.UTC(),
	}, nil
}

func (s *sqlDeliveryDedupe) List(_ context.Context, _ ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	return ports.Page[httpx.IdempotencyRecord]{}, nil
}

func (s *sqlDeliveryDedupe) Put(ctx context.Context, item httpx.IdempotencyRecord) error {
	nowUTC := s.clock.Now().UTC()
	ttl := DefaultDedupeTTL
	if !item.ExpiresAt.IsZero() && item.ExpiresAt.After(nowUTC) {
		ttl = item.ExpiresAt.Sub(nowUTC)
	}
	_, _, err := s.ClaimDelivery(ctx, scopeFromDedupeKey(item.ID), item.ID, nowUTC, ttl)
	return err
}

func (s *sqlDeliveryDedupe) Delete(ctx context.Context, id string) error {
	return s.ReleaseDelivery(ctx, scopeFromDedupeKey(id), id)
}

func parseSQLTime(raw any) (time.Time, error) {
	switch v := raw.(type) {
	case time.Time:
		return v.UTC(), nil
	case []byte:
		return parseSQLTimeString(string(v))
	case string:
		return parseSQLTimeString(v)
	default:
		return time.Time{}, fmt.Errorf("unsupported SQL timestamp type %T", raw)
	}
}

func parseSQLTimeString(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999 +0000 UTC",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if ts, err := time.Parse(layout, trimmed); err == nil {
			return ts.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unparseable SQL timestamp %q", trimmed)
}

// --- Redis-Backed Atomic Delivery Deduplication (RESP SET NX PX / GET / DEL) ---

// redisDeliveryDedupe executes atomic SET NX PX, GET, SET PX, and DEL commands
// over redis:// or rediss:// using Go's stdlib net/tls/bufio without pulling
// in external Redis dependencies or leaking credentials in errors.
type redisDeliveryDedupe struct {
	addr     string
	useTLS   bool
	tlsCfg   *tls.Config
	username string
	password string
	dbIndex  int
	clock    ports.Clock
}

var (
	_ ports.Repo[httpx.IdempotencyRecord] = (*redisDeliveryDedupe)(nil)
	_ deliveryDedupeClaimer               = (*redisDeliveryDedupe)(nil)
)

func newRedisDeliveryDedupe(rawURL, defaultCAFile, defaultCAPEM string, clk ports.Clock) (*redisDeliveryDedupe, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return nil, errors.New("redis: invalid endpoint configuration")
	}
	useTLS := strings.EqualFold(u.Scheme, "rediss")
	if !useTLS && !strings.EqualFold(u.Scheme, "redis") {
		return nil, errors.New("redis: unsupported URL scheme")
	}

	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "6379"
	}

	var tlsCfg *tls.Config
	if useTLS {
		tlsCfg, err = buildIngressRedisTLSConfig(host, u.Query(), defaultCAFile, defaultCAPEM)
		if err != nil {
			return nil, err
		}
	}

	var user, pass string
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
	}

	dbIdx := 0
	if path := strings.Trim(strings.TrimSpace(u.Path), "/"); path != "" {
		if n, convErr := strconv.Atoi(path); convErr == nil && n >= 0 {
			dbIdx = n
		}
	}

	if clk == nil {
		clk = ports.RealClock{}
	}

	return &redisDeliveryDedupe{
		addr:     net.JoinHostPort(host, port),
		useTLS:   useTLS,
		tlsCfg:   tlsCfg,
		username: user,
		password: pass,
		dbIndex:  dbIdx,
		clock:    clk,
	}, nil
}

func (r *redisDeliveryDedupe) fullKey(acct, dedupeKey string) string {
	return redisDedupeKeyPrefix + acct + ":" + dedupeKey
}

func (r *redisDeliveryDedupe) ClaimDelivery(ctx context.Context, _ string, dedupeKey string, now time.Time, ttl time.Duration) (deliveryClaimStatus, deliveryReceipt, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return deliveryClaimAcquired, deliveryReceipt{}, err
	}
	if ttl <= 0 {
		ttl = DefaultDedupeTTL
	}
	ttlMS := strconv.FormatInt(max(ttl.Milliseconds(), 1000), 10)
	placeholder, _ := json.Marshal(deliveryReceipt{CreatedAt: now.UTC()})
	key := r.fullKey(acct, dedupeKey)

	var status deliveryClaimStatus
	var existing deliveryReceipt

	err = r.withConn(ctx, func(rw *bufio.ReadWriter) error {
		if err := writeRESPArgs(rw, "SET", key, string(placeholder), "NX", "PX", ttlMS); err != nil {
			return errors.New("redis: set nx write failed")
		}
		reply, err := readRESPReply(rw)
		if err != nil {
			return errors.New("redis: set nx read failed")
		}
		if reply.isOK() {
			status = deliveryClaimAcquired
			return nil
		}
		if reply.isNil {
			status = deliveryClaimDuplicate
			if err := writeRESPArgs(rw, "GET", key); err != nil {
				return nil
			}
			if getReply, gErr := readRESPReply(rw); gErr == nil && !getReply.isNil && len(getReply.bulk) > 0 {
				var parsed deliveryReceipt
				if json.Unmarshal(getReply.bulk, &parsed) == nil {
					existing = parsed
				}
			}
			return nil
		}
		return errors.New("redis: unexpected set nx response")
	})
	if err != nil {
		return deliveryClaimAcquired, deliveryReceipt{}, err
	}
	return status, existing, nil
}

func (r *redisDeliveryDedupe) CompleteDelivery(ctx context.Context, _ string, dedupeKey string, receipt deliveryReceipt, ttl time.Duration) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if ttl <= 0 {
		ttl = DefaultDedupeTTL
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	ttlMS := strconv.FormatInt(max(ttl.Milliseconds(), 1000), 10)
	key := r.fullKey(acct, dedupeKey)

	return r.withConn(ctx, func(rw *bufio.ReadWriter) error {
		if err := writeRESPArgs(rw, "SET", key, string(raw), "PX", ttlMS); err != nil {
			return errors.New("redis: set write failed")
		}
		reply, err := readRESPReply(rw)
		if err != nil || !reply.isOK() {
			return errors.New("redis: set failed")
		}
		return nil
	})
}

func (r *redisDeliveryDedupe) ReleaseDelivery(ctx context.Context, _ string, dedupeKey string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	key := r.fullKey(acct, dedupeKey)
	return r.withConn(ctx, func(rw *bufio.ReadWriter) error {
		if err := writeRESPArgs(rw, "DEL", key); err != nil {
			return errors.New("redis: del write failed")
		}
		if _, err := readRESPReply(rw); err != nil {
			return errors.New("redis: del failed")
		}
		return nil
	})
}

func (r *redisDeliveryDedupe) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	key := r.fullKey(acct, id)
	var body []byte
	var found bool
	err = r.withConn(ctx, func(rw *bufio.ReadWriter) error {
		if err := writeRESPArgs(rw, "GET", key); err != nil {
			return errors.New("redis: get write failed")
		}
		reply, err := readRESPReply(rw)
		if err != nil {
			return errors.New("redis: get read failed")
		}
		if reply.isNil {
			return nil
		}
		found = true
		body = reply.bulk
		return nil
	})
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	if !found {
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	return httpx.IdempotencyRecord{
		ID:         id,
		AccountID:  acct,
		Key:        id,
		Method:     http.MethodPost,
		Path:       id,
		StatusCode: http.StatusOK,
		Body:       body,
		CreatedAt:  r.clock.Now().UTC(),
	}, nil
}

func (r *redisDeliveryDedupe) List(_ context.Context, _ ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	return ports.Page[httpx.IdempotencyRecord]{}, nil
}

func (r *redisDeliveryDedupe) Put(ctx context.Context, item httpx.IdempotencyRecord) error {
	var receipt deliveryReceipt
	if err := json.Unmarshal(item.Body, &receipt); err != nil {
		receipt = deliveryReceipt{CreatedAt: item.CreatedAt.UTC()}
	}
	ttl := DefaultDedupeTTL
	if !item.ExpiresAt.IsZero() && item.ExpiresAt.After(r.clock.Now().UTC()) {
		ttl = item.ExpiresAt.Sub(r.clock.Now().UTC())
	}
	return r.CompleteDelivery(ctx, "", item.ID, receipt, ttl)
}

func (r *redisDeliveryDedupe) Delete(ctx context.Context, id string) error {
	return r.ReleaseDelivery(ctx, "", id)
}

func (r *redisDeliveryDedupe) withConn(ctx context.Context, fn func(*bufio.ReadWriter) error) error {
	dialer := &net.Dialer{Timeout: redisIOTimeout}
	var conn net.Conn
	var err error
	if r.useTLS {
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config:    r.tlsCfg.Clone(),
		}
		conn, err = tlsDialer.DialContext(ctx, "tcp", r.addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", r.addr)
	}
	if err != nil {
		return errors.New("redis: connection failed")
	}
	defer func() { _ = conn.Close() }()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(redisIOTimeout))
	}

	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
	if r.password != "" {
		if r.username != "" {
			err = writeRESPArgs(rw, "AUTH", r.username, r.password)
		} else {
			err = writeRESPArgs(rw, "AUTH", r.password)
		}
		if err != nil {
			return errors.New("redis: auth write failed")
		}
		reply, rErr := readRESPReply(rw)
		if rErr != nil || !reply.isOK() {
			return errors.New("redis: auth rejected")
		}
	}
	if r.dbIndex > 0 {
		if err := writeRESPArgs(rw, "SELECT", strconv.Itoa(r.dbIndex)); err != nil {
			return errors.New("redis: select write failed")
		}
		reply, rErr := readRESPReply(rw)
		if rErr != nil || !reply.isOK() {
			return errors.New("redis: select rejected")
		}
	}
	return fn(rw)
}

type respReply struct {
	kind  byte
	line  string
	bulk  []byte
	isNil bool
}

func (r respReply) isOK() bool {
	return r.kind == '+' && strings.EqualFold(r.line, "OK")
}

func writeRESPArgs(rw *bufio.ReadWriter, args ...string) error {
	if _, err := fmt.Fprintf(rw, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, arg := range args {
		if _, err := fmt.Fprintf(rw, "$%d\r\n%s\r\n", len(arg), arg); err != nil {
			return err
		}
	}
	return rw.Flush()
}

func readRESPReply(rw *bufio.ReadWriter) (respReply, error) {
	line, err := rw.ReadString('\n')
	if err != nil {
		return respReply{}, err
	}
	line = strings.TrimRight(line, "\r\n")
	if len(line) == 0 {
		return respReply{}, errors.New("redis: empty response")
	}
	kind := line[0]
	rest := line[1:]
	switch kind {
	case '+', ':':
		return respReply{kind: kind, line: rest}, nil
	case '-':
		return respReply{}, errors.New("redis: command error")
	case '$':
		n, err := strconv.Atoi(rest)
		if err != nil {
			return respReply{}, errors.New("redis: invalid bulk length")
		}
		if n < 0 {
			return respReply{kind: '$', isNil: true}, nil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(rw, buf); err != nil {
			return respReply{}, err
		}
		return respReply{kind: '$', bulk: buf[:n]}, nil
	default:
		return respReply{}, errors.New("redis: unsupported response type")
	}
}

func buildIngressRedisTLSConfig(host string, q url.Values, defaultCAFile, defaultCAPEM string) (*tls.Config, error) {
	serverName := strings.TrimSpace(q.Get("servername"))
	if serverName == "" {
		serverName = host
	}
	tlsCfg := &tls.Config{
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
	}

	var explicitInsecureSkip bool
	if raw := strings.TrimSpace(q.Get("insecure_skip_verify")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, errors.New("redis: invalid insecure_skip_verify parameter")
		}
		explicitInsecureSkip = parsed
	}
	sslMode := strings.ToLower(strings.TrimSpace(q.Get("sslmode")))

	queryCA := strings.TrimSpace(q.Get("cacert"))
	if queryCA == "" {
		queryCA = strings.TrimSpace(q.Get("sslrootcert"))
	}
	queryCAPEM := strings.TrimSpace(q.Get("cacert_pem"))
	queryCAB64 := strings.TrimSpace(q.Get("cacert_b64"))
	envCAFile := strings.TrimSpace(defaultCAFile)
	envCAPEM := strings.TrimSpace(defaultCAPEM)

	hasCustomCA := queryCA != "" || queryCAPEM != "" || queryCAB64 != "" || envCAFile != "" || envCAPEM != ""
	var pool *x509.CertPool
	if hasCustomCA || sslMode == "verify-ca" {
		var err error
		pool, err = x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
	}

	if queryCA != "" {
		if strings.Contains(queryCA, "-----BEGIN ") {
			if !pool.AppendCertsFromPEM([]byte(strings.ReplaceAll(queryCA, `\n`, "\n"))) {
				return nil, errors.New("redis: invalid TLS CA PEM")
			}
		} else if data, err := os.ReadFile(queryCA); err == nil {
			if !pool.AppendCertsFromPEM(data) {
				return nil, errors.New("redis: invalid TLS CA file")
			}
		} else if decoded, ok := decodeBase64Flexible(queryCA); ok && pool.AppendCertsFromPEM(decoded) {
			// accepted base64 CA
		} else {
			return nil, errors.New("redis: failed to read TLS CA")
		}
	}
	if queryCAPEM != "" {
		if !pool.AppendCertsFromPEM([]byte(strings.ReplaceAll(queryCAPEM, `\n`, "\n"))) {
			return nil, errors.New("redis: invalid TLS CA PEM")
		}
	}
	if queryCAB64 != "" {
		decoded, ok := decodeBase64Flexible(queryCAB64)
		if !ok || !pool.AppendCertsFromPEM(decoded) {
			return nil, errors.New("redis: invalid base64 TLS CA")
		}
	}
	if envCAFile != "" {
		data, err := os.ReadFile(envCAFile)
		if err != nil || !pool.AppendCertsFromPEM(data) {
			return nil, errors.New("redis: invalid env TLS CA file")
		}
	}
	if envCAPEM != "" {
		norm := strings.ReplaceAll(envCAPEM, `\n`, "\n")
		if !pool.AppendCertsFromPEM([]byte(norm)) {
			if decoded, ok := decodeBase64Flexible(envCAPEM); !ok || !pool.AppendCertsFromPEM(decoded) {
				return nil, errors.New("redis: invalid env TLS CA PEM")
			}
		}
	}
	if pool != nil {
		tlsCfg.RootCAs = pool
	}

	switch {
	case explicitInsecureSkip:
		tlsCfg.InsecureSkipVerify = true
	case sslMode == "verify-ca" || (sslMode == "require" && hasCustomCA):
		if !hasCustomCA {
			return nil, errors.New("redis: verify-ca requires a CA certificate")
		}
		tlsCfg.InsecureSkipVerify = true
		tlsCfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("redis: server presented no certificate")
			}
			certs := make([]*x509.Certificate, 0, len(rawCerts))
			for _, raw := range rawCerts {
				c, err := x509.ParseCertificate(raw)
				if err != nil {
					return err
				}
				certs = append(certs, c)
			}
			inter := x509.NewCertPool()
			for _, c := range certs[1:] {
				inter.AddCert(c)
			}
			_, err := certs[0].Verify(x509.VerifyOptions{
				Roots:         pool,
				Intermediates: inter,
				KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			})
			return err
		}
	case sslMode == "require":
		tlsCfg.InsecureSkipVerify = true
	}
	return tlsCfg, nil
}

func decodeBase64Flexible(raw string) ([]byte, bool) {
	cleaned := strings.TrimSpace(raw)
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if out, err := enc.DecodeString(cleaned); err == nil && len(out) > 0 {
			return out, true
		}
	}
	return nil, false
}
