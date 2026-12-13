package create

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// MaxTeamImportBots bounds how many bots may be imported from a single team YAML file.
	MaxTeamImportBots = 50

	// MaxMemoryFileBytes bounds any single imported MEMORY.md or memory/*.md file.
	MaxMemoryFileBytes = 512 << 10 // 512 KiB
)

// ImportOptions configures single-bot imports (export YAML or agent folder).
type ImportOptions struct {
	NameOverride        string
	StartRoutinesPaused bool
	Actor               string
	Origin              string
	Untrusted           bool
	RunID               string
	IdempotencyKey      string
}

// ImportTeamOptions configures multi-bot team YAML imports (e.g., OpenMausBot team configs).
type ImportTeamOptions struct {
	NamePrefix          string
	StartRoutinesPaused bool
	Actor               string
	Origin              string
	Untrusted           bool
	RunID               string
	IdempotencyKey      string
}

// AgentFile represents one file in an in-memory agent folder passed to ImportAgentFiles.
type AgentFile struct {
	Path    string
	Content []byte
	Mode    uint32
}

// SkippedItem reports an unsupported non-secret file encountered during import.
type SkippedItem struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// ImportedSkill summarizes a SKL-LOADER-validated skill imported alongside a bot.
type ImportedSkill struct {
	Name        string `json:"name"`
	Digest      string `json:"digest"`
	SkillID     string `json:"skill_id,omitempty"`
	Revision    int    `json:"revision"`
	ScriptCount int    `json:"script_count,omitempty"`
}

// ImportResult reports the created bot, extra memory files, imported skills,
// unapproved scripts (D-041: never auto-approved), and any skipped unsupported files.
type ImportResult struct {
	Created           CreatedBot      `json:"created"`
	MemoryFiles       []string        `json:"memory_files,omitempty"`
	Skills            []ImportedSkill `json:"skills,omitempty"`
	UnapprovedScripts []string        `json:"unapproved_scripts,omitempty"`
	Skipped           []SkippedItem   `json:"skipped,omitempty"`
}

// TeamImportResult reports all bots created from a multi-bot team YAML import.
type TeamImportResult struct {
	TeamName string        `json:"team_name,omitempty"`
	Bots     []CreatedBot  `json:"bots"`
	Skipped  []SkippedItem `json:"skipped,omitempty"`
}

// ImportExportYAML imports a single HUGO export or bot template YAML document,
// validating that it carries no secrets, tokens, or connections before persisting.
func (s *Service) ImportExportYAML(ctx context.Context, raw []byte, opts ImportOptions) (ImportResult, error) {
	ctx, span := s.tracer.Start(ctx, "roster.create.import_export")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return ImportResult{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return ImportResult{}, err
	}
	if err := validateHumanActor(opts.Actor, opts.Origin, opts.Untrusted, false); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		s.logOutcome(ctx, accountID, "", opts.RunID, "import_export", "untrusted_rejected")
		return ImportResult{}, err
	}

	tpl, err := ParseTemplate(raw, s.knownSecrets...)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_export")
		s.logOutcome(ctx, accountID, "", opts.RunID, "import_export", "invalid_export")
		return ImportResult{}, err
	}
	if ov := strings.TrimSpace(opts.NameOverride); ov != "" {
		tpl.Name = ov
		if err := ValidateTemplate(&tpl, s.knownSecrets...); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "invalid_name")
			return ImportResult{}, err
		}
	}

	created, err := s.ApplyTemplate(ctx, ApplyTemplateInput{
		Template:            tpl,
		StartRoutinesPaused: opts.StartRoutinesPaused,
		Actor:               opts.Actor,
		RunID:               opts.RunID,
		IdempotencyKey:      opts.IdempotencyKey,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "apply_failed")
		return ImportResult{}, err
	}

	span.SetStatus(codes.Ok, "imported")
	s.logOutcome(ctx, accountID, created.Bot.ID, opts.RunID, "import_export", "imported")
	return ImportResult{Created: created}, nil
}

// ImportExportFile reads and imports a HUGO export/template YAML file from disk,
// rejecting symlinks, secret filenames, and oversized files.
func (s *Service) ImportExportFile(ctx context.Context, filePath string, opts ImportOptions) (ImportResult, error) {
	if isForbiddenSecretFilename(filepath.Base(filePath)) {
		return ImportResult{}, fmt.Errorf("%w: forbidden secret/credential file %q", ErrSecretInTemplate, filepath.Base(filePath))
	}
	raw, err := readRegularBoundedFile(filePath, MaxTemplateBytes)
	if err != nil {
		return ImportResult{}, err
	}
	return s.ImportExportYAML(ctx, raw, opts)
}

// --- Multi-bot Team YAML Import (OpenMausBot / team config) ---

type teamFileDoc struct {
	SchemaVersion int             `yaml:"schema_version,omitempty"`
	Name          string          `yaml:"name,omitempty"`
	Team          string          `yaml:"team,omitempty"`
	Description   string          `yaml:"description,omitempty"`
	Bots          []teamBotRecord `yaml:"bots,omitempty"`
	Agents        []teamBotRecord `yaml:"agents,omitempty"`
}

type teamBotRecord struct {
	Name           string                  `yaml:"name,omitempty"`
	ID             string                  `yaml:"id,omitempty"`
	Avatar         string                  `yaml:"avatar,omitempty"`
	Instructions   string                  `yaml:"instructions,omitempty"`
	Role           string                  `yaml:"role,omitempty"`
	Persona        string                  `yaml:"persona,omitempty"`
	SystemPrompt   string                  `yaml:"system_prompt,omitempty"`
	Model          *TemplateModelRef       `yaml:"model,omitempty"`
	Models         *TemplateModels         `yaml:"models,omitempty"`
	Computer       *TemplateComputer       `yaml:"computer,omitempty"`
	BrowserRouting *TemplateBrowserRouting `yaml:"browser_routing,omitempty"`
	ApprovalMode   string                  `yaml:"approval_mode,omitempty"`
	MemoryOn       *bool                   `yaml:"memory_on,omitempty"`
	Grants         *TemplateGrants         `yaml:"grants,omitempty"`
	Tools          []string                `yaml:"tools,omitempty"`
	Skills         []string                `yaml:"skills,omitempty"`
	Schedule       string                  `yaml:"schedule,omitempty"`
	Timezone       string                  `yaml:"timezone,omitempty"`
	Routines       []routineImportRecord   `yaml:"routines,omitempty"`
}

type routineImportRecord struct {
	Name          string            `yaml:"name"`
	Instruction   string            `yaml:"instruction"`
	Schedule      string            `yaml:"schedule,omitempty"`
	Cron          string            `yaml:"cron,omitempty"`
	Preset        string            `yaml:"preset,omitempty"`
	Hour          *int              `yaml:"hour,omitempty"`
	Minute        *int              `yaml:"minute,omitempty"`
	TZ            string            `yaml:"tz,omitempty"`
	Timezone      string            `yaml:"timezone,omitempty"`
	Triggers      []TemplateTrigger `yaml:"triggers,omitempty"`
	Model         *TemplateModelRef `yaml:"model,omitempty"`
	Enabled       *bool             `yaml:"enabled,omitempty"`
	RememberItems *bool             `yaml:"remember_items,omitempty"`
	Retry         string            `yaml:"retry,omitempty"`
}

// ImportTeamYAML imports a multi-bot team YAML file (such as an OpenMausBot
// team config with `bots:` or `agents:`). Every bot definition is strictly
// validated against secret/connection and schema rules before any bot is written.
func (s *Service) ImportTeamYAML(ctx context.Context, raw []byte, opts ImportTeamOptions) (TeamImportResult, error) {
	ctx, span := s.tracer.Start(ctx, "roster.create.import_team")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return TeamImportResult{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return TeamImportResult{}, err
	}
	if err := validateHumanActor(opts.Actor, opts.Origin, opts.Untrusted, false); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		s.logOutcome(ctx, accountID, "", opts.RunID, "import_team", "untrusted_rejected")
		return TeamImportResult{}, err
	}
	if s.bots == nil {
		return TeamImportResult{}, fmt.Errorf("%w: bot repository is not configured", ports.ErrProviderUnavailable)
	}
	if int64(len(raw)) > MaxImportBytes {
		return TeamImportResult{}, fmt.Errorf("%w: team yaml exceeds %d bytes", ErrInvalidTemplate, MaxImportBytes)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return TeamImportResult{}, fmt.Errorf("%w: empty team yaml", ErrInvalidTemplate)
	}

	idem := strings.TrimSpace(opts.IdempotencyKey)
	if idem != "" {
		if cached, ok := s.loadIdem(accountID, "import_team", idem); ok {
			if prev, ok := cached.(TeamImportResult); ok {
				span.SetStatus(codes.Ok, "idempotent_replay")
				return cloneTeamImportResult(prev), nil
			}
		}
	}

	// Recursive AST scan rejects any secret/token/connection key anywhere in the team file.
	var rootNode yaml.Node
	nodeDec := yaml.NewDecoder(bytes.NewReader(trimmed))
	if err := nodeDec.Decode(&rootNode); err != nil {
		return TeamImportResult{}, fmt.Errorf("%w: malformed team yaml: %v", ErrInvalidTemplate, err)
	}
	var extra any
	if err := nodeDec.Decode(&extra); err != io.EOF {
		return TeamImportResult{}, fmt.Errorf("%w: multiple YAML documents are not allowed", ErrInvalidTemplate)
	}
	if badKey := findForbiddenYAMLKey(&rootNode); badKey != "" {
		return TeamImportResult{}, fmt.Errorf("%w: team yaml contains forbidden key %q", ErrSecretInTemplate, badKey)
	}

	var doc teamFileDoc
	dec := yaml.NewDecoder(bytes.NewReader(trimmed))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, ErrSecretInTemplate) || errors.Is(err, ErrInvalidTemplate) {
			return TeamImportResult{}, err
		}
		return TeamImportResult{}, fmt.Errorf("%w: %v", ErrInvalidTemplate, err)
	}

	if doc.SchemaVersion != 0 && doc.SchemaVersion != 1 {
		return TeamImportResult{}, fmt.Errorf("%w: unsupported team schema_version %d", ErrInvalidTemplate, doc.SchemaVersion)
	}

	entries := make([]teamBotRecord, 0, len(doc.Bots)+len(doc.Agents))
	entries = append(entries, doc.Bots...)
	entries = append(entries, doc.Agents...)
	if len(entries) == 0 {
		return TeamImportResult{}, fmt.Errorf("%w: team yaml must define at least one bot in bots or agents", ErrInvalidTemplate)
	}
	if len(entries) > MaxTeamImportBots {
		return TeamImportResult{}, fmt.Errorf("%w: team yaml exceeds maximum of %d bots", ErrInvalidTemplate, MaxTeamImportBots)
	}

	teamName := firstNonEmpty(strings.TrimSpace(doc.Name), strings.TrimSpace(doc.Team))
	if teamName != "" {
		if bad, reason := containsSecretMaterial(teamName, s.knownSecrets); bad {
			return TeamImportResult{}, fmt.Errorf("%w: team name contains %s", ErrSecretInTemplate, reason)
		}
	}

	// Validate every bot template upfront before persisting anything.
	templates := make([]BotTemplate, 0, len(entries))
	prefix := strings.TrimSpace(opts.NamePrefix)
	for i, rec := range entries {
		tpl, err := s.teamRecordToTemplate(rec, prefix)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "invalid_entry")
			s.logOutcome(ctx, accountID, "", opts.RunID, "import_team", "invalid_entry")
			return TeamImportResult{}, fmt.Errorf("team bot[%d]: %w", i, err)
		}
		templates = append(templates, tpl)
	}

	// Persist all validated bots in one atomic transaction so partial failure rolls back cleanly.
	createdBots := make([]CreatedBot, 0, len(templates))
	err = s.inTx(ctx, func(txCtx context.Context) error {
		for _, tpl := range templates {
			cb, perr := s.persistBotRowsInTx(txCtx, accountID, tpl, persistOptions{
				startRoutinesPaused: opts.StartRoutinesPaused,
			})
			if perr != nil {
				return perr
			}
			createdBots = append(createdBots, cb)
		}
		return nil
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_failed")
		s.logOutcome(ctx, accountID, "", opts.RunID, "import_team", "persist_failed")
		return TeamImportResult{}, err
	}

	actor := firstNonEmpty(strings.TrimSpace(opts.Actor), "system")
	for _, cb := range createdBots {
		s.publishConfigChanged(ctx, accountID, cb.Bot.ID, opts.RunID, "bot", cb.Bot.ID, cb.Bot.Version, 0, actor, "import_team")
		s.logOutcome(ctx, accountID, cb.Bot.ID, opts.RunID, "import_team", "created")
	}

	res := TeamImportResult{
		TeamName: teamName,
		Bots:     createdBots,
	}
	if idem != "" {
		s.storeIdem(accountID, "import_team", idem, cloneTeamImportResult(res))
	}

	span.SetAttributes(attribute.Int("imported_bot_count", len(createdBots)))
	span.SetStatus(codes.Ok, "imported")
	return res, nil
}

func (s *Service) teamRecordToTemplate(rec teamBotRecord, namePrefix string) (BotTemplate, error) {
	name := firstNonEmpty(strings.TrimSpace(rec.Name), strings.TrimSpace(rec.ID))
	if namePrefix != "" && name != "" {
		name = namePrefix + " " + name
	}
	instructions := firstNonEmpty(
		strings.TrimSpace(rec.Instructions),
		strings.TrimSpace(rec.SystemPrompt),
		strings.TrimSpace(rec.Persona),
		strings.TrimSpace(rec.Role),
	)

	var models *TemplateModels
	if rec.Models != nil {
		models = cloneTemplateModels(rec.Models)
	}
	if rec.Model != nil && strings.TrimSpace(rec.Model.Model) != "" {
		if models == nil {
			models = &TemplateModels{}
		}
		models.Main = cloneModelRef(rec.Model)
	}

	var grants TemplateGrants
	if rec.Grants != nil {
		grants = *cloneTemplateGrants(rec.Grants)
	}
	for _, t := range rec.Tools {
		tok := strings.TrimSpace(t)
		if tok == "" {
			continue
		}
		if isKnownBuiltinToolFamily(tok) {
			grants.Builtin = append(grants.Builtin, strings.ToLower(tok))
		} else {
			grants.MCP = append(grants.MCP, tok)
		}
	}
	for _, sk := range rec.Skills {
		if tok := strings.TrimSpace(sk); tok != "" {
			grants.Skills = append(grants.Skills, tok)
		}
	}

	tz := firstNonEmpty(strings.TrimSpace(rec.Timezone), s.defaultTimezone)
	var routines []TemplateRoutine
	for _, rr := range rec.Routines {
		tr, err := s.routineImportToTemplate(rr, tz)
		if err != nil {
			return BotTemplate{}, err
		}
		routines = append(routines, tr)
	}
	if len(routines) == 0 && strings.TrimSpace(rec.Schedule) != "" {
		trig, err := triggerFromSchedulePhrase(rec.Schedule, tz)
		if err != nil {
			return BotTemplate{}, err
		}
		enabled := true
		routines = append(routines, TemplateRoutine{
			Name:        name + " schedule",
			Instruction: instructions,
			Triggers:    []TemplateTrigger{trig},
			Enabled:     &enabled,
		})
	}

	tpl := BotTemplate{
		SchemaVersion:  1,
		Name:           name,
		Avatar:         strings.TrimSpace(rec.Avatar),
		Instructions:   instructions,
		Models:         models,
		Computer:       cloneTemplateComputer(rec.Computer),
		BrowserRouting: cloneBrowserRouting(rec.BrowserRouting),
		ApprovalMode:   strings.TrimSpace(rec.ApprovalMode),
		MemoryOn:       cloneBoolPtr(rec.MemoryOn),
		Routines:       routines,
	}
	if !grants.IsEmpty() {
		tpl.Grants = &grants
	}
	if err := ValidateTemplate(&tpl, s.knownSecrets...); err != nil {
		return BotTemplate{}, err
	}
	return tpl, nil
}

func (s *Service) routineImportToTemplate(rr routineImportRecord, defaultTZ string) (TemplateRoutine, error) {
	return normalizeProposalRoutine(proposalRoutineInput{
		Name:          rr.Name,
		Instruction:   rr.Instruction,
		Schedule:      rr.Schedule,
		Cron:          rr.Cron,
		Preset:        rr.Preset,
		Hour:          rr.Hour,
		Minute:        rr.Minute,
		TZ:            rr.TZ,
		Timezone:      rr.Timezone,
		Triggers:      rr.Triggers,
		Model:         rr.Model,
		Enabled:       rr.Enabled,
		RememberItems: rr.RememberItems,
		Retry:         rr.Retry,
	}, defaultTZ)
}

// --- Agent Folder Import (SOUL.md, MEMORY.md, memory/*.md, routines/*.yaml, skills/) ---

type soulFrontMatter struct {
	Name           string                  `yaml:"name,omitempty"`
	Avatar         string                  `yaml:"avatar,omitempty"`
	Model          *TemplateModelRef       `yaml:"model,omitempty"`
	Models         *TemplateModels         `yaml:"models,omitempty"`
	Computer       *TemplateComputer       `yaml:"computer,omitempty"`
	BrowserRouting *TemplateBrowserRouting `yaml:"browser_routing,omitempty"`
	ApprovalMode   string                  `yaml:"approval_mode,omitempty"`
	MemoryOn       *bool                   `yaml:"memory_on,omitempty"`
	Grants         *TemplateGrants         `yaml:"grants,omitempty"`
	Tools          []string                `yaml:"tools,omitempty"`
	Skills         []string                `yaml:"skills,omitempty"`
}

type validatedImportSkill struct {
	dirName string
	loaded  *loader.Skill
	files   []loader.InputFile
}

// ImportAgentFolder imports a portable agent folder from disk (`SOUL.md`,
// optional `bot.yaml`/`template.yaml`/`hugo.yaml`, `MEMORY.md`, `memory/*.md`,
// `routines/*.yaml`, and `skills/<name>/**`). Uses os.OpenRoot to prevent
// symlink escapes and path traversal, validates all skills via SKL-LOADER
// before writing, rejects secret/credential files, and never auto-approves
// imported skill scripts (D-041).
func (s *Service) ImportAgentFolder(ctx context.Context, dir string, opts ImportOptions) (ImportResult, error) {
	ctx, span := s.tracer.Start(ctx, "roster.create.import_agent_folder")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return ImportResult{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return ImportResult{}, err
	}
	if err := validateHumanActor(opts.Actor, opts.Origin, opts.Untrusted, false); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		s.logOutcome(ctx, accountID, "", opts.RunID, "import_folder", "untrusted_rejected")
		return ImportResult{}, err
	}

	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || cleanDir == "." {
		return ImportResult{}, fmt.Errorf("%w: agent folder path is required", ErrInvalidTemplate)
	}
	topInfo, err := os.Lstat(cleanDir)
	if err != nil {
		return ImportResult{}, fmt.Errorf("%w: stat agent folder: %v", ErrInvalidTemplate, err)
	}
	if topInfo.Mode()&fs.ModeSymlink != 0 {
		return ImportResult{}, fmt.Errorf("%w: agent folder root must not be a symlink", ErrInvalidTemplate)
	}
	if !topInfo.IsDir() {
		return ImportResult{}, fmt.Errorf("%w: agent folder path is not a directory", ErrInvalidTemplate)
	}

	root, err := os.OpenRoot(cleanDir)
	if err != nil {
		return ImportResult{}, fmt.Errorf("%w: open agent folder: %v", ErrInvalidTemplate, err)
	}
	defer func() { _ = root.Close() }()

	files, err := collectConfinedFiles(root)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "collect_failed")
		s.logOutcome(ctx, accountID, "", opts.RunID, "import_folder", "collect_failed")
		return ImportResult{}, err
	}

	return s.ImportAgentFiles(ctx, filepath.Base(cleanDir), files, opts)
}

// ImportAgentFiles imports an agent folder provided in memory (paths relative to
// the folder root using forward slashes). Performs the same path confinement,
// secret-file rejection, SKL-LOADER skill validation, and atomic persistence as
// ImportAgentFolder.
func (s *Service) ImportAgentFiles(ctx context.Context, folderName string, files []AgentFile, opts ImportOptions) (ImportResult, error) {
	ctx, span := s.tracer.Start(ctx, "roster.create.import_agent_files")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return ImportResult{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return ImportResult{}, err
	}
	if err := validateHumanActor(opts.Actor, opts.Origin, opts.Untrusted, false); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		s.logOutcome(ctx, accountID, "", opts.RunID, "import_folder", "untrusted_rejected")
		return ImportResult{}, err
	}
	if s.bots == nil {
		return ImportResult{}, fmt.Errorf("%w: bot repository is not configured", ports.ErrProviderUnavailable)
	}

	idem := strings.TrimSpace(opts.IdempotencyKey)
	if idem != "" {
		if cached, ok := s.loadIdem(accountID, "import_folder", idem); ok {
			if prev, ok := cached.(ImportResult); ok {
				span.SetStatus(codes.Ok, "idempotent_replay")
				return cloneImportResult(prev), nil
			}
		}
	}

	if len(files) == 0 {
		return ImportResult{}, fmt.Errorf("%w: agent folder contains no files", ErrInvalidTemplate)
	}
	if len(files) > MaxImportFiles {
		return ImportResult{}, fmt.Errorf("%w: agent folder exceeds %d files", ErrInvalidTemplate, MaxImportFiles)
	}

	var totalBytes int64
	seenPaths := make(map[string]struct{}, len(files))
	normalized := make([]AgentFile, 0, len(files))
	for _, f := range files {
		rel, err := cleanRelativePath(f.Path)
		if err != nil {
			return ImportResult{}, err
		}
		if _, dup := seenPaths[rel]; dup {
			return ImportResult{}, fmt.Errorf("%w: duplicate file path %q", ErrInvalidTemplate, rel)
		}
		seenPaths[rel] = struct{}{}

		if isForbiddenSecretPath(rel) {
			return ImportResult{}, fmt.Errorf("%w: agent folder contains forbidden secret/credential file %q", ErrSecretInTemplate, rel)
		}
		totalBytes += int64(len(f.Content))
		if totalBytes > MaxImportBytes {
			return ImportResult{}, fmt.Errorf("%w: agent folder exceeds %d bytes", ErrInvalidTemplate, MaxImportBytes)
		}
		normalized = append(normalized, AgentFile{
			Path:    rel,
			Content: f.Content,
			Mode:    f.Mode,
		})
	}
	sort.Slice(normalized, func(i, j int) bool { return normalized[i].Path < normalized[j].Path })

	var (
		manifestRaw  []byte
		manifestPath string
		soulRaw      []byte
		hasSoul      bool
		memoryFiles  = make(map[string]string)
		routineFiles []AgentFile
		skillGroups  = make(map[string][]loader.InputFile)
		skipped      []SkippedItem
	)

	for _, f := range normalized {
		lower := strings.ToLower(f.Path)
		switch {
		case lower == "bot.yaml" || lower == "bot.yml" || lower == "template.yaml" || lower == "template.yml" || lower == "hugo.yaml" || lower == "hugo.yml":
			if manifestPath != "" {
				skipped = append(skipped, SkippedItem{Path: f.Path, Reason: "additional manifest ignored (already loaded " + manifestPath + ")"})
				continue
			}
			manifestPath = f.Path
			manifestRaw = f.Content

		case lower == "soul.md":
			hasSoul = true
			soulRaw = f.Content

		case lower == "memory.md":
			content, err := validateImportedMemoryFile("MEMORY.md", f.Content, s.knownSecrets)
			if err != nil {
				return ImportResult{}, err
			}
			memoryFiles["MEMORY.md"] = content

		case strings.HasPrefix(lower, "memory/") && strings.HasSuffix(lower, ".md"):
			content, err := validateImportedMemoryFile(f.Path, f.Content, s.knownSecrets)
			if err != nil {
				return ImportResult{}, err
			}
			memoryFiles[f.Path] = content

		case strings.HasPrefix(lower, "routines/") && (strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")):
			routineFiles = append(routineFiles, f)

		case strings.HasPrefix(lower, "skills/"):
			rest := f.Path[len("skills/"):]
			slash := strings.IndexByte(rest, '/')
			if slash <= 0 || slash == len(rest)-1 {
				skipped = append(skipped, SkippedItem{Path: f.Path, Reason: "top-level file inside skills/ is not a skill folder"})
				continue
			}
			skillDir := rest[:slash]
			innerPath := rest[slash+1:]
			mode := f.Mode
			if mode == 0 {
				mode = 0o644
			}
			skillGroups[skillDir] = append(skillGroups[skillDir], loader.InputFile{
				Path:    innerPath,
				Content: f.Content,
				Mode:    mode,
			})

		default:
			skipped = append(skipped, SkippedItem{Path: f.Path, Reason: "unsupported file in agent folder"})
		}
	}

	var tpl BotTemplate
	if len(manifestRaw) > 0 {
		parsed, err := ParseTemplate(manifestRaw, s.knownSecrets...)
		if err != nil {
			return ImportResult{}, fmt.Errorf("%s: %w", manifestPath, err)
		}
		tpl = parsed
	}

	if hasSoul {
		if !utf8.Valid(soulRaw) {
			return ImportResult{}, fmt.Errorf("%w: SOUL.md must be valid UTF-8", ErrInvalidTemplate)
		}
		fm, body, err := parseSoulMarkdown(soulRaw, s.knownSecrets)
		if err != nil {
			return ImportResult{}, err
		}
		if body != "" {
			tpl.Instructions = body
		}
		if fm != nil {
			mergeSoulFrontMatter(&tpl, fm)
		}
		if strings.TrimSpace(tpl.Name) == "" {
			if heading := extractMarkdownHeading(body); heading != "" {
				tpl.Name = heading
			}
		}
	}

	if ov := strings.TrimSpace(opts.NameOverride); ov != "" {
		tpl.Name = ov
	}
	if strings.TrimSpace(tpl.Name) == "" {
		tpl.Name = sanitizeFolderBotName(folderName)
	}

	// Parse and validate every routines/*.yaml file before any DB write.
	for _, rf := range routineFiles {
		parsed, err := s.parseRoutineFile(rf.Path, rf.Content)
		if err != nil {
			return ImportResult{}, err
		}
		tpl.Routines = append(tpl.Routines, parsed...)
	}

	// Validate every skills/<name>/** folder through SKL-LOADER before any DB write.
	validatedSkills, unapprovedScripts, err := s.validateImportSkills(skillGroups)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_skill")
		s.logOutcome(ctx, accountID, "", opts.RunID, "import_folder", "invalid_skill")
		return ImportResult{}, err
	}
	if len(validatedSkills) > 0 {
		if tpl.Grants == nil {
			tpl.Grants = &TemplateGrants{}
		}
		for _, vs := range validatedSkills {
			tpl.Grants.Skills = append(tpl.Grants.Skills, vs.loaded.Name)
		}
	}

	// Validate the assembled BotTemplate completely before touching any store.
	if err := ValidateTemplate(&tpl, s.knownSecrets...); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_template")
		s.logOutcome(ctx, accountID, "", opts.RunID, "import_folder", "invalid_template")
		return ImportResult{}, err
	}

	created, err := s.persistBotFromTemplate(ctx, accountID, tpl, persistOptions{
		startRoutinesPaused: opts.StartRoutinesPaused,
		extraMemoryFiles:    memoryFiles,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_failed")
		s.logOutcome(ctx, accountID, "", opts.RunID, "import_folder", "persist_failed")
		return ImportResult{}, err
	}

	// Persist validated skills in SKL-STORE (if configured) and register into per-bot loader.Index.
	// Per D-041, imported skill scripts are NEVER auto-approved into skill_script_approvals.
	actor := firstNonEmpty(strings.TrimSpace(opts.Actor), "system")
	importedSkills := make([]ImportedSkill, 0, len(validatedSkills))
	var botIndex *loader.Index
	if s.skillIndexForBot != nil {
		botIndex = s.skillIndexForBot(created.Bot.ID)
	}
	for _, vs := range validatedSkills {
		skSummary := ImportedSkill{
			Name:        vs.loaded.Name,
			Digest:      vs.loaded.Digest,
			Revision:    1,
			ScriptCount: len(vs.loaded.Scripts),
		}
		if s.skillStore != nil {
			botID := created.Bot.ID
			enabled := true
			saved, serr := s.skillStore.Create(ctx, skillstore.CreateRequest{
				BotID:          &botID,
				Source:         loader.SourceAuthored,
				Scope:          loader.ScopeBot,
				Enabled:        &enabled,
				Files:          vs.files,
				Author:         actor,
				RunID:          opts.RunID,
				ExpectedDigest: vs.loaded.Digest,
			})
			if serr != nil {
				span.RecordError(serr)
				span.SetStatus(codes.Error, "skill_store_failed")
				s.logOutcome(ctx, accountID, created.Bot.ID, opts.RunID, "import_folder", "skill_store_failed")
				return ImportResult{}, fmt.Errorf("roster/create: persist imported skill %q: %w", vs.loaded.Name, serr)
			}
			skSummary.SkillID = saved.Skill.ID
			skSummary.Revision = saved.Revision.Revision
			skSummary.Digest = saved.Loaded.Digest
		} else if botIndex != nil {
			if perr := botIndex.Put(vs.loaded); perr != nil {
				return ImportResult{}, fmt.Errorf("roster/create: index imported skill %q: %w", vs.loaded.Name, perr)
			}
		}
		importedSkills = append(importedSkills, skSummary)
	}

	s.publishConfigChanged(ctx, accountID, created.Bot.ID, opts.RunID, "bot", created.Bot.ID, created.Bot.Version, 0, actor, "import_folder")

	memPaths := make([]string, 0, len(memoryFiles))
	for p := range memoryFiles {
		memPaths = append(memPaths, p)
	}
	sort.Strings(memPaths)
	sort.Strings(unapprovedScripts)

	res := ImportResult{
		Created:           created,
		MemoryFiles:       memPaths,
		Skills:            importedSkills,
		UnapprovedScripts: unapprovedScripts,
		Skipped:           skipped,
	}
	if idem != "" {
		s.storeIdem(accountID, "import_folder", idem, cloneImportResult(res))
	}

	span.SetAttributes(
		attribute.Int("routine_count", len(created.Routines)),
		attribute.Int("skill_count", len(importedSkills)),
		attribute.Int("memory_file_count", len(memPaths)),
		attribute.Int("skipped_count", len(skipped)),
	)
	span.SetStatus(codes.Ok, "imported")
	s.logOutcome(ctx, accountID, created.Bot.ID, opts.RunID, "import_folder", "imported")
	return res, nil
}

// --- Folder Collection & Parsing Helpers ---

func collectConfinedFiles(root *os.Root) ([]AgentFile, error) {
	var (
		files      []AgentFile
		totalBytes int64
	)

	var walk func(relDir string) error
	walk = func(relDir string) error {
		openTarget := relDir
		if openTarget == "" {
			openTarget = "."
		}
		dirFile, err := root.Open(openTarget)
		if err != nil {
			return fmt.Errorf("%w: open directory %q: %v", ErrInvalidTemplate, openTarget, err)
		}
		entries, rerr := dirFile.ReadDir(-1)
		_ = dirFile.Close()
		if rerr != nil {
			return fmt.Errorf("%w: read directory %q: %v", ErrInvalidTemplate, openTarget, rerr)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

		for _, ent := range entries {
			name := ent.Name()
			relPath := name
			if relDir != "" {
				relPath = relDir + "/" + name
			}

			linfo, lerr := root.Lstat(relPath)
			if lerr != nil {
				return fmt.Errorf("%w: stat %q: %v", ErrInvalidTemplate, relPath, lerr)
			}
			if linfo.Mode()&fs.ModeSymlink != 0 {
				return fmt.Errorf("%w: symlinks are not allowed in agent folder (%q)", ErrInvalidTemplate, relPath)
			}
			if linfo.IsDir() {
				if isForbiddenSecretDirName(name) {
					return fmt.Errorf("%w: forbidden secret/credential directory %q", ErrSecretInTemplate, relPath)
				}
				if err := walk(relPath); err != nil {
					return err
				}
				continue
			}
			if !linfo.Mode().IsRegular() {
				return fmt.Errorf("%w: non-regular file %q is not allowed", ErrInvalidTemplate, relPath)
			}
			if isForbiddenSecretPath(relPath) {
				return fmt.Errorf("%w: agent folder contains forbidden secret/credential file %q", ErrSecretInTemplate, relPath)
			}
			if len(files)+1 > MaxImportFiles {
				return fmt.Errorf("%w: agent folder exceeds %d files", ErrInvalidTemplate, MaxImportFiles)
			}
			if linfo.Size() > MaxImportBytes || totalBytes+linfo.Size() > MaxImportBytes {
				return fmt.Errorf("%w: agent folder exceeds %d bytes", ErrInvalidTemplate, MaxImportBytes)
			}

			f, oerr := root.Open(relPath)
			if oerr != nil {
				return fmt.Errorf("%w: open file %q: %v", ErrInvalidTemplate, relPath, oerr)
			}
			remaining := MaxImportBytes - totalBytes
			raw, rdErr := io.ReadAll(io.LimitReader(f, remaining+1))
			_ = f.Close()
			if rdErr != nil {
				return fmt.Errorf("%w: read file %q: %v", ErrInvalidTemplate, relPath, rdErr)
			}
			if int64(len(raw)) > remaining {
				return fmt.Errorf("%w: agent folder exceeds %d bytes", ErrInvalidTemplate, MaxImportBytes)
			}
			totalBytes += int64(len(raw))
			files = append(files, AgentFile{
				Path:    relPath,
				Content: raw,
				Mode:    uint32(linfo.Mode().Perm()),
			})
		}
		return nil
	}

	if err := walk(""); err != nil {
		return nil, err
	}
	return files, nil
}

func cleanRelativePath(raw string) (string, error) {
	p := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if p == "" {
		return "", fmt.Errorf("%w: empty file path", ErrInvalidTemplate)
	}
	if strings.HasPrefix(p, "/") || strings.ContainsRune(p, '\x00') {
		return "", fmt.Errorf("%w: absolute or null-byte path %q is not allowed", ErrInvalidTemplate, raw)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: unsafe relative path %q", ErrInvalidTemplate, raw)
		}
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: path %q escapes folder root", ErrInvalidTemplate, raw)
	}
	return cleaned, nil
}

func isForbiddenSecretPath(relPath string) bool {
	parts := strings.Split(strings.ReplaceAll(relPath, "\\", "/"), "/")
	for i, seg := range parts {
		if i < len(parts)-1 && isForbiddenSecretDirName(seg) {
			return true
		}
	}
	return isForbiddenSecretFilename(parts[len(parts)-1])
}

func isForbiddenSecretDirName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case ".ssh", ".aws", ".gnupg", "secrets", "credentials", "tokens", "connections":
		return true
	default:
		return false
	}
}

func isForbiddenSecretFilename(base string) bool {
	low := strings.ToLower(strings.TrimSpace(base))
	if low == "" {
		return false
	}
	if low == ".env" || strings.HasPrefix(low, ".env.") {
		return true
	}
	switch low {
	case ".netrc", "_netrc", "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa",
		"auth.json", "credentials.json", "credentials.yaml", "credentials.yml",
		"secrets.json", "secrets.yaml", "secrets.yml", "secrets.env",
		"tokens.json", "tokens.yaml", "tokens.yml",
		"connections.json", "connections.yaml", "connections.yml",
		"service-account.json", "service_account.json":
		return true
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".kdbx"} {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	for _, prefix := range []string{"secret.", "secrets.", "credential.", "credentials.", "token.", "tokens.", "connection.", "connections."} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return false
}

func validateImportedMemoryFile(filePath string, content []byte, knownSecrets []string) (string, error) {
	if len(content) > MaxMemoryFileBytes {
		return "", fmt.Errorf("%w: memory file %q exceeds %d bytes", ErrInvalidTemplate, filePath, MaxMemoryFileBytes)
	}
	if !utf8.Valid(content) {
		return "", fmt.Errorf("%w: memory file %q must be valid UTF-8", ErrInvalidTemplate, filePath)
	}
	text := string(content)
	if bad, reason := containsSecretMaterial(text, knownSecrets); bad {
		return "", fmt.Errorf("%w: memory file %q contains %s", ErrSecretInTemplate, filePath, reason)
	}
	return text, nil
}

func parseSoulMarkdown(raw []byte, knownSecrets []string) (*soulFrontMatter, string, error) {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, "", fmt.Errorf("%w: SOUL.md is empty", ErrInvalidTemplate)
	}

	if !strings.HasPrefix(trimmed, "---\n") && trimmed != "---" {
		if bad, reason := containsSecretMaterial(trimmed, knownSecrets); bad {
			return nil, "", fmt.Errorf("%w: SOUL.md contains %s", ErrSecretInTemplate, reason)
		}
		return nil, trimmed, nil
	}

	rest := strings.TrimPrefix(trimmed, "---\n")
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		// Unclosed front matter marker; treat whole file as instructions body.
		if bad, reason := containsSecretMaterial(trimmed, knownSecrets); bad {
			return nil, "", fmt.Errorf("%w: SOUL.md contains %s", ErrSecretInTemplate, reason)
		}
		return nil, trimmed, nil
	}

	fmRaw := rest[:idx]
	afterFence := rest[idx+len("\n---"):]
	body := strings.TrimSpace(strings.TrimPrefix(afterFence, "\n"))

	var rootNode yaml.Node
	if err := yaml.Unmarshal([]byte(fmRaw), &rootNode); err != nil {
		return nil, "", fmt.Errorf("%w: malformed SOUL.md front matter: %v", ErrInvalidTemplate, err)
	}
	if badKey := findForbiddenYAMLKey(&rootNode); badKey != "" {
		return nil, "", fmt.Errorf("%w: SOUL.md front matter contains forbidden key %q", ErrSecretInTemplate, badKey)
	}

	var fm soulFrontMatter
	dec := yaml.NewDecoder(strings.NewReader(fmRaw))
	dec.KnownFields(true)
	if err := dec.Decode(&fm); err != nil {
		return nil, "", fmt.Errorf("%w: unsupported SOUL.md front matter: %v", ErrInvalidTemplate, err)
	}
	if bad, reason := containsSecretMaterial(body, knownSecrets); bad {
		return nil, "", fmt.Errorf("%w: SOUL.md contains %s", ErrSecretInTemplate, reason)
	}
	return &fm, body, nil
}

func mergeSoulFrontMatter(tpl *BotTemplate, fm *soulFrontMatter) {
	if strings.TrimSpace(tpl.Name) == "" && strings.TrimSpace(fm.Name) != "" {
		tpl.Name = strings.TrimSpace(fm.Name)
	}
	if strings.TrimSpace(tpl.Avatar) == "" && strings.TrimSpace(fm.Avatar) != "" {
		tpl.Avatar = strings.TrimSpace(fm.Avatar)
	}
	if strings.TrimSpace(tpl.ApprovalMode) == "" && strings.TrimSpace(fm.ApprovalMode) != "" {
		tpl.ApprovalMode = strings.TrimSpace(fm.ApprovalMode)
	}
	if tpl.MemoryOn == nil && fm.MemoryOn != nil {
		tpl.MemoryOn = cloneBoolPtr(fm.MemoryOn)
	}
	if tpl.Models == nil && fm.Models != nil {
		tpl.Models = cloneTemplateModels(fm.Models)
	}
	if fm.Model != nil && strings.TrimSpace(fm.Model.Model) != "" {
		if tpl.Models == nil {
			tpl.Models = &TemplateModels{}
		}
		if tpl.Models.Main == nil {
			tpl.Models.Main = cloneModelRef(fm.Model)
		}
	}
	if tpl.Computer == nil && fm.Computer != nil {
		tpl.Computer = cloneTemplateComputer(fm.Computer)
	}
	if tpl.BrowserRouting == nil && fm.BrowserRouting != nil {
		tpl.BrowserRouting = cloneBrowserRouting(fm.BrowserRouting)
	}
	if fm.Grants != nil || len(fm.Tools) > 0 || len(fm.Skills) > 0 {
		if tpl.Grants == nil {
			tpl.Grants = &TemplateGrants{}
		}
		if fm.Grants != nil {
			tpl.Grants.MCP = append(tpl.Grants.MCP, fm.Grants.MCP...)
			tpl.Grants.Skills = append(tpl.Grants.Skills, fm.Grants.Skills...)
			tpl.Grants.Builtin = append(tpl.Grants.Builtin, fm.Grants.Builtin...)
			tpl.Grants.Delegate = append(tpl.Grants.Delegate, fm.Grants.Delegate...)
			tpl.Grants.Credentials = append(tpl.Grants.Credentials, fm.Grants.Credentials...)
		}
		for _, t := range fm.Tools {
			tok := strings.TrimSpace(t)
			if tok == "" {
				continue
			}
			if isKnownBuiltinToolFamily(tok) {
				tpl.Grants.Builtin = append(tpl.Grants.Builtin, strings.ToLower(tok))
			} else {
				tpl.Grants.MCP = append(tpl.Grants.MCP, tok)
			}
		}
		for _, sk := range fm.Skills {
			if tok := strings.TrimSpace(sk); tok != "" {
				tpl.Grants.Skills = append(tpl.Grants.Skills, tok)
			}
		}
	}
}

func extractMarkdownHeading(body string) string {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") {
			h := strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
			if h != "" && utf8.RuneCountInString(h) <= MaxBotNameRunes {
				return h
			}
		}
	}
	return ""
}

func sanitizeFolderBotName(folderName string) string {
	base := strings.TrimSpace(filepath.Base(folderName))
	if base == "" || base == "." || base == "/" {
		return "Imported Bot"
	}
	base = strings.NewReplacer("-", " ", "_", " ").Replace(base)
	base = strings.Join(strings.Fields(base), " ")
	if base == "" {
		return "Imported Bot"
	}
	return base
}

func (s *Service) parseRoutineFile(filePath string, raw []byte) ([]TemplateRoutine, error) {
	if int64(len(raw)) > MaxTemplateBytes {
		return nil, fmt.Errorf("%w: routine file %q exceeds %d bytes", ErrInvalidTemplate, filePath, MaxTemplateBytes)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: routine file %q is empty", ErrInvalidTemplate, filePath)
	}

	var rootNode yaml.Node
	nodeDec := yaml.NewDecoder(bytes.NewReader(trimmed))
	if err := nodeDec.Decode(&rootNode); err != nil {
		return nil, fmt.Errorf("%w: malformed routine yaml %q: %v", ErrInvalidTemplate, filePath, err)
	}
	var extra any
	if err := nodeDec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%w: routine file %q contains multiple YAML documents", ErrInvalidTemplate, filePath)
	}
	if badKey := findForbiddenYAMLKey(&rootNode); badKey != "" {
		return nil, fmt.Errorf("%w: routine file %q contains forbidden key %q", ErrSecretInTemplate, filePath, badKey)
	}

	docNode := &rootNode
	if docNode.Kind == yaml.DocumentNode && len(docNode.Content) > 0 {
		docNode = docNode.Content[0]
	}

	var records []routineImportRecord
	switch docNode.Kind {
	case yaml.SequenceNode:
		dec := yaml.NewDecoder(bytes.NewReader(trimmed))
		dec.KnownFields(true)
		if err := dec.Decode(&records); err != nil {
			return nil, fmt.Errorf("%w: routine file %q: %v", ErrInvalidTemplate, filePath, err)
		}
	case yaml.MappingNode:
		if hasMappingKey(docNode, "routines") {
			var wrapper struct {
				Routines []routineImportRecord `yaml:"routines"`
			}
			dec := yaml.NewDecoder(bytes.NewReader(trimmed))
			dec.KnownFields(true)
			if err := dec.Decode(&wrapper); err != nil {
				return nil, fmt.Errorf("%w: routine file %q: %v", ErrInvalidTemplate, filePath, err)
			}
			records = wrapper.Routines
		} else {
			var single routineImportRecord
			dec := yaml.NewDecoder(bytes.NewReader(trimmed))
			dec.KnownFields(true)
			if err := dec.Decode(&single); err != nil {
				return nil, fmt.Errorf("%w: routine file %q: %v", ErrInvalidTemplate, filePath, err)
			}
			records = []routineImportRecord{single}
		}
	default:
		return nil, fmt.Errorf("%w: routine file %q must be a YAML mapping or list", ErrInvalidTemplate, filePath)
	}

	if len(records) == 0 {
		return nil, fmt.Errorf("%w: routine file %q defines zero routines", ErrInvalidTemplate, filePath)
	}

	out := make([]TemplateRoutine, 0, len(records))
	for _, rec := range records {
		tr, err := s.routineImportToTemplate(rec, s.defaultTimezone)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filePath, err)
		}
		if len(tr.Triggers) == 0 {
			tr.Triggers = []TemplateTrigger{{Kind: string(fire.TriggerManual)}}
		}
		out = append(out, tr)
	}
	return out, nil
}

func hasMappingKey(node *yaml.Node, key string) bool {
	if node == nil || node.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return true
		}
	}
	return false
}

func (s *Service) validateImportSkills(groups map[string][]loader.InputFile) ([]validatedImportSkill, []string, error) {
	if len(groups) == 0 {
		return nil, nil, nil
	}
	dirNames := make([]string, 0, len(groups))
	for d := range groups {
		dirNames = append(dirNames, d)
	}
	sort.Strings(dirNames)

	opts := make([]loader.LoadOption, 0, len(s.skillLoaderOpts)+2)
	opts = append(opts, loader.WithSource(loader.SourceAuthored), loader.WithScope(loader.ScopeBot))
	opts = append(opts, s.skillLoaderOpts...)

	validated := make([]validatedImportSkill, 0, len(dirNames))
	seenSkillNames := make(map[string]struct{}, len(dirNames))
	var unapprovedScripts []string

	for _, dirName := range dirNames {
		files := groups[dirName]
		sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

		// Scan every UTF-8 file inside the skill bundle for raw secrets/tokens/connections.
		for _, f := range files {
			if isForbiddenSecretPath(f.Path) {
				return nil, nil, fmt.Errorf("%w: skill %q contains forbidden secret file %q", ErrSecretInTemplate, dirName, f.Path)
			}
			if utf8.Valid(f.Content) {
				if bad, reason := containsSecretMaterial(string(f.Content), s.knownSecrets); bad {
					return nil, nil, fmt.Errorf("%w: skill %q file %q contains %s", ErrSecretInTemplate, dirName, f.Path, reason)
				}
			}
		}

		sk, err := loader.LoadFiles(dirName, files, opts...)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: skill %q failed SKL-LOADER validation: %v", ErrInvalidTemplate, dirName, err)
		}
		if _, dup := seenSkillNames[sk.Name]; dup {
			return nil, nil, fmt.Errorf("%w: duplicate skill name %q in agent folder", ErrInvalidTemplate, sk.Name)
		}
		seenSkillNames[sk.Name] = struct{}{}

		for _, sc := range sk.Scripts {
			unapprovedScripts = append(unapprovedScripts, sk.Name+"/"+sc.Path)
		}
		validated = append(validated, validatedImportSkill{
			dirName: dirName,
			loaded:  sk,
			files:   files,
		})
	}
	return validated, unapprovedScripts, nil
}

func cloneImportResult(r ImportResult) ImportResult {
	return ImportResult{
		Created:           cloneCreatedBot(r.Created),
		MemoryFiles:       slices.Clone(r.MemoryFiles),
		Skills:            slices.Clone(r.Skills),
		UnapprovedScripts: slices.Clone(r.UnapprovedScripts),
		Skipped:           slices.Clone(r.Skipped),
	}
}

func cloneTeamImportResult(r TeamImportResult) TeamImportResult {
	botsCopy := make([]CreatedBot, len(r.Bots))
	for i, b := range r.Bots {
		botsCopy[i] = cloneCreatedBot(b)
	}
	return TeamImportResult{
		TeamName: r.TeamName,
		Bots:     botsCopy,
		Skipped:  slices.Clone(r.Skipped),
	}
}
