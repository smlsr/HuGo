// Package showcase holds the first-class bot task templates behind the
// hugo.smldev.net "AT HOME", "AT WORK", "FOR BUILDERS", and "FOR FOUNDERS"
// scenarios. Each template is a declarative manifest that renders into an
// ordered plan of existing public API calls (bot import, channel create,
// routine create, policy rule upsert) so Web, Flutter, the CLI, and seed data
// all instantiate the same bots, routines, triggers, DAG steps, and approval
// rules.
package showcase

import (
	"fmt"
	"strings"
)

// SchemaVersion is the only manifest schema_version this package accepts.
const SchemaVersion = 1

// Realm groups templates the way the website's realm tabs do.
type Realm string

const (
	RealmAtHome      Realm = "at_home"
	RealmAtWork      Realm = "at_work"
	RealmForBuilders Realm = "for_builders"
	RealmForFounders Realm = "for_founders"
)

// Realms lists every realm in website tab order.
func Realms() []Realm {
	return []Realm{RealmAtHome, RealmAtWork, RealmForBuilders, RealmForFounders}
}

// Valid reports whether r is a known realm.
func (r Realm) Valid() bool {
	switch r {
	case RealmAtHome, RealmAtWork, RealmForBuilders, RealmForFounders:
		return true
	default:
		return false
	}
}

// ParseRealm accepts the canonical realm id or the website tab label
// ("AT HOME", "At Work", "for-builders").
func ParseRealm(raw string) (Realm, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	norm = strings.NewReplacer(" ", "_", "-", "_").Replace(norm)
	r := Realm(norm)
	if !r.Valid() {
		return "", fmt.Errorf("%w: unknown realm %q", ErrInvalidManifest, raw)
	}
	return r, nil
}

// CreationMode names one HuGo mechanism a template relies on.
type CreationMode string

const (
	ModeInteractiveTask      CreationMode = "interactive_task"
	ModeScheduledRoutine     CreationMode = "scheduled_routine"
	ModeDAGPipeline          CreationMode = "dag_pipeline"
	ModeWatchTrigger         CreationMode = "watch_trigger"
	ModeWebhookTrigger       CreationMode = "webhook_trigger"
	ModeCalendarTrigger      CreationMode = "calendar_trigger"
	ModeTeachSkill           CreationMode = "teach_skill"
	ModeSandboxExec          CreationMode = "sandbox_exec"
	ModeLocalOnly            CreationMode = "local_only"
	ModeDeepResearch         CreationMode = "deep_research"
	ModeAttachmentOutput     CreationMode = "attachment_output"
	ModeChannelCollaboration CreationMode = "channel_collaboration"
	ModeDelegation           CreationMode = "delegation"
	ModeMobileApproval       CreationMode = "mobile_approval"
	ModeAlwaysOnCompanion    CreationMode = "always_on_companion"
	ModeVaultCredential      CreationMode = "vault_credential"
	ModeMFATakeover          CreationMode = "mfa_takeover"
	ModeModelRouting         CreationMode = "model_routing"
	ModeCostReceipts         CreationMode = "cost_receipts"
)

// Valid reports whether m is a known creation mode.
func (m CreationMode) Valid() bool {
	switch m {
	case ModeInteractiveTask, ModeScheduledRoutine, ModeDAGPipeline, ModeWatchTrigger,
		ModeWebhookTrigger, ModeCalendarTrigger, ModeTeachSkill, ModeSandboxExec,
		ModeLocalOnly, ModeDeepResearch, ModeAttachmentOutput, ModeChannelCollaboration,
		ModeDelegation, ModeMobileApproval, ModeAlwaysOnCompanion, ModeVaultCredential,
		ModeMFATakeover, ModeModelRouting, ModeCostReceipts:
		return true
	default:
		return false
	}
}

// Manifest is one showcase template.
type Manifest struct {
	SchemaVersion int              `yaml:"schema_version" json:"schema_version"`
	ID            string           `yaml:"id" json:"id"`
	Rank          int              `yaml:"rank" json:"rank"`
	Realm         Realm            `yaml:"realm" json:"realm"`
	Summary       string           `yaml:"summary" json:"summary"`
	Website       Website          `yaml:"website" json:"website"`
	CreationModes []CreationMode   `yaml:"creation_modes" json:"creation_modes"`
	Variables     []Variable       `yaml:"variables,omitempty" json:"variables,omitempty"`
	Integrations  []string         `yaml:"integrations" json:"integrations"`
	Tools         []ToolRef        `yaml:"tools" json:"tools"`
	Skills        []SkillRef       `yaml:"skills,omitempty" json:"skills,omitempty"`
	Prerequisites []Prerequisite   `yaml:"prerequisites,omitempty" json:"prerequisites,omitempty"`
	Bots          []BotSpec        `yaml:"bots" json:"bots"`
	Channel       *ChannelSpec     `yaml:"channel,omitempty" json:"channel,omitempty"`
	Routines      []RoutineSpec    `yaml:"routines" json:"routines"`
	PolicyRules   []PolicyRuleSpec `yaml:"policy_rules" json:"policy_rules"`
	Outputs       Outputs          `yaml:"outputs" json:"outputs"`
	Gaps          []string         `yaml:"gaps,omitempty" json:"gaps,omitempty"`
}

// Website is the verbatim scenario copy from smlsr/HuGo-Web src/data/scenarios.ts.
type Website struct {
	Source       string   `yaml:"source" json:"source"`
	TimeTag      string   `yaml:"time_tag" json:"time_tag"`
	Headline     string   `yaml:"headline" json:"headline"`
	Ask          string   `yaml:"ask" json:"ask"`
	WhatHugoDoes []string `yaml:"what_hugo_does" json:"what_hugo_does"`
	HumanControl string   `yaml:"human_control" json:"human_control"`
	Outcome      string   `yaml:"outcome" json:"outcome"`
	ToolsUsed    []string `yaml:"tools_used" json:"tools_used"`
}

// VariableType is the JSON type a template variable renders as.
type VariableType string

const (
	VarString VariableType = "string"
	VarInt    VariableType = "int"
	VarNumber VariableType = "number"
	VarBool   VariableType = "bool"
)

// Variable is a user-tunable input substituted into `{{vars.<key>}}` tokens.
type Variable struct {
	Key         string       `yaml:"key" json:"key"`
	Type        VariableType `yaml:"type" json:"type"`
	Description string       `yaml:"description" json:"description"`
	Default     any          `yaml:"default" json:"default"`
}

// ToolRef binds a scenario to one connector tool (`integration` + `tool`) or a
// built-in bot tool (`builtin`). Connector tools resolve their action kind from
// the integration catalog; built-ins from the builtin table in bindings.go.
type ToolRef struct {
	Integration string `yaml:"integration,omitempty" json:"integration,omitempty"`
	Tool        string `yaml:"tool,omitempty" json:"tool,omitempty"`
	Builtin     string `yaml:"builtin,omitempty" json:"builtin,omitempty"`
	Purpose     string `yaml:"purpose" json:"purpose"`
}

// SkillSource names where a required skill comes from.
type SkillSource string

const (
	SkillTeach   SkillSource = "teach"
	SkillPlugin  SkillSource = "plugin"
	SkillExample SkillSource = "example"
)

// SkillRef names a skill or plugin the scenario's bots use.
type SkillRef struct {
	Ref    string      `yaml:"ref" json:"ref"`
	Source SkillSource `yaml:"source" json:"source"`
	Bot    string      `yaml:"bot" json:"bot"`
	Note   string      `yaml:"note" json:"note"`
}

// Prerequisite is one user-owned setup item the plan cannot create for the
// user (an OAuth connection, a vault login, a taught skill).
type Prerequisite struct {
	Kind string `yaml:"kind" json:"kind"`
	Ref  string `yaml:"ref" json:"ref"`
	Note string `yaml:"note" json:"note"`
}

// GrantSpec is one non-secret bot grant (`{kind, ref}`) sent to importBot.
// Ref may reference another bot of the same template as `{{bots.<key>.id}}`.
type GrantSpec struct {
	Kind string `yaml:"kind" json:"kind"`
	Ref  string `yaml:"ref" json:"ref"`
}

// BotSpec is one bot the template creates.
type BotSpec struct {
	Key              string         `yaml:"key" json:"key"`
	Name             string         `yaml:"name" json:"name"`
	Avatar           string         `yaml:"avatar,omitempty" json:"avatar,omitempty"`
	Instructions     string         `yaml:"instructions" json:"instructions"`
	ApprovalMode     string         `yaml:"approval_mode" json:"approval_mode"`
	Placement        string         `yaml:"placement" json:"placement"`
	MemoryOn         bool           `yaml:"memory_on" json:"memory_on"`
	Models           map[string]any `yaml:"models,omitempty" json:"models,omitempty"`
	DefaultSelection map[string]any `yaml:"default_selection,omitempty" json:"default_selection,omitempty"`
	Grants           []GrantSpec    `yaml:"grants" json:"grants"`
}

// ChannelSpec is the team channel a multi-bot template creates.
type ChannelSpec struct {
	Name         string   `yaml:"name" json:"name"`
	Instructions string   `yaml:"instructions" json:"instructions"`
	Routing      string   `yaml:"routing" json:"routing"`
	LeadBot      string   `yaml:"lead_bot,omitempty" json:"lead_bot,omitempty"`
	Members      []string `yaml:"members" json:"members"`
}

// TriggerSpec mirrors one routine_triggers row. Spec is stored verbatim by the
// routines API; schedule specs are validated with the cloud scheduler parser.
type TriggerSpec struct {
	Kind string         `yaml:"kind" json:"kind"`
	Spec map[string]any `yaml:"spec" json:"spec"`
}

// StepSpec mirrors one routine_steps row (CR-009 DAG).
type StepSpec struct {
	StepKey      string         `yaml:"step_key" json:"step_key"`
	Title        string         `yaml:"title" json:"title"`
	DependsOn    []string       `yaml:"depends_on" json:"depends_on"`
	ConditionCEL string         `yaml:"condition_cel,omitempty" json:"condition_cel,omitempty"`
	ToolOrPrompt map[string]any `yaml:"tool_or_prompt" json:"tool_or_prompt"`
	TimeoutSec   int            `yaml:"timeout_sec" json:"timeout_sec"`
	RetryPolicy  map[string]any `yaml:"retry_policy,omitempty" json:"retry_policy,omitempty"`
	OnFailure    string         `yaml:"on_failure" json:"on_failure"`
}

// RoutineSpec is one routine the template attaches to one of its bots.
type RoutineSpec struct {
	Key              string         `yaml:"key" json:"key"`
	Bot              string         `yaml:"bot" json:"bot"`
	Name             string         `yaml:"name" json:"name"`
	Instruction      string         `yaml:"instruction" json:"instruction"`
	Model            map[string]any `yaml:"model,omitempty" json:"model,omitempty"`
	Enabled          bool           `yaml:"enabled" json:"enabled"`
	RememberItems    bool           `yaml:"remember_items" json:"remember_items"`
	Retry            string         `yaml:"retry" json:"retry"`
	WorkflowMode     string         `yaml:"workflow_mode" json:"workflow_mode"`
	BriefingTemplate string         `yaml:"briefing_template,omitempty" json:"briefing_template,omitempty"`
	Triggers         []TriggerSpec  `yaml:"triggers" json:"triggers"`
	Steps            []StepSpec     `yaml:"steps,omitempty" json:"steps,omitempty"`
}

// PolicyRuleSpec is one org policy rule the template upserts. RuleID is a
// short suffix; the rendered rule_id is `showcase.<template>.<rule>.<botId>`
// so instantiating a template twice never overwrites the first copy's rules.
type PolicyRuleSpec struct {
	RuleID            string `yaml:"rule_id" json:"rule_id"`
	Bot               string `yaml:"bot" json:"bot"`
	WhenCEL           string `yaml:"when_cel" json:"when_cel"`
	Then              string `yaml:"then" json:"then"`
	Reason            string `yaml:"reason" json:"reason"`
	GrantedOnKindCard bool   `yaml:"granted_on_kind_card,omitempty" json:"granted_on_kind_card,omitempty"`
}

// Outputs describes where the template delivers its results.
type Outputs struct {
	Deliver     string   `yaml:"deliver" json:"deliver"`
	Formats     []string `yaml:"formats,omitempty" json:"formats,omitempty"`
	Description string   `yaml:"description" json:"description"`
}

// PrimaryBot returns the first bot spec, which the website's scenario centres on.
func (m Manifest) PrimaryBot() BotSpec {
	if len(m.Bots) == 0 {
		return BotSpec{}
	}
	return m.Bots[0]
}

// Bot returns the bot spec with key.
func (m Manifest) Bot(key string) (BotSpec, bool) {
	for _, b := range m.Bots {
		if b.Key == key {
			return b, true
		}
	}
	return BotSpec{}, false
}

// Variable returns the declared variable with key.
func (m Manifest) Variable(key string) (Variable, bool) {
	for _, v := range m.Variables {
		if v.Key == key {
			return v, true
		}
	}
	return Variable{}, false
}
