// Package catalog defines the code-owned prompt slot catalog specified in
// docs/spec/PROMPTS.md (§3, CR-018, D-077). Every prompt HuGo sends to a model
// is a slot from this catalog with declared placement, override levels, lock
// policy, whitelisted variables (with trust labels), byte budget, optional
// JSON output schema, and verbatim default template.
package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

// Stage identifies one of the ten agent pipeline stages (0..9).
type Stage string

const (
	StageAdmit    Stage = "admit"
	StageRoute    Stage = "route"
	StagePrecheck Stage = "precheck"
	StageHydrate  Stage = "hydrate"
	StageAssemble Stage = "assemble"
	StageAct      Stage = "act"
	StageCompact  Stage = "compact"
	StageSettle   Stage = "settle"
	StageDeliver  Stage = "deliver"
	StageLearn    Stage = "learn"
)

// Group categorizes related prompt slots (aligned with OpenAPI PromptSlotGroup).
type Group string

const (
	GroupSoul            Group = "soul"
	GroupRuntimeContract Group = "runtime_contract"
	GroupTemporal        Group = "temporal"
	GroupSkills          Group = "skills"
	GroupMemory          Group = "memory"
	GroupContext         Group = "context"
	GroupRouter          Group = "router"
	GroupPreflight       Group = "preflight"
	GroupComputerUse     Group = "computer_use"
	GroupApproval        Group = "approval"
	GroupRoutine         Group = "routine"
	GroupEnvelope        Group = "envelope"
	GroupCompaction      Group = "compaction"
	GroupLearning        Group = "learning"
	GroupSubagent        Group = "subagent"
	GroupRepair          Group = "repair"
	GroupTeach           Group = "teach"
	GroupSelector        Group = "selector"
)

// ModelRole identifies the model role a slot renders for.
type ModelRole string

const (
	RoleMain     ModelRole = "main"
	RoleComputer ModelRole = "computer"
	RoleApproval ModelRole = "approval"
	RoleUpkeep   ModelRole = "upkeep"
	RoleRouter   ModelRole = "router"
	RoleSelector ModelRole = "selector"
)

// ScopeKind identifies one override precedence level (lowest precedence first).
type ScopeKind string

const (
	ScopePlatform ScopeKind = "platform"
	ScopeAccount  ScopeKind = "account"
	ScopeBot      ScopeKind = "bot"
	ScopeChannel  ScopeKind = "channel"
	ScopeBoard    ScopeKind = "board"
	ScopeRoutine  ScopeKind = "routine"
	ScopeTask     ScopeKind = "task"
)

// ValidScopeKind reports whether s is a valid override scope kind.
func ValidScopeKind(s ScopeKind) bool {
	switch s {
	case ScopePlatform, ScopeAccount, ScopeBot, ScopeChannel, ScopeBoard, ScopeRoutine, ScopeTask:
		return true
	default:
		return false
	}
}

// ScopeOrder returns the canonical resolution order from lowest precedence to highest.
var ScopeOrder = []ScopeKind{
	ScopePlatform,
	ScopeAccount,
	ScopeBot,
	ScopeChannel,
	ScopeBoard,
	ScopeRoutine,
	ScopeTask,
}

// VarTrust distinguishes trusted harness/config variables from untrusted external data.
type VarTrust string

const (
	TrustTrusted   VarTrust = "trusted"
	TrustUntrusted VarTrust = "untrusted"
)

// VarType declares the schema type of a whitelisted template variable.
type VarType string

const (
	VarString   VarType = "string"
	VarInt      VarType = "int"
	VarBool     VarType = "bool"
	VarDatetime VarType = "datetime"
	VarList     VarType = "list"
	VarObject   VarType = "object"
)

// SlotVar declares one whitelisted template variable for a slot.
type SlotVar struct {
	Name     string
	Type     VarType
	Trust    VarTrust
	Required bool
	Example  string
}

// Slot defines one code-owned prompt slot in the HuGo catalog.
type Slot struct {
	ID              string
	Stage           Stage
	Group           Group
	Placement       collab.PromptPlacement
	Order           int
	ModelRole       ModelRole
	LowestScope     ScopeKind
	Levels          []ScopeKind
	Locked          bool
	MaxBytes        int
	DefaultTemplate string
	Vars            []SlotVar
	OutputSchema    map[string]any
	Ref             string
}

// AllowsLevel reports whether level is permitted to override this slot.
func (s Slot) AllowsLevel(level ScopeKind) bool {
	return slices.Contains(s.Levels, level)
}

// DefaultChecksum returns the hex-encoded SHA-256 of the slot's default template.
func (s Slot) DefaultChecksum() string {
	sum := sha256.Sum256([]byte(s.DefaultTemplate))
	return hex.EncodeToString(sum[:])
}

// LevelsForScope returns the ordered ScopeKinds from platform down to lowest.
func LevelsForScope(lowest ScopeKind) []ScopeKind {
	switch lowest {
	case ScopePlatform:
		return []ScopeKind{ScopePlatform}
	case ScopeAccount:
		return []ScopeKind{ScopePlatform, ScopeAccount}
	case ScopeBot:
		return []ScopeKind{ScopePlatform, ScopeAccount, ScopeBot}
	case ScopeChannel:
		return []ScopeKind{ScopePlatform, ScopeAccount, ScopeBot, ScopeChannel}
	case ScopeBoard:
		return []ScopeKind{ScopePlatform, ScopeAccount, ScopeBot, ScopeBoard}
	case ScopeRoutine:
		return []ScopeKind{ScopePlatform, ScopeAccount, ScopeBot, ScopeRoutine}
	case ScopeTask:
		return []ScopeKind{ScopePlatform, ScopeAccount, ScopeBot, ScopeChannel, ScopeBoard, ScopeRoutine, ScopeTask}
	default:
		return []ScopeKind{ScopePlatform}
	}
}

var (
	schemaAutoreview = map[string]any{
		"type":     "object",
		"required": []string{"decision", "reason"},
		"properties": map[string]any{
			"decision": map[string]any{"type": "string", "enum": []string{"allow", "pass", "ask"}},
			"reason":   map[string]any{"type": "string"},
		},
	}
	schemaRouterChannelAuto = map[string]any{
		"type":     "object",
		"required": []string{"bot_id"},
		"properties": map[string]any{
			"bot_id":     map[string]any{"type": "string"},
			"confidence": map[string]any{"type": "number"},
			"reason":     map[string]any{"type": "string"},
		},
	}
	schemaRouterEngagement = map[string]any{
		"type":     "object",
		"required": []string{"act"},
		"properties": map[string]any{
			"act": map[string]any{"type": "boolean"},
		},
	}
	schemaPrecheckTriage = map[string]any{
		"type":     "object",
		"required": []string{"important", "prep"},
		"properties": map[string]any{
			"important": map[string]any{"type": "array"},
			"prep":      map[string]any{"type": "array"},
		},
	}
	schemaLearningMemory = map[string]any{
		"type":     "object",
		"required": []string{"proposals"},
		"properties": map[string]any{
			"proposals": map[string]any{"type": "array"},
		},
	}
	schemaLearningSkill = map[string]any{
		"type":     "object",
		"required": []string{"propose"},
		"properties": map[string]any{
			"propose":  map[string]any{"type": "boolean"},
			"name":     map[string]any{"type": "string"},
			"summary":  map[string]any{"type": "string"},
			"skill_md": map[string]any{"type": "string"},
		},
	}
	schemaMemoryUpkeep = map[string]any{
		"type":     "object",
		"required": []string{"index", "topics", "archive"},
		"properties": map[string]any{
			"index":   map[string]any{"type": "string"},
			"topics":  map[string]any{"type": "object"},
			"archive": map[string]any{"type": "string"},
		},
	}
	schemaSkillsAutolearn = map[string]any{
		"type":     "object",
		"required": []string{"propose", "summary"},
		"properties": map[string]any{
			"propose":       map[string]any{"type": "boolean"},
			"summary":       map[string]any{"type": "string"},
			"skill_md":      map[string]any{"type": "string"},
			"manifest_json": map[string]any{"type": "string"},
		},
	}
	schemaTeachCompile = map[string]any{
		"type":     "object",
		"required": []string{"name", "title", "description", "when_to_use", "inputs", "steps", "how_to_check", "what_to_return", "approval_boundaries", "failure_handling"},
	}
	schemaSelectorJEV = map[string]any{
		"type":     "object",
		"required": []string{"target", "reasoning_effort", "complexity", "rationale_short"},
		"properties": map[string]any{
			"target":           map[string]any{"type": "string"},
			"reasoning_effort": map[string]any{"type": "string", "enum": []string{"none", "low", "medium", "high", "max"}},
			"complexity":       map[string]any{"type": "string", "enum": []string{"easy", "medium", "large", "expert"}},
			"rationale_short":  map[string]any{"type": "string"},
		},
	}
)

var slots = []Slot{
	// --- system_stable (placed before provider cache breakpoint) ---
	{
		ID:              "core.safety",
		Stage:           StageAssemble,
		Group:           GroupRuntimeContract,
		Placement:       collab.PlacementSystemStable,
		Order:           10,
		ModelRole:       RoleMain,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          true,
		MaxBytes:        8192,
		DefaultTemplate: DefaultCoreSafety,
		Ref:             "S2",
	},
	{
		ID:              "core.identity",
		Stage:           StageAssemble,
		Group:           GroupSoul,
		Placement:       collab.PlacementSystemStable,
		Order:           20,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        4096,
		DefaultTemplate: DefaultCoreIdentity,
		Vars: []SlotVar{
			{Name: ".Bot.Name", Type: VarString, Trust: TrustTrusted, Required: true, Example: "Atlas"},
			{Name: ".Bot.DisplayName", Type: VarString, Trust: TrustTrusted, Example: "Atlas"},
			{Name: ".Bot.ID", Type: VarString, Trust: TrustTrusted, Example: "01J0SEED0000000000000B0T01"},
			{Name: ".Bot.Handle", Type: VarString, Trust: TrustTrusted, Example: "atlas"},
			{Name: ".Bot.Title", Type: VarString, Trust: TrustTrusted, Example: "Operations Assistant"},
			{Name: ".Bot.Description", Type: VarString, Trust: TrustTrusted, Example: "Helps with daily ops"},
			{Name: ".Platform.Name", Type: VarString, Trust: TrustTrusted, Example: "HuGo"},
			{Name: ".Account.Name", Type: VarString, Trust: TrustTrusted, Example: "Acme"},
			{Name: ".Account.TenancyMode", Type: VarString, Trust: TrustTrusted, Example: "member"},
			{Name: ".Owner.Name", Type: VarString, Trust: TrustTrusted, Example: "Acme Owner"},
			{Name: ".Owner.Email", Type: VarString, Trust: TrustTrusted, Example: "owner@acme.test"},
			{Name: ".Companion.Name", Type: VarString, Trust: TrustTrusted, Example: "Atlas Box"},
			{Name: ".Companion.Kind", Type: VarString, Trust: TrustTrusted, Example: "companion"},
			{Name: ".Routing.Mode", Type: VarString, Trust: TrustTrusted, Example: "auto"},
			{Name: ".Model.ID", Type: VarString, Trust: TrustTrusted, Example: "auto"},
			{Name: ".Scenario", Type: VarString, Trust: TrustTrusted, Example: "chat"},
		},
		Ref: "S1",
	},
	{
		ID:              "core.soul",
		Stage:           StageAssemble,
		Group:           GroupSoul,
		Placement:       collab.PlacementSystemStable,
		Order:           30,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultCoreSoul,
		Vars: []SlotVar{
			{Name: ".Bot.Instructions", Type: VarString, Trust: TrustTrusted, Required: true, Example: "Be direct, helpful, and verify all claims."},
		},
		Ref: "S1",
	},
	{
		ID:              "core.runtime_rules",
		Stage:           StageAssemble,
		Group:           GroupRuntimeContract,
		Placement:       collab.PlacementSystemStable,
		Order:           40,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        4096,
		DefaultTemplate: DefaultCoreRuntimeRules,
		Vars: []SlotVar{
			{Name: ".Tools.Present", Type: VarBool, Trust: TrustTrusted, Example: "true"},
			{Name: ".Computer.Kind", Type: VarString, Trust: TrustTrusted, Example: "docker"},
			{Name: ".RunMode", Type: VarString, Trust: TrustTrusted, Example: "interactive"},
		},
		Ref: "S2",
	},
	{
		ID:              "core.org_rules",
		Stage:           StageAssemble,
		Group:           GroupRuntimeContract,
		Placement:       collab.PlacementSystemStable,
		Order:           50,
		ModelRole:       RoleMain,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultCoreOrgRules,
		Vars: []SlotVar{
			{Name: ".Account.Rules", Type: VarString, Trust: TrustTrusted, Example: "Follow Acme customer privacy standards."},
		},
		Ref: "S2",
	},
	{
		ID:              "core.model_guidance",
		Stage:           StageAssemble,
		Group:           GroupRuntimeContract,
		Placement:       collab.PlacementSystemStable,
		Order:           60,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        4096,
		DefaultTemplate: DefaultCoreModelGuidance,
		Vars: []SlotVar{
			{Name: ".Model.Family", Type: VarString, Trust: TrustTrusted, Example: "claude"},
		},
		Ref: "S2",
	},
	{
		ID:              "core.asking",
		Stage:           StageAssemble,
		Group:           GroupApproval,
		Placement:       collab.PlacementSystemStable,
		Order:           70,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        4096,
		DefaultTemplate: DefaultCoreAsking,
		Vars: []SlotVar{
			{Name: ".ApprovalMode", Type: VarString, Trust: TrustTrusted, Example: "normal"},
		},
		Ref: "S11",
	},
	{
		ID:              "ctx.skills.index",
		Stage:           StageAssemble,
		Group:           GroupSkills,
		Placement:       collab.PlacementSystemStable,
		Order:           80,
		ModelRole:       RoleMain,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultCtxSkillsIndex,
		Vars: []SlotVar{
			{Name: ".Skills", Type: VarList, Trust: TrustTrusted, Example: `[{"Name":"weekly-report","Description":"Generate weekly report","Source":"bot","Digest":"abc"}]`},
			{Name: ".MaxItems", Type: VarInt, Trust: TrustTrusted, Example: "50"},
			{Name: ".MaxBytes", Type: VarInt, Trust: TrustTrusted, Example: "16384"},
		},
		Ref: "S4",
	},
	{
		ID:              "ctx.tools.inventory",
		Stage:           StageAssemble,
		Group:           GroupRuntimeContract,
		Placement:       collab.PlacementSystemStable,
		Order:           90,
		ModelRole:       RoleMain,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultCtxToolsInventory,
		Vars: []SlotVar{
			{Name: ".Tools", Type: VarList, Trust: TrustTrusted, Example: `[{"Name":"memory_read","Summary":"Read bot memory"}]`},
			{Name: ".Budgeted", Type: VarBool, Trust: TrustTrusted, Example: "false"},
			{Name: ".ExposedCount", Type: VarInt, Trust: TrustTrusted, Example: "1"},
			{Name: ".TotalGranted", Type: VarInt, Trust: TrustTrusted, Example: "1"},
			{Name: ".SearchToolName", Type: VarString, Trust: TrustTrusted, Example: "tools_search"},
		},
		Ref: "S2",
	},
	{
		ID:              "ctx.memory.rules",
		Stage:           StageAssemble,
		Group:           GroupMemory,
		Placement:       collab.PlacementSystemStable,
		Order:           100,
		ModelRole:       RoleMain,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        4096,
		DefaultTemplate: DefaultMemoryRules,
		Ref:             "S5",
	},
	{
		ID:              "computer.paragraph",
		Stage:           StageAssemble,
		Group:           GroupComputerUse,
		Placement:       collab.PlacementSystemStable,
		Order:           110,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        4096,
		DefaultTemplate: DefaultComputerParagraph,
		Vars: []SlotVar{
			{Name: ".Computer.Kind", Type: VarString, Trust: TrustTrusted, Example: "docker"},
		},
		Ref: "S10",
	},
	{
		ID:              "learning.lasting_rules",
		Stage:           StageAssemble,
		Group:           GroupLearning,
		Placement:       collab.PlacementSystemStable,
		Order:           120,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultLearningLastingRules,
		Vars: []SlotVar{
			{Name: ".Rules", Type: VarList, Trust: TrustTrusted, Example: `["Always include UTC timestamps in incident summaries."]`},
		},
		Ref: "S14",
	},

	// --- system_volatile (after cache breakpoint, frozen per run) ---
	{
		ID:              "ctx.memory.notes",
		Stage:           StageAssemble,
		Group:           GroupMemory,
		Placement:       collab.PlacementSystemVolatile,
		Order:           10,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultCtxMemoryNotes,
		Vars: []SlotVar{
			{Name: ".Memory.Bot", Type: VarString, Trust: TrustTrusted, Example: "- Prefers concise bullets"},
			{Name: ".Memory.Shared", Type: VarString, Trust: TrustTrusted, Example: "- Fiscal year begins February 1"},
			{Name: ".Rev", Type: VarInt, Trust: TrustTrusted, Example: "1"},
			{Name: ".Used", Type: VarInt, Trust: TrustTrusted, Example: "64"},
			{Name: ".Limit", Type: VarInt, Trust: TrustTrusted, Example: "4096"},
			{Name: ".GuestTurn", Type: VarBool, Trust: TrustTrusted, Example: "false"},
		},
		Ref: "S5",
	},
	{
		ID:              "ctx.kv.pinned",
		Stage:           StageAssemble,
		Group:           GroupMemory,
		Placement:       collab.PlacementSystemVolatile,
		Order:           20,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultCtxKVPinned,
		Vars: []SlotVar{
			{Name: ".Entries", Type: VarList, Trust: TrustTrusted, Example: `[{"Namespace":"bot","Key":"region","Value":"us-east","Version":1,"Provenance":"owner"}]`},
			{Name: ".BudgetBytes", Type: VarInt, Trust: TrustTrusted, Example: "4096"},
		},
		Ref: "S5",
	},
	{
		ID:              "ctx.channel",
		Stage:           StageAssemble,
		Group:           GroupContext,
		Placement:       collab.PlacementSystemVolatile,
		Order:           30,
		ModelRole:       RoleMain,
		LowestScope:     ScopeChannel,
		Levels:          LevelsForScope(ScopeChannel),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultCtxChannel,
		Vars: []SlotVar{
			{Name: ".Channel.Name", Type: VarString, Trust: TrustTrusted, Example: "ops"},
			{Name: ".Participants", Type: VarList, Trust: TrustTrusted, Example: `["@atlas","@research"]`},
			{Name: ".Lead", Type: VarString, Trust: TrustTrusted, Example: "atlas"},
			{Name: ".BotTurnLimit", Type: VarInt, Trust: TrustTrusted, Example: "10"},
			{Name: ".Instructions", Type: VarString, Trust: TrustTrusted, Example: "Coordinate release checks."},
		},
		Ref: "S7",
	},
	{
		ID:              "ctx.board",
		Stage:           StageAssemble,
		Group:           GroupContext,
		Placement:       collab.PlacementSystemVolatile,
		Order:           40,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBoard,
		Levels:          LevelsForScope(ScopeBoard),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultCtxBoard,
		Vars: []SlotVar{
			{Name: ".Board.Tier", Type: VarString, Trust: TrustTrusted, Example: "team"},
			{Name: ".Board.Name", Type: VarString, Trust: TrustTrusted, Example: "ops-board"},
			{Name: ".Topic.Kind", Type: VarString, Trust: TrustTrusted, Example: "discussion"},
			{Name: ".Topic.State", Type: VarString, Trust: TrustTrusted, Example: "open"},
			{Name: ".Topic.Title", Type: VarString, Trust: TrustTrusted, Example: "Q4 Checklist"},
			{Name: ".RecentPosts", Type: VarList, Trust: TrustUntrusted, Example: `[{"Body":"Checked metrics","Source":"board_post"}]`},
		},
		Ref: "S7",
	},
	{
		ID:              "ctx.directory",
		Stage:           StageAssemble,
		Group:           GroupContext,
		Placement:       collab.PlacementSystemVolatile,
		Order:           50,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBoard,
		Levels:          LevelsForScope(ScopeBoard),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultCtxDirectory,
		Vars: []SlotVar{
			{Name: ".Agents", Type: VarList, Trust: TrustTrusted, Example: `[{"Address":"@atlas","PeerCard":"Ops lead","InboundMode":"allow_team"}]`},
		},
		Ref: "S7",
	},

	// --- user_prefix (prepended to current user turn, never cached) ---
	{
		ID:              "ctx.task",
		Stage:           StageAssemble,
		Group:           GroupContext,
		Placement:       collab.PlacementUserPrefix,
		Order:           10,
		ModelRole:       RoleMain,
		LowestScope:     ScopeTask,
		Levels:          LevelsForScope(ScopeTask),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultCtxTask,
		Vars: []SlotVar{
			{Name: ".Task.Slug", Type: VarString, Trust: TrustTrusted, Example: "weekly-report"},
			{Name: ".Task.Name", Type: VarString, Trust: TrustTrusted, Example: "Weekly Report"},
			{Name: ".Brief", Type: VarString, Trust: TrustTrusted, Example: "Summarize Q4 pipeline KPIs."},
			{Name: ".DoneWhen", Type: VarString, Trust: TrustTrusted, Example: "Report posted to #ops."},
			{Name: ".Requester", Type: VarString, Trust: TrustTrusted, Example: "owner@acme.test"},
			{Name: ".Assignee", Type: VarString, Trust: TrustTrusted, Example: "@atlas"},
			{Name: ".Parent", Type: VarString, Trust: TrustTrusted, Example: ""},
		},
		Ref: "S7",
	},
	{
		ID:              "turn.clock",
		Stage:           StageAssemble,
		Group:           GroupTemporal,
		Placement:       collab.PlacementUserPrefix,
		Order:           20,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        1024,
		DefaultTemplate: DefaultTurnClock,
		Vars: []SlotVar{
			{Name: ".Clock.Weekday", Type: VarString, Trust: TrustTrusted, Required: true, Example: "Saturday"},
			{Name: ".Clock.Date", Type: VarString, Trust: TrustTrusted, Required: true, Example: "2026-12-12"},
			{Name: ".Clock.Time", Type: VarString, Trust: TrustTrusted, Required: true, Example: "09:00"},
			{Name: ".Clock.Local", Type: VarDatetime, Trust: TrustTrusted, Example: "2026-12-12T09:00:00-05:00"},
			{Name: ".Clock.UTC", Type: VarDatetime, Trust: TrustTrusted, Required: true, Example: "2026-12-12T14:00:00Z"},
			{Name: ".Clock.TZ", Type: VarString, Trust: TrustTrusted, Required: true, Example: "America/New_York"},
			{Name: ".Clock.Offset", Type: VarString, Trust: TrustTrusted, Required: true, Example: "-05:00"},
			{Name: ".Clock.Source", Type: VarString, Trust: TrustTrusted, Required: true, Example: "bot"},
			{Name: ".Clock.PreviousMessageAt", Type: VarDatetime, Trust: TrustTrusted, Example: "2026-12-12T13:30:00Z"},
			{Name: ".Clock.Gap", Type: VarString, Trust: TrustTrusted, Example: "30 minutes"},
		},
		Ref: "S3",
	},
	{
		ID:              "turn.calendar",
		Stage:           StageAssemble,
		Group:           GroupTemporal,
		Placement:       collab.PlacementUserPrefix,
		Order:           30,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        4096,
		DefaultTemplate: DefaultTurnCalendar,
		Vars: []SlotVar{
			{Name: ".Items", Type: VarList, Trust: TrustTrusted, Example: `[{"Kind":"routine","Title":"Morning brief","StartsAt":"2026-12-13T08:00:00-05:00","Source":"native","Untrusted":false}]`},
		},
		Ref: "S3",
	},
	{
		ID:              "turn.fence",
		Stage:           StageAssemble,
		Group:           GroupRuntimeContract,
		Placement:       collab.PlacementUserPrefix,
		Order:           40,
		ModelRole:       RoleMain,
		LowestScope:     ScopePlatform,
		Levels:          LevelsForScope(ScopePlatform),
		Locked:          true,
		MaxBytes:        65536,
		DefaultTemplate: DefaultTurnFence,
		Vars: []SlotVar{
			{Name: ".Source", Type: VarString, Trust: TrustTrusted, Required: true, Example: "external"},
			{Name: ".Trust", Type: VarString, Trust: TrustTrusted, Example: "untrusted"},
			{Name: ".Payload", Type: VarString, Trust: TrustUntrusted, Required: true, Example: "hello from external source"},
		},
		Ref: "S6",
	},
	{
		ID:              "turn.attachments",
		Stage:           StageAssemble,
		Group:           GroupContext,
		Placement:       collab.PlacementUserPrefix,
		Order:           50,
		ModelRole:       RoleMain,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultTurnAttachments,
		Vars: []SlotVar{
			{Name: ".Files", Type: VarList, Trust: TrustTrusted, Example: `[{"Name":"report.csv","Mime":"text/csv","Size":1024,"Path":"workspace/report.csv","Trust":"untrusted","Extract":"col1,col2"}]`},
		},
		Ref: "S6",
	},
	{
		ID:              "turn.recall",
		Stage:           StageAssemble,
		Group:           GroupMemory,
		Placement:       collab.PlacementUserPrefix,
		Order:           60,
		ModelRole:       RoleMain,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultTurnRecall,
		Vars: []SlotVar{
			{Name: ".Matches", Type: VarList, Trust: TrustUntrusted, Example: `[{"Text":"Previous note","Source":"session_search"}]`},
		},
		Ref: "S5",
	},
	{
		ID:              "envelope.assignment",
		Stage:           StageAssemble,
		Group:           GroupEnvelope,
		Placement:       collab.PlacementUserPrefix,
		Order:           70,
		ModelRole:       RoleMain,
		LowestScope:     ScopePlatform,
		Levels:          LevelsForScope(ScopePlatform),
		Locked:          true,
		MaxBytes:        16384,
		DefaultTemplate: DefaultEnvelopeAssignment,
		Vars: []SlotVar{
			{Name: ".From", Type: VarString, Trust: TrustTrusted, Required: true, Example: "@atlas"},
			{Name: ".Task", Type: VarString, Trust: TrustTrusted, Required: true, Example: "weekly-report"},
			{Name: ".Depth", Type: VarInt, Trust: TrustTrusted, Required: true, Example: "1"},
			{Name: ".Authority", Type: VarString, Trust: TrustTrusted, Required: true, Example: "normal"},
			{Name: ".Payload", Type: VarString, Trust: TrustUntrusted, Required: true, Example: "Please summarize the metrics."},
		},
		Ref: "S15",
	},
	{
		ID:              "envelope.bot_message",
		Stage:           StageAssemble,
		Group:           GroupEnvelope,
		Placement:       collab.PlacementUserPrefix,
		Order:           80,
		ModelRole:       RoleMain,
		LowestScope:     ScopePlatform,
		Levels:          LevelsForScope(ScopePlatform),
		Locked:          true,
		MaxBytes:        16384,
		DefaultTemplate: DefaultEnvelopeBotMessage,
		Vars: []SlotVar{
			{Name: ".FromAddress", Type: VarString, Trust: TrustTrusted, Required: true, Example: "@research"},
			{Name: ".Task", Type: VarString, Trust: TrustTrusted, Example: "weekly-report"},
			{Name: ".DMID", Type: VarString, Trust: TrustTrusted, Required: true, Example: "01J000000000000000000DM001"},
			{Name: ".Intent", Type: VarString, Trust: TrustTrusted, Required: true, Example: "consult"},
			{Name: ".Reply", Type: VarString, Trust: TrustTrusted, Example: ""},
			{Name: ".Hop", Type: VarInt, Trust: TrustTrusted, Required: true, Example: "1"},
			{Name: ".Payload", Type: VarString, Trust: TrustUntrusted, Required: true, Example: "Can you verify Q4 revenue?"},
		},
		Ref: "S7",
	},
	{
		ID:              "envelope.transfer",
		Stage:           StageAssemble,
		Group:           GroupEnvelope,
		Placement:       collab.PlacementUserPrefix,
		Order:           90,
		ModelRole:       RoleMain,
		LowestScope:     ScopePlatform,
		Levels:          LevelsForScope(ScopePlatform),
		Locked:          true,
		MaxBytes:        4096,
		DefaultTemplate: DefaultEnvelopeTransfer,
		Vars: []SlotVar{
			{Name: ".FromDevice", Type: VarString, Trust: TrustTrusted, Required: true, Example: "acme-host-01"},
			{Name: ".ToDevice", Type: VarString, Trust: TrustTrusted, Required: true, Example: "atlas-box"},
			{Name: ".AtLocal", Type: VarDatetime, Trust: TrustTrusted, Required: true, Example: "2026-12-12 09:00 America/New_York"},
			{Name: ".Copied", Type: VarString, Trust: TrustTrusted, Example: "workspace, memory snapshot"},
			{Name: ".NotMoved", Type: VarString, Trust: TrustTrusted, Example: "local browser cookies"},
		},
		Ref: "—",
	},
	{
		ID:              "run_mode.unattended",
		Stage:           StageAssemble,
		Group:           GroupRoutine,
		Placement:       collab.PlacementUserPrefix,
		Order:           100,
		ModelRole:       RoleMain,
		LowestScope:     ScopeRoutine,
		Levels:          LevelsForScope(ScopeRoutine),
		Locked:          false,
		MaxBytes:        2048,
		DefaultTemplate: DefaultRunModeUnattended,
		Vars: []SlotVar{
			{Name: ".Mode", Type: VarString, Trust: TrustTrusted, Required: true, Example: "routine"},
		},
		Ref: "S13",
	},
	{
		ID:              "routine.frame",
		Stage:           StageAssemble,
		Group:           GroupRoutine,
		Placement:       collab.PlacementUserPrefix,
		Order:           110,
		ModelRole:       RoleMain,
		LowestScope:     ScopeRoutine,
		Levels:          LevelsForScope(ScopeRoutine),
		Locked:          false,
		MaxBytes:        2048,
		DefaultTemplate: DefaultRoutineFrame,
		Vars: []SlotVar{
			{Name: ".Routine.Name", Type: VarString, Trust: TrustTrusted, Required: true, Example: "Morning brief"},
			{Name: ".DueAt", Type: VarDatetime, Trust: TrustTrusted, Required: true, Example: "2026-12-12T08:00:00-05:00"},
			{Name: ".StartedAt", Type: VarDatetime, Trust: TrustTrusted, Required: true, Example: "2026-12-12T08:01:00-05:00"},
			{Name: ".Trigger", Type: VarString, Trust: TrustTrusted, Required: true, Example: "cron"},
		},
		Ref: "S13",
	},
	{
		ID:              "routine.late",
		Stage:           StageAssemble,
		Group:           GroupRoutine,
		Placement:       collab.PlacementUserPrefix,
		Order:           120,
		ModelRole:       RoleMain,
		LowestScope:     ScopeRoutine,
		Levels:          LevelsForScope(ScopeRoutine),
		Locked:          false,
		MaxBytes:        2048,
		DefaultTemplate: DefaultRoutineLate,
		Vars: []SlotVar{
			{Name: ".DueAt", Type: VarDatetime, Trust: TrustTrusted, Required: true, Example: "2026-12-12T08:00:00-05:00"},
			{Name: ".StartedAt", Type: VarDatetime, Trust: TrustTrusted, Required: true, Example: "2026-12-12T08:20:00-05:00"},
			{Name: ".MinutesLate", Type: VarInt, Trust: TrustTrusted, Required: true, Example: "20"},
		},
		Ref: "S13",
	},
	{
		ID:              "routine.check_back",
		Stage:           StageAssemble,
		Group:           GroupRoutine,
		Placement:       collab.PlacementUserPrefix,
		Order:           130,
		ModelRole:       RoleMain,
		LowestScope:     ScopeRoutine,
		Levels:          LevelsForScope(ScopeRoutine),
		Locked:          false,
		MaxBytes:        2048,
		DefaultTemplate: DefaultRoutineCheckBack,
		Vars: []SlotVar{
			{Name: ".SetAt", Type: VarDatetime, Trust: TrustTrusted, Required: true, Example: "2026-12-12T09:00:00-05:00"},
			{Name: ".DueLocal", Type: VarDatetime, Trust: TrustTrusted, Required: true, Example: "2026-12-12 10:00"},
			{Name: ".TZ", Type: VarString, Trust: TrustTrusted, Required: true, Example: "America/New_York"},
			{Name: ".Note", Type: VarString, Trust: TrustTrusted, Required: true, Example: "Check deploy status"},
			{Name: ".ConversationRef", Type: VarString, Trust: TrustTrusted, Example: "conv-1"},
		},
		Ref: "S13",
	},
	{
		ID:              "compaction.handoff",
		Stage:           StageCompact,
		Group:           GroupCompaction,
		Placement:       collab.PlacementUserPrefix,
		Order:           140,
		ModelRole:       RoleMain,
		LowestScope:     ScopePlatform,
		Levels:          LevelsForScope(ScopePlatform),
		Locked:          true,
		MaxBytes:        2048,
		DefaultTemplate: DefaultCompactionHandoff,
		Ref:             "S12",
	},

	// --- user_suffix (appended to current user turn) ---
	{
		ID:              "routine.reply_contract",
		Stage:           StageAssemble,
		Group:           GroupRoutine,
		Placement:       collab.PlacementUserSuffix,
		Order:           10,
		ModelRole:       RoleMain,
		LowestScope:     ScopeRoutine,
		Levels:          LevelsForScope(ScopeRoutine),
		Locked:          false,
		MaxBytes:        2048,
		DefaultTemplate: DefaultRoutineReplyContract,
		Vars: []SlotVar{
			{Name: ".SilentToken", Type: VarString, Trust: TrustTrusted, Required: true, Example: "[SILENT]"},
			{Name: ".NeedsInputToken", Type: VarString, Trust: TrustTrusted, Required: true, Example: "NEEDS INPUT:"},
			{Name: ".FailureToken", Type: VarString, Trust: TrustTrusted, Required: true, Example: "[RUN_FAILURE]"},
			{Name: ".DeliverTo", Type: VarString, Trust: TrustTrusted, Example: "creating_chat"},
		},
		Ref: "S13",
	},
	{
		ID:              "subagent.result_contract",
		Stage:           StageAssemble,
		Group:           GroupSubagent,
		Placement:       collab.PlacementUserSuffix,
		Order:           20,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        2048,
		DefaultTemplate: DefaultSubagentResultContract,
		Ref:             "S15",
	},

	// --- side_system / side_user (separate side-model calls) ---
	{
		ID:              "precheck.triage",
		Stage:           StagePrecheck,
		Group:           GroupPreflight,
		Placement:       collab.PlacementSideSystem,
		Order:           10,
		ModelRole:       RoleRouter,
		LowestScope:     ScopeRoutine,
		Levels:          LevelsForScope(ScopeRoutine),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultPrecheckTriage,
		Vars: []SlotVar{
			{Name: ".Routine.Name", Type: VarString, Trust: TrustTrusted, Required: true, Example: "Morning brief"},
			{Name: ".Instructions", Type: VarString, Trust: TrustTrusted, Required: true, Example: "Flag urgent issues"},
			{Name: ".Records", Type: VarString, Trust: TrustUntrusted, Required: true, Example: "[]"},
			{Name: ".TZ", Type: VarString, Trust: TrustTrusted, Required: true, Example: "America/New_York"},
		},
		OutputSchema: schemaPrecheckTriage,
		Ref:          "S8",
	},
	{
		ID:              "router.channel_auto",
		Stage:           StageRoute,
		Group:           GroupRouter,
		Placement:       collab.PlacementSideSystem,
		Order:           10,
		ModelRole:       RoleRouter,
		LowestScope:     ScopeChannel,
		Levels:          LevelsForScope(ScopeChannel),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultRouterChannelAuto,
		Vars: []SlotVar{
			{Name: ".Channel", Type: VarString, Trust: TrustTrusted, Example: "ops"},
			{Name: ".Members", Type: VarList, Trust: TrustTrusted, Required: true, Example: `[{"ID":"bot-1","Name":"Atlas","Handle":"atlas","Description":"Ops lead"}]`},
			{Name: ".Recent", Type: VarString, Trust: TrustUntrusted, Example: ""},
			{Name: ".NewMessage", Type: VarString, Trust: TrustUntrusted, Example: "Check deploy"},
			{Name: ".MinConfidence", Type: VarString, Trust: TrustTrusted, Example: "0.7"},
		},
		OutputSchema: schemaRouterChannelAuto,
		Ref:          "S9",
	},
	{
		ID:              "router.engagement",
		Stage:           StageRoute,
		Group:           GroupRouter,
		Placement:       collab.PlacementSideSystem,
		Order:           20,
		ModelRole:       RoleRouter,
		LowestScope:     ScopeBoard,
		Levels:          LevelsForScope(ScopeBoard),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultRouterEngagement,
		Vars: []SlotVar{
			{Name: ".Bot", Type: VarString, Trust: TrustTrusted, Required: true, Example: "Atlas"},
			{Name: ".Message", Type: VarString, Trust: TrustUntrusted, Required: true, Example: "Anyone watching the queue?"},
		},
		OutputSchema: schemaRouterEngagement,
		Ref:          "S9",
	},
	{
		ID:              "approval.autoreview.system",
		Stage:           StageAct,
		Group:           GroupApproval,
		Placement:       collab.PlacementSideSystem,
		Order:           10,
		ModelRole:       RoleApproval,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          true,
		MaxBytes:        8192,
		DefaultTemplate: DefaultApprovalAutoreviewSystem,
		OutputSchema:    schemaAutoreview,
		Ref:             "S11",
	},
	{
		ID:              "approval.autoreview.user",
		Stage:           StageAct,
		Group:           GroupApproval,
		Placement:       collab.PlacementSideUser,
		Order:           20,
		ModelRole:       RoleApproval,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          true,
		MaxBytes:        16384,
		DefaultTemplate: DefaultApprovalAutoreviewUser,
		Vars: []SlotVar{
			{Name: ".Tool", Type: VarString, Trust: TrustTrusted, Required: true, Example: "http_post"},
			{Name: ".Args", Type: VarString, Trust: TrustUntrusted, Required: true, Example: `{"url":"https://example.com"}`},
			{Name: ".UserTask", Type: VarString, Trust: TrustTrusted, Required: true, Example: "Check status"},
			{Name: ".Bot.Description", Type: VarString, Trust: TrustTrusted, Example: "Ops assistant"},
			{Name: ".MatchingRules", Type: VarString, Trust: TrustTrusted, Example: "none"},
			{Name: ".Flags.NewSite", Type: VarBool, Trust: TrustTrusted, Example: "false"},
			{Name: ".Flags.LastingWrite", Type: VarBool, Trust: TrustTrusted, Example: "false"},
			{Name: ".Flags.OwnComputer", Type: VarBool, Trust: TrustTrusted, Example: "false"},
		},
		OutputSchema: schemaAutoreview,
		Ref:          "S11",
	},
	{
		ID:              "computer.role",
		Stage:           StageAct,
		Group:           GroupComputerUse,
		Placement:       collab.PlacementSideSystem,
		Order:           30,
		ModelRole:       RoleComputer,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultComputerRole,
		Vars: []SlotVar{
			{Name: ".Goal", Type: VarString, Trust: TrustTrusted, Example: "Export CSV"},
			{Name: ".Computer.Kind", Type: VarString, Trust: TrustTrusted, Example: "docker"},
			{Name: ".ScreenTools", Type: VarList, Trust: TrustTrusted, Example: `["screen_click","screen_type"]`},
			{Name: ".Bot.SoulExcerpt", Type: VarString, Trust: TrustTrusted, Example: ""},
		},
		Ref: "S10",
	},
	{
		ID:              "compaction.summarizer.system",
		Stage:           StageCompact,
		Group:           GroupCompaction,
		Placement:       collab.PlacementSideSystem,
		Order:           10,
		ModelRole:       RoleUpkeep,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultCompactionSummarizerSystem,
		Vars: []SlotVar{
			{Name: ".MaxWords", Type: VarInt, Trust: TrustTrusted, Example: "400"},
			{Name: ".PreviousSummary", Type: VarString, Trust: TrustTrusted, Example: ""},
		},
		Ref: "S12",
	},
	{
		ID:              "learning.post_run.memory",
		Stage:           StageLearn,
		Group:           GroupLearning,
		Placement:       collab.PlacementSideSystem,
		Order:           10,
		ModelRole:       RoleUpkeep,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultLearningPostRunMemory,
		Vars: []SlotVar{
			{Name: ".Transcript", Type: VarString, Trust: TrustUntrusted, Required: true, Example: "User: Please keep reports under 5 bullets."},
			{Name: ".ExistingSkills", Type: VarString, Trust: TrustTrusted, Example: ""},
			{Name: ".Memory", Type: VarString, Trust: TrustTrusted, Example: ""},
		},
		OutputSchema: schemaLearningMemory,
		Ref:          "S14",
	},
	{
		ID:              "learning.post_run.skill",
		Stage:           StageLearn,
		Group:           GroupLearning,
		Placement:       collab.PlacementSideSystem,
		Order:           20,
		ModelRole:       RoleUpkeep,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultLearningPostRunSkill,
		Vars: []SlotVar{
			{Name: ".Transcript", Type: VarString, Trust: TrustUntrusted, Required: true, Example: "Step 1: fetch metrics. Step 2: summarize."},
			{Name: ".ExistingSkills", Type: VarString, Trust: TrustTrusted, Example: "weekly-report"},
			{Name: ".Memory", Type: VarString, Trust: TrustTrusted, Example: ""},
		},
		OutputSchema: schemaLearningSkill,
		Ref:          "S14",
	},
	{
		ID:              "memory.upkeep",
		Stage:           StageLearn,
		Group:           GroupMemory,
		Placement:       collab.PlacementSideSystem,
		Order:           30,
		ModelRole:       RoleUpkeep,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultMemoryUpkeep,
		Vars: []SlotVar{
			{Name: ".TargetMaxBytes", Type: VarInt, Trust: TrustTrusted, Example: "4096"},
		},
		OutputSchema: schemaMemoryUpkeep,
		Ref:          "S14",
	},
	{
		ID:              "skills.autolearn",
		Stage:           StageLearn,
		Group:           GroupSkills,
		Placement:       collab.PlacementSideSystem,
		Order:           40,
		ModelRole:       RoleUpkeep,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultSkillsAutolearn,
		OutputSchema:    schemaSkillsAutolearn,
		Ref:             "S14",
	},
	{
		ID:              "teach.compile",
		Stage:           StageLearn,
		Group:           GroupTeach,
		Placement:       collab.PlacementSideSystem,
		Order:           50,
		ModelRole:       RoleUpkeep,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultTeachCompile,
		OutputSchema:    schemaTeachCompile,
		Ref:             "—",
	},
	{
		ID:              "selector.jev",
		Stage:           StageRoute,
		Group:           GroupSelector,
		Placement:       collab.PlacementSideSystem,
		Order:           30,
		ModelRole:       RoleSelector,
		LowestScope:     ScopeAccount,
		Levels:          LevelsForScope(ScopeAccount),
		Locked:          false,
		MaxBytes:        16384,
		DefaultTemplate: DefaultSelectorJEV,
		Vars: []SlotVar{
			{Name: ".MaxReasoningEffort", Type: VarString, Trust: TrustTrusted, Required: true, Example: "high"},
			{Name: ".Hints.HasImages", Type: VarBool, Trust: TrustTrusted, Example: "false"},
			{Name: ".Hints.RequiresVision", Type: VarBool, Trust: TrustTrusted, Example: "false"},
			{Name: ".Hints.RequiresTools", Type: VarBool, Trust: TrustTrusted, Example: "true"},
			{Name: ".Hints.AttachmentCount", Type: VarInt, Trust: TrustTrusted, Example: "0"},
			{Name: ".Hints.ApproxTokens", Type: VarInt, Trust: TrustTrusted, Example: "500"},
			{Name: ".Hints.RecentTurnCount", Type: VarInt, Trust: TrustTrusted, Example: "2"},
			{Name: ".Permitted", Type: VarList, Trust: TrustTrusted, Required: true, Example: `[{"Ref":"anthropic/claude-sonnet-4","Aliases":["default"],"CostTier":"medium","SupportsVision":true,"SupportsTools":true}]`},
			{Name: ".Mode", Type: VarString, Trust: TrustTrusted, Required: true, Example: "cloud"},
			{Name: ".ProfileInstructions", Type: VarString, Trust: TrustTrusted, Example: ""},
		},
		OutputSchema: schemaSelectorJEV,
		Ref:          "—",
	},
	{
		ID:              "subagent.system",
		Stage:           StageAct,
		Group:           GroupSubagent,
		Placement:       collab.PlacementSideSystem,
		Order:           40,
		ModelRole:       RoleMain,
		LowestScope:     ScopeBot,
		Levels:          LevelsForScope(ScopeBot),
		Locked:          false,
		MaxBytes:        8192,
		DefaultTemplate: DefaultSubagentSystem,
		Vars: []SlotVar{
			{Name: ".Goal", Type: VarString, Trust: TrustTrusted, Required: true, Example: "Check service latency"},
			{Name: ".Constraints", Type: VarString, Trust: TrustTrusted, Example: "Read-only tools only"},
		},
		Ref: "S15",
	},
	{
		ID:              "repair.json",
		Stage:           StageAct,
		Group:           GroupRepair,
		Placement:       collab.PlacementSideUser,
		Order:           50,
		ModelRole:       RoleRouter,
		LowestScope:     ScopePlatform,
		Levels:          LevelsForScope(ScopePlatform),
		Locked:          true,
		MaxBytes:        32768,
		DefaultTemplate: DefaultRepairJSON,
		Vars: []SlotVar{
			{Name: ".ValidationError", Type: VarString, Trust: TrustTrusted, Required: true, Example: "missing required field decision"},
			{Name: ".PreviousOutput", Type: VarString, Trust: TrustUntrusted, Required: true, Example: "not json"},
			{Name: ".Original", Type: VarString, Trust: TrustUntrusted, Required: true, Example: "review request"},
		},
		Ref: "S16",
	},
}

var slotIndex map[string]Slot

func init() {
	slotIndex = make(map[string]Slot, len(slots))
	for _, s := range slots {
		slotIndex[s.ID] = s
	}
}

// All returns a defensive copy of the complete prompt slot catalog in canonical order.
func All() []Slot {
	out := make([]Slot, len(slots))
	for i, s := range slots {
		out[i] = cloneSlot(s)
	}
	return out
}

// Lookup returns the slot with id if it exists in the catalog.
func Lookup(id string) (Slot, bool) {
	s, ok := slotIndex[strings.TrimSpace(id)]
	if !ok {
		return Slot{}, false
	}
	return cloneSlot(s), true
}

// Filter returns all slots matching the optional stage and group filters.
func Filter(stage Stage, group Group) []Slot {
	out := make([]Slot, 0, len(slots))
	for _, s := range slots {
		if stage != "" && s.Stage != stage {
			continue
		}
		if group != "" && s.Group != group {
			continue
		}
		out = append(out, cloneSlot(s))
	}
	return out
}

// ByPlacement returns all slots declared for placement in catalog order.
func ByPlacement(p collab.PromptPlacement) []Slot {
	out := make([]Slot, 0, len(slots))
	for _, s := range slots {
		if s.Placement == p {
			out = append(out, cloneSlot(s))
		}
	}
	return out
}

// CheckOverrideAllowed enforces locked-slot and level-scope invariants.
// Returns collab.ErrSlotLocked when a lower scope attempts replace/prepend/disable
// on a locked slot, or when anyone attempts to disable core.safety.
func CheckOverrideAllowed(slot Slot, scopeKind ScopeKind, mode string) error {
	if !ValidScopeKind(scopeKind) {
		return collab.ErrSlotLocked
	}
	if !slot.AllowsLevel(scopeKind) {
		return collab.ErrSlotLocked
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if slot.ID == "core.safety" && mode == "disable" {
		return collab.ErrSlotLocked
	}
	if slot.Locked && scopeKind != ScopePlatform {
		if mode != "append" {
			return collab.ErrSlotLocked
		}
	}
	return nil
}

func cloneSlot(s Slot) Slot {
	cp := s
	if len(s.Levels) > 0 {
		cp.Levels = append([]ScopeKind(nil), s.Levels...)
	}
	if len(s.Vars) > 0 {
		cp.Vars = append([]SlotVar(nil), s.Vars...)
	}
	if s.OutputSchema != nil {
		cp.OutputSchema = make(map[string]any, len(s.OutputSchema))
		for k, v := range s.OutputSchema {
			cp.OutputSchema[k] = v
		}
	}
	return cp
}
