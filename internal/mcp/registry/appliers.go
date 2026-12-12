package registry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Remote command types handled by MCP-REGISTRY command appliers.
const (
	CmdServerCreate = "mcp.server.create"
	CmdServerUpdate = "mcp.server.update"
	CmdServerDelete = "mcp.server.delete"
	CmdServerEnable = "mcp.server.enable"
)

// CreateServerCommand is the JSON payload for CmdServerCreate.
type CreateServerCommand struct {
	IdempotencyKey string       `json:"idempotency_key,omitempty"`
	Server         ServerConfig `json:"server"`
}

// UpdateServerCommand is the JSON payload for CmdServerUpdate.
type UpdateServerCommand struct {
	IdempotencyKey string       `json:"idempotency_key,omitempty"`
	BaseVersion    *int64       `json:"base_version,omitempty"`
	Server         ServerConfig `json:"server"`
}

// DeleteServerCommand is the JSON payload for CmdServerDelete.
type DeleteServerCommand struct {
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	ServerID       string `json:"server_id"`
}

// EnableServerCommand is the JSON payload for CmdServerEnable.
type EnableServerCommand struct {
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	ServerID       string `json:"server_id"`
	Enabled        bool   `json:"enabled"`
	BaseVersion    *int64 `json:"base_version,omitempty"`
}

type commandAck struct {
	ServerID   string `json:"server_id"`
	Version    int64  `json:"version,omitempty"`
	Enabled    bool   `json:"enabled,omitempty"`
	Deleted    bool   `json:"deleted,omitempty"`
	Idempotent bool   `json:"idempotent,omitempty"`
}

type conflictDetail struct {
	ServerID       string `json:"server_id"`
	BaseVersion    int64  `json:"base_version"`
	CurrentVersion int64  `json:"current_version"`
}

type idemKey struct {
	accountID string
	cmdType   string
	key       string
}

type idemEntry struct {
	payloadHash string
	result      ports.CommandResult
}

// RegisterAppliers registers the create, update, delete, and enable
// ports.CommandApplier implementations for MCP servers onto appliers.
func RegisterAppliers(appliers ports.Appliers, mgr *Manager) error {
	if appliers == nil {
		return fmt.Errorf("%w: appliers registry must not be nil", ports.ErrInvalidInput)
	}
	if mgr == nil {
		return fmt.Errorf("%w: manager must not be nil", ports.ErrInvalidInput)
	}

	registrations := []struct {
		cmdType string
		applier ports.CommandApplier
	}{
		{CmdServerCreate, (&createServerApplier{mgr: mgr}).Apply},
		{CmdServerUpdate, (&updateServerApplier{mgr: mgr}).Apply},
		{CmdServerDelete, (&deleteServerApplier{mgr: mgr}).Apply},
		{CmdServerEnable, (&enableServerApplier{mgr: mgr}).Apply},
	}
	for _, r := range registrations {
		if err := appliers.Register(r.cmdType, r.applier); err != nil {
			return fmt.Errorf("mcp registry: register applier %q: %w", r.cmdType, err)
		}
	}
	return nil
}

type createServerApplier struct{ mgr *Manager }

func (a *createServerApplier) Apply(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := a.mgr.tracer.Start(ctx, "mcp.registry.apply_command",
		trace.WithAttributes(attribute.String("mcp.command_type", CmdServerCreate)))
	defer span.End()

	var payload CreateServerCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectResult("invalid_payload", nil), nil
	}
	if res, hit, conflict := a.mgr.checkIdempotency(acct, CmdServerCreate, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectResult("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	cfg := payload.Server
	cfg.AccountID = acct
	created, err := a.mgr.Create(ctx, cfg)
	if err != nil {
		return classifyApplierError(err, cfg.ID, 0, nil)
	}
	res := okResult(commandAck{
		ServerID: created.ID,
		Version:  created.Version,
		Enabled:  created.Enabled,
	})
	a.mgr.recordIdempotency(acct, CmdServerCreate, payload.IdempotencyKey, cmd.Payload, res)
	return res, nil
}

type updateServerApplier struct{ mgr *Manager }

func (a *updateServerApplier) Apply(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := a.mgr.tracer.Start(ctx, "mcp.registry.apply_command",
		trace.WithAttributes(attribute.String("mcp.command_type", CmdServerUpdate)))
	defer span.End()

	var payload UpdateServerCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectResult("invalid_payload", nil), nil
	}
	if res, hit, conflict := a.mgr.checkIdempotency(acct, CmdServerUpdate, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectResult("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	cfg := payload.Server
	cfg.AccountID = acct
	updated, err := a.mgr.Update(ctx, cfg, payload.BaseVersion)
	if err != nil {
		var curVer int64
		if existing, gErr := a.mgr.Get(ctx, cfg.ID); gErr == nil {
			curVer = existing.Version
		}
		return classifyApplierError(err, cfg.ID, curVer, payload.BaseVersion)
	}
	res := okResult(commandAck{
		ServerID: updated.ID,
		Version:  updated.Version,
		Enabled:  updated.Enabled,
	})
	a.mgr.recordIdempotency(acct, CmdServerUpdate, payload.IdempotencyKey, cmd.Payload, res)
	return res, nil
}

type deleteServerApplier struct{ mgr *Manager }

func (a *deleteServerApplier) Apply(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := a.mgr.tracer.Start(ctx, "mcp.registry.apply_command",
		trace.WithAttributes(attribute.String("mcp.command_type", CmdServerDelete)))
	defer span.End()

	var payload DeleteServerCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectResult("invalid_payload", nil), nil
	}
	if strings.TrimSpace(payload.ServerID) == "" {
		return rejectResult("invalid_payload", nil), nil
	}
	if res, hit, conflict := a.mgr.checkIdempotency(acct, CmdServerDelete, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectResult("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	if err := a.mgr.Delete(ctx, payload.ServerID); err != nil {
		return classifyApplierError(err, payload.ServerID, 0, nil)
	}
	res := okResult(commandAck{
		ServerID: payload.ServerID,
		Deleted:  true,
	})
	a.mgr.recordIdempotency(acct, CmdServerDelete, payload.IdempotencyKey, cmd.Payload, res)
	return res, nil
}

type enableServerApplier struct{ mgr *Manager }

func (a *enableServerApplier) Apply(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := a.mgr.tracer.Start(ctx, "mcp.registry.apply_command",
		trace.WithAttributes(attribute.String("mcp.command_type", CmdServerEnable)))
	defer span.End()

	var payload EnableServerCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectResult("invalid_payload", nil), nil
	}
	if strings.TrimSpace(payload.ServerID) == "" {
		return rejectResult("invalid_payload", nil), nil
	}
	if res, hit, conflict := a.mgr.checkIdempotency(acct, CmdServerEnable, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectResult("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	updated, err := a.mgr.SetEnabled(ctx, payload.ServerID, payload.Enabled, payload.BaseVersion)
	if err != nil {
		var curVer int64
		if existing, gErr := a.mgr.Get(ctx, payload.ServerID); gErr == nil {
			curVer = existing.Version
		}
		return classifyApplierError(err, payload.ServerID, curVer, payload.BaseVersion)
	}
	res := okResult(commandAck{
		ServerID: updated.ID,
		Version:  updated.Version,
		Enabled:  updated.Enabled,
	})
	a.mgr.recordIdempotency(acct, CmdServerEnable, payload.IdempotencyKey, cmd.Payload, res)
	return res, nil
}

func prepareCommandContext(ctx context.Context, cmd ports.Command) (context.Context, string, ports.CommandResult, bool) {
	cmdAcct := strings.TrimSpace(cmd.AccountID)
	ctxAcct, hasCtxAcct := ports.AccountFromContext(ctx)
	if cmdAcct == "" {
		cmdAcct = strings.TrimSpace(ctxAcct)
	}
	if cmdAcct == "" {
		return ctx, "", rejectResult("missing_account", nil), false
	}
	if hasCtxAcct && strings.TrimSpace(ctxAcct) != "" && strings.TrimSpace(ctxAcct) != cmdAcct {
		return ctx, "", rejectResult("account_mismatch", nil), false
	}
	return ports.WithAccount(ctx, cmdAcct), cmdAcct, ports.CommandResult{}, true
}

func classifyApplierError(err error, serverID string, curVer int64, baseVer *int64) (ports.CommandResult, error) {
	var denied *PolicyDeniedError
	if errors.As(err, &denied) {
		return rejectResult("policy_denied", denied), nil
	}
	switch {
	case errors.Is(err, ports.ErrInvalidInput):
		return rejectResult("invalid_input", nil), nil
	case errors.Is(err, ports.ErrNotFound):
		return rejectResult("not_found", nil), nil
	case errors.Is(err, ports.ErrConflict):
		if baseVer != nil {
			return rejectResult("config_conflict", conflictDetail{
				ServerID:       serverID,
				BaseVersion:    *baseVer,
				CurrentVersion: curVer,
			}), nil
		}
		return rejectResult("conflict", nil), nil
	case errors.Is(err, ports.ErrMissingAccount):
		return rejectResult("missing_account", nil), nil
	default:
		// Transient transport, secret-store, or database errors return err so
		// the command runner can retry with backoff.
		return ports.CommandResult{}, err
	}
}

func (m *Manager) checkIdempotency(acct, cmdType, key string, rawPayload []byte) (ports.CommandResult, bool, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return ports.CommandResult{}, false, false
	}
	hash := hashPayload(rawPayload)
	m.mu.RLock()
	entry, ok := m.idemCache[idemKey{accountID: acct, cmdType: cmdType, key: key}]
	m.mu.RUnlock()
	if !ok {
		return ports.CommandResult{}, false, false
	}
	if entry.payloadHash != hash {
		return ports.CommandResult{}, false, true
	}
	res := entry.result
	var ack commandAck
	if len(res.Data) > 0 && json.Unmarshal(res.Data, &ack) == nil {
		ack.Idempotent = true
		if b, err := json.Marshal(ack); err == nil {
			res.Data = b
		}
	}
	return res, true, false
}

func (m *Manager) recordIdempotency(acct, cmdType, key string, rawPayload []byte, res ports.CommandResult) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	entry := idemEntry{
		payloadHash: hashPayload(rawPayload),
		result:      res,
	}
	m.mu.Lock()
	m.idemCache[idemKey{accountID: acct, cmdType: cmdType, key: key}] = entry
	m.mu.Unlock()
}

func hashPayload(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func okResult(data any) ports.CommandResult {
	var raw json.RawMessage
	if data != nil {
		if b, err := json.Marshal(data); err == nil {
			raw = b
		}
	}
	return ports.CommandResult{
		Rejected: false,
		Data:     raw,
	}
}

func rejectResult(reason string, data any) ports.CommandResult {
	var raw json.RawMessage
	if data != nil {
		if b, err := json.Marshal(data); err == nil {
			raw = b
		}
	}
	return ports.CommandResult{
		Rejected: true,
		Reason:   reason,
		Data:     raw,
	}
}
