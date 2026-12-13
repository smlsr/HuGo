package computerctl

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultFileMode = 0o644
	defaultSignal   = "TERM"
)

var allowedSignals = map[string]struct{}{
	"TERM": {},
	"KILL": {},
	"INT":  {},
	"HUP":  {},
}

// RestartComputerBrowser handles POST /api/v1/computers/{computerId}/restart-browser.
func (h *Handler) RestartComputerBrowser(w http.ResponseWriter, r *http.Request, computerId string, _ gen.RestartComputerBrowserParams) {
	ctx, span := h.startSpan(r.Context(), "computerctl.restart_browser", attribute.String("op", "restartComputerBrowser"))
	defer span.End()
	r = r.WithContext(ctx)

	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}
	if !h.requireControlOrWrite403(w, r, principal, "restartComputerBrowser") {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		comp, ok := h.lookupComputer(w, r, principal, computerId, "control")
		if !ok {
			return
		}
		box, ok := h.resolveBox(w, r, principal, comp)
		if !ok {
			return
		}

		var body gen.RestartComputerBrowserRequest
		if err := decodeOptionalJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		rawBotID := ""
		if body.BotId != nil {
			rawBotID = *body.BotId
		}
		botID, ok := h.validateOptionalBotID(w, r, principal, rawBotID, "control")
		if !ok {
			return
		}
		boxBotKey := botID
		if boxBotKey == "" {
			boxBotKey = comp.ID
		}
		reason := "user_requested"
		if body.Reason != nil && strings.TrimSpace(*body.Reason) != "" {
			reason = strings.TrimSpace(*body.Reason)
		}

		tenantCtx := ports.WithAccount(r.Context(), principal.AccountID)

		// Enforce F2 Policy.Decide BEFORE auditing and restarting Chrome.
		if !h.requirePolicyOrWriteError(w, r, principal, botID, "computer.browser.restart", ports.ActionKindChange, fmt.Sprintf("computer:%s/browser", comp.ID), map[string]string{
			"computer_id": comp.ID,
			"reason":      scrubSecretText(reason),
		}) {
			return
		}

		// Fail-closed: persist hash-chained audit row BEFORE restarting Chrome.
		auditID, auditErr := h.recordAudit(tenantCtx, AuditEvent{
			AccountID: principal.AccountID,
			Actor:     sanitizeActor(principal.Subject),
			BotID:     botID,
			Action:    "computer.browser.restart",
			Kind:      "change",
			Target:    fmt.Sprintf("computer:%s/browser", comp.ID),
			Outcome:   "allow",
		})
		if auditErr != nil {
			h.logOutcome(r.Context(), principal.AccountID, botID, "", "audit_failed")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, ErrAuditUnavailable)
			return
		}

		res, err := box.Browser().Restart(tenantCtx, ports.BrowserRestartRequest{
			BotID:  boxBotKey,
			Reason: reason,
		})
		if err != nil {
			h.logOutcome(r.Context(), principal.AccountID, botID, "", "browser_restart_failed")
			h.writeBoxError(w, r, err)
			return
		}

		outcome := "restarted"
		if res.Throttled {
			outcome = "throttled"
		}

		// Publish canonical computer.browser_restarted event on ports.Bus.
		if res.Restarted && h.bus != nil {
			var restartCount *int32
			if res.Session.RestartCount > 0 {
				rc := int32(res.Session.RestartCount)
				restartCount = &rc
			}
			evPayload, mErr := json.Marshal(gen.ComputerBrowserRestartedEvent{
				ComputerID:   comp.ID,
				State:        "running",
				Reason:       reason,
				RestartCount: restartCount,
			})
			if mErr == nil {
				envBytes, envErr := json.Marshal(gen.EventEnvelope{
					Type:      string(gen.EventTypeComputerBrowserRestarted),
					AccountID: principal.AccountID,
					DeviceID:  deviceIDOf(comp),
					At:        h.clock.Now().UTC(),
					BotID:     botID,
					Data:      evPayload,
				})
				if envErr == nil {
					_ = h.bus.Publish(tenantCtx, string(gen.EventTypeComputerBrowserRestarted), envBytes)
				}
			}
		}

		resp := gen.ComputerBrowserRestartResponse{
			ComputerId: comp.ID,
			BotId:      strPtr(botID),
			Restarted:  res.Restarted,
			Throttled:  res.Throttled,
			Reason:     strPtr(outcome),
		}
		if strings.TrimSpace(res.Session.CDPEndpoint) != "" {
			ep := strings.TrimSpace(res.Session.CDPEndpoint)
			resp.CdpEndpoint = &ep
		}
		if !res.Session.StartedAt.IsZero() {
			t := res.Session.StartedAt.UTC()
			resp.RestartedAt = &t
		}
		if auditID != "" {
			resp.AuditEventId = strPtr(auditID)
		}

		h.logOutcome(r.Context(), principal.AccountID, botID, "", "browser_"+outcome)
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// ListComputerFiles handles GET /api/v1/computers/{computerId}/files.
func (h *Handler) ListComputerFiles(w http.ResponseWriter, r *http.Request, computerId string, params gen.ListComputerFilesParams) {
	ctx, span := h.startSpan(r.Context(), "computerctl.list_files", attribute.String("op", "listComputerFiles"))
	defer span.End()
	r = r.WithContext(ctx)

	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}
	if !h.requireControlOrWrite403(w, r, principal, "listComputerFiles") {
		return
	}

	comp, ok := h.lookupComputer(w, r, principal, computerId, "control")
	if !ok {
		return
	}
	box, ok := h.resolveBox(w, r, principal, comp)
	if !ok {
		return
	}

	page, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	afterPath := ""
	if page.Cursor != "" {
		decoded, decErr := httpx.DecodeCursor(page.Cursor)
		if decErr != nil {
			httpx.FromError(w, r, decErr)
			return
		}
		afterPath = decoded
	}

	rawPath := "."
	if params.Path != nil {
		rawPath = *params.Path
	}
	relPath, err := cleanRelativeHomePath(rawPath, true)
	if err != nil {
		h.writeBoxError(w, r, err)
		return
	}

	recursive := false
	if params.Recursive != nil {
		recursive = *params.Recursive
	}

	boxPath := relPath
	if boxPath == "." {
		boxPath = ""
	}

	tenantCtx := ports.WithAccount(ctx, principal.AccountID)
	listRes, err := box.Files().List(tenantCtx, ports.FileListRequest{
		Path:      boxPath,
		Recursive: recursive,
	})
	if err != nil {
		h.logOutcome(ctx, principal.AccountID, "", "", "files_list_failed")
		h.writeBoxError(w, r, err)
		return
	}

	var entries []ports.FileEntry
	if listRes != nil {
		entries = listRes.Entries
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})

	filtered := make([]gen.ComputerFileEntry, 0, len(entries))
	for _, e := range entries {
		normPath := normalizeBoxEntryPath(e.Path)
		if afterPath != "" && normPath <= afterPath {
			continue
		}
		filtered = append(filtered, gen.ComputerFileEntry{
			Path:    normPath,
			Name:    e.Name,
			IsDir:   e.IsDir,
			Size:    e.Size,
			Mode:    formatOctalMode(e.Mode, e.IsDir),
			ModTime: e.ModTime.UTC(),
		})
	}

	limit := page.Limit
	nextCursor := ""
	if len(filtered) > limit {
		nextCursor = httpx.EncodeCursor(filtered[limit-1].Path)
		filtered = filtered[:limit]
	}

	var resp gen.ListComputerFiles200JSONResponse
	resp.Body.Items = filtered
	resp.Body.Path = strPtr(relPath)
	if nextCursor != "" {
		resp.Body.NextCursor = strPtr(nextCursor)
		httpx.WriteNextLink(w, r, nextCursor)
	}

	h.logOutcome(ctx, principal.AccountID, "", "", "files_listed")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// ReadComputerFile handles GET /api/v1/computers/{computerId}/files/content.
func (h *Handler) ReadComputerFile(w http.ResponseWriter, r *http.Request, computerId string, params gen.ReadComputerFileParams) {
	ctx, span := h.startSpan(r.Context(), "computerctl.read_file", attribute.String("op", "readComputerFile"))
	defer span.End()
	r = r.WithContext(ctx)

	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}
	if !h.requireControlOrWrite403(w, r, principal, "readComputerFile") {
		return
	}

	comp, ok := h.lookupComputer(w, r, principal, computerId, "control")
	if !ok {
		return
	}
	box, ok := h.resolveBox(w, r, principal, comp)
	if !ok {
		return
	}

	rawPath := ""
	if params.Path != nil {
		rawPath = *params.Path
	}
	relPath, err := cleanRelativeHomePath(rawPath, false)
	if err != nil {
		h.writeBoxError(w, r, err)
		return
	}

	var offset, limit int64
	if params.Offset != nil {
		if *params.Offset < 0 {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("offset must be non-negative"))
			return
		}
		offset = *params.Offset
	}
	if params.Limit != nil {
		if *params.Limit <= 0 {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("limit must be positive"))
			return
		}
		if *params.Limit > ports.BoxMaxFileBytes {
			httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, codeFileTooLarge, ports.ErrBoxFileTooLarge)
			return
		}
		limit = *params.Limit
	}

	requestedEncoding := ""
	if params.Encoding != nil {
		switch *params.Encoding {
		case gen.ReadComputerFileParamsEncodingUtf8:
			requestedEncoding = "utf8"
		case gen.ReadComputerFileParamsEncodingBase64:
			requestedEncoding = "base64"
		default:
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("encoding must be 'utf8' or 'base64'"))
			return
		}
	}

	tenantCtx := ports.WithAccount(ctx, principal.AccountID)
	res, err := box.Files().Read(tenantCtx, ports.FileReadRequest{
		Path:   relPath,
		Offset: offset,
		Limit:  limit,
	})
	if err != nil {
		h.logOutcome(ctx, principal.AccountID, "", "", "file_read_failed")
		h.writeBoxError(w, r, err)
		return
	}

	var (
		enc     gen.ComputerFileContentEncoding
		content string
	)
	if requestedEncoding == "base64" || (requestedEncoding == "" && !utf8.Valid(res.Data)) {
		enc = gen.ComputerFileContentEncodingBase64
		content = base64.StdEncoding.EncodeToString(res.Data)
	} else {
		enc = gen.ComputerFileContentEncodingUtf8
		content = string(res.Data)
	}

	truncated := !res.EOF && limit > 0
	offVal := offset
	resp := gen.ComputerFileContent{
		ComputerId: comp.ID,
		Path:       relPath,
		Encoding:   enc,
		Content:    content,
		Size:       res.Size,
		Offset:     &offVal,
		Truncated:  &truncated,
		Eof:        res.EOF,
	}

	// Never log file content.
	h.logOutcome(ctx, principal.AccountID, "", "", "file_read")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// WriteComputerFile handles PUT /api/v1/computers/{computerId}/files/content.
func (h *Handler) WriteComputerFile(w http.ResponseWriter, r *http.Request, computerId string, _ gen.WriteComputerFileParams) {
	ctx, span := h.startSpan(r.Context(), "computerctl.write_file", attribute.String("op", "writeComputerFile"))
	defer span.End()
	r = r.WithContext(ctx)

	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}
	if !h.requireControlOrWrite403(w, r, principal, "writeComputerFile") {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		comp, ok := h.lookupComputer(w, r, principal, computerId, "control")
		if !ok {
			return
		}
		box, ok := h.resolveBox(w, r, principal, comp)
		if !ok {
			return
		}

		var body gen.WriteComputerFileRequest
		if err := decodeOptionalJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		rawPath := ""
		if body.Path != nil {
			rawPath = *body.Path
		}
		relPath, err := cleanRelativeHomePath(rawPath, false)
		if err != nil {
			h.writeBoxError(w, r, err)
			return
		}

		rawContent := ""
		if body.Content != nil {
			rawContent = *body.Content
		}
		enc := gen.WriteComputerFileRequestEncodingUtf8
		if body.Encoding != nil && *body.Encoding != "" {
			enc = *body.Encoding
		}

		var data []byte
		switch enc {
		case gen.WriteComputerFileRequestEncodingUtf8:
			data = []byte(rawContent)
		case gen.WriteComputerFileRequestEncodingBase64:
			decoded, decErr := base64.StdEncoding.DecodeString(rawContent)
			if decErr != nil {
				httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid base64 content"))
				return
			}
			data = decoded
		default:
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("encoding must be 'utf8' or 'base64'"))
			return
		}

		if int64(len(data)) > ports.BoxMaxFileBytes {
			httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, codeFileTooLarge, ports.ErrBoxFileTooLarge)
			return
		}

		mode := uint32(defaultFileMode)
		if body.Mode != nil && strings.TrimSpace(*body.Mode) != "" {
			parsed, pErr := strconv.ParseUint(strings.TrimSpace(*body.Mode), 8, 32)
			if pErr != nil || parsed > 0o777 {
				httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, errors.New("mode must be an octal permission string such as 0644"))
				return
			}
			mode = uint32(parsed)
		}

		createParents := false
		if body.CreateParents != nil {
			createParents = *body.CreateParents
		}

		tenantCtx := ports.WithAccount(r.Context(), principal.AccountID)

		// Enforce F2 Policy.Decide BEFORE auditing and writing the file.
		if !h.requirePolicyOrWriteError(w, r, principal, "", "computer.file.write", ports.ActionKindChange, fmt.Sprintf("computer:%s/file:%s", comp.ID, relPath), map[string]string{
			"computer_id": comp.ID,
			"path":        sanitizeAuditTarget(relPath),
		}) {
			return
		}

		// Fail-closed: record hash-chained audit row BEFORE writing the file.
		// Never include file content in the audit record.
		auditID, auditErr := h.recordAudit(tenantCtx, AuditEvent{
			AccountID: principal.AccountID,
			Actor:     sanitizeActor(principal.Subject),
			Action:    "computer.file.write",
			Kind:      "change",
			Target:    fmt.Sprintf("computer:%s/file:%s", comp.ID, relPath),
			Outcome:   "allow",
		})
		if auditErr != nil {
			h.logOutcome(r.Context(), principal.AccountID, "", "", "audit_failed")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, ErrAuditUnavailable)
			return
		}

		res, err := box.Files().Write(tenantCtx, ports.FileWriteRequest{
			Path:          relPath,
			Data:          data,
			Mode:          mode,
			CreateParents: createParents,
		})
		if err != nil {
			h.logOutcome(r.Context(), principal.AccountID, "", "", "file_write_failed")
			h.writeBoxError(w, r, err)
			return
		}

		bytesWritten := int64(len(data))
		if res != nil && res.BytesWritten > 0 {
			bytesWritten = res.BytesWritten
		}
		modeStr := fmt.Sprintf("%04o", mode)
		resp := gen.ComputerFileWriteResponse{
			ComputerId:   comp.ID,
			Path:         relPath,
			BytesWritten: bytesWritten,
			Mode:         &modeStr,
			AuditEventId: strPtr(auditID),
		}

		h.logOutcome(r.Context(), principal.AccountID, "", "", "file_written")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// ListComputerProcesses handles GET /api/v1/computers/{computerId}/processes.
func (h *Handler) ListComputerProcesses(w http.ResponseWriter, r *http.Request, computerId string, _ gen.ListComputerProcessesParams) {
	ctx, span := h.startSpan(r.Context(), "computerctl.list_processes", attribute.String("op", "listComputerProcesses"))
	defer span.End()
	r = r.WithContext(ctx)

	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}
	if !h.requireControlOrWrite403(w, r, principal, "listComputerProcesses") {
		return
	}

	comp, ok := h.lookupComputer(w, r, principal, computerId, "control")
	if !ok {
		return
	}
	if !isComputerControllableState(comp.State) {
		h.logOutcome(ctx, principal.AccountID, "", "", "computer_not_running")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, codeComputerNotRunning, ports.ErrComputerNotRunning)
		return
	}
	if h.processes == nil {
		h.logOutcome(ctx, principal.AccountID, "", "", "process_provider_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, codeComputerNotRunning, ErrCompanionOffline)
		return
	}

	page, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	afterPID := int32(0)
	if page.Cursor != "" {
		decoded, decErr := httpx.DecodeCursor(page.Cursor)
		if decErr != nil {
			httpx.FromError(w, r, decErr)
			return
		}
		parsed, pErr := strconv.ParseInt(decoded, 10, 32)
		if pErr != nil || parsed < 0 {
			httpx.FromError(w, r, httpx.ErrInvalidCursor)
			return
		}
		afterPID = int32(parsed)
	}

	tenantCtx := ports.WithAccount(ctx, principal.AccountID)
	procs, err := h.processes.ListProcesses(tenantCtx, comp)
	if err != nil {
		h.logOutcome(ctx, principal.AccountID, "", "", "processes_list_failed")
		h.writeBoxError(w, r, err)
		return
	}

	sort.Slice(procs, func(i, j int) bool {
		return procs[i].Pid < procs[j].Pid
	})

	filtered := make([]gen.ComputerProcess, 0, len(procs))
	for _, proc := range procs {
		if afterPID > 0 && proc.Pid <= afterPID {
			continue
		}
		proc.Command = scrubProcessCommand(proc.Command)
		filtered = append(filtered, proc)
	}

	limit := page.Limit
	nextCursor := ""
	if len(filtered) > limit {
		nextCursor = httpx.EncodeCursor(strconv.Itoa(int(filtered[limit-1].Pid)))
		filtered = filtered[:limit]
	}

	var resp gen.ListComputerProcesses200JSONResponse
	resp.Body.Items = filtered
	if nextCursor != "" {
		resp.Body.NextCursor = strPtr(nextCursor)
		httpx.WriteNextLink(w, r, nextCursor)
	}

	h.logOutcome(ctx, principal.AccountID, "", "", "processes_listed")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// KillComputerProcess handles POST /api/v1/computers/{computerId}/processes/{pid}/kill.
func (h *Handler) KillComputerProcess(w http.ResponseWriter, r *http.Request, computerId string, pidStr string, _ gen.KillComputerProcessParams) {
	ctx, span := h.startSpan(r.Context(), "computerctl.kill_process", attribute.String("op", "killComputerProcess"))
	defer span.End()
	r = r.WithContext(ctx)

	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}
	if !h.requireControlOrWrite403(w, r, principal, "killComputerProcess") {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		comp, ok := h.lookupComputer(w, r, principal, computerId, "control")
		if !ok {
			return
		}
		if !isComputerControllableState(comp.State) {
			h.logOutcome(r.Context(), principal.AccountID, "", "", "computer_not_running")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, codeComputerNotRunning, ports.ErrComputerNotRunning)
			return
		}
		if h.processes == nil {
			h.logOutcome(r.Context(), principal.AccountID, "", "", "process_provider_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, codeComputerNotRunning, ErrCompanionOffline)
			return
		}

		parsedPID, err := strconv.ParseInt(strings.TrimSpace(pidStr), 10, 32)
		if err != nil || parsedPID <= 0 {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, ErrInvalidPID)
			return
		}
		if parsedPID == 1 {
			httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, ErrProtectedPID)
			return
		}
		pid := int32(parsedPID)

		var body gen.KillComputerProcessRequest
		if err := decodeOptionalJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		sig := defaultSignal
		if body.Signal != nil && strings.TrimSpace(string(*body.Signal)) != "" {
			sig = strings.ToUpper(strings.TrimSpace(string(*body.Signal)))
			sig = strings.TrimPrefix(sig, "SIG")
		}
		if _, ok := allowedSignals[sig]; !ok {
			httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, ErrInvalidSignal)
			return
		}

		tenantCtx := ports.WithAccount(r.Context(), principal.AccountID)

		// Enforce F2 Policy.Decide BEFORE auditing and signaling the process.
		if !h.requirePolicyOrWriteError(w, r, principal, "", "computer.process.kill", ports.ActionKindChange, fmt.Sprintf("computer:%s/pid:%d/sig:%s", comp.ID, pid, sig), map[string]string{
			"computer_id": comp.ID,
			"pid":         strconv.Itoa(int(pid)),
			"signal":      sig,
		}) {
			return
		}

		// Fail-closed: persist hash-chained audit row BEFORE signaling the process.
		auditID, auditErr := h.recordAudit(tenantCtx, AuditEvent{
			AccountID: principal.AccountID,
			Actor:     sanitizeActor(principal.Subject),
			Action:    "computer.process.kill",
			Kind:      "change",
			Target:    fmt.Sprintf("computer:%s/pid:%d/sig:%s", comp.ID, pid, sig),
			Outcome:   "allow",
		})
		if auditErr != nil {
			h.logOutcome(r.Context(), principal.AccountID, "", "", "audit_failed")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, ErrAuditUnavailable)
			return
		}

		if err := h.processes.KillProcess(tenantCtx, comp, pid, sig); err != nil {
			h.logOutcome(r.Context(), principal.AccountID, "", "", "process_kill_failed")
			h.writeBoxError(w, r, err)
			return
		}

		resp := gen.ComputerProcessKillResponse{
			ComputerId:   comp.ID,
			Pid:          pid,
			Signal:       sig,
			Killed:       true,
			AuditEventId: strPtr(auditID),
		}

		h.logOutcome(r.Context(), principal.AccountID, "", "", "process_killed")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

func normalizeBoxEntryPath(p string) string {
	trimmed := strings.TrimSpace(p)
	home := strings.TrimRight(ports.BoxHomeDir, "/") + "/"
	trimmed = strings.TrimPrefix(trimmed, home)
	trimmed = strings.TrimPrefix(trimmed, "/")
	return trimmed
}

func formatOctalMode(mode uint32, isDir bool) string {
	if mode == 0 {
		if isDir {
			mode = 0o755
		} else {
			mode = defaultFileMode
		}
	}
	return fmt.Sprintf("%04o", mode&0o7777)
}

func scrubProcessCommand(cmd string) string {
	return scrubSecretText(cmd)
}

// boxProcessProvider implements ProcessProvider on top of any ports.Box via
// ports.Box.Exec (ps / kill) with strict argument allowlisting.
type boxProcessProvider struct {
	boxes BoxResolver
}

func newBoxProcessProvider(boxes BoxResolver) *boxProcessProvider {
	return &boxProcessProvider{boxes: boxes}
}

func (p *boxProcessProvider) ListProcesses(ctx context.Context, comp computers.Computer) ([]gen.ComputerProcess, error) {
	box, err := p.boxes.ResolveBox(ctx, comp)
	if err != nil {
		return nil, err
	}
	stdout, _, res, err := execBuffered(ctx, box, ports.ExecRequest{
		Argv: []string{"ps", "-eo", "pid=,ppid=,user=,stat=,pcpu=,rss=,args="},
		Cwd:  ports.BoxHomeDir,
	})
	if err != nil {
		return nil, err
	}
	if res != nil && res.ExitCode != 0 {
		return nil, fmt.Errorf("ps failed with exit code %d", res.ExitCode)
	}
	return parsePSOutput(string(stdout)), nil
}

func (p *boxProcessProvider) KillProcess(ctx context.Context, comp computers.Computer, pid int32, signal string) error {
	if pid <= 1 {
		return ErrProtectedPID
	}
	if _, ok := allowedSignals[signal]; !ok {
		return ErrInvalidSignal
	}
	box, err := p.boxes.ResolveBox(ctx, comp)
	if err != nil {
		return err
	}
	_, stderr, res, err := execBuffered(ctx, box, ports.ExecRequest{
		Argv: []string{"kill", "-s", signal, strconv.Itoa(int(pid))},
		Cwd:  ports.BoxHomeDir,
	})
	if err != nil {
		return err
	}
	if res != nil && res.ExitCode != 0 {
		stderrLower := strings.ToLower(string(stderr))
		if strings.Contains(stderrLower, "no such process") {
			return ports.ErrNotFound
		}
		if strings.Contains(stderrLower, "not permitted") || strings.Contains(stderrLower, "permission denied") {
			return ports.ErrBoxForbidden
		}
		return fmt.Errorf("kill failed with exit code %d", res.ExitCode)
	}
	return nil
}

// parsePSOutput parses `ps -eo pid=,ppid=,user=,stat=,pcpu=,rss=,args=` lines
// into generated gen.ComputerProcess items.
func parsePSOutput(raw string) []gen.ComputerProcess {
	lines := strings.Split(raw, "\n")
	out := make([]gen.ComputerProcess, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		fields := splitNFields(trimmed, 7)
		if len(fields) < 7 {
			continue
		}
		pidVal, err := strconv.ParseInt(fields[0], 10, 32)
		if err != nil || pidVal <= 0 {
			continue
		}
		ppidVal, _ := strconv.ParseInt(fields[1], 10, 32)
		ppid := int32(ppidVal)
		user := fields[2]
		state := fields[3]
		cpuVal, _ := strconv.ParseFloat(fields[4], 64)
		rssKB, _ := strconv.ParseInt(fields[5], 10, 64)
		rssBytes := rssKB * 1024
		cmd := scrubProcessCommand(fields[6])

		out = append(out, gen.ComputerProcess{
			Pid:        int32(pidVal),
			Ppid:       &ppid,
			User:       user,
			State:      &state,
			CpuPercent: &cpuVal,
			RssBytes:   &rssBytes,
			Command:    cmd,
		})
	}
	return out
}

func splitNFields(s string, n int) []string {
	if n <= 1 {
		return []string{strings.TrimSpace(s)}
	}
	out := make([]string, 0, n)
	rest := strings.TrimSpace(s)
	for len(out) < n-1 {
		if rest == "" {
			return out
		}
		i := strings.IndexAny(rest, " \t")
		if i < 0 {
			out = append(out, rest)
			return out
		}
		out = append(out, rest[:i])
		rest = strings.TrimLeft(rest[i:], " \t")
	}
	if rest != "" {
		out = append(out, rest)
	}
	return out
}
