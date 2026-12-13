package browserbackends

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ListBrowserBackends handles GET /api/v1/browser/backends.
func (s *Server) ListBrowserBackends(w http.ResponseWriter, r *http.Request, params gen.ListBrowserBackendsParams) {
	accountID, _, ok := s.requireAccountAndAuthz(w, r, "browser_backend", "read")
	if !ok {
		return
	}

	limit := defaultPageLimit
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > ports.MaxPageLimit {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidLimit, fieldErr("limit", fmt.Sprintf("limit must be between 1 and %d", ports.MaxPageLimit)))
			return
		}
		limit = *params.Limit
	}

	var cursor string
	if params.Cursor != nil {
		cursor = strings.TrimSpace(*params.Cursor)
	}

	filter := make(map[string]string)
	if params.Kind != nil && strings.TrimSpace(string(*params.Kind)) != "" {
		k := ports.BrowserBackendKind(strings.TrimSpace(string(*params.Kind)))
		if !k.Valid() {
			s.writeValidationError(w, r, fieldErr("kind", fmt.Sprintf("unsupported browser backend kind %q", *params.Kind)))
			return
		}
		filter["kind"] = string(k)
	}
	if params.RunsOn != nil && strings.TrimSpace(string(*params.RunsOn)) != "" {
		ro := ports.BrowserRunsOn(strings.TrimSpace(string(*params.RunsOn)))
		if !ro.Valid() {
			s.writeValidationError(w, r, fieldErr("runs_on", fmt.Sprintf("unsupported runs_on %q", *params.RunsOn)))
			return
		}
		filter["runs_on"] = string(ro)
	}
	if params.Health != nil && strings.TrimSpace(string(*params.Health)) != "" {
		h := ports.BrowserBackendHealthState(strings.TrimSpace(string(*params.Health)))
		if !h.Valid() {
			s.writeValidationError(w, r, fieldErr("health", fmt.Sprintf("unsupported health state %q", *params.Health)))
			return
		}
		filter["health"] = string(h)
	}
	if params.Enabled != nil {
		filter["enabled"] = strconv.FormatBool(*params.Enabled)
	}
	if params.Name != nil && strings.TrimSpace(*params.Name) != "" {
		filter["name"] = strings.TrimSpace(*params.Name)
	}

	ctx := ports.WithAccount(r.Context(), accountID)
	page, err := s.backends.List(ctx, ports.ListOpts{
		Cursor: cursor,
		Limit:  limit,
		Filter: filter,
	})
	if err != nil {
		if errors.Is(err, ports.ErrInvalidInput) && cursor != "" && strings.Contains(strings.ToLower(err.Error()), "cursor") {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidCursor, errors.New("invalid pagination cursor"))
			return
		}
		s.writeStoreError(w, r, accountID, "", "list_browser_backends", err)
		return
	}

	items := make([]gen.BrowserBackend, 0, len(page.Items))
	for _, item := range page.Items {
		if item.AccountID != "" && item.AccountID != accountID {
			continue
		}
		// Apply health/name filters defensively for in-memory fake repos that only
		// filter kind/runs_on/enabled internally.
		if hv, ok := filter["health"]; ok && string(item.Health) != hv {
			continue
		}
		if nv, ok := filter["name"]; ok && item.Name != nv {
			continue
		}
		items = append(items, toGenBackend(item))
	}

	var resp gen.ListBrowserBackends200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.Body.NextCursor = &nc
		httpx.WriteNextLink(w, r, page.NextCursor)
	}

	s.logOutcome(ctx, accountID, "", "list_browser_backends_ok")
	s.writeJSON(w, http.StatusOK, resp.Body)
}

// CreateBrowserBackend handles POST /api/v1/browser/backends.
func (s *Server) CreateBrowserBackend(w http.ResponseWriter, r *http.Request, _ gen.CreateBrowserBackendParams) {
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "browser_backend", "admin")
	if !ok {
		return
	}

	s.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
		var body gen.CreateBrowserBackendRequest
		if !s.decodeJSON(rw, req, &body) {
			return
		}

		kind := ports.BrowserBackendKind(strings.TrimSpace(string(body.Kind)))
		if !kind.Valid() {
			s.writeValidationError(rw, req, fieldErr("/kind", fmt.Sprintf("unsupported browser backend kind %q", body.Kind)))
			return
		}

		name, err := validateBackendName("/name", body.Name)
		if err != nil {
			s.writeValidationError(rw, req, err)
			return
		}

		id := newULID()
		if body.Id != nil && strings.TrimSpace(*body.Id) != "" {
			if err := validateULID("/id", *body.Id); err != nil {
				s.writeValidationError(rw, req, err)
				return
			}
			id = strings.TrimSpace(*body.Id)
		}

		runsOn := kind.DefaultRunsOn()
		if body.RunsOn != nil && strings.TrimSpace(string(*body.RunsOn)) != "" {
			runsOn = ports.BrowserRunsOn(strings.TrimSpace(string(*body.RunsOn)))
		}

		enabled := true
		if body.Enabled != nil {
			enabled = *body.Enabled
		}

		var endpointURL string
		if body.EndpointUrl != nil {
			endpointURL = strings.TrimSpace(*body.EndpointUrl)
		}

		var secretRef string
		if body.SecretRef != nil {
			secretRef = strings.TrimSpace(*body.SecretRef)
		}

		var secretPlaintext []byte
		if body.Secret != nil && *body.Secret != "" {
			if len(*body.Secret) > maxSecretBytes {
				s.writeValidationError(rw, req, fieldErr("/secret", fmt.Sprintf("secret must be at most %d bytes", maxSecretBytes)))
				return
			}
			secretPlaintext = []byte(*body.Secret)
		}

		credSource := ports.BrowserCredentialNone
		if body.CredentialSource != nil && strings.TrimSpace(string(*body.CredentialSource)) != "" {
			credSource = ports.BrowserCredentialSource(strings.TrimSpace(string(*body.CredentialSource)))
		} else if len(secretPlaintext) > 0 {
			credSource = ports.BrowserCredentialBYOK
		}

		var cfgMap map[string]any
		if body.Config != nil {
			cfgMap = *body.Config
		}

		now := s.clock.Now().UTC()
		cfg := ports.BrowserBackendConfig{
			ID:               id,
			AccountID:        accountID,
			Name:             name,
			Kind:             kind,
			RunsOn:           runsOn,
			Enabled:          enabled,
			EndpointURL:      endpointURL,
			Config:           cfgMap,
			CredentialSource: credSource,
			SecretRef:        secretRef,
			Health:           ports.BrowserHealthUnknown,
			Version:          1,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if err := validateBackendConfigFields(cfg); err != nil {
			s.writeValidationError(rw, req, err)
			return
		}

		ctx := ports.WithAccount(req.Context(), accountID)
		var (
			stored    ports.BrowserBackendConfig
			presealed []byte
		)
		err = s.mutateAndAudit(ctx,
			func(preCtx context.Context) (AuditEntry, error) {
				if len(secretPlaintext) > 0 {
					ct, _, perr := s.prepareEncryptedSecret(preCtx, accountID, id, secretPlaintext)
					if perr != nil {
						return AuditEntry{}, perr
					}
					presealed = ct
				}
				if _, gerr := s.backends.Get(preCtx, id); gerr == nil {
					return AuditEntry{}, ports.ErrConflict
				} else if !errors.Is(gerr, ports.ErrNotFound) {
					return AuditEntry{}, gerr
				}
				return s.buildAuditEntry(accountID, principal, "", "browser_backend.create", string(cfg.Kind), cfg.ID, "ok"), nil
			},
			func(txCtx context.Context) (AuditEntry, error) {
				if err := s.backends.PutIfVersion(txCtx, cfg, 0); err != nil {
					return AuditEntry{}, err
				}
				if len(secretPlaintext) > 0 {
					if err := s.storeEncryptedSecret(txCtx, accountID, id, secretPlaintext, presealed); err != nil {
						// Best-effort rollback when not running inside a SQL transaction.
						if s.tx == nil {
							_ = s.backends.Delete(txCtx, id)
						}
						return AuditEntry{}, err
					}
				}
				got, gerr := s.backends.Get(txCtx, id)
				if gerr != nil {
					return AuditEntry{}, gerr
				}
				stored = got
				return s.buildAuditEntry(accountID, principal, "", "browser_backend.create", string(stored.Kind), stored.ID, "ok"), nil
			},
		)
		for i := range secretPlaintext {
			secretPlaintext[i] = 0
		}
		if err != nil {
			s.writeStoreError(rw, req, accountID, id, "create_browser_backend", err)
			return
		}

		s.logOutcome(ctx, accountID, stored.ID, "create_browser_backend_ok")
		s.writeJSON(rw, http.StatusOK, toGenBackend(stored))
	})
}

// GetBrowserBackend handles GET /api/v1/browser/backends/{backendId}.
func (s *Server) GetBrowserBackend(w http.ResponseWriter, r *http.Request, backendID string) {
	accountID, _, ok := s.requireAccountAndAuthz(w, r, "browser_backend", "read")
	if !ok {
		return
	}

	if err := validateULID("/backendId", backendID); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("browser backend not found"))
		return
	}

	ctx := ports.WithAccount(r.Context(), accountID)
	cfg, err := s.backends.Get(ctx, backendID)
	if err != nil {
		s.writeStoreError(w, r, accountID, backendID, "get_browser_backend", err)
		return
	}
	if cfg.AccountID != "" && cfg.AccountID != accountID {
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("browser backend not found"))
		return
	}

	s.logOutcome(ctx, accountID, cfg.ID, "get_browser_backend_ok")
	s.writeJSON(w, http.StatusOK, toGenBackend(cfg))
}

// UpdateBrowserBackend handles PATCH /api/v1/browser/backends/{backendId}.
func (s *Server) UpdateBrowserBackend(w http.ResponseWriter, r *http.Request, backendID string, _ gen.UpdateBrowserBackendParams) {
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "browser_backend", "admin")
	if !ok {
		return
	}

	s.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
		if err := validateULID("/backendId", backendID); err != nil {
			httpx.ErrorContext(rw, req.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("browser backend not found"))
			return
		}

		var body gen.UpdateBrowserBackendRequest
		if !s.decodeJSON(rw, req, &body) {
			return
		}
		if body.Version < 1 {
			s.writeValidationError(rw, req, fieldErr("/version", "version must be >= 1"))
			return
		}
		clearSecret := body.ClearSecret != nil && *body.ClearSecret
		hasNewSecret := body.Secret != nil && *body.Secret != ""
		if clearSecret && hasNewSecret {
			s.writeValidationError(rw, req, fieldErr("/clear_secret", "secret and clear_secret cannot both be set"))
			return
		}
		var secretPlaintext []byte
		if hasNewSecret {
			if len(*body.Secret) > maxSecretBytes {
				s.writeValidationError(rw, req, fieldErr("/secret", fmt.Sprintf("secret must be at most %d bytes", maxSecretBytes)))
				return
			}
			secretPlaintext = []byte(*body.Secret)
		}

		ctx := ports.WithAccount(req.Context(), accountID)
		existing, err := s.backends.Get(ctx, backendID)
		if err != nil {
			s.writeStoreError(rw, req, accountID, backendID, "update_browser_backend_load", err)
			return
		}
		if existing.AccountID != "" && existing.AccountID != accountID {
			httpx.ErrorContext(rw, req.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("browser backend not found"))
			return
		}
		if existing.Version != body.Version {
			httpx.ErrorContext(rw, req.Context(), http.StatusConflict, httpx.CodeConflict, errors.New("version conflict; reload and retry"))
			return
		}

		updated := existing
		if body.Name != nil {
			name, verr := validateBackendName("/name", *body.Name)
			if verr != nil {
				s.writeValidationError(rw, req, verr)
				return
			}
			updated.Name = name
		}
		if body.RunsOn != nil {
			updated.RunsOn = ports.BrowserRunsOn(strings.TrimSpace(string(*body.RunsOn)))
		}
		if body.Enabled != nil {
			updated.Enabled = *body.Enabled
		}
		// Re-enabling a previously probed disabled backend resets its stale
		// disabled health state back to unknown so BrowserRouter can select it.
		if updated.Enabled && updated.Health == ports.BrowserHealthDisabled {
			updated.Health = ports.BrowserHealthUnknown
		}
		if body.EndpointUrl != nil {
			updated.EndpointURL = strings.TrimSpace(*body.EndpointUrl)
		}
		if body.Config != nil {
			updated.Config = *body.Config
		}
		if body.CredentialSource != nil {
			updated.CredentialSource = ports.BrowserCredentialSource(strings.TrimSpace(string(*body.CredentialSource)))
		}
		if body.SecretRef != nil {
			updated.SecretRef = strings.TrimSpace(*body.SecretRef)
		}
		updated.UpdatedAt = s.clock.Now().UTC()

		if err := validateBackendConfigFields(updated); err != nil {
			s.writeValidationError(rw, req, err)
			return
		}

		var (
			stored    ports.BrowserBackendConfig
			presealed []byte
		)
		err = s.mutateAndAudit(ctx,
			func(preCtx context.Context) (AuditEntry, error) {
				if !clearSecret && len(secretPlaintext) > 0 {
					ct, _, perr := s.prepareEncryptedSecret(preCtx, accountID, backendID, secretPlaintext)
					if perr != nil {
						return AuditEntry{}, perr
					}
					presealed = ct
				}
				return s.buildAuditEntry(accountID, principal, "", "browser_backend.update", string(updated.Kind), backendID, "ok"), nil
			},
			func(txCtx context.Context) (AuditEntry, error) {
				if err := s.backends.PutIfVersion(txCtx, updated, body.Version); err != nil {
					return AuditEntry{}, err
				}
				if clearSecret {
					if err := s.storeEncryptedSecret(txCtx, accountID, backendID, nil, nil); err != nil {
						return AuditEntry{}, err
					}
				} else if len(secretPlaintext) > 0 {
					if err := s.storeEncryptedSecret(txCtx, accountID, backendID, secretPlaintext, presealed); err != nil {
						return AuditEntry{}, err
					}
				}
				got, gerr := s.backends.Get(txCtx, backendID)
				if gerr != nil {
					return AuditEntry{}, gerr
				}
				stored = got
				return s.buildAuditEntry(accountID, principal, "", "browser_backend.update", string(stored.Kind), stored.ID, "ok"), nil
			},
		)
		for i := range secretPlaintext {
			secretPlaintext[i] = 0
		}
		if err != nil {
			s.writeStoreError(rw, req, accountID, backendID, "update_browser_backend", err)
			return
		}

		s.logOutcome(ctx, accountID, stored.ID, "update_browser_backend_ok")
		s.writeJSON(rw, http.StatusOK, toGenBackend(stored))
	})
}

// DeleteBrowserBackend handles DELETE /api/v1/browser/backends/{backendId}.
func (s *Server) DeleteBrowserBackend(w http.ResponseWriter, r *http.Request, backendID string, _ gen.DeleteBrowserBackendParams) {
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "browser_backend", "admin")
	if !ok {
		return
	}

	s.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
		if err := validateULID("/backendId", backendID); err != nil {
			httpx.ErrorContext(rw, req.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("browser backend not found"))
			return
		}

		ctx := ports.WithAccount(req.Context(), accountID)
		err := s.mutateAndAudit(ctx,
			func(preCtx context.Context) (AuditEntry, error) {
				existing, gerr := s.backends.Get(preCtx, backendID)
				if gerr != nil {
					return AuditEntry{}, gerr
				}
				if existing.AccountID != "" && existing.AccountID != accountID {
					return AuditEntry{}, ports.ErrNotFound
				}
				if sessions := s.resolveSessions(); sessions != nil {
					if _, serr := inspectBackendSessions(preCtx, sessions, accountID, backendID); serr != nil {
						return AuditEntry{}, serr
					}
				}
				return s.buildAuditEntry(accountID, principal, "", "browser_backend.delete", string(existing.Kind), backendID, "ok"), nil
			},
			func(txCtx context.Context) (AuditEntry, error) {
				existing, gerr := s.backends.Get(txCtx, backendID)
				if gerr != nil {
					return AuditEntry{}, gerr
				}
				if existing.AccountID != "" && existing.AccountID != accountID {
					return AuditEntry{}, ports.ErrNotFound
				}

				if sessions := s.resolveSessions(); sessions != nil {
					if err := cleanupTerminalSessionsForBackend(txCtx, sessions, accountID, backendID); err != nil {
						return AuditEntry{}, err
					}
				}

				if err := s.backends.Delete(txCtx, backendID); err != nil {
					return AuditEntry{}, err
				}
				return s.buildAuditEntry(accountID, principal, "", "browser_backend.delete", string(existing.Kind), backendID, "ok"), nil
			},
		)
		if err != nil {
			s.writeStoreError(rw, req, accountID, backendID, "delete_browser_backend", err)
			return
		}

		s.logOutcome(ctx, accountID, backendID, "delete_browser_backend_ok")
		rw.WriteHeader(http.StatusNoContent)
	})
}

// inspectBackendSessions scans all browser_sessions referencing backendID. If
// any session is still open (active or waiting_signin), it returns
// errBackendInUse (HTTP 409). Otherwise it returns all terminal session IDs.
func inspectBackendSessions(ctx context.Context, sessions BrowserSessionStore, accountID, backendID string) ([]string, error) {
	var (
		cursor      string
		terminalIDs []string
	)
	for {
		page, err := sessions.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"backend_id": backendID},
		})
		if err != nil {
			return nil, err
		}
		for _, sess := range page.Items {
			if sess.AccountID != "" && sess.AccountID != accountID {
				continue
			}
			if sess.BackendID != backendID {
				continue
			}
			state := ports.BrowserSessionState(strings.TrimSpace(sess.State))
			if state != ports.BrowserSessionClosed && state != ports.BrowserSessionFailed {
				return nil, errBackendInUse
			}
			terminalIDs = append(terminalIDs, sess.ID)
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	return terminalIDs, nil
}

// cleanupTerminalSessionsForBackend inspects all browser_sessions referencing
// backendID inside txCtx. If any session is still open (active or waiting_signin),
// it returns errBackendInUse (HTTP 409). Otherwise it deletes closed/failed
// historical rows so deleting the backend never triggers an FK violation (500).
func cleanupTerminalSessionsForBackend(ctx context.Context, sessions BrowserSessionStore, accountID, backendID string) error {
	terminalIDs, err := inspectBackendSessions(ctx, sessions, accountID, backendID)
	if err != nil {
		return err
	}
	for _, sid := range terminalIDs {
		if err := sessions.Delete(ctx, sid); err != nil && !errors.Is(err, ports.ErrNotFound) {
			return err
		}
	}
	return nil
}

// TestBrowserBackend handles POST /api/v1/browser/backends/{backendId}/test.
func (s *Server) TestBrowserBackend(w http.ResponseWriter, r *http.Request, backendID string) {
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "browser_backend", "write")
	if !ok {
		return
	}

	if err := validateULID("/backendId", backendID); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("browser backend not found"))
		return
	}

	ctx := ports.WithAccount(r.Context(), accountID)
	cfg, err := s.backends.Get(ctx, backendID)
	if err != nil {
		s.writeStoreError(w, r, accountID, backendID, "test_browser_backend_load", err)
		return
	}
	if cfg.AccountID != "" && cfg.AccountID != accountID {
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("browser backend not found"))
		return
	}

	probe := s.prober.Probe(ctx, cfg)
	health := probe.Health
	if !health.Valid() {
		if probe.Ok {
			health = ports.BrowserHealthHealthy
		} else {
			health = ports.BrowserHealthUnhealthy
		}
	}

	checkedAt := s.clock.Now().UTC()
	updated := cfg
	updated.Health = health
	updated.LastProbedAt = &checkedAt
	updated.UpdatedAt = checkedAt

	outcome := "ok"
	if !probe.Ok {
		outcome = "unhealthy"
	}

	err = s.mutateAndAudit(ctx,
		func(_ context.Context) (AuditEntry, error) {
			return s.buildAuditEntry(accountID, principal, "", "browser_backend.test", string(cfg.Kind), backendID, outcome), nil
		},
		func(txCtx context.Context) (AuditEntry, error) {
			if perr := s.backends.PutIfVersion(txCtx, updated, cfg.Version); perr != nil && !errors.Is(perr, ports.ErrConflict) {
				return AuditEntry{}, perr
			}
			return s.buildAuditEntry(accountID, principal, "", "browser_backend.test", string(cfg.Kind), backendID, outcome), nil
		},
	)
	if err != nil {
		s.writeStoreError(w, r, accountID, backendID, "test_browser_backend_save", err)
		return
	}

	s.logOutcome(ctx, accountID, backendID, "test_browser_backend_"+outcome)

	latency := probe.LatencyMs
	if latency < 0 {
		latency = 0
	}
	resp := gen.BrowserBackendTestResult{
		BackendId: cfg.ID,
		Kind:      gen.BrowserBackendKind(cfg.Kind),
		Ok:        probe.Ok,
		Health:    gen.BrowserBackendHealthState(health),
		LatencyMs: &latency,
		CheckedAt: checkedAt,
	}
	if msg := truncateMessage(probe.Message, maxHealthMessageLen); msg != "" {
		resp.Message = &msg
	}
	s.writeJSON(w, http.StatusOK, resp)
}
