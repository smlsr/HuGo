package notifications

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Store defines the tenant-scoped persistence contract consumed by
// internal/notify.Service and internal/cloud/api/notifications.Handler.
type Store interface {
	CreateNotificationWithDeliveries(ctx context.Context, notif Notification, deliveries []NotificationDelivery) (Notification, []NotificationDelivery, error)
	FindByIdempotencyKey(ctx context.Context, key string) (Notification, []NotificationDelivery, bool, error)
	GetNotification(ctx context.Context, id string, viewer Viewer) (Notification, []NotificationDelivery, error)
	ListNotifications(ctx context.Context, opts ListNotificationsOpts) (ports.Page[Notification], error)
	MarkRead(ctx context.Context, id string, viewer Viewer, readAt time.Time) (Notification, []NotificationDelivery, error)
	ListEndpoints(ctx context.Context, userID string) ([]ports.NotificationEndpoint, error)
	ResolveDeviceEndpoint(ctx context.Context, deviceID string) (ports.NotificationEndpoint, error)
	UserInAccount(ctx context.Context, userID string) (bool, error)
}

// CrossTenantLookup inspects whether a notification or device ID exists under
// a different tenant account so API handlers can audit cross-tenant probing
// while returning canonical 404 not_found with zero existence leak.
type CrossTenantLookup interface {
	LookupNotificationAccount(ctx context.Context, id string) (ownerAccountID string, found bool, err error)
	LookupDeviceAccount(ctx context.Context, deviceID string) (ownerAccountID string, found bool, err error)
}

var (
	_ Store             = (*SQLStore)(nil)
	_ CrossTenantLookup = (*SQLStore)(nil)
)

// SQLStore implements Store and CrossTenantLookup over a GORM *gorm.DB handle
// targeting either PostgreSQL 17 or pure-Go SQLite.
type SQLStore struct {
	db      *gorm.DB
	dialect Dialect
	logger  *slog.Logger
	clock   ports.Clock
}

// Option customizes SQLStore construction.
type Option func(*SQLStore)

// WithLogger attaches a structured logger to SQLStore.
func WithLogger(logger *slog.Logger) Option {
	return func(s *SQLStore) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// WithClock overrides the clock used by SQLStore.
func WithClock(clock ports.Clock) Option {
	return func(s *SQLStore) {
		if clock != nil {
			s.clock = clock
		}
	}
}

// OpenGORM wraps an existing *gorm.DB (PostgreSQL or SQLite) as a SQLStore.
func OpenGORM(db *gorm.DB, opts ...Option) (*SQLStore, error) {
	if db == nil {
		return nil, errors.New("notifications: gorm.DB must not be nil")
	}
	dialect := DialectPostgres
	if db.Dialector != nil && strings.EqualFold(db.Dialector.Name(), string(DialectSQLite)) {
		dialect = DialectSQLite
	}
	s := &SQLStore{
		db:      db,
		dialect: dialect,
		logger:  slog.New(slog.DiscardHandler),
		clock:   ports.RealClock{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// DB returns the underlying *gorm.DB.
func (s *SQLStore) DB() *gorm.DB { return s.db }

// MigrateSQLite applies the idempotent SQLite mirror of migration
// 0022_universal_notifications.sql (extending devices and push_tokens if
// needed, and creating notifications and notification_deliveries).
func MigrateSQLite(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return errors.New("notifications: sql.DB must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("notifications: begin sqlite migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := ensureSQLiteColumn(ctx, tx, "devices", "endpoint_kind", "TEXT"); err != nil {
		return err
	}
	if err := ensureSQLiteColumn(ctx, tx, "devices", "notifications_enabled", "INTEGER NOT NULL DEFAULT 1"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS push_tokens (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  device_id TEXT,
  platform TEXT NOT NULL,
  endpoint_kind TEXT CHECK (endpoint_kind IS NULL OR endpoint_kind IN ('ios', 'macos', 'windows', 'android', 'web')),
  token TEXT NOT NULL,
  notifications_enabled INTEGER NOT NULL DEFAULT 1,
  device_label TEXT,
  last_seen_at DATETIME,
  disabled_at DATETIME,
  created_at DATETIME NOT NULL
);`); err != nil {
		return fmt.Errorf("notifications: ensure sqlite push_tokens: %w", err)
	}
	if err := ensureSQLiteColumn(ctx, tx, "push_tokens", "device_id", "TEXT"); err != nil {
		return err
	}
	if err := ensureSQLiteColumn(ctx, tx, "push_tokens", "endpoint_kind", "TEXT"); err != nil {
		return err
	}
	if err := ensureSQLiteColumn(ctx, tx, "push_tokens", "notifications_enabled", "INTEGER NOT NULL DEFAULT 1"); err != nil {
		return err
	}
	if err := ensureSQLiteColumn(ctx, tx, "push_tokens", "device_label", "TEXT"); err != nil {
		return err
	}
	if err := ensureSQLiteColumn(ctx, tx, "push_tokens", "last_seen_at", "DATETIME"); err != nil {
		return err
	}
	if err := ensureSQLiteColumn(ctx, tx, "push_tokens", "disabled_at", "DATETIME"); err != nil {
		return err
	}

	stmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_push_tokens_account_device ON push_tokens (account_id, device_id);`,
		`CREATE INDEX IF NOT EXISTS idx_push_tokens_account_user ON push_tokens (account_id, user_id);`,
		`CREATE TABLE IF NOT EXISTS notifications (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  scope TEXT NOT NULL CHECK (scope IN ('account', 'device')),
  target_user_id TEXT,
  target_device_id TEXT,
  sender_actor TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL,
  body TEXT NOT NULL,
  icon_url TEXT,
  image_url TEXT,
  action_url TEXT,
  metadata TEXT NOT NULL DEFAULT '{}',
  priority TEXT NOT NULL DEFAULT 'normal' CHECK (priority IN ('low', 'normal', 'high', 'urgent')),
  category TEXT,
  idempotency_key TEXT,
  delivered_count INTEGER NOT NULL DEFAULT 0,
  failed_count INTEGER NOT NULL DEFAULT 0,
  skipped_companion_count INTEGER NOT NULL DEFAULT 0,
  read_at DATETIME,
  created_at DATETIME NOT NULL
);`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_account_created ON notifications (account_id, created_at DESC, id DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_account_user ON notifications (account_id, target_user_id);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_notifications_account_idempotency ON notifications (account_id, idempotency_key) WHERE idempotency_key IS NOT NULL;`,
		`CREATE TABLE IF NOT EXISTS notification_deliveries (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  notification_id TEXT NOT NULL REFERENCES notifications(id) ON DELETE CASCADE,
  push_token_id TEXT,
  device_id TEXT,
  user_id TEXT,
  endpoint_kind TEXT NOT NULL CHECK (endpoint_kind IN ('ios', 'macos', 'windows', 'android', 'web', 'companion')),
  platform TEXT CHECK (platform IS NULL OR platform IN ('apns', 'fcm', 'web', 'desktop')),
  status TEXT NOT NULL CHECK (status IN ('queued', 'delivered', 'failed', 'skipped_companion', 'read')),
  provider_receipt_id TEXT,
  error_code TEXT,
  delivered_at DATETIME,
  read_at DATETIME,
  attempted_at DATETIME NOT NULL,
  CHECK (
    (endpoint_kind = 'companion' AND status = 'skipped_companion' AND push_token_id IS NULL)
    OR
    (endpoint_kind <> 'companion' AND user_id IS NOT NULL AND platform IS NOT NULL)
  )
);`,
		`CREATE INDEX IF NOT EXISTS idx_notification_deliveries_account_notif ON notification_deliveries (account_id, notification_id);`,
		`CREATE INDEX IF NOT EXISTS idx_notification_deliveries_account_device ON notification_deliveries (account_id, device_id);`,
	}

	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("notifications: exec sqlite migration: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("notifications: commit sqlite migration: %w", err)
	}
	return nil
}

func ensureSQLiteColumn(ctx context.Context, tx *sql.Tx, table, column, def string) error {
	var tableExists int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&tableExists); err != nil {
		return fmt.Errorf("notifications: check sqlite table %s: %w", table, err)
	}
	if tableExists == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return fmt.Errorf("notifications: pragma table_info(%s): %w", table, err)
	}
	defer rows.Close()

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
			return fmt.Errorf("notifications: scan pragma table_info(%s): %w", table, err)
		}
		if strings.EqualFold(name, column) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("notifications: iterate pragma table_info(%s): %w", table, err)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, def)); err != nil {
		return fmt.Errorf("notifications: add column %s.%s: %w", table, column, err)
	}
	return nil
}

// CreateNotificationWithDeliveries atomically inserts a notification and all
// its per-endpoint delivery receipts inside one tenant-scoped transaction.
func (s *SQLStore) CreateNotificationWithDeliveries(ctx context.Context, notif Notification, deliveries []NotificationDelivery) (Notification, []NotificationDelivery, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Notification{}, nil, err
	}
	notif.AccountID = acctID
	if notif.CreatedAt.IsZero() {
		notif.CreatedAt = s.clock.Now().UTC()
	}
	if notif.Metadata == nil {
		notif.Metadata = JSONMap{}
	}
	notif.normalize()

	persistedDeliveries := make([]NotificationDelivery, len(deliveries))
	for i, d := range deliveries {
		d.AccountID = acctID
		d.NotificationID = notif.ID
		if d.AttemptedAt.IsZero() {
			d.AttemptedAt = notif.CreatedAt
		}
		d.normalize()
		persistedDeliveries[i] = d
	}

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dialect == DialectPostgres {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acctID).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(&notif).Error; err != nil {
			return err
		}
		for i := range persistedDeliveries {
			if err := tx.Create(&persistedDeliveries[i]).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return Notification{}, nil, ports.ErrConflict
		}
		return Notification{}, nil, err
	}
	return notif, persistedDeliveries, nil
}

// FindByIdempotencyKey looks up a previously persisted notification by
// (account_id, idempotency_key).
func (s *SQLStore) FindByIdempotencyKey(ctx context.Context, key string) (Notification, []NotificationDelivery, bool, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Notification{}, nil, false, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return Notification{}, nil, false, nil
	}
	var notif Notification
	err = s.db.WithContext(ctx).
		Where("account_id = ? AND idempotency_key = ?", acctID, key).
		Take(&notif).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Notification{}, nil, false, nil
		}
		return Notification{}, nil, false, err
	}
	delivs, err := s.listDeliveries(ctx, acctID, notif.ID)
	if err != nil {
		return Notification{}, nil, false, err
	}
	return notif, delivs, true, nil
}

func applyViewerScope(q *gorm.DB, viewer Viewer) *gorm.DB {
	if uid := strings.TrimSpace(viewer.UserID); uid != "" {
		return q.Where("(target_user_id IS NULL OR target_user_id = ?)", uid)
	}
	return q.Where("target_user_id IS NULL")
}

// GetNotification retrieves one notification and its deliveries scoped strictly
// to the caller's tenant account and viewer visibility. Other tenant or
// out-of-scope private IDs return ports.ErrNotFound.
func (s *SQLStore) GetNotification(ctx context.Context, id string, viewer Viewer) (Notification, []NotificationDelivery, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Notification{}, nil, err
	}
	var notif Notification
	q := s.db.WithContext(ctx).
		Where("account_id = ? AND id = ?", acctID, id)
	err = applyViewerScope(q, viewer).Take(&notif).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Notification{}, nil, ports.ErrNotFound
		}
		return Notification{}, nil, err
	}
	delivs, err := s.listDeliveries(ctx, acctID, notif.ID)
	if err != nil {
		return Notification{}, nil, err
	}
	return notif, delivs, nil
}

func (s *SQLStore) listDeliveries(ctx context.Context, acctID, notifID string) ([]NotificationDelivery, error) {
	var delivs []NotificationDelivery
	err := s.db.WithContext(ctx).
		Where("account_id = ? AND notification_id = ?", acctID, notifID).
		Order("attempted_at ASC, id ASC").
		Find(&delivs).Error
	if err != nil {
		return nil, err
	}
	return delivs, nil
}

// ListNotifications returns cursor-paginated notifications visible to
// opts.Viewer inside the active tenant account, newest first.
func (s *SQLStore) ListNotifications(ctx context.Context, opts ListNotificationsOpts) (ports.Page[Notification], error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[Notification]{}, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = ports.DefaultPageLimit
	}
	if limit > ports.MaxPageLimit {
		limit = ports.MaxPageLimit
	}

	q := s.db.WithContext(ctx).
		Model(&Notification{}).
		Where("account_id = ?", acctID)
	q = applyViewerScope(q, opts.Viewer)

	if opts.UnreadOnly {
		q = q.Where("read_at IS NULL")
	}
	if cur := strings.TrimSpace(opts.Cursor); cur != "" {
		q = q.Where("id < ?", cur)
	}

	var rows []Notification
	if err := q.Order("id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Notification]{}, err
	}

	var nextCursor string
	if len(rows) > limit {
		nextCursor = rows[limit-1].ID
		rows = rows[:limit]
	}
	return ports.Page[Notification]{
		Items:      rows,
		NextCursor: nextCursor,
	}, nil
}

// MarkRead idempotently marks a tenant- and viewer-scoped notification as read.
// Addressing a notification from another tenant or another user's private
// notification returns ports.ErrNotFound.
func (s *SQLStore) MarkRead(ctx context.Context, id string, viewer Viewer, readAt time.Time) (Notification, []NotificationDelivery, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Notification{}, nil, err
	}
	if readAt.IsZero() {
		readAt = s.clock.Now().UTC()
	}
	readAt = normTime(readAt)

	var notif Notification
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dialect == DialectPostgres {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acctID).Error; err != nil {
				return err
			}
		}
		if err := applyViewerScope(tx.Where("account_id = ? AND id = ?", acctID, id), viewer).Take(&notif).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		if notif.ReadAt == nil {
			if err := applyViewerScope(
				tx.Model(&Notification{}).Where("account_id = ? AND id = ? AND read_at IS NULL", acctID, id),
				viewer,
			).Update("read_at", readAt).Error; err != nil {
				return err
			}
			t := readAt
			notif.ReadAt = &t
		}
		return nil
	})
	if err != nil {
		return Notification{}, nil, err
	}
	delivs, err := s.listDeliveries(ctx, acctID, notif.ID)
	if err != nil {
		return Notification{}, nil, err
	}
	return notif, delivs, nil
}

type deviceQueryRow struct {
	ID                   string     `gorm:"column:id"`
	AccountID            string     `gorm:"column:account_id"`
	Name                 string     `gorm:"column:name"`
	Kind                 string     `gorm:"column:kind"`
	Version              *string    `gorm:"column:version"`
	LastSeenAt           *time.Time `gorm:"column:last_seen_at"`
	RevokedAt            *time.Time `gorm:"column:revoked_at"`
	EndpointKind         *string    `gorm:"column:endpoint_kind"`
	NotificationsEnabled *bool      `gorm:"column:notifications_enabled"`
}

type pushTokenQueryRow struct {
	ID                   string     `gorm:"column:id"`
	AccountID            string     `gorm:"column:account_id"`
	UserID               string     `gorm:"column:user_id"`
	DeviceID             *string    `gorm:"column:device_id"`
	Platform             string     `gorm:"column:platform"`
	Token                string     `gorm:"column:token"`
	EndpointKind         *string    `gorm:"column:endpoint_kind"`
	NotificationsEnabled *bool      `gorm:"column:notifications_enabled"`
	DeviceLabel          *string    `gorm:"column:device_label"`
	LastSeenAt           *time.Time `gorm:"column:last_seen_at"`
	DisabledAt           *time.Time `gorm:"column:disabled_at"`
}

// ListEndpoints returns all active devices and push endpoints in the caller's
// tenant account annotated with `endpoint_kind` and `eligible_for_notifications`.
// Headless `companion` devices are included in the list with
// `EligibleForNotifications: false` so callers and account fanout explicitly
// recognize and skip them.
func (s *SQLStore) ListEndpoints(ctx context.Context, userID string) ([]ports.NotificationEndpoint, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}

	// Load active devices for the account.
	var devRows []deviceQueryRow
	if err := s.db.WithContext(ctx).
		Table("devices").
		Where("account_id = ? AND revoked_at IS NULL", acctID).
		Order("id ASC").
		Find(&devRows).Error; err != nil {
		return nil, err
	}

	// Load active push tokens for the account (optionally filtered by userID).
	tokQ := s.db.WithContext(ctx).
		Table("push_tokens").
		Where("account_id = ? AND disabled_at IS NULL", acctID)
	if uid := strings.TrimSpace(userID); uid != "" {
		tokQ = tokQ.Where("user_id = ?", uid)
	}
	var tokRows []pushTokenQueryRow
	if err := tokQ.Order("id ASC").Find(&tokRows).Error; err != nil {
		return nil, err
	}

	tokensByDevice := make(map[string][]pushTokenQueryRow)
	var standaloneTokens []pushTokenQueryRow
	for _, tr := range tokRows {
		tr.ID = trimBPChar(tr.ID)
		tr.AccountID = trimBPChar(tr.AccountID)
		tr.UserID = trimBPChar(tr.UserID)
		tr.DeviceID = trimBPCharPtr(tr.DeviceID)
		if tr.DeviceID != nil && *tr.DeviceID != "" {
			tokensByDevice[*tr.DeviceID] = append(tokensByDevice[*tr.DeviceID], tr)
		} else {
			standaloneTokens = append(standaloneTokens, tr)
		}
	}

	endpoints := make([]ports.NotificationEndpoint, 0, len(devRows)+len(standaloneTokens))
	for _, dr := range devRows {
		dr.ID = trimBPChar(dr.ID)
		dr.AccountID = trimBPChar(dr.AccountID)
		linkedTokens := tokensByDevice[dr.ID]
		devEnabled := true
		if dr.NotificationsEnabled != nil {
			devEnabled = *dr.NotificationsEnabled
		}

		// Companion devices NEVER receive notifications even if a stale token exists.
		devKind := classifyEndpointKind(dr.Kind, dr.EndpointKind, nil, "")
		if devKind == ports.NotificationEndpointKindCompanion {
			ep := ports.NotificationEndpoint{
				AccountID:                acctID,
				DeviceID:                 dr.ID,
				DeviceName:               dr.Name,
				EndpointKind:             ports.NotificationEndpointKindCompanion,
				EligibleForNotifications: false,
				PushRegistered:           false,
				NotificationsEnabled:     false,
				LastSeenAt:               normTimePtr(dr.LastSeenAt),
			}
			if dr.Version != nil {
				ep.AppVersion = *dr.Version
			}
			endpoints = append(endpoints, ep)
			continue
		}

		if len(linkedTokens) > 0 {
			for _, tr := range linkedTokens {
				tokEnabled := devEnabled
				if tr.NotificationsEnabled != nil && !*tr.NotificationsEnabled {
					tokEnabled = false
				}
				kind := classifyEndpointKind(dr.Kind, dr.EndpointKind, tr.EndpointKind, tr.Platform)
				eligible := kind.IsHumanAttended() && tokEnabled && tr.DisabledAt == nil
				name := dr.Name
				if name == "" && tr.DeviceLabel != nil {
					name = *tr.DeviceLabel
				}
				lastSeen := normTimePtr(tr.LastSeenAt)
				if lastSeen == nil {
					lastSeen = normTimePtr(dr.LastSeenAt)
				}
				ep := ports.NotificationEndpoint{
					AccountID:                acctID,
					DeviceID:                 dr.ID,
					PushTokenID:              tr.ID,
					UserID:                   tr.UserID,
					DeviceName:               name,
					EndpointKind:             kind,
					EligibleForNotifications: eligible,
					PushRegistered:           tr.Token != "",
					PushPlatform:             ports.PushPlatform(tr.Platform),
					PushToken:                tr.Token,
					LastSeenAt:               lastSeen,
					NotificationsEnabled:     tokEnabled,
				}
				if dr.Version != nil {
					ep.AppVersion = *dr.Version
				}
				endpoints = append(endpoints, ep)
			}
			continue
		}

		// Human device without a registered push token (e.g., SSE-only desktop or filtered out by userID).
		if strings.TrimSpace(userID) != "" {
			// When filtering to a specific userID, only include non-companion devices
			// that have no push tokens if there are no linked tokens for other users.
			var otherCount int64
			_ = s.db.WithContext(ctx).
				Table("push_tokens").
				Where("account_id = ? AND device_id = ? AND disabled_at IS NULL AND user_id <> ?", acctID, dr.ID, strings.TrimSpace(userID)).
				Count(&otherCount).Error
			if otherCount > 0 {
				continue
			}
		}

		ep := ports.NotificationEndpoint{
			AccountID:                acctID,
			DeviceID:                 dr.ID,
			DeviceName:               dr.Name,
			EndpointKind:             devKind,
			EligibleForNotifications: devKind.IsHumanAttended() && devEnabled,
			PushRegistered:           false,
			PushPlatform:             devKind.PushPlatform(),
			LastSeenAt:               normTimePtr(dr.LastSeenAt),
			NotificationsEnabled:     devEnabled,
		}
		if dr.Version != nil {
			ep.AppVersion = *dr.Version
		}
		endpoints = append(endpoints, ep)
	}

	for _, tr := range standaloneTokens {
		tokEnabled := true
		if tr.NotificationsEnabled != nil {
			tokEnabled = *tr.NotificationsEnabled
		}
		kind := classifyEndpointKind("", nil, tr.EndpointKind, tr.Platform)
		name := ""
		if tr.DeviceLabel != nil {
			name = *tr.DeviceLabel
		}
		endpoints = append(endpoints, ports.NotificationEndpoint{
			AccountID:                acctID,
			PushTokenID:              tr.ID,
			UserID:                   tr.UserID,
			DeviceName:               name,
			EndpointKind:             kind,
			EligibleForNotifications: kind.IsHumanAttended() && tokEnabled && tr.DisabledAt == nil,
			PushRegistered:           tr.Token != "",
			PushPlatform:             ports.PushPlatform(tr.Platform),
			PushToken:                tr.Token,
			LastSeenAt:               normTimePtr(tr.LastSeenAt),
			NotificationsEnabled:     tokEnabled,
		})
	}

	return endpoints, nil
}

// ResolveDeviceEndpoint resolves a single device inside the active tenant
// account. Cross-tenant or nonexistent devices return ports.ErrNotFound.
func (s *SQLStore) ResolveDeviceEndpoint(ctx context.Context, deviceID string) (ports.NotificationEndpoint, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.NotificationEndpoint{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return ports.NotificationEndpoint{}, ports.ErrNotFound
	}

	var dr deviceQueryRow
	err = s.db.WithContext(ctx).
		Table("devices").
		Where("account_id = ? AND id = ? AND revoked_at IS NULL", acctID, deviceID).
		Take(&dr).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.NotificationEndpoint{}, ports.ErrNotFound
		}
		return ports.NotificationEndpoint{}, err
	}
	dr.ID = trimBPChar(dr.ID)
	dr.AccountID = trimBPChar(dr.AccountID)

	devEnabled := true
	if dr.NotificationsEnabled != nil {
		devEnabled = *dr.NotificationsEnabled
	}
	devKind := classifyEndpointKind(dr.Kind, dr.EndpointKind, nil, "")
	if devKind == ports.NotificationEndpointKindCompanion {
		ep := ports.NotificationEndpoint{
			AccountID:                acctID,
			DeviceID:                 dr.ID,
			DeviceName:               dr.Name,
			EndpointKind:             ports.NotificationEndpointKindCompanion,
			EligibleForNotifications: false,
			PushRegistered:           false,
			NotificationsEnabled:     false,
			LastSeenAt:               normTimePtr(dr.LastSeenAt),
		}
		if dr.Version != nil {
			ep.AppVersion = *dr.Version
		}
		return ep, nil
	}

	// Look up the winning active push token linked to this device, preferring
	// enabled tokens over newer disabled ones (`notifications_enabled DESC`).
	var tr pushTokenQueryRow
	tokErr := s.db.WithContext(ctx).
		Table("push_tokens").
		Where("account_id = ? AND device_id = ? AND disabled_at IS NULL", acctID, dr.ID).
		Order("notifications_enabled DESC, created_at DESC, id DESC").
		Take(&tr).Error
	if tokErr == nil {
		tr.ID = trimBPChar(tr.ID)
		tr.UserID = trimBPChar(tr.UserID)
		tokEnabled := devEnabled
		if tr.NotificationsEnabled != nil && !*tr.NotificationsEnabled {
			tokEnabled = false
		}
		kind := classifyEndpointKind(dr.Kind, dr.EndpointKind, tr.EndpointKind, tr.Platform)
		lastSeen := normTimePtr(tr.LastSeenAt)
		if lastSeen == nil {
			lastSeen = normTimePtr(dr.LastSeenAt)
		}
		ep := ports.NotificationEndpoint{
			AccountID:                acctID,
			DeviceID:                 dr.ID,
			PushTokenID:              tr.ID,
			UserID:                   tr.UserID,
			DeviceName:               dr.Name,
			EndpointKind:             kind,
			EligibleForNotifications: kind.IsHumanAttended() && tokEnabled,
			PushRegistered:           tr.Token != "",
			PushPlatform:             ports.PushPlatform(tr.Platform),
			PushToken:                tr.Token,
			LastSeenAt:               lastSeen,
			NotificationsEnabled:     tokEnabled,
		}
		if dr.Version != nil {
			ep.AppVersion = *dr.Version
		}
		return ep, nil
	}
	if !errors.Is(tokErr, gorm.ErrRecordNotFound) {
		return ports.NotificationEndpoint{}, tokErr
	}

	ep := ports.NotificationEndpoint{
		AccountID:                acctID,
		DeviceID:                 dr.ID,
		DeviceName:               dr.Name,
		EndpointKind:             devKind,
		EligibleForNotifications: devKind.IsHumanAttended() && devEnabled,
		PushRegistered:           false,
		PushPlatform:             devKind.PushPlatform(),
		LastSeenAt:               normTimePtr(dr.LastSeenAt),
		NotificationsEnabled:     devEnabled,
	}
	if dr.Version != nil {
		ep.AppVersion = *dr.Version
	}
	return ep, nil
}

// UserInAccount reports whether userID holds an active membership in the
// caller's tenant account. On SQLite databases without a `memberships` table
// (local single-account hugod), returns true because no cross-tenant user FK
// oracle exists.
func (s *SQLStore) UserInAccount(ctx context.Context, userID string) (bool, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return false, nil
	}

	if s.dialect == DialectSQLite {
		var tableCount int64
		if err := s.db.WithContext(ctx).
			Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", "memberships").
			Scan(&tableCount).Error; err != nil {
			return false, err
		}
		if tableCount == 0 {
			return true, nil
		}
	}

	var found int
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dialect == DialectPostgres {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acctID).Error; err != nil {
				return err
			}
		}
		return tx.Raw("SELECT 1 FROM memberships WHERE account_id = ? AND user_id = ? LIMIT 1", acctID, uid).
			Scan(&found).Error
	})
	if err != nil {
		return false, err
	}
	return found == 1, nil
}

// LookupNotificationAccount checks whether notification id exists in any
// account for cross-tenant refusal audit logging.
func (s *SQLStore) LookupNotificationAccount(ctx context.Context, id string) (string, bool, error) {
	var row struct {
		AccountID string `gorm:"column:account_id"`
	}
	err := s.db.WithContext(ctx).
		Table((Notification{}).TableName()).
		Select("account_id").
		Where("id = ?", id).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	return trimBPChar(row.AccountID), true, nil
}

// LookupDeviceAccount checks whether deviceID exists in any account for
// cross-tenant refusal audit logging.
func (s *SQLStore) LookupDeviceAccount(ctx context.Context, deviceID string) (string, bool, error) {
	var row struct {
		AccountID string `gorm:"column:account_id"`
	}
	err := s.db.WithContext(ctx).
		Table("devices").
		Select("account_id").
		Where("id = ?", deviceID).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	return trimBPChar(row.AccountID), true, nil
}
