// Package files implements the hugo-boxd Files RPC service (BOX-FILES):
// read, write, list, stat, delete, and watch confined strictly to the
// companion computer home directory via os.OpenRoot with a 100 MB per-file cap.
package files

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// NotifyFileWatchEvent is the JSON-RPC 2.0 streaming notification method
	// consumed by boxproto.Client.Files().Watch.
	NotifyFileWatchEvent = "files.watch.event"

	// DefaultFileMode is applied by Write when FileWriteRequest.Mode is zero.
	DefaultFileMode os.FileMode = 0o644

	// DefaultDirMode is applied when Write creates missing parent directories.
	DefaultDirMode os.FileMode = 0o755

	// DefaultWatchInterval is the polling cadence used by Watch to detect
	// out-of-band filesystem changes (e.g. from shell commands) in addition
	// to immediate notifications from in-process Write and Delete calls.
	DefaultWatchInterval = 50 * time.Millisecond
)

// Compile-time interface assertion.
var _ ports.BoxFiles = (*Service)(nil)

// Config configures the hugo-boxd Files service.
type Config struct {
	// HomeDir is the host filesystem directory backing ports.BoxHomeDir.
	// When empty, ResolveHomeDir resolves HUGO_BOX_HOME, HOME, or ports.BoxHomeDir.
	HomeDir string

	// MaxFileBytes caps the maximum bytes read or written per file operation.
	// Defaults to ports.BoxMaxFileBytes (100 MB) when <= 0.
	MaxFileBytes int64

	// WatchInterval configures the fallback polling interval for Watch.
	// Defaults to DefaultWatchInterval when <= 0.
	WatchInterval time.Duration

	// Clock overrides time.Now (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger overrides the structured HUGO logger.
	Logger *slog.Logger
}

// Service implements ports.BoxFiles and registers the files.* JSON-RPC 2.0
// handlers on a boxproto.Server.
type Service struct {
	homeDir       string
	evalHomeDir   string
	maxFileBytes  int64
	watchInterval time.Duration
	clock         ports.Clock
	logger        *slog.Logger

	mu        sync.Mutex
	nextSubID uint64
	wakeSubs  map[uint64]chan struct{}
	revisions map[string]uint64
	revSeq    atomic.Uint64
}

// ResolveHomeDir resolves the companion computer home directory matching
// cmd/hugo-boxd's precedence (explicit -> HUGO_BOX_HOME -> HOME -> /home/hugo).
func ResolveHomeDir(explicit string, getenv func(string) string) string {
	if v := strings.TrimSpace(explicit); v != "" {
		return v
	}
	if getenv != nil {
		if v := strings.TrimSpace(getenv("HUGO_BOX_HOME")); v != "" {
			return v
		}
		if v := strings.TrimSpace(getenv("HOME")); v != "" {
			return v
		}
	}
	return ports.BoxHomeDir
}

// NewService constructs a home-confined Files service.
func NewService(cfg Config) (*Service, error) {
	home := ResolveHomeDir(cfg.HomeDir, os.Getenv)
	absHome, err := filepath.Abs(home)
	if err != nil {
		return nil, fmt.Errorf("box/files: resolve home dir: %w", err)
	}
	absHome = filepath.Clean(absHome)

	evalHome := absHome
	if resolved, err := filepath.EvalSymlinks(absHome); err == nil && resolved != "" {
		evalHome = filepath.Clean(resolved)
	}

	maxBytes := cfg.MaxFileBytes
	if maxBytes <= 0 {
		maxBytes = ports.BoxMaxFileBytes
	}
	watchInterval := cfg.WatchInterval
	if watchInterval <= 0 {
		watchInterval = DefaultWatchInterval
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			"hugo-boxd",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	return &Service{
		homeDir:       absHome,
		evalHomeDir:   evalHome,
		maxFileBytes:  maxBytes,
		watchInterval: watchInterval,
		clock:         clk,
		logger:        logger,
		wakeSubs:      make(map[uint64]chan struct{}),
		revisions:     make(map[string]uint64),
	}, nil
}

// Register creates a Service from cfg and registers all files.* JSON-RPC 2.0
// handlers on srv.
func Register(srv *boxproto.Server, cfg Config) (*Service, error) {
	if srv == nil {
		return nil, fmt.Errorf("box/files: boxproto server is nil")
	}
	svc, err := NewService(cfg)
	if err != nil {
		return nil, err
	}
	svc.Register(srv)
	return svc, nil
}

// Register binds files.read, files.write, files.list, files.stat, files.delete,
// and files.watch onto srv.
func (s *Service) Register(srv *boxproto.Server) {
	if srv == nil {
		return
	}
	srv.RegisterUnary(ports.BoxMethodFilesRead, s.handleRead)
	srv.RegisterUnary(ports.BoxMethodFilesWrite, s.handleWrite)
	srv.RegisterUnary(ports.BoxMethodFilesList, s.handleList)
	srv.RegisterUnary(ports.BoxMethodFilesStat, s.handleStat)
	srv.RegisterUnary(ports.BoxMethodFilesDelete, s.handleDelete)
	srv.RegisterStream(ports.BoxMethodFilesWatch, s.handleWatch)
}

func (s *Service) handleRead(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.FileReadRequest
	if err := decodeParams(params, &req, false); err != nil {
		return nil, err
	}
	return s.Read(ctx, req)
}

func (s *Service) handleWrite(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.FileWriteRequest
	if err := decodeParams(params, &req, false); err != nil {
		return nil, err
	}
	return s.Write(ctx, req)
}

func (s *Service) handleList(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.FileListRequest
	if err := decodeParams(params, &req, true); err != nil {
		return nil, err
	}
	return s.List(ctx, req)
}

func (s *Service) handleStat(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.FileStatRequest
	if err := decodeParams(params, &req, false); err != nil {
		return nil, err
	}
	return s.Stat(ctx, req)
}

func (s *Service) handleDelete(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.FileDeleteRequest
	if err := decodeParams(params, &req, false); err != nil {
		return nil, err
	}
	return s.Delete(ctx, req)
}

func (s *Service) handleWatch(ctx context.Context, params json.RawMessage, send boxproto.StreamSender) (any, error) {
	var req ports.FileWatchRequest
	if err := decodeParams(params, &req, true); err != nil {
		return nil, err
	}
	err := s.watchLoop(ctx, req, func(ev ports.FileWatchEvent) error {
		return send.SendNotification(NotifyFileWatchEvent, ev)
	})
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	return nil, nil
}

func decodeParams(raw json.RawMessage, dst any, allowEmpty bool) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("%w: params required", ports.ErrInvalidInput)
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("%w: params must be a JSON object", ports.ErrInvalidInput)
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return fmt.Errorf("%w: invalid params: %v", ports.ErrInvalidInput, err)
	}
	return nil
}

// Read reads bytes from a regular file confined under HomeDir.
func (s *Service) Read(ctx context.Context, req ports.FileReadRequest) (*ports.FileReadResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.Offset < 0 || req.Limit < 0 {
		s.logOp(ctx, "read", "invalid_input", 0)
		return nil, fmt.Errorf("%w: offset and limit must be non-negative", ports.ErrInvalidInput)
	}

	rel, canonical, err := s.normalizePath(req.Path, false)
	if err != nil {
		s.logOp(ctx, "read", "path_escape", 0)
		return nil, err
	}

	root, err := s.openRoot()
	if err != nil {
		s.logOp(ctx, "read", "error", 0)
		return nil, err
	}
	defer root.Close()

	f, err := root.Open(rel)
	if err != nil {
		mapped := mapRootError(err)
		s.logOp(ctx, "read", errOutcome(mapped), 0)
		return nil, mapped
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		mapped := mapRootError(err)
		s.logOp(ctx, "read", errOutcome(mapped), 0)
		return nil, mapped
	}
	if info.IsDir() {
		s.logOp(ctx, "read", "is_dir", 0)
		return nil, ports.ErrBoxIsDir
	}
	if !info.Mode().IsRegular() {
		s.logOp(ctx, "read", "path_escape", 0)
		return nil, fmt.Errorf("%w: non-regular file", ports.ErrPathEscape)
	}

	total := info.Size()
	start := req.Offset
	if start > total {
		start = total
	}
	end := total
	if req.Limit > 0 && start+req.Limit < end {
		end = start + req.Limit
	}
	if end-start > s.maxFileBytes {
		s.logOp(ctx, "read", "file_too_large", 0)
		return nil, ports.ErrBoxFileTooLarge
	}

	if start > 0 {
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			s.logOp(ctx, "read", "error", 0)
			return nil, fmt.Errorf("box/files: seek: %w", err)
		}
	}

	var (
		data []byte
		eof  bool
	)
	if req.Limit == 0 {
		buf, readErr := io.ReadAll(io.LimitReader(f, s.maxFileBytes+1))
		if readErr != nil {
			s.logOp(ctx, "read", "error", 0)
			return nil, fmt.Errorf("box/files: read: %w", readErr)
		}
		if int64(len(buf)) > s.maxFileBytes {
			s.logOp(ctx, "read", "file_too_large", 0)
			return nil, ports.ErrBoxFileTooLarge
		}
		data = buf
		eof = true
	} else {
		want := req.Limit
		if want > s.maxFileBytes {
			// Checked above against (end-start), but guard against concurrent growth.
			want = s.maxFileBytes
		}
		buf, readErr := io.ReadAll(io.LimitReader(f, want+1))
		if readErr != nil {
			s.logOp(ctx, "read", "error", 0)
			return nil, fmt.Errorf("box/files: read: %w", readErr)
		}
		if int64(len(buf)) > want {
			data = buf[:want]
			eof = false
		} else {
			data = buf
			eof = start+int64(len(buf)) >= total
		}
	}

	s.logOp(ctx, "read", "ok", int64(len(data)))
	return &ports.FileReadResult{
		Path: canonical,
		Data: data,
		Size: total,
		EOF:  eof,
	}, nil
}

// Write writes bytes to a regular file confined under HomeDir, enforcing the
// 100 MB per-file size cap and symlink-safe os.OpenRoot confinement.
func (s *Service) Write(ctx context.Context, req ports.FileWriteRequest) (*ports.FileWriteResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if int64(len(req.Data)) > s.maxFileBytes {
		s.logOp(ctx, "write", "file_too_large", 0)
		return nil, ports.ErrBoxFileTooLarge
	}
	if req.Mode > 0o7777 {
		s.logOp(ctx, "write", "invalid_input", 0)
		return nil, fmt.Errorf("%w: file mode out of range", ports.ErrInvalidInput)
	}

	rel, canonical, err := s.normalizePath(req.Path, false)
	if err != nil {
		s.logOp(ctx, "write", "path_escape", 0)
		return nil, err
	}

	root, err := s.openRoot()
	if err != nil {
		s.logOp(ctx, "write", "error", 0)
		return nil, err
	}
	defer root.Close()

	parentRel := path.Dir(rel)
	if parentRel != "." {
		if req.CreateParents {
			if err := root.MkdirAll(parentRel, DefaultDirMode); err != nil {
				mapped := mapRootError(err)
				if errors.Is(err, syscall.EEXIST) || errors.Is(err, os.ErrExist) {
					mapped = ports.ErrBoxNotDir
				}
				s.logOp(ctx, "write", errOutcome(mapped), 0)
				return nil, mapped
			}
		} else {
			pInfo, err := root.Stat(parentRel)
			if err != nil {
				mapped := mapRootError(err)
				s.logOp(ctx, "write", errOutcome(mapped), 0)
				return nil, mapped
			}
			if !pInfo.IsDir() {
				s.logOp(ctx, "write", "not_dir", 0)
				return nil, ports.ErrBoxNotDir
			}
		}
	}

	if linfo, lerr := root.Lstat(rel); lerr == nil {
		if linfo.IsDir() {
			s.logOp(ctx, "write", "is_dir", 0)
			return nil, ports.ErrBoxIsDir
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			// Verify symlink resolves inside root and not to a directory.
			sinfo, serr := root.Stat(rel)
			if serr != nil && !errors.Is(serr, os.ErrNotExist) {
				mapped := mapRootError(serr)
				s.logOp(ctx, "write", errOutcome(mapped), 0)
				return nil, mapped
			}
			if serr == nil && sinfo.IsDir() {
				s.logOp(ctx, "write", "is_dir", 0)
				return nil, ports.ErrBoxIsDir
			}
		}
	} else if !errors.Is(lerr, os.ErrNotExist) {
		mapped := mapRootError(lerr)
		s.logOp(ctx, "write", errOutcome(mapped), 0)
		return nil, mapped
	}

	mode := DefaultFileMode
	if req.Mode != 0 {
		mode = os.FileMode(req.Mode).Perm()
	}

	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		mapped := mapRootError(err)
		s.logOp(ctx, "write", errOutcome(mapped), 0)
		return nil, mapped
	}

	var writeErr error
	if len(req.Data) > 0 {
		_, writeErr = f.Write(req.Data)
	}
	if writeErr == nil && req.Mode != 0 {
		writeErr = f.Chmod(mode)
	}
	var modTime time.Time
	if writeErr == nil {
		if fi, serr := f.Stat(); serr == nil {
			modTime = fi.ModTime().UTC()
		}
	}
	closeErr := f.Close()
	if writeErr != nil {
		s.logOp(ctx, "write", "error", 0)
		return nil, fmt.Errorf("box/files: write: %w", writeErr)
	}
	if closeErr != nil {
		s.logOp(ctx, "write", "error", 0)
		return nil, fmt.Errorf("box/files: close: %w", closeErr)
	}
	if modTime.IsZero() {
		modTime = s.clock.Now().UTC()
	}

	s.bumpRevisionAndWake(canonical)
	s.logOp(ctx, "write", "ok", int64(len(req.Data)))
	return &ports.FileWriteResult{
		Path:         canonical,
		BytesWritten: int64(len(req.Data)),
		ModTime:      modTime,
	}, nil
}

// List lists entries in a directory confined under HomeDir, sorted lexicographically by Path.
func (s *Service) List(ctx context.Context, req ports.FileListRequest) (*ports.FileListResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	rel, canonical, err := s.normalizePath(req.Path, true)
	if err != nil {
		s.logOp(ctx, "list", "path_escape", 0)
		return nil, err
	}

	root, err := s.openRoot()
	if err != nil {
		s.logOp(ctx, "list", "error", 0)
		return nil, err
	}
	defer root.Close()

	info, err := root.Stat(rel)
	if err != nil {
		mapped := mapRootError(err)
		s.logOp(ctx, "list", errOutcome(mapped), 0)
		return nil, mapped
	}
	if !info.IsDir() {
		s.logOp(ctx, "list", "not_dir", 0)
		return nil, ports.ErrBoxNotDir
	}

	entries := make([]ports.FileEntry, 0)
	if !req.Recursive {
		dirFile, err := root.Open(rel)
		if err != nil {
			mapped := mapRootError(err)
			s.logOp(ctx, "list", errOutcome(mapped), 0)
			return nil, mapped
		}
		dirEntries, err := dirFile.ReadDir(-1)
		_ = dirFile.Close()
		if err != nil {
			mapped := mapRootError(err)
			s.logOp(ctx, "list", errOutcome(mapped), 0)
			return nil, mapped
		}
		for _, de := range dirEntries {
			fi, err := de.Info()
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return nil, mapRootError(err)
			}
			entryRel := de.Name()
			if rel != "." {
				entryRel = rel + "/" + de.Name()
			}
			entries = append(entries, toFileEntry(de.Name(), ports.BoxHomeDir+"/"+entryRel, fi))
		}
	} else {
		rootFS := root.FS()
		walkErr := fs.WalkDir(rootFS, rel, func(p string, d fs.DirEntry, wErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if wErr != nil {
				if errors.Is(wErr, os.ErrNotExist) {
					return nil
				}
				return mapRootError(wErr)
			}
			if p == rel {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return mapRootError(err)
			}
			cleanP := path.Clean(p)
			entries = append(entries, toFileEntry(d.Name(), ports.BoxHomeDir+"/"+cleanP, fi))
			return nil
		})
		if walkErr != nil {
			s.logOp(ctx, "list", errOutcome(walkErr), 0)
			return nil, walkErr
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})

	s.logOp(ctx, "list", "ok", int64(len(entries)))
	return &ports.FileListResult{
		Path:    canonical,
		Entries: entries,
	}, nil
}

// Stat returns metadata for a file or directory confined under HomeDir.
func (s *Service) Stat(ctx context.Context, req ports.FileStatRequest) (*ports.FileStatResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	rel, canonical, err := s.normalizePath(req.Path, true)
	if err != nil {
		s.logOp(ctx, "stat", "path_escape", 0)
		return nil, err
	}

	root, err := s.openRoot()
	if err != nil {
		s.logOp(ctx, "stat", "error", 0)
		return nil, err
	}
	defer root.Close()

	info, err := root.Stat(rel)
	if err != nil {
		mapped := mapRootError(err)
		s.logOp(ctx, "stat", errOutcome(mapped), 0)
		return nil, mapped
	}

	name := path.Base(canonical)
	s.logOp(ctx, "stat", "ok", info.Size())
	return &ports.FileStatResult{
		Entry: toFileEntry(name, canonical, info),
	}, nil
}

// Delete removes a file, symlink, or directory confined under HomeDir.
// Deleting a non-existent path succeeds idempotently with Deleted=false.
func (s *Service) Delete(ctx context.Context, req ports.FileDeleteRequest) (*ports.FileDeleteResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	rel, canonical, err := s.normalizePath(req.Path, false)
	if err != nil {
		s.logOp(ctx, "delete", "path_escape", 0)
		return nil, err
	}

	root, err := s.openRoot()
	if err != nil {
		s.logOp(ctx, "delete", "error", 0)
		return nil, err
	}
	defer root.Close()

	linfo, err := root.Lstat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.logOp(ctx, "delete", "ok", 0)
			return &ports.FileDeleteResult{
				Path:    canonical,
				Deleted: false,
			}, nil
		}
		mapped := mapRootError(err)
		s.logOp(ctx, "delete", errOutcome(mapped), 0)
		return nil, mapped
	}

	if linfo.IsDir() && req.Recursive {
		if err := root.RemoveAll(rel); err != nil {
			mapped := mapRootError(err)
			s.logOp(ctx, "delete", errOutcome(mapped), 0)
			return nil, mapped
		}
	} else {
		if err := root.Remove(rel); err != nil {
			mapped := mapRootError(err)
			if errors.Is(err, syscall.EEXIST) {
				mapped = ports.ErrBoxDirNotEmpty
			}
			s.logOp(ctx, "delete", errOutcome(mapped), 0)
			return nil, mapped
		}
	}

	s.clearRevisionAndWake(canonical)
	s.logOp(ctx, "delete", "ok", 1)
	return &ports.FileDeleteResult{
		Path:    canonical,
		Deleted: true,
	}, nil
}

// Watch streams FileWatchEvent values to out until ctx is canceled, closing
// out before returning.
func (s *Service) Watch(ctx context.Context, req ports.FileWatchRequest, out chan<- ports.FileWatchEvent) error {
	if out != nil {
		defer close(out)
	}
	return s.watchLoop(ctx, req, func(ev ports.FileWatchEvent) error {
		if out == nil {
			return nil
		}
		select {
		case out <- ev:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

type watchMeta struct {
	isDir   bool
	size    int64
	modTime int64
	mode    uint32
	rev     uint64
}

func (s *Service) watchLoop(ctx context.Context, req ports.FileWatchRequest, emit func(ports.FileWatchEvent) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	rel, _, err := s.normalizePath(req.Path, true)
	if err != nil {
		s.logOp(ctx, "watch", "path_escape", 0)
		return err
	}

	prev, err := s.snapshot(rel, req.Recursive)
	if err != nil {
		s.logOp(ctx, "watch", errOutcome(err), 0)
		return err
	}

	subID, wakeCh := s.subscribeWake()
	defer s.unsubscribeWake(subID)

	ticker := time.NewTicker(s.watchInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wakeCh:
		case <-ticker.C:
		}

		next, err := s.snapshot(rel, req.Recursive)
		if err != nil {
			if errors.Is(err, ports.ErrBoxFileNotFound) {
				next = map[string]watchMeta{}
			} else {
				return err
			}
		}

		events := diffSnapshots(prev, next, s.clock.Now().UTC())
		prev = next
		for _, ev := range events {
			if err := emit(ev); err != nil {
				return err
			}
		}
	}
}

func (s *Service) snapshot(rel string, recursive bool) (map[string]watchMeta, error) {
	root, err := s.openRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()

	info, err := root.Stat(rel)
	if err != nil {
		return nil, mapRootError(err)
	}

	revs := s.snapshotRevisions()
	snap := make(map[string]watchMeta)

	if !info.IsDir() {
		canonical := ports.BoxHomeDir + "/" + rel
		snap[canonical] = watchMeta{
			isDir:   false,
			size:    info.Size(),
			modTime: info.ModTime().UnixNano(),
			mode:    uint32(info.Mode().Perm()),
			rev:     revs[canonical],
		}
		return snap, nil
	}

	if !recursive {
		dirFile, err := root.Open(rel)
		if err != nil {
			return nil, mapRootError(err)
		}
		dirEntries, err := dirFile.ReadDir(-1)
		_ = dirFile.Close()
		if err != nil {
			return nil, mapRootError(err)
		}
		for _, de := range dirEntries {
			fi, err := de.Info()
			if err != nil {
				continue
			}
			entryRel := de.Name()
			if rel != "." {
				entryRel = rel + "/" + de.Name()
			}
			canonical := ports.BoxHomeDir + "/" + entryRel
			snap[canonical] = watchMeta{
				isDir:   fi.IsDir(),
				size:    fi.Size(),
				modTime: fi.ModTime().UnixNano(),
				mode:    uint32(fi.Mode().Perm()),
				rev:     revs[canonical],
			}
		}
		return snap, nil
	}

	err = fs.WalkDir(root.FS(), rel, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			if errors.Is(wErr, os.ErrNotExist) {
				return nil
			}
			return mapRootError(wErr)
		}
		if p == rel {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		canonical := ports.BoxHomeDir + "/" + path.Clean(p)
		snap[canonical] = watchMeta{
			isDir:   fi.IsDir(),
			size:    fi.Size(),
			modTime: fi.ModTime().UnixNano(),
			mode:    uint32(fi.Mode().Perm()),
			rev:     revs[canonical],
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

func diffSnapshots(prev, next map[string]watchMeta, now time.Time) []ports.FileWatchEvent {
	var events []ports.FileWatchEvent
	for p, nm := range next {
		pm, existed := prev[p]
		if !existed {
			events = append(events, ports.FileWatchEvent{Op: "create", Path: p, At: now})
		} else if nm != pm {
			events = append(events, ports.FileWatchEvent{Op: "write", Path: p, At: now})
		}
	}
	for p := range prev {
		if _, exists := next[p]; !exists {
			events = append(events, ports.FileWatchEvent{Op: "remove", Path: p, At: now})
		}
	}
	sort.Slice(events, func(i, j int) bool {
		if events[i].Path != events[j].Path {
			return events[i].Path < events[j].Path
		}
		return events[i].Op < events[j].Op
	})
	return events
}

func (s *Service) subscribeWake() (uint64, chan struct{}) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.nextSubID++
	id := s.nextSubID
	s.wakeSubs[id] = ch
	s.mu.Unlock()
	return id, ch
}

func (s *Service) unsubscribeWake(id uint64) {
	s.mu.Lock()
	delete(s.wakeSubs, id)
	s.mu.Unlock()
}

func (s *Service) bumpRevisionAndWake(canonical string) {
	rev := s.revSeq.Add(1)
	s.mu.Lock()
	s.revisions[canonical] = rev
	for _, ch := range s.wakeSubs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
}

func (s *Service) clearRevisionAndWake(canonical string) {
	s.mu.Lock()
	delete(s.revisions, canonical)
	for _, ch := range s.wakeSubs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
}

func (s *Service) snapshotRevisions() map[string]uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]uint64, len(s.revisions))
	for k, v := range s.revisions {
		out[k] = v
	}
	return out
}

func (s *Service) openRoot() (*os.Root, error) {
	root, err := os.OpenRoot(s.homeDir)
	if err != nil {
		return nil, mapRootError(err)
	}
	return root, nil
}

// normalizePath converts a relative or home-prefixed absolute path into a clean
// relative path suitable for os.Root and its canonical /home/hugo/... path.
// Any traversal outside home, NUL byte, backslash, or disallowed root target
// returns ports.ErrPathEscape.
func (s *Service) normalizePath(raw string, allowRoot bool) (rel string, canonical string, err error) {
	if strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') {
		return "", "", fmt.Errorf("%w: invalid path characters", ports.ErrPathEscape)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if allowRoot {
			return ".", ports.BoxHomeDir, nil
		}
		return "", "", fmt.Errorf("%w: empty path", ports.ErrPathEscape)
	}

	var relRaw string
	if strings.HasPrefix(trimmed, "/") {
		stripped, ok := s.stripHomePrefix(trimmed)
		if !ok {
			return "", "", fmt.Errorf("%w: absolute path outside home directory", ports.ErrPathEscape)
		}
		relRaw = stripped
	} else {
		relRaw = trimmed
	}

	segments := make([]string, 0, 8)
	for _, part := range strings.Split(relRaw, "/") {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if len(segments) == 0 {
				return "", "", fmt.Errorf("%w: path traverses above home directory", ports.ErrPathEscape)
			}
			segments = segments[:len(segments)-1]
			continue
		}
		segments = append(segments, part)
	}

	if len(segments) == 0 {
		if !allowRoot {
			return "", "", fmt.Errorf("%w: cannot target home root directly", ports.ErrPathEscape)
		}
		return ".", ports.BoxHomeDir, nil
	}

	rel = strings.Join(segments, "/")
	canonical = ports.BoxHomeDir + "/" + rel
	return rel, canonical, nil
}

func (s *Service) stripHomePrefix(absPath string) (string, bool) {
	for _, prefix := range []string{ports.BoxHomeDir, s.homeDir, s.evalHomeDir} {
		if prefix == "" {
			continue
		}
		cleanPrefix := path.Clean(filepath.ToSlash(prefix))
		if absPath == cleanPrefix {
			return "", true
		}
		if strings.HasPrefix(absPath, cleanPrefix+"/") {
			return strings.TrimPrefix(absPath, cleanPrefix+"/"), true
		}
	}
	return "", false
}

func toFileEntry(name, canonical string, info os.FileInfo) ports.FileEntry {
	return ports.FileEntry{
		Name:    name,
		Path:    canonical,
		IsDir:   info.IsDir(),
		Size:    info.Size(),
		Mode:    uint32(info.Mode().Perm()),
		ModTime: info.ModTime().UTC(),
	}
}

func mapRootError(err error) error {
	if err == nil {
		return nil
	}
	if isPathEscapeErr(err) {
		return fmt.Errorf("%w: %v", ports.ErrPathEscape, err)
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return ports.ErrBoxFileNotFound
	case errors.Is(err, syscall.EISDIR):
		return ports.ErrBoxIsDir
	case errors.Is(err, syscall.ENOTDIR):
		return ports.ErrBoxNotDir
	case errors.Is(err, syscall.ENOTEMPTY):
		return ports.ErrBoxDirNotEmpty
	case errors.Is(err, os.ErrPermission):
		return ports.ErrBoxForbidden
	default:
		return err
	}
}

func isPathEscapeErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ports.ErrPathEscape) || errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.ELOOP) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "path escapes from parent") ||
		strings.Contains(msg, "escapes parent")
}

func errOutcome(err error) string {
	switch {
	case errors.Is(err, ports.ErrPathEscape):
		return "path_escape"
	case errors.Is(err, ports.ErrBoxFileNotFound):
		return "not_found"
	case errors.Is(err, ports.ErrBoxFileTooLarge):
		return "file_too_large"
	case errors.Is(err, ports.ErrBoxIsDir):
		return "is_dir"
	case errors.Is(err, ports.ErrBoxNotDir):
		return "not_dir"
	case errors.Is(err, ports.ErrBoxDirNotEmpty):
		return "dir_not_empty"
	case errors.Is(err, ports.ErrInvalidInput):
		return "invalid_input"
	default:
		return "error"
	}
}

func (s *Service) logOp(ctx context.Context, op, outcome string, count int64) {
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, "box.box_files",
		slog.String("op", op),
		slog.String("outcome", outcome),
		slog.Int64("count", count),
	)
}
