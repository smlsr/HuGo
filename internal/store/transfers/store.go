package transfers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Store provides tenant-scoped persistence for `run_transfers` and lookup helpers
// across `runs`, `bots`, `devices`, and `approvals`.
type Store struct {
	db       *gorm.DB
	clock    ports.Clock
	isSQLite bool
}

// NewFromSQL wraps an existing *sql.DB (such as hugod's SQLite handle) in a Store.
func NewFromSQL(sqlDB *sql.DB, clock ports.Clock) (*Store, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: sql db is required", ports.ErrInvalidInput)
	}
	gdb, err := gorm.Open(moderncSQLiteDialector{conn: sqlDB}, &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("transfers: open gorm over sql.DB: %w", err)
	}
	return New(gdb, clock)
}

// New constructs a Store backed by db (Postgres or SQLite).
func New(db *gorm.DB, clock ports.Clock) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: gorm db is required", ports.ErrInvalidInput)
	}
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &Store{
		db:       db,
		clock:    clock,
		isSQLite: strings.EqualFold(db.Dialector.Name(), "sqlite"),
	}, nil
}

// EnsureSQLiteSchema idempotently creates the `run_transfers` table and partial
// single-in-flight unique index for standalone SQLite unit tests or local hugod.
func (s *Store) EnsureSQLiteSchema(ctx context.Context) error {
	if !s.isSQLite {
		return nil
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS run_transfers (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			bot_id TEXT NOT NULL,
			run_id TEXT NOT NULL,
			batch_id TEXT,
			source_device_id TEXT NOT NULL,
			target_device_id TEXT NOT NULL,
			mode TEXT NOT NULL CHECK (mode IN ('checkpoint', 'live')),
			status TEXT NOT NULL CHECK (status IN ('requested', 'parked', 'granted', 'resumed', 'failed', 'cancelled')),
			from_fence INTEGER NOT NULL,
			to_fence INTEGER,
			snapshot_sha256 TEXT,
			manifest_sha256 TEXT,
			prompt_pack_sha TEXT,
			kv_snapshot_version INTEGER,
			attachment_count INTEGER NOT NULL DEFAULT 0,
			bytes_total INTEGER NOT NULL DEFAULT 0,
			bytes_moved INTEGER NOT NULL DEFAULT 0,
			failure_code TEXT,
			reason TEXT,
			requested_by_kind TEXT NOT NULL CHECK (requested_by_kind IN ('user', 'bot', 'system')),
			requested_by_id TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			completed_at TEXT
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_run_transfers_in_flight
			ON run_transfers (run_id) WHERE status IN ('requested', 'parked', 'granted')`,
		`CREATE INDEX IF NOT EXISTS idx_run_transfers_account ON run_transfers (account_id)`,
		`CREATE INDEX IF NOT EXISTS idx_run_transfers_bot ON run_transfers (bot_id, created_at)`,
	}
	for _, stmt := range stmts {
		if err := s.db.WithContext(ctx).Exec(stmt).Error; err != nil {
			return fmt.Errorf("transfers: ensure sqlite schema: %w", err)
		}
	}
	return nil
}

func (s *Store) withTenantTx(ctx context.Context, fn func(tx *gorm.DB, accountID string) error) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !s.isSQLite {
			if err := tx.Exec(`SELECT set_config('app.account_id', ?, true)`, acct).Error; err != nil {
				return fmt.Errorf("transfers: set_config app.account_id: %w", err)
			}
		}
		return fn(tx, acct)
	})
}

func (s *Store) now() time.Time {
	return s.clock.Now().UTC()
}

func (s *Store) newID() string {
	return NewULID(s.now())
}

const crockford32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	ulidMu      sync.Mutex
	ulidLastMS  uint64
	ulidLastRnd [10]byte
)

// NewULID returns a lexicographically sortable, strictly monotonic 26-char ULID.
func NewULID(at time.Time) string {
	ulidMu.Lock()
	defer ulidMu.Unlock()

	nowMS := uint64(at.UTC().UnixMilli())
	var rnd [10]byte
	if nowMS <= ulidLastMS {
		nowMS = ulidLastMS
		rnd = ulidLastRnd
		carry := true
		for i := len(rnd) - 1; i >= 0 && carry; i-- {
			rnd[i]++
			if rnd[i] != 0 {
				carry = false
			}
		}
		if carry {
			nowMS++
			_, _ = rand.Read(rnd[:])
		}
	} else {
		_, _ = rand.Read(rnd[:])
	}
	ulidLastMS = nowMS
	ulidLastRnd = rnd

	var raw [16]byte
	var tsBuf [8]byte
	binary.BigEndian.PutUint64(tsBuf[:], nowMS)
	copy(raw[0:6], tsBuf[2:8])
	copy(raw[6:16], rnd[:])

	var out [26]byte
	out[0] = crockford32[(raw[0]&0xE0)>>5]
	out[1] = crockford32[raw[0]&0x1F]
	out[2] = crockford32[(raw[1]&0xF8)>>3]
	out[3] = crockford32[((raw[1]&0x07)<<2)|((raw[2]&0xC0)>>6)]
	out[4] = crockford32[(raw[2]&0x3E)>>1]
	out[5] = crockford32[((raw[2]&0x01)<<4)|((raw[3]&0xF0)>>4)]
	out[6] = crockford32[((raw[3]&0x0F)<<1)|((raw[4]&0x80)>>7)]
	out[7] = crockford32[(raw[4]&0x7C)>>2]
	out[8] = crockford32[((raw[4]&0x03)<<3)|((raw[5]&0xE0)>>5)]
	out[9] = crockford32[raw[5]&0x1F]
	out[10] = crockford32[(raw[6]&0xF8)>>3]
	out[11] = crockford32[((raw[6]&0x07)<<2)|((raw[7]&0xC0)>>6)]
	out[12] = crockford32[(raw[7]&0x3E)>>1]
	out[13] = crockford32[((raw[7]&0x01)<<4)|((raw[8]&0xF0)>>4)]
	out[14] = crockford32[((raw[8]&0x0F)<<1)|((raw[9]&0x80)>>7)]
	out[15] = crockford32[(raw[9]&0x7C)>>2]
	out[16] = crockford32[((raw[9]&0x03)<<3)|((raw[10]&0xE0)>>5)]
	out[17] = crockford32[raw[10]&0x1F]
	out[18] = crockford32[(raw[11]&0xF8)>>3]
	out[19] = crockford32[((raw[11]&0x07)<<2)|((raw[12]&0xC0)>>6)]
	out[20] = crockford32[(raw[12]&0x3E)>>1]
	out[21] = crockford32[((raw[12]&0x01)<<4)|((raw[13]&0xF0)>>4)]
	out[22] = crockford32[((raw[13]&0x0F)<<1)|((raw[14]&0x80)>>7)]
	out[23] = crockford32[(raw[14]&0x7C)>>2]
	out[24] = crockford32[((raw[14]&0x03)<<3)|((raw[15]&0xE0)>>5)]
	out[25] = crockford32[raw[15]&0x1F]
	return string(out[:])
}

// Create inserts a new transfer row in `requested` status. Returns ErrTransferInFlight
// when another active transfer exists for the same run_id.
func (s *Store) Create(ctx context.Context, in RunTransfer) (RunTransfer, error) {
	if strings.TrimSpace(in.BotID) == "" || strings.TrimSpace(in.RunID) == "" {
		return RunTransfer{}, fmt.Errorf("%w: bot_id and run_id are required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(in.SourceDeviceID) == "" || strings.TrimSpace(in.TargetDeviceID) == "" {
		return RunTransfer{}, fmt.Errorf("%w: source_device_id and target_device_id are required", ports.ErrInvalidInput)
	}
	if !ValidMode(in.Mode) {
		return RunTransfer{}, fmt.Errorf("%w: invalid transfer mode %q", ports.ErrInvalidInput, in.Mode)
	}
	if in.RequestedByKind != ActorUser && in.RequestedByKind != ActorBot && in.RequestedByKind != ActorSystem {
		return RunTransfer{}, fmt.Errorf("%w: invalid requested_by_kind %q", ports.ErrInvalidInput, in.RequestedByKind)
	}
	if strings.TrimSpace(in.RequestedByID) == "" {
		return RunTransfer{}, fmt.Errorf("%w: requested_by_id is required", ports.ErrInvalidInput)
	}

	var out RunTransfer
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		// Enforce single in-flight per run_id explicitly as well as via DB unique index.
		var activeCount int64
		if err := tx.Table("run_transfers").
			Where("account_id = ? AND run_id = ? AND status IN ?", acct, strings.TrimSpace(in.RunID), []string{StatusRequested, StatusParked, StatusGranted}).
			Count(&activeCount).Error; err != nil {
			return fmt.Errorf("transfers: check in-flight: %w", err)
		}
		if activeCount > 0 {
			return ErrTransferInFlight
		}

		now := s.now()
		id := strings.TrimSpace(in.ID)
		if id == "" {
			id = s.newID()
		}
		fromFence := in.FromFence
		if fromFence <= 0 {
			fromFence = 1
		}
		row := runTransferRow{
			ID:                id,
			AccountID:         acct,
			BotID:             strings.TrimSpace(in.BotID),
			RunID:             strings.TrimSpace(in.RunID),
			BatchID:           trimStrPtr(in.BatchID),
			SourceDeviceID:    strings.TrimSpace(in.SourceDeviceID),
			TargetDeviceID:    strings.TrimSpace(in.TargetDeviceID),
			Mode:              in.Mode,
			Status:            StatusRequested,
			FromFence:         fromFence,
			PromptPackSHA:     trimStrPtr(in.PromptPackSHA),
			KVSnapshotVersion: in.KVSnapshotVersion,
			AttachmentCount:   in.AttachmentCount,
			BytesTotal:        in.BytesTotal,
			BytesMoved:        in.BytesMoved,
			Reason:            trimStrPtr(in.Reason),
			RequestedByKind:   in.RequestedByKind,
			RequestedByID:     strings.TrimSpace(in.RequestedByID),
			CreatedAt:         formatTime(now),
			UpdatedAt:         formatTime(now),
		}
		if err := tx.Create(&row).Error; err != nil {
			if isDuplicateKeyErr(err) {
				return ErrTransferInFlight
			}
			return fmt.Errorf("transfers: create row: %w", err)
		}
		out = row.toDomain()
		return nil
	})
	return out, err
}

// Get fetches one transfer row scoped to the caller's tenant account.
func (s *Store) Get(ctx context.Context, id string) (RunTransfer, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return RunTransfer{}, ports.ErrNotFound
	}
	var out RunTransfer
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		var row runTransferRow
		err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("transfers: get %q: %w", id, err)
		}
		out = row.toDomain()
		return nil
	})
	return out, err
}

// GetActiveForRun returns the currently in-flight transfer for runID, if any.
func (s *Store) GetActiveForRun(ctx context.Context, runID string) (RunTransfer, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return RunTransfer{}, ports.ErrNotFound
	}
	var out RunTransfer
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		var row runTransferRow
		err := tx.Where("account_id = ? AND run_id = ? AND status IN ?",
			acct, runID, []string{StatusRequested, StatusParked, StatusGranted}).
			First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("transfers: get active for run %q: %w", runID, err)
		}
		out = row.toDomain()
		return nil
	})
	return out, err
}

// ListForRun lists transfer history for runID newest first using opaque keyset cursors.
func (s *Store) ListForRun(ctx context.Context, runID, cursor string, limit int) (ListPage, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ListPage{}, ports.ErrNotFound
	}
	lim := parseLimit(limit)

	var (
		cursorTime time.Time
		cursorID   string
		hasCursor  bool
	)
	if strings.TrimSpace(cursor) != "" {
		t, id, err := decodeCursor(cursor)
		if err != nil {
			return ListPage{}, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
		}
		cursorTime = t
		cursorID = id
		hasCursor = true
	}

	var page ListPage
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		// Verify run belongs to caller's tenant (cross-tenant -> 404).
		var runCount int64
		if err := tx.Table("runs").Where("id = ? AND account_id = ?", runID, acct).Count(&runCount).Error; err != nil {
			return fmt.Errorf("transfers: verify run %q: %w", runID, err)
		}
		if runCount == 0 {
			return ports.ErrNotFound
		}

		q := tx.Model(&runTransferRow{}).
			Where("account_id = ? AND run_id = ?", acct, runID)
		if hasCursor {
			ts := formatTime(cursorTime)
			q = q.Where("(created_at < ? OR (created_at = ? AND id < ?))", ts, ts, cursorID)
		}
		var rows []runTransferRow
		if err := q.Order("created_at DESC, id DESC").Limit(lim + 1).Find(&rows).Error; err != nil {
			return fmt.Errorf("transfers: list for run %q: %w", runID, err)
		}

		if len(rows) > lim {
			last := rows[lim-1].toDomain()
			page.NextCursor = encodeCursor(last.CreatedAt, last.ID)
			rows = rows[:lim]
		}
		page.Items = make([]RunTransfer, 0, len(rows))
		for _, r := range rows {
			page.Items = append(page.Items, r.toDomain())
		}
		return nil
	})
	return page, err
}

// TransitionParked atomically moves a transfer from `requested` -> `parked` and records
// snapshot/manifest SHA-256 hashes, prompt pack SHA, KV snapshot version, and byte counts.
func (s *Store) TransitionParked(ctx context.Context, id string, upd ParkedUpdate) (RunTransfer, error) {
	id = strings.TrimSpace(id)
	var out RunTransfer
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		var row runTransferRow
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return fmt.Errorf("transfers: load for park: %w", err)
		}
		if row.Status != StatusRequested {
			return fmt.Errorf("%w: expected %q, got %q", ErrInvalidTransition, StatusRequested, row.Status)
		}
		nowStr := formatTime(s.now())
		kvVer := upd.KVSnapshotVersion
		updates := map[string]any{
			"status":              StatusParked,
			"snapshot_sha256":     strPtrIfNonEmpty(upd.SnapshotSHA256),
			"manifest_sha256":     strPtrIfNonEmpty(upd.ManifestSHA256),
			"prompt_pack_sha":     strPtrIfNonEmpty(upd.PromptPackSHA),
			"kv_snapshot_version": &kvVer,
			"attachment_count":    upd.AttachmentCount,
			"bytes_total":         upd.BytesTotal,
			"bytes_moved":         upd.BytesMoved,
			"updated_at":          nowStr,
		}
		res := tx.Model(&runTransferRow{}).
			Where("id = ? AND account_id = ? AND status = ?", id, acct, StatusRequested).
			Updates(updates)
		if res.Error != nil {
			return fmt.Errorf("transfers: transition parked: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrInvalidTransition
		}
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			return fmt.Errorf("transfers: reload after park: %w", err)
		}
		out = row.toDomain()
		return nil
	})
	return out, err
}

// UpdateProgress updates bytes_moved on an in-flight transfer (requested or parked).
func (s *Store) UpdateProgress(ctx context.Context, id string, bytesMoved int64) (RunTransfer, error) {
	id = strings.TrimSpace(id)
	var out RunTransfer
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		nowStr := formatTime(s.now())
		res := tx.Model(&runTransferRow{}).
			Where("id = ? AND account_id = ? AND status IN ?", id, acct, []string{StatusRequested, StatusParked}).
			Updates(map[string]any{
				"bytes_moved": bytesMoved,
				"updated_at":  nowStr,
			})
		if res.Error != nil {
			return fmt.Errorf("transfers: update progress: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			var exists int64
			_ = tx.Model(&runTransferRow{}).Where("id = ? AND account_id = ?", id, acct).Count(&exists)
			if exists == 0 {
				return ports.ErrNotFound
			}
			return ErrInvalidTransition
		}
		var row runTransferRow
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			return err
		}
		out = row.toDomain()
		return nil
	})
	return out, err
}

// ClaimGrant atomically claims the grant commit point (`parked` -> `granted`, to_fence still NULL)
// BEFORE the lease is moved to the target device. This closes the cancel-vs-grant race:
//   - If a concurrent cancellation won first, ClaimGrant returns (cancelledRow, ErrTransferCancelled).
//   - Once ClaimGrant commits, CancelTransfer deterministically returns ErrCannotCancel (409).
func (s *Store) ClaimGrant(ctx context.Context, id string) (RunTransfer, error) {
	id = strings.TrimSpace(id)
	var out RunTransfer
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		nowStr := formatTime(s.now())
		res := tx.Model(&runTransferRow{}).
			Where("id = ? AND account_id = ? AND status = ?", id, acct, StatusParked).
			Updates(map[string]any{
				"status":     StatusGranted,
				"updated_at": nowStr,
			})
		if res.Error != nil {
			return fmt.Errorf("transfers: claim grant: %w", res.Error)
		}
		var row runTransferRow
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return fmt.Errorf("transfers: load after claim grant: %w", err)
		}
		out = row.toDomain()
		if res.RowsAffected == 0 {
			if row.Status == StatusCancelled {
				return ErrTransferCancelled
			}
			return fmt.Errorf("%w: expected %q, got %q", ErrInvalidTransition, StatusParked, row.Status)
		}
		return nil
	})
	return out, err
}

// RecordGrantFence persists the authoritative target fencing token returned by lease.Pin
// onto a row previously claimed via ClaimGrant (`status = 'granted' AND to_fence IS NULL`).
func (s *Store) RecordGrantFence(ctx context.Context, id string, toFence int64) (RunTransfer, error) {
	id = strings.TrimSpace(id)
	var out RunTransfer
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		var row runTransferRow
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return fmt.Errorf("transfers: load for record fence: %w", err)
		}
		if row.Status != StatusGranted {
			return fmt.Errorf("%w: expected %q, got %q", ErrInvalidTransition, StatusGranted, row.Status)
		}
		if toFence <= row.FromFence {
			return fmt.Errorf("%w: to_fence (%d) must exceed from_fence (%d)", ports.ErrConflict, toFence, row.FromFence)
		}
		nowStr := formatTime(s.now())
		res := tx.Model(&runTransferRow{}).
			Where("id = ? AND account_id = ? AND status = ? AND to_fence IS NULL", id, acct, StatusGranted).
			Updates(map[string]any{
				"to_fence":   toFence,
				"updated_at": nowStr,
			})
		if res.Error != nil {
			return fmt.Errorf("transfers: record grant fence: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrInvalidTransition
		}
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			return err
		}
		out = row.toDomain()
		return nil
	})
	return out, err
}

// TransitionResumed atomically moves a transfer from `granted` -> `resumed` (terminal success).
func (s *Store) TransitionResumed(ctx context.Context, id string, bytesMoved int64) (RunTransfer, error) {
	id = strings.TrimSpace(id)
	var out RunTransfer
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		var row runTransferRow
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return fmt.Errorf("transfers: load for resume: %w", err)
		}
		if row.Status != StatusGranted {
			return fmt.Errorf("%w: expected %q, got %q", ErrInvalidTransition, StatusGranted, row.Status)
		}
		nowStr := formatTime(s.now())
		moved := bytesMoved
		if moved < row.BytesTotal {
			moved = row.BytesTotal
		}
		res := tx.Model(&runTransferRow{}).
			Where("id = ? AND account_id = ? AND status = ?", id, acct, StatusGranted).
			Updates(map[string]any{
				"status":       StatusResumed,
				"bytes_moved":  moved,
				"updated_at":   nowStr,
				"completed_at": nowStr,
			})
		if res.Error != nil {
			return fmt.Errorf("transfers: transition resumed: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrInvalidTransition
		}
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			return err
		}
		out = row.toDomain()
		return nil
	})
	return out, err
}

// TransitionFailed atomically moves an active transfer (`requested`, `parked`, or `granted`) to `failed`.
func (s *Store) TransitionFailed(ctx context.Context, id, failureCode string) (RunTransfer, error) {
	id = strings.TrimSpace(id)
	code := strings.TrimSpace(failureCode)
	if code == "" {
		code = "transfer_failed"
	}
	var out RunTransfer
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		var row runTransferRow
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return fmt.Errorf("transfers: load for fail: %w", err)
		}
		if IsTerminal(row.Status) {
			return fmt.Errorf("%w: transfer already %q", ErrInvalidTransition, row.Status)
		}
		nowStr := formatTime(s.now())
		res := tx.Model(&runTransferRow{}).
			Where("id = ? AND account_id = ? AND status IN ?", id, acct, []string{StatusRequested, StatusParked, StatusGranted}).
			Updates(map[string]any{
				"status":       StatusFailed,
				"failure_code": code,
				"updated_at":   nowStr,
				"completed_at": nowStr,
			})
		if res.Error != nil {
			return fmt.Errorf("transfers: transition failed: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrInvalidTransition
		}
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			return err
		}
		out = row.toDomain()
		return nil
	})
	return out, err
}

// TransitionCancelled atomically cancels a transfer ONLY while in `requested` or `parked`
// (strictly before lease grant). Returns ErrCannotCancel (409) once `granted` or terminal.
func (s *Store) TransitionCancelled(ctx context.Context, id string) (RunTransfer, error) {
	id = strings.TrimSpace(id)
	var out RunTransfer
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		var row runTransferRow
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return fmt.Errorf("transfers: load for cancel: %w", err)
		}
		if row.Status != StatusRequested && row.Status != StatusParked {
			return fmt.Errorf("%w: status is %q", ErrCannotCancel, row.Status)
		}
		nowStr := formatTime(s.now())
		res := tx.Model(&runTransferRow{}).
			Where("id = ? AND account_id = ? AND status IN ?", id, acct, []string{StatusRequested, StatusParked}).
			Updates(map[string]any{
				"status":       StatusCancelled,
				"updated_at":   nowStr,
				"completed_at": nowStr,
			})
		if res.Error != nil {
			return fmt.Errorf("transfers: transition cancelled: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrCannotCancel
		}
		if err := tx.Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
			return err
		}
		out = row.toDomain()
		return nil
	})
	return out, err
}

// ResolveRun loads tenant-verified metadata for runID from table `runs`.
func (s *Store) ResolveRun(ctx context.Context, runID string) (RunInfo, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return RunInfo{}, ports.ErrNotFound
	}
	var out RunInfo
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		var row struct {
			ID             string `gorm:"column:id"`
			AccountID      string `gorm:"column:account_id"`
			BotID          string `gorm:"column:bot_id"`
			ConversationID string `gorm:"column:conversation_id"`
			Status         string `gorm:"column:status"`
			Fence          int64  `gorm:"column:fence"`
		}
		err := tx.Table("runs").
			Select("id, account_id, bot_id, conversation_id, status, fence").
			Where("id = ? AND account_id = ?", runID, acct).
			Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("transfers: resolve run %q: %w", runID, err)
		}
		out = RunInfo{
			ID:             strings.TrimSpace(row.ID),
			AccountID:      strings.TrimSpace(row.AccountID),
			BotID:          strings.TrimSpace(row.BotID),
			ConversationID: strings.TrimSpace(row.ConversationID),
			Status:         strings.TrimSpace(row.Status),
			Fence:          row.Fence,
		}
		return nil
	})
	return out, err
}

// ListActiveBotRuns verifies botID belongs to the caller's tenant and lists every
// non-terminal run (queued, running, waiting_user, waiting_approval, transferring).
func (s *Store) ListActiveBotRuns(ctx context.Context, botID string) ([]RunInfo, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, ports.ErrNotFound
	}
	var runs []RunInfo
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		var botCount int64
		if err := tx.Table("bots").
			Where("id = ? AND account_id = ? AND deleted_at IS NULL", botID, acct).
			Count(&botCount).Error; err != nil {
			return fmt.Errorf("transfers: verify bot %q: %w", botID, err)
		}
		if botCount == 0 {
			return ports.ErrNotFound
		}

		var rows []struct {
			ID             string `gorm:"column:id"`
			AccountID      string `gorm:"column:account_id"`
			BotID          string `gorm:"column:bot_id"`
			ConversationID string `gorm:"column:conversation_id"`
			Status         string `gorm:"column:status"`
			Fence          int64  `gorm:"column:fence"`
		}
		if err := tx.Table("runs").
			Select("id, account_id, bot_id, conversation_id, status, fence").
			Where("account_id = ? AND bot_id = ? AND status NOT IN ?",
				acct, botID, []string{"done", "failed", "cancelled", "interrupted"}).
			Order("started_at ASC, id ASC").
			Find(&rows).Error; err != nil {
			return fmt.Errorf("transfers: list active bot runs: %w", err)
		}
		runs = make([]RunInfo, 0, len(rows))
		for _, r := range rows {
			runs = append(runs, RunInfo{
				ID:             strings.TrimSpace(r.ID),
				AccountID:      strings.TrimSpace(r.AccountID),
				BotID:          strings.TrimSpace(r.BotID),
				ConversationID: strings.TrimSpace(r.ConversationID),
				Status:         strings.TrimSpace(r.Status),
				Fence:          r.Fence,
			})
		}
		return nil
	})
	return runs, err
}

// HasOpenApproval reports whether runID currently has an open approval card.
func (s *Store) HasOpenApproval(ctx context.Context, runID string) (bool, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return false, nil
	}
	var count int64
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		return tx.Table("approvals").
			Where("account_id = ? AND run_id = ? AND status = ?", acct, runID, "open").
			Count(&count).Error
	})
	if err != nil {
		return false, fmt.Errorf("transfers: check open approval: %w", err)
	}
	return count > 0, nil
}

// ResolveDevice fetches one tenant-scoped device row.
func (s *Store) ResolveDevice(ctx context.Context, deviceID string) (DeviceInfo, error) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return DeviceInfo{}, ports.ErrNotFound
	}
	var out DeviceInfo
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		var row struct {
			ID         string  `gorm:"column:id"`
			AccountID  string  `gorm:"column:account_id"`
			Name       string  `gorm:"column:name"`
			Kind       string  `gorm:"column:kind"`
			LastSeenAt *string `gorm:"column:last_seen_at"`
			RevokedAt  *string `gorm:"column:revoked_at"`
		}
		err := tx.Table("devices").
			Select("id, account_id, name, kind, last_seen_at, revoked_at").
			Where("id = ? AND account_id = ?", deviceID, acct).
			Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("transfers: resolve device %q: %w", deviceID, err)
		}
		out = DeviceInfo{
			ID:         strings.TrimSpace(row.ID),
			AccountID:  strings.TrimSpace(row.AccountID),
			Name:       strings.TrimSpace(row.Name),
			Kind:       strings.TrimSpace(row.Kind),
			LastSeenAt: parseTimePtr(row.LastSeenAt),
			RevokedAt:  parseTimePtr(row.RevokedAt),
		}
		return nil
	})
	return out, err
}

// ListAccountDevices returns all non-revoked devices belonging to the caller's tenant.
func (s *Store) ListAccountDevices(ctx context.Context) ([]DeviceInfo, error) {
	var out []DeviceInfo
	err := s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		var rows []struct {
			ID         string  `gorm:"column:id"`
			AccountID  string  `gorm:"column:account_id"`
			Name       string  `gorm:"column:name"`
			Kind       string  `gorm:"column:kind"`
			LastSeenAt *string `gorm:"column:last_seen_at"`
			RevokedAt  *string `gorm:"column:revoked_at"`
		}
		if err := tx.Table("devices").
			Select("id, account_id, name, kind, last_seen_at, revoked_at").
			Where("account_id = ? AND revoked_at IS NULL", acct).
			Order("created_at ASC, id ASC").
			Find(&rows).Error; err != nil {
			return fmt.Errorf("transfers: list account devices: %w", err)
		}
		out = make([]DeviceInfo, 0, len(rows))
		for _, row := range rows {
			out = append(out, DeviceInfo{
				ID:         strings.TrimSpace(row.ID),
				AccountID:  strings.TrimSpace(row.AccountID),
				Name:       strings.TrimSpace(row.Name),
				Kind:       strings.TrimSpace(row.Kind),
				LastSeenAt: parseTimePtr(row.LastSeenAt),
				RevokedAt:  parseTimePtr(row.RevokedAt),
			})
		}
		return nil
	})
	return out, err
}

// UpdateBotPlacement updates bots.placement when pin_placement=true on a transfer.
func (s *Store) UpdateBotPlacement(ctx context.Context, botID, placement string) error {
	botID = strings.TrimSpace(botID)
	dbPlacement := "local"
	if placement == PlacementCompanion {
		dbPlacement = "cloud"
	}
	return s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		res := tx.Table("bots").
			Where("id = ? AND account_id = ? AND deleted_at IS NULL", botID, acct).
			Update("placement", dbPlacement)
		if res.Error != nil {
			return fmt.Errorf("transfers: update bot placement: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
}

// UpdateRunFence updates runs.fence when lease ownership moves to toFence.
func (s *Store) UpdateRunFence(ctx context.Context, runID string, fence int64) error {
	runID = strings.TrimSpace(runID)
	return s.withTenantTx(ctx, func(tx *gorm.DB, acct string) error {
		res := tx.Table("runs").
			Where("id = ? AND account_id = ?", runID, acct).
			Update("fence", fence)
		if res.Error != nil {
			return fmt.Errorf("transfers: update run fence: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
}

func encodeCursor(t time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(formatEpochCursor(t.UTC().UnixNano(), id)))
}

func decodeCursor(cur string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cur))
	if err != nil {
		return time.Time{}, "", err
	}
	parts := strings.SplitN(string(raw), ":", 2)
	if len(parts) != 2 || parts[1] == "" {
		return time.Time{}, "", errors.New("malformed cursor")
	}
	ns, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return time.Time{}, "", err
	}
	return time.Unix(0, ns).UTC(), parts[1], nil
}
