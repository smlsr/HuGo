package computers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	compstore "github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ComputerCommandPayload is the JSON payload carried by cloud-to-bot commands:
// computer.create, computer.update, computer.delete, computer.wake, computer.sleep.
type ComputerCommandPayload struct {
	ComputerID     string             `json:"computer_id,omitempty"`
	Computer       compstore.Computer `json:"computer,omitempty"`
	Reason         string             `json:"reason,omitempty"`
	Force          bool               `json:"force,omitempty"`
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	Actor          string             `json:"actor,omitempty"`
}

// ComputerCommandAck is the JSON acknowledgement returned by bot-side computer
// command appliers.
type ComputerCommandAck struct {
	ComputerID string `json:"computer_id"`
	State      string `json:"state"`
	Outcome    string `json:"outcome"`
}

func marshalCommandPayload(p ComputerCommandPayload) (json.RawMessage, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// ApplierConfig configures bot-side command appliers for computer sync and
// lifecycle actions executed by hugod.
type ApplierConfig struct {
	// Computers is the bot-local SQLite computers repository (required).
	Computers ports.ComputerRepo[compstore.Computer]

	// Tx optionally executes single-store SQLite mutations atomically.
	// External side effects (Provider, Bus, Auditor) are never called inside Tx.
	Tx ports.Tx

	// Providers optionally maps provider IDs ("docker", "e2b", "fly", "host")
	// to ports.Provider implementations on the bot host.
	Providers map[string]ports.Provider

	// Lifecycle optionally delegates wake/sleep/always_on transitions.
	Lifecycle LifecycleController

	// Bus optionally publishes computer.state events on state changes.
	Bus ports.Bus

	// Auditor optionally records bot-local audit entries outside Tx.
	Auditor AuditRecorder

	// Clock supplies UTC timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured api.api_computers logs (defaults to discard).
	Logger *slog.Logger
}

type applierIdemEntry struct {
	payloadHash string
	result      ports.CommandResult
}

type computerApplier struct {
	computers ports.ComputerRepo[compstore.Computer]
	tx        ports.Tx
	providers map[string]ports.Provider
	lifecycle LifecycleController
	bus       ports.Bus
	auditor   AuditRecorder
	clock     ports.Clock
	logger    *slog.Logger

	mu        sync.Mutex
	idemCache map[string]applierIdemEntry
	idemOrder []string
}

const maxApplierIdemEntries = 2048

// RegisterAppliers registers the 5 bot-side computer command appliers onto
// appliers so hugod applies ordered cloud mutations and offline wake/sleep
// commands on reconnect.
func RegisterAppliers(appliers ports.Appliers, cfg ApplierConfig) error {
	if appliers == nil {
		return fmt.Errorf("computers: appliers registry is required: %w", ports.ErrInvalidInput)
	}
	if cfg.Computers == nil {
		return fmt.Errorf("computers: computers repository is required: %w", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	provs := make(map[string]ports.Provider, len(cfg.Providers))
	for k, p := range cfg.Providers {
		if p == nil {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(p.ID()))
		}
		if key != "" {
			provs[key] = p
		}
	}

	a := &computerApplier{
		computers: cfg.Computers,
		tx:        cfg.Tx,
		providers: provs,
		lifecycle: cfg.Lifecycle,
		bus:       cfg.Bus,
		auditor:   cfg.Auditor,
		clock:     clk,
		logger:    logger,
		idemCache: make(map[string]applierIdemEntry),
	}

	registrations := []struct {
		cmdType string
		fn      ports.CommandApplier
	}{
		{CommandTypeComputerCreate, a.applyCreate},
		{CommandTypeComputerUpdate, a.applyUpdate},
		{CommandTypeComputerDelete, a.applyDelete},
		{CommandTypeComputerWake, a.applyWake},
		{CommandTypeComputerSleep, a.applySleep},
	}
	for _, r := range registrations {
		if err := appliers.Register(r.cmdType, r.fn); err != nil {
			return fmt.Errorf("computers: register %s applier: %w", r.cmdType, err)
		}
	}
	return nil
}

func (a *computerApplier) resolveAccount(ctx context.Context, cmd ports.Command) (string, context.Context, error) {
	acct := strings.TrimSpace(cmd.AccountID)
	if acct == "" {
		if ctxAcct, err := ports.RequireAccount(ctx); err == nil {
			acct = ctxAcct
		}
	}
	if acct == "" {
		return "", ctx, ports.ErrMissingAccount
	}
	return acct, ports.WithAccount(ctx, acct), nil
}

func (a *computerApplier) checkIdem(acct, cmdType, key string, raw []byte) (ports.CommandResult, bool, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return ports.CommandResult{}, false, false
	}
	cacheKey := acct + "\x00" + cmdType + "\x00" + key
	hash := httpx.HashRequest(cmdType, "/"+cmdType, raw)

	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.idemCache[cacheKey]
	if !ok {
		return ports.CommandResult{}, false, false
	}
	if entry.payloadHash != hash {
		return ports.CommandResult{}, false, true
	}
	return entry.result, true, false
}

func (a *computerApplier) storeIdem(acct, cmdType, key string, raw []byte, res ports.CommandResult) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	cacheKey := acct + "\x00" + cmdType + "\x00" + key
	hash := httpx.HashRequest(cmdType, "/"+cmdType, raw)

	a.mu.Lock()
	defer a.mu.Unlock()
	if _, exists := a.idemCache[cacheKey]; !exists {
		if len(a.idemOrder) >= maxApplierIdemEntries {
			evict := a.idemOrder[0]
			a.idemOrder = a.idemOrder[1:]
			delete(a.idemCache, evict)
		}
		a.idemOrder = append(a.idemOrder, cacheKey)
	}
	a.idemCache[cacheKey] = applierIdemEntry{payloadHash: hash, result: res}
}

func (a *computerApplier) inTx(ctx context.Context, fn func(context.Context) error) error {
	if a.tx != nil {
		return a.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (a *computerApplier) log(ctx context.Context, level slog.Level, accountID, outcome string) {
	if a.logger == nil {
		return
	}
	a.logger.LogAttrs(ctx, level, LogEventName,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func (a *computerApplier) publishState(ctx context.Context, acctID string, rec compstore.Computer, reason string) {
	publishComputerStateEvent(ctx, a.bus, a.clock, acctID, rec, "", reason)
}

func (a *computerApplier) applyCreate(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct, acctCtx, err := a.resolveAccount(ctx, cmd)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "missing account_id"}, nil
	}
	var payload ComputerCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid computer.create payload JSON"}, nil
	}
	if res, hit, conflict := a.checkIdem(acct, CommandTypeComputerCreate, payload.IdempotencyKey, cmd.Payload); conflict {
		return ports.CommandResult{Rejected: true, Reason: "idempotency key reused with different payload"}, nil
	} else if hit {
		return res, nil
	}

	if payloadAcct := strings.TrimSpace(payload.Computer.AccountID); payloadAcct != "" && !strings.EqualFold(payloadAcct, acct) {
		return ports.CommandResult{Rejected: true, Reason: "cross-tenant computer payload"}, nil
	}

	rec := payload.Computer
	rec.ID = strings.TrimSpace(rec.ID)
	rec.Name = strings.TrimSpace(rec.Name)
	rec.Provider = strings.ToLower(strings.TrimSpace(rec.Provider))
	rec.Size = strings.ToLower(strings.TrimSpace(rec.Size))
	rec.Role = strings.ToLower(strings.TrimSpace(rec.Role))
	if rec.ID == "" || rec.Name == "" || !slices.Contains(validProviders, rec.Provider) {
		return ports.CommandResult{Rejected: true, Reason: "invalid computer record in computer.create"}, nil
	}
	if rec.Size == "" {
		rec.Size = string(ports.ComputerSizeStandard)
	} else if !slices.Contains(validSizes, rec.Size) {
		return ports.CommandResult{Rejected: true, Reason: "invalid computer size in computer.create"}, nil
	}
	if rec.Role == "" {
		if rec.Provider == "host" {
			rec.Role = "host"
		} else {
			rec.Role = "primary"
		}
	} else if !slices.Contains(validRoles, rec.Role) {
		return ports.CommandResult{Rejected: true, Reason: "invalid computer role in computer.create"}, nil
	}
	if roleErr := validateRoleProvider(rec.Provider, rec.Role); roleErr != nil {
		return ports.CommandResult{Rejected: true, Reason: roleErr.Message}, nil
	}
	if rec.State == "" {
		rec.State = string(ports.StateStopped)
	}
	rec.AccountID = acct
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = a.clock.Now().UTC()
	}

	if err := a.inTx(acctCtx, func(txCtx context.Context) error {
		return a.computers.Put(txCtx, rec)
	}); err != nil {
		a.log(acctCtx, slog.LevelError, acct, "applier_create_error")
		return ports.CommandResult{}, err
	}

	a.publishState(acctCtx, acct, rec, "created")
	ack, _ := json.Marshal(ComputerCommandAck{
		ComputerID: rec.ID,
		State:      rec.State,
		Outcome:    "created",
	})
	res := ports.CommandResult{Data: ack}
	a.storeIdem(acct, CommandTypeComputerCreate, payload.IdempotencyKey, cmd.Payload, res)
	a.log(acctCtx, slog.LevelInfo, acct, "applier_create_ok")
	return res, nil
}

func (a *computerApplier) applyUpdate(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct, acctCtx, err := a.resolveAccount(ctx, cmd)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "missing account_id"}, nil
	}
	var payload ComputerCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid computer.update payload JSON"}, nil
	}
	if res, hit, conflict := a.checkIdem(acct, CommandTypeComputerUpdate, payload.IdempotencyKey, cmd.Payload); conflict {
		return ports.CommandResult{Rejected: true, Reason: "idempotency key reused with different payload"}, nil
	} else if hit {
		return res, nil
	}

	if payloadAcct := strings.TrimSpace(payload.Computer.AccountID); payloadAcct != "" && !strings.EqualFold(payloadAcct, acct) {
		return ports.CommandResult{Rejected: true, Reason: "cross-tenant computer payload"}, nil
	}

	id := strings.TrimSpace(payload.Computer.ID)
	if id == "" {
		id = strings.TrimSpace(payload.ComputerID)
	}
	if id == "" {
		return ports.CommandResult{Rejected: true, Reason: "computer id is required"}, nil
	}

	existing, err := a.computers.Get(acctCtx, id)
	if errors.Is(err, ports.ErrNotFound) {
		return ports.CommandResult{Rejected: true, Reason: "computer not found"}, nil
	}
	if err != nil {
		return ports.CommandResult{}, err
	}

	in := payload.Computer
	inName := strings.TrimSpace(in.Name)
	if inName == "" {
		return ports.CommandResult{Rejected: true, Reason: "computer name is required"}, nil
	}
	if inProv := strings.ToLower(strings.TrimSpace(in.Provider)); inProv != "" && !strings.EqualFold(inProv, existing.Provider) {
		return ports.CommandResult{Rejected: true, Reason: "computer provider is immutable"}, nil
	}
	inSize := strings.ToLower(strings.TrimSpace(in.Size))
	if inSize != "" && !slices.Contains(validSizes, inSize) {
		return ports.CommandResult{Rejected: true, Reason: "invalid computer size"}, nil
	}
	inRole := strings.ToLower(strings.TrimSpace(in.Role))
	if inRole != "" {
		if !slices.Contains(validRoles, inRole) {
			return ports.CommandResult{Rejected: true, Reason: "invalid computer role"}, nil
		}
		if roleErr := validateRoleProvider(existing.Provider, inRole); roleErr != nil {
			return ports.CommandResult{Rejected: true, Reason: roleErr.Message}, nil
		}
	}

	// Merge ONLY editable fields onto existing, preserving ID, AccountID,
	// Provider, ProviderRef, State, LastActiveAt, and CreatedAt.
	rec := existing
	rec.Name = inName
	if inSize != "" {
		rec.Size = inSize
	}
	if inRole != "" {
		rec.Role = inRole
	}
	rec.Region = in.Region
	rec.AlwaysOn = in.AlwaysOn
	rec.DeviceID = in.DeviceID

	if err := a.inTx(acctCtx, func(txCtx context.Context) error {
		return a.computers.Put(txCtx, rec)
	}); err != nil {
		a.log(acctCtx, slog.LevelError, acct, "applier_update_error")
		return ports.CommandResult{}, err
	}

	if a.lifecycle != nil && existing.AlwaysOn != rec.AlwaysOn {
		_ = a.lifecycle.SetAlwaysOn(acctCtx, rec.ID, rec.AlwaysOn)
	}

	ack, _ := json.Marshal(ComputerCommandAck{
		ComputerID: rec.ID,
		State:      rec.State,
		Outcome:    "updated",
	})
	res := ports.CommandResult{Data: ack}
	a.storeIdem(acct, CommandTypeComputerUpdate, payload.IdempotencyKey, cmd.Payload, res)
	a.log(acctCtx, slog.LevelInfo, acct, "applier_update_ok")
	return res, nil
}

func (a *computerApplier) applyDelete(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct, acctCtx, err := a.resolveAccount(ctx, cmd)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "missing account_id"}, nil
	}
	var payload ComputerCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid computer.delete payload JSON"}, nil
	}
	if res, hit, conflict := a.checkIdem(acct, CommandTypeComputerDelete, payload.IdempotencyKey, cmd.Payload); conflict {
		return ports.CommandResult{Rejected: true, Reason: "idempotency key reused with different payload"}, nil
	} else if hit {
		return res, nil
	}

	id := strings.TrimSpace(payload.ComputerID)
	if id == "" {
		id = strings.TrimSpace(payload.Computer.ID)
	}
	if id == "" {
		return ports.CommandResult{Rejected: true, Reason: "computer_id is required"}, nil
	}

	existing, err := a.computers.Get(acctCtx, id)
	if errors.Is(err, ports.ErrNotFound) {
		ack, _ := json.Marshal(ComputerCommandAck{
			ComputerID: id,
			State:      string(ports.StateGone),
			Outcome:    "already_deleted",
		})
		res := ports.CommandResult{Data: ack}
		a.storeIdem(acct, CommandTypeComputerDelete, payload.IdempotencyKey, cmd.Payload, res)
		return res, nil
	}
	if err != nil {
		return ports.CommandResult{}, err
	}

	if prov := a.providers[strings.ToLower(strings.TrimSpace(existing.Provider))]; prov != nil &&
		existing.ProviderRef != nil && strings.TrimSpace(*existing.ProviderRef) != "" {
		ref := ports.Ref{
			Provider:    existing.Provider,
			ProviderRef: strings.TrimSpace(*existing.ProviderRef),
			Region:      derefString(existing.Region),
		}
		if err := prov.Destroy(acctCtx, ref); err != nil && !errors.Is(err, ports.ErrComputerNotFound) {
			a.log(acctCtx, slog.LevelError, acct, "applier_delete_provider_error")
			return ports.CommandResult{}, err
		}
	}

	if err := a.inTx(acctCtx, func(txCtx context.Context) error {
		delErr := a.computers.Delete(txCtx, id)
		if errors.Is(delErr, ports.ErrNotFound) {
			return nil
		}
		return delErr
	}); err != nil {
		a.log(acctCtx, slog.LevelError, acct, "applier_delete_error")
		return ports.CommandResult{}, err
	}

	existing.State = string(ports.StateGone)
	a.publishState(acctCtx, acct, existing, "deleted")
	ack, _ := json.Marshal(ComputerCommandAck{
		ComputerID: id,
		State:      string(ports.StateGone),
		Outcome:    "deleted",
	})
	res := ports.CommandResult{Data: ack}
	a.storeIdem(acct, CommandTypeComputerDelete, payload.IdempotencyKey, cmd.Payload, res)
	a.log(acctCtx, slog.LevelInfo, acct, "applier_delete_ok")
	return res, nil
}

func (a *computerApplier) applyWake(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct, acctCtx, err := a.resolveAccount(ctx, cmd)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "missing account_id"}, nil
	}
	var payload ComputerCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid computer.wake payload JSON"}, nil
	}
	if res, hit, conflict := a.checkIdem(acct, CommandTypeComputerWake, payload.IdempotencyKey, cmd.Payload); conflict {
		return ports.CommandResult{Rejected: true, Reason: "idempotency key reused with different payload"}, nil
	} else if hit {
		return res, nil
	}

	id := strings.TrimSpace(payload.ComputerID)
	if id == "" {
		id = strings.TrimSpace(payload.Computer.ID)
	}
	if id == "" {
		return ports.CommandResult{Rejected: true, Reason: "computer_id is required"}, nil
	}

	existing, err := a.computers.Get(acctCtx, id)
	if errors.Is(err, ports.ErrNotFound) {
		return ports.CommandResult{Rejected: true, Reason: "computer not found"}, nil
	}
	if err != nil {
		return ports.CommandResult{}, err
	}
	if existing.State == string(ports.StateGone) {
		return ports.CommandResult{Rejected: true, Reason: "computer is gone"}, nil
	}

	now := a.clock.Now().UTC()
	if a.lifecycle != nil {
		if _, err := a.lifecycle.Wake(acctCtx, existing.ID); err != nil {
			a.log(acctCtx, slog.LevelError, acct, "applier_wake_error")
			return ports.CommandResult{}, err
		}
		if refreshed, getErr := a.computers.Get(acctCtx, existing.ID); getErr == nil {
			existing = refreshed
		} else {
			existing.State = string(ports.StateRunning)
			existing.LastActiveAt = &now
		}
	} else {
		if prov := a.providers[strings.ToLower(strings.TrimSpace(existing.Provider))]; prov != nil &&
			existing.ProviderRef != nil && strings.TrimSpace(*existing.ProviderRef) != "" {
			ref := ports.Ref{
				Provider:    existing.Provider,
				ProviderRef: strings.TrimSpace(*existing.ProviderRef),
				Region:      derefString(existing.Region),
			}
			if err := prov.Start(acctCtx, ref); err != nil {
				a.log(acctCtx, slog.LevelError, acct, "applier_wake_provider_error")
				return ports.CommandResult{}, err
			}
		}
		existing.State = string(ports.StateRunning)
		existing.LastActiveAt = &now
		if err := a.inTx(acctCtx, func(txCtx context.Context) error {
			return updateComputerState(txCtx, a.computers, existing)
		}); err != nil {
			a.log(acctCtx, slog.LevelError, acct, "applier_wake_error")
			return ports.CommandResult{}, err
		}
		a.publishState(acctCtx, acct, existing, nonEmpty(payload.Reason, "wake"))
	}

	ack, _ := json.Marshal(ComputerCommandAck{
		ComputerID: existing.ID,
		State:      existing.State,
		Outcome:    "woken",
	})
	res := ports.CommandResult{Data: ack}
	a.storeIdem(acct, CommandTypeComputerWake, payload.IdempotencyKey, cmd.Payload, res)
	a.log(acctCtx, slog.LevelInfo, acct, "applier_wake_ok")
	return res, nil
}

func (a *computerApplier) applySleep(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct, acctCtx, err := a.resolveAccount(ctx, cmd)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "missing account_id"}, nil
	}
	var payload ComputerCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid computer.sleep payload JSON"}, nil
	}
	if res, hit, conflict := a.checkIdem(acct, CommandTypeComputerSleep, payload.IdempotencyKey, cmd.Payload); conflict {
		return ports.CommandResult{Rejected: true, Reason: "idempotency key reused with different payload"}, nil
	} else if hit {
		return res, nil
	}

	id := strings.TrimSpace(payload.ComputerID)
	if id == "" {
		id = strings.TrimSpace(payload.Computer.ID)
	}
	if id == "" {
		return ports.CommandResult{Rejected: true, Reason: "computer_id is required"}, nil
	}

	existing, err := a.computers.Get(acctCtx, id)
	if errors.Is(err, ports.ErrNotFound) {
		return ports.CommandResult{Rejected: true, Reason: "computer not found"}, nil
	}
	if err != nil {
		return ports.CommandResult{}, err
	}
	if existing.State == string(ports.StateGone) {
		return ports.CommandResult{Rejected: true, Reason: "computer is gone"}, nil
	}

	reason := nonEmpty(payload.Reason, "sleep")
	if a.lifecycle != nil {
		newState, err := a.lifecycle.StopNow(acctCtx, existing.ID, reason)
		if err != nil {
			a.log(acctCtx, slog.LevelError, acct, "applier_sleep_error")
			return ports.CommandResult{}, err
		}
		if refreshed, getErr := a.computers.Get(acctCtx, existing.ID); getErr == nil {
			existing = refreshed
		} else {
			existing.State = string(newState)
		}
	} else {
		targetState := ports.StateStopped
		if prov := a.providers[strings.ToLower(strings.TrimSpace(existing.Provider))]; prov != nil {
			if prov.Describe().Capabilities.Pause {
				targetState = ports.StatePaused
			}
			if existing.ProviderRef != nil && strings.TrimSpace(*existing.ProviderRef) != "" {
				ref := ports.Ref{
					Provider:    existing.Provider,
					ProviderRef: strings.TrimSpace(*existing.ProviderRef),
					Region:      derefString(existing.Region),
				}
				if err := prov.Stop(acctCtx, ref); err != nil {
					a.log(acctCtx, slog.LevelError, acct, "applier_sleep_provider_error")
					return ports.CommandResult{}, err
				}
			}
		}
		existing.State = string(targetState)
		if err := a.inTx(acctCtx, func(txCtx context.Context) error {
			return updateComputerState(txCtx, a.computers, existing)
		}); err != nil {
			a.log(acctCtx, slog.LevelError, acct, "applier_sleep_error")
			return ports.CommandResult{}, err
		}
		a.publishState(acctCtx, acct, existing, reason)
	}

	ack, _ := json.Marshal(ComputerCommandAck{
		ComputerID: existing.ID,
		State:      existing.State,
		Outcome:    "slept",
	})
	res := ports.CommandResult{Data: ack}
	a.storeIdem(acct, CommandTypeComputerSleep, payload.IdempotencyKey, cmd.Payload, res)
	a.log(acctCtx, slog.LevelInfo, acct, "applier_sleep_ok")
	return res, nil
}

// -----------------------------------------------------------------------------
// Local hugod HTTP Handler & Wiring (cmd/hugod/wire.go)
// -----------------------------------------------------------------------------

// LocalOperationKeys returns the 7 OpenAPI OperationKeys served locally by hugod
// mapped to their required Casbin action on object "computer".
func LocalOperationKeys() map[gen.OperationKey]string {
	return map[gen.OperationKey]string{
		{Method: http.MethodGet, Path: "/api/v1/computers"}:                     authzActRead,
		{Method: http.MethodPost, Path: "/api/v1/computers"}:                    authzActWrite,
		{Method: http.MethodGet, Path: "/api/v1/computers/{computerId}"}:        authzActRead,
		{Method: http.MethodPatch, Path: "/api/v1/computers/{computerId}"}:      authzActWrite,
		{Method: http.MethodDelete, Path: "/api/v1/computers/{computerId}"}:     authzActAdmin,
		{Method: http.MethodPost, Path: "/api/v1/computers/{computerId}/wake"}:  authzActWrite,
		{Method: http.MethodPost, Path: "/api/v1/computers/{computerId}/sleep"}: authzActWrite,
	}
}

// NewLocalRouter builds a standalone Chi router serving the 7 computers
// operations backed by handler using the generated OpenAPI ServerInterfaceWrapper.
func NewLocalRouter(handler *Handler) chi.Router {
	sub := chi.NewRouter()
	wrapper := &gen.ServerInterfaceWrapper{
		Handler: WrapServer(gen.Unimplemented{}, handler),
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			writeValidationError(w, r.Context(), "/query", err.Error())
		},
	}
	sub.Get("/api/v1/computers", wrapper.ListComputers)
	sub.Post("/api/v1/computers", wrapper.CreateComputer)
	sub.Get("/api/v1/computers/{computerId}", wrapper.GetComputer)
	sub.Patch("/api/v1/computers/{computerId}", wrapper.UpdateComputer)
	sub.Delete("/api/v1/computers/{computerId}", wrapper.DeleteComputer)
	sub.Post("/api/v1/computers/{computerId}/wake", wrapper.WakeComputer)
	sub.Post("/api/v1/computers/{computerId}/sleep", wrapper.SleepComputer)
	return sub
}

// WireHugod registers the 5 computer command appliers and mounts the 7 local
// computers HTTP routes onto hugod's App composition root (cmd/hugod/wire.go),
// backed by hugod's SQLite computers table and local/tunnel authorization via
// internal/bot/api.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}

	compStore, err := compstore.OpenSQLDB(a.Store.DB(), compstore.DialectSQLite, compstore.WithLogger(a.Logger))
	if err != nil {
		return fmt.Errorf("computers: open hugod sqlite computers store: %w", err)
	}

	if a.Appliers != nil {
		if err := RegisterAppliers(a.Appliers, ApplierConfig{
			Computers: compStore.Computers(),
			Tx:        compStore,
			Bus:       a.Bus,
			Clock:     a.Clock,
			Logger:    a.Logger,
		}); err != nil {
			return err
		}
	}

	handler, err := NewHandler(Config{
		Computers:   compStore.Computers(),
		Tx:          compStore,
		DeviceLocal: true,
		Devices:     &gormDeviceLister{db: compStore.DB()},
		Bus:         a.Bus,
		Clock:       a.Clock,
		Logger:      a.Logger,
	})
	if err != nil {
		return err
	}

	implemented := LocalOperationKeys()
	if a.Config.OpenAPISpec != nil {
		planned := gen.PlannedOperationsFromSpec(a.Config.OpenAPISpec)
		for k := range planned {
			delete(implemented, k)
		}
	}
	if len(implemented) == 0 {
		return nil
	}

	sub := NewLocalRouter(handler)
	localSrv := localapi.FromApp(a)
	fallbackIdentity := localapi.IdentityMiddleware(localapi.DefaultAccountID, a.Logger)

	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx == nil {
				next.ServeHTTP(w, r)
				return
			}
			key := gen.OperationKey{
				Method: strings.ToUpper(r.Method),
				Path:   rctx.RoutePattern(),
			}
			act, ok := implemented[key]
			if !ok {
				next.ServeHTTP(w, r)
				return
			}

			dispatch := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var ident localapi.Identity
				if localSrv != nil {
					var authErr error
					ident, authErr = localSrv.Authorize(r.Context(), authzObjComputer, act)
					if authErr != nil {
						if errors.Is(authErr, localapi.ErrUnauthenticated) {
							httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authErr)
							return
						}
						httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, authErr)
						return
					}
				} else {
					var ok bool
					ident, ok = localapi.IdentityFromContext(r.Context())
					if !ok {
						httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, localapi.ErrUnauthenticated)
						return
					}
					if !ident.IsOwner && !hasComputerScope(ident.Scopes, act) {
						httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
						return
					}
				}

				ctx := authzenforcer.WithPrincipal(r.Context(), authzenforcer.Principal{
					Subject:   ident.Actor,
					AccountID: ident.AccountID,
				})
				ctx = ports.WithAccount(ctx, ident.AccountID)
				sub.ServeHTTP(w, r.WithContext(ctx))
			})

			if _, hasIdent := localapi.IdentityFromContext(r.Context()); hasIdent {
				dispatch.ServeHTTP(w, r)
				return
			}
			fallbackIdentity(dispatch).ServeHTTP(w, r)
		})
	})

	return nil
}

func hasComputerScope(scopes []string, act string) bool {
	want := authzObjComputer + ":" + strings.ToLower(strings.TrimSpace(act))
	objWildcard := authzObjComputer + ":*"
	for _, sc := range scopes {
		s := strings.ToLower(strings.TrimSpace(sc))
		if s == want || s == objWildcard || s == "*:*" || s == "*" {
			return true
		}
	}
	return false
}
