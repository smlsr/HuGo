package ports

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

const (
	// BoxHomeDir is the confined root home directory for all file and working-directory operations inside a computer.
	BoxHomeDir = "/home/hugo"
	// BoxMaxFileBytes is the maximum file size allowed for BoxFiles Read and Write operations (100 MB).
	BoxMaxFileBytes = 100 * 1024 * 1024
	// ExecMaxOutputBytes is the maximum combined stdout/stderr output captured by a single Exec call (10 MB).
	ExecMaxOutputBytes = 10 * 1024 * 1024
	// BoxRPCVersion is the JSON-RPC protocol version used on hugo-boxd yamux streams.
	BoxRPCVersion = "2.0"

	// ExecStreamStdout identifies a chunk originating from standard output.
	ExecStreamStdout = "stdout"
	// ExecStreamStderr identifies a chunk originating from standard error.
	ExecStreamStderr = "stderr"
)

// JSON-RPC 2.0 method names served by hugo-boxd over /box yamux streams.
const (
	// BoxMethodExec executes a command and streams stdout/stderr chunks.
	BoxMethodExec = "exec.run"
	// BoxMethodFilesRead reads bytes from a file under BoxHomeDir.
	BoxMethodFilesRead = "files.read"
	// BoxMethodFilesWrite writes bytes to a file under BoxHomeDir.
	BoxMethodFilesWrite = "files.write"
	// BoxMethodFilesList lists entries in a directory under BoxHomeDir.
	BoxMethodFilesList = "files.list"
	// BoxMethodFilesStat returns metadata for a file or directory under BoxHomeDir.
	BoxMethodFilesStat = "files.stat"
	// BoxMethodFilesDelete removes a file or directory under BoxHomeDir.
	BoxMethodFilesDelete = "files.delete"
	// BoxMethodFilesWatch streams filesystem change events under BoxHomeDir.
	BoxMethodFilesWatch = "files.watch"
	// BoxMethodBrowserEnsure starts or returns the Chromium/CDP session for a bot profile.
	BoxMethodBrowserEnsure = "browser.ensure"
	// BoxMethodBrowserRestart restarts a hung Chromium process subject to the 10-minute throttle.
	BoxMethodBrowserRestart = "browser.restart"
	// BoxMethodBrowserStatus queries Chromium liveness for a bot profile.
	BoxMethodBrowserStatus = "browser.status"
	// BoxMethodScreenOpen opens a view-only or control screen stream for a bot.
	BoxMethodScreenOpen = "screen.open"
	// BoxMethodScreenFrames subscribes to rendered frames for an open screen session.
	BoxMethodScreenFrames = "screen.frames"
	// BoxMethodScreenAcquireLease acquires a fenced single-controller input lease for a bot.
	BoxMethodScreenAcquireLease = "screen.acquire_lease"
	// BoxMethodScreenReleaseLease releases an active fenced input lease.
	BoxMethodScreenReleaseLease = "screen.release_lease"
	// BoxMethodScreenRevoke revokes an open screen capability token and closes its stream.
	BoxMethodScreenRevoke = "screen.revoke"
	// BoxMethodInputDispatch injects a pointer or keyboard event guarded by a control lease.
	BoxMethodInputDispatch = "input.dispatch"
	// BoxMethodHealthGet returns hugo-boxd version, uptime, resource usage, and Chrome liveness.
	BoxMethodHealthGet = "health.get"
	// BoxMethodPTYOpen opens an interactive PTY shell session.
	BoxMethodPTYOpen = "pty.open"
	// BoxMethodPTYResize updates the dimensions of an open PTY session.
	BoxMethodPTYResize = "pty.resize"
	// BoxMethodProcessList lists running processes inside the computer.
	BoxMethodProcessList = "process.list"
	// BoxMethodProcessKill sends a signal to a running process inside the computer.
	BoxMethodProcessKill = "process.kill"
)

// Application-level JSON-RPC 2.0 error codes returned by hugo-boxd.
const (
	// BoxRPCErrorPathEscape signals a path outside BoxHomeDir (maps to ErrPathEscape).
	BoxRPCErrorPathEscape = -32001
	// BoxRPCErrorFileNotFound signals a missing file or directory (maps to ErrBoxFileNotFound).
	BoxRPCErrorFileNotFound = -32002
	// BoxRPCErrorFileTooLarge signals a file exceeding BoxMaxFileBytes (maps to ErrBoxFileTooLarge).
	BoxRPCErrorFileTooLarge = -32003
	// BoxRPCErrorLeaseLost signals a stale or missing fencing token (maps to ErrBoxLeaseLost).
	BoxRPCErrorLeaseLost = -32004
	// BoxRPCErrorForbidden signals an action disallowed by the session capability (maps to ErrBoxForbidden).
	BoxRPCErrorForbidden = -32005
	// BoxRPCErrorKeyChanged signals a box identity pin mismatch (maps to ErrBoxKeyChanged).
	BoxRPCErrorKeyChanged = -32006
)

// BoxRPCID represents a JSON-RPC 2.0 request/response identifier, which may be a JSON string,
// number, or null. The zero value is unset (IsSet == false, IsZero == true) so BoxRPCRequest omits
// "id" for notifications via `omitzero`, while BoxRPCResponse always marshals "id" (emitting "null"
// when unset or explicitly null).
type BoxRPCID struct {
	raw json.RawMessage
	set bool
}

// NewBoxRPCStringID constructs a JSON-RPC 2.0 string identifier.
func NewBoxRPCStringID(id string) BoxRPCID {
	raw, _ := json.Marshal(id)
	return BoxRPCID{raw: raw, set: true}
}

// NewBoxRPCNumberID constructs a JSON-RPC 2.0 integer identifier.
func NewBoxRPCNumberID(id int64) BoxRPCID {
	return BoxRPCID{raw: json.RawMessage(strconv.FormatInt(id, 10)), set: true}
}

// NullBoxRPCID constructs an explicit JSON-RPC 2.0 null identifier.
func NullBoxRPCID() BoxRPCID {
	return BoxRPCID{raw: json.RawMessage("null"), set: true}
}

// IsSet reports whether an "id" member was explicitly supplied (including explicit JSON null).
// On a BoxRPCRequest, !ID.IsSet() indicates a JSON-RPC 2.0 notification.
func (id BoxRPCID) IsSet() bool {
	return id.set
}

// IsZero reports whether id is unset, enabling `json:"id,omitzero"` on BoxRPCRequest.
func (id BoxRPCID) IsZero() bool {
	return !id.set
}

// IsNull reports whether id is unset or JSON null.
func (id BoxRPCID) IsNull() bool {
	trimmed := bytes.TrimSpace(id.raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

// Raw returns a copy of the underlying JSON token, defaulting to "null" when unset.
func (id BoxRPCID) Raw() json.RawMessage {
	if id.IsNull() {
		return json.RawMessage("null")
	}
	return append(json.RawMessage(nil), bytes.TrimSpace(id.raw)...)
}

// String returns the unquoted string value for string IDs, or the raw JSON token for numbers/null.
func (id BoxRPCID) String() string {
	trimmed := bytes.TrimSpace(id.raw)
	if len(trimmed) == 0 {
		return "null"
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s
	}
	return string(trimmed)
}

// Equal reports whether id and other encode the same JSON-RPC 2.0 identifier value.
func (id BoxRPCID) Equal(other BoxRPCID) bool {
	return bytes.Equal(id.Raw(), other.Raw())
}

// MarshalJSON encodes id as a JSON string, number, or null.
func (id BoxRPCID) MarshalJSON() ([]byte, error) {
	return id.Raw(), nil
}

// UnmarshalJSON decodes a JSON-RPC 2.0 identifier, rejecting booleans, arrays, and objects.
// Explicit JSON null marks IsSet() == true and IsNull() == true so requests with "id": null
// remain distinct from notifications that omit "id".
func (id *BoxRPCID) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		id.raw = json.RawMessage("null")
		id.set = true
		return nil
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return fmt.Errorf("invalid json-rpc string id: %w", err)
		}
		id.raw = append(json.RawMessage(nil), trimmed...)
		id.set = true
		return nil
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var n json.Number
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&n); err != nil {
			return fmt.Errorf("invalid json-rpc numeric id: %w", err)
		}
		if dec.More() {
			return fmt.Errorf("invalid json-rpc numeric id: trailing tokens")
		}
		id.raw = append(json.RawMessage(nil), trimmed...)
		id.set = true
		return nil
	default:
		return fmt.Errorf("invalid json-rpc id: must be string, number, or null")
	}
}

// BoxRPCRequest is a JSON-RPC 2.0 request envelope sent over a hugo-boxd yamux stream.
type BoxRPCRequest struct {
	// JSONRPC must be BoxRPCVersion ("2.0").
	JSONRPC string `json:"jsonrpc"`
	// ID correlates the request with its BoxRPCResponse; zero value omits "id" for notifications,
	// whereas NullBoxRPCID() emits explicit "id": null.
	ID BoxRPCID `json:"id,omitzero"`
	// Method is one of the BoxMethod* constants.
	Method string `json:"method"`
	// Params holds the JSON-encoded request payload.
	Params json.RawMessage `json:"params,omitempty"`
}

// IsNotification reports whether the request omits "id" per JSON-RPC 2.0 section 4.1.
func (r BoxRPCRequest) IsNotification() bool {
	return !r.ID.IsSet()
}

// BoxRPCError is a JSON-RPC 2.0 error object returned in BoxRPCResponse.Error.
type BoxRPCError struct {
	// Code is a standard JSON-RPC 2.0 error code or one of the BoxRPCError* constants.
	Code int `json:"code"`
	// Message is a human-readable summary safe to display and log.
	Message string `json:"message"`
	// Data carries optional structured error detail.
	Data json.RawMessage `json:"data,omitempty"`
}

// Error implements the error interface for BoxRPCError.
func (e *BoxRPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("box rpc error %d: %s", e.Code, e.Message)
}

// BoxRPCResponse is a JSON-RPC 2.0 response envelope returned over a hugo-boxd yamux stream.
type BoxRPCResponse struct {
	// JSONRPC is always BoxRPCVersion ("2.0").
	JSONRPC string `json:"jsonrpc"`
	// ID matches the corresponding BoxRPCRequest.ID, or marshals as null when unknown (e.g., parse error).
	ID BoxRPCID `json:"id"`
	// Result holds the JSON-encoded response payload when Error is nil.
	Result json.RawMessage `json:"result,omitempty"`
	// Error is non-nil when the RPC failed.
	Error *BoxRPCError `json:"error,omitempty"`
}

// ExecRequest describes a command invocation on hugo-boxd.
type ExecRequest struct {
	// Argv is the command and its arguments; argv[0] must be non-empty.
	Argv []string `json:"argv"`
	// Cwd is the working directory relative to or inside BoxHomeDir. Defaults to BoxHomeDir when empty.
	Cwd string `json:"cwd,omitempty"`
	// Env specifies additional environment variables merged into the command environment.
	Env map[string]string `json:"env,omitempty"`
	// TimeoutMs bounds command execution in milliseconds; zero uses the daemon default.
	TimeoutMs int `json:"timeout_ms,omitempty"`
	// Stdin provides optional standard input bytes fed to the process.
	Stdin []byte `json:"stdin,omitempty"`
}

// ExecChunk is a single streamed stdout or stderr fragment emitted during Exec.
type ExecChunk struct {
	// Stream is ExecStreamStdout ("stdout") or ExecStreamStderr ("stderr").
	Stream string `json:"stream"`
	// Data holds the raw chunk bytes.
	Data []byte `json:"data"`
}

// ExecResult reports the terminal outcome of an Exec RPC.
type ExecResult struct {
	// ExitCode is the process exit status (0 on success).
	ExitCode int `json:"exit_code"`
	// TimedOut reports whether execution was terminated because TimeoutMs elapsed.
	TimedOut bool `json:"timed_out"`
	// Truncated reports whether streamed output reached ExecMaxOutputBytes.
	Truncated bool `json:"truncated,omitempty"`
}

// FileReadRequest requests bytes from a file under BoxHomeDir.
type FileReadRequest struct {
	// Path is relative to BoxHomeDir or an absolute path inside BoxHomeDir.
	Path string `json:"path"`
	// Offset is the byte offset to start reading from.
	Offset int64 `json:"offset,omitempty"`
	// Limit bounds the number of bytes returned; zero reads through EOF up to BoxMaxFileBytes.
	Limit int64 `json:"limit,omitempty"`
}

// FileReadResult holds the bytes read from a file under BoxHomeDir.
type FileReadResult struct {
	// Path is the normalized path inside BoxHomeDir.
	Path string `json:"path"`
	// Data holds the read bytes.
	Data []byte `json:"data"`
	// Size is the total file size in bytes.
	Size int64 `json:"size"`
	// EOF reports whether the read reached the end of the file.
	EOF bool `json:"eof"`
}

// FileWriteRequest writes bytes to a file under BoxHomeDir.
type FileWriteRequest struct {
	// Path is relative to BoxHomeDir or an absolute path inside BoxHomeDir.
	Path string `json:"path"`
	// Data holds the bytes to write; must not exceed BoxMaxFileBytes.
	Data []byte `json:"data"`
	// Mode specifies Unix permission bits; zero defaults to 0644.
	Mode uint32 `json:"mode,omitempty"`
	// CreateParents creates missing intermediate directories under BoxHomeDir when true.
	CreateParents bool `json:"create_parents,omitempty"`
}

// FileWriteResult reports the outcome of a FileWriteRequest.
type FileWriteResult struct {
	// Path is the normalized path inside BoxHomeDir.
	Path string `json:"path"`
	// BytesWritten is the number of bytes persisted.
	BytesWritten int64 `json:"bytes_written"`
	// ModTime is the file modification timestamp after the write.
	ModTime time.Time `json:"mod_time"`
}

// FileListRequest lists entries in a directory under BoxHomeDir.
type FileListRequest struct {
	// Path is the directory path relative to or inside BoxHomeDir. Empty defaults to BoxHomeDir.
	Path string `json:"path,omitempty"`
	// Recursive includes descendants when true.
	Recursive bool `json:"recursive,omitempty"`
}

// FileEntry describes a single file or directory under BoxHomeDir.
type FileEntry struct {
	// Name is the base entry name.
	Name string `json:"name"`
	// Path is the normalized path inside BoxHomeDir.
	Path string `json:"path"`
	// IsDir reports whether the entry is a directory.
	IsDir bool `json:"is_dir"`
	// Size is the file size in bytes.
	Size int64 `json:"size"`
	// Mode holds Unix permission bits.
	Mode uint32 `json:"mode"`
	// ModTime is the last modification time.
	ModTime time.Time `json:"mod_time"`
}

// FileListResult returns directory entries from a FileListRequest.
type FileListResult struct {
	// Path is the normalized directory path.
	Path string `json:"path"`
	// Entries lists the entries sorted lexicographically by Path.
	Entries []FileEntry `json:"entries"`
}

// FileStatRequest requests metadata for a path under BoxHomeDir.
type FileStatRequest struct {
	// Path is relative to BoxHomeDir or an absolute path inside BoxHomeDir.
	Path string `json:"path"`
}

// FileStatResult returns metadata for a single path.
type FileStatResult struct {
	// Entry describes the requested file or directory.
	Entry FileEntry `json:"entry"`
}

// FileDeleteRequest removes a file or directory under BoxHomeDir.
type FileDeleteRequest struct {
	// Path is relative to BoxHomeDir or an absolute path inside BoxHomeDir.
	Path string `json:"path"`
	// Recursive removes non-empty directories when true.
	Recursive bool `json:"recursive,omitempty"`
}

// FileDeleteResult reports the outcome of a FileDeleteRequest.
type FileDeleteResult struct {
	// Path is the normalized path that was targeted.
	Path string `json:"path"`
	// Deleted reports whether an entry existed and was removed.
	Deleted bool `json:"deleted"`
}

// FileWatchRequest subscribes to filesystem events under a path inside BoxHomeDir.
type FileWatchRequest struct {
	// Path is the root file or directory to watch. Empty watches BoxHomeDir.
	Path string `json:"path,omitempty"`
	// Recursive watches nested subdirectories when true.
	Recursive bool `json:"recursive,omitempty"`
}

// FileWatchEvent describes a single filesystem mutation observed under BoxHomeDir.
type FileWatchEvent struct {
	// Op is one of "create", "write", "remove", or "rename".
	Op string `json:"op"`
	// Path is the normalized path inside BoxHomeDir.
	Path string `json:"path"`
	// At is the timestamp when the change was observed.
	At time.Time `json:"at"`
}

// BrowserEnsureRequest starts or returns the Chromium instance for a bot's persistent profile.
type BrowserEnsureRequest struct {
	// BotID identifies the bot whose isolated Chrome profile should be opened.
	BotID string `json:"bot_id"`
	// ProfileDir optionally overrides the profile subdirectory under BoxHomeDir.
	ProfileDir string `json:"profile_dir,omitempty"`
	// Headless launches Chromium without an Xvfb display when true.
	Headless bool `json:"headless,omitempty"`
}

// BrowserSessionInfo describes an active or checked per-bot Chromium session.
type BrowserSessionInfo struct {
	// BotID identifies the owning bot.
	BotID string `json:"bot_id"`
	// ProfileDir is the persistent profile directory inside BoxHomeDir.
	ProfileDir string `json:"profile_dir"`
	// CDPEndpoint is the proxied Chrome DevTools Protocol WebSocket endpoint.
	CDPEndpoint string `json:"cdp_endpoint"`
	// PID is the browser process identifier inside the computer.
	PID int `json:"pid,omitempty"`
	// Alive reports whether Chromium answered its liveness probe.
	Alive bool `json:"alive"`
	// StartedAt records when the current browser process started.
	StartedAt time.Time `json:"started_at"`
	// RestartCount is the number of times this bot's browser has been restarted.
	RestartCount int `json:"restart_count,omitempty"`
}

// BrowserRestartRequest requests a restart of a bot's Chromium process.
type BrowserRestartRequest struct {
	// BotID identifies the bot whose browser should be restarted.
	BotID string `json:"bot_id"`
	// Reason records why the restart was requested (e.g., "liveness_failed", "user_requested").
	Reason string `json:"reason,omitempty"`
}

// BrowserRestartResult reports whether the browser was restarted or throttled by the 10-minute rule.
type BrowserRestartResult struct {
	// Session is the resulting browser session state.
	Session BrowserSessionInfo `json:"session"`
	// Restarted is true when a new Chromium process was launched.
	Restarted bool `json:"restarted"`
	// Throttled is true when a restart was refused because another occurred within the last 10 minutes.
	Throttled bool `json:"throttled,omitempty"`
}

// BrowserStatusRequest queries Chromium liveness for a bot.
type BrowserStatusRequest struct {
	// BotID identifies the bot to inspect.
	BotID string `json:"bot_id"`
}

// ScreenMode selects whether a screen stream shows the browser viewport or the full desktop.
type ScreenMode string

const (
	// ScreenModeBrowser streams CDP screencast frames for the bot's browser.
	ScreenModeBrowser ScreenMode = "browser"
	// ScreenModeDesktop streams full Xvfb/x11vnc desktop frames.
	ScreenModeDesktop ScreenMode = "desktop"
)

// ScreenCapability distinguishes revocable view-only and interactive control access.
type ScreenCapability string

const (
	// ScreenCapabilityView allows receiving frames but rejects pointer and keyboard input.
	ScreenCapabilityView ScreenCapability = "view"
	// ScreenCapabilityControl allows both receiving frames and injecting input while holding the lease.
	ScreenCapabilityControl ScreenCapability = "control"
)

// ScreenOpenRequest opens a screen stream session for a bot.
type ScreenOpenRequest struct {
	// BotID identifies the bot whose display should be streamed.
	BotID string `json:"bot_id"`
	// Mode selects ScreenModeBrowser or ScreenModeDesktop.
	Mode ScreenMode `json:"mode"`
	// Capability selects ScreenCapabilityView or ScreenCapabilityControl.
	Capability ScreenCapability `json:"capability"`
	// MaxFPS caps frame delivery rate (default up to 10 fps).
	MaxFPS int `json:"max_fps,omitempty"`
}

// ScreenSession describes an open screen stream session.
type ScreenSession struct {
	// SessionID uniquely identifies this screen session.
	SessionID string `json:"session_id"`
	// BotID identifies the bot whose display is streamed.
	BotID string `json:"bot_id"`
	// Display is the Xvfb display identifier (e.g., ":1").
	Display string `json:"display,omitempty"`
	// Mode is ScreenModeBrowser or ScreenModeDesktop.
	Mode ScreenMode `json:"mode"`
	// Capability is ScreenCapabilityView or ScreenCapabilityControl.
	Capability ScreenCapability `json:"capability"`
	// Token is the revocable capability token for the stream gateway; callers must never log it.
	Token string `json:"token,omitempty"`
	// StreamURL is the box-internal stream URL when applicable.
	StreamURL string `json:"stream_url,omitempty"`
	// Width is the display width in pixels.
	Width int `json:"width"`
	// Height is the display height in pixels.
	Height int `json:"height"`
}

// ScreenFrame carries a single encoded video/image frame delivered over Screen.Frames.
type ScreenFrame struct {
	// SessionID identifies the source ScreenSession.
	SessionID string `json:"session_id"`
	// Format is the image encoding ("png", "jpeg", or "webp").
	Format string `json:"format"`
	// Width is the frame width in pixels.
	Width int `json:"width"`
	// Height is the frame height in pixels.
	Height int `json:"height"`
	// Data holds the encoded frame bytes.
	Data []byte `json:"data"`
	// Seq is the monotonically increasing frame sequence number.
	Seq uint64 `json:"seq"`
	// At is the timestamp when the frame was captured.
	At time.Time `json:"at"`
}

// ScreenLeaseRequest acquires a single-controller fenced lease for a bot's input.
type ScreenLeaseRequest struct {
	// BotID identifies the bot whose input controller is being leased.
	BotID string `json:"bot_id"`
	// Holder identifies the actor taking control (e.g., bot ID or user ID).
	Holder string `json:"holder"`
	// Kind is "bot", "takeover", or "teach".
	Kind string `json:"kind"`
	// TTLSeconds specifies lease duration in seconds; zero uses the daemon default.
	TTLSeconds int `json:"ttl_seconds,omitempty"`
}

// ScreenLease represents an active fenced input lease.
type ScreenLease struct {
	// BotID identifies the leased bot display.
	BotID string `json:"bot_id"`
	// Holder identifies the current lease owner.
	Holder string `json:"holder"`
	// Kind is "bot", "takeover", or "teach".
	Kind string `json:"kind"`
	// Fence is the monotonically increasing fencing token required on every InputRequest.
	Fence uint64 `json:"fence"`
	// ExpiresAt is the lease expiration timestamp.
	ExpiresAt time.Time `json:"expires_at"`
}

// ScreenReleaseLeaseRequest releases a previously acquired input lease.
type ScreenReleaseLeaseRequest struct {
	// BotID identifies the bot whose lease should be released.
	BotID string `json:"bot_id"`
	// Fence must match the currently active lease fence.
	Fence uint64 `json:"fence"`
}

// ScreenRevokeRequest revokes an open screen session and invalidates its capability token.
type ScreenRevokeRequest struct {
	// SessionID identifies the ScreenSession to revoke.
	SessionID string `json:"session_id"`
}

// InputKind identifies the type of pointer or keyboard event injected into the box.
type InputKind string

const (
	// InputKindMouseMove moves the pointer to (X, Y).
	InputKindMouseMove InputKind = "mouse_move"
	// InputKindMouseDown presses a pointer button at (X, Y).
	InputKindMouseDown InputKind = "mouse_down"
	// InputKindMouseUp releases a pointer button at (X, Y).
	InputKindMouseUp InputKind = "mouse_up"
	// InputKindClick clicks a pointer button at (X, Y).
	InputKindClick InputKind = "click"
	// InputKindWheel scrolls by (DeltaX, DeltaY) at (X, Y).
	InputKindWheel InputKind = "wheel"
	// InputKindKeyDown presses Key.
	InputKindKeyDown InputKind = "key_down"
	// InputKindKeyUp releases Key.
	InputKindKeyUp InputKind = "key_up"
	// InputKindType types literal UTF-8 Text.
	InputKindType InputKind = "type"
)

// InputRequest injects a pointer or keyboard event into the computer.
type InputRequest struct {
	// BotID identifies the target bot display.
	BotID string `json:"bot_id"`
	// SessionID optionally identifies the ScreenSession; if set, the session must hold ScreenCapabilityControl.
	SessionID string `json:"session_id,omitempty"`
	// Fence is the active ScreenLease.Fence required to authorize input injection.
	Fence uint64 `json:"fence"`
	// Kind selects the pointer or keyboard event type.
	Kind InputKind `json:"kind"`
	// X is the horizontal display coordinate in pixels.
	X int `json:"x,omitempty"`
	// Y is the vertical display coordinate in pixels.
	Y int `json:"y,omitempty"`
	// Button selects the mouse button ("left", "middle", "right").
	Button string `json:"button,omitempty"`
	// DeltaX is horizontal scroll delta.
	DeltaX int `json:"delta_x,omitempty"`
	// DeltaY is vertical scroll delta.
	DeltaY int `json:"delta_y,omitempty"`
	// Key is the key symbol for key_down/key_up events.
	Key string `json:"key,omitempty"`
	// Text is the text payload for InputKindType events.
	Text string `json:"text,omitempty"`
	// Modifiers lists held modifier keys ("ctrl", "shift", "alt", "meta").
	Modifiers []string `json:"modifiers,omitempty"`
}

// InputResult reports the outcome of an InputRequest.
type InputResult struct {
	// Accepted reports whether the input event was injected.
	Accepted bool `json:"accepted"`
	// Fence echoes the validated lease fencing token.
	Fence uint64 `json:"fence"`
}

// BoxHealth reports hugo-boxd version, identity, resource usage, and Chrome liveness.
type BoxHealth struct {
	// Version is the 5-part build version of hugo-boxd.
	Version string `json:"version"`
	// Commit is the short git commit stamped into hugo-boxd.
	Commit string `json:"commit,omitempty"`
	// PublicKey is the base64-encoded Ed25519 identity key pinned by hugod on first connect.
	PublicKey string `json:"public_key,omitempty"`
	// UptimeSeconds is the number of seconds since hugo-boxd started.
	UptimeSeconds int64 `json:"uptime_seconds"`
	// DiskTotalBytes is total capacity of the /home/hugo volume.
	DiskTotalBytes uint64 `json:"disk_total_bytes"`
	// DiskFreeBytes is available capacity on the /home/hugo volume.
	DiskFreeBytes uint64 `json:"disk_free_bytes"`
	// MemTotalBytes is total memory available to the computer.
	MemTotalBytes uint64 `json:"mem_total_bytes"`
	// MemUsedBytes is memory currently in use.
	MemUsedBytes uint64 `json:"mem_used_bytes"`
	// ChromeAlive reports whether at least one Chromium instance is healthy.
	ChromeAlive bool `json:"chrome_alive"`
	// ChromeByBot reports per-bot Chromium liveness keyed by bot ID.
	ChromeByBot map[string]bool `json:"chrome_by_bot,omitempty"`
	// CheckedAt is the timestamp when health was sampled.
	CheckedAt time.Time `json:"checked_at"`
}

// PTYOpenRequest opens an interactive PTY shell session inside the computer.
type PTYOpenRequest struct {
	// Actor identifies the user opening the terminal for audit logging.
	Actor string `json:"actor"`
	// Cwd is the initial working directory inside BoxHomeDir.
	Cwd string `json:"cwd,omitempty"`
	// Cols is the initial terminal width in columns.
	Cols uint16 `json:"cols,omitempty"`
	// Rows is the initial terminal height in rows.
	Rows uint16 `json:"rows,omitempty"`
	// IdleTimeoutSeconds overrides the default 30-minute idle close timeout when positive.
	IdleTimeoutSeconds int `json:"idle_timeout_seconds,omitempty"`
}

// PTYResizeRequest updates the window dimensions of an active PTY session.
type PTYResizeRequest struct {
	// SessionID identifies the PTY session.
	SessionID string `json:"session_id"`
	// Cols is the updated terminal width in columns.
	Cols uint16 `json:"cols"`
	// Rows is the updated terminal height in rows.
	Rows uint16 `json:"rows"`
}

// PTYChunk carries raw terminal bytes on an interactive PTY stream.
type PTYChunk struct {
	// SessionID identifies the PTY session.
	SessionID string `json:"session_id"`
	// Data holds the raw terminal byte stream fragment.
	Data []byte `json:"data"`
}

// ProcessInfo describes a running process inside the computer.
type ProcessInfo struct {
	// PID is the OS process identifier.
	PID int `json:"pid"`
	// PPID is the parent process identifier.
	PPID int `json:"ppid,omitempty"`
	// Command is the process executable and arguments.
	Command string `json:"command"`
	// User is the owning OS user.
	User string `json:"user,omitempty"`
	// State is the OS process state string.
	State string `json:"state,omitempty"`
}

// ProcessListRequest requests the active process list from hugo-boxd.
type ProcessListRequest struct {
	// BotID optionally filters processes associated with a specific bot.
	BotID string `json:"bot_id,omitempty"`
}

// ProcessListResult returns the processes observed inside the computer.
type ProcessListResult struct {
	// Processes lists the running processes.
	Processes []ProcessInfo `json:"processes"`
}

// ProcessKillRequest sends a signal to a process inside the computer.
type ProcessKillRequest struct {
	// PID is the target process identifier.
	PID int `json:"pid"`
	// Signal is the signal name (e.g., "SIGTERM", "SIGKILL"); empty defaults to "SIGTERM".
	Signal string `json:"signal,omitempty"`
}

// ProcessKillResult reports the outcome of a ProcessKillRequest.
type ProcessKillResult struct {
	// PID echoes the targeted process identifier.
	PID int `json:"pid"`
	// Signaled reports whether the signal was delivered.
	Signaled bool `json:"signaled"`
}

// BoxFiles is the home-confined filesystem client interface exposed by Box.Files.
// Every method validates that paths resolve inside BoxHomeDir and returns ErrPathEscape otherwise.
type BoxFiles interface {
	// Read reads bytes from a file under BoxHomeDir.
	Read(ctx context.Context, req FileReadRequest) (*FileReadResult, error)
	// Write writes bytes to a file under BoxHomeDir.
	Write(ctx context.Context, req FileWriteRequest) (*FileWriteResult, error)
	// List lists entries in a directory under BoxHomeDir.
	List(ctx context.Context, req FileListRequest) (*FileListResult, error)
	// Stat returns metadata for a file or directory under BoxHomeDir.
	Stat(ctx context.Context, req FileStatRequest) (*FileStatResult, error)
	// Delete removes a file or directory under BoxHomeDir.
	Delete(ctx context.Context, req FileDeleteRequest) (*FileDeleteResult, error)
	// Watch streams FileWatchEvent values to out until ctx is canceled, closing out before returning.
	Watch(ctx context.Context, req FileWatchRequest, out chan<- FileWatchEvent) error
}

// BoxBrowser is the per-bot Chromium/CDP management client interface exposed by Box.Browser.
type BoxBrowser interface {
	// Ensure starts or returns the running Chromium session for a bot's persistent profile.
	Ensure(ctx context.Context, req BrowserEnsureRequest) (*BrowserSessionInfo, error)
	// Restart restarts a bot's Chromium process, throttled to at most once per 10 minutes.
	Restart(ctx context.Context, req BrowserRestartRequest) (*BrowserRestartResult, error)
	// Status checks Chromium liveness for a bot without starting it.
	Status(ctx context.Context, req BrowserStatusRequest) (*BrowserSessionInfo, error)
}

// BoxScreen is the screen streaming and control-lease client interface exposed by Box.Screen.
type BoxScreen interface {
	// Open opens a view-only or control screen session for a bot.
	Open(ctx context.Context, req ScreenOpenRequest) (*ScreenSession, error)
	// Frames streams ScreenFrame values for sessionID to out until ctx is canceled or the session is revoked,
	// closing out before returning.
	Frames(ctx context.Context, sessionID string, out chan<- ScreenFrame) error
	// AcquireLease acquires a single-controller fenced lease for a bot.
	AcquireLease(ctx context.Context, req ScreenLeaseRequest) (*ScreenLease, error)
	// ReleaseLease releases an active fenced lease.
	ReleaseLease(ctx context.Context, req ScreenReleaseLeaseRequest) error
	// Revoke revokes an open screen session and terminates its frame stream.
	Revoke(ctx context.Context, req ScreenRevokeRequest) error
}

// Box is the client interface to hugo-boxd running inside a companion computer.
type Box interface {
	// Exec executes a command inside the computer, streaming stdout/stderr chunks to out when non-nil
	// and closing out before returning the ExecResult.
	Exec(ctx context.Context, req ExecRequest, out chan<- ExecChunk) (*ExecResult, error)
	// Files returns the BoxHomeDir-confined filesystem service.
	Files() BoxFiles
	// Browser returns the per-bot Chromium/CDP service.
	Browser() BoxBrowser
	// Screen returns the screen streaming and control-lease service.
	Screen() BoxScreen
	// Input injects a pointer or keyboard event guarded by a fenced control lease.
	Input(ctx context.Context, req InputRequest) (*InputResult, error)
	// Health returns hugo-boxd version, uptime, resource usage, and Chrome liveness.
	Health(ctx context.Context) (*BoxHealth, error)
}
