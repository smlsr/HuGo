// Package selfupdate implements hugod's CR-009 background version-policy poller,
// `client.update.required` event emitter, atomic signed update stager, and
// Desktop-app lockstep upgrade coordinator (D-051, docs/spec/VERSIONING.md#V11,
// docs/spec/DOMAIN-FLOWS.md#F23).
package selfupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// HeaderClientVersion carries hugod's build-stamped version on policy polls.
	HeaderClientVersion = "X-Hugo-Client-Version"

	// HeaderClientPlatform identifies this runtime as hugod.
	HeaderClientPlatform = "X-Hugo-Platform"

	// EventTypeClientUpdateRequired is the CR-009 event published when hugod
	// learns its running version is below min_supported_version.
	EventTypeClientUpdateRequired = "client.update.required"

	// BusTopicUpdateStaged is published when a signed hugod binary is verified
	// and atomically staged on disk awaiting Desktop lockstep handoff.
	BusTopicUpdateStaged = "selfupdate.staged"

	// DefaultPollInterval is hugod's background policy polling cadence.
	DefaultPollInterval = 5 * time.Minute

	// DefaultMaxArtifactBytes caps staged binary downloads (256 MiB).
	DefaultMaxArtifactBytes int64 = 256 << 20

	maxPolicyBodyBytes int64 = 64 << 10
)

var (
	// ErrInvalidSignature indicates an Ed25519 manifest signature failed verification.
	ErrInvalidSignature = errors.New("selfupdate: invalid manifest signature")

	// ErrChecksumMismatch indicates a downloaded or staged binary failed SHA-256 verification.
	ErrChecksumMismatch = errors.New("selfupdate: artifact sha256 checksum mismatch")

	// ErrVersionMismatch indicates Desktop requested lockstep handoff for a
	// version that does not match hugod's verified staged version.
	ErrVersionMismatch = errors.New("selfupdate: desktop lockstep version mismatch")

	// ErrNoStagedUpdate indicates lockstep handoff was requested before any
	// signed update was atomically staged.
	ErrNoStagedUpdate = errors.New("selfupdate: no verified staged update available")

	// ErrInvalidHandoffToken indicates ConfirmLockstepApply received an unknown
	// or expired handoff token.
	ErrInvalidHandoffToken = errors.New("selfupdate: invalid lockstep handoff token")

	// ErrUnsafeArtifactURL indicates an artifact URL uses an insecure scheme or
	// disallowed host.
	ErrUnsafeArtifactURL = errors.New("selfupdate: artifact url must use https")

	// ErrArtifactTooLarge indicates an artifact exceeded MaxArtifactBytes.
	ErrArtifactTooLarge = errors.New("selfupdate: artifact exceeds maximum allowed size")

	safeVersionRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+){1,3}([.-][A-Za-z0-9][A-Za-z0-9._-]*)?$`)
	sha256HexRe   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// State describes the current lifecycle state of the self-update coordinator.
type State string

const (
	StateIdle                  State = "idle"
	StateUpdateRequired        State = "update_required"
	StateStaging               State = "staging"
	StateStagedAwaitingDesktop State = "staged_awaiting_desktop"
	StateHandoffReady          State = "handoff_ready"
	StateRestarting            State = "restarting"
	StateRolledBack            State = "rolled_back"
	StateFailed                State = "failed"
)

// PolicyFetcher retrieves the active client_version_policies record for platform.
type PolicyFetcher interface {
	FetchPolicy(ctx context.Context, platform prodcap.Platform, currentVersion string) (prodcap.ClientVersionPolicy, error)
}

// ArtifactFetcher downloads a verified release artifact stream.
type ArtifactFetcher interface {
	OpenArtifact(ctx context.Context, rawURL string) (io.ReadCloser, error)
}

// SignatureVerifier validates an Ed25519 signature over canonical manifest JSON bytes.
type SignatureVerifier interface {
	Verify(keyID string, payload []byte, signature []byte) error
}

// Ed25519Verifier verifies manifest signatures against a static keyring of
// trusted Ed25519 public keys keyed by key ID.
type Ed25519Verifier struct {
	Keys map[string]ed25519.PublicKey
}

// Verify checks signature against payload using Keys[keyID].
func (v Ed25519Verifier) Verify(keyID string, payload []byte, signature []byte) error {
	if len(payload) == 0 || len(signature) != ed25519.SignatureSize {
		return ErrInvalidSignature
	}
	pub, ok := v.Keys[strings.TrimSpace(keyID)]
	if !ok || len(pub) != ed25519.PublicKeySize {
		return ErrInvalidSignature
	}
	if !ed25519.Verify(pub, payload, signature) {
		return ErrInvalidSignature
	}
	return nil
}

// ReleaseManifest describes a signed hugod release binary.
type ReleaseManifest struct {
	Platform    prodcap.Platform `json:"platform"`
	Version     string           `json:"version"`
	URL         string           `json:"url"`
	SHA256      string           `json:"sha256"`
	SizeBytes   int64            `json:"size_bytes,omitempty"`
	PublishedAt time.Time        `json:"published_at,omitempty"`
}

// SignedManifest wraps canonical ReleaseManifest JSON bytes with its detached
// Ed25519 signature and signing key identifier.
type SignedManifest struct {
	KeyID        string `json:"key_id"`
	ManifestJSON []byte `json:"manifest_json"`
	Signature    string `json:"signature"` // base64 (std or raw) or hex encoded 64-byte Ed25519 signature
}

// StagedUpdate records a verified, atomically staged hugod update on disk.
type StagedUpdate struct {
	Platform     prodcap.Platform `json:"platform"`
	Version      string           `json:"version"`
	BinaryPath   string           `json:"binary_path"`
	ManifestPath string           `json:"manifest_path"`
	SHA256       string           `json:"sha256"`
	SizeBytes    int64            `json:"size_bytes"`
	StagedAt     time.Time        `json:"staged_at"`
	KeyID        string           `json:"key_id"`
}

// LockstepState is persisted atomically at <StagingDir>/lockstep.json so the
// Desktop app installer and hugod coordinate upgrades in lockstep without drift.
type LockstepState struct {
	State                State         `json:"state"`
	CurrentVersion       string        `json:"current_version"`
	TargetVersion        string        `json:"target_version,omitempty"`
	DesktopTargetVersion string        `json:"desktop_target_version,omitempty"`
	Staged               *StagedUpdate `json:"staged,omitempty"`
	PreviousVersion      string        `json:"previous_version,omitempty"`
	HandoffTokenHash     string        `json:"handoff_token_hash,omitempty"`
	LastError            string        `json:"last_error,omitempty"`
	UpdatedAt            time.Time     `json:"updated_at"`
}

// LockstepHandoffRequest is supplied by the Desktop app updater before swapping
// binaries so hugod can verify version parity and on-disk artifact integrity.
type LockstepHandoffRequest struct {
	DesktopTargetVersion string `json:"desktop_target_version"`
	DesktopPID           int    `json:"desktop_pid,omitempty"`
}

// LockstepHandoffReceipt is returned to the Desktop app once lockstep parity
// and binary integrity are verified.
type LockstepHandoffReceipt struct {
	TargetVersion string    `json:"target_version"`
	BinaryPath    string    `json:"binary_path"`
	SHA256        string    `json:"sha256"`
	HandoffToken  string    `json:"handoff_token"`
	PreparedAt    time.Time `json:"prepared_at"`
}

// ClientUpdateRequiredEvent is emitted on ports.Bus topic
// EventTypeClientUpdateRequired when hugod must update.
type ClientUpdateRequiredEvent struct {
	Type string                   `json:"type"`
	At   time.Time                `json:"at"`
	Data ClientUpdateRequiredData `json:"data"`
}

// ClientUpdateRequiredData carries non-secret update-required metadata.
type ClientUpdateRequiredData struct {
	Platform            prodcap.Platform `json:"platform"`
	CurrentVersion      string           `json:"current_version"`
	MinSupportedVersion string           `json:"min_supported_version"`
	RecommendedVersion  string           `json:"recommended_version,omitempty"`
	ForceUpdate         bool             `json:"force_update"`
	UpdateURL           string           `json:"update_url,omitempty"`
	ReleaseNotesURL     string           `json:"release_notes_url,omitempty"`
	Message             string           `json:"message,omitempty"`
	Source              string           `json:"source"`
}

// PollResult summarizes a single policy poll cycle.
type PollResult struct {
	Policy       prodcap.ClientVersionPolicy
	Evaluation   prodcap.ClientVersionEvaluation
	EventEmitted bool
}

// Status is a thread-safe snapshot of the coordinator's current state.
type Status struct {
	State          State
	CurrentVersion string
	LastPolledAt   time.Time
	LastPolicy     *prodcap.ClientVersionPolicy
	LastEvaluation *prodcap.ClientVersionEvaluation
	Staged         *StagedUpdate
	Lockstep       LockstepState
}

// Config configures a hugod self-update Coordinator.
type Config struct {
	// CurrentVersion defaults to buildinfo.Version when empty.
	CurrentVersion string

	// Platform defaults to prodcap.PlatformHugod.
	Platform prodcap.Platform

	// StagingDir is the root directory for atomic staging (typically <DataDir>/updates).
	StagingDir string

	// PollInterval sets the background policy poll cadence (default 5m).
	PollInterval time.Duration

	// MaxArtifactBytes caps downloaded update payloads (default 256 MiB).
	MaxArtifactBytes int64

	// AllowLoopbackHTTP allows http://127.0.0.1 / http://localhost URLs in local
	// dev and unit tests. Never enable in production.
	AllowLoopbackHTTP bool

	// PolicyFetcher retrieves client_version_policies from hugo-cloud.
	PolicyFetcher PolicyFetcher

	// ArtifactFetcher downloads release binaries during StageUpdate.
	ArtifactFetcher ArtifactFetcher

	// Verifier verifies Ed25519 signatures on SignedManifest before staging.
	Verifier SignatureVerifier

	// Bus publishes client.update.required and selfupdate.staged events.
	Bus ports.Bus

	// Clock supplies time and poll timer channels (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured inf.cap_update_gate_hugod log records.
	Logger *slog.Logger

	// Telemetry optionally supplies OTel providers for tracing.
	Telemetry *telemetry.Providers

	// OnUpdateRequired is an optional callback invoked when a mandatory update
	// is detected and client.update.required is emitted.
	OnUpdateRequired func(ctx context.Context, evt ClientUpdateRequiredEvent)

	// OnRestartRequested is an optional callback invoked after
	// ConfirmLockstepApply succeeds so hugod drains and restarts in lockstep.
	OnRestartRequested func(ctx context.Context, staged StagedUpdate) error
}

// Coordinator polls hugo-cloud for hugod's version policy, emits
// client.update.required events, atomically stages signed updates, and
// coordinates Desktop app lockstep upgrades.
type Coordinator struct {
	currentVersion     string
	platform           prodcap.Platform
	stagingDir         string
	pollInterval       time.Duration
	maxArtifactBytes   int64
	allowLoopbackHTTP  bool
	policyFetcher      PolicyFetcher
	artifactFetcher    ArtifactFetcher
	verifier           SignatureVerifier
	bus                ports.Bus
	clock              ports.Clock
	logger             *slog.Logger
	tracer             trace.Tracer
	onUpdateRequired   func(ctx context.Context, evt ClientUpdateRequiredEvent)
	onRestartRequested func(ctx context.Context, staged StagedUpdate) error

	mu               sync.Mutex
	state            State
	lastPolledAt     time.Time
	lastPolicy       *prodcap.ClientVersionPolicy
	lastEval         *prodcap.ClientVersionEvaluation
	lastEmittedKey   string
	staged           *StagedUpdate
	handoffTokenHash string
	lockstep         LockstepState
}

// New constructs a self-update Coordinator.
func New(cfg Config) *Coordinator {
	ver := strings.TrimSpace(cfg.CurrentVersion)
	if ver == "" {
		ver = strings.TrimSpace(buildinfo.FullVersion())
	}
	plat := cfg.Platform
	if !plat.Valid() {
		plat = prodcap.PlatformHugod
	}
	pollInterval := cfg.PollInterval
	if pollInterval <= 0 {
		pollInterval = DefaultPollInterval
	}
	maxBytes := cfg.MaxArtifactBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxArtifactBytes
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	var tracer trace.Tracer
	if cfg.Telemetry != nil && cfg.Telemetry.TracerProvider != nil {
		tracer = cfg.Telemetry.TracerProvider.Tracer("hugo/selfupdate")
	}

	c := &Coordinator{
		currentVersion:     ver,
		platform:           plat,
		stagingDir:         strings.TrimSpace(cfg.StagingDir),
		pollInterval:       pollInterval,
		maxArtifactBytes:   maxBytes,
		allowLoopbackHTTP:  cfg.AllowLoopbackHTTP,
		policyFetcher:      cfg.PolicyFetcher,
		artifactFetcher:    cfg.ArtifactFetcher,
		verifier:           cfg.Verifier,
		bus:                cfg.Bus,
		clock:              clk,
		logger:             logger,
		tracer:             tracer,
		onUpdateRequired:   cfg.OnUpdateRequired,
		onRestartRequested: cfg.OnRestartRequested,
		state:              StateIdle,
		lockstep: LockstepState{
			State:          StateIdle,
			CurrentVersion: ver,
			UpdatedAt:      clk.Now().UTC(),
		},
	}
	c.rehydrateFromDisk()
	return c
}

// PollOnce fetches the latest version policy for hugod, evaluates it against
// CurrentVersion, and emits client.update.required when a mandatory update is
// required (deduplicated per policy threshold).
func (c *Coordinator) PollOnce(ctx context.Context) (PollResult, error) {
	if c == nil {
		return PollResult{}, errors.New("selfupdate: nil coordinator")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if c.policyFetcher == nil {
		return PollResult{}, errors.New("selfupdate: policy fetcher not configured")
	}
	if c.tracer != nil {
		var span trace.Span
		ctx, span = c.tracer.Start(ctx, "selfupdate.poll")
		defer span.End()
		span.SetAttributes(attribute.String("platform", string(c.platform)))
	}

	pol, err := c.policyFetcher.FetchPolicy(ctx, c.platform, c.currentVersion)
	if err != nil {
		var forceErr *ForceUpdateRequiredError
		if errors.As(err, &forceErr) {
			pol = prodcap.ClientVersionPolicy{
				Platform:            c.platform,
				MinSupportedVersion: forceErr.MinSupportedVersion,
				RecommendedVersion:  forceErr.RecommendedVersion,
				ForceUpdate:         true,
				UpdateURL:           forceErr.UpdateURL,
				ReleaseNotesURL:     forceErr.ReleaseNotesURL,
				Message:             forceErr.Message,
			}
			effectiveMin := effectiveRequiredVersion(pol.MinSupportedVersion, pol.RecommendedVersion, true)
			eval := prodcap.ClientVersionEvaluation{
				Platform:            c.platform,
				ClientVersion:       c.currentVersion,
				Status:              prodcap.VersionUpdateRequired,
				ForceUpdate:         true,
				MinSupportedVersion: effectiveMin,
				RecommendedVersion:  pol.RecommendedVersion,
				UpdateURL:           pol.UpdateURL,
				ReleaseNotesURL:     pol.ReleaseNotesURL,
				Message:             pol.Message,
			}
			emitted := c.recordPollAndMaybeEmit(ctx, pol, eval, "http_426")
			return PollResult{Policy: pol, Evaluation: eval, EventEmitted: emitted}, nil
		}
		c.logEvent(ctx, slog.LevelWarn, "poll_error", "fetch_failed")
		return PollResult{}, err
	}

	if pol.Platform == "" {
		pol.Platform = c.platform
	}
	pol.MinSupportedVersion = normalizePolicyVersion(pol.MinSupportedVersion)
	if strings.TrimSpace(pol.RecommendedVersion) == "" {
		pol.RecommendedVersion = pol.MinSupportedVersion
	} else {
		pol.RecommendedVersion = normalizePolicyVersion(pol.RecommendedVersion)
	}
	normVersion := normalizePolicyVersion(c.currentVersion)
	eval, err := prodcap.EvaluatePolicy(pol, normVersion)
	if err != nil {
		c.logEvent(ctx, slog.LevelWarn, "poll_error", "evaluate_failed")
		return PollResult{}, err
	}
	eval.ClientVersion = c.currentVersion
	if effectiveMin := effectiveRequiredVersion(pol.MinSupportedVersion, pol.RecommendedVersion, pol.ForceUpdate); effectiveMin != "" {
		eval.MinSupportedVersion = effectiveMin
	}

	emitted := c.recordPollAndMaybeEmit(ctx, pol, eval, "policy_poll")
	return PollResult{
		Policy:       pol,
		Evaluation:   eval,
		EventEmitted: emitted,
	}, nil
}

func (c *Coordinator) recordPollAndMaybeEmit(
	ctx context.Context,
	pol prodcap.ClientVersionPolicy,
	eval prodcap.ClientVersionEvaluation,
	source string,
) bool {
	now := c.clock.Now().UTC()
	var shouldEmit bool
	var evt ClientUpdateRequiredEvent

	c.mu.Lock()
	polCopy := pol
	evalCopy := eval
	c.lastPolledAt = now
	c.lastPolicy = &polCopy
	c.lastEval = &evalCopy

	if eval.Status == prodcap.VersionUpdateRequired && eval.ForceUpdate {
		effectiveMin := effectiveRequiredVersion(pol.MinSupportedVersion, pol.RecommendedVersion, pol.ForceUpdate)
		dedupKey := fmt.Sprintf("%s|%s|%t|%s", effectiveMin, pol.RecommendedVersion, pol.ForceUpdate, pol.UpdateURL)
		switch c.state {
		case StateStagedAwaitingDesktop, StateHandoffReady:
			// Preserve active staged/lockstep handoff state across polls when
			// the staged binary already satisfies or matches the required target.
			if !stagedSatisfiesVersion(c.staged, effectiveMin) {
				c.state = StateUpdateRequired
				c.handoffTokenHash = ""
				c.lockstep.State = StateUpdateRequired
				c.lockstep.TargetVersion = effectiveMin
				c.lockstep.HandoffTokenHash = ""
				c.lockstep.UpdatedAt = now
				_ = c.persistLockstepLocked()
			}
		case StateStaging:
			// Active download in progress; allow StageUpdate to complete unless
			// no staged binary is expected to satisfy the newer target.
		case StateRestarting:
			// If a newer mandatory version supersedes the staged binary or the
			// staged binary is missing, recover to StateUpdateRequired instead
			// of staying wedged in StateRestarting.
			if !stagedSatisfiesVersion(c.staged, effectiveMin) {
				c.state = StateUpdateRequired
				c.handoffTokenHash = ""
				c.lockstep.State = StateUpdateRequired
				c.lockstep.TargetVersion = effectiveMin
				c.lockstep.HandoffTokenHash = ""
				c.lockstep.UpdatedAt = now
				_ = c.persistLockstepLocked()
			}
		case StateUpdateRequired:
			if c.lockstep.TargetVersion != effectiveMin {
				c.lockstep.TargetVersion = effectiveMin
				c.lockstep.UpdatedAt = now
				_ = c.persistLockstepLocked()
			}
		case StateIdle, StateRolledBack, StateFailed:
			c.state = StateUpdateRequired
			c.lockstep.State = StateUpdateRequired
			c.lockstep.TargetVersion = effectiveMin
			c.lockstep.UpdatedAt = now
			_ = c.persistLockstepLocked()
		default:
			c.state = StateUpdateRequired
			c.handoffTokenHash = ""
			c.lockstep.State = StateUpdateRequired
			c.lockstep.TargetVersion = effectiveMin
			c.lockstep.HandoffTokenHash = ""
			c.lockstep.UpdatedAt = now
			_ = c.persistLockstepLocked()
		}
		if c.lastEmittedKey != dedupKey {
			c.lastEmittedKey = dedupKey
			shouldEmit = true
			evt = ClientUpdateRequiredEvent{
				Type: EventTypeClientUpdateRequired,
				At:   now,
				Data: ClientUpdateRequiredData{
					Platform:            c.platform,
					CurrentVersion:      c.currentVersion,
					MinSupportedVersion: effectiveMin,
					RecommendedVersion:  pol.RecommendedVersion,
					ForceUpdate:         true,
					UpdateURL:           pol.UpdateURL,
					ReleaseNotesURL:     pol.ReleaseNotesURL,
					Message:             pol.Message,
					Source:              source,
				},
			}
		}
	} else {
		c.lastEmittedKey = ""
	}
	c.mu.Unlock()

	if shouldEmit {
		c.logEvent(ctx, slog.LevelWarn, "update_required", source)
		c.publishEvent(ctx, EventTypeClientUpdateRequired, evt)
		if c.onUpdateRequired != nil {
			c.onUpdateRequired(ctx, evt)
		}
	}
	return shouldEmit
}

// Run executes an immediate poll followed by periodic polling on PollInterval
// until ctx is canceled.
func (c *Coordinator) Run(ctx context.Context) error {
	if c == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	_, _ = c.PollOnce(ctx)
	for {
		timerCh := c.clock.After(c.pollInterval)
		select {
		case <-ctx.Done():
			return nil
		case <-timerCh:
			if ctx.Err() != nil {
				return nil
			}
			_, _ = c.PollOnce(ctx)
		}
	}
}

// StageUpdate verifies signedManifest's Ed25519 signature, downloads the hugod
// release binary with bounded size, verifies its SHA-256 checksum, and stages
// the binary + manifest + lockstep pointer atomically on disk for Desktop
// lockstep handoff.
func (c *Coordinator) StageUpdate(ctx context.Context, signed SignedManifest) (StagedUpdate, error) {
	if c == nil {
		return StagedUpdate{}, errors.New("selfupdate: nil coordinator")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if c.verifier == nil {
		return StagedUpdate{}, fmt.Errorf("%w: no signature verifier configured", ErrInvalidSignature)
	}
	if c.artifactFetcher == nil {
		return StagedUpdate{}, errors.New("selfupdate: artifact fetcher not configured")
	}
	if c.stagingDir == "" {
		return StagedUpdate{}, errors.New("selfupdate: staging dir not configured")
	}

	if c.tracer != nil {
		var span trace.Span
		ctx, span = c.tracer.Start(ctx, "selfupdate.stage")
		defer span.End()
	}

	sigBytes, err := decodeSignature(signed.Signature)
	if err != nil {
		c.recordFailure("invalid_signature")
		return StagedUpdate{}, ErrInvalidSignature
	}
	if err := c.verifier.Verify(signed.KeyID, signed.ManifestJSON, sigBytes); err != nil {
		c.recordFailure("invalid_signature")
		c.logEvent(ctx, slog.LevelWarn, "stage_rejected", "invalid_signature")
		return StagedUpdate{}, ErrInvalidSignature
	}

	var manifest ReleaseManifest
	if err := json.Unmarshal(signed.ManifestJSON, &manifest); err != nil {
		c.recordFailure("malformed_manifest")
		return StagedUpdate{}, fmt.Errorf("%w: malformed manifest: %v", ports.ErrInvalidInput, err)
	}
	if err := c.validateManifest(manifest); err != nil {
		c.recordFailure("invalid_manifest")
		return StagedUpdate{}, err
	}

	c.mu.Lock()
	c.state = StateStaging
	c.lockstep.State = StateStaging
	c.lockstep.TargetVersion = manifest.Version
	c.lockstep.LastError = ""
	c.lockstep.UpdatedAt = c.clock.Now().UTC()
	_ = c.persistLockstepLocked()
	c.mu.Unlock()

	tmpDir := filepath.Join(c.stagingDir, ".tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		c.recordFailure("staging_dir_error")
		return StagedUpdate{}, fmt.Errorf("selfupdate: create tmp dir: %w", err)
	}

	rc, err := c.artifactFetcher.OpenArtifact(ctx, manifest.URL)
	if err != nil {
		c.recordFailure("download_failed")
		return StagedUpdate{}, fmt.Errorf("selfupdate: download artifact: %w", err)
	}
	defer func() { _ = rc.Close() }()

	tmpFile, err := os.CreateTemp(tmpDir, "hugod-stage-*.bin")
	if err != nil {
		c.recordFailure("tempfile_error")
		return StagedUpdate{}, fmt.Errorf("selfupdate: create temp artifact: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(rc, c.maxArtifactBytes+1)
	written, copyErr := io.Copy(io.MultiWriter(tmpFile, hasher), limited)
	if copyErr != nil {
		_ = tmpFile.Close()
		c.recordFailure("download_io_error")
		return StagedUpdate{}, fmt.Errorf("selfupdate: read artifact: %w", copyErr)
	}
	if written > c.maxArtifactBytes {
		_ = tmpFile.Close()
		c.recordFailure("artifact_too_large")
		return StagedUpdate{}, ErrArtifactTooLarge
	}
	if manifest.SizeBytes > 0 && written != manifest.SizeBytes {
		_ = tmpFile.Close()
		c.recordFailure("size_mismatch")
		return StagedUpdate{}, fmt.Errorf("%w: got %d bytes, manifest declares %d", ErrChecksumMismatch, written, manifest.SizeBytes)
	}

	gotHash := hex.EncodeToString(hasher.Sum(nil))
	wantHash := strings.ToLower(strings.TrimSpace(manifest.SHA256))
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(wantHash)) != 1 {
		_ = tmpFile.Close()
		c.recordFailure("checksum_mismatch")
		c.logEvent(ctx, slog.LevelWarn, "stage_rejected", "checksum_mismatch")
		return StagedUpdate{}, ErrChecksumMismatch
	}

	if err := tmpFile.Chmod(0o700); err != nil {
		_ = tmpFile.Close()
		c.recordFailure("chmod_error")
		return StagedUpdate{}, fmt.Errorf("selfupdate: chmod staged binary: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		c.recordFailure("fsync_error")
		return StagedUpdate{}, fmt.Errorf("selfupdate: fsync staged binary: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		c.recordFailure("close_error")
		return StagedUpdate{}, fmt.Errorf("selfupdate: close staged binary: %w", err)
	}

	versionDir := filepath.Join(c.stagingDir, "staged", manifest.Version)
	if err := os.MkdirAll(versionDir, 0o700); err != nil {
		c.recordFailure("version_dir_error")
		return StagedUpdate{}, fmt.Errorf("selfupdate: create version dir: %w", err)
	}

	finalBinPath := filepath.Join(versionDir, "hugod")
	if err := os.Rename(tmpPath, finalBinPath); err != nil {
		c.recordFailure("rename_error")
		return StagedUpdate{}, fmt.Errorf("selfupdate: atomic rename binary: %w", err)
	}
	cleanupTmp = false

	manifestPath := filepath.Join(versionDir, "manifest.json")
	if err := writeFileAtomic(manifestPath, signed.ManifestJSON, 0o600); err != nil {
		c.recordFailure("manifest_write_error")
		return StagedUpdate{}, fmt.Errorf("selfupdate: write staged manifest: %w", err)
	}

	now := c.clock.Now().UTC()
	staged := StagedUpdate{
		Platform:     manifest.Platform,
		Version:      manifest.Version,
		BinaryPath:   finalBinPath,
		ManifestPath: manifestPath,
		SHA256:       gotHash,
		SizeBytes:    written,
		StagedAt:     now,
		KeyID:        strings.TrimSpace(signed.KeyID),
	}

	stagedJSON, err := json.MarshalIndent(staged, "", "  ")
	if err != nil {
		return StagedUpdate{}, err
	}
	if err := writeFileAtomic(filepath.Join(c.stagingDir, "current.json"), stagedJSON, 0o600); err != nil {
		c.recordFailure("current_pointer_error")
		return StagedUpdate{}, fmt.Errorf("selfupdate: write current pointer: %w", err)
	}

	c.mu.Lock()
	if c.staged != nil {
		c.lockstep.PreviousVersion = c.staged.Version
	}
	stagedCopy := staged
	c.staged = &stagedCopy
	c.state = StateStagedAwaitingDesktop
	c.handoffTokenHash = ""
	c.lockstep.State = StateStagedAwaitingDesktop
	c.lockstep.TargetVersion = staged.Version
	c.lockstep.Staged = &stagedCopy
	c.lockstep.HandoffTokenHash = ""
	c.lockstep.LastError = ""
	c.lockstep.UpdatedAt = now
	persistErr := c.persistLockstepLocked()
	c.mu.Unlock()
	if persistErr != nil {
		return StagedUpdate{}, fmt.Errorf("selfupdate: persist lockstep state: %w", persistErr)
	}

	c.logEvent(ctx, slog.LevelInfo, "staged_awaiting_desktop", staged.Version)
	c.publishEvent(ctx, BusTopicUpdateStaged, staged)
	return staged, nil
}

// PrepareDesktopLockstep coordinates Desktop app lockstep handoff: it verifies
// that Desktop's target version matches hugod's staged version, re-hashes the
// staged binary on disk to guard against tampering, mints a one-time handoff
// token, and transitions lockstep.json to StateHandoffReady.
func (c *Coordinator) PrepareDesktopLockstep(ctx context.Context, req LockstepHandoffRequest) (LockstepHandoffReceipt, error) {
	if c == nil {
		return LockstepHandoffReceipt{}, errors.New("selfupdate: nil coordinator")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	desktopVer := strings.TrimSpace(req.DesktopTargetVersion)
	if desktopVer == "" {
		return LockstepHandoffReceipt{}, fmt.Errorf("%w: desktop_target_version is required", ErrVersionMismatch)
	}

	c.mu.Lock()
	if c.staged == nil {
		c.mu.Unlock()
		return LockstepHandoffReceipt{}, ErrNoStagedUpdate
	}
	staged := *c.staged
	c.mu.Unlock()

	cmp, err := prodcap.CompareVersions(normalizePolicyVersion(desktopVer), normalizePolicyVersion(staged.Version))
	if err != nil || cmp != 0 {
		return LockstepHandoffReceipt{}, fmt.Errorf("%w: desktop=%q hugod_staged=%q", ErrVersionMismatch, desktopVer, staged.Version)
	}

	// Re-verify the staged binary digest on disk immediately before handoff (TOCTOU guard).
	actualHash, err := fileSHA256(staged.BinaryPath)
	if err != nil {
		return LockstepHandoffReceipt{}, fmt.Errorf("selfupdate: verify staged binary: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(actualHash), []byte(staged.SHA256)) != 1 {
		c.recordFailure("staged_binary_tampered")
		return LockstepHandoffReceipt{}, ErrChecksumMismatch
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return LockstepHandoffReceipt{}, fmt.Errorf("selfupdate: mint handoff token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)
	tokenSum := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(tokenSum[:])
	now := c.clock.Now().UTC()

	c.mu.Lock()
	c.state = StateHandoffReady
	c.handoffTokenHash = tokenHash
	c.lockstep.State = StateHandoffReady
	c.lockstep.DesktopTargetVersion = desktopVer
	c.lockstep.HandoffTokenHash = tokenHash
	c.lockstep.LastError = ""
	c.lockstep.UpdatedAt = now
	persistErr := c.persistLockstepLocked()
	c.mu.Unlock()
	if persistErr != nil {
		return LockstepHandoffReceipt{}, fmt.Errorf("selfupdate: persist lockstep handoff: %w", persistErr)
	}

	c.logEvent(ctx, slog.LevelInfo, "handoff_ready", staged.Version)
	return LockstepHandoffReceipt{
		TargetVersion: staged.Version,
		BinaryPath:    staged.BinaryPath,
		SHA256:        staged.SHA256,
		HandoffToken:  token,
		PreparedAt:    now,
	}, nil
}

// ConfirmLockstepApply validates the Desktop handoff token, persists
// StateRestarting, and invokes OnRestartRequested so hugod drains and restarts
// into the staged binary in lockstep with Desktop.
func (c *Coordinator) ConfirmLockstepApply(ctx context.Context, handoffToken string) error {
	if c == nil {
		return errors.New("selfupdate: nil coordinator")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(handoffToken)))
	gotHash := hex.EncodeToString(sum[:])

	c.mu.Lock()
	if c.state != StateHandoffReady || c.staged == nil || c.handoffTokenHash == "" {
		c.mu.Unlock()
		return ErrInvalidHandoffToken
	}
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(c.handoffTokenHash)) != 1 {
		c.mu.Unlock()
		return ErrInvalidHandoffToken
	}
	staged := *c.staged
	prevState := c.state
	prevTokenHash := c.handoffTokenHash
	prevLockstep := c.lockstep
	c.state = StateRestarting
	c.handoffTokenHash = ""
	c.lockstep.State = StateRestarting
	c.lockstep.HandoffTokenHash = ""
	c.lockstep.UpdatedAt = c.clock.Now().UTC()
	if persistErr := c.persistLockstepLocked(); persistErr != nil {
		c.state = prevState
		c.handoffTokenHash = prevTokenHash
		c.lockstep = prevLockstep
		c.mu.Unlock()
		return fmt.Errorf("selfupdate: persist restarting state: %w", persistErr)
	}
	c.mu.Unlock()

	c.logEvent(ctx, slog.LevelInfo, "lockstep_apply", staged.Version)
	if c.onRestartRequested != nil {
		if err := c.onRestartRequested(ctx, staged); err != nil {
			c.mu.Lock()
			// Roll back only if no concurrent state change (such as Rollback or
			// StageUpdate) superseded StateRestarting while the hook was running.
			if c.state == StateRestarting {
				c.state = prevState
				c.handoffTokenHash = prevTokenHash
				c.lockstep = prevLockstep
				c.lockstep.LastError = "restart_requested_failed"
				c.lockstep.UpdatedAt = c.clock.Now().UTC()
				_ = c.persistLockstepLocked()
			}
			c.mu.Unlock()
			c.logEvent(ctx, slog.LevelWarn, "lockstep_apply_failed", staged.Version)
			return err
		}
	}
	return nil
}

// Rollback aborts a pending lockstep handoff and records StateRolledBack
// without modifying the running binary.
func (c *Coordinator) Rollback(ctx context.Context, reason string) error {
	if c == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	c.state = StateRolledBack
	c.handoffTokenHash = ""
	c.lockstep.State = StateRolledBack
	c.lockstep.HandoffTokenHash = ""
	c.lockstep.LastError = strings.TrimSpace(reason)
	c.lockstep.UpdatedAt = c.clock.Now().UTC()
	err := c.persistLockstepLocked()
	c.mu.Unlock()
	c.logEvent(ctx, slog.LevelWarn, "rolled_back", strings.TrimSpace(reason))
	return err
}

// Status returns a snapshot of the coordinator's current state.
func (c *Coordinator) Status() Status {
	if c == nil {
		return Status{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	out := Status{
		State:          c.state,
		CurrentVersion: c.currentVersion,
		LastPolledAt:   c.lastPolledAt,
		Lockstep:       c.lockstep,
	}
	if c.lastPolicy != nil {
		p := *c.lastPolicy
		out.LastPolicy = &p
	}
	if c.lastEval != nil {
		e := *c.lastEval
		out.LastEvaluation = &e
	}
	if c.staged != nil {
		s := *c.staged
		out.Staged = &s
		out.Lockstep.Staged = &s
	}
	return out
}

func (c *Coordinator) validateManifest(m ReleaseManifest) error {
	if m.Platform != c.platform {
		return fmt.Errorf("%w: manifest platform %q does not match %q", ports.ErrInvalidInput, m.Platform, c.platform)
	}
	ver := strings.TrimSpace(m.Version)
	if ver == "" || !safeVersionRe.MatchString(ver) || strings.Contains(ver, "..") || strings.ContainsAny(ver, `/\`) {
		return fmt.Errorf("%w: invalid manifest version %q", ports.ErrInvalidInput, m.Version)
	}
	if _, err := prodcap.CompareVersions(normalizePolicyVersion(ver), normalizePolicyVersion(ver)); err != nil {
		return fmt.Errorf("%w: unparseable manifest version %q", ports.ErrInvalidInput, m.Version)
	}
	if !sha256HexRe.MatchString(strings.ToLower(strings.TrimSpace(m.SHA256))) {
		return fmt.Errorf("%w: manifest sha256 must be 64 lowercase hex chars", ports.ErrInvalidInput)
	}
	if m.SizeBytes < 0 || m.SizeBytes > c.maxArtifactBytes {
		return ErrArtifactTooLarge
	}
	return validateArtifactURL(m.URL, c.allowLoopbackHTTP)
}

func (c *Coordinator) recordFailure(reason string) {
	c.mu.Lock()
	c.state = StateFailed
	c.lockstep.State = StateFailed
	c.lockstep.LastError = reason
	c.lockstep.UpdatedAt = c.clock.Now().UTC()
	_ = c.persistLockstepLocked()
	c.mu.Unlock()
}

func (c *Coordinator) persistLockstepLocked() error {
	if c.stagingDir == "" {
		return nil
	}
	if err := os.MkdirAll(c.stagingDir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c.lockstep, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(c.stagingDir, "lockstep.json"), data, 0o600)
}

func (c *Coordinator) rehydrateFromDisk() {
	if c.stagingDir == "" {
		return
	}

	normCurrent := normalizePolicyVersion(c.currentVersion)
	isVersionAlreadyInstalled := func(ver string) bool {
		v := normalizePolicyVersion(ver)
		if v == "" || normCurrent == "" {
			return false
		}
		cmp, err := prodcap.CompareVersions(normCurrent, v)
		return err == nil && cmp >= 0
	}

	currentPath := filepath.Join(c.stagingDir, "current.json")
	var currentStaged *StagedUpdate
	if raw, err := os.ReadFile(currentPath); err == nil {
		var s StagedUpdate
		if jsonErr := json.Unmarshal(raw, &s); jsonErr == nil {
			if valid, ok := c.validatePersistedStaged(s); ok {
				if isVersionAlreadyInstalled(valid.Version) {
					// Already-installed current.json is stale: clean it up so it
					// never shadows or discards newer lockstep.json state.
					_ = os.Remove(currentPath)
				} else {
					currentStaged = &valid
				}
			}
		} else {
			c.logEvent(context.Background(), slog.LevelWarn, "rehydrate_skipped", "malformed_current_json")
		}
	}

	var (
		persisted   LockstepState
		hasLockstep bool
	)
	if raw, err := os.ReadFile(filepath.Join(c.stagingDir, "lockstep.json")); err == nil {
		if jsonErr := json.Unmarshal(raw, &persisted); jsonErr == nil {
			hasLockstep = true
		} else {
			c.logEvent(context.Background(), slog.LevelWarn, "rehydrate_skipped", "malformed_lockstep_json")
		}
	}

	var staged *StagedUpdate
	if hasLockstep && persisted.Staged != nil {
		if valid, ok := c.validatePersistedStaged(*persisted.Staged); ok && !isVersionAlreadyInstalled(valid.Version) {
			staged = &valid
		}
	}
	// Only fall back to current.json when no lockstep.json exists or when
	// lockstep.json itself represents a staged/handoff/staging state; never let
	// an older current.json overwrite explicit UpdateRequired/Failed/RolledBack/Idle
	// lockstep state when persisted.Staged == nil.
	if staged == nil && currentStaged != nil {
		if !hasLockstep || persisted.State == StateStagedAwaitingDesktop || persisted.State == StateHandoffReady || persisted.State == StateStaging {
			staged = currentStaged
		}
	}

	// Determine the authoritative target version from lockstep.json first (falling
	// back to staged.Version only when lockstep.json omits TargetVersion).
	// If the running hugod version has already reached or surpassed the target,
	// treat the upgrade as complete and stay in StateIdle.
	targetVer := ""
	if hasLockstep && strings.TrimSpace(persisted.TargetVersion) != "" {
		targetVer = strings.TrimSpace(persisted.TargetVersion)
	} else if staged != nil {
		targetVer = staged.Version
	}
	if targetVer != "" && isVersionAlreadyInstalled(targetVer) {
		if hasLockstep && persisted.CurrentVersion != "" && persisted.CurrentVersion != c.currentVersion {
			c.lockstep.PreviousVersion = persisted.CurrentVersion
		}
		return
	}

	if hasLockstep {
		persisted.CurrentVersion = c.currentVersion
		if staged != nil {
			s1 := *staged
			s2 := *staged
			c.staged = &s1
			persisted.Staged = &s2
			if strings.TrimSpace(persisted.TargetVersion) == "" {
				persisted.TargetVersion = staged.Version
			}
		} else {
			persisted.Staged = nil
		}

		tokenHash := strings.TrimSpace(persisted.HandoffTokenHash)
		persistRecovered := false
		switch persisted.State {
		case StateHandoffReady:
			if c.staged != nil && tokenHash != "" {
				c.state = StateHandoffReady
				c.handoffTokenHash = tokenHash
				persisted.HandoffTokenHash = tokenHash
			} else if c.staged != nil {
				c.state = StateStagedAwaitingDesktop
				persisted.State = StateStagedAwaitingDesktop
				persisted.HandoffTokenHash = ""
			} else {
				c.state = StateIdle
				persisted.State = StateIdle
				persisted.HandoffTokenHash = ""
			}
		case StateStagedAwaitingDesktop:
			if c.staged != nil {
				c.state = StateStagedAwaitingDesktop
			} else {
				c.state = StateIdle
				persisted.State = StateIdle
			}
			persisted.HandoffTokenHash = ""
		case StateStaging:
			// An interrupted Staging download before atomic rename falls back
			// to any previously verified staged binary, or Idle.
			if c.staged != nil {
				c.state = StateStagedAwaitingDesktop
				persisted.State = StateStagedAwaitingDesktop
			} else {
				c.state = StateIdle
				persisted.State = StateIdle
			}
			persisted.HandoffTokenHash = ""
		case StateRestarting:
			// hugod restarted while still running a version older than targetVer,
			// so the OS/supervisor restart did NOT switch to the target binary.
			// Recover cleanly instead of staying wedged in StateRestarting across polls.
			if strings.TrimSpace(persisted.TargetVersion) != "" || c.staged != nil {
				c.state = StateUpdateRequired
				persisted.State = StateUpdateRequired
			} else {
				c.state = StateFailed
				persisted.State = StateFailed
			}
			persisted.HandoffTokenHash = ""
			persisted.LastError = "incomplete_restart"
			persisted.UpdatedAt = c.clock.Now().UTC()
			persistRecovered = true
			c.logEvent(context.Background(), slog.LevelWarn, "rehydrate_incomplete_restart", persisted.TargetVersion)
		case StateUpdateRequired, StateRolledBack, StateFailed, StateIdle:
			c.state = persisted.State
			persisted.HandoffTokenHash = ""
		default:
			if c.staged != nil {
				c.state = StateStagedAwaitingDesktop
				persisted.State = StateStagedAwaitingDesktop
			} else {
				c.state = StateIdle
				persisted.State = StateIdle
			}
			persisted.HandoffTokenHash = ""
		}
		c.lockstep = persisted
		if persistRecovered {
			_ = c.persistLockstepLocked()
		}
		return
	}

	if staged != nil {
		s1 := *staged
		s2 := *staged
		c.staged = &s1
		c.state = StateStagedAwaitingDesktop
		c.lockstep.State = StateStagedAwaitingDesktop
		c.lockstep.TargetVersion = staged.Version
		c.lockstep.Staged = &s2
		if !staged.StagedAt.IsZero() {
			c.lockstep.UpdatedAt = staged.StagedAt
		}
	}
}

func (c *Coordinator) validatePersistedStaged(s StagedUpdate) (StagedUpdate, bool) {
	ver := strings.TrimSpace(s.Version)
	if ver == "" || !safeVersionRe.MatchString(ver) || strings.Contains(ver, "..") || strings.ContainsAny(ver, `/\`) {
		return StagedUpdate{}, false
	}
	sha := strings.ToLower(strings.TrimSpace(s.SHA256))
	if !sha256HexRe.MatchString(sha) {
		return StagedUpdate{}, false
	}
	binPath := filepath.Clean(strings.TrimSpace(s.BinaryPath))
	if binPath == "" {
		return StagedUpdate{}, false
	}
	rel, err := filepath.Rel(filepath.Clean(c.stagingDir), binPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return StagedUpdate{}, false
	}
	info, err := os.Stat(binPath)
	if err != nil || info.IsDir() {
		return StagedUpdate{}, false
	}
	if !s.Platform.Valid() {
		s.Platform = c.platform
	}
	s.Version = ver
	s.SHA256 = sha
	s.BinaryPath = binPath
	return s, true
}

func stagedSatisfiesVersion(staged *StagedUpdate, requiredVersion string) bool {
	if staged == nil {
		return false
	}
	req := strings.TrimSpace(requiredVersion)
	if req == "" {
		return true
	}
	cmp, err := prodcap.CompareVersions(normalizePolicyVersion(staged.Version), normalizePolicyVersion(req))
	return err == nil && cmp >= 0
}

// effectiveRequiredVersion returns the effective minimum version required to
// pass version-gate enforcement: max(minSupported, recommended) when
// forceUpdate is true, or minSupported otherwise.
func effectiveRequiredVersion(minSupported, recommended string, forceUpdate bool) string {
	minTrim := strings.TrimSpace(minSupported)
	recTrim := strings.TrimSpace(recommended)
	if !forceUpdate || recTrim == "" {
		return minTrim
	}
	if minTrim == "" {
		return recTrim
	}
	minNorm := normalizePolicyVersion(minTrim)
	recNorm := normalizePolicyVersion(recTrim)
	if cmp, err := prodcap.CompareVersions(recNorm, minNorm); err == nil && cmp > 0 {
		return recTrim
	}
	return minTrim
}

func (c *Coordinator) publishEvent(ctx context.Context, topic string, evt any) {
	if c.bus == nil {
		return
	}
	payload, err := json.Marshal(evt)
	if err != nil {
		return
	}
	if err := c.bus.Publish(ctx, topic, payload); err != nil {
		c.logEvent(ctx, slog.LevelWarn, "bus_publish_error", topic)
	}
}

func (c *Coordinator) logEvent(ctx context.Context, level slog.Level, outcome, reason string) {
	if c.logger == nil {
		return
	}
	c.logger.LogAttrs(ctx, level, "inf.cap_update_gate_hugod",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("platform", string(c.platform)),
		slog.String("outcome", outcome),
		slog.String("reason", reason),
	)
}

// --- HTTP Policy & Artifact Fetchers ---

// ForceUpdateRequiredError represents an HTTP 426 HUGO_FORCE_UPDATE_REQUIRED
// problem+json response received by HTTPPolicyFetcher.
type ForceUpdateRequiredError struct {
	MinSupportedVersion string `json:"min_supported_version"`
	RecommendedVersion  string `json:"recommended_version,omitempty"`
	UpdateURL           string `json:"update_url"`
	ReleaseNotesURL     string `json:"release_notes_url,omitempty"`
	Message             string `json:"message,omitempty"`
}

func (e *ForceUpdateRequiredError) Error() string {
	return fmt.Sprintf("selfupdate: force update required (min_supported_version=%s)", e.MinSupportedVersion)
}

// HTTPPolicyFetcher fetches GET <BaseURL>/api/v1/client/version-policy?platform=<p>.
type HTTPPolicyFetcher struct {
	BaseURL string
	Client  *http.Client
}

// FetchPolicy queries hugo-cloud's public client version policy endpoint with
// X-Hugo-Client-Version and X-Hugo-Platform headers.
func (f *HTTPPolicyFetcher) FetchPolicy(ctx context.Context, platform prodcap.Platform, currentVersion string) (prodcap.ClientVersionPolicy, error) {
	base := strings.TrimRight(strings.TrimSpace(f.BaseURL), "/")
	if base == "" {
		return prodcap.ClientVersionPolicy{}, errors.New("selfupdate: policy base URL is empty")
	}
	endpoint := base + "/api/v1/client/version-policy?platform=" + url.QueryEscape(string(platform))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return prodcap.ClientVersionPolicy{}, err
	}
	if v := strings.TrimSpace(currentVersion); v != "" {
		req.Header.Set(HeaderClientVersion, v)
	}
	req.Header.Set(HeaderClientPlatform, string(platform))
	req.Header.Set("Accept", "application/json")

	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return prodcap.ClientVersionPolicy{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPolicyBodyBytes))
	if err != nil {
		return prodcap.ClientVersionPolicy{}, err
	}

	if resp.StatusCode == http.StatusUpgradeRequired {
		var prob ForceUpdateRequiredError
		if err := json.Unmarshal(body, &prob); err != nil {
			return prodcap.ClientVersionPolicy{}, fmt.Errorf("selfupdate: decode 426 response: %w", err)
		}
		return prodcap.ClientVersionPolicy{}, &prob
	}
	if resp.StatusCode != http.StatusOK {
		return prodcap.ClientVersionPolicy{}, fmt.Errorf("selfupdate: unexpected status %d fetching version policy", resp.StatusCode)
	}

	var pol prodcap.ClientVersionPolicy
	if err := json.Unmarshal(body, &pol); err != nil {
		return prodcap.ClientVersionPolicy{}, fmt.Errorf("selfupdate: decode version policy: %w", err)
	}
	if pol.Platform == "" {
		pol.Platform = platform
	}
	return pol, nil
}

// HTTPArtifactFetcher downloads release binaries over HTTPS (or loopback HTTP
// when AllowLoopbackHTTP is true).
type HTTPArtifactFetcher struct {
	Client            *http.Client
	AllowLoopbackHTTP bool
}

// OpenArtifact validates rawURL and opens the HTTP response stream.
func (f *HTTPArtifactFetcher) OpenArtifact(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if err := validateArtifactURL(rawURL, f.AllowLoopbackHTTP); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("selfupdate: unexpected status %d downloading artifact", resp.StatusCode)
	}
	return resp.Body, nil
}

// --- Helpers ---

func validateArtifactURL(raw string, allowLoopbackHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" {
		return ErrUnsafeArtifactURL
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if allowLoopbackHTTP && isLoopbackHost(u.Hostname()) {
			return nil
		}
		return ErrUnsafeArtifactURL
	default:
		return ErrUnsafeArtifactURL
	}
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func decodeSignature(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ErrInvalidSignature
	}
	for _, dec := range []func(string) ([]byte, error){
		base64.StdEncoding.DecodeString,
		base64.RawStdEncoding.DecodeString,
		base64.RawURLEncoding.DecodeString,
		hex.DecodeString,
	} {
		if b, err := dec(s); err == nil && len(b) == ed25519.SignatureSize {
			return b, nil
		}
	}
	return nil, ErrInvalidSignature
}

func writeFileAtomic(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".atomic-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return err
	}
	success = true
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func normalizePolicyVersion(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	trimmed := strings.TrimPrefix(s, "v")
	if idx := strings.IndexAny(trimmed, "-+"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) == 5 {
		numericPrefix := true
		for i := 0; i < 4; i++ {
			if _, err := strconv.Atoi(parts[i]); err != nil {
				numericPrefix = false
				break
			}
		}
		if numericPrefix {
			return strings.Join(parts[:4], ".")
		}
	}
	return s
}
