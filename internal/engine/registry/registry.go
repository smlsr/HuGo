// Package registry manages engine driver instances, secret-backed availability,
// model catalog caching, and bot model-role validation and fallback rules.
package registry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

// DefaultCatalogTTL is the default duration a driver's model list is cached
// before refreshing from the underlying Driver.Models call.
const DefaultCatalogTTL = 10 * time.Minute

// EngineStatus reports whether a registered engine can currently serve turns
// and list models.
type EngineStatus string

const (
	// StatusAvailable indicates the engine has valid credentials and is enabled.
	StatusAvailable EngineStatus = "available"
	// StatusUnavailable indicates the engine cannot be used right now (see Reason).
	StatusUnavailable EngineStatus = "unavailable"
)

// UnavailableReason explains why an engine has StatusUnavailable.
type UnavailableReason string

const (
	// ReasonNone is used when Status is StatusAvailable.
	ReasonNone UnavailableReason = ""
	// ReasonNoKey indicates one or more required secret credentials are missing.
	ReasonNoKey UnavailableReason = "no_key"
	// ReasonDisabled indicates the engine is disabled by configuration flag.
	ReasonDisabled UnavailableReason = "disabled"
	// ReasonAuthFailed indicates the provider rejected the configured credentials.
	ReasonAuthFailed UnavailableReason = "auth_failed"
	// ReasonFetchFailed indicates listing models failed due to a transient error.
	ReasonFetchFailed UnavailableReason = "fetch_failed"
)

var (
	// ErrEngineNotFound indicates no engine with the requested ID is registered.
	ErrEngineNotFound = fmt.Errorf("%w: engine not found", ports.ErrNotFound)
	// ErrEngineUnavailable indicates the engine is registered but cannot serve requests.
	ErrEngineUnavailable = errors.New("registry: engine unavailable")
	// ErrModelNotFound indicates the requested model ID is not in the engine's catalog.
	ErrModelNotFound = fmt.Errorf("%w: model not found", ports.ErrNotFound)
	// ErrFactoryNotFound indicates no DriverFactory is registered for EngineConfig.DriverName.
	ErrFactoryNotFound = fmt.Errorf("%w: engine driver factory not found", ports.ErrNotFound)
)

// ModelRef identifies one model on one registered engine instance.
type ModelRef struct {
	// Engine is the registered engine instance ID (for example "hugo", "anthropic", "openai", "fake").
	Engine string `json:"engine"`
	// Model is the provider model ID within that engine's catalog.
	Model string `json:"model"`
	// Effort is an optional reasoning effort hint ("", "low", "medium", "high").
	Effort string `json:"effort,omitempty"`
}

// EngineConfig configures one engine instance built from configuration and secrets.
type EngineConfig struct {
	// ID is the stable engine instance ID registered in the Registry.
	ID string `json:"id"`
	// DriverName selects the registered DriverFactory used to construct the driver.
	DriverName string `json:"driver_name"`
	// DisplayName is an optional user-facing name shown even when unavailable.
	DisplayName string `json:"display_name,omitempty"`
	// Kind is the engine integration category shown when unavailable before construction.
	Kind ports.Kind `json:"kind,omitempty"`
	// Enabled controls whether the engine is active; nil defaults to true.
	Enabled *bool `json:"enabled,omitempty"`
	// AuthFields declares credential inputs checked before driver construction.
	AuthFields []ports.EngineAuthField `json:"auth_fields,omitempty"`
	// SecretRefs maps an auth field name (for example "api_key") to a ports.SecretRef URI.
	SecretRefs map[string]string `json:"secret_refs,omitempty"`
	// Settings carries non-secret driver configuration (for example "base_url").
	Settings map[string]string `json:"settings,omitempty"`
}

// DriverFactory constructs a ports.Driver from its non-secret config and resolved secrets.
// Implementations must never log or persist resolvedSecrets values.
type DriverFactory func(ctx context.Context, cfg EngineConfig, resolvedSecrets map[string]string) (ports.Driver, error)

// EngineCatalog is the status and cached model list for one registered engine.
type EngineCatalog struct {
	EngineID     string                   `json:"engine_id"`
	DisplayName  string                   `json:"display_name"`
	Kind         ports.Kind               `json:"kind"`
	Status       EngineStatus             `json:"status"`
	Reason       UnavailableReason        `json:"reason,omitempty"`
	Capabilities ports.EngineCapabilities `json:"capabilities"`
	Models       []ports.ModelInfo        `json:"models,omitempty"`
	RefreshedAt  time.Time                `json:"refreshed_at,omitempty"`
}

// Option configures a Registry created with New.
type Option func(*Registry)

// WithClock overrides the clock used for catalog cache TTL checks.
func WithClock(clock ports.Clock) Option {
	return func(r *Registry) {
		if clock != nil {
			r.clock = clock
		}
	}
}

// WithCatalogTTL overrides the model catalog cache TTL (defaults to DefaultCatalogTTL).
func WithCatalogTTL(ttl time.Duration) Option {
	return func(r *Registry) {
		if ttl > 0 {
			r.catalogTTL = ttl
		}
	}
}

// WithSecrets sets the ports.Secrets store used to resolve engine credentials.
func WithSecrets(secrets ports.Secrets) Option {
	return func(r *Registry) {
		r.secrets = secrets
	}
}

// WithLogger sets the structured slog.Logger used for eng.eng_catalog events.
func WithLogger(logger *slog.Logger) Option {
	return func(r *Registry) {
		if logger != nil {
			r.logger = logger
		}
	}
}

// WithFactory registers a DriverFactory for driverName during New.
func WithFactory(driverName string, fn DriverFactory) Option {
	return func(r *Registry) {
		name := strings.TrimSpace(driverName)
		if name != "" && fn != nil {
			r.factories[name] = fn
		}
	}
}

type engineEntry struct {
	mu sync.Mutex

	id          string
	displayName string
	kind        ports.Kind
	enabled     bool
	authFields  []ports.EngineAuthField
	secretRefs  map[string]string
	cfg         *EngineConfig
	factory     DriverFactory

	driver       ports.Driver
	capabilities ports.EngineCapabilities
	status       EngineStatus
	reason       UnavailableReason

	cachedModels []ports.ModelInfo
	cachedAt     time.Time
	hasCached    bool
}

// Registry owns registered engine drivers, credential availability checks,
// 10-minute model catalog caching, and bot model-role validation.
type Registry struct {
	mu         sync.RWMutex
	clock      ports.Clock
	catalogTTL time.Duration
	secrets    ports.Secrets
	logger     *slog.Logger
	factories  map[string]DriverFactory
	engines    map[string]*engineEntry
}

// New constructs a Registry with DefaultCatalogTTL and RealClock unless overridden.
func New(opts ...Option) *Registry {
	r := &Registry{
		clock:      ports.RealClock{},
		catalogTTL: DefaultCatalogTTL,
		logger:     telemetry.NewLogger("hugod", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge()),
		factories:  make(map[string]DriverFactory),
		engines:    make(map[string]*engineEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// RegisterFactory registers a DriverFactory under driverName for LoadConfigs.
func (r *Registry) RegisterFactory(driverName string, fn DriverFactory) error {
	name := strings.TrimSpace(driverName)
	if name == "" || fn == nil {
		return fmt.Errorf("%w: driver name and factory are required", ports.ErrInvalidInput)
	}
	r.mu.Lock()
	r.factories[name] = fn
	r.mu.Unlock()
	return nil
}

// RegisterDriver registers an already-constructed ports.Driver under id (or
// drv.Describe().ID when id is empty). Optional secretRefs map required secret
// auth fields to ports.SecretRef URIs for availability checks.
func (r *Registry) RegisterDriver(id string, drv ports.Driver, secretRefs ...map[string]string) error {
	if drv == nil {
		return fmt.Errorf("%w: driver is required", ports.ErrInvalidInput)
	}
	desc := drv.Describe()
	engineID := strings.TrimSpace(id)
	if engineID == "" {
		engineID = strings.TrimSpace(desc.ID)
	}
	if engineID == "" {
		return fmt.Errorf("%w: engine id is required", ports.ErrInvalidInput)
	}

	var refs map[string]string
	if len(secretRefs) > 0 && len(secretRefs[0]) > 0 {
		refs = maps.Clone(secretRefs[0])
	}

	displayName := desc.DisplayName
	if displayName == "" {
		displayName = engineID
	}
	kind := drv.Kind()
	if !kind.Valid() {
		kind = desc.Kind
	}

	entry := &engineEntry{
		id:           engineID,
		displayName:  displayName,
		kind:         kind,
		enabled:      true,
		authFields:   cloneAuthFields(desc.AuthFields),
		secretRefs:   refs,
		driver:       drv,
		capabilities: desc.Capabilities,
		status:       StatusAvailable,
		reason:       ReasonNone,
	}

	r.mu.Lock()
	r.engines[engineID] = entry
	r.mu.Unlock()
	return nil
}

// LoadConfigs registers engine instances from configuration and secrets.
// Engines that are disabled or missing required secrets are still registered
// with StatusUnavailable and their respective reason ("disabled" or "no_key")
// so model listing reports them accurately rather than returning an empty list.
func (r *Registry) LoadConfigs(ctx context.Context, cfgs []EngineConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, rawCfg := range cfgs {
		if err := r.loadOneConfig(ctx, rawCfg); err != nil {
			return err
		}
	}
	return nil
}

func (r *Registry) loadOneConfig(ctx context.Context, rawCfg EngineConfig) error {
	engineID := strings.TrimSpace(rawCfg.ID)
	if engineID == "" {
		return fmt.Errorf("%w: engine config id is required", ports.ErrInvalidInput)
	}
	driverName := strings.TrimSpace(rawCfg.DriverName)
	if driverName == "" {
		return fmt.Errorf("%w: engine %q driver_name is required", ports.ErrInvalidInput, engineID)
	}

	cfg := cloneEngineConfig(rawCfg)
	cfg.ID = engineID
	cfg.DriverName = driverName

	displayName := cfg.DisplayName
	if displayName == "" {
		displayName = engineID
	}

	enabled := cfg.Enabled == nil || *cfg.Enabled

	r.mu.RLock()
	factory := r.factories[driverName]
	r.mu.RUnlock()

	if !enabled {
		entry := &engineEntry{
			id:          engineID,
			displayName: displayName,
			kind:        cfg.Kind,
			enabled:     false,
			authFields:  cloneAuthFields(cfg.AuthFields),
			secretRefs:  maps.Clone(cfg.SecretRefs),
			cfg:         &cfg,
			factory:     factory,
			status:      StatusUnavailable,
			reason:      ReasonDisabled,
		}
		r.mu.Lock()
		r.engines[engineID] = entry
		r.mu.Unlock()
		r.logEvent(ctx, "engine_disabled", engineID, string(ReasonDisabled))
		return nil
	}

	if factory == nil {
		return fmt.Errorf("%w: %q", ErrFactoryNotFound, driverName)
	}

	resolved, reason, err := r.resolveConfigSecrets(ctx, cfg.AuthFields, cfg.SecretRefs)
	if err != nil {
		return err
	}
	if reason != ReasonNone {
		entry := &engineEntry{
			id:          engineID,
			displayName: displayName,
			kind:        cfg.Kind,
			enabled:     true,
			authFields:  cloneAuthFields(cfg.AuthFields),
			secretRefs:  maps.Clone(cfg.SecretRefs),
			cfg:         &cfg,
			factory:     factory,
			status:      StatusUnavailable,
			reason:      reason,
		}
		r.mu.Lock()
		r.engines[engineID] = entry
		r.mu.Unlock()
		r.logEvent(ctx, "engine_unavailable", engineID, string(reason))
		return nil
	}

	drv, err := factory(ctx, cloneEngineConfig(cfg), resolved)
	if err != nil {
		if errors.Is(err, engine.ErrDisabled) {
			entry := &engineEntry{
				id:          engineID,
				displayName: displayName,
				kind:        cfg.Kind,
				enabled:     false,
				authFields:  cloneAuthFields(cfg.AuthFields),
				secretRefs:  maps.Clone(cfg.SecretRefs),
				cfg:         &cfg,
				factory:     factory,
				status:      StatusUnavailable,
				reason:      ReasonDisabled,
			}
			r.mu.Lock()
			r.engines[engineID] = entry
			r.mu.Unlock()
			r.logEvent(ctx, "engine_disabled", engineID, string(ReasonDisabled))
			return nil
		}
		if errors.Is(err, engine.ErrAuth) {
			entry := &engineEntry{
				id:          engineID,
				displayName: displayName,
				kind:        cfg.Kind,
				enabled:     true,
				authFields:  cloneAuthFields(cfg.AuthFields),
				secretRefs:  maps.Clone(cfg.SecretRefs),
				cfg:         &cfg,
				factory:     factory,
				status:      StatusUnavailable,
				reason:      ReasonAuthFailed,
			}
			r.mu.Lock()
			r.engines[engineID] = entry
			r.mu.Unlock()
			r.logEvent(ctx, "engine_unavailable", engineID, string(ReasonAuthFailed))
			return nil
		}
		return fmt.Errorf("registry: build engine %q: %w", engineID, err)
	}

	desc := drv.Describe()
	if desc.DisplayName != "" && cfg.DisplayName == "" {
		displayName = desc.DisplayName
	}
	kind := drv.Kind()
	if !kind.Valid() {
		kind = desc.Kind
	}
	if !kind.Valid() {
		kind = cfg.Kind
	}

	authFields := mergeAuthFields(cfg.AuthFields, desc.AuthFields)
	entry := &engineEntry{
		id:           engineID,
		displayName:  displayName,
		kind:         kind,
		enabled:      true,
		authFields:   authFields,
		secretRefs:   maps.Clone(cfg.SecretRefs),
		cfg:          &cfg,
		factory:      factory,
		driver:       drv,
		capabilities: desc.Capabilities,
		status:       StatusAvailable,
		reason:       ReasonNone,
	}

	r.mu.Lock()
	r.engines[engineID] = entry
	r.mu.Unlock()
	r.logEvent(ctx, "engine_loaded", engineID, "")
	return nil
}

// For returns the ports.Driver serving ref.Engine.
func (r *Registry) For(ref ModelRef) (ports.Driver, error) {
	engineID := strings.TrimSpace(ref.Engine)
	if engineID == "" {
		return nil, fmt.Errorf("%w: model ref engine is required", ports.ErrInvalidInput)
	}

	r.mu.RLock()
	entry, ok := r.engines[engineID]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrEngineNotFound, engineID)
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()

	if !entry.enabled || entry.reason == ReasonDisabled {
		return nil, fmt.Errorf("%w: engine %q", engine.ErrDisabled, engineID)
	}
	if entry.status != StatusAvailable || entry.driver == nil {
		return nil, fmt.Errorf("%w: engine %q (%s)", ErrEngineUnavailable, engineID, entry.reason)
	}
	return entry.driver, nil
}

// Models returns the EngineCatalog for engineID, serving from the 10-minute
// cache when fresh and refreshing from the underlying Driver otherwise.
// When a required key is missing, Models returns StatusUnavailable with
// ReasonNoKey and a nil model slice rather than an empty available list.
func (r *Registry) Models(ctx context.Context, engineID string) (EngineCatalog, error) {
	if err := ctx.Err(); err != nil {
		return EngineCatalog{}, err
	}
	id := strings.TrimSpace(engineID)
	if id == "" {
		return EngineCatalog{}, fmt.Errorf("%w: engine id is required", ports.ErrInvalidInput)
	}

	r.mu.RLock()
	entry, ok := r.engines[id]
	r.mu.RUnlock()
	if !ok {
		return EngineCatalog{}, fmt.Errorf("%w: %q", ErrEngineNotFound, id)
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()

	if !entry.enabled {
		entry.status = StatusUnavailable
		entry.reason = ReasonDisabled
		return entry.unavailableCatalog(ReasonDisabled), nil
	}

	// Re-check required secrets whenever the entry is uncached, currently
	// unavailable due to a missing key, or cache has expired.
	now := r.clock.Now()
	cacheFresh := entry.hasCached && !now.Before(entry.cachedAt) && now.Sub(entry.cachedAt) < r.catalogTTL
	if cacheFresh && entry.status == StatusAvailable && entry.driver != nil {
		return entry.availableCatalog(), nil
	}

	resolved, secretReason, err := r.resolveConfigSecrets(ctx, entry.authFields, entry.secretRefs)
	if err != nil {
		return EngineCatalog{}, err
	}
	if secretReason != ReasonNone {
		entry.status = StatusUnavailable
		entry.reason = secretReason
		entry.cachedModels = nil
		entry.hasCached = false
		if entry.factory != nil && entry.cfg != nil {
			entry.driver = nil
		}
		r.logEvent(ctx, "catalog_unavailable", entry.id, string(secretReason))
		return entry.unavailableCatalog(secretReason), nil
	}

	if entry.driver == nil && entry.factory != nil && entry.cfg != nil {
		drv, buildErr := entry.factory(ctx, cloneEngineConfig(*entry.cfg), resolved)
		if buildErr != nil {
			reason := classifyDriverError(buildErr)
			entry.status = StatusUnavailable
			entry.reason = reason
			entry.cachedModels = nil
			entry.hasCached = false
			r.logEvent(ctx, "catalog_unavailable", entry.id, string(reason))
			return entry.unavailableCatalog(reason), nil
		}
		desc := drv.Describe()
		entry.driver = drv
		entry.capabilities = desc.Capabilities
		if desc.DisplayName != "" && (entry.cfg.DisplayName == "") {
			entry.displayName = desc.DisplayName
		}
		if k := drv.Kind(); k.Valid() {
			entry.kind = k
		}
		entry.authFields = mergeAuthFields(entry.authFields, desc.AuthFields)
	}

	if entry.driver == nil {
		entry.status = StatusUnavailable
		if entry.reason == ReasonNone {
			entry.reason = ReasonFetchFailed
		}
		return entry.unavailableCatalog(entry.reason), nil
	}

	models, err := entry.driver.Models(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return EngineCatalog{}, ctx.Err()
		}
		reason := classifyDriverError(err)
		entry.status = StatusUnavailable
		entry.reason = reason
		entry.cachedModels = nil
		entry.hasCached = false
		r.logEvent(ctx, "catalog_refresh_failed", entry.id, string(reason))
		return entry.unavailableCatalog(reason), nil
	}

	entry.cachedModels = cloneModels(models)
	entry.cachedAt = r.clock.Now()
	entry.hasCached = true
	entry.status = StatusAvailable
	entry.reason = ReasonNone
	r.logEvent(ctx, "catalog_refreshed", entry.id, "")
	return entry.availableCatalog(), nil
}

// ListCatalogs returns the EngineCatalog for every registered engine sorted by
// EngineID. Unavailable engines appear with StatusUnavailable and their Reason.
func (r *Registry) ListCatalogs(ctx context.Context) ([]EngineCatalog, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	r.mu.RLock()
	ids := make([]string, 0, len(r.engines))
	for id := range r.engines {
		ids = append(ids, id)
	}
	r.mu.RUnlock()

	sort.Strings(ids)
	out := make([]EngineCatalog, 0, len(ids))
	for _, id := range ids {
		cat, err := r.Models(ctx, id)
		if err != nil {
			if errors.Is(err, ErrEngineNotFound) {
				continue
			}
			return nil, err
		}
		out = append(out, cat)
	}
	return out, nil
}

// InvalidateCache clears the cached model list for engineID, or for all
// registered engines when engineID is empty.
func (r *Registry) InvalidateCache(engineID string) {
	id := strings.TrimSpace(engineID)
	r.mu.RLock()
	var targets []*engineEntry
	if id == "" {
		targets = make([]*engineEntry, 0, len(r.engines))
		for _, e := range r.engines {
			targets = append(targets, e)
		}
	} else if e, ok := r.engines[id]; ok {
		targets = []*engineEntry{e}
	}
	r.mu.RUnlock()

	for _, e := range targets {
		e.mu.Lock()
		e.cachedModels = nil
		e.cachedAt = time.Time{}
		e.hasCached = false
		e.mu.Unlock()
	}
}

// LookupModel resolves ref.Engine's catalog and locates ref.Model within it.
func (r *Registry) LookupModel(ctx context.Context, ref ModelRef) (EngineCatalog, ports.ModelInfo, error) {
	cat, err := r.Models(ctx, ref.Engine)
	if err != nil {
		return EngineCatalog{}, ports.ModelInfo{}, err
	}
	if cat.Status != StatusAvailable {
		return cat, ports.ModelInfo{}, fmt.Errorf("%w: engine %q (%s)", ErrEngineUnavailable, cat.EngineID, cat.Reason)
	}
	for _, m := range cat.Models {
		if m.ID == ref.Model {
			return cat, m, nil
		}
	}
	return cat, ports.ModelInfo{}, fmt.Errorf("%w: %q on engine %q", ErrModelNotFound, ref.Model, cat.EngineID)
}

func (r *Registry) resolveConfigSecrets(
	ctx context.Context,
	authFields []ports.EngineAuthField,
	secretRefs map[string]string,
) (map[string]string, UnavailableReason, error) {
	if err := ctx.Err(); err != nil {
		return nil, ReasonNone, err
	}

	authByName := make(map[string]ports.EngineAuthField, len(authFields))
	requiredSecretFields := make(map[string]ports.EngineAuthField)
	for _, af := range authFields {
		name := strings.TrimSpace(af.Name)
		if name == "" {
			continue
		}
		authByName[name] = af
		if af.Secret && af.Required {
			requiredSecretFields[name] = af
		}
	}

	// Collect all fields to resolve: required secret auth fields plus any explicit SecretRefs.
	fieldNames := make(map[string]struct{}, len(requiredSecretFields)+len(secretRefs))
	for name := range requiredSecretFields {
		fieldNames[name] = struct{}{}
	}
	for name := range secretRefs {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			fieldNames[trimmed] = struct{}{}
		}
	}

	if len(fieldNames) == 0 {
		return nil, ReasonNone, nil
	}

	resolved := make(map[string]string, len(fieldNames))
	for name := range fieldNames {
		af, inAuth := authByName[name]
		_, isRequired := requiredSecretFields[name]
		if !inAuth {
			// An explicit SecretRefs entry without a matching optional AuthFields
			// declaration is treated as required.
			isRequired = true
		}
		ref := strings.TrimSpace(secretRefs[name])
		if ref == "" && af.EnvVar != "" {
			ref = "env:" + strings.TrimSpace(af.EnvVar)
		}
		if ref == "" {
			if isRequired {
				return nil, ReasonNoKey, nil
			}
			continue
		}
		if r.secrets == nil {
			if isRequired {
				return nil, ReasonNoKey, nil
			}
			continue
		}
		val, err := r.secrets.Get(ctx, ref)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ReasonNone, ctx.Err()
			}
			if errors.Is(err, ports.ErrNotFound) || errors.Is(err, ports.ErrInvalidSecretRef) {
				if isRequired {
					return nil, ReasonNoKey, nil
				}
				continue
			}
			if isRequired {
				return nil, ReasonFetchFailed, nil
			}
			continue
		}
		if strings.TrimSpace(val) == "" {
			if isRequired {
				return nil, ReasonNoKey, nil
			}
			continue
		}
		resolved[name] = val
	}

	return resolved, ReasonNone, nil
}

func (r *Registry) logEvent(ctx context.Context, outcome, engineID, reason string) {
	if r.logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("outcome", outcome),
		slog.String("engine_id", engineID),
	}
	if reason != "" {
		attrs = append(attrs, slog.String("reason", reason))
	}
	r.logger.LogAttrs(ctx, slog.LevelInfo, "eng.eng_catalog", attrs...)
}

func (e *engineEntry) availableCatalog() EngineCatalog {
	return EngineCatalog{
		EngineID:     e.id,
		DisplayName:  e.displayName,
		Kind:         e.kind,
		Status:       StatusAvailable,
		Reason:       ReasonNone,
		Capabilities: e.capabilities,
		Models:       cloneModels(e.cachedModels),
		RefreshedAt:  e.cachedAt,
	}
}

func (e *engineEntry) unavailableCatalog(reason UnavailableReason) EngineCatalog {
	return EngineCatalog{
		EngineID:     e.id,
		DisplayName:  e.displayName,
		Kind:         e.kind,
		Status:       StatusUnavailable,
		Reason:       reason,
		Capabilities: e.capabilities,
		Models:       nil,
	}
}

func classifyDriverError(err error) UnavailableReason {
	switch {
	case errors.Is(err, engine.ErrDisabled):
		return ReasonDisabled
	case errors.Is(err, engine.ErrAuth):
		return ReasonAuthFailed
	default:
		return ReasonFetchFailed
	}
}

func cloneModels(src []ports.ModelInfo) []ports.ModelInfo {
	if src == nil {
		return nil
	}
	out := make([]ports.ModelInfo, len(src))
	copy(out, src)
	return out
}

func cloneAuthFields(src []ports.EngineAuthField) []ports.EngineAuthField {
	if len(src) == 0 {
		return nil
	}
	out := make([]ports.EngineAuthField, len(src))
	copy(out, src)
	return out
}

func mergeAuthFields(base, extra []ports.EngineAuthField) []ports.EngineAuthField {
	if len(base) == 0 {
		return cloneAuthFields(extra)
	}
	if len(extra) == 0 {
		return cloneAuthFields(base)
	}
	out := cloneAuthFields(base)
	seen := make(map[string]int, len(out))
	for i, af := range out {
		seen[af.Name] = i
	}
	for _, af := range extra {
		if idx, ok := seen[af.Name]; ok {
			out[idx] = af
		} else {
			seen[af.Name] = len(out)
			out = append(out, af)
		}
	}
	return out
}

func cloneEngineConfig(cfg EngineConfig) EngineConfig {
	out := cfg
	if cfg.Enabled != nil {
		v := *cfg.Enabled
		out.Enabled = &v
	}
	out.AuthFields = cloneAuthFields(cfg.AuthFields)
	if cfg.SecretRefs != nil {
		out.SecretRefs = maps.Clone(cfg.SecretRefs)
	}
	if cfg.Settings != nil {
		out.Settings = maps.Clone(cfg.Settings)
	}
	return out
}
