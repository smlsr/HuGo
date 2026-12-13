// Package park persists durable run checkpoints when a bot run enters
// waiting_approval or waiting_user, and resumes runs across hugod restarts
// using strictly their pinned ModelRefs, auth type, policy mode, and context
// (docs/spec/DESIGN.md §5, docs/spec/DOMAIN-FLOWS.md F1/F2).
package park

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// CheckpointState tracks the durability lifecycle of a persisted checkpoint row.
type CheckpointState string

const (
	// StateParked indicates the run is durably parked awaiting an approval or user answer.
	StateParked CheckpointState = "parked"
	// StateResuming indicates an answer has claimed the checkpoint and resumption is in flight.
	StateResuming CheckpointState = "resuming"
	// StateDone indicates the resumed run completed successfully.
	StateDone CheckpointState = "done"
	// StateFailed indicates the resumed run terminated with an error (for example pinned_model_unavailable).
	StateFailed CheckpointState = "failed"
	// StateCancelled indicates the parked or resumed run was cancelled.
	StateCancelled CheckpointState = "cancelled"
	// StateInterrupted indicates lease fencing was lost before the run completed.
	StateInterrupted CheckpointState = "interrupted"
)

// WaitKind identifies the human-in-the-loop card or prompt that parked a run.
const (
	WaitKindApproval = "approval"
	WaitKindAskUser  = "ask_user"
	WaitKindSecret   = "request_secret"
	WaitKindSignIn   = "request_sign_in"
	WaitKindTransfer = "transfer"
)

// StatusTransferring marks a run checkpoint parked specifically for voluntary
// host <-> companion transfer (CR-018, D-080).
const StatusTransferring loop.RunStatus = "transferring"

// Checkpoint is the JSON-serializable state persisted when a run enters
// waiting_approval or waiting_user. It NEVER stores raw secret values.
type Checkpoint struct {
	RunID          string            `json:"run_id"`
	AccountID      string            `json:"account_id"`
	BotID          string            `json:"bot_id"`
	ConversationID string            `json:"conversation_id"`
	ParentRunID    string            `json:"parent_run_id,omitempty"`
	Origin         string            `json:"origin"`
	PolicyMode     ports.PolicyMode  `json:"policy_mode"`
	Fence          *int64            `json:"fence,omitempty"`
	Status         loop.RunStatus    `json:"status"`
	State          CheckpointState   `json:"state"`
	WaitID         string            `json:"wait_id"`
	WaitKind       string            `json:"wait_kind"`
	WaitMetadata   map[string]string `json:"wait_metadata,omitempty"`

	Context          contextasm.Snapshot   `json:"context"`
	PendingCall      ports.ToolCall        `json:"pending_call"`
	PendingCallIndex int                   `json:"pending_call_index"`
	PendingDecision  *ports.PolicyDecision `json:"pending_decision,omitempty"`
	PendingSummary   string                `json:"pending_summary,omitempty"`
	RemainingCalls   []ports.ToolCall      `json:"remaining_calls,omitempty"`

	PinnedModels     registry.ModelRoles          `json:"pinned_models"`
	AuthType         string                       `json:"auth_type"`
	RoleAuthTypes    map[registry.RoleName]string `json:"role_auth_types,omitempty"`
	PromptPackSHA    string                       `json:"prompt_pack_sha,omitempty"`
	TransferEnvelope string                       `json:"transfer_envelope,omitempty"`

	Step          int              `json:"step"`
	StepsExecuted int              `json:"steps_executed"`
	MaxSteps      int              `json:"max_steps"`
	Usage         ports.TokenUsage `json:"usage"`
	StartedAt     time.Time        `json:"started_at"`
	ParkedAt      time.Time        `json:"parked_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
}

// ListFilter scopes ListParked queries within the caller's tenant account.
type ListFilter struct {
	BotID          string
	ConversationID string
	Status         loop.RunStatus
}

// Store persists and atomically claims parked run checkpoints.
type Store interface {
	Save(ctx context.Context, cp Checkpoint) error
	Get(ctx context.Context, runID string) (Checkpoint, error)
	GetByWaitID(ctx context.Context, waitID string) (Checkpoint, error)
	ListParked(ctx context.Context, filter ListFilter) ([]Checkpoint, error)
	ClaimForResume(ctx context.Context, runID, waitID, idempotencyKey string) (Checkpoint, *Result, error)
	Repark(ctx context.Context, answeredWaitID, idempotencyKey string, cp Checkpoint, stepResult *Result) error
	Complete(ctx context.Context, runID, answeredWaitID, idempotencyKey string, finalStatus loop.RunStatus, result *Result) error
	CloseTransferred(ctx context.Context, runID, targetDeviceID string, toFence int64) (Checkpoint, bool, error)
	Cancel(ctx context.Context, runID string) (Checkpoint, error)
	Delete(ctx context.Context, runID string) error
}

// SQLiteStore implements Store over hugod's local SQLite database so parked runs
// survive full daemon restarts.
type SQLiteStore struct {
	db      *sql.DB
	clock   ports.Clock
	writeMu sync.Mutex
}

var _ Store = (*SQLiteStore)(nil)

// NewSQLiteStore creates a SQLiteStore over db and idempotently ensures its schema.
func NewSQLiteStore(ctx context.Context, db *sql.DB, clk ports.Clock) (*SQLiteStore, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: sqlite db is required", ports.ErrInvalidInput)
	}
	if clk == nil {
		clk = realClock{}
	}
	s := &SQLiteStore{
		db:    db,
		clock: clk,
	}
	if err := s.EnsureSchema(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// EnsureSchema idempotently creates the checkpoint persistence tables and indexes.
func (s *SQLiteStore) EnsureSchema(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("%w: sqlite store is nil", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS run_checkpoints (
			run_id          TEXT PRIMARY KEY,
			account_id      TEXT NOT NULL,
			bot_id          TEXT NOT NULL,
			conversation_id TEXT NOT NULL,
			status          TEXT NOT NULL,
			state           TEXT NOT NULL,
			wait_id         TEXT NOT NULL,
			wait_kind       TEXT NOT NULL,
			payload_json    TEXT NOT NULL,
			resume_key      TEXT NOT NULL DEFAULT '',
			result_json     TEXT NOT NULL DEFAULT '',
			parked_at       TEXT NOT NULL,
			updated_at      TEXT NOT NULL
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_run_checkpoints_account_wait ON run_checkpoints (account_id, wait_id)`,
		`CREATE INDEX IF NOT EXISTS idx_run_checkpoints_account_state ON run_checkpoints (account_id, state, parked_at)`,
		`CREATE INDEX IF NOT EXISTS idx_run_checkpoints_account_conv ON run_checkpoints (account_id, conversation_id, state)`,
		`CREATE TABLE IF NOT EXISTS run_checkpoint_waits (
			account_id   TEXT NOT NULL,
			wait_id      TEXT NOT NULL,
			run_id       TEXT NOT NULL,
			resume_key   TEXT NOT NULL DEFAULT '',
			result_json  TEXT NOT NULL DEFAULT '',
			completed_at TEXT NOT NULL,
			PRIMARY KEY (account_id, wait_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_run_checkpoint_waits_run_key ON run_checkpoint_waits (account_id, run_id, resume_key)`,
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("park: ensure schema: %w", err)
		}
	}
	return nil
}

// Save durably persists a parked checkpoint scoped to the caller's tenant account.
func (s *SQLiteStore) Save(ctx context.Context, cp Checkpoint) error {
	acct, err := resolveAccountID(ctx, cp.AccountID)
	if err != nil {
		return err
	}
	norm, err := normalizeAndValidateCheckpoint(cp, acct, s.clock.Now().UTC())
	if err != nil {
		return err
	}
	norm.State = StateParked
	payload, err := json.Marshal(norm)
	if err != nil {
		return fmt.Errorf("park: marshal checkpoint: %w", err)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("park: begin save tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Reject cross-tenant run_id collision without leaking the other tenant's checkpoint.
	var existingAcct string
	checkErr := tx.QueryRowContext(ctx, `SELECT account_id FROM run_checkpoints WHERE run_id = ?1`, norm.RunID).Scan(&existingAcct)
	if checkErr != nil && !errors.Is(checkErr, sql.ErrNoRows) {
		return fmt.Errorf("park: check run_id ownership: %w", checkErr)
	}
	if checkErr == nil && existingAcct != acct {
		return ports.ErrConflict
	}

	// Reject colliding wait_id on another run or an already-completed wait within this account.
	var existingWaitRun string
	waitErr := tx.QueryRowContext(ctx, `SELECT run_id FROM run_checkpoints WHERE account_id = ?1 AND wait_id = ?2`, acct, norm.WaitID).Scan(&existingWaitRun)
	if waitErr != nil && !errors.Is(waitErr, sql.ErrNoRows) {
		return fmt.Errorf("park: check wait_id uniqueness: %w", waitErr)
	}
	if waitErr == nil && existingWaitRun != norm.RunID {
		return fmt.Errorf("%w: wait_id %q already in use", ports.ErrConflict, norm.WaitID)
	}

	var histWaitRun string
	histErr := tx.QueryRowContext(ctx, `SELECT run_id FROM run_checkpoint_waits WHERE account_id = ?1 AND wait_id = ?2`, acct, norm.WaitID).Scan(&histWaitRun)
	if histErr != nil && !errors.Is(histErr, sql.ErrNoRows) {
		return fmt.Errorf("park: check historical wait_id: %w", histErr)
	}
	if histErr == nil {
		return fmt.Errorf("%w: wait_id %q already answered", ports.ErrConflict, norm.WaitID)
	}

	parkedAtStr := norm.ParkedAt.UTC().Format(time.RFC3339Nano)
	updatedAtStr := norm.UpdatedAt.UTC().Format(time.RFC3339Nano)
	res, err := tx.ExecContext(ctx, `
		INSERT INTO run_checkpoints (
			run_id, account_id, bot_id, conversation_id, status, state,
			wait_id, wait_kind, payload_json, resume_key, result_json,
			parked_at, updated_at
		) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, '', '', ?10, ?11)
		ON CONFLICT(run_id) DO UPDATE SET
			bot_id = excluded.bot_id,
			conversation_id = excluded.conversation_id,
			status = excluded.status,
			state = excluded.state,
			wait_id = excluded.wait_id,
			wait_kind = excluded.wait_kind,
			payload_json = excluded.payload_json,
			resume_key = '',
			result_json = '',
			parked_at = excluded.parked_at,
			updated_at = excluded.updated_at
		WHERE run_checkpoints.account_id = excluded.account_id
	`, norm.RunID, acct, norm.BotID, norm.ConversationID, string(norm.Status), string(norm.State),
		norm.WaitID, norm.WaitKind, string(payload), parkedAtStr, updatedAtStr)
	if err != nil {
		return fmt.Errorf("park: save checkpoint: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrConflict
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("park: commit save tx: %w", err)
	}
	return nil
}

// Get loads the checkpoint for runID within the caller's tenant account.
// Returns ports.ErrNotFound if runID does not exist or belongs to another tenant.
func (s *SQLiteStore) Get(ctx context.Context, runID string) (Checkpoint, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return Checkpoint{}, err
	}
	trimmed := strings.TrimSpace(runID)
	if trimmed == "" {
		return Checkpoint{}, fmt.Errorf("%w: run_id is required", ports.ErrInvalidInput)
	}
	return s.getOne(ctx, `
		SELECT state, status, payload_json, updated_at
		FROM run_checkpoints
		WHERE run_id = ?1 AND account_id = ?2
	`, trimmed, acct)
}

// GetByWaitID loads the checkpoint currently waiting on waitID within the caller's tenant account.
// Returns ports.ErrNotFound if waitID does not exist or belongs to another tenant.
func (s *SQLiteStore) GetByWaitID(ctx context.Context, waitID string) (Checkpoint, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return Checkpoint{}, err
	}
	trimmed := strings.TrimSpace(waitID)
	if trimmed == "" {
		return Checkpoint{}, fmt.Errorf("%w: wait_id is required", ports.ErrInvalidInput)
	}
	return s.getOne(ctx, `
		SELECT state, status, payload_json, updated_at
		FROM run_checkpoints
		WHERE wait_id = ?1 AND account_id = ?2
	`, trimmed, acct)
}

func (s *SQLiteStore) getOne(ctx context.Context, query string, arg1, acct string) (Checkpoint, error) {
	var (
		stateStr   string
		statusStr  string
		payloadStr string
		updatedStr string
	)
	err := s.db.QueryRowContext(ctx, query, arg1, acct).Scan(&stateStr, &statusStr, &payloadStr, &updatedStr)
	if errors.Is(err, sql.ErrNoRows) {
		return Checkpoint{}, ports.ErrNotFound
	}
	if err != nil {
		return Checkpoint{}, fmt.Errorf("park: load checkpoint: %w", err)
	}
	return decodeCheckpointRow(stateStr, statusStr, payloadStr, updatedStr)
}

// ListParked returns all currently parked checkpoints for the caller's tenant account,
// ordered deterministically by parked_at ascending then run_id ascending.
func (s *SQLiteStore) ListParked(ctx context.Context, filter ListFilter) ([]Checkpoint, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	botFilter := strings.TrimSpace(filter.BotID)
	convFilter := strings.TrimSpace(filter.ConversationID)
	statusFilter := strings.TrimSpace(string(filter.Status))

	rows, err := s.db.QueryContext(ctx, `
		SELECT state, status, payload_json, updated_at
		FROM run_checkpoints
		WHERE account_id = ?1
		  AND state = ?2
		  AND (?3 = '' OR bot_id = ?3)
		  AND (?4 = '' OR conversation_id = ?4)
		  AND (?5 = '' OR status = ?5)
		ORDER BY parked_at ASC, run_id ASC
	`, acct, string(StateParked), botFilter, convFilter, statusFilter)
	if err != nil {
		return nil, fmt.Errorf("park: list parked checkpoints: %w", err)
	}
	defer rows.Close()

	var out []Checkpoint
	for rows.Next() {
		var stateStr, statusStr, payloadStr, updatedStr string
		if err := rows.Scan(&stateStr, &statusStr, &payloadStr, &updatedStr); err != nil {
			return nil, fmt.Errorf("park: scan parked checkpoint: %w", err)
		}
		cp, err := decodeCheckpointRow(stateStr, statusStr, payloadStr, updatedStr)
		if err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("park: iterate parked checkpoints: %w", err)
	}
	return out, nil
}

// ClaimForResume atomically transitions a parked checkpoint to StateResuming.
// When idempotencyKey matches a previously completed resume for the same wait or run,
// ClaimForResume returns the cached Result without claiming the checkpoint again.
func (s *SQLiteStore) ClaimForResume(ctx context.Context, runID, waitID, idempotencyKey string) (Checkpoint, *Result, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return Checkpoint{}, nil, err
	}
	trimmedRun := strings.TrimSpace(runID)
	trimmedWait := strings.TrimSpace(waitID)
	idemKey := strings.TrimSpace(idempotencyKey)
	if trimmedRun == "" && trimmedWait == "" {
		return Checkpoint{}, nil, fmt.Errorf("%w: run_id or wait_id is required", ports.ErrInvalidInput)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Checkpoint{}, nil, fmt.Errorf("park: begin claim tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Check historical answered waits first so retries of an earlier wait_id on a run
	// that later re-parked on a second wait_id return the exact idempotent result.
	if trimmedWait != "" {
		var histRunID, histKey, histResJSON string
		histErr := tx.QueryRowContext(ctx, `
			SELECT run_id, resume_key, result_json
			FROM run_checkpoint_waits
			WHERE account_id = ?1 AND wait_id = ?2
		`, acct, trimmedWait).Scan(&histRunID, &histKey, &histResJSON)
		if histErr != nil && !errors.Is(histErr, sql.ErrNoRows) {
			return Checkpoint{}, nil, fmt.Errorf("park: check answered wait: %w", histErr)
		}
		if histErr == nil {
			if trimmedRun != "" && histRunID != trimmedRun {
				return Checkpoint{}, nil, ports.ErrNotFound
			}
			if idemKey != "" && histKey == idemKey && histResJSON != "" {
				var cached Result
				if err := json.Unmarshal([]byte(histResJSON), &cached); err != nil {
					return Checkpoint{}, nil, fmt.Errorf("park: decode cached wait result: %w", err)
				}
				return Checkpoint{RunID: histRunID, AccountID: acct, WaitID: trimmedWait}, &cached, nil
			}
			return Checkpoint{}, nil, fmt.Errorf("%w: wait %q already answered", ErrAlreadyResumed, trimmedWait)
		}
	} else if trimmedRun != "" && idemKey != "" {
		// Also guard RunID-only idempotent retries when the run re-parked on a newer wait_id.
		var histWaitID, histResJSON string
		histErr := tx.QueryRowContext(ctx, `
			SELECT wait_id, result_json
			FROM run_checkpoint_waits
			WHERE account_id = ?1 AND run_id = ?2 AND resume_key = ?3
			LIMIT 1
		`, acct, trimmedRun, idemKey).Scan(&histWaitID, &histResJSON)
		if histErr != nil && !errors.Is(histErr, sql.ErrNoRows) {
			return Checkpoint{}, nil, fmt.Errorf("park: check answered run idempotency key: %w", histErr)
		}
		if histErr == nil && histResJSON != "" {
			var cached Result
			if err := json.Unmarshal([]byte(histResJSON), &cached); err != nil {
				return Checkpoint{}, nil, fmt.Errorf("park: decode cached run result: %w", err)
			}
			return Checkpoint{RunID: trimmedRun, AccountID: acct, WaitID: histWaitID}, &cached, nil
		}
	}

	var (
		rowRunID   string
		rowWaitID  string
		stateStr   string
		statusStr  string
		payloadStr string
		resumeKey  string
		resultJSON string
		updatedStr string
	)
	var rowErr error
	if trimmedRun != "" {
		rowErr = tx.QueryRowContext(ctx, `
			SELECT run_id, wait_id, state, status, payload_json, resume_key, result_json, updated_at
			FROM run_checkpoints
			WHERE run_id = ?1 AND account_id = ?2
		`, trimmedRun, acct).Scan(&rowRunID, &rowWaitID, &stateStr, &statusStr, &payloadStr, &resumeKey, &resultJSON, &updatedStr)
	} else {
		rowErr = tx.QueryRowContext(ctx, `
			SELECT run_id, wait_id, state, status, payload_json, resume_key, result_json, updated_at
			FROM run_checkpoints
			WHERE wait_id = ?1 AND account_id = ?2
		`, trimmedWait, acct).Scan(&rowRunID, &rowWaitID, &stateStr, &statusStr, &payloadStr, &resumeKey, &resultJSON, &updatedStr)
	}
	if errors.Is(rowErr, sql.ErrNoRows) {
		return Checkpoint{}, nil, ports.ErrNotFound
	}
	if rowErr != nil {
		return Checkpoint{}, nil, fmt.Errorf("park: query checkpoint for claim: %w", rowErr)
	}

	if trimmedWait != "" && rowWaitID != trimmedWait {
		return Checkpoint{}, nil, ports.ErrNotFound
	}

	cp, err := decodeCheckpointRow(stateStr, statusStr, payloadStr, updatedStr)
	if err != nil {
		return Checkpoint{}, nil, err
	}

	if cp.State != StateParked {
		if cp.State != StateResuming && idemKey != "" && resumeKey == idemKey && resultJSON != "" {
			var cached Result
			if err := json.Unmarshal([]byte(resultJSON), &cached); err != nil {
				return Checkpoint{}, nil, fmt.Errorf("park: decode cached result: %w", err)
			}
			return cp, &cached, nil
		}
		return Checkpoint{}, nil, fmt.Errorf("%w: run %q is in state %q", ErrAlreadyResumed, cp.RunID, cp.State)
	}

	now := s.clock.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	res, err := tx.ExecContext(ctx, `
		UPDATE run_checkpoints
		SET state = ?1, resume_key = ?2, updated_at = ?3
		WHERE run_id = ?4 AND account_id = ?5 AND state = ?6
	`, string(StateResuming), idemKey, nowStr, cp.RunID, acct, string(StateParked))
	if err != nil {
		return Checkpoint{}, nil, fmt.Errorf("park: claim checkpoint: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Checkpoint{}, nil, fmt.Errorf("%w: run %q already claimed", ErrAlreadyResumed, cp.RunID)
	}
	if err := tx.Commit(); err != nil {
		return Checkpoint{}, nil, fmt.Errorf("park: commit claim tx: %w", err)
	}

	cp.State = StateResuming
	cp.UpdatedAt = now
	return cp, nil, nil
}

// Repark atomically transitions a claimed (resuming) checkpoint back into StateParked
// on a new wait_id while recording the completed previous wait_id for idempotent retries.
func (s *SQLiteStore) Repark(ctx context.Context, answeredWaitID, idempotencyKey string, cp Checkpoint, stepResult *Result) error {
	acct, err := resolveAccountID(ctx, cp.AccountID)
	if err != nil {
		return err
	}
	now := s.clock.Now().UTC()
	norm, err := normalizeAndValidateCheckpoint(cp, acct, now)
	if err != nil {
		return err
	}
	norm.State = StateParked
	payload, err := json.Marshal(norm)
	if err != nil {
		return fmt.Errorf("park: marshal repark checkpoint: %w", err)
	}

	var resultJSON string
	if stepResult != nil {
		b, err := json.Marshal(sanitizeResultForCache(stepResult))
		if err != nil {
			return fmt.Errorf("park: marshal repark result: %w", err)
		}
		resultJSON = string(b)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("park: begin repark tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if strings.TrimSpace(answeredWaitID) != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO run_checkpoint_waits (account_id, wait_id, run_id, resume_key, result_json, completed_at)
			VALUES (?1, ?2, ?3, ?4, ?5, ?6)
			ON CONFLICT(account_id, wait_id) DO UPDATE SET
				resume_key = excluded.resume_key,
				result_json = excluded.result_json,
				completed_at = excluded.completed_at
		`, acct, strings.TrimSpace(answeredWaitID), norm.RunID, strings.TrimSpace(idempotencyKey), resultJSON, now.Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("park: record answered wait on repark: %w", err)
		}
	}

	// Ensure new wait_id does not collide with another run or an already-answered wait.
	var conflictRun string
	if waitErr := tx.QueryRowContext(ctx, `SELECT run_id FROM run_checkpoints WHERE account_id = ?1 AND wait_id = ?2`, acct, norm.WaitID).Scan(&conflictRun); waitErr == nil && conflictRun != norm.RunID {
		return fmt.Errorf("%w: wait_id %q already in use", ports.ErrConflict, norm.WaitID)
	} else if waitErr != nil && !errors.Is(waitErr, sql.ErrNoRows) {
		return fmt.Errorf("park: check repark wait_id: %w", waitErr)
	}
	var histConflict string
	if histErr := tx.QueryRowContext(ctx, `SELECT run_id FROM run_checkpoint_waits WHERE account_id = ?1 AND wait_id = ?2`, acct, norm.WaitID).Scan(&histConflict); histErr == nil {
		return fmt.Errorf("%w: wait_id %q already answered", ports.ErrConflict, norm.WaitID)
	} else if histErr != nil && !errors.Is(histErr, sql.ErrNoRows) {
		return fmt.Errorf("park: check repark historical wait_id: %w", histErr)
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE run_checkpoints
		SET status = ?1,
			state = ?2,
			wait_id = ?3,
			wait_kind = ?4,
			payload_json = ?5,
			resume_key = '',
			result_json = '',
			parked_at = ?6,
			updated_at = ?7
		WHERE run_id = ?8 AND account_id = ?9 AND state = ?10
	`, string(norm.Status), string(StateParked), norm.WaitID, norm.WaitKind, string(payload),
		norm.ParkedAt.UTC().Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
		norm.RunID, acct, string(StateResuming))
	if err != nil {
		return fmt.Errorf("park: update checkpoint on repark: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("%w: checkpoint %q is not resuming", ports.ErrConflict, norm.RunID)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("park: commit repark tx: %w", err)
	}
	return nil
}

// Complete marks a checkpoint as terminal and caches its sanitized Result for idempotent retries.
func (s *SQLiteStore) Complete(ctx context.Context, runID, answeredWaitID, idempotencyKey string, finalStatus loop.RunStatus, result *Result) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	trimmedRun := strings.TrimSpace(runID)
	if trimmedRun == "" {
		return fmt.Errorf("%w: run_id is required", ports.ErrInvalidInput)
	}
	finalState := stateForTerminalStatus(finalStatus)

	var resultJSON string
	if result != nil {
		b, err := json.Marshal(sanitizeResultForCache(result))
		if err != nil {
			return fmt.Errorf("park: marshal result: %w", err)
		}
		resultJSON = string(b)
	}

	now := s.clock.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("park: begin complete tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if strings.TrimSpace(answeredWaitID) != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO run_checkpoint_waits (account_id, wait_id, run_id, resume_key, result_json, completed_at)
			VALUES (?1, ?2, ?3, ?4, ?5, ?6)
			ON CONFLICT(account_id, wait_id) DO UPDATE SET
				resume_key = excluded.resume_key,
				result_json = excluded.result_json,
				completed_at = excluded.completed_at
		`, acct, strings.TrimSpace(answeredWaitID), trimmedRun, strings.TrimSpace(idempotencyKey), resultJSON, nowStr); err != nil {
			return fmt.Errorf("park: record answered wait on complete: %w", err)
		}
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE run_checkpoints
		SET state = ?1, status = ?2, resume_key = ?3, result_json = ?4, updated_at = ?5
		WHERE run_id = ?6 AND account_id = ?7
	`, string(finalState), string(finalStatus), strings.TrimSpace(idempotencyKey), resultJSON, nowStr, trimmedRun, acct)
	if err != nil {
		return fmt.Errorf("park: complete checkpoint: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("park: commit complete tx: %w", err)
	}
	return nil
}

// CloseTransferred atomically transitions a non-terminal checkpoint whose fence
// is nil or strictly less than toFence into StateInterrupted (`StatusInterrupted`)
// and caches a sanitized "transferred" Result. Returns (cp, true, nil) only when
// the row actually transitioned; returns (cp, false, nil) when the checkpoint is
// absent, already terminal, or already holds a fence >= toFence.
func (s *SQLiteStore) CloseTransferred(ctx context.Context, runID, targetDeviceID string, toFence int64) (Checkpoint, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return Checkpoint{}, false, err
	}
	trimmedRun := strings.TrimSpace(runID)
	if trimmedRun == "" {
		return Checkpoint{}, false, fmt.Errorf("%w: run_id is required", ports.ErrInvalidInput)
	}
	if toFence <= 0 {
		return Checkpoint{}, false, fmt.Errorf("%w: target fence %d must be positive", ports.ErrInvalidInput, toFence)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Checkpoint{}, false, fmt.Errorf("park: begin close transferred tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var stateStr, statusStr, payloadStr, updatedStr string
	err = tx.QueryRowContext(ctx, `
		SELECT state, status, payload_json, updated_at
		FROM run_checkpoints
		WHERE run_id = ?1 AND account_id = ?2
	`, trimmedRun, acct).Scan(&stateStr, &statusStr, &payloadStr, &updatedStr)
	if errors.Is(err, sql.ErrNoRows) {
		return Checkpoint{}, false, nil
	}
	if err != nil {
		return Checkpoint{}, false, fmt.Errorf("park: load checkpoint for close transferred: %w", err)
	}

	cp, err := decodeCheckpointRow(stateStr, statusStr, payloadStr, updatedStr)
	if err != nil {
		return Checkpoint{}, false, err
	}
	if isTerminalCheckpointState(cp.State) {
		return cp, false, nil
	}
	if cp.Fence != nil && *cp.Fence >= toFence {
		return cp, false, nil
	}

	resObj := &Result{
		RunID:     cp.RunID,
		Status:    loop.StatusInterrupted,
		Steps:     cp.StepsExecuted,
		Usage:     cp.Usage,
		ErrorCode: "transferred",
	}
	b, err := json.Marshal(sanitizeResultForCache(resObj))
	if err != nil {
		return Checkpoint{}, false, fmt.Errorf("park: marshal transferred result: %w", err)
	}
	now := s.clock.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	resumeKey := fmt.Sprintf("transferred:%s:%d", targetDeviceID, toFence)

	// Pass empty answeredWaitID (do not write run_checkpoint_waits) so unanswered
	// wait_ids survive round-trip host -> companion -> host transfers (B4).
	execRes, err := tx.ExecContext(ctx, `
		UPDATE run_checkpoints
		SET state = ?1, status = ?2, resume_key = ?3, result_json = ?4, updated_at = ?5
		WHERE run_id = ?6 AND account_id = ?7
			AND state NOT IN (?8, ?9, ?10, ?11)
			AND (json_extract(payload_json, '$.fence') IS NULL OR json_extract(payload_json, '$.fence') < ?12)
	`,
		string(StateInterrupted),
		string(loop.StatusInterrupted),
		resumeKey,
		string(b),
		nowStr,
		trimmedRun,
		acct,
		string(StateDone),
		string(StateFailed),
		string(StateCancelled),
		string(StateInterrupted),
		toFence,
	)
	if err != nil {
		return Checkpoint{}, false, fmt.Errorf("park: close transferred checkpoint: %w", err)
	}
	n, _ := execRes.RowsAffected()
	if n == 0 {
		return cp, false, nil
	}
	if err := tx.Commit(); err != nil {
		return Checkpoint{}, false, fmt.Errorf("park: commit close transferred tx: %w", err)
	}

	cp.State = StateInterrupted
	cp.Status = loop.StatusInterrupted
	cp.UpdatedAt = now
	return cp, true, nil
}

// Cancel atomically cancels a currently parked checkpoint for the caller's tenant account.
func (s *SQLiteStore) Cancel(ctx context.Context, runID string) (Checkpoint, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return Checkpoint{}, err
	}
	trimmed := strings.TrimSpace(runID)
	if trimmed == "" {
		return Checkpoint{}, fmt.Errorf("%w: run_id is required", ports.ErrInvalidInput)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Checkpoint{}, fmt.Errorf("park: begin cancel tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var stateStr, statusStr, payloadStr, updatedStr string
	err = tx.QueryRowContext(ctx, `
		SELECT state, status, payload_json, updated_at
		FROM run_checkpoints
		WHERE run_id = ?1 AND account_id = ?2
	`, trimmed, acct).Scan(&stateStr, &statusStr, &payloadStr, &updatedStr)
	if errors.Is(err, sql.ErrNoRows) {
		return Checkpoint{}, ports.ErrNotFound
	}
	if err != nil {
		return Checkpoint{}, fmt.Errorf("park: load checkpoint for cancel: %w", err)
	}

	cp, err := decodeCheckpointRow(stateStr, statusStr, payloadStr, updatedStr)
	if err != nil {
		return Checkpoint{}, err
	}
	if cp.State != StateParked {
		return Checkpoint{}, fmt.Errorf("%w: run %q is in state %q", ErrAlreadyResumed, cp.RunID, cp.State)
	}

	now := s.clock.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	res, err := tx.ExecContext(ctx, `
		UPDATE run_checkpoints
		SET state = ?1, status = ?2, updated_at = ?3
		WHERE run_id = ?4 AND account_id = ?5 AND state = ?6
	`, string(StateCancelled), string(loop.StatusCancelled), nowStr, cp.RunID, acct, string(StateParked))
	if err != nil {
		return Checkpoint{}, fmt.Errorf("park: cancel checkpoint: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Checkpoint{}, fmt.Errorf("%w: run %q already transitioned", ErrAlreadyResumed, cp.RunID)
	}
	if err := tx.Commit(); err != nil {
		return Checkpoint{}, fmt.Errorf("park: commit cancel tx: %w", err)
	}

	cp.State = StateCancelled
	cp.UpdatedAt = now
	return cp, nil
}

// Delete removes a checkpoint row scoped to the caller's tenant account.
func (s *SQLiteStore) Delete(ctx context.Context, runID string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	trimmed := strings.TrimSpace(runID)
	if trimmed == "" {
		return fmt.Errorf("%w: run_id is required", ports.ErrInvalidInput)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	res, err := s.db.ExecContext(ctx, `DELETE FROM run_checkpoints WHERE run_id = ?1 AND account_id = ?2`, trimmed, acct)
	if err != nil {
		return fmt.Errorf("park: delete checkpoint: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func normalizeAndValidateCheckpoint(cp Checkpoint, acct string, now time.Time) (Checkpoint, error) {
	out := cloneCheckpoint(cp)
	out.AccountID = acct
	out.RunID = strings.TrimSpace(out.RunID)
	out.BotID = strings.TrimSpace(out.BotID)
	out.ConversationID = strings.TrimSpace(out.ConversationID)
	out.WaitID = strings.TrimSpace(out.WaitID)
	out.WaitKind = strings.TrimSpace(out.WaitKind)
	out.AuthType = strings.TrimSpace(out.AuthType)
	out.Origin = normalizeOrigin(out.Origin)
	out.PolicyMode = normalizePolicyMode(out.PolicyMode)

	if out.RunID == "" || out.BotID == "" || out.ConversationID == "" {
		return Checkpoint{}, fmt.Errorf("%w: run_id, bot_id, and conversation_id are required", ErrInvalidCheckpoint)
	}
	if out.Status == loop.StatusRunning {
		out.Status = StatusTransferring
	}
	if out.Status != loop.StatusWaitingApproval && out.Status != loop.StatusWaitingUser && out.Status != StatusTransferring {
		return Checkpoint{}, fmt.Errorf("%w: status must be waiting_approval, waiting_user, or transferring, got %q", ErrInvalidCheckpoint, out.Status)
	}
	if out.WaitID == "" {
		return Checkpoint{}, fmt.Errorf("%w: wait_id is required", ErrInvalidCheckpoint)
	}
	if out.WaitKind == "" {
		switch out.Status {
		case loop.StatusWaitingApproval:
			out.WaitKind = WaitKindApproval
		case StatusTransferring:
			out.WaitKind = WaitKindTransfer
		default:
			out.WaitKind = WaitKindAskUser
		}
	}
	if strings.TrimSpace(out.PinnedModels.Main.Engine) == "" || strings.TrimSpace(out.PinnedModels.Main.Model) == "" {
		return Checkpoint{}, fmt.Errorf("%w: pinned main model ref (engine and model) is required", ErrInvalidCheckpoint)
	}
	if strings.TrimSpace(out.Context.Model) == "" {
		out.Context.Model = out.PinnedModels.Main.Model
	}
	if out.Status != StatusTransferring && (strings.TrimSpace(out.PendingCall.ID) == "" || strings.TrimSpace(out.PendingCall.Name) == "") {
		return Checkpoint{}, fmt.Errorf("%w: pending_call id and name are required", ErrInvalidCheckpoint)
	}
	if out.MaxSteps <= 0 {
		out.MaxSteps = loop.DefaultMaxSteps
	}
	if out.Step < 0 {
		out.Step = 0
	}
	if out.StepsExecuted <= 0 {
		out.StepsExecuted = out.Step + 1
	}
	if out.StartedAt.IsZero() {
		out.StartedAt = now
	}
	if out.ParkedAt.IsZero() {
		out.ParkedAt = now
	}
	out.UpdatedAt = now
	return out, nil
}

func decodeCheckpointRow(stateStr, statusStr, payloadStr, updatedStr string) (Checkpoint, error) {
	var cp Checkpoint
	if err := json.Unmarshal([]byte(payloadStr), &cp); err != nil {
		return Checkpoint{}, fmt.Errorf("park: unmarshal checkpoint: %w", err)
	}
	cp.State = CheckpointState(stateStr)
	if statusStr != "" {
		cp.Status = loop.RunStatus(statusStr)
	}
	if t, err := time.Parse(time.RFC3339Nano, updatedStr); err == nil {
		cp.UpdatedAt = t.UTC()
	}
	return cloneCheckpoint(cp), nil
}

func stateForTerminalStatus(st loop.RunStatus) CheckpointState {
	switch st {
	case loop.StatusDone:
		return StateDone
	case loop.StatusCancelled:
		return StateCancelled
	case loop.StatusInterrupted:
		return StateInterrupted
	default:
		return StateFailed
	}
}

func sanitizeResultForCache(res *Result) Result {
	cp := *res
	cp.Checkpoint = nil
	return cp
}

func cloneCheckpoint(cp Checkpoint) Checkpoint {
	out := cp
	if cp.Fence != nil {
		v := *cp.Fence
		out.Fence = &v
	}
	if cp.WaitMetadata != nil {
		out.WaitMetadata = maps.Clone(cp.WaitMetadata)
	}
	out.PendingCall = cloneToolCall(cp.PendingCall)
	if cp.PendingDecision != nil {
		dec := *cp.PendingDecision
		out.PendingDecision = &dec
	}
	if cp.RemainingCalls != nil {
		out.RemainingCalls = make([]ports.ToolCall, len(cp.RemainingCalls))
		for i, c := range cp.RemainingCalls {
			out.RemainingCalls[i] = cloneToolCall(c)
		}
	}
	out.PinnedModels = cloneModelRoles(cp.PinnedModels)
	if cp.RoleAuthTypes != nil {
		out.RoleAuthTypes = maps.Clone(cp.RoleAuthTypes)
	}
	return out
}

func cloneToolCall(tc ports.ToolCall) ports.ToolCall {
	out := tc
	if len(tc.Arguments) > 0 {
		out.Arguments = slices.Clone(tc.Arguments)
	}
	return out
}

func cloneModelRoles(roles registry.ModelRoles) registry.ModelRoles {
	out := registry.ModelRoles{Main: roles.Main}
	if roles.Computer != nil {
		ref := *roles.Computer
		out.Computer = &ref
	}
	if roles.Approval != nil {
		ref := *roles.Approval
		out.Approval = &ref
	}
	if roles.Upkeep != nil {
		ref := *roles.Upkeep
		out.Upkeep = &ref
	}
	return out
}
