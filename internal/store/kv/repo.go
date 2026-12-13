package kv

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// EntryKey uniquely addresses a KV entry within an account.
type EntryKey struct {
	Namespace string
	BotID     string
	TaskSlug  string
	Key       string
}

// PutInput carries all attributes required to create or update a KV entry.
type PutInput struct {
	EntryKey
	Value           []byte
	ValueType       string
	ExpectedVersion *int64
	Pinned          bool
	Provenance      string
	Tainted         bool
	Tags            []string
	TTLSeconds      *int
	UpdatedByKind   string
	UpdatedByID     string
	Now             *time.Time
}

// PutResult describes the outcome of a Put operation.
type PutResult struct {
	Entry   Entry
	Created bool
}

// ListFilter scopes and paginates KV entry listings.
type ListFilter struct {
	Namespace      string
	BotID          string
	TaskSlug       string
	Prefix         string
	Pinned         *bool
	IncludeExpired bool
	Cursor         string
	Limit          int
	Now            *time.Time
}

// ListPage returns one page of KV entries plus an opaque pagination cursor.
type ListPage struct {
	Items      []Entry
	NextCursor string
}

// SyncOutcome classifies the result of applying a remote KV sync entry.
type SyncOutcome string

const (
	SyncApplied   SyncOutcome = "applied"
	SyncUnchanged SyncOutcome = "unchanged"
	SyncConflict  SyncOutcome = "conflict"
)

// SyncApplyResult describes the outcome of merging a synced KV entry under LWW-by-version.
type SyncApplyResult struct {
	Outcome       SyncOutcome
	Winner        Entry
	LocalVersion  int64
	RemoteVersion int64
	Conflict      bool
	Mutated       bool
}

// Repo provides tenant-scoped CRUD, CAS, TTL filtering/sweeping, snapshot
// queries, and LWW sync operations over `kv_entries`.
type Repo struct {
	store *Store
}

// Get retrieves one KV entry for the account on ctx. Expired entries return
// ports.ErrNotFound unless includeExpired is true.
func (r *Repo) Get(ctx context.Context, key EntryKey, includeExpired bool, at *time.Time) (Entry, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Entry{}, err
	}
	if err := ValidateNamespaceKey(key.Namespace, key.BotID, key.TaskSlug, key.Key); err != nil {
		return Entry{}, err
	}
	now := r.resolveNow(at)

	var row Entry
	err = r.store.dbFor(ctx).
		Where(`"account_id" = ? AND "namespace" = ? AND "bot_id" = ? AND "task_slug" = ? AND "key" = ?`,
			accountID, key.Namespace, key.BotID, key.TaskSlug, key.Key).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Entry{}, ports.ErrNotFound
	}
	if err != nil {
		return Entry{}, err
	}
	normalizeEntryTimestamps(&row)
	if !includeExpired && row.IsExpired(now) {
		return Entry{}, ports.ErrNotFound
	}
	return row, nil
}

// Put atomically creates or replaces a KV entry with CAS version enforcement,
// encoded byte-size bounds, per-bot key limit enforcement, and TTL calculation.
func (r *Repo) Put(ctx context.Context, in PutInput) (PutResult, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return PutResult{}, err
	}
	if err := ValidateNamespaceKey(in.Namespace, in.BotID, in.TaskSlug, in.Key); err != nil {
		return PutResult{}, err
	}
	if !ValidValueType(in.ValueType) {
		return PutResult{}, fmt.Errorf("%w: unsupported value_type %q", ports.ErrInvalidInput, in.ValueType)
	}
	if len(in.Value) == 0 || !json.Valid(in.Value) {
		return PutResult{}, fmt.Errorf("%w: value must be valid JSON", ports.ErrInvalidInput)
	}
	if len(in.Value) > r.store.maxValueBytes {
		return PutResult{}, fmt.Errorf("%w: %d bytes exceeds limit of %d", ErrTooLarge, len(in.Value), r.store.maxValueBytes)
	}
	if len(in.Tags) > MaxTags {
		return PutResult{}, fmt.Errorf("%w: at most %d tags allowed", ports.ErrInvalidInput, MaxTags)
	}
	provenance := strings.TrimSpace(in.Provenance)
	if provenance == "" {
		provenance = ProvenanceBot
	}
	if !ValidProvenance(provenance) {
		return PutResult{}, fmt.Errorf("%w: unsupported provenance %q", ports.ErrInvalidInput, provenance)
	}
	actorKind := strings.TrimSpace(in.UpdatedByKind)
	if actorKind == "" {
		actorKind = ActorBot
	}
	if !ValidActorKind(actorKind) {
		return PutResult{}, fmt.Errorf("%w: unsupported updated_by_kind %q", ports.ErrInvalidInput, actorKind)
	}
	actorID := strings.TrimSpace(in.UpdatedByID)
	if actorID == "" {
		return PutResult{}, fmt.Errorf("%w: updated_by_id is required", ports.ErrInvalidInput)
	}

	var ttlPtr *int
	var expiresAt *time.Time
	now := r.resolveNow(in.Now)
	if in.TTLSeconds != nil {
		ttl := *in.TTLSeconds
		if ttl < MinTTLSeconds || ttl > MaxTTLSeconds {
			return PutResult{}, fmt.Errorf("%w: ttl_seconds must be between %d and %d", ports.ErrInvalidInput, MinTTLSeconds, MaxTTLSeconds)
		}
		ttlPtr = &ttl
		exp := normalizeTimestamp(now.Add(time.Duration(ttl) * time.Second))
		expiresAt = &exp
	}

	tags := normalizeTags(in.Tags)
	tagsRaw, err := json.Marshal(tags)
	if err != nil {
		return PutResult{}, err
	}

	if in.ExpectedVersion != nil && *in.ExpectedVersion < 0 {
		return PutResult{}, fmt.Errorf("%w: expected_version must be >= 0", ports.ErrInvalidInput)
	}

	var result PutResult
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		q := r.store.dbFor(txCtx)
		if r.store.dialect == DialectPostgres {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}

		var existing Entry
		findErr := q.
			Where(`"account_id" = ? AND "namespace" = ? AND "bot_id" = ? AND "task_slug" = ? AND "key" = ?`,
				accountID, in.Namespace, in.BotID, in.TaskSlug, in.Key).
			Take(&existing).Error
		exists := true
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			exists = false
		} else if findErr != nil {
			return findErr
		} else {
			normalizeEntryTimestamps(&existing)
		}

		liveExists := exists && !existing.IsExpired(now)

		if in.ExpectedVersion != nil {
			want := *in.ExpectedVersion
			if want == 0 {
				if liveExists {
					return &ConflictError{
						CurrentVersion: existing.Version,
						Message:        fmt.Sprintf("key already exists at version %d", existing.Version),
					}
				}
			} else {
				if !liveExists || existing.Version != want {
					cur := int64(0)
					if liveExists {
						cur = existing.Version
					}
					return &ConflictError{
						CurrentVersion: cur,
						Message:        fmt.Sprintf("expected version %d, current version is %d", want, cur),
					}
				}
			}
		}

		// Enforce per-bot key limit across bot + task namespaces when creating a new live key.
		if !liveExists && (in.Namespace == NamespaceBot || in.Namespace == NamespaceTask) {
			var count int64
			if err := r.store.dbFor(txCtx).Model(&Entry{}).
				Where(`"account_id" = ? AND "bot_id" = ? AND "namespace" IN (?, ?) AND ("expires_at" IS NULL OR "expires_at" > ?)`,
					accountID, in.BotID, NamespaceBot, NamespaceTask, now).
				Count(&count).Error; err != nil {
				return err
			}
			if int(count) >= r.store.maxKeysPerBot {
				return fmt.Errorf("%w: bot already has %d keys (limit %d)", ErrKeyLimitExceeded, count, r.store.maxKeysPerBot)
			}
		}

		nextVersion := int64(1)
		createdAt := now
		created := true
		if exists {
			nextVersion = existing.Version + 1
			if liveExists {
				createdAt = existing.CreatedAt
				created = false
			}
		}

		valCopy := make([]byte, len(in.Value))
		copy(valCopy, in.Value)

		row := Entry{
			AccountID:     accountID,
			Namespace:     in.Namespace,
			BotID:         in.BotID,
			TaskSlug:      in.TaskSlug,
			Key:           in.Key,
			Value:         JSON(valCopy),
			ValueType:     in.ValueType,
			Version:       nextVersion,
			Pinned:        in.Pinned,
			Provenance:    provenance,
			Tainted:       in.Tainted,
			Tags:          JSON(tagsRaw),
			SizeBytes:     len(valCopy),
			TTLSeconds:    ttlPtr,
			ExpiresAt:     expiresAt,
			UpdatedByKind: actorKind,
			UpdatedByID:   actorID,
			CreatedAt:     createdAt,
			UpdatedAt:     now,
		}

		if exists {
			if err := r.store.dbFor(txCtx).
				Model(&Entry{}).
				Where(`"account_id" = ? AND "namespace" = ? AND "bot_id" = ? AND "task_slug" = ? AND "key" = ?`,
					accountID, in.Namespace, in.BotID, in.TaskSlug, in.Key).
				Updates(map[string]any{
					"value":           row.Value,
					"value_type":      row.ValueType,
					"version":         row.Version,
					"pinned":          row.Pinned,
					"provenance":      row.Provenance,
					"tainted":         row.Tainted,
					"tags":            row.Tags,
					"size_bytes":      row.SizeBytes,
					"ttl_seconds":     row.TTLSeconds,
					"expires_at":      row.ExpiresAt,
					"updated_by_kind": row.UpdatedByKind,
					"updated_by_id":   row.UpdatedByID,
					"created_at":      row.CreatedAt,
					"updated_at":      row.UpdatedAt,
				}).Error; err != nil {
				return err
			}
		} else {
			if err := r.store.dbFor(txCtx).Create(&row).Error; err != nil {
				if isUniqueConstraintErr(err) {
					return &ConflictError{CurrentVersion: 1, Message: "concurrent key creation conflict"}
				}
				return err
			}
		}

		normalizeEntryTimestamps(&row)
		result = PutResult{Entry: row, Created: created}
		return nil
	})
	if err != nil {
		return PutResult{}, err
	}
	return result, nil
}

// Delete removes one KV entry for the account on ctx, enforcing optional CAS expectedVersion.
func (r *Repo) Delete(ctx context.Context, key EntryKey, expectedVersion *int64) (Entry, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Entry{}, err
	}
	if err := ValidateNamespaceKey(key.Namespace, key.BotID, key.TaskSlug, key.Key); err != nil {
		return Entry{}, err
	}
	if expectedVersion != nil && *expectedVersion <= 0 {
		return Entry{}, fmt.Errorf("%w: expected_version must be >= 1 for delete", ports.ErrInvalidInput)
	}

	var deleted Entry
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		q := r.store.dbFor(txCtx)
		if r.store.dialect == DialectPostgres {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		findErr := q.
			Where(`"account_id" = ? AND "namespace" = ? AND "bot_id" = ? AND "task_slug" = ? AND "key" = ?`,
				accountID, key.Namespace, key.BotID, key.TaskSlug, key.Key).
			Take(&deleted).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if findErr != nil {
			return findErr
		}
		normalizeEntryTimestamps(&deleted)
		if expectedVersion != nil && deleted.Version != *expectedVersion {
			return &ConflictError{
				CurrentVersion: deleted.Version,
				Message:        fmt.Sprintf("expected version %d, current version is %d", *expectedVersion, deleted.Version),
			}
		}
		return r.store.dbFor(txCtx).
			Where(`"account_id" = ? AND "namespace" = ? AND "bot_id" = ? AND "task_slug" = ? AND "key" = ?`,
				accountID, key.Namespace, key.BotID, key.TaskSlug, key.Key).
			Delete(&Entry{}).Error
	})
	if err != nil {
		return Entry{}, err
	}
	return deleted, nil
}

type listCursor struct {
	Namespace string `json:"ns"`
	BotID     string `json:"b"`
	TaskSlug  string `json:"t"`
	Key       string `json:"k"`
}

func encodeListCursor(c listCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeListCursor(raw string) (listCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return listCursor{}, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	var c listCursor
	if err := json.Unmarshal(b, &c); err != nil || c.Key == "" {
		return listCursor{}, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	return c, nil
}

// List returns paginated KV entries matching f for the account on ctx.
func (r *Repo) List(ctx context.Context, f ListFilter) (ListPage, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ListPage{}, err
	}
	now := r.resolveNow(f.Now)

	limit := f.Limit
	if limit <= 0 {
		limit = DefaultPageLimit
	}
	if limit > MaxPageLimit {
		limit = MaxPageLimit
	}

	q := r.store.dbFor(ctx).Model(&Entry{}).Where(`"account_id" = ?`, accountID)
	if f.Namespace != "" {
		switch f.Namespace {
		case NamespaceBot, NamespaceTask, NamespaceAccount:
			q = q.Where(`"namespace" = ?`, f.Namespace)
		default:
			return ListPage{}, fmt.Errorf("%w: unsupported namespace %q", ports.ErrInvalidInput, f.Namespace)
		}
	}
	if f.Namespace == NamespaceAccount {
		q = q.Where(`"bot_id" = '' AND "task_slug" = ''`)
	} else if f.BotID != "" {
		q = q.Where(`"bot_id" = ?`, f.BotID)
	}
	if f.Namespace == NamespaceTask {
		if !TaskSlugRegex.MatchString(f.TaskSlug) {
			return ListPage{}, fmt.Errorf("%w: task_slug is required for task namespace", ports.ErrInvalidInput)
		}
		q = q.Where(`"task_slug" = ?`, f.TaskSlug)
	} else if f.TaskSlug != "" {
		q = q.Where(`"task_slug" = ?`, f.TaskSlug)
	}
	if f.Prefix != "" {
		q = q.Where(`"key" LIKE ? ESCAPE '\'`, escapeLikePrefix(f.Prefix)+"%")
	}
	if f.Pinned != nil {
		q = q.Where(`"pinned" = ?`, *f.Pinned)
	}
	if !f.IncludeExpired {
		q = q.Where(`("expires_at" IS NULL OR "expires_at" > ?)`, now)
	}
	if strings.TrimSpace(f.Cursor) != "" {
		cur, err := decodeListCursor(f.Cursor)
		if err != nil {
			return ListPage{}, err
		}
		q = q.Where(
			`("namespace" > ?) OR ("namespace" = ? AND "bot_id" > ?) OR ("namespace" = ? AND "bot_id" = ? AND "task_slug" > ?) OR ("namespace" = ? AND "bot_id" = ? AND "task_slug" = ? AND "key" > ?)`,
			cur.Namespace,
			cur.Namespace, cur.BotID,
			cur.Namespace, cur.BotID, cur.TaskSlug,
			cur.Namespace, cur.BotID, cur.TaskSlug, cur.Key,
		)
	}

	var rows []Entry
	if err := q.
		Order(`"namespace" ASC, "bot_id" ASC, "task_slug" ASC, "key" ASC`).
		Limit(limit + 1).
		Find(&rows).Error; err != nil {
		return ListPage{}, err
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		nextCursor = encodeListCursor(listCursor{
			Namespace: last.Namespace,
			BotID:     last.BotID,
			TaskSlug:  last.TaskSlug,
			Key:       last.Key,
		})
	}
	for i := range rows {
		normalizeEntryTimestamps(&rows[i])
	}
	return ListPage{Items: rows, NextCursor: nextCursor}, nil
}

// ListPinnedForSnapshot returns all pinned, untainted, unexpired entries visible
// to (botID, taskSlug) across account, bot, and task namespaces in deterministic
// order (account -> bot -> task, then key ascending).
func (r *Repo) ListPinnedForSnapshot(ctx context.Context, botID, taskSlug string, at *time.Time) ([]Entry, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	now := r.resolveNow(at)

	q := r.store.dbFor(ctx).Model(&Entry{}).
		Where(`"account_id" = ? AND "pinned" = ? AND "tainted" = ? AND ("expires_at" IS NULL OR "expires_at" > ?)`,
			accountID, true, false, now)

	botID = strings.TrimSpace(botID)
	taskSlug = strings.TrimSpace(taskSlug)
	switch {
	case botID != "" && taskSlug != "":
		q = q.Where(
			`("namespace" = 'account' AND "bot_id" = '' AND "task_slug" = '') OR ("namespace" = 'bot' AND "bot_id" = ? AND "task_slug" = '') OR ("namespace" = 'task' AND "bot_id" = ? AND "task_slug" = ?)`,
			botID, botID, taskSlug,
		)
	case botID != "":
		q = q.Where(
			`("namespace" = 'account' AND "bot_id" = '' AND "task_slug" = '') OR ("namespace" = 'bot' AND "bot_id" = ? AND "task_slug" = '')`,
			botID,
		)
	default:
		q = q.Where(`"namespace" = 'account' AND "bot_id" = '' AND "task_slug" = ''`)
	}

	var rows []Entry
	if err := q.
		Order(`CASE "namespace" WHEN 'account' THEN 0 WHEN 'bot' THEN 1 ELSE 2 END ASC, "key" ASC`).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		normalizeEntryTimestamps(&rows[i])
	}
	return rows, nil
}

// SweepExpired deletes expired entries belonging to the account on ctx and
// returns the removed rows so callers can emit kv.changed(op=expired).
func (r *Repo) SweepExpired(ctx context.Context, at *time.Time, limit int) ([]Entry, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	now := r.resolveNow(at)
	if limit <= 0 {
		limit = 500
	}

	var swept []Entry
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		q := r.store.dbFor(txCtx).Model(&Entry{}).
			Where(`"account_id" = ? AND "expires_at" IS NOT NULL AND "expires_at" <= ?`, accountID, now).
			Order(`"expires_at" ASC, "key" ASC`).
			Limit(limit)
		if r.store.dialect == DialectPostgres {
			q = q.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		var candidates []Entry
		if err := q.Find(&candidates).Error; err != nil {
			return err
		}
		deleted := make([]Entry, 0, len(candidates))
		for i := range candidates {
			e := candidates[i]
			normalizeEntryTimestamps(&e)
			res := r.store.dbFor(txCtx).
				Where(`"account_id" = ? AND "namespace" = ? AND "bot_id" = ? AND "task_slug" = ? AND "key" = ? AND "version" = ? AND "expires_at" IS NOT NULL AND "expires_at" <= ?`,
					e.AccountID, e.Namespace, e.BotID, e.TaskSlug, e.Key, e.Version, now).
				Delete(&Entry{})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				deleted = append(deleted, e)
			}
		}
		swept = deleted
		return nil
	})
	if err != nil {
		return nil, err
	}
	return swept, nil
}

// ApplySyncEntry merges a remotely synced KV entry using LWW per version.
// Only `bot` and `task` namespaces may be synchronized bidirectionally; `account`
// entries may still be replicated cloud->bot when allowAccount is true.
func (r *Repo) ApplySyncEntry(ctx context.Context, incoming Entry, allowAccount bool) (SyncApplyResult, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return SyncApplyResult{}, err
	}
	if incoming.Namespace == NamespaceAccount && !allowAccount {
		return SyncApplyResult{}, fmt.Errorf("%w: account namespace is cloud-authoritative", ports.ErrInvalidInput)
	}
	if err := ValidateNamespaceKey(incoming.Namespace, incoming.BotID, incoming.TaskSlug, incoming.Key); err != nil {
		return SyncApplyResult{}, err
	}
	if !ValidValueType(incoming.ValueType) {
		return SyncApplyResult{}, fmt.Errorf("%w: unsupported value_type %q", ports.ErrInvalidInput, incoming.ValueType)
	}
	if len(incoming.Value) == 0 || !json.Valid(incoming.Value) {
		return SyncApplyResult{}, fmt.Errorf("%w: value must be valid JSON", ports.ErrInvalidInput)
	}
	if len(incoming.Value) > r.store.maxValueBytes {
		return SyncApplyResult{}, fmt.Errorf("%w: synced value exceeds limit", ErrTooLarge)
	}
	if incoming.Version <= 0 {
		return SyncApplyResult{}, fmt.Errorf("%w: synced version must be >= 1", ports.ErrInvalidInput)
	}

	incoming.AccountID = accountID
	incoming.SizeBytes = len(incoming.Value)
	if len(incoming.Tags) == 0 {
		incoming.Tags = JSON("[]")
	}
	normalizeEntryTimestamps(&incoming)

	var res SyncApplyResult
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		q := r.store.dbFor(txCtx)
		if r.store.dialect == DialectPostgres {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var existing Entry
		findErr := q.
			Where(`"account_id" = ? AND "namespace" = ? AND "bot_id" = ? AND "task_slug" = ? AND "key" = ?`,
				accountID, incoming.Namespace, incoming.BotID, incoming.TaskSlug, incoming.Key).
			Take(&existing).Error

		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if err := r.store.dbFor(txCtx).Create(&incoming).Error; err != nil {
				return err
			}
			res = SyncApplyResult{
				Outcome:       SyncApplied,
				Winner:        incoming,
				LocalVersion:  0,
				RemoteVersion: incoming.Version,
				Conflict:      false,
				Mutated:       true,
			}
			return nil
		}
		if findErr != nil {
			return findErr
		}
		normalizeEntryTimestamps(&existing)

		if incoming.Version > existing.Version {
			if err := r.updateExistingRow(txCtx, incoming); err != nil {
				return err
			}
			res = SyncApplyResult{
				Outcome:       SyncApplied,
				Winner:        incoming,
				LocalVersion:  existing.Version,
				RemoteVersion: incoming.Version,
				Conflict:      false,
				Mutated:       true,
			}
			return nil
		}

		if incoming.Version == existing.Version && jsonSemanticallyEqual(incoming.Value, existing.Value) && incoming.Pinned == existing.Pinned && incoming.Tainted == existing.Tainted {
			res = SyncApplyResult{
				Outcome:       SyncUnchanged,
				Winner:        existing,
				LocalVersion:  existing.Version,
				RemoteVersion: incoming.Version,
				Conflict:      false,
				Mutated:       false,
			}
			return nil
		}

		// Version conflict: incoming.Version < existing.Version OR equal version with divergent payload.
		// LWW tie-breaker on equal version: later UpdatedAt wins, with conflict flagged.
		if incoming.Version == existing.Version && incoming.UpdatedAt.After(existing.UpdatedAt) {
			if err := r.updateExistingRow(txCtx, incoming); err != nil {
				return err
			}
			res = SyncApplyResult{
				Outcome:       SyncConflict,
				Winner:        incoming,
				LocalVersion:  existing.Version,
				RemoteVersion: incoming.Version,
				Conflict:      true,
				Mutated:       true,
			}
			return nil
		}

		res = SyncApplyResult{
			Outcome:       SyncConflict,
			Winner:        existing,
			LocalVersion:  existing.Version,
			RemoteVersion: incoming.Version,
			Conflict:      true,
			Mutated:       false,
		}
		return nil
	})
	if err != nil {
		return SyncApplyResult{}, err
	}
	return res, nil
}

func (r *Repo) updateExistingRow(ctx context.Context, row Entry) error {
	return r.store.dbFor(ctx).
		Model(&Entry{}).
		Where(`"account_id" = ? AND "namespace" = ? AND "bot_id" = ? AND "task_slug" = ? AND "key" = ?`,
			row.AccountID, row.Namespace, row.BotID, row.TaskSlug, row.Key).
		Updates(map[string]any{
			"value":           row.Value,
			"value_type":      row.ValueType,
			"version":         row.Version,
			"pinned":          row.Pinned,
			"provenance":      row.Provenance,
			"tainted":         row.Tainted,
			"tags":            row.Tags,
			"size_bytes":      row.SizeBytes,
			"ttl_seconds":     row.TTLSeconds,
			"expires_at":      row.ExpiresAt,
			"updated_by_kind": row.UpdatedByKind,
			"updated_by_id":   row.UpdatedByID,
			"created_at":      row.CreatedAt,
			"updated_at":      row.UpdatedAt,
		}).Error
}

// BotExists checks whether botID exists and is non-deleted for the account on ctx.
func (r *Repo) BotExists(ctx context.Context, botID string) (bool, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return false, nil
	}
	var one int
	err = r.store.dbFor(ctx).
		Raw(`SELECT 1 FROM bots WHERE id = ? AND account_id = ? AND deleted_at IS NULL LIMIT 1`, botID, accountID).
		Scan(&one).Error
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return one == 1, nil
}

func (r *Repo) resolveNow(at *time.Time) time.Time {
	if at != nil && !at.IsZero() {
		return normalizeTimestamp(*at)
	}
	return r.store.nowUTC()
}

func normalizeEntryTimestamps(e *Entry) {
	if e == nil {
		return
	}
	e.CreatedAt = normalizeTimestamp(e.CreatedAt)
	e.UpdatedAt = normalizeTimestamp(e.UpdatedAt)
	if e.ExpiresAt != nil {
		t := normalizeTimestamp(*e.ExpiresAt)
		e.ExpiresAt = &t
	}
}

func normalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, raw := range tags {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func escapeLikePrefix(p string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(p)
}

func jsonSemanticallyEqual(a, b []byte) bool {
	va, okA := decodeStrictJSONValue(a)
	if !okA {
		return false
	}
	vb, okB := decodeStrictJSONValue(b)
	if !okB {
		return false
	}
	return jsonValueEqual(va, vb)
}

func decodeStrictJSONValue(raw []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, false
	}
	return v, true
}

func jsonValueEqual(a, b any) bool {
	switch av := a.(type) {
	case nil:
		return b == nil
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case json.Number:
		bv, ok := b.(json.Number)
		return ok && jsonNumberEqual(av, bv)
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !jsonValueEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, valA := range av {
			valB, exists := bv[k]
			if !exists || !jsonValueEqual(valA, valB) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

type canonicalDecimal struct {
	neg    bool
	digits string
	exp    *big.Int
}

// canonicalizeJSONNumber normalizes any RFC 8259 JSON number string into an
// exact canonical decimal representation (neg, digits, exp) in O(n) time and
// memory with no float64/big.Float precision loss or huge-exponent expansion.
func canonicalizeJSONNumber(s string) (canonicalDecimal, bool) {
	if s == "" {
		return canonicalDecimal{}, false
	}
	neg := false
	i := 0
	if s[0] == '-' {
		neg = true
		i = 1
	}
	mantissaStr := s[i:]
	if mantissaStr == "" {
		return canonicalDecimal{}, false
	}

	expVal := new(big.Int)
	if eIdx := strings.IndexAny(mantissaStr, "eE"); eIdx >= 0 {
		expPart := mantissaStr[eIdx+1:]
		mantissaStr = mantissaStr[:eIdx]
		if expPart == "" {
			return canonicalDecimal{}, false
		}
		j := 0
		if expPart[0] == '+' || expPart[0] == '-' {
			j = 1
		}
		if j >= len(expPart) {
			return canonicalDecimal{}, false
		}
		for ; j < len(expPart); j++ {
			if expPart[j] < '0' || expPart[j] > '9' {
				return canonicalDecimal{}, false
			}
		}
		if _, ok := expVal.SetString(expPart, 10); !ok {
			return canonicalDecimal{}, false
		}
	}

	intPart := mantissaStr
	fracPart := ""
	if dotIdx := strings.IndexByte(mantissaStr, '.'); dotIdx >= 0 {
		intPart = mantissaStr[:dotIdx]
		fracPart = mantissaStr[dotIdx+1:]
		if fracPart == "" || strings.IndexByte(fracPart, '.') >= 0 {
			return canonicalDecimal{}, false
		}
	}
	if intPart == "" {
		return canonicalDecimal{}, false
	}
	for k := 0; k < len(intPart); k++ {
		if intPart[k] < '0' || intPart[k] > '9' {
			return canonicalDecimal{}, false
		}
	}
	for k := 0; k < len(fracPart); k++ {
		if fracPart[k] < '0' || fracPart[k] > '9' {
			return canonicalDecimal{}, false
		}
	}

	combined := intPart + fracPart
	lead := 0
	for lead < len(combined) && combined[lead] == '0' {
		lead++
	}
	if lead == len(combined) {
		return canonicalDecimal{neg: false, digits: "0", exp: new(big.Int)}, true
	}
	trimmed := combined[lead:]
	trail := 0
	for trail < len(trimmed) && trimmed[len(trimmed)-1-trail] == '0' {
		trail++
	}
	digits := trimmed[:len(trimmed)-trail]

	// value = (-1)^neg * int(digits) * 10^(expVal - len(fracPart) + trail)
	adj := big.NewInt(int64(trail) - int64(len(fracPart)))
	expVal.Add(expVal, adj)
	return canonicalDecimal{neg: neg, digits: digits, exp: expVal}, true
}

func jsonNumberEqual(a, b json.Number) bool {
	sa, sb := string(a), string(b)
	if sa == sb {
		return true
	}
	ca, okA := canonicalizeJSONNumber(sa)
	cb, okB := canonicalizeJSONNumber(sb)
	if !okA || !okB {
		return false
	}
	return ca.neg == cb.neg && ca.digits == cb.digits && ca.exp.Cmp(cb.exp) == 0
}
