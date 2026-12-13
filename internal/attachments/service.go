// Package attachments implements CR-018 task attachments in/out across runs,
// conversations, and scheduled routines (D-081, F36) backed by content-addressed
// blobs (`ports.Blobs`) and `internal/store/attachments`.
package attachments

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"path/filepath"
	"strings"
	"unicode"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	attstore "github.com/hugo-ai/hugo/internal/store/attachments"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	// DefaultMaxAttachmentBytes caps single attachment uploads/links (50 MiB).
	DefaultMaxAttachmentBytes int64 = 50 << 20

	// MaxFilenameBytes bounds sanitized attachment filenames.
	MaxFilenameBytes = 255

	// MaxLabelBytes bounds optional attachment labels.
	MaxLabelBytes = 200

	// MaxStandingRoutineAttachments mirrors the OpenAPI limit on routine standing inputs.
	MaxStandingRoutineAttachments = attstore.MaxStandingRoutineAttachments
)

// ValidationError carries an RFC 9457 JSON pointer for HTTP 422 responses.
type ValidationError struct {
	Pointer string
	Message string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("attachments: validation failed (%s): %s", e.Pointer, e.Message)
}

func (e *ValidationError) Unwrap() error { return ports.ErrInvalidInput }

// SignedDownloadSigner optionally signs a short-lived GET redirect URL for a blob.
type SignedDownloadSigner interface {
	SignedDownloadURL(ctx context.Context, accountID, sha256Hex, contentDisposition string) (string, error)
}

// Config configures an attachments Service.
type Config struct {
	Store              *attstore.Store
	Blobs              ports.Blobs
	Bus                ports.Bus
	Clock              ports.Clock
	Telemetry          *telemetry.Providers
	Logger             *slog.Logger
	MaxAttachmentBytes int64
	DownloadSigner     SignedDownloadSigner
	// RequireBlobExists rejects link requests whose sha256 is not present in Blobs.
	// Enabled automatically when Blobs != nil unless SkipBlobExistenceCheck is true.
	SkipBlobExistenceCheck bool
}

// Service implements attachment management, routine standing inputs/outputs,
// safe download streaming, and the `collab.AttachmentStore` port.
type Service struct {
	store          *attstore.Store
	blobs          ports.Blobs
	bus            ports.Bus
	clock          ports.Clock
	telemetry      *telemetry.Providers
	logger         *slog.Logger
	tracer         trace.Tracer
	bytesCounter   telemetry.Int64Counter
	maxBytes       int64
	downloadSigner SignedDownloadSigner
	skipBlobCheck  bool
}

var _ collab.AttachmentStore = (*Service)(nil)

// NewService constructs a Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: attachments store is required", ports.ErrInvalidInput)
	}
	maxBytes := cfg.MaxAttachmentBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxAttachmentBytes
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	l := cfg.Logger
	if l == nil {
		l = slog.Default()
	}

	var tracer trace.Tracer
	var bytesCounter telemetry.Int64Counter
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
		if cfg.Telemetry.Instruments != nil {
			bytesCounter = cfg.Telemetry.Instruments.AttachmentsBytes
		}
	}
	if tracer == nil {
		tracer = otel.Tracer(telemetry.InstrumentationName)
	}

	return &Service{
		store:          cfg.Store,
		blobs:          cfg.Blobs,
		bus:            cfg.Bus,
		clock:          clk,
		telemetry:      cfg.Telemetry,
		logger:         l,
		tracer:         tracer,
		bytesCounter:   bytesCounter,
		maxBytes:       maxBytes,
		downloadSigner: cfg.DownloadSigner,
		skipBlobCheck:  cfg.SkipBlobExistenceCheck,
	}, nil
}

// MaxBytes returns the configured maximum attachment size in bytes.
func (s *Service) MaxBytes() int64 { return s.maxBytes }

// Actor identifies who created an attachment link.
type Actor struct {
	Kind string // "user" | "bot" | "system"
	ID   string
}

// LinkInput describes an uploaded blob being linked as a task attachment.
type LinkInput struct {
	SHA256    string
	Filename  string
	MimeType  string
	SizeBytes int64
	Role      string
	Label     *string
}

// DownloadResult holds either a verified byte stream or a signed redirect URL.
type DownloadResult struct {
	Attachment         attstore.TaskAttachment
	Body               io.ReadCloser
	ContentLength      int64
	ContentDisposition string
	SafeContentType    string
	RedirectURL        string
}

// ContentResult holds an attachment record and its SHA-256-verified bytes read
// directly from Blobs without invoking DownloadSigner redirects.
type ContentResult struct {
	Attachment attstore.TaskAttachment
	Body       io.ReadCloser
	Size       int64
}

// IsTrustedUpload reports whether an attachment from (source, actorKind) is
// trusted (untainted) per D-081: person uploads are trusted; everything else
// taints the run.
func IsTrustedUpload(source, actorKind string) bool {
	return actorKind == "user" && (source == "user" || source == "routine_context")
}

// SanitizeFilename strips directory traversal, CR/LF, NUL, and control chars so
// filenames are safe for Content-Disposition headers and workspace paths.
func SanitizeFilename(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Replace backslashes before taking Base so Windows paths cannot traverse.
	s = strings.ReplaceAll(s, "\\", "/")
	s = filepath.Base(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '"' || r == '/' || r == '\\' || !unicode.IsPrint(r) {
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.TrimSpace(b.String())
	if clean == "" || clean == "." || clean == ".." {
		return ""
	}
	if len(clean) > MaxFilenameBytes {
		clean = clean[:MaxFilenameBytes]
	}
	return clean
}

// SafeContentDisposition returns a forced-download Content-Disposition header
// value with a sanitized filename. Untrusted HTML/SVG is never rendered inline.
func SafeContentDisposition(filename string) string {
	clean := SanitizeFilename(filename)
	if clean == "" {
		clean = "attachment.bin"
	}
	return mime.FormatMediaType("attachment", map[string]string{"filename": clean})
}

// SafeDownloadContentType forces dangerous active-content types (HTML, XHTML,
// SVG, JavaScript) to application/octet-stream so downloads are never inlined.
func SafeDownloadContentType(mimeType string) string {
	mt := strings.ToLower(strings.TrimSpace(mimeType))
	if idx := strings.IndexByte(mt, ';'); idx >= 0 {
		mt = strings.TrimSpace(mt[:idx])
	}
	switch mt {
	case "", "text/html", "application/xhtml+xml", "image/svg+xml",
		"text/javascript", "application/javascript", "application/x-javascript",
		"text/xml", "application/xml":
		return "application/octet-stream"
	default:
		return "application/octet-stream"
	}
}

func (s *Service) validateLinkInput(in LinkInput, prefix string) (sanitizedName string, role string, err error) {
	if !ports.IsValidSHA256(strings.ToLower(strings.TrimSpace(in.SHA256))) {
		return "", "", &ValidationError{
			Pointer: prefix + "/sha256",
			Message: "sha256 must be a 64-character lowercase hex SHA-256 digest",
		}
	}
	if in.SizeBytes <= 0 {
		return "", "", &ValidationError{
			Pointer: prefix + "/size_bytes",
			Message: "size_bytes must be greater than 0",
		}
	}
	if in.SizeBytes > s.maxBytes {
		return "", "", &ValidationError{
			Pointer: prefix + "/size_bytes",
			Message: fmt.Sprintf("size_bytes exceeds maximum allowed attachment size (%d bytes)", s.maxBytes),
		}
	}
	sanitizedName = SanitizeFilename(in.Filename)
	if sanitizedName == "" {
		return "", "", &ValidationError{
			Pointer: prefix + "/filename",
			Message: "filename must be a non-empty valid filename",
		}
	}
	if strings.TrimSpace(in.MimeType) == "" || len(in.MimeType) > 255 {
		return "", "", &ValidationError{
			Pointer: prefix + "/mime_type",
			Message: "mime_type is required",
		}
	}
	if in.Label != nil && len(*in.Label) > MaxLabelBytes {
		return "", "", &ValidationError{
			Pointer: prefix + "/label",
			Message: fmt.Sprintf("label exceeds %d characters", MaxLabelBytes),
		}
	}
	role = strings.TrimSpace(in.Role)
	if role == "" {
		role = "input"
	}
	switch role {
	case "input", "artifact", "report", "screenshot", "tool_result", "export", "transfer_bundle":
	default:
		return "", "", &ValidationError{
			Pointer: prefix + "/role",
			Message: fmt.Sprintf("unsupported attachment role %q", role),
		}
	}
	return sanitizedName, role, nil
}

func (s *Service) checkBlobExists(ctx context.Context, sha string) error {
	if s.blobs == nil || s.skipBlobCheck {
		return nil
	}
	ok, err := s.blobs.Exists(ctx, sha)
	if err != nil {
		return fmt.Errorf("attachments: check blob: %w", err)
	}
	if !ok {
		return &ValidationError{
			Pointer: "/sha256",
			Message: "referenced blob has not been uploaded for this account",
		}
	}
	return nil
}

func (s *Service) recordMetricAndEvent(ctx context.Context, att attstore.TaskAttachment) {
	s.bytesCounter.Add(ctx, att.SizeBytes,
		attribute.String("direction", att.Direction),
		attribute.String("source", att.Source),
	)
	s.emitAttachmentAdded(ctx, att)
	if s.logger != nil {
		s.logger.InfoContext(ctx, "attachments.created",
			"account_id", att.AccountID,
			"bot_id", deref(att.BotID),
			"run_id", deref(att.RunID),
			"attachment_id", att.ID,
			"direction", att.Direction,
			"source", att.Source,
			"size_bytes", att.SizeBytes,
			"tainted", att.Tainted,
		)
	}
}

// List returns paginated tenant-scoped attachments.
func (s *Service) List(ctx context.Context, filter attstore.ListFilter) (attstore.ListPage, error) {
	ctx, span := s.tracer.Start(ctx, "attachments.list")
	defer span.End()

	page, err := s.store.List(ctx, filter)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return attstore.ListPage{}, err
	}
	return page, nil
}

// Get returns one tenant-scoped attachment.
func (s *Service) Get(ctx context.Context, id string) (attstore.TaskAttachment, error) {
	ctx, span := s.tracer.Start(ctx, "attachments.get")
	defer span.End()

	att, err := s.store.Get(ctx, id)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return attstore.TaskAttachment{}, err
	}
	return att, nil
}

// Delete soft-deletes an attachment link within the caller's tenant.
func (s *Service) Delete(ctx context.Context, id string) error {
	ctx, span := s.tracer.Start(ctx, "attachments.delete")
	defer span.End()

	if err := s.store.SoftDelete(ctx, id); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	return nil
}

// ReadContent fetches and SHA-256-verifies an attachment's blob directly from
// Blobs without consulting DownloadSigner (for internal tool readers and prompt slots).
// When maxBytes > 0, the returned reader yields at most maxBytes bytes after
// full-blob integrity verification.
func (s *Service) ReadContent(ctx context.Context, id string, maxBytes int64) (ContentResult, error) {
	ctx, span := s.tracer.Start(ctx, "attachments.read_content")
	defer span.End()

	att, err := s.store.Get(ctx, id)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return ContentResult{}, err
	}
	data, size, err := s.readVerified(ctx, att)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return ContentResult{}, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		data = data[:maxBytes]
	}
	return ContentResult{
		Attachment: att,
		Body:       io.NopCloser(bytes.NewReader(data)),
		Size:       size,
	}, nil
}

func (s *Service) readVerified(ctx context.Context, att attstore.TaskAttachment) ([]byte, int64, error) {
	if s.blobs == nil {
		return nil, 0, fmt.Errorf("attachments: blob store unavailable")
	}
	rc, info, err := s.blobs.Get(ctx, att.BlobSHA256)
	if err != nil {
		return nil, 0, err
	}
	data, readErr := io.ReadAll(io.LimitReader(rc, s.maxBytes+1))
	_ = rc.Close()
	if readErr != nil {
		return nil, 0, fmt.Errorf("attachments: read blob: %w", readErr)
	}
	if int64(len(data)) > s.maxBytes {
		return nil, 0, &ValidationError{Pointer: "/size_bytes", Message: "blob exceeds maximum attachment size"}
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != att.BlobSHA256 {
		return nil, 0, ports.ErrDigestMismatch
	}
	contentLen := info.Size
	if contentLen <= 0 {
		contentLen = int64(len(data))
	}
	return data, contentLen, nil
}

// Download streams an attachment's blob bytes with SHA-256 verification and
// safe forced-download headers, or returns a signed redirect URL if configured.
func (s *Service) Download(ctx context.Context, id string) (DownloadResult, error) {
	ctx, span := s.tracer.Start(ctx, "attachments.download")
	defer span.End()

	att, err := s.store.Get(ctx, id)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return DownloadResult{}, err
	}

	disp := SafeContentDisposition(att.Filename)
	safeCT := SafeDownloadContentType(att.MimeType)

	if s.downloadSigner != nil {
		u, signErr := s.downloadSigner.SignedDownloadURL(ctx, att.AccountID, att.BlobSHA256, disp)
		if signErr == nil && strings.TrimSpace(u) != "" {
			return DownloadResult{
				Attachment:         att,
				ContentDisposition: disp,
				SafeContentType:    safeCT,
				RedirectURL:        u,
			}, nil
		}
	}

	data, contentLen, err := s.readVerified(ctx, att)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return DownloadResult{}, err
	}
	return DownloadResult{
		Attachment:         att,
		Body:               io.NopCloser(bytes.NewReader(data)),
		ContentLength:      contentLen,
		ContentDisposition: disp,
		SafeContentType:    safeCT,
	}, nil
}

// ListRunAttachments verifies the run belongs to the caller's tenant and lists its attachments.
func (s *Service) ListRunAttachments(ctx context.Context, runID, direction, cursor string, limit int) (attstore.ListPage, error) {
	ctx, span := s.tracer.Start(ctx, "attachments.list_run")
	defer span.End()

	if _, err := s.store.ResolveRun(ctx, runID); err != nil {
		return attstore.ListPage{}, err
	}
	return s.store.List(ctx, attstore.ListFilter{
		RunID:     runID,
		Direction: direction,
		Cursor:    cursor,
		Limit:     limit,
	})
}

// AddRunAttachment links an uploaded blob to a run as an input attachment.
func (s *Service) AddRunAttachment(ctx context.Context, runID string, in LinkInput, actor Actor) (attstore.TaskAttachment, error) {
	ctx, span := s.tracer.Start(ctx, "attachments.add_run")
	defer span.End()

	runRef, err := s.store.ResolveRun(ctx, runID)
	if err != nil {
		return attstore.TaskAttachment{}, err
	}
	cleanName, role, err := s.validateLinkInput(in, "")
	if err != nil {
		return attstore.TaskAttachment{}, err
	}
	sha := strings.ToLower(strings.TrimSpace(in.SHA256))
	if err := s.checkBlobExists(ctx, sha); err != nil {
		return attstore.TaskAttachment{}, err
	}

	source := "user"
	if actor.Kind != "user" {
		source = "tool"
	}
	tainted := !IsTrustedUpload(source, actor.Kind)

	var convID *string
	if runRef.ConversationID != "" {
		c := runRef.ConversationID
		convID = &c
	}
	botID := runRef.BotID
	rid := runRef.ID

	att, err := s.store.Create(ctx, attstore.TaskAttachment{
		BotID:          &botID,
		RunID:          &rid,
		ConversationID: convID,
		Direction:      "input",
		Role:           role,
		Source:         source,
		BlobSHA256:     sha,
		Filename:       cleanName,
		MimeType:       strings.TrimSpace(in.MimeType),
		SizeBytes:      in.SizeBytes,
		Label:          in.Label,
		Standing:       false,
		Tainted:        tainted,
		CreatedByKind:  actor.Kind,
		CreatedByID:    actor.ID,
		CreatedAt:      s.clock.Now().UTC(),
	})
	if err != nil {
		return attstore.TaskAttachment{}, err
	}
	s.recordMetricAndEvent(ctx, att)
	return att, nil
}

// AddConversationAttachment links an uploaded blob to a conversation for the next turn.
func (s *Service) AddConversationAttachment(ctx context.Context, conversationID string, in LinkInput, actor Actor) (attstore.TaskAttachment, error) {
	ctx, span := s.tracer.Start(ctx, "attachments.add_conversation")
	defer span.End()

	convRef, err := s.store.ResolveConversation(ctx, conversationID)
	if err != nil {
		return attstore.TaskAttachment{}, err
	}
	cleanName, role, err := s.validateLinkInput(in, "")
	if err != nil {
		return attstore.TaskAttachment{}, err
	}
	sha := strings.ToLower(strings.TrimSpace(in.SHA256))
	if err := s.checkBlobExists(ctx, sha); err != nil {
		return attstore.TaskAttachment{}, err
	}

	source := "user"
	if actor.Kind != "user" {
		source = "tool"
	}
	tainted := !IsTrustedUpload(source, actor.Kind)

	cid := convRef.ID
	var botID *string
	if convRef.BotID != "" {
		b := convRef.BotID
		botID = &b
	}

	att, err := s.store.Create(ctx, attstore.TaskAttachment{
		BotID:          botID,
		ConversationID: &cid,
		Direction:      "input",
		Role:           role,
		Source:         source,
		BlobSHA256:     sha,
		Filename:       cleanName,
		MimeType:       strings.TrimSpace(in.MimeType),
		SizeBytes:      in.SizeBytes,
		Label:          in.Label,
		Standing:       false,
		Tainted:        tainted,
		CreatedByKind:  actor.Kind,
		CreatedByID:    actor.ID,
		CreatedAt:      s.clock.Now().UTC(),
	})
	if err != nil {
		return attstore.TaskAttachment{}, err
	}
	s.recordMetricAndEvent(ctx, att)
	return att, nil
}

// ListRoutineAttachments lists standing input attachments and produced output artifacts of a routine.
func (s *Service) ListRoutineAttachments(ctx context.Context, routineID, direction, cursor string, limit int) (attstore.ListPage, error) {
	ctx, span := s.tracer.Start(ctx, "attachments.list_routine")
	defer span.End()

	if _, err := s.store.ResolveRoutine(ctx, routineID); err != nil {
		return attstore.ListPage{}, err
	}
	return s.store.List(ctx, attstore.ListFilter{
		RoutineID: routineID,
		Direction: direction,
		Cursor:    cursor,
		Limit:     limit,
	})
}

// PutRoutineAttachments atomically replaces a routine's standing input attachments (max 20).
func (s *Service) PutRoutineAttachments(ctx context.Context, routineID string, items []LinkInput, actor Actor) ([]attstore.TaskAttachment, error) {
	ctx, span := s.tracer.Start(ctx, "attachments.put_routine")
	defer span.End()

	rtnRef, err := s.store.ResolveRoutine(ctx, routineID)
	if err != nil {
		return nil, err
	}
	if len(items) > MaxStandingRoutineAttachments {
		return nil, &ValidationError{
			Pointer: "/items",
			Message: fmt.Sprintf("a routine may have at most %d standing input attachments", MaxStandingRoutineAttachments),
		}
	}

	tainted := !IsTrustedUpload("routine_context", actor.Kind)
	now := s.clock.Now().UTC()
	rows := make([]attstore.TaskAttachment, 0, len(items))
	for i, in := range items {
		prefix := fmt.Sprintf("/items/%d", i)
		cleanName, role, err := s.validateLinkInput(in, prefix)
		if err != nil {
			return nil, err
		}
		sha := strings.ToLower(strings.TrimSpace(in.SHA256))
		if err := s.checkBlobExists(ctx, sha); err != nil {
			var ve *ValidationError
			if errors.As(err, &ve) {
				return nil, &ValidationError{Pointer: prefix + "/sha256", Message: ve.Message}
			}
			return nil, err
		}
		rows = append(rows, attstore.TaskAttachment{
			Direction:     "input",
			Role:          role,
			Source:        "routine_context",
			BlobSHA256:    sha,
			Filename:      cleanName,
			MimeType:      strings.TrimSpace(in.MimeType),
			SizeBytes:     in.SizeBytes,
			Label:         in.Label,
			Standing:      true,
			Tainted:       tainted,
			CreatedByKind: actor.Kind,
			CreatedByID:   actor.ID,
			CreatedAt:     now,
		})
	}

	saved, err := s.store.ReplaceRoutineStanding(ctx, rtnRef.ID, rtnRef.BotID, rows)
	if err != nil {
		return nil, err
	}
	for _, att := range saved {
		s.recordMetricAndEvent(ctx, att)
	}
	return saved, nil
}

// ListRoutineStanding returns the active standing inputs for a routine fire.
func (s *Service) ListRoutineStanding(ctx context.Context, routineID string) ([]attstore.TaskAttachment, error) {
	return s.store.ListRoutineStanding(ctx, routineID)
}

// GetRoutineRunOutput returns the settled output of one scheduled routine fire.
func (s *Service) GetRoutineRunOutput(ctx context.Context, routineID, fireID string) (attstore.RoutineRunOutput, error) {
	ctx, span := s.tracer.Start(ctx, "attachments.get_routine_output")
	defer span.End()

	return s.store.GetRoutineRunOutput(ctx, routineID, fireID)
}

// RecordRoutineRunOutput persists the settled output columns of a routine fire.
func (s *Service) RecordRoutineRunOutput(ctx context.Context, out attstore.RoutineRunOutput) error {
	ctx, span := s.tracer.Start(ctx, "attachments.record_routine_output")
	defer span.End()

	return s.store.SaveRoutineRunOutput(ctx, out)
}

// UploadRequest carries raw bytes and metadata for uploading into ports.Blobs and creating an attachment link.
type UploadRequest struct {
	BotID          string
	RunID          string
	ConversationID string
	RoutineID      string
	RoutineFireID  string
	TransferID     string
	Direction      string
	Role           string
	Source         string
	Filename       string
	MimeType       string
	Label          string
	Data           []byte
	Actor          Actor
}

// UploadAndAttach writes Data into ports.Blobs, validates size/filename, and
// persists the corresponding task_attachments link row.
func (s *Service) UploadAndAttach(ctx context.Context, req UploadRequest) (attstore.TaskAttachment, error) {
	ctx, span := s.tracer.Start(ctx, "attachments.upload_and_attach")
	defer span.End()

	if int64(len(req.Data)) <= 0 {
		return attstore.TaskAttachment{}, &ValidationError{Pointer: "/size_bytes", Message: "attachment content must not be empty"}
	}
	if int64(len(req.Data)) > s.maxBytes {
		return attstore.TaskAttachment{}, &ValidationError{
			Pointer: "/size_bytes",
			Message: fmt.Sprintf("attachment exceeds maximum size (%d bytes)", s.maxBytes),
		}
	}
	cleanName := SanitizeFilename(req.Filename)
	if cleanName == "" {
		return attstore.TaskAttachment{}, &ValidationError{Pointer: "/filename", Message: "filename is required"}
	}
	mt := strings.TrimSpace(req.MimeType)
	if mt == "" {
		mt = "application/octet-stream"
	}
	dir := strings.TrimSpace(req.Direction)
	if dir == "" {
		dir = "output"
	}
	role := strings.TrimSpace(req.Role)
	if role == "" {
		if dir == "input" {
			role = "input"
		} else {
			role = "artifact"
		}
	}
	src := strings.TrimSpace(req.Source)
	if src == "" {
		if req.RoutineFireID != "" && dir == "output" {
			src = "routine_output"
		} else if dir == "input" && req.Actor.Kind == "user" {
			src = "user"
		} else {
			src = "tool"
		}
	}

	var shaHex string
	if s.blobs != nil {
		info, err := s.blobs.Put(ctx, bytes.NewReader(req.Data), mt)
		if err != nil {
			return attstore.TaskAttachment{}, fmt.Errorf("attachments: put blob: %w", err)
		}
		shaHex = info.SHA256
	} else {
		sum := sha256.Sum256(req.Data)
		shaHex = hex.EncodeToString(sum[:])
	}

	tainted := !IsTrustedUpload(src, req.Actor.Kind)
	actorKind := req.Actor.Kind
	if actorKind == "" {
		actorKind = "bot"
	}
	actorID := req.Actor.ID
	if actorID == "" {
		actorID = firstNonEmpty(req.BotID, "system")
	}

	att, err := s.store.Create(ctx, attstore.TaskAttachment{
		BotID:          optStr(req.BotID),
		RunID:          optStr(req.RunID),
		ConversationID: optStr(req.ConversationID),
		RoutineID:      optStr(req.RoutineID),
		RoutineFireID:  optStr(req.RoutineFireID),
		TransferID:     optStr(req.TransferID),
		Direction:      dir,
		Role:           role,
		Source:         src,
		BlobSHA256:     shaHex,
		Filename:       cleanName,
		MimeType:       mt,
		SizeBytes:      int64(len(req.Data)),
		Label:          optStr(req.Label),
		Standing:       false,
		Tainted:        tainted,
		CreatedByKind:  actorKind,
		CreatedByID:    actorID,
		CreatedAt:      s.clock.Now().UTC(),
	})
	if err != nil {
		return attstore.TaskAttachment{}, err
	}
	s.recordMetricAndEvent(ctx, att)
	return att, nil
}

// --- collab.AttachmentStore implementation ---

// ListForRun satisfies collab.AttachmentStore.
func (s *Service) ListForRun(ctx context.Context, runID string, dir collab.AttachmentDirection) ([]collab.Attachment, error) {
	page, err := s.store.List(ctx, attstore.ListFilter{
		RunID:     runID,
		Direction: string(dir),
		Limit:     attstore.MaxListLimit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]collab.Attachment, 0, len(page.Items))
	for _, row := range page.Items {
		out = append(out, collab.Attachment{
			ID:         row.ID,
			RunID:      deref(row.RunID),
			Direction:  collab.AttachmentDirection(row.Direction),
			Role:       row.Role,
			Source:     row.Source,
			BlobSHA256: row.BlobSHA256,
			Filename:   row.Filename,
			MimeType:   row.MimeType,
			SizeBytes:  row.SizeBytes,
			Tainted:    row.Tainted,
		})
	}
	return out, nil
}

// Attach satisfies collab.AttachmentStore.
func (s *Service) Attach(ctx context.Context, req collab.AttachRequest) (collab.Attachment, error) {
	cleanName, role, err := s.validateLinkInput(LinkInput{
		SHA256:    req.BlobSHA256,
		Filename:  req.Filename,
		MimeType:  req.MimeType,
		SizeBytes: req.SizeBytes,
		Role:      req.Role,
	}, "")
	if err != nil {
		return collab.Attachment{}, err
	}
	sha := strings.ToLower(strings.TrimSpace(req.BlobSHA256))
	if err := s.checkBlobExists(ctx, sha); err != nil {
		return collab.Attachment{}, err
	}

	dir := string(req.Direction)
	if dir == "" {
		dir = string(collab.AttachmentIn)
	}
	src := strings.TrimSpace(req.Source)
	if src == "" {
		src = "tool"
	}
	actorKind := "bot"
	if src == "user" && !req.Tainted {
		actorKind = "user"
	}
	// Never downgrade taint from true to false if source is untrusted.
	tainted := req.Tainted || !IsTrustedUpload(src, actorKind)

	var botID *string
	var convID *string
	if strings.TrimSpace(req.RunID) != "" {
		if ref, err := s.store.ResolveRun(ctx, req.RunID); err == nil {
			b := ref.BotID
			botID = &b
			if ref.ConversationID != "" {
				c := ref.ConversationID
				convID = &c
			}
		}
	}

	row, err := s.store.Create(ctx, attstore.TaskAttachment{
		BotID:          botID,
		RunID:          optStr(req.RunID),
		ConversationID: convID,
		Direction:      dir,
		Role:           role,
		Source:         src,
		BlobSHA256:     sha,
		Filename:       cleanName,
		MimeType:       strings.TrimSpace(req.MimeType),
		SizeBytes:      req.SizeBytes,
		Tainted:        tainted,
		CreatedByKind:  actorKind,
		CreatedByID:    firstNonEmpty(deref(botID), "system"),
		CreatedAt:      s.clock.Now().UTC(),
	})
	if err != nil {
		return collab.Attachment{}, err
	}
	s.recordMetricAndEvent(ctx, row)
	return collab.Attachment{
		ID:         row.ID,
		RunID:      deref(row.RunID),
		Direction:  collab.AttachmentDirection(row.Direction),
		Role:       row.Role,
		Source:     row.Source,
		BlobSHA256: row.BlobSHA256,
		Filename:   row.Filename,
		MimeType:   row.MimeType,
		SizeBytes:  row.SizeBytes,
		Tainted:    row.Tainted,
	}, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func optStr(s string) *string {
	v := strings.TrimSpace(s)
	if v == "" {
		return nil
	}
	return &v
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
