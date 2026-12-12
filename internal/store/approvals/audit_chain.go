package approvals

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// GenesisHash is the 64-zero hex hash_prev value of the first audit_events
	// row for any account.
	GenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

	canonicalTimeFormat = "2006-01-02T15:04:05.000000Z"
	auditVerifyPageSize = 500
)

// ErrAuditChainBroken is returned by AuditChain.Verify when any audit row fails
// hash-prev linkage or canonical SHA-256 recomputation.
var ErrAuditChainBroken = errors.New("approvals: audit hash chain broken")

// ChainVerifyError describes the first broken link detected by AuditChain.Verify.
type ChainVerifyError struct {
	AccountID    string
	Index        int
	EventID      string
	Reason       string
	ExpectedHash string
	ActualHash   string
}

func (e *ChainVerifyError) Error() string {
	return fmt.Sprintf("%s: account=%s index=%d event_id=%s (%s)",
		ErrAuditChainBroken.Error(), e.AccountID, e.Index, e.EventID, e.Reason)
}

func (e *ChainVerifyError) Unwrap() error { return ErrAuditChainBroken }

type canonicalAuditRow struct {
	Version   int    `json:"v"`
	ID        string `json:"id"`
	AccountID string `json:"account_id"`
	At        string `json:"at"`
	Actor     string `json:"actor"`
	BotID     string `json:"bot_id"`
	RunID     string `json:"run_id"`
	Action    string `json:"action"`
	Kind      string `json:"kind"`
	Target    string `json:"target"`
	RuleID    string `json:"rule_id"`
	Outcome   string `json:"outcome"`
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// CanonicalAuditRow serializes the tamper-protected fields of ev into a
// deterministic, dialect-independent JSON byte slice. Timestamps are formatted
// in UTC at microsecond precision so Postgres timestamptz and SQLite DATETIME
// round-trip to the exact same byte sequence.
func CanonicalAuditRow(ev AuditEvent) []byte {
	payload := canonicalAuditRow{
		Version:   1,
		ID:        trimFixedID(ev.ID),
		AccountID: trimFixedID(ev.AccountID),
		At:        ev.At.UTC().Truncate(time.Microsecond).Format(canonicalTimeFormat),
		Actor:     ev.Actor,
		BotID:     trimFixedID(derefString(ev.BotID)),
		RunID:     trimFixedID(derefString(ev.RunID)),
		Action:    ev.Action,
		Kind:      derefString(ev.Kind),
		Target:    derefString(ev.Target),
		RuleID:    derefString(ev.RuleID),
		Outcome:   ev.Outcome,
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		// canonicalAuditRow contains only int and string fields; Marshal cannot fail.
		panic("approvals: encode canonical audit row: " + err.Error())
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

// ComputeAuditHash computes lowercase hex sha256(hash_prev || canonical_row).
func ComputeAuditHash(hashPrev string, ev AuditEvent) string {
	h := sha256.New()
	_, _ = h.Write([]byte(hashPrev))
	_, _ = h.Write(CanonicalAuditRow(ev))
	return hex.EncodeToString(h.Sum(nil))
}

// AuditChain provides transactional append-only hash-chained writes and full
// chain verification over `audit_events`.
type AuditChain struct {
	store *Store
}

// Append writes a single audit event inside one atomic transaction, serializing
// per-account writers so hash_prev links form a strict linear chain with no
// forks (including from an empty genesis table).
func (c *AuditChain) Append(ctx context.Context, ev AuditEvent) (AuditEvent, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return AuditEvent{}, err
	}
	if ev.AccountID != "" && trimFixedID(ev.AccountID) != acct {
		return AuditEvent{}, ports.ErrConflict
	}
	if strings.TrimSpace(ev.Actor) == "" || strings.TrimSpace(ev.Action) == "" || strings.TrimSpace(ev.Outcome) == "" {
		return AuditEvent{}, fmt.Errorf("%w: audit event requires actor, action, and outcome", ports.ErrInvalidInput)
	}
	if _, err := validateFixedID("bot_id", derefString(ev.BotID), false); err != nil {
		return AuditEvent{}, err
	}
	if _, err := validateFixedID("run_id", derefString(ev.RunID), false); err != nil {
		return AuditEvent{}, err
	}
	explicitID, err := validateFixedID("id", ev.ID, false)
	if err != nil {
		return AuditEvent{}, err
	}

	ev.AccountID = acct
	ev.BotID = trimFixedIDPtr(ev.BotID)
	ev.RunID = trimFixedIDPtr(ev.RunID)

	var persisted AuditEvent
	err = c.store.InTx(ctx, func(txCtx context.Context) error {
		tx := c.store.dbFromContext(txCtx)

		// Serialize concurrent writers for the same account across replicas on
		// Postgres (even on genesis insert when zero rows exist to lock).
		if c.store.dialect == DialectPostgres {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:audit_chain:"+acct).Error; err != nil {
				return fmt.Errorf("approvals: lock audit chain: %w", err)
			}
		}

		var tip struct {
			ID   string `gorm:"column:id"`
			Hash string `gorm:"column:hash"`
		}
		var (
			prevID   string
			hashPrev = GenesisHash
		)
		tipErr := tx.Table("audit_events").
			Select("id, hash").
			Where("account_id = ?", acct).
			Order("id DESC").
			Limit(1).
			Take(&tip).Error
		switch {
		case errors.Is(tipErr, gorm.ErrRecordNotFound):
			// Genesis row for this account.
		case tipErr != nil:
			return fmt.Errorf("approvals: read audit chain tip: %w", tipErr)
		default:
			prevID = trimFixedID(tip.ID)
			hashPrev = tip.Hash
		}

		at := ev.At
		if at.IsZero() {
			at = c.store.clock.Now()
		}
		at = at.UTC().Truncate(time.Microsecond)

		id := explicitID
		if id == "" {
			generated, genErr := NextMonotonicULID(at, prevID)
			if genErr != nil {
				return genErr
			}
			id = generated
		} else if prevID != "" && id <= prevID {
			return fmt.Errorf("%w: explicit audit event id %q must sort strictly after previous id %q", ports.ErrInvalidInput, id, prevID)
		}

		row := ev
		row.ID = id
		row.At = at
		row.HashPrev = hashPrev
		row.Hash = ComputeAuditHash(hashPrev, row)

		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("approvals: append audit event: %w", err)
		}
		persisted = row
		return nil
	})
	if err != nil {
		return AuditEvent{}, err
	}

	c.store.logEvent(ctx, slog.LevelInfo, acct, derefString(persisted.BotID), derefString(persisted.RunID), "audit_appended")
	return persisted, nil
}

// Verify walks every `audit_events` row for accountID in ascending ULID order
// and checks both hash_prev continuity (starting from GenesisHash) and
// canonical SHA-256 hash integrity. If ctx carries a different account ID,
// Verify refuses with ports.ErrNotFound to prevent cross-tenant probing.
func (c *AuditChain) Verify(ctx context.Context, accountID string) error {
	acct := strings.TrimSpace(accountID)
	if acct == "" {
		return ports.ErrMissingAccount
	}
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok && ctxAcct != acct {
		return ports.ErrNotFound
	}

	db := c.store.dbFromContext(ctx)
	expectedPrev := GenesisHash
	cursorID := ""
	index := 0

	for {
		q := db.Where("account_id = ?", acct)
		if cursorID != "" {
			q = q.Where("id > ?", cursorID)
		}
		var batch []AuditEvent
		if err := q.Order("id ASC").Limit(auditVerifyPageSize).Find(&batch).Error; err != nil {
			return fmt.Errorf("approvals: verify audit chain: %w", err)
		}
		if len(batch) == 0 {
			return nil
		}

		for _, row := range batch {
			row.normalize()
			if row.HashPrev != expectedPrev {
				return &ChainVerifyError{
					AccountID:    acct,
					Index:        index,
					EventID:      row.ID,
					Reason:       "hash_prev mismatch",
					ExpectedHash: expectedPrev,
					ActualHash:   row.HashPrev,
				}
			}
			wantHash := ComputeAuditHash(expectedPrev, row)
			if row.Hash != wantHash {
				return &ChainVerifyError{
					AccountID:    acct,
					Index:        index,
					EventID:      row.ID,
					Reason:       "hash mismatch",
					ExpectedHash: wantHash,
					ActualHash:   row.Hash,
				}
			}
			expectedPrev = row.Hash
			cursorID = row.ID
			index++
		}
		if len(batch) < auditVerifyPageSize {
			return nil
		}
	}
}
