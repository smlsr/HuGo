// Package create implements HUGO's bot creation, template, export, and import
// workflows (ticket ROS-CREATE; docs/spec/DESIGN.md §17, docs/spec/EXTENSIONS.md).
//
// Supported creation paths:
//  1. Describe it (`setup.go`): interactive setup bot flow asking up to three
//     RUN-ASK question cards, then emitting an editable ProposalCard (name,
//     instructions, model, computer, tools, first routine) that persists the
//     bot atomically when accepted by a human.
//  2. Template & Export (`template.go`): canonical YAML bot template loader,
//     validator, built-in catalog, transactional applier, and secret-/connection-
//     free bot exporter.
//  3. Import (`importer.go`): import of a HUGO export file, a multi-bot team
//     YAML file, or an agent folder containing SOUL.md, memory files, routines,
//     and SKL-LOADER-validated skills.
package create

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tools/ask"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// EventRosCreate is the canonical structured log event name for ROS-CREATE outcomes.
	EventRosCreate = "ros.ros_create"

	// MaxSetupQuestions caps how many question cards the setup flow may ask before proposing.
	MaxSetupQuestions = 3

	// MaxDescriptionRunes bounds the user's initial describe-a-bot prompt.
	MaxDescriptionRunes = 4096

	// MaxBotNameRunes bounds a bot's display name.
	MaxBotNameRunes = 120

	// MaxInstructionsBytes bounds standing instructions (SOUL.md) at 64 KiB.
	MaxInstructionsBytes = 64 * 1024

	// MaxTemplateBytes caps a single bot template or export YAML file at 1 MiB.
	MaxTemplateBytes int64 = 1 << 20

	// MaxImportFiles caps regular files read from an imported agent folder.
	MaxImportFiles = 256

	// MaxImportBytes caps aggregate bytes read from an imported agent folder (20 MiB).
	MaxImportBytes int64 = 20 << 20

	// MaxRoutinesPerBot mirrors fire.MaxRoutinesPerBot (50 routines per bot, DESIGN.md §14).
	MaxRoutinesPerBot = fire.MaxRoutinesPerBot

	// DefaultModelEngine is the canonical default engine identifier for new bots.
	DefaultModelEngine = "hugo"

	// DefaultMainModel is the canonical default main model identifier for new bots.
	DefaultMainModel = "hugo/smart"

	// DefaultApprovalModel is the canonical default cheap approval reviewer model identifier.
	DefaultApprovalModel = "hugo/fast"

	// DefaultApprovalMode is the fail-closed default approval mode for newly created bots.
	DefaultApprovalMode = "ask"

	// DefaultPlacement is the default computer placement for newly created bots.
	DefaultPlacement = "host"

	// DefaultComputerProvider is the default computer provider recorded on templates.
	DefaultComputerProvider = "docker"

	// DefaultComputerSize is the default companion computer size tier.
	DefaultComputerSize = string(ports.ComputerSizeStandard)

	// DefaultTimezone is used when a scheduled routine omits an explicit IANA timezone.
	DefaultTimezone = "UTC"

	// ExportHeaderComment is prepended to every canonical YAML export produced by MarshalTemplate/ExportBot.
	ExportHeaderComment = "# HUGO bot template / export (no secrets or connections)\n"

	maxIdempotencyEntries = 4096
)

var (
	// ErrInvalidTemplate indicates a bot template or export YAML failed schema or constraint validation.
	ErrInvalidTemplate = fmt.Errorf("%w: invalid bot template", ports.ErrInvalidInput)

	// ErrSecretInTemplate indicates a template, export, or import contains a forbidden secret, token, or connection.
	ErrSecretInTemplate = fmt.Errorf("%w: secret, token, or connection is forbidden in bot template or export", ports.ErrInvalidInput)

	// ErrUnsafeImport indicates an import bundle violates safety invariants.
	ErrUnsafeImport = fmt.Errorf("%w: unsafe bot import", ports.ErrInvalidInput)

	// ErrPathEscape indicates a symlink, traversal, absolute path, or non-regular file during folder import.
	ErrPathEscape = fmt.Errorf("%w: path escapes import root", ports.ErrPathEscape)

	// ErrSessionNotFound indicates a setup session does not exist or belongs to another tenant.
	ErrSessionNotFound = fmt.Errorf("%w: setup session not found", ports.ErrNotFound)

	// ErrSessionState indicates a setup session cannot perform the requested transition in its current state.
	ErrSessionState = fmt.Errorf("%w: invalid setup session state", ports.ErrConflict)

	// ErrTooManyQuestions indicates a setup flow attempted to ask more than MaxSetupQuestions (3) cards.
	ErrTooManyQuestions = fmt.Errorf("%w: setup flow cannot exceed %d question cards", ports.ErrInvalidInput, MaxSetupQuestions)

	// ErrUntrustedActor indicates an untrusted or non-human source attempted to answer a setup question
	// or edit/accept/cancel a bot proposal (DOMAIN-FLOWS.md F2).
	ErrUntrustedActor = errors.New("roster/create: untrusted or non-human source cannot answer setup or accept proposal")

	// ErrTemplateNotFound indicates a named template ID does not exist in the catalog.
	ErrTemplateNotFound = fmt.Errorf("%w: bot template not found", ports.ErrNotFound)
)

// forbiddenExportKeys enumerates YAML/JSON keys that represent secrets, tokens,
// raw credentials, headers, or live connection endpoints and are strictly forbidden
// in templates and exports (AC-2, EXTENSIONS.md).
var forbiddenExportKeys = map[string]struct{}{
	"secret":            {},
	"secrets":           {},
	"secret_hash":       {},
	"secret_value":      {},
	"secret_key":        {},
	"secret_ref":        {},
	"secret_refs":       {},
	"client_secret":     {},
	"webhook_secret":    {},
	"signing_secret":    {},
	"api_key":           {},
	"apikey":            {},
	"api_token":         {},
	"token":             {},
	"tokens":            {},
	"access_token":      {},
	"refresh_token":     {},
	"id_token":          {},
	"auth_token":        {},
	"bearer":            {},
	"bearer_token":      {},
	"password":          {},
	"passwd":            {},
	"passphrase":        {},
	"private_key":       {},
	"privatekey":        {},
	"pem":               {},
	"totp":              {},
	"totp_seed":         {},
	"otp":               {},
	"cookie":            {},
	"cookies":           {},
	"set_cookie":        {},
	"authorization":     {},
	"headers":           {},
	"auth_headers":      {},
	"connection":        {},
	"connections":       {},
	"mcp_connections":   {},
	"oauth":             {},
	"oauth_token":       {},
	"oauth_tokens":      {},
	"credential_data":   {},
	"credential_value":  {},
	"credential_values": {},
	"credentials_data":  {},
	"byok":              {},
	"byok_key":          {},
	"byok_keys":         {},
	"virtual_key":       {},
	"x_bf_vk":           {},
	"dsn":               {},
	"database_url":      {},
	"connection_string": {},
	"connection_url":    {},
	"box_url":           {},
	"cdp_url":           {},
	"ws_url":            {},
	"websocket_url":     {},
	"endpoint_url":      {},
	"webhook_url":       {},
	"provider_ref":      {},
	"device_id":         {},
	"computer_id":       {},
	"session_token":     {},
	"session_cookie":    {},
	"env":               {},
	"environment":       {},
	"env_vars":          {},
	"server_url":        {},
	"base_url":          {},
	"live_view_url":     {},
	"key_escrow":        {},
	"encrypted_dek":     {},
	"encrypted_payload": {},
}

var (
	reEnvPlaceholder   = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}`)
	reSymbolicRef      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/@-]{0,127}$`)
	rePEMBlock         = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	rePEMHeader        = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	reProviderSecret   = regexp.MustCompile(`\b(?:sk-(?:ant-|proj-|live-|test-)?[A-Za-z0-9_-]{12,}|xai-[A-Za-z0-9_-]{12,}|AIza[0-9A-Za-z_-]{20,}|gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|(?:AKIA|ASIA)[0-9A-Z]{16}|hf_[A-Za-z0-9]{16,}|(?:bb|kn|bf_vk|hugo|hgk)_[A-Za-z0-9_-]{12,})\b`)
	reJWT              = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`)
	reAuthScheme       = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+([A-Za-z0-9._~+/=-]{8,})`)
	reSecretHeader     = regexp.MustCompile(`(?i)\b(authorization|cookie|set-cookie|x-bf-vk|x-api-key|x-hugo-token|x-auth-token)\b(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|([^\r\n;,}\]]+))`)
	reSecretAssign     = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])((?:[A-Za-z0-9_]*_)?(?:api_?key|secret|secret_?key|secret_?hash|client_?secret|webhook_?secret|token|access_?token|refresh_?token|auth_?token|password|passwd|passphrase|private_?key|dsn|connection_?string|virtual_?key|x_bf_vk|totp_?seed))\s*([:=])\s*(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|([^\s,;'"}\]]+))`)
	reConnectionURI    = regexp.MustCompile(`(?i)\b(?:postgres(?:ql)?|mysql|mariadb|redis(?:s)?|mongodb(?:\+srv)?|amqps?|ws|wss|ssh|sftp|ftp|ftps|ldap|ldaps)://[^\s'"<>]+`)
	reURLWithUserinfo  = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/@'"<>:]+:[^\s/@'"<>]*@[^\s'"<>]+`)
	reHTTPURL          = regexp.MustCompile(`(?i)\bhttps?://[^\s'"<>]+`)
	reSecretQueryParam = regexp.MustCompile(`(?i)(?:^|[?&])(api_?key|token|access_?token|refresh_?token|secret|password|passwd|key|sig|signature|auth|bearer|x-api-key)=([^&\s]+)`)
)

// Config configures a bot creation, template, export, and import Service.
type Config struct {
	// Bots persists bot rows (required for ApplyTemplate, AcceptProposal, Import, and ExportBot).
	Bots ports.BotRepo[bots.Bot]

	// Grants persists per-bot capability grants (`bot_grants`). Optional.
	Grants ports.Repo[bots.BotGrant]

	// MemoryFiles persists SOUL.md and imported memory Markdown files (`memory_files`). Optional.
	MemoryFiles ports.MemoryFileRepo[bots.MemoryFile]

	// Routines persists bot routines (`routines`). Required when creating bots with routines.
	Routines ports.RoutineRepo[storeroutines.Routine]

	// Triggers persists routine triggers (`routine_triggers`). Required when creating routines with triggers.
	Triggers ports.Repo[storeroutines.RoutineTrigger]

	// Computers optionally supplies provider/size metadata during ExportBot
	// (never exports computer IDs, provider refs, or device IDs).
	Computers ports.ComputerRepo[computers.Computer]

	// SkillStore optionally persists skill bundles imported from an agent folder (SKL-STORE).
	SkillStore *skillstore.Store

	// SkillIndexForBot optionally resolves a bot's live SKL-LOADER *loader.Index to register imported skills.
	SkillIndexForBot func(botID string) *loader.Index

	// Tx optionally wraps multi-repo mutations in one atomic transaction.
	Tx ports.Tx

	// Bus optionally publishes non-secret AsyncAPI config.changed events after commit.
	Bus ports.Bus

	// Driver supplies the ports.Driver used by the describe setup flow (may be nil when only using templates/import/export).
	Driver ports.Driver

	// SetupModel optionally overrides the model ID sent to Driver.Stream during describe setup.
	SetupModel string

	// AskTools optionally supplies a shared RUN-ASK *ask.Toolset for setup question cards.
	// When nil, Service creates an internal *ask.Toolset automatically.
	AskTools *ask.Toolset

	// SkillLoaderOpts appends optional SKL-LOADER options when importing skills/ folders.
	SkillLoaderOpts []loader.LoadOption

	// Templates overrides the built-in template catalog (defaults to DefaultCatalog()).
	Templates *TemplateCatalog

	// DefaultTimezone sets the default IANA timezone when schedules omit tz (defaults to "UTC").
	DefaultTimezone string

	// KnownSecrets registers runtime secret values that must never appear in templates, exports, or logs.
	KnownSecrets []string

	// Clock overrides wall time (defaults to ports.RealClock{}).
	Clock ports.Clock

	// IDGen optionally overrides ID generation in tests.
	IDGen func(prefix string) string

	// Telemetry supplies OTel tracer and structured logger.
	Telemetry *telemetry.Providers

	// Logger overrides Telemetry.Logger when non-nil.
	Logger *slog.Logger
}

type idemKey struct {
	accountID string
	op        string
	key       string
}

// Service coordinates describe-a-bot setup sessions, template loading/application,
// secret-free bot export, and HUGO/team/folder bot imports.
type Service struct {
	bots             ports.BotRepo[bots.Bot]
	grants           ports.Repo[bots.BotGrant]
	memoryFiles      ports.MemoryFileRepo[bots.MemoryFile]
	routines         ports.RoutineRepo[storeroutines.Routine]
	triggers         ports.Repo[storeroutines.RoutineTrigger]
	computers        ports.ComputerRepo[computers.Computer]
	skillStore       *skillstore.Store
	skillIndexForBot func(botID string) *loader.Index
	skillLoaderOpts  []loader.LoadOption
	tx               ports.Tx
	bus              ports.Bus
	driver           ports.Driver
	setupModel       string
	askTools         *ask.Toolset
	templates        *TemplateCatalog
	defaultTimezone  string
	knownSecrets     []string
	clock            ports.Clock
	idGen            func(prefix string) string
	idSeq            atomic.Uint64
	tracer           trace.Tracer
	logger           *slog.Logger

	mu       sync.Mutex
	sessions map[sessionKey]*setupSessionRecord

	idemMu    sync.Mutex
	idemMap   map[idemKey]any
	idemOrder []idemKey
}

// New constructs a Service from cfg.
func New(cfg Config) (*Service, error) {
	defaultTZ := strings.TrimSpace(cfg.DefaultTimezone)
	if defaultTZ == "" {
		defaultTZ = DefaultTimezone
	}
	if _, err := time.LoadLocation(defaultTZ); err != nil {
		return nil, fmt.Errorf("%w: invalid default timezone %q", ports.ErrInvalidInput, defaultTZ)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	var (
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.roster.create")
		}
		logger = cfg.Telemetry.Logger
	}
	if cfg.Logger != nil {
		logger = cfg.Logger
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.roster.create")
	}
	if logger == nil {
		logger = telemetry.NewLogger("hugod", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
	}

	known := normalizeKnownSecrets(cfg.KnownSecrets)

	askTools := cfg.AskTools
	if askTools == nil {
		var err error
		askTools, err = ask.New(ask.Config{
			Clock:     clk,
			Telemetry: cfg.Telemetry,
			Scrub: func(s string) string {
				return scrubSecretMaterial(s, known)
			},
			IDGen: cfg.IDGen,
		})
		if err != nil {
			return nil, fmt.Errorf("roster/create: init ask toolset: %w", err)
		}
	}

	catalog := cfg.Templates
	if catalog == nil {
		catalog = DefaultCatalog()
	}

	return &Service{
		bots:             cfg.Bots,
		grants:           cfg.Grants,
		memoryFiles:      cfg.MemoryFiles,
		routines:         cfg.Routines,
		triggers:         cfg.Triggers,
		computers:        cfg.Computers,
		skillStore:       cfg.SkillStore,
		skillIndexForBot: cfg.SkillIndexForBot,
		skillLoaderOpts:  slices.Clone(cfg.SkillLoaderOpts),
		tx:               cfg.Tx,
		bus:              cfg.Bus,
		driver:           cfg.Driver,
		setupModel:       strings.TrimSpace(cfg.SetupModel),
		askTools:         askTools,
		templates:        catalog,
		defaultTimezone:  defaultTZ,
		knownSecrets:     known,
		clock:            clk,
		idGen:            cfg.IDGen,
		tracer:           tracer,
		logger:           logger,
		sessions:         make(map[sessionKey]*setupSessionRecord),
		idemMap:          make(map[idemKey]any),
	}, nil
}

// Templates returns the service's template catalog.
func (s *Service) Templates() *TemplateCatalog {
	return s.templates
}

// --- Bot Template / Export Schema ---

// TemplateModelRef identifies one model role binding in a bot template or export.
// It unmarshals both mapping form (`{engine: hugo, model: hugo/smart, effort: medium}`)
// from DESIGN.md §17 and scalar shorthand (`"hugo/smart"`) from PLG-BUNDLE.
type TemplateModelRef struct {
	Engine string `yaml:"engine" json:"engine"`
	Model  string `yaml:"model" json:"model"`
	Effort string `yaml:"effort,omitempty" json:"effort,omitempty"`
}

// UnmarshalYAML accepts either a `{engine, model, effort?}` mapping or a string shorthand.
func (m *TemplateModelRef) UnmarshalYAML(value *yaml.Node) error {
	if value == nil {
		return nil
	}
	if value.Kind == yaml.AliasNode && value.Alias != nil {
		value = value.Alias
	}
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag == "!!null" {
			*m = TemplateModelRef{}
			return nil
		}
		if value.Tag != "" && value.Tag != "!!str" {
			return fmt.Errorf("%w: model reference must be a string or mapping", ErrInvalidTemplate)
		}
		parsed, err := parseModelRefString(value.Value)
		if err != nil {
			return err
		}
		*m = parsed
		return nil
	case yaml.MappingNode:
		var out TemplateModelRef
		for i := 0; i+1 < len(value.Content); i += 2 {
			k := strings.ToLower(strings.TrimSpace(value.Content[i].Value))
			vNode := value.Content[i+1]
			if isForbiddenKey(k) {
				return fmt.Errorf("%w: forbidden key %q in model reference", ErrSecretInTemplate, value.Content[i].Value)
			}
			if vNode.Kind != yaml.ScalarNode {
				return fmt.Errorf("%w: model field %q must be a scalar string", ErrInvalidTemplate, k)
			}
			switch k {
			case "engine":
				out.Engine = strings.TrimSpace(vNode.Value)
			case "model":
				out.Model = strings.TrimSpace(vNode.Value)
			case "effort":
				out.Effort = strings.TrimSpace(vNode.Value)
			default:
				return fmt.Errorf("%w: unsupported model field %q", ErrInvalidTemplate, value.Content[i].Value)
			}
		}
		*m = out
		return nil
	default:
		return fmt.Errorf("%w: model reference must be a string or mapping", ErrInvalidTemplate)
	}
}

// UnmarshalJSON accepts either a `{engine, model, effort?}` object or a string shorthand.
func (m *TemplateModelRef) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*m = TemplateModelRef{}
		return nil
	}
	if trimmed[0] == '"' {
		var raw string
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return fmt.Errorf("%w: invalid model string", ErrInvalidTemplate)
		}
		parsed, err := parseModelRefString(raw)
		if err != nil {
			return err
		}
		*m = parsed
		return nil
	}
	type rawRef struct {
		Engine string `json:"engine"`
		Model  string `json:"model"`
		Effort string `json:"effort,omitempty"`
	}
	var raw rawRef
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return fmt.Errorf("%w: invalid model reference object", ErrInvalidTemplate)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing tokens in model reference", ErrInvalidTemplate)
	}
	*m = TemplateModelRef{
		Engine: strings.TrimSpace(raw.Engine),
		Model:  strings.TrimSpace(raw.Model),
		Effort: strings.TrimSpace(raw.Effort),
	}
	return nil
}

func parseModelRefString(raw string) (TemplateModelRef, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return TemplateModelRef{}, nil
	}
	if strings.Contains(s, "://") {
		return TemplateModelRef{}, fmt.Errorf("%w: model reference must not contain a URL or connection", ErrSecretInTemplate)
	}
	if strings.HasPrefix(s, "cloud:") || strings.HasPrefix(s, "local:") {
		scope, rest, _ := strings.Cut(s, ":")
		if strings.TrimSpace(rest) == "" {
			return TemplateModelRef{}, fmt.Errorf("%w: incomplete model reference %q", ErrInvalidTemplate, s)
		}
		engineID := DefaultModelEngine
		if scope == "local" {
			engineID = "local"
		}
		return TemplateModelRef{Engine: engineID, Model: s}, nil
	}
	if idx := strings.IndexByte(s, ':'); idx > 0 {
		eng := strings.TrimSpace(s[:idx])
		mod := strings.TrimSpace(s[idx+1:])
		if eng == "" || mod == "" {
			return TemplateModelRef{}, fmt.Errorf("%w: invalid model reference %q", ErrInvalidTemplate, s)
		}
		return TemplateModelRef{Engine: eng, Model: mod}, nil
	}
	if strings.HasPrefix(s, "hugo/") {
		return TemplateModelRef{Engine: DefaultModelEngine, Model: s}, nil
	}
	if strings.HasPrefix(s, "fake/") {
		return TemplateModelRef{Engine: "fake", Model: strings.TrimPrefix(s, "fake/")}, nil
	}
	if strings.HasPrefix(s, "fake-") {
		return TemplateModelRef{Engine: "fake", Model: s}, nil
	}
	if eng, mod, ok := strings.Cut(s, "/"); ok && eng != "" && mod != "" {
		return TemplateModelRef{Engine: eng, Model: mod}, nil
	}
	return TemplateModelRef{Engine: DefaultModelEngine, Model: s}, nil
}

// ToRegistryModelRef converts m into a registry.ModelRef.
func (m TemplateModelRef) ToRegistryModelRef() registry.ModelRef {
	eng := strings.TrimSpace(m.Engine)
	if eng == "" {
		eng = DefaultModelEngine
	}
	return registry.ModelRef{
		Engine: eng,
		Model:  strings.TrimSpace(m.Model),
		Effort: strings.TrimSpace(m.Effort),
	}
}

// TemplateModels models role-to-model assignments in a bot template or export.
type TemplateModels struct {
	Main     *TemplateModelRef `yaml:"main,omitempty" json:"main,omitempty"`
	Computer *TemplateModelRef `yaml:"computer,omitempty" json:"computer,omitempty"`
	Approval *TemplateModelRef `yaml:"approval,omitempty" json:"approval,omitempty"`
	Upkeep   *TemplateModelRef `yaml:"upkeep,omitempty" json:"upkeep,omitempty"`
}

// ToRegistryRoles converts m into registry.ModelRoles, defaulting Main when absent.
func (m *TemplateModels) ToRegistryRoles() registry.ModelRoles {
	roles := registry.ModelRoles{
		Main: registry.ModelRef{
			Engine: DefaultModelEngine,
			Model:  DefaultMainModel,
		},
	}
	if m == nil {
		return roles
	}
	if m.Main != nil && strings.TrimSpace(m.Main.Model) != "" {
		roles.Main = m.Main.ToRegistryModelRef()
	}
	if m.Computer != nil && strings.TrimSpace(m.Computer.Model) != "" {
		r := m.Computer.ToRegistryModelRef()
		roles.Computer = &r
	}
	if m.Approval != nil && strings.TrimSpace(m.Approval.Model) != "" {
		r := m.Approval.ToRegistryModelRef()
		roles.Approval = &r
	}
	if m.Upkeep != nil && strings.TrimSpace(m.Upkeep.Model) != "" {
		r := m.Upkeep.ToRegistryModelRef()
		roles.Upkeep = &r
	}
	return roles
}

func templateModelsFromRegistry(roles registry.ModelRoles) *TemplateModels {
	out := &TemplateModels{}
	hasAny := false
	if strings.TrimSpace(roles.Main.Model) != "" {
		eng := strings.TrimSpace(roles.Main.Engine)
		if eng == "" {
			eng = DefaultModelEngine
		}
		out.Main = &TemplateModelRef{
			Engine: eng,
			Model:  strings.TrimSpace(roles.Main.Model),
			Effort: strings.TrimSpace(roles.Main.Effort),
		}
		hasAny = true
	}
	if roles.Computer != nil && strings.TrimSpace(roles.Computer.Model) != "" {
		r := TemplateModelRef{
			Engine: defaultIfEmpty(roles.Computer.Engine, DefaultModelEngine),
			Model:  strings.TrimSpace(roles.Computer.Model),
			Effort: strings.TrimSpace(roles.Computer.Effort),
		}
		out.Computer = &r
		hasAny = true
	}
	if roles.Approval != nil && strings.TrimSpace(roles.Approval.Model) != "" {
		r := TemplateModelRef{
			Engine: defaultIfEmpty(roles.Approval.Engine, DefaultModelEngine),
			Model:  strings.TrimSpace(roles.Approval.Model),
			Effort: strings.TrimSpace(roles.Approval.Effort),
		}
		out.Approval = &r
		hasAny = true
	}
	if roles.Upkeep != nil && strings.TrimSpace(roles.Upkeep.Model) != "" {
		r := TemplateModelRef{
			Engine: defaultIfEmpty(roles.Upkeep.Engine, DefaultModelEngine),
			Model:  strings.TrimSpace(roles.Upkeep.Model),
			Effort: strings.TrimSpace(roles.Upkeep.Effort),
		}
		out.Upkeep = &r
		hasAny = true
	}
	if !hasAny {
		return nil
	}
	return out
}

// TemplateComputer captures portable computer preferences (never instance IDs or connections).
type TemplateComputer struct {
	Provider  string `yaml:"provider,omitempty" json:"provider,omitempty"`
	Size      string `yaml:"size,omitempty" json:"size,omitempty"`
	Placement string `yaml:"placement,omitempty" json:"placement,omitempty"`
}

// TemplateBrowserRoutingRule captures one non-secret domain routing rule.
type TemplateBrowserRoutingRule struct {
	Pattern         string   `yaml:"pattern,omitempty" json:"pattern,omitempty"`
	Mode            string   `yaml:"mode,omitempty" json:"mode,omitempty"`
	BackendOrder    []string `yaml:"backend_order,omitempty" json:"backend_order,omitempty"`
	OfflineFallback string   `yaml:"offline_fallback,omitempty" json:"offline_fallback,omitempty"`
	Priority        int      `yaml:"priority,omitempty" json:"priority,omitempty"`
}

// TemplateBrowserRouting captures portable browser routing settings (never BYOK keys or CDP URLs).
type TemplateBrowserRouting struct {
	Mode            string                       `yaml:"mode,omitempty" json:"mode,omitempty"`
	BackendOrder    []string                     `yaml:"backend_order,omitempty" json:"backend_order,omitempty"`
	OfflineFallback string                       `yaml:"offline_fallback,omitempty" json:"offline_fallback,omitempty"`
	SnapshotFirst   *bool                        `yaml:"snapshot_first,omitempty" json:"snapshot_first,omitempty"`
	ScreenshotMode  string                       `yaml:"screenshot_mode,omitempty" json:"screenshot_mode,omitempty"`
	Rules           []TemplateBrowserRoutingRule `yaml:"rules,omitempty" json:"rules,omitempty"`
}

// TemplateGrants holds symbolic capability references (never secrets, tokens, or connection endpoints).
type TemplateGrants struct {
	MCP         []string `yaml:"mcp,omitempty" json:"mcp,omitempty"`
	Skills      []string `yaml:"skills,omitempty" json:"skills,omitempty"`
	Builtin     []string `yaml:"builtin,omitempty" json:"builtin,omitempty"`
	Delegate    []string `yaml:"delegate,omitempty" json:"delegate,omitempty"`
	Credentials []string `yaml:"credentials,omitempty" json:"credentials,omitempty"`
}

// IsEmpty reports whether g carries zero grants across all categories.
func (g *TemplateGrants) IsEmpty() bool {
	if g == nil {
		return true
	}
	return len(g.MCP) == 0 && len(g.Skills) == 0 && len(g.Builtin) == 0 && len(g.Delegate) == 0 && len(g.Credentials) == 0
}

// TemplateTrigger models one portable routine trigger definition (minus webhook secrets/tokens).
type TemplateTrigger struct {
	Kind        string `yaml:"kind" json:"kind"`
	Cron        string `yaml:"cron,omitempty" json:"cron,omitempty"`
	Preset      string `yaml:"preset,omitempty" json:"preset,omitempty"`
	Hour        *int   `yaml:"hour,omitempty" json:"hour,omitempty"`
	Minute      *int   `yaml:"minute,omitempty" json:"minute,omitempty"`
	TZ          string `yaml:"tz,omitempty" json:"tz,omitempty"`
	Timezone    string `yaml:"timezone,omitempty" json:"timezone,omitempty"`
	At          string `yaml:"at,omitempty" json:"at,omitempty"`
	RunAt       string `yaml:"run_at,omitempty" json:"run_at,omitempty"`
	Event       string `yaml:"event,omitempty" json:"event,omitempty"`
	Filter      string `yaml:"filter,omitempty" json:"filter,omitempty"`
	IntervalSec int    `yaml:"interval_sec,omitempty" json:"interval_sec,omitempty"`
	URLPattern  string `yaml:"url_pattern,omitempty" json:"url_pattern,omitempty"`
}

// TemplateRoutine models one routine bundled in a bot template or export.
type TemplateRoutine struct {
	Name          string            `yaml:"name" json:"name"`
	Instruction   string            `yaml:"instruction" json:"instruction"`
	Triggers      []TemplateTrigger `yaml:"triggers" json:"triggers"`
	Model         *TemplateModelRef `yaml:"model,omitempty" json:"model,omitempty"`
	Enabled       *bool             `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	RememberItems *bool             `yaml:"remember_items,omitempty" json:"remember_items,omitempty"`
	Retry         string            `yaml:"retry,omitempty" json:"retry,omitempty"`
}

// BotTemplate is the canonical portable representation of a HUGO bot template
// and export file (docs/spec/DESIGN.md §17, docs/spec/EXTENSIONS.md).
// Exports never carry secrets, tokens, plaintext passwords, BYOK keys, or connections.
type BotTemplate struct {
	SchemaVersion  int                     `yaml:"schema_version,omitempty" json:"schema_version,omitempty"`
	Name           string                  `yaml:"name" json:"name"`
	Avatar         string                  `yaml:"avatar,omitempty" json:"avatar,omitempty"`
	Instructions   string                  `yaml:"instructions" json:"instructions"`
	Models         *TemplateModels         `yaml:"models,omitempty" json:"models,omitempty"`
	Computer       *TemplateComputer       `yaml:"computer,omitempty" json:"computer,omitempty"`
	BrowserRouting *TemplateBrowserRouting `yaml:"browser_routing,omitempty" json:"browser_routing,omitempty"`
	ApprovalMode   string                  `yaml:"approval_mode,omitempty" json:"approval_mode,omitempty"`
	MemoryOn       *bool                   `yaml:"memory_on,omitempty" json:"memory_on,omitempty"`
	Grants         *TemplateGrants         `yaml:"grants,omitempty" json:"grants,omitempty"`
	Routines       []TemplateRoutine       `yaml:"routines,omitempty" json:"routines,omitempty"`
}

// NamedTemplate pairs a catalog identifier and description with a validated BotTemplate.
type NamedTemplate struct {
	ID          string      `json:"id"`
	Description string      `json:"description,omitempty"`
	Source      string      `json:"source,omitempty"` // "builtin" | "plugin" | "custom"
	Template    BotTemplate `json:"template"`
}

// TemplateCatalog stores validated built-in, plugin, and custom bot templates.
type TemplateCatalog struct {
	mu    sync.RWMutex
	items map[string]NamedTemplate
}

// NewTemplateCatalog constructs an empty TemplateCatalog.
func NewTemplateCatalog() *TemplateCatalog {
	return &TemplateCatalog{
		items: make(map[string]NamedTemplate),
	}
}

// DefaultCatalog returns a TemplateCatalog pre-populated with HUGO's built-in bot templates.
func DefaultCatalog() *TemplateCatalog {
	cat := NewTemplateCatalog()
	for _, entry := range builtinTemplateYAML {
		tpl, err := ParseTemplate([]byte(entry.yaml))
		if err != nil {
			panic(fmt.Sprintf("roster/create: invalid builtin template %q: %v", entry.id, err))
		}
		cat.items[entry.id] = NamedTemplate{
			ID:          entry.id,
			Description: entry.description,
			Source:      "builtin",
			Template:    tpl,
		}
	}
	return cat
}

type builtinTemplateEntry struct {
	id          string
	description string
	yaml        string
}

var builtinTemplateYAML = []builtinTemplateEntry{
	{
		id:          "inbox-triage",
		description: "Triages incoming inbox messages every morning and drafts replies for approval.",
		yaml: `name: Inbox Triage
avatar: assets/inbox-triage.png
instructions: |
  Review incoming messages each morning, group urgent items, summarize threads,
  and draft replies. Always ask for approval before sending any email.
models:
  main: { engine: hugo, model: hugo/smart }
  approval: { engine: hugo, model: hugo/fast }
computer: { provider: docker, size: standard, placement: host }
approval_mode: ask
grants:
  mcp: [gmail]
  builtin: [memory, routines]
routines:
  - name: Morning inbox triage
    instruction: Triage unread inbox messages, highlight urgent items, and summarize pending replies.
    triggers:
      - { kind: schedule, cron: "0 8 * * 1-5", tz: America/New_York }
`,
	},
	{
		id:          "sales-ops",
		description: "Keeps CRM records accurate and prepares the weekly pipeline review.",
		yaml: `name: Sales Ops
avatar: assets/sales-ops.png
instructions: |
  You keep the CRM accurate and prepare the weekly pipeline review.
  Ask before emailing anyone outside the company.
models:
  main: { engine: hugo, model: hugo/smart }
  approval: { engine: hugo, model: hugo/fast }
computer: { provider: fly, size: standard, placement: host_with_failover }
approval_mode: auto
grants:
  mcp: [acme, gmail, slack]
  skills: [export-leads, linkedin-post]
  builtin: [browser, shell, files, memory, routines, delegate]
routines:
  - name: Weekly pipeline
    instruction: Build the pipeline summary and post it in #sales.
    triggers:
      - { kind: schedule, cron: "0 8 * * 1", tz: America/New_York }
`,
	},
	{
		id:          "research-analyst",
		description: "Gathers sources, cross-checks claims, and writes cited research briefs.",
		yaml: `name: Research Analyst
avatar: assets/research-analyst.png
instructions: |
  Break questions into sub-questions, gather primary sources, verify claims,
  and write concise cited briefs. Never fabricate citations.
models:
  main: { engine: hugo, model: hugo/smart }
  approval: { engine: hugo, model: hugo/fast }
computer: { provider: docker, size: standard, placement: host }
approval_mode: ask
grants:
  builtin: [browser, files, memory]
`,
	},
	{
		id:          "ops-monitor",
		description: "Checks operational status daily and surfaces anomalies without taking destructive actions.",
		yaml: `name: Ops Monitor
avatar: assets/ops-monitor.png
instructions: |
  Inspect service status and open alerts on schedule, summarize anomalies clearly,
  and escalate to a person before making any configuration or infrastructure change.
models:
  main: { engine: hugo, model: hugo/smart }
  approval: { engine: hugo, model: hugo/fast }
computer: { provider: docker, size: standard, placement: host }
approval_mode: ask
grants:
  builtin: [browser, memory, routines]
routines:
  - name: Daily health digest
    instruction: Check operational health dashboards and summarize any overnight issues.
    triggers:
      - { kind: schedule, cron: "0 9 * * *", tz: UTC }
`,
	},
}

// List returns all registered templates sorted deterministically by ID.
func (c *TemplateCatalog) List() []NamedTemplate {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	out := make([]NamedTemplate, 0, len(c.items))
	for _, item := range c.items {
		out = append(out, NamedTemplate{
			ID:          item.ID,
			Description: item.Description,
			Source:      item.Source,
			Template:    cloneBotTemplate(item.Template),
		})
	}
	c.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

// Get returns a defensive copy of the named template or ErrTemplateNotFound.
func (c *TemplateCatalog) Get(id string) (NamedTemplate, error) {
	if c == nil {
		return NamedTemplate{}, ErrTemplateNotFound
	}
	key := strings.TrimSpace(id)
	if key == "" {
		return NamedTemplate{}, ErrTemplateNotFound
	}
	c.mu.RLock()
	item, ok := c.items[key]
	c.mu.RUnlock()
	if !ok {
		return NamedTemplate{}, ErrTemplateNotFound
	}
	return NamedTemplate{
		ID:          item.ID,
		Description: item.Description,
		Source:      item.Source,
		Template:    cloneBotTemplate(item.Template),
	}, nil
}

// Register validates and stores a template under id in the catalog.
func (c *TemplateCatalog) Register(id, description, source string, tpl BotTemplate, knownSecrets ...string) error {
	if c == nil {
		return fmt.Errorf("%w: template catalog is nil", ports.ErrInvalidInput)
	}
	key := strings.TrimSpace(id)
	if key == "" || !reSymbolicRef.MatchString(key) {
		return fmt.Errorf("%w: invalid template id %q", ErrInvalidTemplate, id)
	}
	cp := cloneBotTemplate(tpl)
	if err := ValidateTemplate(&cp, knownSecrets...); err != nil {
		return err
	}
	src := strings.TrimSpace(source)
	if src == "" {
		src = "custom"
	}
	c.mu.Lock()
	c.items[key] = NamedTemplate{
		ID:          key,
		Description: strings.TrimSpace(description),
		Source:      src,
		Template:    cp,
	}
	c.mu.Unlock()
	return nil
}

// LoadYAML parses, validates, and registers one YAML template under id.
func (c *TemplateCatalog) LoadYAML(id, description, source string, raw []byte, knownSecrets ...string) error {
	tpl, err := ParseTemplate(raw, knownSecrets...)
	if err != nil {
		return err
	}
	return c.Register(id, description, source, tpl, knownSecrets...)
}

// LoadFromDir loads every *.yaml / *.yml bot template directly inside dir using
// os.OpenRoot confinement with symlink rejection.
func (c *TemplateCatalog) LoadFromDir(dir, source string, knownSecrets ...string) error {
	if c == nil {
		return fmt.Errorf("%w: template catalog is nil", ports.ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return fmt.Errorf("%w: template directory is required", ports.ErrInvalidInput)
	}
	cleanDir := filepath.Clean(trimmed)
	info, err := os.Lstat(cleanDir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: template directory is a symlink", ErrPathEscape)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: template path is not a directory", ports.ErrInvalidInput)
	}
	root, err := os.OpenRoot(cleanDir)
	if err != nil {
		return err
	}
	defer root.Close()

	df, err := root.Open(".")
	if err != nil {
		return err
	}
	entries, err := df.ReadDir(-1)
	_ = df.Close()
	if err != nil {
		return err
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})

	for _, e := range entries {
		name := e.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".yaml") && !strings.HasSuffix(lower, ".yml") {
			continue
		}
		linfo, lerr := root.Lstat(name)
		if lerr != nil {
			return lerr
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink template %q is not allowed", ErrPathEscape, name)
		}
		if !linfo.Mode().IsRegular() {
			return fmt.Errorf("%w: template %q is not a regular file", ErrPathEscape, name)
		}
		if linfo.Size() > MaxTemplateBytes {
			return fmt.Errorf("%w: template %q exceeds %d bytes", ErrInvalidTemplate, name, MaxTemplateBytes)
		}
		f, oerr := root.Open(name)
		if oerr != nil {
			return oerr
		}
		raw, rerr := io.ReadAll(io.LimitReader(f, MaxTemplateBytes+1))
		_ = f.Close()
		if rerr != nil {
			return rerr
		}
		if int64(len(raw)) > MaxTemplateBytes {
			return fmt.Errorf("%w: template %q exceeds %d bytes", ErrInvalidTemplate, name, MaxTemplateBytes)
		}
		id := strings.TrimSuffix(name, filepath.Ext(name))
		if err := c.LoadYAML(id, "", source, raw, knownSecrets...); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// --- Parsing, Validation, Serialization, and Export Inspection ---

// ParseTemplate parses and strictly validates a HUGO bot template / export YAML document,
// rejecting multiple documents, unknown keys, forbidden secret/token/connection keys,
// embedded secrets, and invalid routine schedules.
func ParseTemplate(raw []byte, knownSecrets ...string) (BotTemplate, error) {
	if int64(len(raw)) > MaxTemplateBytes {
		return BotTemplate{}, fmt.Errorf("%w: template exceeds %d bytes", ErrInvalidTemplate, MaxTemplateBytes)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return BotTemplate{}, fmt.Errorf("%w: empty template", ErrInvalidTemplate)
	}

	// Inspect raw YAML AST first so forbidden secret/token/connection keys are rejected
	// even if they appear inside nested structures or unrecognized sections.
	var rootNode yaml.Node
	nodeDec := yaml.NewDecoder(bytes.NewReader(trimmed))
	if err := nodeDec.Decode(&rootNode); err != nil {
		return BotTemplate{}, fmt.Errorf("%w: malformed yaml: %v", ErrInvalidTemplate, err)
	}
	var extra any
	if err := nodeDec.Decode(&extra); err != io.EOF {
		return BotTemplate{}, fmt.Errorf("%w: multiple YAML documents are not allowed", ErrInvalidTemplate)
	}
	if badKey := findForbiddenYAMLKey(&rootNode); badKey != "" {
		return BotTemplate{}, fmt.Errorf("%w: forbidden key %q", ErrSecretInTemplate, badKey)
	}

	// Reject unknown fields strictly so arbitrary secret/connection blocks cannot slip past schema validation.
	var tpl BotTemplate
	strictDec := yaml.NewDecoder(bytes.NewReader(trimmed))
	strictDec.KnownFields(true)
	if err := strictDec.Decode(&tpl); err != nil {
		if errors.Is(err, ErrSecretInTemplate) || errors.Is(err, ErrInvalidTemplate) {
			return BotTemplate{}, err
		}
		return BotTemplate{}, fmt.Errorf("%w: %v", ErrInvalidTemplate, err)
	}

	if err := ValidateTemplate(&tpl, knownSecrets...); err != nil {
		return BotTemplate{}, err
	}
	return tpl, nil
}

// ParseTemplateFile reads and validates a bot template or export file from disk,
// rejecting symlinks and oversized files.
func ParseTemplateFile(path string, knownSecrets ...string) (BotTemplate, error) {
	raw, err := readRegularBoundedFile(path, MaxTemplateBytes)
	if err != nil {
		return BotTemplate{}, err
	}
	return ParseTemplate(raw, knownSecrets...)
}

// ValidateTemplate normalizes and validates every field of tpl, rejecting secrets,
// tokens, connections, ${VAR} placeholders, invalid enums, and invalid routine triggers.
func ValidateTemplate(tpl *BotTemplate, knownSecrets ...string) error {
	if tpl == nil {
		return fmt.Errorf("%w: nil template", ErrInvalidTemplate)
	}
	known := normalizeKnownSecrets(knownSecrets)

	if tpl.SchemaVersion != 0 && tpl.SchemaVersion != 1 {
		return fmt.Errorf("%w: unsupported schema_version %d (supported: 1)", ErrInvalidTemplate, tpl.SchemaVersion)
	}

	tpl.Name = strings.TrimSpace(tpl.Name)
	if tpl.Name == "" {
		return fmt.Errorf("%w: bot name is required", ErrInvalidTemplate)
	}
	if utf8.RuneCountInString(tpl.Name) > MaxBotNameRunes {
		return fmt.Errorf("%w: bot name exceeds %d characters", ErrInvalidTemplate, MaxBotNameRunes)
	}
	if hasControlChars(tpl.Name) {
		return fmt.Errorf("%w: bot name must not contain control characters", ErrInvalidTemplate)
	}
	if reEnvPlaceholder.MatchString(tpl.Name) {
		return fmt.Errorf("%w: bot name must not contain ${VAR} placeholder", ErrInvalidTemplate)
	}
	if bad, reason := containsSecretMaterial(tpl.Name, known); bad {
		return fmt.Errorf("%w: bot name contains %s", ErrSecretInTemplate, reason)
	}

	tpl.Avatar = strings.TrimSpace(tpl.Avatar)
	if tpl.Avatar != "" {
		if reEnvPlaceholder.MatchString(tpl.Avatar) {
			return fmt.Errorf("%w: avatar must not contain ${VAR} placeholder", ErrInvalidTemplate)
		}
		if bad, reason := containsSecretMaterial(tpl.Avatar, known); bad {
			return fmt.Errorf("%w: avatar contains %s", ErrSecretInTemplate, reason)
		}
	}

	tpl.Instructions = strings.TrimSpace(tpl.Instructions)
	if tpl.Instructions == "" {
		return fmt.Errorf("%w: bot instructions are required", ErrInvalidTemplate)
	}
	if len(tpl.Instructions) > MaxInstructionsBytes {
		return fmt.Errorf("%w: instructions exceed %d bytes", ErrInvalidTemplate, MaxInstructionsBytes)
	}
	if bad, reason := containsSecretMaterial(tpl.Instructions, known); bad {
		return fmt.Errorf("%w: instructions contain %s", ErrSecretInTemplate, reason)
	}

	if tpl.ApprovalMode != "" {
		tpl.ApprovalMode = strings.ToLower(strings.TrimSpace(tpl.ApprovalMode))
		if !isValidApprovalMode(tpl.ApprovalMode) {
			return fmt.Errorf("%w: invalid approval_mode %q (allowed: ask, auto, full)", ErrInvalidTemplate, tpl.ApprovalMode)
		}
	}

	if tpl.Models != nil {
		if err := validateTemplateModels(tpl.Models, known); err != nil {
			return err
		}
	}

	if tpl.Computer != nil {
		if err := validateTemplateComputer(tpl.Computer, known); err != nil {
			return err
		}
	}

	if tpl.BrowserRouting != nil {
		if err := validateTemplateBrowserRouting(tpl.BrowserRouting, known); err != nil {
			return err
		}
	}

	if tpl.Grants != nil {
		if err := validateTemplateGrants(tpl.Grants, known); err != nil {
			return err
		}
	}

	if len(tpl.Routines) > MaxRoutinesPerBot {
		return fmt.Errorf("%w: template has %d routines (max %d)", ErrInvalidTemplate, len(tpl.Routines), MaxRoutinesPerBot)
	}
	for i := range tpl.Routines {
		if err := validateTemplateRoutine(&tpl.Routines[i], known); err != nil {
			return fmt.Errorf("routines[%d]: %w", i, err)
		}
	}

	return nil
}

// MarshalTemplate validates tpl, serializes it to canonical deterministic YAML
// without secrets or connections, and runs InspectExport as defense-in-depth.
func MarshalTemplate(tpl BotTemplate, knownSecrets ...string) ([]byte, error) {
	cp := cloneBotTemplate(tpl)
	if err := ValidateTemplate(&cp, knownSecrets...); err != nil {
		return nil, err
	}
	canonicalizeTemplate(&cp)

	var buf bytes.Buffer
	buf.WriteString(ExportHeaderComment)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&cp); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("roster/create: encode template yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("roster/create: close yaml encoder: %w", err)
	}

	out := buf.Bytes()
	if err := InspectExport(out, knownSecrets...); err != nil {
		return nil, err
	}
	return out, nil
}

// InspectExport inspects a serialized HUGO bot export YAML document and returns
// ErrSecretInTemplate or ErrInvalidTemplate if it contains any secret, token,
// password, connection URI, forbidden key, or non-symbolic credential grant (AC-2).
func InspectExport(raw []byte, knownSecrets ...string) error {
	if int64(len(raw)) > MaxTemplateBytes {
		return fmt.Errorf("%w: export exceeds %d bytes", ErrInvalidTemplate, MaxTemplateBytes)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return fmt.Errorf("%w: empty export", ErrInvalidTemplate)
	}
	known := normalizeKnownSecrets(knownSecrets)

	// 1. Scan raw bytes (including YAML comments) for any known secret, token, header, or connection URI.
	if bad, reason := containsSecretMaterial(string(trimmed), known); bad {
		return fmt.Errorf("%w: export contains %s", ErrSecretInTemplate, reason)
	}

	// 2. Parse and validate YAML AST + strict schema + forbidden keys + symbolic grants.
	tpl, err := ParseTemplate(trimmed, known...)
	if err != nil {
		return err
	}

	// 3. Verify grants contain strictly symbolic names (never URLs or credentials).
	if tpl.Grants != nil {
		for _, ref := range tpl.Grants.Credentials {
			if !isSymbolicGrantRef(ref) {
				return fmt.Errorf("%w: credential grant %q must be a symbolic name", ErrSecretInTemplate, ref)
			}
		}
		for _, ref := range tpl.Grants.MCP {
			if !isSymbolicGrantRef(ref) {
				return fmt.Errorf("%w: mcp grant %q must be a symbolic name", ErrSecretInTemplate, ref)
			}
		}
	}
	return nil
}

// --- ApplyTemplate & ExportBot on Service ---

// ApplyTemplateInput configures creating a bot from a BotTemplate.
type ApplyTemplateInput struct {
	Template             BotTemplate
	NameOverride         string
	AvatarOverride       string
	ApprovalModeOverride string
	PlacementOverride    string
	StartRoutinesPaused  bool
	Actor                string
	RunID                string
	IdempotencyKey       string
}

// CreatedBot summarizes every entity created for a new bot.
type CreatedBot struct {
	Bot      bots.Bot         `json:"bot"`
	Grants   []bots.BotGrant  `json:"grants,omitempty"`
	Routines []CreatedRoutine `json:"routines,omitempty"`
	SoulFile *bots.MemoryFile `json:"soul_file,omitempty"`
}

// CreatedRoutine pairs a created Routine with its created RoutineTrigger rows.
type CreatedRoutine struct {
	Routine  storeroutines.Routine          `json:"routine"`
	Triggers []storeroutines.RoutineTrigger `json:"triggers,omitempty"`
}

// ApplyNamedTemplate loads a template by ID from the service's TemplateCatalog and applies it.
func (s *Service) ApplyNamedTemplate(ctx context.Context, templateID string, in ApplyTemplateInput) (CreatedBot, error) {
	named, err := s.templates.Get(templateID)
	if err != nil {
		return CreatedBot{}, err
	}
	in.Template = named.Template
	return s.ApplyTemplate(ctx, in)
}

// ApplyTemplate validates a BotTemplate and atomically persists the bot, its
// symbolic grants, initial SOUL.md memory file (if MemoryFiles is configured),
// and routines + triggers inside a single transaction when Tx is configured.
func (s *Service) ApplyTemplate(ctx context.Context, in ApplyTemplateInput) (CreatedBot, error) {
	ctx, span := s.tracer.Start(ctx, "roster.create.apply_template")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return CreatedBot{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return CreatedBot{}, err
	}
	if s.bots == nil {
		err := fmt.Errorf("%w: bot repository is not configured", ports.ErrProviderUnavailable)
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_repo")
		return CreatedBot{}, err
	}

	idem := strings.TrimSpace(in.IdempotencyKey)
	if idem != "" {
		if cached, ok := s.loadIdem(accountID, "apply_template", idem); ok {
			if prev, ok := cached.(CreatedBot); ok {
				span.SetStatus(codes.Ok, "idempotent_replay")
				return cloneCreatedBot(prev), nil
			}
		}
	}

	tpl := cloneBotTemplate(in.Template)
	if name := strings.TrimSpace(in.NameOverride); name != "" {
		tpl.Name = name
	}
	if avatar := strings.TrimSpace(in.AvatarOverride); avatar != "" {
		tpl.Avatar = avatar
	}
	if mode := strings.TrimSpace(in.ApprovalModeOverride); mode != "" {
		tpl.ApprovalMode = mode
	}
	if placement := strings.TrimSpace(in.PlacementOverride); placement != "" {
		if tpl.Computer == nil {
			tpl.Computer = &TemplateComputer{}
		}
		tpl.Computer.Placement = placement
	}

	if err := ValidateTemplate(&tpl, s.knownSecrets...); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_template")
		s.logOutcome(ctx, accountID, "", in.RunID, "apply_template", "invalid_template")
		return CreatedBot{}, err
	}

	created, err := s.persistBotFromTemplate(ctx, accountID, tpl, persistOptions{
		startRoutinesPaused: in.StartRoutinesPaused,
		actor:               in.Actor,
		runID:               in.RunID,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_failed")
		s.logOutcome(ctx, accountID, "", in.RunID, "apply_template", "persist_failed")
		return CreatedBot{}, err
	}

	if idem != "" {
		s.storeIdem(accountID, "apply_template", idem, cloneCreatedBot(created))
	}
	s.publishConfigChanged(ctx, accountID, created.Bot.ID, in.RunID, "bot", created.Bot.ID, created.Bot.Version, 0, in.Actor, "create")
	span.SetAttributes(attribute.Int("routine_count", len(created.Routines)))
	span.SetStatus(codes.Ok, "created")
	s.logOutcome(ctx, accountID, created.Bot.ID, in.RunID, "apply_template", "created")
	return cloneCreatedBot(created), nil
}

type persistOptions struct {
	startRoutinesPaused bool
	actor               string
	runID               string
	extraMemoryFiles    map[string]string
	extraTxFn           func(txCtx context.Context, botID string) error
}

func (s *Service) persistBotFromTemplate(
	ctx context.Context,
	accountID string,
	tpl BotTemplate,
	opts persistOptions,
) (CreatedBot, error) {
	var created CreatedBot
	err := s.inTx(ctx, func(txCtx context.Context) error {
		var perr error
		created, perr = s.persistBotRowsInTx(txCtx, accountID, tpl, opts)
		return perr
	})
	if err != nil {
		return CreatedBot{}, err
	}
	return created, nil
}

func (s *Service) persistBotRowsInTx(
	txCtx context.Context,
	accountID string,
	tpl BotTemplate,
	opts persistOptions,
) (CreatedBot, error) {
	if len(tpl.Routines) > 0 && s.routines == nil {
		return CreatedBot{}, fmt.Errorf("%w: routine repository is not configured", ports.ErrProviderUnavailable)
	}
	for _, r := range tpl.Routines {
		if len(r.Triggers) > 0 && s.triggers == nil {
			return CreatedBot{}, fmt.Errorf("%w: routine trigger repository is not configured", ports.ErrProviderUnavailable)
		}
	}

	now := s.nowUTC()
	botID := s.nextULID()

	approvalMode := tpl.ApprovalMode
	if approvalMode == "" {
		approvalMode = DefaultApprovalMode
	}
	placement := DefaultPlacement
	if tpl.Computer != nil && tpl.Computer.Placement != "" {
		placement = tpl.Computer.Placement
	}
	memoryOn := true
	if tpl.MemoryOn != nil {
		memoryOn = *tpl.MemoryOn
	}

	roles := tpl.Models.ToRegistryRoles()
	modelsJSON, err := json.Marshal(roles)
	if err != nil {
		return CreatedBot{}, fmt.Errorf("roster/create: marshal bot models: %w", err)
	}

	var avatarPtr *string
	if tpl.Avatar != "" {
		av := tpl.Avatar
		avatarPtr = &av
	}

	botRow := bots.Bot{
		ID:           botID,
		AccountID:    accountID,
		Name:         tpl.Name,
		Avatar:       avatarPtr,
		Instructions: tpl.Instructions,
		Models:       bots.JSON(modelsJSON),
		Placement:    placement,
		ApprovalMode: approvalMode,
		MemoryOn:     memoryOn,
		Version:      1,
		CreatedAt:    now,
	}

	grantRows := buildGrantRows(accountID, botID, tpl.Grants, s.nextULID)
	routineBundles, err := buildRoutineRows(accountID, botID, tpl.Routines, s.defaultTimezone, opts.startRoutinesPaused, s.nextULID)
	if err != nil {
		return CreatedBot{}, err
	}

	if err := s.bots.Put(txCtx, botRow); err != nil {
		return CreatedBot{}, fmt.Errorf("roster/create: persist bot: %w", err)
	}

	if s.grants != nil {
		for _, g := range grantRows {
			if err := s.grants.Put(txCtx, g); err != nil {
				return CreatedBot{}, fmt.Errorf("roster/create: persist bot grant: %w", err)
			}
		}
	}

	var soulFile *bots.MemoryFile
	if s.memoryFiles != nil {
		soul := bots.MemoryFile{
			BotID:     botID,
			Path:      "SOUL.md",
			AccountID: accountID,
			Content:   tpl.Instructions,
			Rev:       1,
			UpdatedAt: now,
		}
		if err := s.memoryFiles.Put(txCtx, soul); err != nil {
			return CreatedBot{}, fmt.Errorf("roster/create: persist SOUL.md: %w", err)
		}
		soulCopy := soul
		soulFile = &soulCopy

		if len(opts.extraMemoryFiles) > 0 {
			paths := make([]string, 0, len(opts.extraMemoryFiles))
			for p := range opts.extraMemoryFiles {
				if p == "SOUL.md" {
					continue
				}
				paths = append(paths, p)
			}
			sort.Strings(paths)
			for _, p := range paths {
				mf := bots.MemoryFile{
					BotID:     botID,
					Path:      p,
					AccountID: accountID,
					Content:   opts.extraMemoryFiles[p],
					Rev:       1,
					UpdatedAt: now,
				}
				if err := s.memoryFiles.Put(txCtx, mf); err != nil {
					return CreatedBot{}, fmt.Errorf("roster/create: persist memory file %q: %w", p, err)
				}
			}
		}
	}

	for _, rb := range routineBundles {
		if err := s.routines.Put(txCtx, rb.Routine); err != nil {
			return CreatedBot{}, fmt.Errorf("roster/create: persist routine %q: %w", rb.Routine.Name, err)
		}
		for _, tr := range rb.Triggers {
			if err := s.triggers.Put(txCtx, tr); err != nil {
				return CreatedBot{}, fmt.Errorf("roster/create: persist trigger for routine %q: %w", rb.Routine.Name, err)
			}
		}
	}

	if opts.extraTxFn != nil {
		if err := opts.extraTxFn(txCtx, botID); err != nil {
			return CreatedBot{}, err
		}
	}

	return CreatedBot{
		Bot:      botRow,
		Grants:   grantRows,
		Routines: routineBundles,
		SoulFile: soulFile,
	}, nil
}

// ExportBotOptions configures ExportBot behavior.
type ExportBotOptions struct {
	// BrowserRouting optionally attaches portable non-secret browser routing overrides to the export.
	BrowserRouting *TemplateBrowserRouting
	// ExtraKnownSecrets lists additional secret values to guarantee scrubbing/absence from the export.
	ExtraKnownSecrets []string
	// RunID optionally tags telemetry logs.
	RunID string
}

// ExportResult holds both the structured BotTemplate and its verified YAML export bytes.
type ExportResult struct {
	BotID    string      `json:"bot_id"`
	Template BotTemplate `json:"template"`
	YAML     []byte      `json:"yaml"`
}

// ExportBot exports a tenant-owned bot into HUGO's portable YAML format, guaranteed
// to contain zero secrets, tokens, passwords, BYOK keys, or live connections (AC-2).
func (s *Service) ExportBot(ctx context.Context, botID string, opts ExportBotOptions) (ExportResult, error) {
	ctx, span := s.tracer.Start(ctx, "roster.create.export_bot")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return ExportResult{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return ExportResult{}, err
	}
	if s.bots == nil {
		return ExportResult{}, fmt.Errorf("%w: bot repository is not configured", ports.ErrProviderUnavailable)
	}
	id := strings.TrimSpace(botID)
	if id == "" {
		return ExportResult{}, ports.ErrNotFound
	}

	botRow, err := s.bots.Get(ctx, id)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "not_found")
		s.logOutcome(ctx, accountID, id, opts.RunID, "export_bot", "not_found")
		return ExportResult{}, err
	}
	if botRow.AccountID != "" && botRow.AccountID != accountID {
		// Cross-tenant isolation: never leak existence (404).
		s.logOutcome(ctx, accountID, id, opts.RunID, "export_bot", "not_found")
		return ExportResult{}, ports.ErrNotFound
	}

	allKnown := append(slices.Clone(s.knownSecrets), opts.ExtraKnownSecrets...)
	allKnown = normalizeKnownSecrets(allKnown)

	tpl := BotTemplate{
		SchemaVersion: 1,
		Name:          scrubForExport(strings.TrimSpace(botRow.Name), allKnown),
		Instructions:  scrubForExport(strings.TrimSpace(botRow.Instructions), allKnown),
		ApprovalMode:  normalizeExportApprovalMode(botRow.ApprovalMode),
	}
	if tpl.Name == "" {
		tpl.Name = "Exported Bot"
	}
	if tpl.Instructions == "" {
		tpl.Instructions = "Follow the user's instructions and ask before taking external actions."
	}
	if botRow.Avatar != nil {
		if av := sanitizeExportAvatar(*botRow.Avatar, allKnown); av != "" {
			tpl.Avatar = av
		}
	}
	memOn := botRow.MemoryOn
	tpl.MemoryOn = &memOn

	// Models: decode only engine, model, effort (never BYOK keys or endpoints).
	if len(botRow.Models) > 0 {
		var roles registry.ModelRoles
		if jerr := json.Unmarshal(botRow.Models, &roles); jerr == nil {
			tpl.Models = sanitizeExportModels(templateModelsFromRegistry(roles), allKnown)
		}
	}

	// Computer: export only portable provider, size, placement (NEVER computer_id, provider_ref, device_id, box_url).
	comp := &TemplateComputer{
		Placement: normalizeExportPlacement(botRow.Placement),
	}
	if s.computers != nil && botRow.ComputerID != nil && strings.TrimSpace(*botRow.ComputerID) != "" {
		if cRow, cerr := s.computers.Get(ctx, strings.TrimSpace(*botRow.ComputerID)); cerr == nil {
			if cRow.AccountID == "" || cRow.AccountID == accountID {
				if isValidComputerProvider(cRow.Provider) {
					comp.Provider = strings.ToLower(strings.TrimSpace(cRow.Provider))
				}
				if isValidComputerSize(cRow.Size) {
					comp.Size = strings.ToLower(strings.TrimSpace(cRow.Size))
				}
			}
		}
	}
	tpl.Computer = comp

	if opts.BrowserRouting != nil {
		br := cloneBrowserRouting(opts.BrowserRouting)
		if err := validateTemplateBrowserRouting(br, allKnown); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "invalid_browser_routing")
			return ExportResult{}, err
		}
		tpl.BrowserRouting = br
	}

	// Grants: export strictly symbolic names for the 5 allowed grant kinds only.
	if s.grants != nil {
		grantRows, gerr := listAllPages(ctx, s.grants, map[string]string{"bot_id": botRow.ID})
		if gerr != nil {
			span.RecordError(gerr)
			span.SetStatus(codes.Error, "list_grants_failed")
			return ExportResult{}, fmt.Errorf("roster/create: list bot grants: %w", gerr)
		}
		grants := extractExportGrants(grantRows, botRow.ID, allKnown)
		if !grants.IsEmpty() {
			tpl.Grants = grants
		}
	}

	// Routines & triggers: export scrubbed instructions and non-secret trigger specs ONLY.
	if s.routines != nil {
		routineRows, rerr := listAllPages(ctx, s.routines, map[string]string{"bot_id": botRow.ID})
		if rerr != nil {
			span.RecordError(rerr)
			span.SetStatus(codes.Error, "list_routines_failed")
			return ExportResult{}, fmt.Errorf("roster/create: list routines: %w", rerr)
		}
		sort.Slice(routineRows, func(i, j int) bool {
			if routineRows[i].Name != routineRows[j].Name {
				return routineRows[i].Name < routineRows[j].Name
			}
			return routineRows[i].ID < routineRows[j].ID
		})
		for _, rr := range routineRows {
			if rr.BotID != botRow.ID {
				continue
			}
			var triggers []storeroutines.RoutineTrigger
			if s.triggers != nil {
				triggers, err = listAllPages(ctx, s.triggers, map[string]string{"routine_id": rr.ID})
				if err != nil {
					span.RecordError(err)
					span.SetStatus(codes.Error, "list_triggers_failed")
					return ExportResult{}, fmt.Errorf("roster/create: list routine triggers: %w", err)
				}
			}
			tr, ok := buildExportRoutine(rr, triggers, allKnown)
			if ok {
				tpl.Routines = append(tpl.Routines, tr)
			}
		}
	}

	yamlBytes, err := MarshalTemplate(tpl, allKnown...)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "marshal_failed")
		s.logOutcome(ctx, accountID, botRow.ID, opts.RunID, "export_bot", "marshal_failed")
		return ExportResult{}, err
	}

	span.SetStatus(codes.Ok, "exported")
	s.logOutcome(ctx, accountID, botRow.ID, opts.RunID, "export_bot", "exported")
	return ExportResult{
		BotID:    botRow.ID,
		Template: tpl,
		YAML:     yamlBytes,
	}, nil
}

// --- Validation, Sanitization, and Secret-Scrubbing Helpers ---

func validateTemplateModels(m *TemplateModels, known []string) error {
	for role, ref := range map[string]*TemplateModelRef{
		"main":     m.Main,
		"computer": m.Computer,
		"approval": m.Approval,
		"upkeep":   m.Upkeep,
	} {
		if ref == nil {
			continue
		}
		if err := validateModelRef(role, ref, known); err != nil {
			return err
		}
	}
	return nil
}

func validateModelRef(role string, ref *TemplateModelRef, known []string) error {
	if ref == nil {
		return nil
	}
	ref.Engine = strings.TrimSpace(ref.Engine)
	ref.Model = strings.TrimSpace(ref.Model)
	ref.Effort = strings.ToLower(strings.TrimSpace(ref.Effort))
	if ref.Model == "" {
		return fmt.Errorf("%w: models.%s model is required", ErrInvalidTemplate, role)
	}
	if ref.Engine == "" {
		ref.Engine = DefaultModelEngine
	}
	if reEnvPlaceholder.MatchString(ref.Engine) || reEnvPlaceholder.MatchString(ref.Model) || reEnvPlaceholder.MatchString(ref.Effort) {
		return fmt.Errorf("%w: models.%s must not contain ${VAR} placeholder", ErrInvalidTemplate, role)
	}
	for _, v := range []string{ref.Engine, ref.Model, ref.Effort} {
		if bad, reason := containsSecretMaterial(v, known); bad {
			return fmt.Errorf("%w: models.%s contains %s", ErrSecretInTemplate, role, reason)
		}
		if strings.Contains(v, "://") {
			return fmt.Errorf("%w: models.%s must not contain a connection URL", ErrSecretInTemplate, role)
		}
	}
	switch ref.Effort {
	case "", "low", "medium", "high":
	default:
		return fmt.Errorf("%w: models.%s invalid effort %q (allowed: low, medium, high)", ErrInvalidTemplate, role, ref.Effort)
	}
	return nil
}

func validateTemplateComputer(c *TemplateComputer, known []string) error {
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	c.Size = strings.ToLower(strings.TrimSpace(c.Size))
	c.Placement = strings.ToLower(strings.TrimSpace(c.Placement))

	for _, v := range []string{c.Provider, c.Size, c.Placement} {
		if reEnvPlaceholder.MatchString(v) {
			return fmt.Errorf("%w: computer must not contain ${VAR} placeholder", ErrInvalidTemplate)
		}
		if bad, reason := containsSecretMaterial(v, known); bad {
			return fmt.Errorf("%w: computer contains %s", ErrSecretInTemplate, reason)
		}
	}
	if c.Provider != "" && !isValidComputerProvider(c.Provider) {
		return fmt.Errorf("%w: unsupported computer provider %q (allowed: docker, fly, e2b, host)", ErrInvalidTemplate, c.Provider)
	}
	if c.Size != "" && !isValidComputerSize(c.Size) {
		return fmt.Errorf("%w: unsupported computer size %q (allowed: small, standard, large)", ErrInvalidTemplate, c.Size)
	}
	if c.Placement != "" && !isValidPlacement(c.Placement) {
		return fmt.Errorf("%w: unsupported computer placement %q (allowed: host, companion, host_with_failover)", ErrInvalidTemplate, c.Placement)
	}
	return nil
}

func validateTemplateBrowserRouting(br *TemplateBrowserRouting, known []string) error {
	br.Mode = strings.ToLower(strings.TrimSpace(br.Mode))
	br.OfflineFallback = strings.ToLower(strings.TrimSpace(br.OfflineFallback))
	br.ScreenshotMode = strings.ToLower(strings.TrimSpace(br.ScreenshotMode))

	if br.Mode != "" && !isValidBrowserRoutingMode(br.Mode) {
		return fmt.Errorf("%w: unsupported browser_routing.mode %q", ErrInvalidTemplate, br.Mode)
	}
	if br.OfflineFallback != "" && !isValidOfflineFallback(br.OfflineFallback) {
		return fmt.Errorf("%w: unsupported browser_routing.offline_fallback %q", ErrInvalidTemplate, br.OfflineFallback)
	}
	if br.ScreenshotMode != "" && !isValidScreenshotMode(br.ScreenshotMode) {
		return fmt.Errorf("%w: unsupported browser_routing.screenshot_mode %q", ErrInvalidTemplate, br.ScreenshotMode)
	}
	for i, bk := range br.BackendOrder {
		norm := strings.ToLower(strings.TrimSpace(bk))
		if !ports.BrowserBackendKind(norm).Valid() {
			return fmt.Errorf("%w: browser_routing.backend_order[%d] invalid backend %q", ErrInvalidTemplate, i, bk)
		}
		br.BackendOrder[i] = norm
	}
	for i := range br.Rules {
		r := &br.Rules[i]
		r.Pattern = strings.TrimSpace(r.Pattern)
		r.Mode = strings.ToLower(strings.TrimSpace(r.Mode))
		r.OfflineFallback = strings.ToLower(strings.TrimSpace(r.OfflineFallback))
		if r.Pattern == "" {
			return fmt.Errorf("%w: browser_routing.rules[%d] pattern is required", ErrInvalidTemplate, i)
		}
		if reEnvPlaceholder.MatchString(r.Pattern) {
			return fmt.Errorf("%w: browser_routing.rules[%d] must not contain ${VAR} placeholder", ErrInvalidTemplate, i)
		}
		if bad, reason := containsSecretMaterial(r.Pattern, known); bad {
			return fmt.Errorf("%w: browser_routing.rules[%d] pattern contains %s", ErrSecretInTemplate, i, reason)
		}
		if r.Mode != "" && !isValidBrowserRoutingMode(r.Mode) {
			return fmt.Errorf("%w: browser_routing.rules[%d] unsupported mode %q", ErrInvalidTemplate, i, r.Mode)
		}
		if r.OfflineFallback != "" && !isValidOfflineFallback(r.OfflineFallback) {
			return fmt.Errorf("%w: browser_routing.rules[%d] unsupported offline_fallback %q", ErrInvalidTemplate, i, r.OfflineFallback)
		}
		for j, bk := range r.BackendOrder {
			norm := strings.ToLower(strings.TrimSpace(bk))
			if !ports.BrowserBackendKind(norm).Valid() {
				return fmt.Errorf("%w: browser_routing.rules[%d].backend_order[%d] invalid backend %q", ErrInvalidTemplate, i, j, bk)
			}
			r.BackendOrder[j] = norm
		}
	}
	return nil
}

func validateTemplateGrants(g *TemplateGrants, known []string) error {
	checkList := func(kind string, items []string) ([]string, error) {
		if len(items) == 0 {
			return nil, nil
		}
		seen := make(map[string]struct{}, len(items))
		out := make([]string, 0, len(items))
		for i, raw := range items {
			s := strings.TrimSpace(raw)
			if s == "" {
				return nil, fmt.Errorf("%w: grants.%s[%d] must not be empty", ErrInvalidTemplate, kind, i)
			}
			if reEnvPlaceholder.MatchString(s) {
				return nil, fmt.Errorf("%w: grants.%s[%d] must not contain ${VAR} placeholder", ErrInvalidTemplate, kind, i)
			}
			if bad, reason := containsSecretMaterial(s, known); bad {
				return nil, fmt.Errorf("%w: grants.%s[%d] contains %s", ErrSecretInTemplate, kind, i, reason)
			}
			if !isSymbolicGrantRef(s) {
				return nil, fmt.Errorf("%w: grants.%s[%d] (%q) must be a symbolic name (no URLs, connections, or secrets)", ErrSecretInTemplate, kind, i, s)
			}
			if _, dup := seen[s]; dup {
				continue
			}
			seen[s] = struct{}{}
			out = append(out, s)
		}
		return out, nil
	}

	var err error
	if g.MCP, err = checkList("mcp", g.MCP); err != nil {
		return err
	}
	if g.Skills, err = checkList("skills", g.Skills); err != nil {
		return err
	}
	if g.Builtin, err = checkList("builtin", g.Builtin); err != nil {
		return err
	}
	if g.Delegate, err = checkList("delegate", g.Delegate); err != nil {
		return err
	}
	if g.Credentials, err = checkList("credentials", g.Credentials); err != nil {
		return err
	}
	return nil
}

func validateTemplateRoutine(r *TemplateRoutine, known []string) error {
	r.Name = strings.TrimSpace(r.Name)
	r.Instruction = strings.TrimSpace(r.Instruction)
	r.Retry = strings.ToLower(strings.TrimSpace(r.Retry))

	if r.Name == "" {
		return fmt.Errorf("%w: routine name is required", ErrInvalidTemplate)
	}
	if utf8.RuneCountInString(r.Name) > MaxBotNameRunes {
		return fmt.Errorf("%w: routine name exceeds %d characters", ErrInvalidTemplate, MaxBotNameRunes)
	}
	if r.Instruction == "" {
		return fmt.Errorf("%w: routine %q instruction is required", ErrInvalidTemplate, r.Name)
	}
	if reEnvPlaceholder.MatchString(r.Name) {
		return fmt.Errorf("%w: routine name must not contain ${VAR} placeholder", ErrInvalidTemplate)
	}
	if bad, reason := containsSecretMaterial(r.Name, known); bad {
		return fmt.Errorf("%w: routine name contains %s", ErrSecretInTemplate, reason)
	}
	if bad, reason := containsSecretMaterial(r.Instruction, known); bad {
		return fmt.Errorf("%w: routine %q instruction contains %s", ErrSecretInTemplate, r.Name, reason)
	}
	switch r.Retry {
	case "", "none", "safe":
	default:
		return fmt.Errorf("%w: routine %q invalid retry %q (allowed: none, safe)", ErrInvalidTemplate, r.Name, r.Retry)
	}
	if r.Model != nil {
		if err := validateModelRef("routine.model", r.Model, known); err != nil {
			return err
		}
	}
	if len(r.Triggers) == 0 {
		return fmt.Errorf("%w: routine %q requires at least one trigger", ErrInvalidTemplate, r.Name)
	}
	for i := range r.Triggers {
		if err := validateTemplateTrigger(r.Name, i, &r.Triggers[i], known); err != nil {
			return err
		}
	}
	return nil
}

func validateTemplateTrigger(routineName string, idx int, tr *TemplateTrigger, known []string) error {
	tr.Kind = strings.ToLower(strings.TrimSpace(tr.Kind))
	tr.Cron = strings.TrimSpace(tr.Cron)
	tr.Preset = strings.ToLower(strings.TrimSpace(tr.Preset))
	tr.TZ = strings.TrimSpace(tr.TZ)
	tr.Timezone = strings.TrimSpace(tr.Timezone)
	tr.At = strings.TrimSpace(tr.At)
	tr.RunAt = strings.TrimSpace(tr.RunAt)
	tr.Event = strings.TrimSpace(tr.Event)
	tr.Filter = strings.TrimSpace(tr.Filter)
	tr.URLPattern = strings.TrimSpace(tr.URLPattern)

	for _, v := range []string{tr.Kind, tr.Cron, tr.Preset, tr.TZ, tr.Timezone, tr.At, tr.RunAt, tr.Event, tr.Filter, tr.URLPattern} {
		if reEnvPlaceholder.MatchString(v) {
			return fmt.Errorf("%w: routine %q trigger[%d] must not contain ${VAR} placeholder", ErrInvalidTemplate, routineName, idx)
		}
		if bad, reason := containsSecretMaterial(v, known); bad {
			return fmt.Errorf("%w: routine %q trigger[%d] contains %s", ErrSecretInTemplate, routineName, idx, reason)
		}
	}

	kind := fire.TriggerKind(tr.Kind)
	if !kind.Valid() {
		return fmt.Errorf("%w: routine %q trigger[%d] unsupported kind %q", ErrInvalidTemplate, routineName, idx, tr.Kind)
	}

	switch kind {
	case fire.TriggerSchedule:
		payload, err := json.Marshal(cloud.ScheduleSpec{
			Cron:     tr.Cron,
			Preset:   tr.Preset,
			Hour:     tr.Hour,
			Minute:   tr.Minute,
			TZ:       tr.TZ,
			Timezone: tr.Timezone,
		})
		if err != nil {
			return fmt.Errorf("%w: routine %q trigger[%d]: %v", ErrInvalidTemplate, routineName, idx, err)
		}
		if _, err := cloud.ParseScheduleSpec(payload); err != nil {
			return fmt.Errorf("%w: routine %q trigger[%d]: %v", ErrInvalidTemplate, routineName, idx, err)
		}
	case fire.TriggerOnce:
		payload, err := json.Marshal(cloud.OnceSpec{
			At:       tr.At,
			RunAt:    tr.RunAt,
			TZ:       tr.TZ,
			Timezone: tr.Timezone,
		})
		if err != nil {
			return fmt.Errorf("%w: routine %q trigger[%d]: %v", ErrInvalidTemplate, routineName, idx, err)
		}
		if _, err := cloud.ParseOnceSpec(payload); err != nil {
			return fmt.Errorf("%w: routine %q trigger[%d]: %v", ErrInvalidTemplate, routineName, idx, err)
		}
	case fire.TriggerWatch:
		if tr.IntervalSec < 0 {
			return fmt.Errorf("%w: routine %q trigger[%d] interval_sec must be non-negative", ErrInvalidTemplate, routineName, idx)
		}
		if tr.IntervalSec > 0 && time.Duration(tr.IntervalSec)*time.Second < fire.MinWatchInterval {
			return fmt.Errorf("%w: routine %q trigger[%d] watch interval must be >= %s", ErrInvalidTemplate, routineName, idx, fire.MinWatchInterval)
		}
	}
	return nil
}

func buildGrantRows(accountID, botID string, g *TemplateGrants, nextID func() string) []bots.BotGrant {
	if g == nil {
		return nil
	}
	type pair struct {
		kind string
		refs []string
	}
	groups := []pair{
		{kind: "builtin", refs: g.Builtin},
		{kind: "credential", refs: g.Credentials},
		{kind: "delegate", refs: g.Delegate},
		{kind: "mcp", refs: g.MCP},
		{kind: "skill", refs: g.Skills},
	}
	var out []bots.BotGrant
	for _, grp := range groups {
		sorted := slices.Clone(grp.refs)
		sort.Strings(sorted)
		seen := make(map[string]struct{}, len(sorted))
		for _, ref := range sorted {
			r := strings.TrimSpace(ref)
			if r == "" {
				continue
			}
			if _, dup := seen[r]; dup {
				continue
			}
			seen[r] = struct{}{}
			out = append(out, bots.BotGrant{
				ID:        nextID(),
				AccountID: accountID,
				BotID:     botID,
				Kind:      grp.kind,
				Ref:       r,
			})
		}
	}
	return out
}

func buildRoutineRows(
	accountID string,
	botID string,
	specs []TemplateRoutine,
	defaultTZ string,
	startPaused bool,
	nextID func() string,
) ([]CreatedRoutine, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	out := make([]CreatedRoutine, 0, len(specs))
	for _, r := range specs {
		routineID := nextID()
		enabled := true
		if r.Enabled != nil {
			enabled = *r.Enabled
		}
		if startPaused {
			enabled = false
		}
		remember := false
		if r.RememberItems != nil {
			remember = *r.RememberItems
		}
		retry := r.Retry
		if retry == "" {
			retry = "none"
		}
		var modelJSON storeroutines.JSONB
		if r.Model != nil && strings.TrimSpace(r.Model.Model) != "" {
			raw, err := json.Marshal(r.Model.ToRegistryModelRef())
			if err != nil {
				return nil, fmt.Errorf("roster/create: marshal routine model: %w", err)
			}
			modelJSON = storeroutines.JSONB(raw)
		}

		row := storeroutines.Routine{
			ID:            routineID,
			AccountID:     accountID,
			BotID:         botID,
			Name:          r.Name,
			Instruction:   r.Instruction,
			Model:         modelJSON,
			Enabled:       enabled,
			RememberItems: remember,
			Retry:         retry,
			Version:       1,
		}

		trRows := make([]storeroutines.RoutineTrigger, 0, len(r.Triggers))
		for _, tr := range r.Triggers {
			specJSON, err := encodeTriggerSpec(tr, defaultTZ)
			if err != nil {
				return nil, err
			}
			trRows = append(trRows, storeroutines.RoutineTrigger{
				ID:        nextID(),
				AccountID: accountID,
				RoutineID: routineID,
				Kind:      tr.Kind,
				Spec:      storeroutines.JSONB(specJSON),
			})
		}
		out = append(out, CreatedRoutine{
			Routine:  row,
			Triggers: trRows,
		})
	}
	return out, nil
}

func encodeTriggerSpec(tr TemplateTrigger, defaultTZ string) ([]byte, error) {
	tz := tr.TZ
	if tz == "" {
		tz = tr.Timezone
	}
	switch fire.TriggerKind(tr.Kind) {
	case fire.TriggerSchedule:
		if tz == "" {
			tz = defaultTZ
		}
		return json.Marshal(cloud.ScheduleSpec{
			Cron:   tr.Cron,
			Preset: tr.Preset,
			Hour:   tr.Hour,
			Minute: tr.Minute,
			TZ:     tz,
		})
	case fire.TriggerOnce:
		at := tr.At
		if at == "" {
			at = tr.RunAt
		}
		return json.Marshal(cloud.OnceSpec{
			At: at,
			TZ: tz,
		})
	default:
		spec := map[string]any{}
		if tr.Event != "" {
			spec["event"] = tr.Event
		}
		if tr.Filter != "" {
			spec["filter"] = tr.Filter
		}
		if tr.IntervalSec > 0 {
			spec["interval_sec"] = tr.IntervalSec
		}
		if tr.URLPattern != "" {
			spec["url_pattern"] = tr.URLPattern
		}
		return json.Marshal(spec)
	}
}

func extractExportGrants(rows []bots.BotGrant, botID string, known []string) *TemplateGrants {
	g := &TemplateGrants{}
	for _, row := range rows {
		if row.BotID != botID {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(row.Kind))
		ref := sanitizeExportGrantRef(row.Ref, known)
		if ref == "" {
			continue
		}
		switch kind {
		case "mcp":
			g.MCP = append(g.MCP, ref)
		case "skill", "skills":
			g.Skills = append(g.Skills, ref)
		case "builtin":
			g.Builtin = append(g.Builtin, ref)
		case "delegate":
			g.Delegate = append(g.Delegate, ref)
		case "credential", "credentials":
			g.Credentials = append(g.Credentials, ref)
		default:
			// Never export unknown, connection, oauth, token, or secret grant kinds.
		}
	}
	g.MCP = dedupSorted(g.MCP)
	g.Skills = dedupSorted(g.Skills)
	g.Builtin = dedupSorted(g.Builtin)
	g.Delegate = dedupSorted(g.Delegate)
	g.Credentials = dedupSorted(g.Credentials)
	return g
}

func sanitizeExportGrantRef(raw string, known []string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip anything that looks like a URL, connection string, secret assignment, or secret value.
	if strings.Contains(s, "://") || strings.ContainsAny(s, " \t\r\n=?;") {
		return ""
	}
	if reEnvPlaceholder.MatchString(s) {
		return ""
	}
	if bad, _ := containsSecretMaterial(s, known); bad {
		return ""
	}
	if !isSymbolicGrantRef(s) {
		return ""
	}
	return s
}

func buildExportRoutine(rr storeroutines.Routine, triggers []storeroutines.RoutineTrigger, known []string) (TemplateRoutine, bool) {
	name := scrubForExport(strings.TrimSpace(rr.Name), known)
	instr := scrubForExport(strings.TrimSpace(rr.Instruction), known)
	if name == "" || instr == "" {
		return TemplateRoutine{}, false
	}

	sort.Slice(triggers, func(i, j int) bool {
		if triggers[i].Kind != triggers[j].Kind {
			return triggers[i].Kind < triggers[j].Kind
		}
		return triggers[i].ID < triggers[j].ID
	})

	outTriggers := make([]TemplateTrigger, 0, len(triggers))
	for _, tr := range triggers {
		if tr.RoutineID != rr.ID {
			continue
		}
		if etr, ok := sanitizeExportTrigger(tr, known); ok {
			outTriggers = append(outTriggers, etr)
		}
	}
	if len(outTriggers) == 0 {
		outTriggers = []TemplateTrigger{{Kind: string(fire.TriggerManual)}}
	}

	enabled := rr.Enabled
	remember := rr.RememberItems
	retry := strings.ToLower(strings.TrimSpace(rr.Retry))
	if retry != "safe" && retry != "none" {
		retry = ""
	}

	var modelRef *TemplateModelRef
	if len(rr.Model) > 0 {
		var mr registry.ModelRef
		if err := json.Unmarshal(rr.Model, &mr); err == nil && strings.TrimSpace(mr.Model) != "" {
			cand := &TemplateModelRef{
				Engine: defaultIfEmpty(mr.Engine, DefaultModelEngine),
				Model:  strings.TrimSpace(mr.Model),
				Effort: strings.TrimSpace(mr.Effort),
			}
			if validateModelRef("routine.model", cand, known) == nil {
				modelRef = cand
			}
		}
	}

	out := TemplateRoutine{
		Name:          name,
		Instruction:   instr,
		Triggers:      outTriggers,
		Model:         modelRef,
		Enabled:       &enabled,
		RememberItems: &remember,
		Retry:         retry,
	}
	return out, true
}

func sanitizeExportTrigger(tr storeroutines.RoutineTrigger, known []string) (TemplateTrigger, bool) {
	kind := fire.TriggerKind(strings.ToLower(strings.TrimSpace(tr.Kind)))
	if !kind.Valid() {
		return TemplateTrigger{}, false
	}

	switch kind {
	case fire.TriggerSchedule:
		var spec cloud.ScheduleSpec
		if err := json.Unmarshal(tr.Spec, &spec); err != nil {
			return TemplateTrigger{}, false
		}
		tz := strings.TrimSpace(spec.TZ)
		if tz == "" {
			tz = strings.TrimSpace(spec.Timezone)
		}
		out := TemplateTrigger{
			Kind:   string(fire.TriggerSchedule),
			Cron:   strings.TrimSpace(spec.Cron),
			Preset: strings.ToLower(strings.TrimSpace(spec.Preset)),
			Hour:   cloneIntPtr(spec.Hour),
			Minute: cloneIntPtr(spec.Minute),
			TZ:     tz,
		}
		if err := validateTemplateTrigger("export", 0, &out, known); err != nil {
			return TemplateTrigger{}, false
		}
		return out, true

	case fire.TriggerOnce:
		var spec cloud.OnceSpec
		if err := json.Unmarshal(tr.Spec, &spec); err != nil {
			return TemplateTrigger{}, false
		}
		at := strings.TrimSpace(spec.At)
		if at == "" {
			at = strings.TrimSpace(spec.RunAt)
		}
		tz := strings.TrimSpace(spec.TZ)
		if tz == "" {
			tz = strings.TrimSpace(spec.Timezone)
		}
		out := TemplateTrigger{
			Kind: string(fire.TriggerOnce),
			At:   at,
			TZ:   tz,
		}
		if err := validateTemplateTrigger("export", 0, &out, known); err != nil {
			return TemplateTrigger{}, false
		}
		return out, true

	case fire.TriggerManual:
		return TemplateTrigger{Kind: string(fire.TriggerManual)}, true

	case fire.TriggerWebhook:
		// Never export webhook_url, secret_hash, signing_secret, or auth headers (AC-2).
		return TemplateTrigger{Kind: string(fire.TriggerWebhook)}, true

	case fire.TriggerEmail:
		// Never export inbound mailbox secrets, tokens, or auth headers; keep only non-secret filter.
		var raw map[string]any
		_ = json.Unmarshal(tr.Spec, &raw)
		out := TemplateTrigger{Kind: string(fire.TriggerEmail)}
		if f, ok := raw["filter"].(string); ok {
			out.Filter = scrubForExport(strings.TrimSpace(f), known)
		}
		return out, true

	case fire.TriggerAppEvent:
		var raw map[string]any
		_ = json.Unmarshal(tr.Spec, &raw)
		out := TemplateTrigger{Kind: string(fire.TriggerAppEvent)}
		if ev, ok := raw["event"].(string); ok {
			out.Event = scrubForExport(strings.TrimSpace(ev), known)
		}
		if f, ok := raw["filter"].(string); ok {
			out.Filter = scrubForExport(strings.TrimSpace(f), known)
		}
		return out, true

	case fire.TriggerWatch:
		var raw map[string]any
		_ = json.Unmarshal(tr.Spec, &raw)
		out := TemplateTrigger{Kind: string(fire.TriggerWatch)}
		if iv, ok := raw["interval_sec"].(float64); ok && int(iv) >= int(fire.MinWatchInterval.Seconds()) {
			out.IntervalSec = int(iv)
		}
		if f, ok := raw["filter"].(string); ok {
			out.Filter = scrubForExport(strings.TrimSpace(f), known)
		}
		return out, true

	case fire.TriggerPage:
		var raw map[string]any
		_ = json.Unmarshal(tr.Spec, &raw)
		out := TemplateTrigger{Kind: string(fire.TriggerPage)}
		if pat, ok := raw["url_pattern"].(string); ok {
			out.URLPattern = sanitizeURLPatternForExport(pat, known)
		}
		return out, true

	default:
		return TemplateTrigger{}, false
	}
}

func sanitizeURLPatternForExport(raw string, known []string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return scrubForExport(s, known)
	}
	if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return scrubForExport(u.String(), known)
}

func sanitizeExportAvatar(raw string, known []string) string {
	s := strings.TrimSpace(raw)
	if s == "" || reEnvPlaceholder.MatchString(s) {
		return ""
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return ""
		}
		u.User = nil
		u.RawQuery = ""
		u.Fragment = ""
		s = u.String()
	}
	if bad, _ := containsSecretMaterial(s, known); bad {
		return ""
	}
	return s
}

func sanitizeExportModels(m *TemplateModels, known []string) *TemplateModels {
	if m == nil {
		return nil
	}
	cleanRef := func(ref *TemplateModelRef) *TemplateModelRef {
		if ref == nil {
			return nil
		}
		cp := *ref
		if err := validateModelRef("export", &cp, known); err != nil {
			return nil
		}
		return &cp
	}
	out := &TemplateModels{
		Main:     cleanRef(m.Main),
		Computer: cleanRef(m.Computer),
		Approval: cleanRef(m.Approval),
		Upkeep:   cleanRef(m.Upkeep),
	}
	if out.Main == nil && out.Computer == nil && out.Approval == nil && out.Upkeep == nil {
		return nil
	}
	return out
}

func normalizeExportApprovalMode(raw string) string {
	m := strings.ToLower(strings.TrimSpace(raw))
	if isValidApprovalMode(m) {
		return m
	}
	return DefaultApprovalMode
}

func normalizeExportPlacement(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	if isValidPlacement(p) {
		return p
	}
	return DefaultPlacement
}

// scrubForExport removes all known secrets, tokens, auth headers, DSNs/connection URIs,
// URL credentials/secret query params, and inline key=value secret assignments so an
// exported YAML document never leaks sensitive or connection data (AC-2).
func scrubForExport(s string, knownSecrets []string) string {
	if s == "" {
		return s
	}
	out := s
	for _, sec := range knownSecrets {
		if sec == "" {
			continue
		}
		out = strings.ReplaceAll(out, sec, telemetry.RedactedPlaceholder)
		if esc := url.QueryEscape(sec); esc != "" && esc != sec {
			out = strings.ReplaceAll(out, esc, telemetry.RedactedPlaceholder)
		}
		if b64 := base64.StdEncoding.EncodeToString([]byte(sec)); b64 != "" {
			out = strings.ReplaceAll(out, b64, telemetry.RedactedPlaceholder)
		}
		if rawB64 := base64.RawStdEncoding.EncodeToString([]byte(sec)); rawB64 != "" && rawB64 != sec {
			out = strings.ReplaceAll(out, rawB64, telemetry.RedactedPlaceholder)
		}
		if jb, err := json.Marshal(sec); err == nil && len(jb) >= 2 {
			jEsc := string(jb[1 : len(jb)-1])
			if jEsc != "" && jEsc != sec {
				out = strings.ReplaceAll(out, jEsc, telemetry.RedactedPlaceholder)
			}
		}
	}

	out = rePEMBlock.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = rePEMHeader.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reConnectionURI.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reURLWithUserinfo.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reHTTPURL.ReplaceAllStringFunc(out, func(match string) string {
		if reSecretQueryParam.MatchString(match) {
			u, err := url.Parse(match)
			if err != nil {
				return telemetry.RedactedPlaceholder
			}
			u.User = nil
			u.RawQuery = ""
			u.Fragment = ""
			return u.String()
		}
		return match
	})
	out = reSecretHeader.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reAuthScheme.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reJWT.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reProviderSecret.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reSecretAssign.ReplaceAllString(out, "${1}"+telemetry.RedactedPlaceholder)
	out = telemetry.ScrubString(out, false)
	// Strip any residual "Bearer [REDACTED]" / "Basic [REDACTED]" header fragments cleanly.
	out = strings.ReplaceAll(out, "Bearer "+telemetry.RedactedPlaceholder, telemetry.RedactedPlaceholder)
	out = strings.ReplaceAll(out, "Basic "+telemetry.RedactedPlaceholder, telemetry.RedactedPlaceholder)
	return out
}

// scrubSecretMaterial scrubs secrets for cards, logs, and non-export prompts.
func scrubSecretMaterial(s string, knownSecrets []string) string {
	return scrubForExport(s, knownSecrets)
}

// containsSecretMaterial reports whether s contains any known secret, provider token,
// auth header, PEM private key, JWT, connection URI/DSN, URL credentials, secret query
// parameter, or inline key=value secret assignment.
func containsSecretMaterial(s string, knownSecrets []string) (bool, string) {
	if s == "" {
		return false, ""
	}
	for _, sec := range knownSecrets {
		if sec == "" {
			continue
		}
		if strings.Contains(s, sec) {
			return true, "known runtime secret"
		}
		if esc := url.QueryEscape(sec); esc != "" && strings.Contains(s, esc) {
			return true, "url-encoded runtime secret"
		}
		if b64 := base64.StdEncoding.EncodeToString([]byte(sec)); b64 != "" && strings.Contains(s, b64) {
			return true, "base64-encoded runtime secret"
		}
		if jb, err := json.Marshal(sec); err == nil && len(jb) >= 2 {
			jEsc := string(jb[1 : len(jb)-1])
			if jEsc != "" && strings.Contains(s, jEsc) {
				return true, "json-escaped runtime secret"
			}
		}
	}
	if rePEMHeader.MatchString(s) {
		return true, "PEM private key"
	}
	if reConnectionURI.MatchString(s) {
		return true, "connection URI / DSN"
	}
	if reURLWithUserinfo.MatchString(s) {
		return true, "URL with embedded credentials"
	}
	for _, match := range reHTTPURL.FindAllString(s, -1) {
		if reSecretQueryParam.MatchString(match) {
			return true, "URL with secret query parameter"
		}
	}
	if reJWT.MatchString(s) {
		return true, "JWT token"
	}
	if reProviderSecret.MatchString(s) {
		return true, "provider API key or token"
	}
	for _, m := range reAuthScheme.FindAllStringSubmatch(s, -1) {
		if len(m) >= 3 && !isRedactedToken(m[2]) {
			return true, "authorization token"
		}
	}
	for _, m := range reSecretHeader.FindAllStringSubmatch(s, -1) {
		val := firstNonEmpty(m[3:]...)
		if !isRedactedToken(val) {
			return true, "secret HTTP header"
		}
	}
	for _, m := range reSecretAssign.FindAllStringSubmatch(s, -1) {
		val := firstNonEmpty(m[4:]...)
		if !isRedactedToken(val) {
			return true, "secret or credential assignment"
		}
	}
	return false, ""
}

func isRedactedToken(raw string) bool {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'`)
	return s == "" || s == telemetry.RedactedPlaceholder
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func findForbiddenYAMLKey(node *yaml.Node) string {
	if node == nil {
		return ""
	}
	switch node.Kind {
	case yaml.DocumentNode:
		for _, child := range node.Content {
			if k := findForbiddenYAMLKey(child); k != "" {
				return k
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			kNode := node.Content[i]
			vNode := node.Content[i+1]
			if isForbiddenKey(kNode.Value) {
				return kNode.Value
			}
			if k := findForbiddenYAMLKey(vNode); k != "" {
				return k
			}
		}
	case yaml.SequenceNode:
		for _, child := range node.Content {
			if k := findForbiddenYAMLKey(child); k != "" {
				return k
			}
		}
	case yaml.AliasNode:
		return findForbiddenYAMLKey(node.Alias)
	}
	return ""
}

func isForbiddenKey(raw string) bool {
	k := strings.ToLower(strings.TrimSpace(raw))
	k = strings.ReplaceAll(k, "-", "_")
	k = strings.ReplaceAll(k, " ", "_")
	if _, bad := forbiddenExportKeys[k]; bad {
		return true
	}
	for _, sfx := range []string{"_secret", "_token", "_password", "_passwd", "_api_key", "_apikey", "_private_key", "_dsn", "_connection", "_cookie"} {
		if strings.HasSuffix(k, sfx) {
			return true
		}
	}
	return false
}

func isSymbolicGrantRef(s string) bool {
	if s == "" || strings.Contains(s, "://") || strings.Contains(s, "..") {
		return false
	}
	return reSymbolicRef.MatchString(s)
}

func isValidApprovalMode(m string) bool {
	switch m {
	case "ask", "auto", "full":
		return true
	default:
		return false
	}
}

func isValidPlacement(p string) bool {
	switch p {
	case "host", "companion", "host_with_failover":
		return true
	default:
		return false
	}
}

func isValidComputerProvider(p string) bool {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "docker", "fly", "e2b", "host":
		return true
	default:
		return false
	}
}

func isValidComputerSize(sz string) bool {
	switch ports.ComputerSize(strings.ToLower(strings.TrimSpace(sz))) {
	case ports.ComputerSizeSmall, ports.ComputerSizeStandard, ports.ComputerSizeLarge:
		return true
	default:
		return false
	}
}

func isValidBrowserRoutingMode(m string) bool {
	switch m {
	case "auto", "cloud_stateless", "local_only", "cloud_stealth":
		return true
	default:
		return false
	}
}

func isValidOfflineFallback(f string) bool {
	switch f {
	case "queue_and_notify", "fail_host_offline", "fallback_cloud_stealth":
		return true
	default:
		return false
	}
}

func isValidScreenshotMode(m string) bool {
	switch m {
	case "on_demand", "every_step", "disabled":
		return true
	default:
		return false
	}
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func normalizeKnownSecrets(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		if raw == "" {
			continue
		}
		if _, dup := seen[raw]; dup {
			continue
		}
		seen[raw] = struct{}{}
		out = append(out, raw)
	}
	// Longest secrets first so substrings never partially shadow longer secrets during scrubbing.
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func canonicalizeTemplate(tpl *BotTemplate) {
	if tpl.Grants != nil {
		tpl.Grants.MCP = dedupSorted(tpl.Grants.MCP)
		tpl.Grants.Skills = dedupSorted(tpl.Grants.Skills)
		tpl.Grants.Builtin = dedupSorted(tpl.Grants.Builtin)
		tpl.Grants.Delegate = dedupSorted(tpl.Grants.Delegate)
		tpl.Grants.Credentials = dedupSorted(tpl.Grants.Credentials)
		if tpl.Grants.IsEmpty() {
			tpl.Grants = nil
		}
	}
}

func dedupSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, item := range in {
		s := strings.TrimSpace(item)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func readRegularBoundedFile(path string, maxBytes int64) ([]byte, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: file path is required", ports.ErrInvalidInput)
	}
	clean := filepath.Clean(trimmed)
	info, err := os.Lstat(clean)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: symlink %q is not allowed", ErrPathEscape, path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file", ErrPathEscape, path)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%w: file %q exceeds %d bytes", ErrInvalidTemplate, path, maxBytes)
	}
	f, err := os.Open(clean)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: file %q exceeds %d bytes", ErrInvalidTemplate, path, maxBytes)
	}
	return data, nil
}

func listAllPages[T any](ctx context.Context, repo ports.Repo[T], filter map[string]string) ([]T, error) {
	var all []T
	cursor := ""
	seenCursors := make(map[string]struct{})
	for {
		page, err := repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: maps.Clone(filter),
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" {
			break
		}
		if _, dup := seenCursors[page.NextCursor]; dup {
			break
		}
		seenCursors[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}
	return all, nil
}

// --- Service Runtime Helpers ---

func (s *Service) inTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if s.tx != nil {
		return s.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (s *Service) nowUTC() time.Time {
	if s.clock != nil {
		return s.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) nextULID() string {
	if s.idGen != nil {
		if id := strings.TrimSpace(s.idGen("id")); id != "" && len(id) <= 26 {
			return id
		}
	}
	return bots.NewULID(s.clock)
}

func (s *Service) nextPrefixedID(prefix string) string {
	if s.idGen != nil {
		if id := strings.TrimSpace(s.idGen(prefix)); id != "" {
			return id
		}
	}
	seq := s.idSeq.Add(1)
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	return fmt.Sprintf("%s_%d_%s", prefix, seq, hex.EncodeToString(rnd[:]))
}

func (s *Service) logOutcome(ctx context.Context, accountID, botID, runID, op, outcome string) {
	s.logger.InfoContext(ctx, EventRosCreate,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("op", op),
		slog.String("outcome", outcome),
	)
}

func (s *Service) publishConfigChanged(
	ctx context.Context,
	accountID, botID, runID string,
	objectType, objectID string,
	version, baseVersion int64,
	changedBy, op string,
) {
	if s.bus == nil {
		return
	}
	ev := gen.ConfigChangedEvent{
		ObjectType:  objectType,
		ID:          objectID,
		Version:     version,
		BaseVersion: baseVersion,
		ChangedBy:   strings.TrimSpace(changedBy),
		Operation:   op,
	}
	env := gen.EventEnvelope{
		Type:      ev.Type(),
		AccountID: accountID,
		At:        s.nowUTC(),
		BotID:     botID,
		RunID:     runID,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return
	}
	_ = s.bus.Publish(ctx, ev.Type(), payload)
}

func (s *Service) loadIdem(accountID, op, key string) (any, bool) {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	v, ok := s.idemMap[idemKey{accountID: accountID, op: op, key: key}]
	return v, ok
}

func (s *Service) storeIdem(accountID, op, key string, value any) {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	k := idemKey{accountID: accountID, op: op, key: key}
	if _, exists := s.idemMap[k]; !exists {
		if len(s.idemOrder) >= maxIdempotencyEntries {
			evict := s.idemOrder[0]
			s.idemOrder = s.idemOrder[1:]
			delete(s.idemMap, evict)
		}
		s.idemOrder = append(s.idemOrder, k)
	}
	s.idemMap[k] = value
}

func defaultIfEmpty(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return fallback
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneModelRef(m *TemplateModelRef) *TemplateModelRef {
	if m == nil {
		return nil
	}
	cp := *m
	return &cp
}

func cloneTemplateModels(m *TemplateModels) *TemplateModels {
	if m == nil {
		return nil
	}
	return &TemplateModels{
		Main:     cloneModelRef(m.Main),
		Computer: cloneModelRef(m.Computer),
		Approval: cloneModelRef(m.Approval),
		Upkeep:   cloneModelRef(m.Upkeep),
	}
}

func cloneTemplateComputer(c *TemplateComputer) *TemplateComputer {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

func cloneBrowserRouting(br *TemplateBrowserRouting) *TemplateBrowserRouting {
	if br == nil {
		return nil
	}
	cp := &TemplateBrowserRouting{
		Mode:            br.Mode,
		BackendOrder:    slices.Clone(br.BackendOrder),
		OfflineFallback: br.OfflineFallback,
		SnapshotFirst:   cloneBoolPtr(br.SnapshotFirst),
		ScreenshotMode:  br.ScreenshotMode,
	}
	if len(br.Rules) > 0 {
		cp.Rules = make([]TemplateBrowserRoutingRule, len(br.Rules))
		for i, r := range br.Rules {
			cp.Rules[i] = TemplateBrowserRoutingRule{
				Pattern:         r.Pattern,
				Mode:            r.Mode,
				BackendOrder:    slices.Clone(r.BackendOrder),
				OfflineFallback: r.OfflineFallback,
				Priority:        r.Priority,
			}
		}
	}
	return cp
}

func cloneTemplateGrants(g *TemplateGrants) *TemplateGrants {
	if g == nil {
		return nil
	}
	return &TemplateGrants{
		MCP:         slices.Clone(g.MCP),
		Skills:      slices.Clone(g.Skills),
		Builtin:     slices.Clone(g.Builtin),
		Delegate:    slices.Clone(g.Delegate),
		Credentials: slices.Clone(g.Credentials),
	}
}

func cloneTemplateRoutine(r TemplateRoutine) TemplateRoutine {
	cp := TemplateRoutine{
		Name:          r.Name,
		Instruction:   r.Instruction,
		Model:         cloneModelRef(r.Model),
		Enabled:       cloneBoolPtr(r.Enabled),
		RememberItems: cloneBoolPtr(r.RememberItems),
		Retry:         r.Retry,
	}
	if len(r.Triggers) > 0 {
		cp.Triggers = make([]TemplateTrigger, len(r.Triggers))
		for i, tr := range r.Triggers {
			cp.Triggers[i] = TemplateTrigger{
				Kind:        tr.Kind,
				Cron:        tr.Cron,
				Preset:      tr.Preset,
				Hour:        cloneIntPtr(tr.Hour),
				Minute:      cloneIntPtr(tr.Minute),
				TZ:          tr.TZ,
				Timezone:    tr.Timezone,
				At:          tr.At,
				RunAt:       tr.RunAt,
				Event:       tr.Event,
				Filter:      tr.Filter,
				IntervalSec: tr.IntervalSec,
				URLPattern:  tr.URLPattern,
			}
		}
	}
	return cp
}

func cloneBotTemplate(t BotTemplate) BotTemplate {
	cp := BotTemplate{
		SchemaVersion:  t.SchemaVersion,
		Name:           t.Name,
		Avatar:         t.Avatar,
		Instructions:   t.Instructions,
		Models:         cloneTemplateModels(t.Models),
		Computer:       cloneTemplateComputer(t.Computer),
		BrowserRouting: cloneBrowserRouting(t.BrowserRouting),
		ApprovalMode:   t.ApprovalMode,
		MemoryOn:       cloneBoolPtr(t.MemoryOn),
		Grants:         cloneTemplateGrants(t.Grants),
	}
	if len(t.Routines) > 0 {
		cp.Routines = make([]TemplateRoutine, len(t.Routines))
		for i, r := range t.Routines {
			cp.Routines[i] = cloneTemplateRoutine(r)
		}
	}
	return cp
}

func cloneCreatedBot(c CreatedBot) CreatedBot {
	cp := CreatedBot{
		Bot:    c.Bot,
		Grants: slices.Clone(c.Grants),
	}
	if c.Bot.Avatar != nil {
		av := *c.Bot.Avatar
		cp.Bot.Avatar = &av
	}
	if c.Bot.ComputerID != nil {
		cid := *c.Bot.ComputerID
		cp.Bot.ComputerID = &cid
	}
	if len(c.Bot.Models) > 0 {
		cp.Bot.Models = append(bots.JSON(nil), c.Bot.Models...)
	}
	if c.SoulFile != nil {
		sf := *c.SoulFile
		cp.SoulFile = &sf
	}
	if len(c.Routines) > 0 {
		cp.Routines = make([]CreatedRoutine, len(c.Routines))
		for i, cr := range c.Routines {
			rcp := CreatedRoutine{
				Routine:  cr.Routine,
				Triggers: slices.Clone(cr.Triggers),
			}
			rcp.Routine.Model = cr.Routine.Model.Clone()
			for j := range rcp.Triggers {
				rcp.Triggers[j].Spec = rcp.Triggers[j].Spec.Clone()
			}
			cp.Routines[i] = rcp
		}
	}
	return cp
}
