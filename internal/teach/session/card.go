package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/teach/compile"
	"github.com/hugo-ai/hugo/internal/teach/recorder"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CardType identifies a Teach draft-skill card payload in chat/event streams.
	CardType = "teach.draft_card"

	// CardEventType is the canonical AsyncAPI event type emitted when a teach
	// session produces a draft-skill card.
	CardEventType = string(gen.EventTypeTeachDrafted)

	// Canonical draft-skill card action IDs, labels, and UI test IDs
	// (DESIGN §10.2, SCREENS.md S09).
	ActionSave         = "save"
	ActionTest         = "test"
	ActionAddToRoutine = "add_to_routine"

	ActionLabelSave         = "Save"
	ActionLabelTest         = "Test"
	ActionLabelAddToRoutine = "Add to routine"

	ActionTestIDSave         = "draft-save"
	ActionTestIDTest         = "draft-test"
	ActionTestIDAddToRoutine = "draft-add-to-routine"
)

var (
	// ErrSecretInDraft indicates raw secret material was detected in draft card
	// fields, SKILL.md, or replay.yaml.
	ErrSecretInDraft = fmt.Errorf("%w: draft skill must not contain secrets", ports.ErrInvalidInput)

	reNonSlug   = regexp.MustCompile(`[^a-z0-9-]+`)
	reMultiDash = regexp.MustCompile(`-{2,}`)
	// Matches rendered `## Inputs` bullets such as:
	//   - `filter` (optional): Search query (example: `qualified`)
	//   - `url` (required) (e.g. `https://a.test/(1)`)
	//   - url (required) (example: `https://a.test/(1)`)
	//   - query (required): Search query
	//   - `query`: Search query
	//   - `flag` (optional)
	reInputBullet          = regexp.MustCompile("(?i)^`?([A-Za-z0-9_.-]+)`?(?:\\s*\\((required|optional)\\))?(?:\\s*:\\s*(.*))?$")
	reInputExampleBacktick = regexp.MustCompile("(?i)\\s*\\(\\s*(?:example\\s*:|e\\.g\\.?\\s*[:,]?)\\s*`([^`]+)`\\s*\\)\\s*$")
	reInputExamplePlain    = regexp.MustCompile(`(?i)\s*\(\s*(?:example\s*:|e\.g\.?\s*[:,]?)\s*([^)]+?)\s*\)\s*$`)
)

// CardAction describes one interactive button on a draft-skill card.
type CardAction struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	TestID    string `json:"test_id"`
	Enabled   bool   `json:"enabled"`
	HumanOnly bool   `json:"human_only"`
}

// EditableFields contains the person-editable fields displayed on the
// draft-skill card (DESIGN §10.2).
type EditableFields struct {
	Name               string               `json:"name"`
	Title              string               `json:"title,omitempty"`
	Description        string               `json:"description"`
	WhenToUse          string               `json:"when_to_use"`
	Inputs             []compile.DraftInput `json:"inputs"`
	Steps              []string             `json:"steps"`
	HowToCheck         string               `json:"how_to_check"`
	WhatToReturn       string               `json:"what_to_return"`
	ApprovalBoundaries string               `json:"approval_boundaries"`
	FailureHandling    string               `json:"failure_handling"`
	Sites              []string             `json:"sites,omitempty"`
	ActionKinds        []string             `json:"action_kinds,omitempty"`
}

// DraftEdits carries optional user edits applied to a draft-skill card before
// saving or testing.
type DraftEdits struct {
	Name               *string               `json:"name,omitempty"`
	Title              *string               `json:"title,omitempty"`
	Description        *string               `json:"description,omitempty"`
	WhenToUse          *string               `json:"when_to_use,omitempty"`
	Inputs             *[]compile.DraftInput `json:"inputs,omitempty"`
	Steps              *[]string             `json:"steps,omitempty"`
	HowToCheck         *string               `json:"how_to_check,omitempty"`
	WhatToReturn       *string               `json:"what_to_return,omitempty"`
	ApprovalBoundaries *string               `json:"approval_boundaries,omitempty"`
	FailureHandling    *string               `json:"failure_handling,omitempty"`
	Sites              *[]string             `json:"sites,omitempty"`
	ActionKinds        *[]string             `json:"action_kinds,omitempty"`
	SkillMD            *string               `json:"skill_md,omitempty"`
	ReplayYAML         *string               `json:"replay_yaml,omitempty"`
}

// HasFieldEdits reports whether any structured EditableFields override is set.
func (e DraftEdits) HasFieldEdits() bool {
	return e.Name != nil ||
		e.Title != nil ||
		e.Description != nil ||
		e.WhenToUse != nil ||
		e.Inputs != nil ||
		e.Steps != nil ||
		e.HowToCheck != nil ||
		e.WhatToReturn != nil ||
		e.ApprovalBoundaries != nil ||
		e.FailureHandling != nil ||
		e.Sites != nil ||
		e.ActionKinds != nil
}

// HasAnyEdits reports whether any structured or raw bundle override is set.
func (e DraftEdits) HasAnyEdits() bool {
	return e.HasFieldEdits() || e.SkillMD != nil || e.ReplayYAML != nil
}

// DraftCard is the reviewable draft-skill card presented in chat when a teach
// session compiles (DESIGN §10.2).
type DraftCard struct {
	CardID         string         `json:"card_id"`
	CardType       string         `json:"card_type"`
	SessionID      string         `json:"session_id"`
	BotID          string         `json:"bot_id"`
	ConversationID string         `json:"conversation_id,omitempty"`
	Goal           string         `json:"goal,omitempty"`
	Status         string         `json:"status"`
	Digest         string         `json:"digest"`
	SkillID        string         `json:"skill_id,omitempty"`
	StepCount      int            `json:"step_count"`
	HasReplay      bool           `json:"has_replay"`
	Fields         EditableFields `json:"fields"`
	SkillMD        string         `json:"skill_md"`
	ReplayYAML     string         `json:"replay_yaml,omitempty"`
	Actions        []CardAction   `json:"actions"`
	CreatedAt      time.Time      `json:"created_at"`
	ExpiresAt      time.Time      `json:"expires_at"`
}

// DraftCardEvent wraps a DraftCard for chat/event-bus delivery alongside the
// generated AsyncAPI teach.drafted event.
type DraftCardEvent struct {
	Type           string    `json:"type"`
	AccountID      string    `json:"account_id"`
	BotID          string    `json:"bot_id"`
	ConversationID string    `json:"conversation_id,omitempty"`
	SessionID      string    `json:"session_id"`
	At             time.Time `json:"at"`
	Card           DraftCard `json:"card"`
}

// ToTeachDraftedEvent returns the canonical generated AsyncAPI teach.drafted
// event payload for eventlog and bus persistence.
func (e DraftCardEvent) ToTeachDraftedEvent() gen.TeachDraftedEvent {
	return gen.TeachDraftedEvent{
		SessionID: e.SessionID,
		Digest:    e.Card.Digest,
		SkillID:   e.Card.SkillID,
	}
}

// ToEventEnvelopeJSON encodes the teach.drafted AsyncAPI envelope JSON for bus delivery.
func (e DraftCardEvent) ToEventEnvelopeJSON(deviceID string, seq, fence int64) ([]byte, error) {
	return gen.EncodeEventEnvelope(gen.EventEnvelope{
		AccountID:      e.AccountID,
		DeviceID:       deviceID,
		Seq:            seq,
		Fence:          fence,
		At:             e.At.UTC(),
		BotID:          e.BotID,
		ConversationID: e.ConversationID,
	}, e.ToTeachDraftedEvent())
}

// BuildCardInput supplies the inputs to BuildDraftCard.
type BuildCardInput struct {
	CardID         string
	SessionID      string
	BotID          string
	ConversationID string
	Goal           string
	Status         string
	SkillID        string
	Compiled       *compile.CompileResult
	SkillMD        string
	ReplayYAML     string
	CreatedAt      time.Time
	ExpiresAt      time.Time
	Redactor       *recorder.Redactor
	KnownSecrets   []string
}

// BuildDraftCard constructs a validated, secret-free DraftCard with editable
// fields and the three canonical actions (Save, Test, Add to routine).
func BuildDraftCard(in BuildCardInput) (DraftCard, error) {
	sessionID := strings.TrimSpace(in.SessionID)
	botID := strings.TrimSpace(in.BotID)
	if sessionID == "" {
		return DraftCard{}, fmt.Errorf("%w: session_id is required", ports.ErrInvalidInput)
	}
	if botID == "" {
		return DraftCard{}, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}

	status := strings.TrimSpace(in.Status)
	if status == "" {
		status = StatusDrafted
	}

	skillMD := strings.TrimSpace(in.SkillMD)
	replayYAML := strings.TrimSpace(in.ReplayYAML)
	var pb *compile.Playbook
	if in.Compiled != nil {
		if skillMD == "" {
			skillMD = strings.TrimSpace(in.Compiled.SkillMD)
		}
		if replayYAML == "" {
			replayYAML = strings.TrimSpace(in.Compiled.ReplayYAML)
		}
		pb = in.Compiled.Playbook
	}

	if skillMD == "" {
		return DraftCard{}, fmt.Errorf("%w: compiled SKILL.md is required", ports.ErrInvalidInput)
	}

	redactor := in.Redactor
	if redactor == nil {
		redactor = newRedactorWithSecrets(in.KnownSecrets)
	}

	if containsSecret(skillMD, redactor, in.KnownSecrets) || containsSecret(replayYAML, redactor, in.KnownSecrets) {
		return DraftCard{}, ErrSecretInDraft
	}

	loaded, err := validateSkillBundle(skillMD, replayYAML)
	if err != nil {
		return DraftCard{}, err
	}

	fields := extractEditableFields(pb, loaded, skillMD)
	fields = sanitizeEditableFields(fields, redactor, in.KnownSecrets)

	stepCount := 0
	hasReplay := false
	if loaded.Replay != nil && len(loaded.Replay.Steps) > 0 {
		stepCount = len(loaded.Replay.Steps)
		hasReplay = true
	} else {
		stepCount = len(fields.Steps)
	}

	cardID := strings.TrimSpace(in.CardID)
	if cardID == "" {
		cardID = newULID(in.CreatedAt)
	}

	createdAt := in.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	card := DraftCard{
		CardID:         cardID,
		CardType:       CardType,
		SessionID:      sessionID,
		BotID:          botID,
		ConversationID: strings.TrimSpace(in.ConversationID),
		Goal:           scrubString(strings.TrimSpace(in.Goal), redactor, in.KnownSecrets),
		Status:         status,
		Digest:         loaded.Digest,
		SkillID:        strings.TrimSpace(in.SkillID),
		StepCount:      stepCount,
		HasReplay:      hasReplay,
		Fields:         fields,
		SkillMD:        skillMD,
		ReplayYAML:     replayYAML,
		Actions:        cardActionsForStatus(status),
		CreatedAt:      createdAt,
		ExpiresAt:      in.ExpiresAt.UTC(),
	}
	return card, nil
}

// ApplyEdits applies user edits to a DraftCard, re-renders SKILL.md when
// structured fields changed, verifies zero secrets, and re-validates the
// skill bundle via loader.LoadFiles.
func ApplyEdits(card DraftCard, edits DraftEdits, redactor *recorder.Redactor, knownSecrets []string) (DraftCard, error) {
	updated := CloneDraftCard(card)
	if redactor == nil {
		redactor = newRedactorWithSecrets(knownSecrets)
	}

	if edits.Name != nil {
		name := normalizeSkillSlug(*edits.Name)
		if name == "" {
			return DraftCard{}, fmt.Errorf("%w: skill name must contain alphanumeric characters", ports.ErrInvalidInput)
		}
		updated.Fields.Name = name
	}
	if edits.Title != nil {
		updated.Fields.Title = strings.TrimSpace(*edits.Title)
	}
	if edits.Description != nil {
		desc := strings.TrimSpace(*edits.Description)
		if desc == "" {
			return DraftCard{}, fmt.Errorf("%w: description cannot be empty", ports.ErrInvalidInput)
		}
		updated.Fields.Description = desc
	}
	if edits.WhenToUse != nil {
		updated.Fields.WhenToUse = strings.TrimSpace(*edits.WhenToUse)
	}
	if edits.Inputs != nil {
		updated.Fields.Inputs = slices.Clone(*edits.Inputs)
	}
	if edits.Steps != nil {
		steps := make([]string, 0, len(*edits.Steps))
		for _, s := range *edits.Steps {
			if t := strings.TrimSpace(s); t != "" {
				steps = append(steps, t)
			}
		}
		if len(steps) == 0 {
			return DraftCard{}, fmt.Errorf("%w: steps cannot be empty", ports.ErrInvalidInput)
		}
		updated.Fields.Steps = steps
	}
	if edits.HowToCheck != nil {
		updated.Fields.HowToCheck = strings.TrimSpace(*edits.HowToCheck)
	}
	if edits.WhatToReturn != nil {
		updated.Fields.WhatToReturn = strings.TrimSpace(*edits.WhatToReturn)
	}
	if edits.ApprovalBoundaries != nil {
		updated.Fields.ApprovalBoundaries = strings.TrimSpace(*edits.ApprovalBoundaries)
	}
	if edits.FailureHandling != nil {
		updated.Fields.FailureHandling = strings.TrimSpace(*edits.FailureHandling)
	}
	if edits.Sites != nil {
		updated.Fields.Sites = cleanStringSlice(*edits.Sites)
	}
	if edits.ActionKinds != nil {
		updated.Fields.ActionKinds = cleanStringSlice(*edits.ActionKinds)
	}

	if edits.ReplayYAML != nil {
		updated.ReplayYAML = strings.TrimSpace(*edits.ReplayYAML)
	}

	if edits.SkillMD != nil {
		updated.SkillMD = strings.TrimSpace(*edits.SkillMD)
	} else if edits.HasFieldEdits() {
		rendered, err := renderSkillMDFromFields(updated.Fields)
		if err != nil {
			return DraftCard{}, err
		}
		updated.SkillMD = rendered
	}

	if containsEditableSecret(updated.Fields, redactor, knownSecrets) ||
		containsSecret(updated.SkillMD, redactor, knownSecrets) ||
		containsSecret(updated.ReplayYAML, redactor, knownSecrets) {
		return DraftCard{}, ErrSecretInDraft
	}

	loaded, err := validateSkillBundle(updated.SkillMD, updated.ReplayYAML)
	if err != nil {
		return DraftCard{}, err
	}

	if edits.SkillMD != nil && !edits.HasFieldEdits() {
		updated.Fields = extractEditableFields(nil, loaded, updated.SkillMD)
	}
	updated.Digest = loaded.Digest
	if loaded.Replay != nil && len(loaded.Replay.Steps) > 0 {
		updated.StepCount = len(loaded.Replay.Steps)
		updated.HasReplay = true
	} else {
		updated.StepCount = len(updated.Fields.Steps)
		updated.HasReplay = false
	}

	return updated, nil
}

// ParseDraftEditsFromMap decodes user-editable fields from a generic JSON
// object body (such as gen.SaveTeachDraftJSONRequestBody).
func ParseDraftEditsFromMap(body map[string]any) (DraftEdits, error) {
	var edits DraftEdits
	if len(body) == 0 {
		return edits, nil
	}

	strField := func(key string) (*string, error) {
		raw, ok := body[key]
		if !ok || raw == nil {
			return nil, nil
		}
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%w: field %q must be a string", ports.ErrInvalidInput, key)
		}
		return &s, nil
	}

	strSliceField := func(key string) (*[]string, error) {
		raw, ok := body[key]
		if !ok || raw == nil {
			return nil, nil
		}
		switch v := raw.(type) {
		case []string:
			cp := slices.Clone(v)
			return &cp, nil
		case []any:
			out := make([]string, 0, len(v))
			for _, item := range v {
				s, ok := item.(string)
				if !ok {
					return nil, fmt.Errorf("%w: field %q must contain only strings", ports.ErrInvalidInput, key)
				}
				out = append(out, s)
			}
			return &out, nil
		default:
			return nil, fmt.Errorf("%w: field %q must be an array of strings", ports.ErrInvalidInput, key)
		}
	}

	var err error
	if edits.Name, err = strField("name"); err != nil {
		return DraftEdits{}, err
	}
	if edits.Title, err = strField("title"); err != nil {
		return DraftEdits{}, err
	}
	if edits.Description, err = strField("description"); err != nil {
		return DraftEdits{}, err
	}
	if edits.WhenToUse, err = strField("when_to_use"); err != nil {
		return DraftEdits{}, err
	}
	if edits.HowToCheck, err = strField("how_to_check"); err != nil {
		return DraftEdits{}, err
	}
	if edits.WhatToReturn, err = strField("what_to_return"); err != nil {
		return DraftEdits{}, err
	}
	if edits.ApprovalBoundaries, err = strField("approval_boundaries"); err != nil {
		return DraftEdits{}, err
	}
	if edits.FailureHandling, err = strField("failure_handling"); err != nil {
		return DraftEdits{}, err
	}
	if edits.SkillMD, err = strField("skill_md"); err != nil {
		return DraftEdits{}, err
	}
	if edits.ReplayYAML, err = strField("replay_yaml"); err != nil {
		return DraftEdits{}, err
	}
	if edits.Steps, err = strSliceField("steps"); err != nil {
		return DraftEdits{}, err
	}
	if edits.Sites, err = strSliceField("sites"); err != nil {
		return DraftEdits{}, err
	}
	if edits.ActionKinds, err = strSliceField("action_kinds"); err != nil {
		return DraftEdits{}, err
	}

	if rawInputs, ok := body["inputs"]; ok && rawInputs != nil {
		rawBytes, mErr := json.Marshal(rawInputs)
		if mErr != nil {
			return DraftEdits{}, fmt.Errorf("%w: invalid inputs field", ports.ErrInvalidInput)
		}
		var inputs []compile.DraftInput
		if uErr := json.Unmarshal(rawBytes, &inputs); uErr != nil {
			return DraftEdits{}, fmt.Errorf("%w: field \"inputs\" must be an array of draft inputs", ports.ErrInvalidInput)
		}
		edits.Inputs = &inputs
	}

	return edits, nil
}

// CloneDraftCard returns a deep copy of card.
func CloneDraftCard(card DraftCard) DraftCard {
	cp := card
	cp.Fields.Inputs = slices.Clone(card.Fields.Inputs)
	cp.Fields.Steps = slices.Clone(card.Fields.Steps)
	cp.Fields.Sites = slices.Clone(card.Fields.Sites)
	cp.Fields.ActionKinds = slices.Clone(card.Fields.ActionKinds)
	cp.Actions = slices.Clone(card.Actions)
	return cp
}

// cardActionsForStatus builds the canonical Save, Test, and Add to routine
// actions for the given session status.
func cardActionsForStatus(status string) []CardAction {
	canSave := status == StatusDrafted
	canTest := status == StatusDrafted || status == StatusSaved
	canAddToRoutine := status == StatusDrafted || status == StatusSaved
	return []CardAction{
		{
			ID:        ActionSave,
			Label:     ActionLabelSave,
			TestID:    ActionTestIDSave,
			Enabled:   canSave,
			HumanOnly: true,
		},
		{
			ID:        ActionTest,
			Label:     ActionLabelTest,
			TestID:    ActionTestIDTest,
			Enabled:   canTest,
			HumanOnly: true,
		},
		{
			ID:        ActionAddToRoutine,
			Label:     ActionLabelAddToRoutine,
			TestID:    ActionTestIDAddToRoutine,
			Enabled:   canAddToRoutine,
			HumanOnly: true,
		},
	}
}

func validateSkillBundle(skillMD, replayYAML string) (*loader.Skill, error) {
	files := []loader.InputFile{
		{Path: "SKILL.md", Content: []byte(skillMD)},
	}
	if strings.TrimSpace(replayYAML) != "" {
		files = append(files, loader.InputFile{Path: "replay.yaml", Content: []byte(replayYAML)})
	}
	sk, err := loader.LoadFiles("teach-draft", files,
		loader.WithSource(loader.SourceTaught),
		loader.WithScope(loader.ScopeBot),
	)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid skill bundle: %v", ports.ErrInvalidInput, err)
	}
	return sk, nil
}

func newRedactorWithSecrets(knownSecrets []string) *recorder.Redactor {
	r := recorder.NewRedactor(nil)
	for _, s := range knownSecrets {
		if strings.TrimSpace(s) != "" {
			r.RegisterSecret(s)
		}
	}
	return r
}

func extractEditableFields(pb *compile.Playbook, loaded *loader.Skill, skillMD string) EditableFields {
	if pb != nil {
		return EditableFields{
			Name:               pb.Name,
			Title:              pb.Title,
			Description:        pb.Description,
			WhenToUse:          pb.WhenToUse,
			Inputs:             slices.Clone(pb.Inputs),
			Steps:              slices.Clone(pb.Steps),
			HowToCheck:         pb.HowToCheck,
			WhatToReturn:       pb.WhatToReturn,
			ApprovalBoundaries: pb.ApprovalBoundaries,
			FailureHandling:    pb.FailureHandling,
			Sites:              slices.Clone(pb.Sites),
			ActionKinds:        slices.Clone(pb.ActionKinds),
		}
	}

	fm := parseSkillFrontMatter(skillMD)
	sections := parseMarkdownSections(skillMD)

	sites := cleanStringSlice(fm.Sites)
	actionKinds := cleanStringSlice(fm.ActionKinds)
	if loaded.Manifest != nil {
		if len(sites) == 0 {
			sites = cleanStringSlice(loaded.Manifest.Sites)
		}
		if len(actionKinds) == 0 {
			actionKinds = cleanStringSlice(loaded.Manifest.ActionKinds)
		}
	}

	title := parseMarkdownTitle(skillMD)
	if title == "" {
		title = strings.TrimSpace(fm.Title)
	}
	if title == "" {
		title = loaded.Name
	}

	fields := EditableFields{
		Name:               loaded.Name,
		Title:              title,
		Description:        loaded.Description,
		WhenToUse:          sections["when to use"],
		Inputs:             parseMarkdownInputs(sections["inputs"]),
		Steps:              parseMarkdownList(sections["steps"]),
		HowToCheck:         sections["how to check"],
		WhatToReturn:       sections["what to return"],
		ApprovalBoundaries: sections["approval boundaries"],
		FailureHandling:    sections["failure handling"],
		Sites:              sites,
		ActionKinds:        actionKinds,
	}
	if fields.ApprovalBoundaries == "" {
		fields.ApprovalBoundaries = compile.DefaultApprovalBoundaries
	}
	if fields.FailureHandling == "" {
		fields.FailureHandling = compile.DefaultFailureHandling
	}
	return fields
}

type parsedFrontMatter struct {
	Name        string   `yaml:"name"`
	Title       string   `yaml:"title,omitempty"`
	Description string   `yaml:"description"`
	Sites       []string `yaml:"sites,omitempty"`
	ActionKinds []string `yaml:"action_kinds,omitempty"`
}

func parseSkillFrontMatter(md string) parsedFrontMatter {
	normalized := strings.ReplaceAll(md, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return parsedFrontMatter{}
	}
	rest := normalized[len("---\n"):]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		if strings.HasSuffix(rest, "\n---") {
			end = len(rest) - len("\n---")
		} else {
			return parsedFrontMatter{}
		}
	}
	var fm parsedFrontMatter
	_ = yaml.Unmarshal([]byte(rest[:end]), &fm)
	return fm
}

func parseMarkdownTitle(md string) string {
	normalized := strings.ReplaceAll(md, "\r\n", "\n")
	body := normalized
	if strings.HasPrefix(body, "---\n") {
		if idx := strings.Index(body[len("---\n"):], "\n---\n"); idx >= 0 {
			body = body[len("---\n")+idx+len("\n---\n"):]
		}
	}
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") && !strings.HasPrefix(trimmed, "## ") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
		}
	}
	return ""
}

func parseMarkdownInputs(section string) []compile.DraftInput {
	items := parseMarkdownList(section)
	if len(items) == 0 {
		return nil
	}
	out := make([]compile.DraftInput, 0, len(items))
	for _, item := range items {
		t := strings.TrimSpace(item)
		lower := strings.ToLower(strings.TrimRight(t, "."))
		if t == "" || lower == "none" || lower == "n/a" {
			continue
		}
		head := t
		var example string
		if ex := reInputExampleBacktick.FindStringSubmatch(head); len(ex) == 2 {
			example = strings.TrimSpace(ex[1])
			head = strings.TrimSpace(reInputExampleBacktick.ReplaceAllString(head, ""))
		} else if ex := reInputExamplePlain.FindStringSubmatch(head); len(ex) == 2 {
			example = strings.TrimSpace(ex[1])
			head = strings.TrimSpace(reInputExamplePlain.ReplaceAllString(head, ""))
		}

		m := reInputBullet.FindStringSubmatch(head)
		if len(m) != 4 {
			continue
		}
		name := strings.TrimSpace(m[1])
		required := strings.EqualFold(strings.TrimSpace(m[2]), "required")
		desc := strings.TrimSpace(m[3])
		if desc == "" && m[2] == "" && example == "" && !strings.Contains(head, ":") {
			// Skip freeform prose sentences that are not structured parameter bullets.
			continue
		}
		out = append(out, compile.DraftInput{
			Name:        name,
			Required:    required,
			Description: desc,
			Example:     example,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseMarkdownSections(md string) map[string]string {
	out := make(map[string]string)
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var current string
	var buf []string
	flush := func() {
		if current != "" {
			out[current] = strings.TrimSpace(strings.Join(buf, "\n"))
		}
		buf = nil
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			flush()
			current = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "## ")))
			continue
		}
		if current != "" {
			buf = append(buf, line)
		}
	}
	flush()
	return out
}

func parseMarkdownList(section string) []string {
	if strings.TrimSpace(section) == "" {
		return nil
	}
	lines := strings.Split(section, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") {
			t = strings.TrimSpace(t[2:])
		} else if idx := strings.Index(t, ". "); idx > 0 && idx <= 4 {
			allDigits := true
			for i := 0; i < idx; i++ {
				if t[i] < '0' || t[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				t = strings.TrimSpace(t[idx+2:])
			}
		}
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

type skillFrontMatter struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Sites       []string `yaml:"sites,omitempty"`
	ActionKinds []string `yaml:"action_kinds,omitempty"`
}

func renderSkillMDFromFields(f EditableFields) (string, error) {
	name := normalizeSkillSlug(f.Name)
	if name == "" {
		return "", fmt.Errorf("%w: skill name is required", ports.ErrInvalidInput)
	}
	desc := strings.TrimSpace(f.Description)
	if desc == "" {
		return "", fmt.Errorf("%w: skill description is required", ports.ErrInvalidInput)
	}

	fm := skillFrontMatter{
		Name:        name,
		Description: desc,
		Sites:       cleanStringSlice(f.Sites),
		ActionKinds: cleanStringSlice(f.ActionKinds),
	}
	fmBytes, err := yaml.Marshal(fm)
	if err != nil {
		return "", fmt.Errorf("teach session: marshal front matter: %w", err)
	}

	title := strings.TrimSpace(f.Title)
	if title == "" {
		title = name
	}
	whenToUse := strings.TrimSpace(f.WhenToUse)
	if whenToUse == "" {
		whenToUse = desc
	}
	howToCheck := strings.TrimSpace(f.HowToCheck)
	if howToCheck == "" {
		howToCheck = "Verify the final page state matches the requested goal."
	}
	whatToReturn := strings.TrimSpace(f.WhatToReturn)
	if whatToReturn == "" {
		whatToReturn = "Return a short summary of the completed steps and any captured outputs."
	}
	approval := strings.TrimSpace(f.ApprovalBoundaries)
	if approval == "" {
		approval = compile.DefaultApprovalBoundaries
	}
	failure := strings.TrimSpace(f.FailureHandling)
	if failure == "" {
		failure = compile.DefaultFailureHandling
	}

	var b strings.Builder
	b.WriteString("---\n")
	b.Write(fmBytes)
	b.WriteString("---\n\n")
	b.WriteString("# ")
	b.WriteString(title)
	b.WriteString("\n\n## When to use\n")
	b.WriteString(whenToUse)
	b.WriteString("\n\n## Inputs\n")
	if len(f.Inputs) == 0 {
		b.WriteString("- None.\n")
	} else {
		for _, in := range f.Inputs {
			reqLabel := "optional"
			if in.Required {
				reqLabel = "required"
			}
			b.WriteString(fmt.Sprintf("- `%s` (%s)", strings.TrimSpace(in.Name), reqLabel))
			if desc := strings.TrimSpace(in.Description); desc != "" {
				b.WriteString(": ")
				b.WriteString(desc)
			}
			if ex := strings.TrimSpace(in.Example); ex != "" {
				b.WriteString(fmt.Sprintf(" (example: `%s`)", strings.ReplaceAll(ex, "`", "'")))
			}
			b.WriteString("\n")
		}
	}
	b.WriteString("\n## Steps\n")
	if len(f.Steps) == 0 {
		b.WriteString("1. Follow the recorded workflow.\n")
	} else {
		for i, step := range f.Steps {
			b.WriteString(fmt.Sprintf("%d. %s\n", i+1, strings.TrimSpace(step)))
		}
	}
	b.WriteString("\n## How to check\n")
	b.WriteString(howToCheck)
	b.WriteString("\n\n## What to return\n")
	b.WriteString(whatToReturn)
	b.WriteString("\n\n## Approval boundaries\n")
	b.WriteString(approval)
	b.WriteString("\n\n## Failure handling\n")
	b.WriteString(failure)
	b.WriteString("\n")
	return b.String(), nil
}

func normalizeSkillSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = reNonSlug.ReplaceAllString(s, "-")
	s = reMultiDash.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 64 {
		s = strings.Trim(s[:64], "-")
	}
	return s
}

func cleanStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		t := strings.TrimSpace(s)
		if t == "" {
			continue
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func sanitizeEditableFields(f EditableFields, redactor *recorder.Redactor, knownSecrets []string) EditableFields {
	f.Title = scrubString(f.Title, redactor, knownSecrets)
	f.Description = scrubString(f.Description, redactor, knownSecrets)
	f.WhenToUse = scrubString(f.WhenToUse, redactor, knownSecrets)
	f.HowToCheck = scrubString(f.HowToCheck, redactor, knownSecrets)
	f.WhatToReturn = scrubString(f.WhatToReturn, redactor, knownSecrets)
	f.ApprovalBoundaries = scrubString(f.ApprovalBoundaries, redactor, knownSecrets)
	f.FailureHandling = scrubString(f.FailureHandling, redactor, knownSecrets)
	for i := range f.Steps {
		f.Steps[i] = scrubString(f.Steps[i], redactor, knownSecrets)
	}
	for i := range f.Inputs {
		f.Inputs[i].Description = scrubString(f.Inputs[i].Description, redactor, knownSecrets)
		f.Inputs[i].Example = scrubString(f.Inputs[i].Example, redactor, knownSecrets)
	}
	return f
}

func scrubString(s string, redactor *recorder.Redactor, knownSecrets []string) string {
	if s == "" {
		return ""
	}
	out := s
	if redactor != nil {
		out = redactor.ScrubText(out)
	}
	for _, sec := range knownSecrets {
		if len(sec) >= 4 && strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	return out
}

func containsSecret(s string, redactor *recorder.Redactor, knownSecrets []string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	for _, sec := range knownSecrets {
		if len(sec) >= 4 && strings.Contains(s, sec) {
			return true
		}
	}
	if redactor != nil {
		scrubbed := redactor.ScrubText(s)
		if scrubbed != s {
			return true
		}
	}
	return false
}

func containsEditableSecret(f EditableFields, redactor *recorder.Redactor, knownSecrets []string) bool {
	for _, s := range []string{
		f.Name, f.Title, f.Description, f.WhenToUse,
		f.HowToCheck, f.WhatToReturn, f.ApprovalBoundaries, f.FailureHandling,
	} {
		if containsSecret(s, redactor, knownSecrets) {
			return true
		}
	}
	for _, step := range f.Steps {
		if containsSecret(step, redactor, knownSecrets) {
			return true
		}
	}
	for _, in := range f.Inputs {
		if containsSecret(in.Name, redactor, knownSecrets) ||
			containsSecret(in.Description, redactor, knownSecrets) ||
			containsSecret(in.Example, redactor, knownSecrets) {
			return true
		}
	}
	return false
}

func newULID(_ time.Time) string {
	return mcpskills.NewULID()
}

// isSecretError reports whether err wraps ErrSecretInDraft or compile.ErrSecretInSkill.
func isSecretError(err error) bool {
	return errors.Is(err, ErrSecretInDraft) || errors.Is(err, compile.ErrSecretInSkill)
}
