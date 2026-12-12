package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CommandListAuditEvents is the cloud-to-bot command type that lists
	// tenant-scoped audit events from a bot's local SQLite store.
	CommandListAuditEvents = "audit.list"

	// CommandExportAuditEvents is the cloud-to-bot command type that exports
	// tenant-scoped audit events (csv, json, or ndjson) from a bot's local store.
	CommandExportAuditEvents = "audit.export"

	// CommandVerifyAuditChain is the cloud-to-bot command type that verifies
	// the cryptographic hash chain of the bot's local audit_events table.
	CommandVerifyAuditChain = "audit.verify"

	sqliteFetchBatchSize = 200
)

// LocalOperationKeys returns the OpenAPI OperationKeys served locally by
// hugod for API-AUDIT (`listAuditEvents`, `exportAuditEvents`).
func LocalOperationKeys() map[gen.OperationKey]struct{} {
	return map[gen.OperationKey]struct{}{
		{Method: http.MethodGet, Path: "/api/v1/audit/events"}: {},
		{Method: http.MethodGet, Path: "/api/v1/audit/export"}: {},
	}
}

// SQLiteRepoAdapter adapts hugod's ports.AuditEventRepo[botapp.AuditEventRecord]
// to ports.AuditEventRepo[approvals.AuditEvent] with full filter matching,
// cursor pagination, and hash-chain verification.
type SQLiteRepoAdapter struct {
	repo ports.AuditEventRepo[botapp.AuditEventRecord]
}

var (
	_ ports.AuditEventRepo[approvals.AuditEvent] = (*SQLiteRepoAdapter)(nil)
	_ ChainVerifier                              = (*SQLiteRepoAdapter)(nil)
)

// NewSQLiteRepoAdapter wraps a bot SQLite audit repo for use with Handler and
// bot-side command appliers.
func NewSQLiteRepoAdapter(repo ports.AuditEventRepo[botapp.AuditEventRecord]) *SQLiteRepoAdapter {
	return &SQLiteRepoAdapter{repo: repo}
}

// Get retrieves one audit event by ULID within the context's tenant account.
func (a *SQLiteRepoAdapter) Get(ctx context.Context, id string) (approvals.AuditEvent, error) {
	if a == nil || a.repo == nil {
		return approvals.AuditEvent{}, ports.ErrNotFound
	}
	rec, err := a.repo.Get(ctx, id)
	if err != nil {
		return approvals.AuditEvent{}, err
	}
	return fromBotAuditRecord(rec), nil
}

// Put writes one audit event record into the underlying bot repo.
func (a *SQLiteRepoAdapter) Put(ctx context.Context, item approvals.AuditEvent) error {
	if a == nil || a.repo == nil {
		return errors.New("audit: sqlite adapter has nil repo")
	}
	return a.repo.Put(ctx, toBotAuditRecord(item))
}

// Delete delegates deletion to the underlying repo (append-only repos return ErrInvalidInput).
func (a *SQLiteRepoAdapter) Delete(ctx context.Context, id string) error {
	if a == nil || a.repo == nil {
		return ports.ErrNotFound
	}
	return a.repo.Delete(ctx, id)
}

// List lists tenant-scoped audit events from hugod's SQLite repo, applying all
// API-AUDIT filter keys (actor, bot_id, run_id, action, kind, target, rule_id,
// outcome, since, until) and opaque cursor pagination.
func (a *SQLiteRepoAdapter) List(ctx context.Context, opts ports.ListOpts) (ports.Page[approvals.AuditEvent], error) {
	if a == nil || a.repo == nil {
		return ports.Page[approvals.AuditEvent]{}, nil
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ports.Page[approvals.AuditEvent]{}, err
	}

	limit := httpx.NormalizeLimit(opts.Limit)
	afterID := ""
	if strings.TrimSpace(opts.Cursor) != "" {
		decoded, err := httpx.DecodeCursor(strings.TrimSpace(opts.Cursor))
		if err != nil {
			return ports.Page[approvals.AuditEvent]{}, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
		}
		afterID = decoded
	}

	filter, err := compileFilter(opts.Filter)
	if err != nil {
		return ports.Page[approvals.AuditEvent]{}, err
	}

	all, err := a.listAll(ctx)
	if err != nil {
		return ports.Page[approvals.AuditEvent]{}, err
	}

	matched := make([]approvals.AuditEvent, 0, min(len(all), limit+1))
	for _, rec := range all {
		ev := fromBotAuditRecord(rec)
		if afterID != "" && ev.ID <= afterID {
			continue
		}
		if !filter.matches(ev) {
			continue
		}
		matched = append(matched, ev)
		if len(matched) > limit {
			break
		}
	}

	nextCursor := ""
	if len(matched) > limit {
		matched = matched[:limit]
		nextCursor = httpx.EncodeCursor(matched[len(matched)-1].ID)
	}
	return ports.Page[approvals.AuditEvent]{
		Items:      matched,
		NextCursor: nextCursor,
	}, nil
}

// Verify checks the SHA-256 hash chain over all audit_events rows for accountID
// in the bot's SQLite store.
func (a *SQLiteRepoAdapter) Verify(ctx context.Context, accountID string) error {
	if a == nil || a.repo == nil {
		return nil
	}
	scopedCtx := ports.WithAccount(ctx, accountID)
	all, err := a.listAll(scopedCtx)
	if err != nil {
		return err
	}
	return verifyAuditRecords(all)
}

func (a *SQLiteRepoAdapter) listAll(ctx context.Context) ([]botapp.AuditEventRecord, error) {
	var all []botapp.AuditEventRecord
	cursor := ""
	for {
		page, err := a.repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  sqliteFetchBatchSize,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

type compiledFilter struct {
	actor    string
	botID    string
	runID    string
	action   string
	kind     string
	target   string
	ruleID   string
	outcome  string
	hasSince bool
	since    time.Time
	hasUntil bool
	until    time.Time
}

func compileFilter(m map[string]string) (compiledFilter, error) {
	var f compiledFilter
	if len(m) == 0 {
		return f, nil
	}
	f.actor = strings.TrimSpace(m["actor"])
	f.botID = strings.TrimSpace(m["bot_id"])
	f.runID = strings.TrimSpace(m["run_id"])
	f.action = strings.TrimSpace(m["action"])
	f.kind = strings.TrimSpace(m["kind"])
	f.target = strings.TrimSpace(m["target"])
	f.ruleID = strings.TrimSpace(m["rule_id"])
	f.outcome = strings.TrimSpace(m["outcome"])

	if raw := strings.TrimSpace(m["since"]); raw != "" {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return compiledFilter{}, fmt.Errorf("%w: invalid since filter", ports.ErrInvalidInput)
		}
		f.since = t.UTC()
		f.hasSince = true
	}
	if raw := strings.TrimSpace(m["until"]); raw != "" {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return compiledFilter{}, fmt.Errorf("%w: invalid until filter", ports.ErrInvalidInput)
		}
		f.until = t.UTC()
		f.hasUntil = true
	}
	return f, nil
}

func (f compiledFilter) matches(ev approvals.AuditEvent) bool {
	if f.actor != "" && ev.Actor != f.actor {
		return false
	}
	if f.botID != "" && derefStr(ev.BotID) != f.botID {
		return false
	}
	if f.runID != "" && derefStr(ev.RunID) != f.runID {
		return false
	}
	if f.action != "" && ev.Action != f.action {
		return false
	}
	if f.kind != "" && derefStr(ev.Kind) != f.kind {
		return false
	}
	if f.target != "" && derefStr(ev.Target) != f.target {
		return false
	}
	if f.ruleID != "" && derefStr(ev.RuleID) != f.ruleID {
		return false
	}
	if f.outcome != "" && ev.Outcome != f.outcome {
		return false
	}
	if f.hasSince && ev.At.UTC().Before(f.since) {
		return false
	}
	if f.hasUntil && ev.At.UTC().After(f.until) {
		return false
	}
	return true
}

func fromBotAuditRecord(rec botapp.AuditEventRecord) approvals.AuditEvent {
	return approvals.AuditEvent{
		ID:        rec.ID,
		AccountID: rec.AccountID,
		At:        rec.At.UTC(),
		Actor:     rec.Actor,
		BotID:     optStrPtr(rec.BotID),
		RunID:     optStrPtr(rec.RunID),
		Action:    rec.Action,
		Kind:      optStrPtr(rec.Kind),
		Target:    optStrPtr(rec.Target),
		RuleID:    optStrPtr(rec.RuleID),
		Outcome:   rec.Outcome,
		HashPrev:  rec.HashPrev,
		Hash:      rec.Hash,
	}
}

func toBotAuditRecord(ev approvals.AuditEvent) botapp.AuditEventRecord {
	return botapp.AuditEventRecord{
		ID:        ev.ID,
		AccountID: ev.AccountID,
		At:        ev.At.UTC(),
		Actor:     ev.Actor,
		BotID:     derefStr(ev.BotID),
		RunID:     derefStr(ev.RunID),
		Action:    ev.Action,
		Kind:      derefStr(ev.Kind),
		Target:    derefStr(ev.Target),
		RuleID:    derefStr(ev.RuleID),
		Outcome:   ev.Outcome,
		HashPrev:  ev.HashPrev,
		Hash:      ev.Hash,
	}
}

func verifyAuditRecords(records []botapp.AuditEventRecord) error {
	expectedPrev := approvals.GenesisHash
	for _, rec := range records {
		if rec.HashPrev != expectedPrev {
			return fmt.Errorf("%w: event %s hash_prev mismatch", approvals.ErrAuditChainBroken, rec.ID)
		}
		ev := fromBotAuditRecord(rec)
		wantHash := approvals.ComputeAuditHash(expectedPrev, ev)
		if rec.Hash != wantHash {
			return fmt.Errorf("%w: event %s hash mismatch", approvals.ErrAuditChainBroken, rec.ID)
		}
		expectedPrev = rec.Hash
	}
	return nil
}

// ListCommandPayload is the JSON payload accepted by the `audit.list` command.
type ListCommandPayload struct {
	Cursor  *string `json:"cursor,omitempty"`
	Limit   *int    `json:"limit,omitempty"`
	Actor   *string `json:"actor,omitempty"`
	BotID   *string `json:"bot_id,omitempty"`
	RunID   *string `json:"run_id,omitempty"`
	Action  *string `json:"action,omitempty"`
	Kind    *string `json:"kind,omitempty"`
	Target  *string `json:"target,omitempty"`
	RuleID  *string `json:"rule_id,omitempty"`
	Outcome *string `json:"outcome,omitempty"`
	Since   *string `json:"since,omitempty"`
	Until   *string `json:"until,omitempty"`
}

// ExportCommandPayload is the JSON payload accepted by the `audit.export` command.
type ExportCommandPayload struct {
	ListCommandPayload
	Format *string `json:"format,omitempty"`
}

// ExportCommandResult is the JSON acknowledgement returned by `audit.export`.
type ExportCommandResult struct {
	Format      string `json:"format"`
	ContentType string `json:"content_type"`
	Count       int    `json:"count"`
	ChainValid  bool   `json:"chain_valid"`
	NextCursor  string `json:"next_cursor,omitempty"`
	Data        string `json:"data"`
}

// VerifyCommandResult is the JSON acknowledgement returned by `audit.verify`.
type VerifyCommandResult struct {
	Valid   bool   `json:"valid"`
	Checked int    `json:"checked"`
	Reason  string `json:"reason,omitempty"`
}

// RegisterAppliers registers the bot-side command appliers (`audit.list`,
// `audit.export`, `audit.verify`) onto reg backed by repo and optional chain.
func RegisterAppliers(
	reg ports.Appliers,
	repo ports.AuditEventRepo[approvals.AuditEvent],
	chain ChainVerifier,
	clk ports.Clock,
	logger *slog.Logger,
) error {
	if reg == nil {
		return errors.New("audit: RegisterAppliers requires non-nil Appliers")
	}
	if repo == nil {
		return errors.New("audit: RegisterAppliers requires non-nil AuditEventRepo")
	}
	if clk == nil {
		clk = ports.RealClock{}
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	if err := reg.Register(CommandListAuditEvents, func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		var p ListCommandPayload
		if len(strings.TrimSpace(string(cmd.Payload))) > 0 {
			if err := json.Unmarshal(cmd.Payload, &p); err != nil {
				return ports.CommandResult{Rejected: true, Reason: "invalid audit.list payload"}, nil
			}
		}
		q, valErr := parseAuditQuery(rawFilterParams{
			Cursor:  p.Cursor,
			Limit:   p.Limit,
			Actor:   p.Actor,
			BotId:   p.BotID,
			RunId:   p.RunID,
			Action:  p.Action,
			Kind:    p.Kind,
			Target:  p.Target,
			RuleId:  p.RuleID,
			Outcome: p.Outcome,
			Since:   p.Since,
			Until:   p.Until,
		})
		if valErr != nil {
			return ports.CommandResult{Rejected: true, Reason: valErr.Detail}, nil
		}

		accountID, err := ports.RequireAccount(ctx)
		if err != nil {
			return ports.CommandResult{Rejected: true, Reason: "missing account scope"}, nil
		}
		page, err := repo.List(ctx, ports.ListOpts{
			Cursor: q.cursor,
			Limit:  q.limit,
			Filter: q.filter,
		})
		if err != nil {
			return ports.CommandResult{}, err
		}

		items := make([]gen.AuditEvent, 0, len(page.Items))
		for _, ev := range page.Items {
			items = append(items, mapAuditEvent(ev))
		}
		var next *string
		if page.NextCursor != "" {
			n := page.NextCursor
			next = &n
		}
		raw, err := json.Marshal(struct {
			Items      []gen.AuditEvent `json:"items"`
			NextCursor *string          `json:"next_cursor,omitempty"`
		}{
			Items:      items,
			NextCursor: next,
		})
		if err != nil {
			return ports.CommandResult{}, err
		}
		logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
			slog.String("account_id", accountID),
			slog.String("bot_id", q.botID),
			slog.String("run_id", q.runID),
			slog.String("outcome", "applier_list_ok"),
		)
		return ports.CommandResult{Data: raw}, nil
	}); err != nil {
		return err
	}

	if err := reg.Register(CommandExportAuditEvents, func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		var p ExportCommandPayload
		if len(strings.TrimSpace(string(cmd.Payload))) > 0 {
			if err := json.Unmarshal(cmd.Payload, &p); err != nil {
				return ports.CommandResult{Rejected: true, Reason: "invalid audit.export payload"}, nil
			}
		}
		q, valErr := parseAuditQuery(rawFilterParams{
			Cursor:  p.Cursor,
			Limit:   p.Limit,
			Actor:   p.Actor,
			BotId:   p.BotID,
			RunId:   p.RunID,
			Action:  p.Action,
			Kind:    p.Kind,
			Target:  p.Target,
			RuleId:  p.RuleID,
			Outcome: p.Outcome,
			Since:   p.Since,
			Until:   p.Until,
		})
		if valErr != nil {
			return ports.CommandResult{Rejected: true, Reason: valErr.Detail}, nil
		}

		var fmtParam *gen.ExportAuditEventsParamsFormat
		if p.Format != nil {
			f := gen.ExportAuditEventsParamsFormat(*p.Format)
			fmtParam = &f
		}
		format, fmtErr := resolveExportFormat(fmtParam, "")
		if fmtErr != nil {
			return ports.CommandResult{Rejected: true, Reason: fmtErr.Detail}, nil
		}

		accountID, err := ports.RequireAccount(ctx)
		if err != nil {
			return ports.CommandResult{Rejected: true, Reason: "missing account scope"}, nil
		}
		page, err := repo.List(ctx, ports.ListOpts{
			Cursor: q.cursor,
			Limit:  q.limit,
			Filter: q.filter,
		})
		if err != nil {
			return ports.CommandResult{}, err
		}

		chainValid := true
		if chain != nil {
			if vErr := chain.Verify(ctx, accountID); vErr != nil {
				chainValid = false
			}
		}

		items := make([]gen.AuditEvent, 0, len(page.Items))
		for _, ev := range page.Items {
			items = append(items, mapAuditEvent(ev))
		}

		res := ExportCommandResult{
			Format:     string(format),
			Count:      len(items),
			ChainValid: chainValid,
			NextCursor: page.NextCursor,
		}
		switch format {
		case exportFormatJSON:
			res.ContentType = "application/json"
			var next *string
			if page.NextCursor != "" {
				n := page.NextCursor
				next = &n
			}
			encoded, err := json.Marshal(gen.AuditEventExport{
				Items:      items,
				Count:      len(items),
				ExportedAt: clk.Now().UTC(),
				ChainValid: chainValid,
				NextCursor: next,
			})
			if err != nil {
				return ports.CommandResult{}, err
			}
			res.Data = string(encoded)
		case exportFormatNDJSON:
			res.ContentType = "application/x-ndjson"
			encoded, err := encodeAuditNDJSON(items)
			if err != nil {
				return ports.CommandResult{}, err
			}
			res.Data = string(encoded)
		default:
			res.ContentType = "text/csv"
			encoded, err := encodeAuditCSV(page.Items)
			if err != nil {
				return ports.CommandResult{}, err
			}
			res.Data = string(encoded)
		}

		raw, err := json.Marshal(res)
		if err != nil {
			return ports.CommandResult{}, err
		}
		logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
			slog.String("account_id", accountID),
			slog.String("bot_id", q.botID),
			slog.String("run_id", q.runID),
			slog.String("outcome", "applier_export_ok"),
		)
		return ports.CommandResult{Data: raw}, nil
	}); err != nil {
		return err
	}

	return reg.Register(CommandVerifyAuditChain, func(ctx context.Context, _ ports.Command) (ports.CommandResult, error) {
		accountID, err := ports.RequireAccount(ctx)
		if err != nil {
			return ports.CommandResult{Rejected: true, Reason: "missing account scope"}, nil
		}
		page, err := repo.List(ctx, ports.ListOpts{Limit: httpx.MaxLimit})
		if err != nil {
			return ports.CommandResult{}, err
		}
		res := VerifyCommandResult{
			Valid:   true,
			Checked: len(page.Items),
		}
		if chain != nil {
			if vErr := chain.Verify(ctx, accountID); vErr != nil {
				res.Valid = false
				res.Reason = "audit hash chain integrity check failed"
			}
		}
		raw, err := json.Marshal(res)
		if err != nil {
			return ports.CommandResult{}, err
		}
		logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
			slog.String("account_id", accountID),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "applier_verify_ok"),
		)
		return ports.CommandResult{Data: raw}, nil
	})
}

// WireHugod wires the local audit API handlers (`GET /api/v1/audit/events`,
// `GET /api/v1/audit/export`) onto hugod's App composition root
// (`cmd/hugod/wire.go`) using hugod's SQLite audit_events repo and local/tunnel
// authorization via internal/bot/api.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Repos.AuditEvents == nil {
		return nil
	}

	adapter := NewSQLiteRepoAdapter(a.Repos.AuditEvents)
	handler, err := NewHandler(Config{
		Repo:   adapter,
		Chain:  adapter,
		Clock:  a.Clock,
		Logger: a.Logger,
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

	// Build a minimal Chi router backed by the generated OpenAPI wrapper so
	// query parameter binding matches hugo-cloud identically.
	sub := chi.NewRouter()
	wrapper := &gen.ServerInterfaceWrapper{
		Handler: WrapServer(gen.Unimplemented{}, handler),
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/query",
				Message: err.Error(),
			})
		},
	}
	sub.Get("/api/v1/audit/events", wrapper.ListAuditEvents)
	sub.Get("/api/v1/audit/export", wrapper.ExportAuditEvents)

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
			if _, ok := implemented[key]; !ok {
				next.ServeHTTP(w, r)
				return
			}

			dispatch := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var ident localapi.Identity
				if localSrv != nil {
					var authErr error
					ident, authErr = localSrv.Authorize(r.Context(), AuthzObj, AuthzActRead)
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
				}

				ctx := enforcer.WithPrincipal(r.Context(), enforcer.Principal{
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
