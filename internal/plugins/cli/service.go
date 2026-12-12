package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	"github.com/hugo-ai/hugo/internal/skills/importer"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	archiveExtension = ".hugoplugin"
	sigExtension     = ".sig"
)

// ExitCodeError carries a process exit status for CLI mapping (for example exit
// code 2 when `publish` is invoked without a publisher signing key per AC-2).
type ExitCodeError struct {
	Code int
	Msg  string
	Err  error
}

func (e *ExitCodeError) Error() string {
	if e == nil {
		return ""
	}
	if e.Msg != "" {
		return e.Msg
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

func (e *ExitCodeError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// APIClient is the narrow subset of generated *gen.ClientWithResponses used by
// `hugo plugin publish`, `hugo plugin install`, and `hugo plugin key add`.
type APIClient interface {
	GetMyPublisherWithResponse(ctx context.Context, reqEditors ...gen.RequestEditorFn) (*gen.GetMyPublisherResponse, error)
	PublishPluginWithResponse(ctx context.Context, params *gen.PublishPluginParams, body gen.PublishPluginJSONRequestBody, reqEditors ...gen.RequestEditorFn) (*gen.PublishPluginResponse, error)
	AddPublisherKeyWithResponse(ctx context.Context, publisherId string, params *gen.AddPublisherKeyParams, body gen.AddPublisherKeyJSONRequestBody, reqEditors ...gen.RequestEditorFn) (*gen.AddPublisherKeyResponse, error)
	GetRegistryPluginWithResponse(ctx context.Context, name string, reqEditors ...gen.RequestEditorFn) (*gen.GetRegistryPluginResponse, error)
	InstallPluginWithResponse(ctx context.Context, params *gen.InstallPluginParams, body gen.InstallPluginJSONRequestBody, reqEditors ...gen.RequestEditorFn) (*gen.InstallPluginResponse, error)
}

// Service implements the `hugo plugin` commands over internal/plugins/bundle,
// internal/plugins/install, ports.Secrets, and the generated API client.
type Service struct {
	Secrets          ports.Secrets
	Logger           *slog.Logger
	Resolver         bundle.Resolver
	EnvGet           func(string) string
	IdempotencyKeyFn func() string
	AccountID        string
	BotID            string
	RunID            string
	Actor            string
}

func (s *Service) logger() *slog.Logger {
	if s != nil && s.Logger != nil {
		return s.Logger
	}
	return telemetry.NewLogger("hugo-plugin", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
}

func (s *Service) envGet(key string) string {
	if s != nil && s.EnvGet != nil {
		return strings.TrimSpace(s.EnvGet(key))
	}
	v, _ := os.LookupEnv(key)
	return strings.TrimSpace(v)
}

func (s *Service) nextIdempotencyKey() gen.IdempotencyKey {
	if s != nil && s.IdempotencyKeyFn != nil {
		if k := strings.TrimSpace(s.IdempotencyKeyFn()); k != "" {
			return k
		}
	}
	return uuid.NewString()
}

func (s *Service) emitEvent(ctx context.Context, outcome string, extra ...slog.Attr) {
	if ctx == nil {
		ctx = context.Background()
	}
	attrs := make([]any, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", s.AccountID),
		slog.String("bot_id", s.BotID),
		slog.String("run_id", s.RunID),
		slog.String("outcome", outcome),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	s.logger().InfoContext(ctx, LogEvent, attrs...)
}

func (s *Service) validateOpts(allowedHosts []string) []bundle.ValidateOption {
	var opts []bundle.ValidateOption
	if s != nil && s.Resolver != nil {
		opts = append(opts, bundle.WithResolver(s.Resolver))
	}
	if len(allowedHosts) > 0 {
		opts = append(opts, bundle.WithAllowedHosts(allowedHosts...))
	}
	if s != nil && s.Logger != nil {
		opts = append(opts, bundle.WithValidateLogger(s.Logger))
	}
	if s != nil && (s.AccountID != "" || s.BotID != "" || s.RunID != "") {
		opts = append(opts, bundle.WithValidateLogContext(s.AccountID, s.BotID, s.RunID))
	}
	return opts
}

// Init scaffolds a minimal valid plugin directory and emits a plg.plg_cli event.
func (s *Service) Init(ctx context.Context, opts ScaffoldOptions) (*ScaffoldResult, error) {
	res, err := Scaffold(opts)
	if err != nil {
		s.emitEvent(ctx, "init_error", slog.String("command", "init"))
		return nil, err
	}
	s.emitEvent(ctx, "init_ok",
		slog.String("command", "init"),
		slog.String("plugin", res.Name),
		slog.String("version", res.Version),
	)
	return res, nil
}

// ValidateOptions configures `Service.Validate`.
type ValidateOptions struct {
	Path             string
	SigPath          string
	PublicKeyPath    string
	AllowedHosts     []string
	RequireSignature bool
	WorkDir          string
}

// ValidateResult reports the outcome of `hugo plugin validate`.
type ValidateResult struct {
	Source            string                   `json:"source"`
	Archive           bool                     `json:"archive"`
	Valid             bool                     `json:"valid"`
	Report            *bundle.ValidationReport `json:"report"`
	SignaturePresent  bool                     `json:"signature_present"`
	SignatureVerified bool                     `json:"signature_verified"`
	SignaturePath     string                   `json:"signature_path,omitempty"`
	KeyID             string                   `json:"key_id,omitempty"`
	Publisher         string                   `json:"publisher,omitempty"`
}

// Validate loads a plugin folder or `.hugoplugin` archive, runs full bundle
// validation, and verifies its `.sig` sidecar when present or required.
func (s *Service) Validate(ctx context.Context, opts ValidateOptions) (*ValidateResult, error) {
	target, isArchive, err := resolveBundleInput(opts.Path, opts.WorkDir, true)
	if err != nil {
		s.emitEvent(ctx, "validate_error", slog.String("command", "validate"))
		return nil, err
	}

	b, err := bundle.Read(target)
	if err != nil {
		s.emitEvent(ctx, "validate_error", slog.String("command", "validate"))
		return nil, fmt.Errorf("plugin validate: %w", err)
	}

	report, err := bundle.Validate(ctx, b, s.validateOpts(opts.AllowedHosts)...)
	if err != nil {
		s.emitEvent(ctx, "validate_error",
			slog.String("command", "validate"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin validate: %w", err)
	}

	res := &ValidateResult{
		Source:  target,
		Archive: isArchive,
		Valid:   true,
		Report:  report,
	}

	sigPath := strings.TrimSpace(opts.SigPath)
	if sigPath == "" && isArchive {
		candidate := target + sigExtension
		if _, statErr := os.Lstat(candidate); statErr == nil {
			sigPath = candidate
		}
	}

	if sigPath == "" {
		if opts.RequireSignature {
			s.emitEvent(ctx, "validate_error",
				slog.String("command", "validate"),
				slog.String("plugin", b.Manifest.Name),
			)
			return nil, fmt.Errorf("plugin validate: %w: signature file (.sig) not found", install.ErrBadSignature)
		}
	} else {
		env, sigBytes, err := install.ReadSignatureFile(sigPath)
		if err != nil {
			s.emitEvent(ctx, "validate_error",
				slog.String("command", "validate"),
				slog.String("plugin", b.Manifest.Name),
			)
			return nil, fmt.Errorf("plugin validate: read signature: %w", err)
		}
		if env.Digest != "" && env.Digest != b.CanonicalDigest() {
			s.emitEvent(ctx, "validate_error",
				slog.String("command", "validate"),
				slog.String("plugin", b.Manifest.Name),
			)
			return nil, fmt.Errorf("plugin validate: %w: signature digest does not match bundle digest", install.ErrBadSignature)
		}
		res.SignaturePresent = true
		res.SignaturePath = sigPath
		res.KeyID = env.KeyID
		res.Publisher = env.Publisher

		var candidates []ed25519.PublicKey
		if pkPath := strings.TrimSpace(opts.PublicKeyPath); pkPath != "" {
			pub, pkErr := LoadPublicKeyFile(pkPath)
			if pkErr != nil {
				s.emitEvent(ctx, "validate_error",
					slog.String("command", "validate"),
					slog.String("plugin", b.Manifest.Name),
				)
				return nil, fmt.Errorf("plugin validate: %w", pkErr)
			}
			candidates = []ed25519.PublicKey{pub}
		} else {
			candidates = CandidatePublicKeys(ctx, s.Secrets)
		}

		if len(candidates) > 0 {
			if _, verifyErr := install.VerifyAny(b, sigBytes, candidates); verifyErr != nil {
				s.emitEvent(ctx, "validate_error",
					slog.String("command", "validate"),
					slog.String("plugin", b.Manifest.Name),
				)
				return nil, fmt.Errorf("plugin validate: %w", verifyErr)
			}
			res.SignatureVerified = true
		} else if opts.RequireSignature {
			s.emitEvent(ctx, "validate_error",
				slog.String("command", "validate"),
				slog.String("plugin", b.Manifest.Name),
			)
			return nil, fmt.Errorf("plugin validate: %w: no public key available to verify signature (pass --public-key)", install.ErrBadSignature)
		}
	}

	s.emitEvent(ctx, "validate_ok",
		slog.String("command", "validate"),
		slog.String("plugin", report.Name),
		slog.String("version", report.Version),
	)
	return res, nil
}

// PackOptions configures `Service.Pack`.
type PackOptions struct {
	Path         string
	OutDir       string
	KeyPath      string
	Publisher    string
	AllowedHosts []string
	WorkDir      string
}

// PackResult reports the archive and signature written by `hugo plugin pack`.
type PackResult struct {
	Name          string `json:"name"`
	Version       string `json:"version"`
	SourceDir     string `json:"source_dir"`
	ArchivePath   string `json:"archive_path"`
	SignaturePath string `json:"signature_path"`
	Digest        string `json:"digest"`
	SizeBytes     int    `json:"size_bytes"`
	KeyID         string `json:"key_id"`
	Publisher     string `json:"publisher,omitempty"`
	PublisherKey  bool   `json:"publisher_key"`
}

// Pack validates a plugin directory, writes `<name>-<version>.hugoplugin`
// (deterministic tar.zst) and `<name>-<version>.hugoplugin.sig` (Ed25519 over
// the canonical digest), and self-verifies the packed archive and signature.
func (s *Service) Pack(ctx context.Context, opts PackOptions) (*PackResult, error) {
	sourceDir, _, err := resolveBundleInput(opts.Path, opts.WorkDir, false)
	if err != nil {
		s.emitEvent(ctx, "pack_error", slog.String("command", "pack"))
		return nil, err
	}

	b, err := bundle.ReadDir(sourceDir)
	if err != nil {
		s.emitEvent(ctx, "pack_error", slog.String("command", "pack"))
		return nil, fmt.Errorf("plugin pack: %w", err)
	}
	if _, err := bundle.Validate(ctx, b, s.validateOpts(opts.AllowedHosts)...); err != nil {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: %w", err)
	}

	var archiveBuf bytes.Buffer
	if err := bundle.Pack(b, &archiveBuf); err != nil {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: %w", err)
	}

	// Verify round-trip archive digest matches source bundle digest.
	roundTrip, err := bundle.ReadTarZst(bytes.NewReader(archiveBuf.Bytes()))
	if err != nil {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: verify archive: %w", err)
	}
	if roundTrip.Digest != b.Digest {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: packed archive digest mismatch")
	}

	signingKey, err := ResolveOrCreatePackKey(ctx, s.Secrets, opts.KeyPath, s.envGet)
	if err != nil {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: %w", err)
	}

	sigBytes, err := install.Sign(roundTrip, signingKey.PrivateKey)
	if err != nil {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: sign bundle: %w", err)
	}
	if err := install.Verify(roundTrip, sigBytes, signingKey.PublicKey); err != nil {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: self-verify signature: %w", err)
	}

	publisher := strings.TrimSpace(opts.Publisher)
	if publisher == "" {
		publisher = signingKey.Publisher
	}
	env, err := install.NewSignatureEnvelope(roundTrip, sigBytes, signingKey.KeyID, publisher)
	if err != nil {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: create signature envelope: %w", err)
	}
	sigData, err := install.MarshalSignatureEnvelope(env)
	if err != nil {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: encode signature: %w", err)
	}

	outDir := strings.TrimSpace(opts.OutDir)
	if outDir == "" {
		outDir = effectiveWorkDir(opts.WorkDir)
	}
	outDir = filepath.Clean(outDir)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: create output directory: %w", err)
	}

	baseName := fmt.Sprintf("%s-%s%s", b.Manifest.Name, b.Manifest.Version, archiveExtension)
	archivePath := filepath.Join(outDir, baseName)
	sigPath := archivePath + sigExtension

	if err := writeFileAtomic(archivePath, archiveBuf.Bytes(), 0o644); err != nil {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: write archive: %w", err)
	}
	if err := writeFileAtomic(sigPath, sigData, 0o644); err != nil {
		s.emitEvent(ctx, "pack_error",
			slog.String("command", "pack"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin pack: write signature: %w", err)
	}

	s.emitEvent(ctx, "pack_ok",
		slog.String("command", "pack"),
		slog.String("plugin", b.Manifest.Name),
		slog.String("version", b.Manifest.Version),
	)
	return &PackResult{
		Name:          b.Manifest.Name,
		Version:       b.Manifest.Version,
		SourceDir:     sourceDir,
		ArchivePath:   archivePath,
		SignaturePath: sigPath,
		Digest:        roundTrip.CanonicalDigest(),
		SizeBytes:     archiveBuf.Len(),
		KeyID:         signingKey.KeyID,
		Publisher:     publisher,
		PublisherKey:  signingKey.IsPublisher,
	}, nil
}

// PublishOptions configures `Service.Publish`.
type PublishOptions struct {
	Path         string
	KeyPath      string
	SigPath      string
	Publisher    string
	Listing      string
	AllowedHosts []string
	WorkDir      string
}

// PublishResult reports a completed registry publication.
type PublishResult struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Publisher   string `json:"publisher,omitempty"`
	PublisherID string `json:"publisher_id,omitempty"`
	Listing     string `json:"listing"`
	Digest      string `json:"digest"`
	KeyID       string `json:"key_id"`
	SizeBytes   int    `json:"size_bytes"`
}

// Publish signs (or verifies) a validated plugin bundle with the user's
// publisher key and publishes it to the cloud registry via the generated client.
// When no publisher signing key is configured (locally or on the registry), it
// returns ExitCodeError{Code: 2} containing AddPublisherKeyCommand (AC-2).
func (s *Service) Publish(ctx context.Context, client APIClient, opts PublishOptions) (*PublishResult, error) {
	listing := strings.ToLower(strings.TrimSpace(opts.Listing))
	if listing == "" {
		listing = "public"
	}
	if listing != "public" && listing != "unlisted" {
		s.emitEvent(ctx, "publish_error", slog.String("command", "publish"))
		return nil, &ExitCodeError{
			Code: 2,
			Msg:  `hugo plugin publish: --listing must be "public" or "unlisted"`,
		}
	}

	// AC-2: Require a configured publisher signing key before uploading.
	signingKey, err := ResolvePublisherKey(ctx, s.Secrets, opts.KeyPath, s.envGet)
	if err != nil {
		if errors.Is(err, ErrNoPublisherKey) {
			s.emitEvent(ctx, "publish_missing_publisher_key", slog.String("command", "publish"))
			return nil, missingPublisherKeyError()
		}
		s.emitEvent(ctx, "publish_error", slog.String("command", "publish"))
		return nil, fmt.Errorf("plugin publish: %w", err)
	}

	target, isArchive, err := resolveBundleInput(opts.Path, opts.WorkDir, true)
	if err != nil {
		s.emitEvent(ctx, "publish_error", slog.String("command", "publish"))
		return nil, err
	}

	var b *bundle.Bundle
	var archiveBytes []byte
	if isArchive {
		archiveBytes, err = readBoundedRegularFile(target, bundle.MaxBundleBytes)
		if err != nil {
			s.emitEvent(ctx, "publish_error", slog.String("command", "publish"))
			return nil, fmt.Errorf("plugin publish: read archive: %w", err)
		}
		b, err = bundle.ReadTarZst(bytes.NewReader(archiveBytes))
		if err != nil {
			s.emitEvent(ctx, "publish_error", slog.String("command", "publish"))
			return nil, fmt.Errorf("plugin publish: %w", err)
		}
	} else {
		b, err = bundle.ReadDir(target)
		if err != nil {
			s.emitEvent(ctx, "publish_error", slog.String("command", "publish"))
			return nil, fmt.Errorf("plugin publish: %w", err)
		}
	}

	if _, err := bundle.Validate(ctx, b, s.validateOpts(opts.AllowedHosts)...); err != nil {
		s.emitEvent(ctx, "publish_error",
			slog.String("command", "publish"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin publish: %w", err)
	}

	if !isArchive {
		var buf bytes.Buffer
		if err := bundle.Pack(b, &buf); err != nil {
			s.emitEvent(ctx, "publish_error",
				slog.String("command", "publish"),
				slog.String("plugin", b.Manifest.Name),
			)
			return nil, fmt.Errorf("plugin pack before publish: %w", err)
		}
		archiveBytes = buf.Bytes()
		b, err = bundle.ReadTarZst(bytes.NewReader(archiveBytes))
		if err != nil {
			s.emitEvent(ctx, "publish_error",
				slog.String("command", "publish"),
				slog.String("plugin", b.Manifest.Name),
			)
			return nil, fmt.Errorf("plugin publish: verify packed archive: %w", err)
		}
	}

	if client == nil {
		s.emitEvent(ctx, "publish_error",
			slog.String("command", "publish"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin publish: registry client is required")
	}

	publisher := strings.TrimSpace(opts.Publisher)
	if publisher == "" {
		publisher = signingKey.Publisher
	}
	publisherID := ""

	// Verify the caller has a publisher account with an active registered key on the registry.
	pubResp, err := client.GetMyPublisherWithResponse(ctx)
	if err != nil {
		s.emitEvent(ctx, "publish_error",
			slog.String("command", "publish"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin publish: check publisher: %w", err)
	}
	switch pubResp.StatusCode() {
	case http.StatusOK:
		info := parsePublisherMetadata(pubResp.Body, pubResp.JSON200)
		if info.hasKeysField && info.activeKeyCount == 0 {
			s.emitEvent(ctx, "publish_missing_publisher_key",
				slog.String("command", "publish"),
				slog.String("plugin", b.Manifest.Name),
			)
			return nil, missingPublisherKeyError()
		}
		if info.publisherID != "" {
			publisherID = info.publisherID
		}
		if publisher == "" {
			publisher = info.namespace
		}
	case http.StatusNotFound:
		s.emitEvent(ctx, "publish_missing_publisher_key",
			slog.String("command", "publish"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, missingPublisherKeyError()
	default:
		prob := firstProblem(pubResp.ApplicationproblemJSON400, pubResp.ApplicationproblemJSON401,
			pubResp.ApplicationproblemJSON403, pubResp.ApplicationproblemJSON404,
			pubResp.ApplicationproblemJSON409, pubResp.ApplicationproblemJSON422,
			pubResp.ApplicationproblemJSON429, pubResp.ApplicationproblemJSON500,
			pubResp.ApplicationproblemJSON503)
		s.emitEvent(ctx, "publish_error",
			slog.String("command", "publish"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, formatProblemError("check publisher", pubResp.StatusCode(), pubResp.Body, prob)
	}

	env, err := preparePublishSignature(b, isArchive, target, opts.SigPath, signingKey, publisher)
	if err != nil {
		s.emitEvent(ctx, "publish_error",
			slog.String("command", "publish"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin publish: %w", err)
	}

	idemKey := s.nextIdempotencyKey()
	reqBody := gen.PublishPluginJSONRequestBody{
		"name":               b.Manifest.Name,
		"version":            b.Manifest.Version,
		"description":        b.Manifest.Description,
		"keywords":           b.Manifest.Keywords,
		"listing":            listing,
		"digest":             b.CanonicalDigest(),
		"key_id":             env.KeyID,
		"signature":          env.Signature,
		"signature_envelope": env,
		"bundle_base64":      base64.StdEncoding.EncodeToString(archiveBytes),
		"size_bytes":         len(archiveBytes),
	}
	if publisher != "" {
		reqBody["publisher"] = publisher
	}
	if publisherID != "" {
		reqBody["publisher_id"] = publisherID
	}

	resp, err := client.PublishPluginWithResponse(ctx, &gen.PublishPluginParams{IdempotencyKey: &idemKey}, reqBody)
	if err != nil {
		s.emitEvent(ctx, "publish_error",
			slog.String("command", "publish"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin publish: %w", err)
	}
	if resp.StatusCode() != http.StatusOK && resp.StatusCode() != http.StatusCreated {
		prob := firstProblem(resp.ApplicationproblemJSON400, resp.ApplicationproblemJSON401,
			resp.ApplicationproblemJSON403, resp.ApplicationproblemJSON404,
			resp.ApplicationproblemJSON409, resp.ApplicationproblemJSON422,
			resp.ApplicationproblemJSON429, resp.ApplicationproblemJSON500,
			resp.ApplicationproblemJSON503)
		if isMissingPublisherKeyProblem(prob, resp.Body) {
			s.emitEvent(ctx, "publish_missing_publisher_key",
				slog.String("command", "publish"),
				slog.String("plugin", b.Manifest.Name),
			)
			return nil, missingPublisherKeyError()
		}
		s.emitEvent(ctx, "publish_error",
			slog.String("command", "publish"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, formatProblemError("publish plugin", resp.StatusCode(), resp.Body, prob)
	}

	if resp.JSON200 != nil {
		if resp.JSON200.PublisherId != nil && strings.TrimSpace(*resp.JSON200.PublisherId) != "" {
			publisherID = strings.TrimSpace(*resp.JSON200.PublisherId)
		}
		if resp.JSON200.Listing != nil && strings.TrimSpace(*resp.JSON200.Listing) != "" {
			listing = strings.TrimSpace(*resp.JSON200.Listing)
		}
	}

	s.emitEvent(ctx, "publish_ok",
		slog.String("command", "publish"),
		slog.String("plugin", b.Manifest.Name),
		slog.String("version", b.Manifest.Version),
	)
	return &PublishResult{
		Name:        b.Manifest.Name,
		Version:     b.Manifest.Version,
		Publisher:   publisher,
		PublisherID: publisherID,
		Listing:     listing,
		Digest:      b.CanonicalDigest(),
		KeyID:       env.KeyID,
		SizeBytes:   len(archiveBytes),
	}, nil
}

func missingPublisherKeyError() error {
	return &ExitCodeError{
		Code: 2,
		Msg: fmt.Sprintf(
			"hugo plugin publish: no publisher signing key configured; add one with `%s` (or pass --key <pem-file>)",
			AddPublisherKeyCommand,
		),
		Err: ErrNoPublisherKey,
	}
}

func preparePublishSignature(
	b *bundle.Bundle,
	isArchive bool,
	targetPath string,
	explicitSigPath string,
	signingKey *SigningKey,
	publisher string,
) (install.SignatureEnvelope, error) {
	if explicit := strings.TrimSpace(explicitSigPath); explicit != "" {
		env, sigBytes, err := install.ReadSignatureFile(explicit)
		if err != nil {
			return install.SignatureEnvelope{}, fmt.Errorf("read signature: %w", err)
		}
		if env.Digest != "" && env.Digest != b.CanonicalDigest() {
			return install.SignatureEnvelope{}, fmt.Errorf("%w: signature digest mismatch", install.ErrBadSignature)
		}
		if err := install.Verify(b, sigBytes, signingKey.PublicKey); err != nil {
			return install.SignatureEnvelope{}, err
		}
		return env, nil
	}

	if isArchive {
		sidecar := targetPath + sigExtension
		if _, err := os.Lstat(sidecar); err == nil {
			env, sigBytes, readErr := install.ReadSignatureFile(sidecar)
			if readErr != nil {
				return install.SignatureEnvelope{}, fmt.Errorf("read sidecar signature: %w", readErr)
			}
			if env.Digest != "" && env.Digest != b.CanonicalDigest() {
				return install.SignatureEnvelope{}, fmt.Errorf("%w: sidecar signature digest mismatch", install.ErrBadSignature)
			}
			if verifyErr := install.Verify(b, sigBytes, signingKey.PublicKey); verifyErr == nil {
				return env, nil
			}
			// If the sidecar claims to be signed by this publisher key yet fails verification, fail closed.
			if env.KeyID != "" && env.KeyID == signingKey.KeyID {
				return install.SignatureEnvelope{}, fmt.Errorf("%w: sidecar signature invalid for publisher key %s", install.ErrBadSignature, signingKey.KeyID)
			}
		}
	}

	sigBytes, err := install.Sign(b, signingKey.PrivateKey)
	if err != nil {
		return install.SignatureEnvelope{}, err
	}
	return install.NewSignatureEnvelope(b, sigBytes, signingKey.KeyID, publisher)
}

// InstallSourceKind identifies how `hugo plugin install <source>` resolves its input.
type InstallSourceKind string

const (
	InstallSourceLocal    InstallSourceKind = "local"
	InstallSourceGitHub   InstallSourceKind = "github"
	InstallSourceRegistry InstallSourceKind = "registry"
)

// InstallOptions configures `Service.Install`.
type InstallOptions struct {
	Source         string
	Version        string
	Yes            bool
	ApproveScripts bool
	SigPath        string
	PublicKeyPath  string
	AllowedHosts   []string
	ConfirmIn      io.Reader
	ConfirmOut     io.Writer
}

// InstallResult reports the installed plugin returned by the API.
type InstallResult struct {
	Source      InstallSourceKind    `json:"source"`
	Name        string               `json:"name"`
	Version     string               `json:"version,omitempty"`
	Publisher   string               `json:"publisher,omitempty"`
	Digest      string               `json:"digest,omitempty"`
	SignatureOK bool                 `json:"signature_ok"`
	Card        *install.InstallCard `json:"card,omitempty"`
	Installed   *gen.PluginInstall   `json:"installed,omitempty"`
}

// Install resolves a plugin from a local directory/`.hugoplugin` archive, a
// validated HTTPS GitHub URL, or a registry plugin name, enforces explicit
// human consent over the install card (keeping skillScripts opt-in per CR-003),
// and submits the install request to the target daemon/cloud API.
func (s *Service) Install(ctx context.Context, client APIClient, opts InstallOptions) (*InstallResult, error) {
	source := strings.TrimSpace(opts.Source)
	if source == "" {
		s.emitEvent(ctx, "install_error", slog.String("command", "install"))
		return nil, &ExitCodeError{Code: 2, Msg: "hugo plugin install: plugin name, path, or GitHub URL is required"}
	}
	if opts.Version != "" {
		if err := bundle.ValidateSemVer(strings.TrimSpace(opts.Version)); err != nil {
			s.emitEvent(ctx, "install_error", slog.String("command", "install"))
			return nil, fmt.Errorf("plugin install: %w", err)
		}
	}

	kind := ClassifyInstallSource(source)
	switch kind {
	case InstallSourceLocal:
		return s.installLocal(ctx, client, source, opts)
	case InstallSourceGitHub:
		return s.installGitHub(ctx, client, source, opts)
	default:
		return s.installRegistry(ctx, client, source, opts)
	}
}

// ClassifyInstallSource determines whether source is a local path, an HTTPS
// GitHub URL, or a registry plugin identifier.
func ClassifyInstallSource(source string) InstallSourceKind {
	trimmed := strings.TrimSpace(source)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return InstallSourceGitHub
	}
	if strings.HasPrefix(trimmed, "./") ||
		strings.HasPrefix(trimmed, "../") ||
		strings.HasPrefix(trimmed, "/") ||
		strings.HasSuffix(lower, archiveExtension) {
		return InstallSourceLocal
	}
	if _, err := os.Lstat(trimmed); err == nil {
		return InstallSourceLocal
	}
	return InstallSourceRegistry
}

func (s *Service) installLocal(ctx context.Context, client APIClient, source string, opts InstallOptions) (*InstallResult, error) {
	info, err := os.Lstat(source)
	if err != nil {
		s.emitEvent(ctx, "install_error", slog.String("command", "install"))
		return nil, fmt.Errorf("plugin install: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		s.emitEvent(ctx, "install_error", slog.String("command", "install"))
		return nil, fmt.Errorf("plugin install: %w: symlink source is not allowed", bundle.ErrPathEscape)
	}

	isArchive := !info.IsDir()
	var b *bundle.Bundle
	var archiveBytes []byte
	if isArchive {
		archiveBytes, err = readBoundedRegularFile(source, bundle.MaxBundleBytes)
		if err != nil {
			s.emitEvent(ctx, "install_error", slog.String("command", "install"))
			return nil, fmt.Errorf("plugin install: read archive: %w", err)
		}
		b, err = bundle.ReadTarZst(bytes.NewReader(archiveBytes))
		if err != nil {
			s.emitEvent(ctx, "install_error", slog.String("command", "install"))
			return nil, fmt.Errorf("plugin install: %w", err)
		}
	} else {
		b, err = bundle.ReadDir(source)
		if err != nil {
			s.emitEvent(ctx, "install_error", slog.String("command", "install"))
			return nil, fmt.Errorf("plugin install: %w", err)
		}
	}

	report, err := bundle.Validate(ctx, b, s.validateOpts(opts.AllowedHosts)...)
	if err != nil {
		s.emitEvent(ctx, "install_error",
			slog.String("command", "install"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin install: %w", err)
	}

	if !isArchive {
		var buf bytes.Buffer
		if err := bundle.Pack(b, &buf); err != nil {
			s.emitEvent(ctx, "install_error",
				slog.String("command", "install"),
				slog.String("plugin", b.Manifest.Name),
			)
			return nil, fmt.Errorf("plugin install: pack local folder: %w", err)
		}
		archiveBytes = buf.Bytes()
	}

	var sigEnv *install.SignatureEnvelope
	sigVerified := false
	sigPath := strings.TrimSpace(opts.SigPath)
	if sigPath == "" && isArchive {
		candidate := source + sigExtension
		if _, statErr := os.Lstat(candidate); statErr == nil {
			sigPath = candidate
		}
	}
	if sigPath != "" {
		env, sigBytes, readErr := install.ReadSignatureFile(sigPath)
		if readErr != nil {
			s.emitEvent(ctx, "install_error",
				slog.String("command", "install"),
				slog.String("plugin", b.Manifest.Name),
			)
			return nil, fmt.Errorf("plugin install: read signature: %w", readErr)
		}
		if env.Digest != "" && env.Digest != b.CanonicalDigest() {
			s.emitEvent(ctx, "install_error",
				slog.String("command", "install"),
				slog.String("plugin", b.Manifest.Name),
			)
			return nil, fmt.Errorf("plugin install: %w: signature digest mismatch", install.ErrBadSignature)
		}
		envCopy := env
		sigEnv = &envCopy

		var candidates []ed25519.PublicKey
		if pkPath := strings.TrimSpace(opts.PublicKeyPath); pkPath != "" {
			pub, pkErr := LoadPublicKeyFile(pkPath)
			if pkErr != nil {
				s.emitEvent(ctx, "install_error",
					slog.String("command", "install"),
					slog.String("plugin", b.Manifest.Name),
				)
				return nil, fmt.Errorf("plugin install: %w", pkErr)
			}
			candidates = []ed25519.PublicKey{pub}
		} else {
			candidates = CandidatePublicKeys(ctx, s.Secrets)
		}
		if len(candidates) > 0 {
			if _, vErr := install.VerifyAny(b, sigBytes, candidates); vErr != nil {
				s.emitEvent(ctx, "install_error",
					slog.String("command", "install"),
					slog.String("plugin", b.Manifest.Name),
				)
				return nil, fmt.Errorf("plugin install: %w", vErr)
			}
			sigVerified = true
		}
	}

	publisher := ""
	if sigEnv != nil {
		publisher = sigEnv.Publisher
	}
	card := buildInstallCard(b, report, publisher, sigVerified)

	if err := requireInstallConsent(card, opts); err != nil {
		s.emitEvent(ctx, "install_consent_declined",
			slog.String("command", "install"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, err
	}

	if client == nil {
		s.emitEvent(ctx, "install_error",
			slog.String("command", "install"),
			slog.String("plugin", b.Manifest.Name),
		)
		return nil, fmt.Errorf("plugin install: API client is required")
	}

	actor := strings.TrimSpace(s.Actor)
	if actor == "" {
		actor = "cli-user"
	}
	consent := install.ConsentFromCard(card, actor, opts.ApproveScripts)

	reqBody := gen.InstallPluginJSONRequestBody{
		"source":        string(InstallSourceLocal),
		"name":          b.Manifest.Name,
		"version":       b.Manifest.Version,
		"digest":        b.CanonicalDigest(),
		"bundle_base64": base64.StdEncoding.EncodeToString(archiveBytes),
		"consent":       consent,
	}
	if sigEnv != nil {
		reqBody["signature"] = sigEnv.Signature
		reqBody["signature_envelope"] = sigEnv
	}

	installed, err := s.callInstallAPI(ctx, client, b.Manifest.Name, reqBody)
	if err != nil {
		return nil, err
	}

	res := &InstallResult{
		Source:      InstallSourceLocal,
		Name:        b.Manifest.Name,
		Version:     b.Manifest.Version,
		Publisher:   publisher,
		Digest:      b.CanonicalDigest(),
		SignatureOK: sigVerified,
		Card:        card,
		Installed:   installed,
	}
	mergePluginInstall(res, installed)
	return res, nil
}

func (s *Service) installGitHub(ctx context.Context, client APIClient, source string, opts InstallOptions) (*InstallResult, error) {
	ghTarget, err := importer.ParseGitHubURL(source, opts.AllowedHosts...)
	if err != nil {
		s.emitEvent(ctx, "install_error", slog.String("command", "install"))
		return nil, fmt.Errorf("plugin install: %w", err)
	}

	card := &install.InstallCard{
		PluginName: ghTarget.Repo,
		Publisher:  ghTarget.Owner,
		Summary:    fmt.Sprintf("Install plugin from GitHub %s/%s", ghTarget.Owner, ghTarget.Repo),
	}
	if err := requireInstallConsent(card, opts); err != nil {
		s.emitEvent(ctx, "install_consent_declined", slog.String("command", "install"))
		return nil, err
	}

	if client == nil {
		s.emitEvent(ctx, "install_error", slog.String("command", "install"))
		return nil, fmt.Errorf("plugin install: API client is required")
	}

	actor := strings.TrimSpace(s.Actor)
	if actor == "" {
		actor = "cli-user"
	}
	reqBody := gen.InstallPluginJSONRequestBody{
		"source":     string(InstallSourceGitHub),
		"github_url": ghTarget.RawURL,
		"owner":      ghTarget.Owner,
		"repo":       ghTarget.Repo,
		"ref":        ghTarget.Ref,
		"subpath":    ghTarget.Subpath,
		"consent": map[string]any{
			"accepted":              true,
			"consented_by":          actor,
			"approve_skill_scripts": opts.ApproveScripts,
		},
	}

	installed, err := s.callInstallAPI(ctx, client, ghTarget.Repo, reqBody)
	if err != nil {
		return nil, err
	}

	res := &InstallResult{
		Source:    InstallSourceGitHub,
		Name:      ghTarget.Repo,
		Publisher: ghTarget.Owner,
		Card:      card,
		Installed: installed,
	}
	mergePluginInstall(res, installed)
	return res, nil
}

func (s *Service) installRegistry(ctx context.Context, client APIClient, source string, opts InstallOptions) (*InstallResult, error) {
	publisher, name, verFromSpec, err := parseRegistryPluginSpec(source)
	if err != nil {
		s.emitEvent(ctx, "install_error", slog.String("command", "install"))
		return nil, fmt.Errorf("plugin install: %w", err)
	}
	version := strings.TrimSpace(opts.Version)
	if version == "" {
		version = verFromSpec
	}

	if client == nil {
		s.emitEvent(ctx, "install_error",
			slog.String("command", "install"),
			slog.String("plugin", name),
		)
		return nil, fmt.Errorf("plugin install: API client is required")
	}

	lookupName := name
	if publisher != "" {
		lookupName = publisher + "/" + name
	}
	regResp, err := client.GetRegistryPluginWithResponse(ctx, lookupName)
	if err != nil {
		s.emitEvent(ctx, "install_error",
			slog.String("command", "install"),
			slog.String("plugin", name),
		)
		return nil, fmt.Errorf("plugin install: lookup %s: %w", lookupName, err)
	}
	if regResp.StatusCode() != http.StatusOK {
		prob := firstProblem(regResp.ApplicationproblemJSON400, regResp.ApplicationproblemJSON401,
			regResp.ApplicationproblemJSON403, regResp.ApplicationproblemJSON404,
			regResp.ApplicationproblemJSON409, regResp.ApplicationproblemJSON422,
			regResp.ApplicationproblemJSON429, regResp.ApplicationproblemJSON500,
			regResp.ApplicationproblemJSON503)
		s.emitEvent(ctx, "install_error",
			slog.String("command", "install"),
			slog.String("plugin", name),
		)
		return nil, formatProblemError("lookup registry plugin", regResp.StatusCode(), regResp.Body, prob)
	}

	desc := ""
	if regResp.JSON200 != nil {
		if regResp.JSON200.Description != nil {
			desc = strings.TrimSpace(*regResp.JSON200.Description)
		}
		if publisher == "" && regResp.JSON200.PublisherId != nil {
			publisher = strings.TrimSpace(*regResp.JSON200.PublisherId)
		}
	}

	card := &install.InstallCard{
		PluginName:  lookupName,
		Version:     version,
		Description: desc,
		Publisher:   publisher,
		Summary:     fmt.Sprintf("Install registry plugin %s", lookupName),
	}
	if err := requireInstallConsent(card, opts); err != nil {
		s.emitEvent(ctx, "install_consent_declined",
			slog.String("command", "install"),
			slog.String("plugin", name),
		)
		return nil, err
	}

	actor := strings.TrimSpace(s.Actor)
	if actor == "" {
		actor = "cli-user"
	}
	reqBody := gen.InstallPluginJSONRequestBody{
		"source": string(InstallSourceRegistry),
		"name":   lookupName,
		"consent": map[string]any{
			"accepted":              true,
			"consented_by":          actor,
			"approve_skill_scripts": opts.ApproveScripts,
		},
	}
	if version != "" {
		reqBody["version"] = version
	}
	if publisher != "" {
		reqBody["publisher"] = publisher
	}

	installed, err := s.callInstallAPI(ctx, client, lookupName, reqBody)
	if err != nil {
		return nil, err
	}

	res := &InstallResult{
		Source:    InstallSourceRegistry,
		Name:      lookupName,
		Version:   version,
		Publisher: publisher,
		Card:      card,
		Installed: installed,
	}
	mergePluginInstall(res, installed)
	return res, nil
}

func (s *Service) callInstallAPI(
	ctx context.Context,
	client APIClient,
	pluginName string,
	reqBody gen.InstallPluginJSONRequestBody,
) (*gen.PluginInstall, error) {
	idemKey := s.nextIdempotencyKey()
	resp, err := client.InstallPluginWithResponse(ctx, &gen.InstallPluginParams{IdempotencyKey: &idemKey}, reqBody)
	if err != nil {
		s.emitEvent(ctx, "install_error",
			slog.String("command", "install"),
			slog.String("plugin", pluginName),
		)
		return nil, fmt.Errorf("plugin install: %w", err)
	}
	if resp.StatusCode() != http.StatusOK && resp.StatusCode() != http.StatusCreated {
		prob := firstProblem(resp.ApplicationproblemJSON400, resp.ApplicationproblemJSON401,
			resp.ApplicationproblemJSON403, resp.ApplicationproblemJSON404,
			resp.ApplicationproblemJSON409, resp.ApplicationproblemJSON422,
			resp.ApplicationproblemJSON429, resp.ApplicationproblemJSON500,
			resp.ApplicationproblemJSON503)
		s.emitEvent(ctx, "install_error",
			slog.String("command", "install"),
			slog.String("plugin", pluginName),
		)
		return nil, formatProblemError("install plugin", resp.StatusCode(), resp.Body, prob)
	}
	ver := ""
	if resp.JSON200 != nil && resp.JSON200.Version != nil {
		ver = strings.TrimSpace(*resp.JSON200.Version)
	}
	s.emitEvent(ctx, "install_ok",
		slog.String("command", "install"),
		slog.String("plugin", pluginName),
		slog.String("version", ver),
	)
	return resp.JSON200, nil
}

// AddPublisherKeyOptions configures `Service.AddPublisherKey` (`hugo plugin key add`).
type AddPublisherKeyOptions struct {
	KeyPath     string
	PublisherID string
	LocalOnly   bool
}

// AddPublisherKeyResult reports the non-secret public key details created or imported.
type AddPublisherKeyResult struct {
	KeyID       string `json:"key_id"`
	PublicKey   string `json:"public_key"`
	PublisherID string `json:"publisher_id,omitempty"`
	Registered  bool   `json:"registered"`
}

// AddPublisherKey generates a new Ed25519 publisher signing key (or imports an
// existing PKCS#8 PEM file via KeyPath), persists the private key in
// ports.Secrets, and optionally registers the public key on the cloud registry.
func (s *Service) AddPublisherKey(ctx context.Context, client APIClient, opts AddPublisherKeyOptions) (*AddPublisherKeyResult, error) {
	var priv ed25519.PrivateKey
	var err error
	if kp := strings.TrimSpace(opts.KeyPath); kp != "" {
		priv, err = LoadPrivateKeyFile(kp)
		if err != nil {
			s.emitEvent(ctx, "key_add_error", slog.String("command", "key_add"))
			return nil, fmt.Errorf("plugin key add: %w", err)
		}
	} else {
		_, priv, err = install.GenerateKeyPair()
		if err != nil {
			s.emitEvent(ctx, "key_add_error", slog.String("command", "key_add"))
			return nil, fmt.Errorf("plugin key add: %w", err)
		}
	}

	publisherID := strings.TrimSpace(opts.PublisherID)
	registered := false

	if !opts.LocalOnly && client != nil {
		if publisherID == "" {
			pubResp, pubErr := client.GetMyPublisherWithResponse(ctx)
			if pubErr != nil {
				s.emitEvent(ctx, "key_add_error", slog.String("command", "key_add"))
				return nil, fmt.Errorf("plugin key add: lookup publisher: %w", pubErr)
			}
			if pubResp.StatusCode() != http.StatusOK {
				prob := firstProblem(pubResp.ApplicationproblemJSON400, pubResp.ApplicationproblemJSON401,
					pubResp.ApplicationproblemJSON403, pubResp.ApplicationproblemJSON404,
					pubResp.ApplicationproblemJSON409, pubResp.ApplicationproblemJSON422,
					pubResp.ApplicationproblemJSON429, pubResp.ApplicationproblemJSON500,
					pubResp.ApplicationproblemJSON503)
				s.emitEvent(ctx, "key_add_error", slog.String("command", "key_add"))
				return nil, formatProblemError("lookup publisher", pubResp.StatusCode(), pubResp.Body, prob)
			}
			info := parsePublisherMetadata(pubResp.Body, pubResp.JSON200)
			publisherID = info.publisherID
			if publisherID == "" {
				publisherID = info.namespace
			}
		}
		if publisherID == "" {
			s.emitEvent(ctx, "key_add_error", slog.String("command", "key_add"))
			return nil, &ExitCodeError{
				Code: 2,
				Msg:  "hugo plugin key add: publisher id not found (claim a publisher first or pass --publisher <id> or --local)",
			}
		}

		pub := priv.Public().(ed25519.PublicKey)
		pubPEM, pemErr := install.EncodePublicKeyPEM(pub)
		if pemErr != nil {
			s.emitEvent(ctx, "key_add_error", slog.String("command", "key_add"))
			return nil, fmt.Errorf("plugin key add: %w", pemErr)
		}
		idemKey := s.nextIdempotencyKey()
		addResp, addErr := client.AddPublisherKeyWithResponse(
			ctx,
			publisherID,
			&gen.AddPublisherKeyParams{IdempotencyKey: &idemKey},
			gen.AddPublisherKeyJSONRequestBody{
				"key_id":     KeyFingerprint(pub),
				"algorithm":  install.SignatureAlgorithmEd25519,
				"public_key": string(pubPEM),
			},
		)
		if addErr != nil {
			s.emitEvent(ctx, "key_add_error", slog.String("command", "key_add"))
			return nil, fmt.Errorf("plugin key add: register key: %w", addErr)
		}
		if addResp.StatusCode() != http.StatusOK && addResp.StatusCode() != http.StatusCreated {
			prob := firstProblem(addResp.ApplicationproblemJSON400, addResp.ApplicationproblemJSON401,
				addResp.ApplicationproblemJSON403, addResp.ApplicationproblemJSON404,
				addResp.ApplicationproblemJSON409, addResp.ApplicationproblemJSON422,
				addResp.ApplicationproblemJSON429, addResp.ApplicationproblemJSON500,
				addResp.ApplicationproblemJSON503)
			s.emitEvent(ctx, "key_add_error", slog.String("command", "key_add"))
			return nil, formatProblemError("add publisher key", addResp.StatusCode(), addResp.Body, prob)
		}
		registered = true
	}

	keyID, pubPEM, err := StorePublisherKey(ctx, s.Secrets, priv, publisherID)
	if err != nil {
		s.emitEvent(ctx, "key_add_error", slog.String("command", "key_add"))
		return nil, fmt.Errorf("plugin key add: %w", err)
	}

	s.emitEvent(ctx, "key_add_ok",
		slog.String("command", "key_add"),
		slog.String("key_id", keyID),
	)
	return &AddPublisherKeyResult{
		KeyID:       keyID,
		PublicKey:   pubPEM,
		PublisherID: publisherID,
		Registered:  registered,
	}, nil
}

func resolveBundleInput(explicitPath, workDir string, allowArchive bool) (string, bool, error) {
	p := strings.TrimSpace(explicitPath)
	if p != "" {
		info, err := os.Lstat(p)
		if err != nil {
			return "", false, fmt.Errorf("inspect %s: %w", p, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", false, fmt.Errorf("%w: symlink plugin input is not allowed", bundle.ErrPathEscape)
		}
		if info.IsDir() {
			return filepath.Clean(p), false, nil
		}
		if !allowArchive {
			return "", false, fmt.Errorf("%w: expected a plugin directory containing plugin.json", ports.ErrInvalidInput)
		}
		return filepath.Clean(p), true, nil
	}

	cwd := effectiveWorkDir(workDir)
	if info, err := os.Lstat(filepath.Join(cwd, "plugin.json")); err == nil && info != nil && info.Mode().IsRegular() {
		return cwd, false, nil
	}

	entries, err := os.ReadDir(cwd)
	if err != nil {
		return "", false, fmt.Errorf("inspect working directory: %w", err)
	}

	var dirMatches []string
	var archiveMatches []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(cwd, name)
		info, statErr := os.Lstat(full)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			if mInfo, mErr := os.Lstat(filepath.Join(full, "plugin.json")); mErr == nil && mInfo.Mode().IsRegular() {
				dirMatches = append(dirMatches, full)
			}
		} else if allowArchive && strings.HasSuffix(strings.ToLower(name), archiveExtension) {
			archiveMatches = append(archiveMatches, full)
		}
	}

	if allowArchive && len(archiveMatches) == 1 {
		return archiveMatches[0], true, nil
	}
	if len(dirMatches) == 1 {
		return dirMatches[0], false, nil
	}
	if len(dirMatches) > 1 {
		return "", false, fmt.Errorf("%w: multiple plugin directories found; specify a path explicitly", ports.ErrInvalidInput)
	}
	if allowArchive && len(archiveMatches) > 1 {
		return "", false, fmt.Errorf("%w: multiple %s archives found; specify a path explicitly", ports.ErrInvalidInput, archiveExtension)
	}
	return "", false, fmt.Errorf("%w: no plugin.json found in current directory (specify a plugin path)", bundle.ErrMissingManifest)
}

func effectiveWorkDir(workDir string) string {
	if trimmed := strings.TrimSpace(workDir); trimmed != "" {
		return filepath.Clean(trimmed)
	}
	cwd, err := os.Getwd()
	if err != nil || strings.TrimSpace(cwd) == "" {
		return "."
	}
	return cwd
}

func writeFileAtomic(dst string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".hugo-plugin-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if _, err := io.Copy(tmp, bytes.NewReader(data)); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func buildInstallCard(b *bundle.Bundle, report *bundle.ValidationReport, publisher string, sigVerified bool) *install.InstallCard {
	card := &install.InstallCard{
		PluginName:  b.Manifest.Name,
		Version:     b.Manifest.Version,
		Description: b.Manifest.Description,
		Digest:      b.CanonicalDigest(),
		Publisher:   publisher,
		SignatureOK: sigVerified,
		Skipped:     slices.Clone(report.Skipped),
	}

	for _, srv := range report.MCPServers {
		card.MCPServers = append(card.MCPServers, install.InstallCardMCPServer{
			Name:             srv.Name,
			Transport:        srv.Type,
			URL:              srv.URL,
			RunsOn:           "remote",
			EnabledByDefault: false,
		})
	}
	for _, st := range report.StdioServers {
		card.StdioServers = append(card.StdioServers, st)
		card.MCPServers = append(card.MCPServers, install.InstallCardMCPServer{
			Name:             st.Name,
			Transport:        "stdio",
			Command:          st.Command,
			RunsOn:           st.RunsOn,
			EnabledByDefault: false,
		})
	}
	for _, sk := range report.Skills {
		card.Skills = append(card.Skills, install.InstallCardSkill{
			Dir:         sk.Name,
			Name:        sk.Name,
			Description: sk.Description,
			Digest:      sk.Digest,
		})
	}
	if len(report.SkillScripts) > 0 {
		card.SkillScripts = slices.Clone(report.SkillScripts)
	}
	for _, r := range report.Routines {
		kinds := make([]string, 0, len(r.Triggers))
		for _, tr := range r.Triggers {
			kinds = append(kinds, tr.Kind)
		}
		card.Routines = append(card.Routines, install.InstallCardRoutine{
			Path:            r.Path,
			Name:            r.Name,
			TriggerKinds:    kinds,
			PausedByDefault: true,
		})
	}
	if b.Hugo != nil {
		card.Sites = slices.Clone(b.Hugo.Permissions.Sites)
		card.ActionKinds = slices.Clone(b.Hugo.Permissions.ActionKinds)
		card.Secrets = slices.Clone(b.Hugo.Permissions.Secrets)
	}
	for _, bt := range report.BotTemplates {
		card.BotTemplates = append(card.BotTemplates, bt.Path)
	}
	for _, pol := range report.Policies {
		card.Policies = append(card.Policies, pol.Path)
	}
	card.PageRules = slices.Clone(report.PageRules)
	card.Summary = fmt.Sprintf(
		"%s@%s (%d MCP server(s), %d skill(s), %d script(s), %d routine(s))",
		card.PluginName, card.Version, len(card.MCPServers), len(card.Skills), len(card.SkillScripts), len(card.Routines),
	)
	return card
}

func requireInstallConsent(card *install.InstallCard, opts InstallOptions) error {
	if opts.Yes {
		return nil
	}
	if opts.ConfirmOut != nil {
		_, _ = fmt.Fprintf(opts.ConfirmOut, "Install card: %s\n", card.Summary)
		if card.Digest != "" {
			_, _ = fmt.Fprintf(opts.ConfirmOut, "  digest: %s\n", card.Digest)
		}
		if len(card.SkillScripts) > 0 {
			_, _ = fmt.Fprintf(opts.ConfirmOut, "  skill scripts (%d; unapproved unless --approve-scripts is passed):\n", len(card.SkillScripts))
			for _, sc := range card.SkillScripts {
				_, _ = fmt.Fprintf(opts.ConfirmOut, "    - %s/%s (%s, sha256:%s)\n", sc.Skill, sc.Script, sc.Runtime, sc.SHA256)
			}
		}
		_, _ = fmt.Fprint(opts.ConfirmOut, "Proceed with install? [y/N]: ")
	}
	if opts.ConfirmIn == nil {
		return fmt.Errorf("plugin install: %w (re-run with --yes to grant consent)", install.ErrConsentRequired)
	}
	scanner := bufio.NewScanner(opts.ConfirmIn)
	if !scanner.Scan() {
		return fmt.Errorf("plugin install: %w (re-run with --yes to grant consent)", install.ErrConsentRequired)
	}
	answer := strings.ToLower(strings.TrimSpace(scanner.Text()))
	if answer != "y" && answer != "yes" {
		return fmt.Errorf("plugin install: %w: install declined", install.ErrConsentRequired)
	}
	return nil
}

func parseRegistryPluginSpec(spec string) (publisher, name, version string, err error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return "", "", "", fmt.Errorf("%w: plugin name is required", bundle.ErrInvalidName)
	}
	if base, ver, hasAt := strings.Cut(trimmed, "@"); hasAt {
		if err := bundle.ValidateSemVer(ver); err != nil {
			return "", "", "", err
		}
		version = ver
		trimmed = base
	}
	if strings.Contains(trimmed, "/") {
		parts := strings.Split(trimmed, "/")
		if len(parts) != 2 {
			return "", "", "", fmt.Errorf("%w: expected <name> or <publisher>/<name>", bundle.ErrInvalidName)
		}
		if err := bundle.ValidateName(parts[0]); err != nil {
			return "", "", "", fmt.Errorf("publisher namespace: %w", err)
		}
		if err := bundle.ValidateName(parts[1]); err != nil {
			return "", "", "", err
		}
		return parts[0], parts[1], version, nil
	}
	if err := bundle.ValidateName(trimmed); err != nil {
		return "", "", "", err
	}
	return "", trimmed, version, nil
}

type publisherMetadata struct {
	publisherID    string
	namespace      string
	hasKeysField   bool
	activeKeyCount int
}

func parsePublisherMetadata(body []byte, typed *gen.RegistryPlugin) publisherMetadata {
	var meta publisherMetadata
	if typed != nil {
		if typed.PublisherId != nil {
			meta.publisherID = strings.TrimSpace(*typed.PublisherId)
		}
		if typed.Name != nil {
			meta.namespace = strings.TrimSpace(*typed.Name)
		}
	}
	if len(body) == 0 {
		return meta
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return meta
	}
	if meta.publisherID == "" {
		if id, ok := raw["id"].(string); ok && strings.TrimSpace(id) != "" {
			meta.publisherID = strings.TrimSpace(id)
		} else if id, ok := raw["publisher_id"].(string); ok && strings.TrimSpace(id) != "" {
			meta.publisherID = strings.TrimSpace(id)
		}
	}
	if meta.namespace == "" {
		if ns, ok := raw["namespace"].(string); ok && strings.TrimSpace(ns) != "" {
			meta.namespace = strings.TrimSpace(ns)
		} else if ns, ok := raw["name"].(string); ok && strings.TrimSpace(ns) != "" {
			meta.namespace = strings.TrimSpace(ns)
		}
	}
	if keysRaw, exists := raw["keys"]; exists {
		meta.hasKeysField = true
		if list, ok := keysRaw.([]any); ok {
			for _, item := range list {
				obj, ok := item.(map[string]any)
				if !ok {
					meta.activeKeyCount++
					continue
				}
				if revoked, hasRevoked := obj["revoked_at"]; hasRevoked && revoked != nil && revoked != "" {
					continue
				}
				meta.activeKeyCount++
			}
		}
	}
	return meta
}

func isMissingPublisherKeyProblem(prob *gen.Problem, body []byte) bool {
	if prob == nil && len(body) > 0 {
		var parsed gen.Problem
		if err := json.Unmarshal(body, &parsed); err == nil && (parsed.Code != "" || parsed.Title != "") {
			prob = &parsed
		}
	}
	if prob == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(prob.Code)) {
	case "publisher_key_required", "no_publisher_key", "missing_publisher_key", "publisher_not_found":
		return true
	default:
		return false
	}
}

func firstProblem(candidates ...*gen.Problem) *gen.Problem {
	for _, p := range candidates {
		if p != nil {
			return p
		}
	}
	return nil
}

func formatProblemError(op string, status int, body []byte, prob *gen.Problem) error {
	redactEmails := status == http.StatusUnauthorized || status == http.StatusForbidden
	if prob == nil && len(body) > 0 {
		var parsed gen.Problem
		if err := json.Unmarshal(body, &parsed); err == nil && (parsed.Code != "" || parsed.Title != "") {
			prob = &parsed
		}
	}
	if prob != nil {
		code := strings.TrimSpace(prob.Code)
		if code == "" {
			code = strings.TrimSpace(prob.Title)
		}
		detail := ""
		if prob.Detail != nil {
			detail = telemetry.ScrubString(strings.TrimSpace(*prob.Detail), redactEmails)
		}
		if detail != "" {
			return fmt.Errorf("%s failed (HTTP %d %s): %s", op, status, code, detail)
		}
		return fmt.Errorf("%s failed (HTTP %d %s)", op, status, code)
	}
	return fmt.Errorf("%s failed (HTTP %d)", op, status)
}

func mergePluginInstall(res *InstallResult, installed *gen.PluginInstall) {
	if res == nil || installed == nil {
		return
	}
	if installed.Name != nil && strings.TrimSpace(*installed.Name) != "" {
		res.Name = strings.TrimSpace(*installed.Name)
	}
	if installed.Version != nil && strings.TrimSpace(*installed.Version) != "" {
		res.Version = strings.TrimSpace(*installed.Version)
	}
	if installed.Publisher != nil && strings.TrimSpace(*installed.Publisher) != "" {
		res.Publisher = strings.TrimSpace(*installed.Publisher)
	}
	if installed.Digest != nil && strings.TrimSpace(*installed.Digest) != "" {
		res.Digest = strings.TrimSpace(*installed.Digest)
	}
	if installed.SignatureOk != nil {
		res.SignatureOK = *installed.SignatureOk
	}
}
