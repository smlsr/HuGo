// Package boxproto implements the authenticated WebSocket + yamux + JSON-RPC 2.0
// transport between hugod and hugo-boxd (BOX-TRANSPORT), including per-computer
// bearer token verification, Ed25519 identity key pinning, and cloud tunnel hub
// relay fallback.
package boxproto

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// Subprotocol is the WebSocket subprotocol negotiated on /box sessions.
	Subprotocol = "hugo.box.v1"

	// ProtocolVersion identifies the challenge-response handshake schema.
	ProtocolVersion = "hugo.box.v1"

	// HeaderRelayToken carries the optional device/relay authentication token
	// when connecting through the cloud tunnel hub relay. Never logged.
	HeaderRelayToken = "X-Hugo-Relay-Token"

	// HeaderComputerID identifies the target companion computer on relayed requests.
	HeaderComputerID = "X-Hugo-Computer-ID"

	// CloseCodeUnauthorized is the WebSocket close code sent on auth refusal.
	CloseCodeUnauthorized = websocket.StatusCode(4401)

	// CloseCodeKeyChanged is the WebSocket close code sent when a box presents
	// an Ed25519 public key different from the pinned identity.
	CloseCodeKeyChanged = websocket.StatusCode(4409)

	// DefaultHandshakeTimeout bounds the Ed25519 challenge-response exchange.
	DefaultHandshakeTimeout = 10 * time.Second

	// DefaultDirectTimeout bounds a direct WebSocket dial before falling back to relay.
	DefaultDirectTimeout = 5 * time.Second

	// DefaultRelayTimeout bounds a relayed WebSocket dial through the tunnel hub.
	DefaultRelayTimeout = 10 * time.Second

	// DefaultKeepAliveInterval is the yamux keepalive ping interval (DESIGN.md §6/§9).
	DefaultKeepAliveInterval = 20 * time.Second

	// DefaultMaxConcurrentStreams caps concurrent JSON-RPC streams per yamux session.
	DefaultMaxConcurrentStreams = 256

	// DefaultMaxFrameBytes caps a single length-prefixed JSON frame on a yamux stream
	// (sized to accommodate 100 MiB base64-encoded file payloads with headroom).
	DefaultMaxFrameBytes = 140 * 1024 * 1024

	// maxHandshakeBytes bounds handshake WebSocket messages before yamux starts.
	maxHandshakeBytes = 64 << 10

	// HandshakeNonceBytes is the size in bytes of the client challenge nonce.
	HandshakeNonceBytes = 32
)

// Standard JSON-RPC 2.0 error codes and supplementary box error codes.
const (
	RPCErrorParse          = -32700
	RPCErrorInvalidRequest = -32600
	RPCErrorMethodNotFound = -32601
	RPCErrorInvalidParams  = -32602
	RPCErrorInternal       = -32603

	// Supplementary application codes complementing ports.BoxRPCError*.
	RPCErrorDirNotEmpty = -32007
	RPCErrorIsDir       = -32008
	RPCErrorNotDir      = -32009
	RPCErrorNotRunning  = -32010
)

// Streaming notification method names emitted on a yamux stream prior to the
// terminal JSON-RPC 2.0 BoxRPCResponse.
const (
	streamNotifyExecChunk    = "exec.chunk"
	streamNotifyFileWatch    = "files.watch.event"
	streamNotifyScreenFrames = "screen.frame"
)

// HandshakeHello is sent by the client immediately after WebSocket upgrade on /box.
type HandshakeHello struct {
	Protocol string `json:"protocol"`
	Nonce    string `json:"nonce"`
}

// HandshakeAuth is returned by hugo-boxd proving possession of its Ed25519 identity key.
type HandshakeAuth struct {
	Protocol  string `json:"protocol"`
	PublicKey string `json:"public_key"`
	Signature string `json:"signature"`
	Version   string `json:"version"`
	Commit    string `json:"commit,omitempty"`
}

// KeyChangedError is returned when hugo-boxd presents an Ed25519 public key that
// does not match the key previously pinned for the computer.
type KeyChangedError struct {
	ComputerID           string
	ExpectedKey          string
	PresentedKey         string
	ExpectedFingerprint  string
	PresentedFingerprint string
}

// Code returns the stable machine-readable error code for key-pin mismatches.
func (e *KeyChangedError) Code() string {
	return httpx.CodeBoxKeyChanged
}

// Error implements error without exposing any bearer token or secret material.
func (e *KeyChangedError) Error() string {
	if e == nil {
		return httpx.CodeBoxKeyChanged
	}
	return fmt.Sprintf(
		"%s: box identity key mismatch for computer %q (expected fp=%s, presented fp=%s)",
		httpx.CodeBoxKeyChanged,
		e.ComputerID,
		e.ExpectedFingerprint,
		e.PresentedFingerprint,
	)
}

// Unwrap lets errors.Is(err, ports.ErrBoxKeyChanged) and httpx.MapError succeed.
func (e *KeyChangedError) Unwrap() error {
	return ports.ErrBoxKeyChanged
}

// AuthError indicates that hugo-boxd or the relay rejected bearer authentication.
// It never includes token values.
type AuthError struct {
	StatusCode int
	ViaRelay   bool
}

// Code returns the stable machine-readable auth refusal code.
func (e *AuthError) Code() string {
	return httpx.CodeInvalidCredentials
}

// Error implements error.
func (e *AuthError) Error() string {
	if e == nil {
		return "box authentication failed"
	}
	if e.ViaRelay {
		return fmt.Sprintf("box relay authentication failed (HTTP %d)", e.StatusCode)
	}
	return fmt.Sprintf("box authentication failed (HTTP %d)", e.StatusCode)
}

// HandshakeSigningPayload builds the domain-separated byte transcript signed by
// hugo-boxd's Ed25519 private key during /box connection setup.
func HandshakeSigningPayload(nonce []byte, version string) []byte {
	buf := make([]byte, 0, len(ProtocolVersion)+1+len(nonce)+1+len(version))
	buf = append(buf, ProtocolVersion...)
	buf = append(buf, 0)
	buf = append(buf, nonce...)
	buf = append(buf, 0)
	buf = append(buf, version...)
	return buf
}

// SignHandshake signs the challenge transcript with priv.
func SignHandshake(priv ed25519.PrivateKey, nonce []byte, version string) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("boxproto: invalid ed25519 private key size %d", len(priv))
	}
	if len(nonce) != HandshakeNonceBytes {
		return nil, fmt.Errorf("boxproto: invalid handshake nonce size %d", len(nonce))
	}
	return ed25519.Sign(priv, HandshakeSigningPayload(nonce, version)), nil
}

// VerifyHandshake verifies sig against pub for the challenge transcript.
func VerifyHandshake(pub ed25519.PublicKey, nonce []byte, version string, sig []byte) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: invalid public key length", ports.ErrBadSignature)
	}
	if len(nonce) != HandshakeNonceBytes {
		return fmt.Errorf("%w: invalid nonce length", ports.ErrBadSignature)
	}
	if len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: invalid signature length", ports.ErrBadSignature)
	}
	if !ed25519.Verify(pub, HandshakeSigningPayload(nonce, version), sig) {
		return fmt.Errorf("%w: handshake ed25519 verification failed", ports.ErrBadSignature)
	}
	return nil
}

// GenerateNonce returns a fresh 32-byte cryptographic random nonce.
func GenerateNonce() ([]byte, error) {
	nonce := make([]byte, HandshakeNonceBytes)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("boxproto: generate nonce: %w", err)
	}
	return nonce, nil
}

// EncodePublicKey encodes an Ed25519 public key as standard base64.
func EncodePublicKey(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(pub)
}

// DecodePublicKey decodes a base64-encoded 32-byte Ed25519 public key.
func DecodePublicKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, fmt.Errorf("boxproto: decode public key: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("boxproto: public key length %d, want %d", len(raw), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(raw), nil
}

// KeyFingerprint returns a short SHA-256 hex digest suitable for structured logs
// and error diagnostics.
func KeyFingerprint(pubKeyB64 string) string {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubKeyB64))
	if err != nil || len(raw) == 0 {
		sum := sha256.Sum256([]byte(pubKeyB64))
		return hex.EncodeToString(sum[:8])
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// ExtractBearerToken parses an HTTP Authorization: Bearer <token> header value.
func ExtractBearerToken(authHeader string) (string, bool) {
	trimmed := strings.TrimSpace(authHeader)
	if len(trimmed) < 7 {
		return "", false
	}
	scheme, rest, ok := strings.Cut(trimmed, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token := strings.TrimSpace(rest)
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", false
	}
	return token, true
}

// VerifyBearerToken verifies an Authorization header against expected using
// constant-time SHA-256 digest comparison (preventing length or byte timing leaks).
func VerifyBearerToken(authHeader, expected string) bool {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return false
	}
	got, ok := ExtractBearerToken(authHeader)
	if !ok {
		return false
	}
	return constantTimeTokenEqual(got, expected)
}

func constantTimeTokenEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1 && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// YamuxConfig returns the canonical HUGO yamux configuration with keepalive and
// no unstructured stderr logging.
func YamuxConfig(keepAlive time.Duration) *yamux.Config {
	cfg := yamux.DefaultConfig()
	if keepAlive <= 0 {
		keepAlive = DefaultKeepAliveInterval
	}
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = keepAlive
	cfg.AcceptBacklog = DefaultMaxConcurrentStreams
	cfg.MaxStreamWindowSize = 512 * 1024
	cfg.ConnectionWriteTimeout = 30 * time.Second
	cfg.StreamOpenTimeout = 30 * time.Second
	cfg.LogOutput = io.Discard
	return cfg
}

// writeFrame writes a single 4-byte big-endian length-prefixed JSON frame to w.
func writeFrame(w io.Writer, v any, maxBytes int) error {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFrameBytes
	}
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("boxproto: marshal frame: %w", err)
	}
	if len(data) == 0 || len(data) > maxBytes {
		return fmt.Errorf("boxproto: frame size %d outside bounds (1..%d)", len(data), maxBytes)
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(data)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// readFrame reads a single 4-byte big-endian length-prefixed JSON frame from r.
func readFrame(r io.Reader, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFrameBytes
	}
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || int(n) > maxBytes {
		return nil, fmt.Errorf("boxproto: invalid frame length %d (max %d)", n, maxBytes)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// ErrorToRPC maps Go and pkg/ports errors into canonical JSON-RPC 2.0 BoxRPCError values.
func ErrorToRPC(err error) *ports.BoxRPCError {
	if err == nil {
		return nil
	}
	var rpcErr *ports.BoxRPCError
	if errors.As(err, &rpcErr) && rpcErr != nil {
		return rpcErr
	}
	switch {
	case errors.Is(err, ports.ErrPathEscape):
		return &ports.BoxRPCError{Code: ports.BoxRPCErrorPathEscape, Message: "path escapes allowed home directory"}
	case errors.Is(err, ports.ErrBoxFileNotFound):
		return &ports.BoxRPCError{Code: ports.BoxRPCErrorFileNotFound, Message: "file not found"}
	case errors.Is(err, ports.ErrBoxFileTooLarge):
		return &ports.BoxRPCError{Code: ports.BoxRPCErrorFileTooLarge, Message: "file exceeds maximum allowed size"}
	case errors.Is(err, ports.ErrBoxLeaseLost):
		return &ports.BoxRPCError{Code: ports.BoxRPCErrorLeaseLost, Message: "box control lease lost"}
	case errors.Is(err, ports.ErrBoxForbidden):
		return &ports.BoxRPCError{Code: ports.BoxRPCErrorForbidden, Message: "box capability forbidden"}
	case errors.Is(err, ports.ErrBoxKeyChanged):
		return &ports.BoxRPCError{Code: ports.BoxRPCErrorKeyChanged, Message: httpx.CodeBoxKeyChanged}
	case errors.Is(err, ports.ErrBoxDirNotEmpty):
		return &ports.BoxRPCError{Code: RPCErrorDirNotEmpty, Message: "directory not empty"}
	case errors.Is(err, ports.ErrBoxIsDir):
		return &ports.BoxRPCError{Code: RPCErrorIsDir, Message: "path is a directory"}
	case errors.Is(err, ports.ErrBoxNotDir):
		return &ports.BoxRPCError{Code: RPCErrorNotDir, Message: "ancestor path is not a directory"}
	case errors.Is(err, ports.ErrComputerNotRunning):
		return &ports.BoxRPCError{Code: RPCErrorNotRunning, Message: "computer not running"}
	case errors.Is(err, ports.ErrInvalidInput):
		return &ports.BoxRPCError{Code: RPCErrorInvalidParams, Message: err.Error()}
	default:
		return &ports.BoxRPCError{Code: RPCErrorInternal, Message: "internal error"}
	}
}

// RPCToError translates a JSON-RPC 2.0 BoxRPCError back into the corresponding
// pkg/ports sentinel error when applicable.
func RPCToError(rpcErr *ports.BoxRPCError) error {
	if rpcErr == nil {
		return nil
	}
	switch rpcErr.Code {
	case ports.BoxRPCErrorPathEscape:
		return fmt.Errorf("%w: %s", ports.ErrPathEscape, rpcErr.Message)
	case ports.BoxRPCErrorFileNotFound:
		return fmt.Errorf("%w: %s", ports.ErrBoxFileNotFound, rpcErr.Message)
	case ports.BoxRPCErrorFileTooLarge:
		return fmt.Errorf("%w: %s", ports.ErrBoxFileTooLarge, rpcErr.Message)
	case ports.BoxRPCErrorLeaseLost:
		return fmt.Errorf("%w: %s", ports.ErrBoxLeaseLost, rpcErr.Message)
	case ports.BoxRPCErrorForbidden:
		return fmt.Errorf("%w: %s", ports.ErrBoxForbidden, rpcErr.Message)
	case ports.BoxRPCErrorKeyChanged:
		return fmt.Errorf("%w: %s", ports.ErrBoxKeyChanged, rpcErr.Message)
	case RPCErrorDirNotEmpty:
		return fmt.Errorf("%w: %s", ports.ErrBoxDirNotEmpty, rpcErr.Message)
	case RPCErrorIsDir:
		return fmt.Errorf("%w: %s", ports.ErrBoxIsDir, rpcErr.Message)
	case RPCErrorNotDir:
		return fmt.Errorf("%w: %s", ports.ErrBoxNotDir, rpcErr.Message)
	case RPCErrorNotRunning:
		return fmt.Errorf("%w: %s", ports.ErrComputerNotRunning, rpcErr.Message)
	case RPCErrorInvalidParams:
		return fmt.Errorf("%w: %s", ports.ErrInvalidInput, rpcErr.Message)
	default:
		return rpcErr
	}
}
