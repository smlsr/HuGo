// Package seed implements HUGO's declarative, idempotent demo seed framework.
//
// Manifests live under seed/manifests/ and are ordered by 000-index.yaml.
// Each manifest declares one or more entity sections with a natural key and a
// list of records. The Runner validates dependency order, runs inside a single
// transaction (via Store.InTx / ports.Tx), optionally clears seeded entities
// in reverse dependency order (--reset), upserts every record by its natural
// key, and reports the exact number of rows changed per manifest so an
// idempotent re-run reports 0 rows changed.
package seed

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// IndexFilename is the ordered manifest index file inside a manifests directory.
	IndexFilename = "000-index.yaml"

	// SupportedSchemaVersion is the current manifest and index YAML version.
	SupportedSchemaVersion = 1
)

var (
	// ErrInvalidManifest is returned when 000-index.yaml or a manifest file
	// fails schema, identifier, or dependency-order validation.
	ErrInvalidManifest = errors.New("seed: invalid manifest")

	// ErrUnknownEntity is returned by RepoStore when a manifest references an
	// entity with no registered repository adapter.
	ErrUnknownEntity = errors.New("seed: unknown entity repository")

	// ErrSeedRefused is returned when seeding is blocked by the environment
	// safety guard (e.g. HUGO_ENV=prod without SEED_DEMO=1).
	ErrSeedRefused = errors.New("seed: refused in non-local environment without SEED_DEMO=1")
)

var validSQLIdentRe = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// Record holds a single entity row loaded from a YAML seed manifest.
type Record = map[string]any

// Index represents seed/manifests/000-index.yaml.
type Index struct {
	Version   int          `yaml:"version" json:"version"`
	Manifests []IndexEntry `yaml:"manifests" json:"manifests"`
}

// IndexEntry identifies one manifest file in 000-index.yaml. It accepts either
// a bare filename string ("010-plans.yaml") or a mapping ({file, owner, description}).
type IndexEntry struct {
	File        string `yaml:"file" json:"file"`
	Owner       string `yaml:"owner,omitempty" json:"owner,omitempty"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

// UnmarshalYAML accepts either a scalar filename or a structured mapping.
func (e *IndexEntry) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		var s string
		if err := value.Decode(&s); err != nil {
			return err
		}
		e.File = strings.TrimSpace(s)
		return nil
	}
	type plain IndexEntry
	var p plain
	if err := value.Decode(&p); err != nil {
		return err
	}
	p.File = strings.TrimSpace(p.File)
	p.Owner = strings.TrimSpace(p.Owner)
	p.Description = strings.TrimSpace(p.Description)
	*e = IndexEntry(p)
	return nil
}

// Section describes one entity table/repository and its records inside a manifest.
type Section struct {
	Entity       string   `yaml:"entity" json:"entity"`
	NaturalKey   []string `yaml:"natural_key" json:"naturalKey"`
	TenantScoped bool     `yaml:"tenant_scoped,omitempty" json:"tenantScoped,omitempty"`
	Records      []Record `yaml:"records" json:"records"`
}

// Manifest represents a single numbered seed manifest file (NNN-<entity>.yaml).
// A manifest either defines a single entity inline (Entity + NaturalKey + Records)
// or an ordered list of Sections for multi-table manifests.
type Manifest struct {
	Version      int       `yaml:"version" json:"version"`
	Name         string    `yaml:"name,omitempty" json:"name"`
	File         string    `yaml:"-" json:"file"`
	DependsOn    []string  `yaml:"depends_on,omitempty" json:"dependsOn,omitempty"`
	Entity       string    `yaml:"entity,omitempty" json:"entity,omitempty"`
	NaturalKey   []string  `yaml:"natural_key,omitempty" json:"naturalKey,omitempty"`
	TenantScoped bool      `yaml:"tenant_scoped,omitempty" json:"tenantScoped,omitempty"`
	Records      []Record  `yaml:"records,omitempty" json:"records,omitempty"`
	Sections     []Section `yaml:"sections,omitempty" json:"sections,omitempty"`
}

// NormalizedSections returns the manifest's entity sections in execution order.
func (m Manifest) NormalizedSections() []Section {
	if len(m.Sections) > 0 {
		out := make([]Section, len(m.Sections))
		copy(out, m.Sections)
		return out
	}
	return []Section{{
		Entity:       m.Entity,
		NaturalKey:   slices.Clone(m.NaturalKey),
		TenantScoped: m.TenantScoped,
		Records:      m.Records,
	}}
}

// ManifestReport summarizes the outcome of applying one manifest.
type ManifestReport struct {
	Manifest     string   `json:"manifest"`
	File         string   `json:"file"`
	Entities     []string `json:"entities"`
	Total        int      `json:"total"`
	Changed      int      `json:"changed"`
	Unchanged    int      `json:"unchanged"`
	ResetDeleted int      `json:"resetDeleted,omitempty"`
}

// Report summarizes an entire seed run across all manifests.
type Report struct {
	Reset        bool             `json:"reset"`
	Manifests    []ManifestReport `json:"manifests"`
	TotalRecords int              `json:"totalRecords"`
	RowsChanged  int              `json:"rowsChanged"`
	RowsReset    int              `json:"rowsReset"`
}

// Store abstracts transactional persistence for the seed Runner. Both
// RepoStore (backed by pkg/ports repositories + ports.Tx) and PostgresStore
// (backed by Postgres 17 *sql.DB) implement Store.
type Store interface {
	ports.Tx
	Upsert(ctx context.Context, section Section, record Record) (changed bool, err error)
	Reset(ctx context.Context, entity string, tenantScoped bool) (deleted int, err error)
}

// RunOptions configures one Runner.Run execution.
type RunOptions struct {
	// Reset wipes seeded entities in reverse dependency order before applying manifests.
	Reset bool

	// Env is the effective HUGO_ENV (`local`, `test`, `dev`, `staging`, `prod`).
	// Empty defaults to `local` for backwards compatibility with existing callers.
	Env string

	// BaseURL is the canonical public HUGO_BASE_URL (used to build cloud OIDC redirect_uris).
	BaseURL string

	// GCPProject is the optional HUGO_GCP_PROJECT for GSM secret references.
	GCPProject string

	// LookupEnv reads process/dotenv variables for cloud OIDC and bootstrap admin seeding.
	LookupEnv func(string) (string, bool)

	// Secrets optionally resolves `gsm:` secrets during cloud seeding.
	Secrets ports.Secrets
}

// Option configures a Runner.
type Option func(*runnerConfig)

type runnerConfig struct {
	fsys        fs.FS
	logger      *slog.Logger
	clock       ports.Clock
	serviceName string
}

// WithFS overrides the filesystem from which 000-index.yaml and manifest files
// are loaded.
func WithFS(fsys fs.FS) Option {
	return func(c *runnerConfig) {
		c.fsys = fsys
	}
}

// WithLogger attaches a structured slog.Logger for con.con_seed_fw events.
func WithLogger(logger *slog.Logger) Option {
	return func(c *runnerConfig) {
		c.logger = logger
	}
}

// WithClock attaches a ports.Clock for deterministic timestamps in tests.
func WithClock(clock ports.Clock) Option {
	return func(c *runnerConfig) {
		c.clock = clock
	}
}

// WithServiceName overrides the service name emitted in structured logs.
func WithServiceName(service string) Option {
	return func(c *runnerConfig) {
		c.serviceName = strings.TrimSpace(service)
	}
}

// Runner loads seed manifests in dependency order and applies them through a Store.
type Runner struct {
	store       Store
	fsys        fs.FS
	logger      *slog.Logger
	clock       ports.Clock
	serviceName string
}

// NewRunner creates a seed Runner backed by store.
func NewRunner(store Store, opts ...Option) (*Runner, error) {
	if store == nil {
		return nil, errors.New("seed: store must not be nil")
	}
	cfg := runnerConfig{
		logger:      slog.New(slog.DiscardHandler),
		clock:       ports.RealClock{},
		serviceName: "hugo-cloud",
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.logger == nil {
		cfg.logger = slog.New(slog.DiscardHandler)
	}
	if cfg.clock == nil {
		cfg.clock = ports.RealClock{}
	}
	if cfg.serviceName == "" {
		cfg.serviceName = "hugo-cloud"
	}
	return &Runner{
		store:       store,
		fsys:        cfg.fsys,
		logger:      cfg.logger,
		clock:       cfg.clock,
		serviceName: cfg.serviceName,
	}, nil
}

// LoadIndex reads and validates 000-index.yaml from fsys.
func LoadIndex(fsys fs.FS) (Index, error) {
	if fsys == nil {
		return Index{}, fmt.Errorf("%w: manifest filesystem must not be nil", ErrInvalidManifest)
	}
	raw, err := fs.ReadFile(fsys, IndexFilename)
	if err != nil {
		return Index{}, fmt.Errorf("%w: read %s: %w", ErrInvalidManifest, IndexFilename, err)
	}
	var idx Index
	if err := yaml.Unmarshal(raw, &idx); err != nil {
		return Index{}, fmt.Errorf("%w: parse %s: %w", ErrInvalidManifest, IndexFilename, err)
	}
	if idx.Version != SupportedSchemaVersion {
		return Index{}, fmt.Errorf("%w: %s unsupported version %d (want %d)", ErrInvalidManifest, IndexFilename, idx.Version, SupportedSchemaVersion)
	}
	seen := make(map[string]bool, len(idx.Manifests))
	for i, entry := range idx.Manifests {
		if err := validateManifestFilename(entry.File); err != nil {
			return Index{}, fmt.Errorf("%w: %s entry %d: %w", ErrInvalidManifest, IndexFilename, i, err)
		}
		if seen[entry.File] {
			return Index{}, fmt.Errorf("%w: %s duplicate manifest entry %q", ErrInvalidManifest, IndexFilename, entry.File)
		}
		seen[entry.File] = true
	}
	return idx, nil
}

// ValidateDir verifies that 000-index.yaml is valid and that every numbered
// *.yaml / *.yml file in the directory root is registered in 000-index.yaml.
func ValidateDir(fsys fs.FS) error {
	idx, err := LoadIndex(fsys)
	if err != nil {
		return err
	}
	listed := make(map[string]bool, len(idx.Manifests))
	for _, entry := range idx.Manifests {
		listed[entry.File] = true
	}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return fmt.Errorf("%w: list manifest dir: %w", ErrInvalidManifest, err)
	}
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if name == IndexFilename {
			continue
		}
		ext := strings.ToLower(path.Ext(name))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		if !listed[name] {
			return fmt.Errorf("%w: manifest file %q is not listed in %s", ErrInvalidManifest, name, IndexFilename)
		}
	}
	_, err = LoadManifests(fsys)
	return err
}

// LoadManifests reads 000-index.yaml and every referenced manifest in load
// order, validating schema, SQL identifiers, natural keys, and depends_on order.
func LoadManifests(fsys fs.FS) ([]Manifest, error) {
	idx, err := LoadIndex(fsys)
	if err != nil {
		return nil, err
	}

	manifests := make([]Manifest, 0, len(idx.Manifests))
	loadedNames := make(map[string]bool, len(idx.Manifests))
	loadedFiles := make(map[string]bool, len(idx.Manifests))

	for _, entry := range idx.Manifests {
		raw, err := fs.ReadFile(fsys, entry.File)
		if err != nil {
			return nil, fmt.Errorf("%w: read %s: %w", ErrInvalidManifest, entry.File, err)
		}
		var m Manifest
		if err := yaml.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("%w: parse %s: %w", ErrInvalidManifest, entry.File, err)
		}
		m.File = entry.File
		if strings.TrimSpace(m.Name) == "" {
			m.Name = strings.TrimSuffix(entry.File, path.Ext(entry.File))
		}
		if err := validateManifest(m, loadedNames, loadedFiles); err != nil {
			return nil, err
		}
		loadedNames[m.Name] = true
		loadedFiles[m.File] = true
		manifests = append(manifests, m)
	}
	return manifests, nil
}

func validateManifestFilename(name string) error {
	if name == "" {
		return errors.New("empty manifest filename")
	}
	if name == IndexFilename {
		return fmt.Errorf("%s cannot reference itself", IndexFilename)
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return fmt.Errorf("manifest filename %q must be a plain basename", name)
	}
	ext := strings.ToLower(path.Ext(name))
	if ext != ".yaml" && ext != ".yml" {
		return fmt.Errorf("manifest filename %q must end in .yaml or .yml", name)
	}
	return nil
}

func validateManifest(m Manifest, loadedNames, loadedFiles map[string]bool) error {
	if m.Version != SupportedSchemaVersion {
		return fmt.Errorf("%w: %s unsupported version %d (want %d)", ErrInvalidManifest, m.File, m.Version, SupportedSchemaVersion)
	}
	for _, dep := range m.DependsOn {
		dep = strings.TrimSpace(dep)
		if dep == "" {
			return fmt.Errorf("%w: %s has empty depends_on entry", ErrInvalidManifest, m.File)
		}
		if !loadedNames[dep] && !loadedFiles[dep] {
			return fmt.Errorf("%w: %s depends on %q which does not appear earlier in %s", ErrInvalidManifest, m.File, dep, IndexFilename)
		}
	}

	hasInline := m.Entity != "" || len(m.NaturalKey) > 0 || len(m.Records) > 0
	hasSections := len(m.Sections) > 0
	if hasInline && hasSections {
		return fmt.Errorf("%w: %s cannot mix top-level entity/records with sections", ErrInvalidManifest, m.File)
	}
	if !hasInline && !hasSections {
		return fmt.Errorf("%w: %s must define an entity or sections", ErrInvalidManifest, m.File)
	}

	sections := m.NormalizedSections()
	for si, sec := range sections {
		if err := validateSection(m.File, si, sec); err != nil {
			return err
		}
	}
	return nil
}

func validateSection(file string, idx int, sec Section) error {
	if !validSQLIdentRe.MatchString(sec.Entity) {
		return fmt.Errorf("%w: %s section %d invalid entity name %q", ErrInvalidManifest, file, idx, sec.Entity)
	}
	if len(sec.NaturalKey) == 0 {
		return fmt.Errorf("%w: %s section %d (%s) requires a non-empty natural_key", ErrInvalidManifest, file, idx, sec.Entity)
	}
	seenKey := make(map[string]bool, len(sec.NaturalKey))
	for _, col := range sec.NaturalKey {
		if !validSQLIdentRe.MatchString(col) {
			return fmt.Errorf("%w: %s section %d (%s) invalid natural_key column %q", ErrInvalidManifest, file, idx, sec.Entity, col)
		}
		if seenKey[col] {
			return fmt.Errorf("%w: %s section %d (%s) duplicate natural_key column %q", ErrInvalidManifest, file, idx, sec.Entity, col)
		}
		seenKey[col] = true
	}
	for ri, rec := range sec.Records {
		if len(rec) == 0 {
			return fmt.Errorf("%w: %s section %d (%s) record %d is empty", ErrInvalidManifest, file, idx, sec.Entity, ri)
		}
		for col := range rec {
			if !validSQLIdentRe.MatchString(col) {
				return fmt.Errorf("%w: %s section %d (%s) record %d invalid column %q", ErrInvalidManifest, file, idx, sec.Entity, ri, col)
			}
		}
		for _, nk := range sec.NaturalKey {
			if _, ok := rec[nk]; !ok {
				return fmt.Errorf("%w: %s section %d (%s) record %d missing natural_key column %q", ErrInvalidManifest, file, idx, sec.Entity, ri, nk)
			}
		}
		if sec.TenantScoped {
			acct, ok := rec["account_id"].(string)
			if !ok || strings.TrimSpace(acct) == "" {
				return fmt.Errorf("%w: %s section %d (%s) record %d missing string account_id for tenant_scoped section", ErrInvalidManifest, file, idx, sec.Entity, ri)
			}
		}
	}
	return nil
}

type postSeedHook interface {
	AfterSeed(ctx context.Context, report Report) error
}

type cloudOwnerResolver interface {
	ResolveCanonicalCloudOwnerID(ctx context.Context, opts RunOptions) (string, error)
}

// Run loads all manifests from the configured filesystem and executes them
// inside a single transaction. When opts.Reset is true, all referenced entities
// are cleared in reverse dependency order before applying manifests.
func (r *Runner) Run(ctx context.Context, opts RunOptions) (Report, error) {
	if r.fsys == nil {
		return Report{}, fmt.Errorf("%w: manifest filesystem is not configured", ErrInvalidManifest)
	}
	manifests, err := LoadManifests(r.fsys)
	if err != nil {
		r.logOutcome(ctx, slog.LevelError, "invalid_manifest", 0, 0, 0, opts.Reset)
		return Report{}, err
	}

	report := Report{
		Reset:     opts.Reset,
		Manifests: make([]ManifestReport, 0, len(manifests)),
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		txCtx = withRunOptions(txCtx, opts)
		resetByEntity := make(map[string]int)
		if opts.Reset {
			// Populate tenant scopes on stores that track known accounts (e.g.
			// a fresh RepoStore before any Upsert has run) using both existing
			// stored accounts and account IDs declared in the loaded manifests.
			if preparer, ok := r.store.(resetAccountPreparer); ok {
				if prepErr := preparer.PrepareResetAccounts(txCtx, collectManifestAccountIDs(manifests)); prepErr != nil {
					return fmt.Errorf("seed: prepare reset accounts: %w", prepErr)
				}
			}

			// Clear entities in reverse order of their FIRST appearance in
			// forward manifest load order so a parent entity repeated in a
			// later manifest is still reset after child entities introduced
			// after its first appearance.
			type entityTarget struct {
				entity       string
				tenantScoped bool
			}
			var firstSeen []entityTarget
			seenIdx := make(map[string]int)
			for _, m := range manifests {
				for _, sec := range m.NormalizedSections() {
					if idx, ok := seenIdx[sec.Entity]; ok {
						if sec.TenantScoped {
							firstSeen[idx].tenantScoped = true
						}
						continue
					}
					seenIdx[sec.Entity] = len(firstSeen)
					firstSeen = append(firstSeen, entityTarget{
						entity:       sec.Entity,
						tenantScoped: sec.TenantScoped,
					})
				}
			}
			for i := len(firstSeen) - 1; i >= 0; i-- {
				target := firstSeen[i]
				deleted, resetErr := r.store.Reset(txCtx, target.entity, target.tenantScoped)
				if resetErr != nil {
					return fmt.Errorf("seed: reset %s: %w", target.entity, resetErr)
				}
				resetByEntity[target.entity] = deleted
				report.RowsReset += deleted
			}
		}

		if isCloudEnv(opts.Env) {
			if resolver, ok := r.store.(cloudOwnerResolver); ok {
				ownerID, resolveErr := resolver.ResolveCanonicalCloudOwnerID(txCtx, opts)
				if resolveErr != nil {
					return fmt.Errorf("seed: resolve canonical cloud owner: %w", resolveErr)
				}
				if ownerID != "" {
					txCtx = WithCanonicalCloudOwnerID(txCtx, ownerID)
				}
			}
		}

		attributedReset := make(map[string]bool)
		for _, m := range manifests {
			if ShouldSkipManifestForEnv(opts.Env, m.Name) {
				continue
			}
			secs := m.NormalizedSections()
			mr := ManifestReport{
				Manifest: m.Name,
				File:     m.File,
				Entities: make([]string, 0, len(secs)),
			}
			for _, sec := range secs {
				mr.Entities = append(mr.Entities, sec.Entity)
				if !attributedReset[sec.Entity] {
					mr.ResetDeleted += resetByEntity[sec.Entity]
					attributedReset[sec.Entity] = true
				}
				for ri, rec := range sec.Records {
					effectiveRec := TransformRecordForEnv(txCtx, sec, rec, opts)
					changed, upsertErr := r.store.Upsert(txCtx, sec, effectiveRec)
					if upsertErr != nil {
						return fmt.Errorf("seed: %s (%s record %d): %w", m.File, sec.Entity, ri, upsertErr)
					}
					mr.Total++
					report.TotalRecords++
					if changed {
						mr.Changed++
						report.RowsChanged++
					} else {
						mr.Unchanged++
					}
				}
			}
			report.Manifests = append(report.Manifests, mr)
		}
		if hook, ok := r.store.(postSeedHook); ok {
			if hookErr := hook.AfterSeed(txCtx, report); hookErr != nil {
				return hookErr
			}
		}
		return nil
	})
	if err != nil {
		r.logOutcome(ctx, slog.LevelError, "failed", len(manifests), report.RowsChanged, report.RowsReset, opts.Reset)
		return Report{}, err
	}

	outcome := "up_to_date"
	if report.RowsChanged > 0 || report.RowsReset > 0 {
		outcome = "seeded"
	}
	r.logOutcome(ctx, slog.LevelInfo, outcome, len(manifests), report.RowsChanged, report.RowsReset, opts.Reset)
	return report, nil
}

func (r *Runner) logOutcome(ctx context.Context, level slog.Level, outcome string, manifestCount, rowsChanged, rowsReset int, reset bool) {
	if r.logger == nil {
		return
	}
	r.logger.LogAttrs(ctx, level, "con.con_seed_fw",
		slog.String("service", r.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.Bool("reset", reset),
		slog.Int("manifests", manifestCount),
		slog.Int("rows_changed", rowsChanged),
		slog.Int("rows_reset", rowsReset),
	)
}

// --- Repository-backed Store (pkg/ports integration) ---

// EntityRepository adapts a single aggregate's ports.Repo[T] for natural-key
// upserts and resets.
type EntityRepository interface {
	Upsert(ctx context.Context, entity string, naturalKey []string, record Record) (changed bool, err error)
	Reset(ctx context.Context) (deleted int, err error)
}

// RepoStore implements Store over a ports.Tx and a registry of EntityRepository
// implementations (for example adapters over pkg/ports/core/fakes.MemoryRepo or
// GORM repositories).
type RepoStore struct {
	tx    ports.Tx
	repos map[string]EntityRepository
}

// NewRepoStore creates a Store backed by tx and per-entity repositories.
func NewRepoStore(tx ports.Tx, repos map[string]EntityRepository) (*RepoStore, error) {
	if tx == nil {
		return nil, errors.New("seed: ports.Tx must not be nil")
	}
	copied := make(map[string]EntityRepository, len(repos))
	maps.Copy(copied, repos)
	return &RepoStore{tx: tx, repos: copied}, nil
}

// Register binds an EntityRepository to entity name.
func (s *RepoStore) Register(entity string, repo EntityRepository) {
	if s.repos == nil {
		s.repos = make(map[string]EntityRepository)
	}
	s.repos[entity] = repo
}

// InTx executes fn inside the underlying ports.Tx.
func (s *RepoStore) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.tx.InTx(ctx, fn)
}

// Upsert delegates natural-key upsert to the registered EntityRepository.
func (s *RepoStore) Upsert(ctx context.Context, section Section, record Record) (bool, error) {
	repo, ok := s.repos[section.Entity]
	if !ok {
		return false, fmt.Errorf("%w: %s", ErrUnknownEntity, section.Entity)
	}
	return repo.Upsert(ctx, section.Entity, section.NaturalKey, record)
}

// resetAccountPreparer is optionally implemented by stores (such as RepoStore)
// that need tenant account IDs discovered prior to resetting tenant-scoped
// repositories.
type resetAccountPreparer interface {
	PrepareResetAccounts(ctx context.Context, manifestAccountIDs []string) error
}

type accountTracker interface {
	AddKnownAccounts(accountIDs []string)
}

type accountIDsLister interface {
	ListAccountIDs(ctx context.Context) ([]string, error)
}

func collectManifestAccountIDs(manifests []Manifest) []string {
	seen := make(map[string]bool)
	var ids []string
	add := func(id string) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || seen[trimmed] {
			return
		}
		seen[trimmed] = true
		ids = append(ids, trimmed)
	}
	for _, m := range manifests {
		for _, sec := range m.NormalizedSections() {
			for _, rec := range sec.Records {
				if acct, ok := rec["account_id"].(string); ok {
					add(acct)
				}
				if sec.Entity == "accounts" {
					if id, ok := rec["id"].(string); ok && strings.TrimSpace(id) != "" {
						add(id)
					} else {
						add(DeterministicULID(sec.Entity, sec.NaturalKey, rec))
					}
				}
			}
		}
	}
	return ids
}

// PrepareResetAccounts populates known tenant account IDs across every
// tenant-scoped repository adapter in RepoStore from both manifestAccountIDs
// and any existing rows in the registered "accounts" repository.
func (s *RepoStore) PrepareResetAccounts(ctx context.Context, manifestAccountIDs []string) error {
	combined := append([]string(nil), manifestAccountIDs...)
	if accountsRepo, ok := s.repos["accounts"]; ok {
		if lister, ok := accountsRepo.(accountIDsLister); ok {
			existingIDs, err := lister.ListAccountIDs(ctx)
			if err != nil {
				return err
			}
			combined = append(combined, existingIDs...)
		}
	}
	if len(combined) == 0 {
		return nil
	}
	for _, repo := range s.repos {
		if tracker, ok := repo.(accountTracker); ok {
			tracker.AddKnownAccounts(combined)
		}
	}
	return nil
}

// Reset delegates clearing all rows of entity to the registered EntityRepository.
// When resetting a tenant-scoped entity directly on a fresh RepoStore, it also
// discovers existing account IDs from the registered "accounts" repository if present.
func (s *RepoStore) Reset(ctx context.Context, entity string, tenantScoped bool) (int, error) {
	repo, ok := s.repos[entity]
	if !ok {
		return 0, fmt.Errorf("%w: %s", ErrUnknownEntity, entity)
	}
	if tenantScoped {
		if tracker, ok := repo.(accountTracker); ok {
			if accountsRepo, ok := s.repos["accounts"]; ok {
				if lister, ok := accountsRepo.(accountIDsLister); ok {
					existingIDs, err := lister.ListAccountIDs(ctx)
					if err != nil {
						return 0, err
					}
					tracker.AddKnownAccounts(existingIDs)
				}
			}
		}
	}
	return repo.Reset(ctx)
}

// RecordRepoOptions configures NewRecordRepoAdapter.
type RecordRepoOptions struct {
	// TenantScoped indicates that the underlying ports.Repo[Record] requires
	// ports.WithAccount on ctx.
	TenantScoped bool
	// KnownAccounts seeds the list of account IDs cleared on Reset when
	// TenantScoped is true (in addition to any account IDs seen during Upsert).
	KnownAccounts []string
	// IDOf extracts the repository's primary key from a Record (defaults to r["id"]).
	IDOf func(Record) string
}

type recordRepoAdapter struct {
	repo          ports.Repo[Record]
	tenantScoped  bool
	idOf          func(Record) string
	mu            sync.Mutex
	knownAccounts map[string]bool
}

// NewRecordRepoAdapter wraps any ports.Repo[Record] (including
// pkg/ports/core/fakes.MemoryRepo[Record]) as an EntityRepository that upserts
// by natural key, detects no-op re-runs via canonical value equality, and
// supports Reset.
func NewRecordRepoAdapter(repo ports.Repo[Record], opts RecordRepoOptions) EntityRepository {
	accounts := make(map[string]bool, len(opts.KnownAccounts))
	for _, a := range opts.KnownAccounts {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			accounts[trimmed] = true
		}
	}
	idOf := opts.IDOf
	if idOf == nil {
		idOf = func(r Record) string {
			s, _ := r["id"].(string)
			return s
		}
	}
	return &recordRepoAdapter{
		repo:          repo,
		tenantScoped:  opts.TenantScoped,
		idOf:          idOf,
		knownAccounts: accounts,
	}
}

func (a *recordRepoAdapter) Upsert(ctx context.Context, entity string, naturalKey []string, rec Record) (bool, error) {
	opCtx := ctx
	if a.tenantScoped {
		acct, _ := rec["account_id"].(string)
		acct = strings.TrimSpace(acct)
		if acct == "" {
			return false, ports.ErrMissingAccount
		}
		a.mu.Lock()
		a.knownAccounts[acct] = true
		a.mu.Unlock()
		opCtx = ports.WithAccount(ctx, acct)
	}

	items, err := listAllRepoItems(opCtx, a.repo)
	if err != nil {
		return false, err
	}

	for _, existing := range items {
		if matchesNaturalKey(existing, rec, naturalKey) {
			if recordsSubsetEqual(existing, rec) {
				return false, nil
			}
			merged := cloneRecord(existing)
			for k, v := range rec {
				merged[k] = cloneValue(v)
			}
			if err := a.repo.Put(opCtx, merged); err != nil {
				return false, err
			}
			return true, nil
		}
	}

	toInsert := cloneRecord(rec)
	if strings.TrimSpace(a.idOf(toInsert)) == "" {
		toInsert["id"] = DeterministicULID(entity, naturalKey, rec)
	}
	if err := a.repo.Put(opCtx, toInsert); err != nil {
		return false, err
	}
	return true, nil
}

func (a *recordRepoAdapter) AddKnownAccounts(accountIDs []string) {
	if !a.tenantScoped || len(accountIDs) == 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, id := range accountIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			a.knownAccounts[trimmed] = true
		}
	}
}

func (a *recordRepoAdapter) ListAccountIDs(ctx context.Context) ([]string, error) {
	if a.tenantScoped {
		return nil, nil
	}
	items, err := listAllRepoItems(ctx, a.repo)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if id := strings.TrimSpace(a.idOf(item)); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (a *recordRepoAdapter) Reset(ctx context.Context) (int, error) {
	if !a.tenantScoped {
		return deleteAllRepoItems(ctx, a.repo, a.idOf)
	}
	a.mu.Lock()
	accounts := slices.Sorted(maps.Keys(a.knownAccounts))
	a.mu.Unlock()
	total := 0
	for _, acct := range accounts {
		opCtx := ports.WithAccount(ctx, acct)
		n, err := deleteAllRepoItems(opCtx, a.repo, a.idOf)
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// TypedRepoConfig bridges a concrete typed ports.Repo[T] (such as a GORM
// repository) to EntityRepository.
type TypedRepoConfig[T any] struct {
	TenantScoped  bool
	KnownAccounts []string
	GetID         func(T) string
	FromRecord    func(Record) (T, error)
	ToRecord      func(T) Record
}

type typedRepoAdapter[T any] struct {
	repo          ports.Repo[T]
	cfg           TypedRepoConfig[T]
	mu            sync.Mutex
	knownAccounts map[string]bool
}

// NewTypedRepoAdapter adapts any typed ports.Repo[T] for natural-key upserts
// and resets without coupling internal/seed to concrete GORM models.
func NewTypedRepoAdapter[T any](repo ports.Repo[T], cfg TypedRepoConfig[T]) EntityRepository {
	accounts := make(map[string]bool, len(cfg.KnownAccounts))
	for _, a := range cfg.KnownAccounts {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			accounts[trimmed] = true
		}
	}
	return &typedRepoAdapter[T]{repo: repo, cfg: cfg, knownAccounts: accounts}
}

func (a *typedRepoAdapter[T]) Upsert(ctx context.Context, entity string, naturalKey []string, rec Record) (bool, error) {
	opCtx := ctx
	if a.cfg.TenantScoped {
		acct, _ := rec["account_id"].(string)
		acct = strings.TrimSpace(acct)
		if acct == "" {
			return false, ports.ErrMissingAccount
		}
		a.mu.Lock()
		a.knownAccounts[acct] = true
		a.mu.Unlock()
		opCtx = ports.WithAccount(ctx, acct)
	}

	items, err := listAllRepoItems(opCtx, a.repo)
	if err != nil {
		return false, err
	}

	for _, existing := range items {
		existingRec := a.cfg.ToRecord(existing)
		if matchesNaturalKey(existingRec, rec, naturalKey) {
			if recordsSubsetEqual(existingRec, rec) {
				return false, nil
			}
			merged := cloneRecord(existingRec)
			for k, v := range rec {
				merged[k] = cloneValue(v)
			}
			item, err := a.cfg.FromRecord(merged)
			if err != nil {
				return false, err
			}
			if err := a.repo.Put(opCtx, item); err != nil {
				return false, err
			}
			return true, nil
		}
	}

	toInsert := cloneRecord(rec)
	if idVal, exists := toInsert["id"]; !exists || idVal == nil {
		toInsert["id"] = DeterministicULID(entity, naturalKey, rec)
	} else if idStr, ok := idVal.(string); ok && strings.TrimSpace(idStr) == "" {
		toInsert["id"] = DeterministicULID(entity, naturalKey, rec)
	}
	item, err := a.cfg.FromRecord(toInsert)
	if err != nil {
		return false, err
	}
	if err := a.repo.Put(opCtx, item); err != nil {
		return false, err
	}
	return true, nil
}

func (a *typedRepoAdapter[T]) AddKnownAccounts(accountIDs []string) {
	if !a.cfg.TenantScoped || len(accountIDs) == 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, id := range accountIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			a.knownAccounts[trimmed] = true
		}
	}
}

func (a *typedRepoAdapter[T]) ListAccountIDs(ctx context.Context) ([]string, error) {
	if a.cfg.TenantScoped {
		return nil, nil
	}
	items, err := listAllRepoItems(ctx, a.repo)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if id := strings.TrimSpace(a.cfg.GetID(item)); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (a *typedRepoAdapter[T]) Reset(ctx context.Context) (int, error) {
	if !a.cfg.TenantScoped {
		return deleteAllRepoItems(ctx, a.repo, a.cfg.GetID)
	}
	a.mu.Lock()
	accounts := slices.Sorted(maps.Keys(a.knownAccounts))
	a.mu.Unlock()
	total := 0
	for _, acct := range accounts {
		opCtx := ports.WithAccount(ctx, acct)
		n, err := deleteAllRepoItems(opCtx, a.repo, a.cfg.GetID)
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

func listAllRepoItems[T any](ctx context.Context, repo ports.Repo[T]) ([]T, error) {
	var (
		all    []T
		cursor string
	)
	for {
		page, err := repo.List(ctx, ports.ListOpts{Cursor: cursor, Limit: ports.MaxPageLimit})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" {
			return all, nil
		}
		cursor = page.NextCursor
	}
}

func deleteAllRepoItems[T any](ctx context.Context, repo ports.Repo[T], getID func(T) string) (int, error) {
	items, err := listAllRepoItems(ctx, repo)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, item := range items {
		id := getID(item)
		if id == "" {
			continue
		}
		if err := repo.Delete(ctx, id); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

// DeterministicULID derives a stable 26-character Crockford Base32 ULID from
// entity and its natural-key values so manifests that omit synthetic ULID PKs
// stay deterministic and idempotent across runs.
func DeterministicULID(entity string, naturalKey []string, rec Record) string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	var b strings.Builder
	b.WriteString(entity)
	for _, k := range naturalKey {
		b.WriteByte(0)
		b.WriteString(k)
		b.WriteByte('=')
		raw, _ := json.Marshal(rec[k])
		b.Write(raw)
	}
	sum := sha256.Sum256([]byte(b.String()))
	// Encode 128 bits (sum[:16]) into 26 Crockford Base32 characters (ULID format).
	var out [26]byte
	// Top 2 bits of sum[0] fit in the first char (max '7' for valid ULID).
	out[0] = alphabet[(sum[0]&0xE0)>>5]
	// Pack remaining 125 bits cleanly from sum[0..15].
	var acc uint64
	var bits uint
	idx := 1
	// Start after top 3 bits of sum[0]:
	acc = uint64(sum[0] & 0x1F)
	bits = 5
	for _, byt := range sum[1:16] {
		acc = (acc << 8) | uint64(byt)
		bits += 8
		for bits >= 5 && idx < 26 {
			bits -= 5
			out[idx] = alphabet[(acc>>bits)&0x1F]
			idx++
		}
	}
	for idx < 26 {
		out[idx] = alphabet[0]
		idx++
	}
	return string(out[:])
}

func matchesNaturalKey(existing, desired Record, naturalKey []string) bool {
	for _, k := range naturalKey {
		if !valuesEqual(existing[k], desired[k]) {
			return false
		}
	}
	return true
}

func recordsSubsetEqual(existing, desired Record) bool {
	for k, v := range desired {
		ev, ok := existing[k]
		if !ok {
			if v != nil {
				return false
			}
			continue
		}
		if !valuesEqual(ev, v) {
			return false
		}
	}
	return true
}

func valuesEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	if errA == nil && errB == nil {
		return string(ja) == string(jb)
	}
	return reflect.DeepEqual(a, b)
}

func cloneRecord(r Record) Record {
	out := make(Record, len(r))
	for k, v := range r {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		cp := make(map[string]any, len(tv))
		for k, val := range tv {
			cp[k] = cloneValue(val)
		}
		return cp
	case []any:
		cp := make([]any, len(tv))
		for i, val := range tv {
			cp[i] = cloneValue(val)
		}
		return cp
	case []byte:
		return slices.Clone(tv)
	default:
		return v
	}
}
