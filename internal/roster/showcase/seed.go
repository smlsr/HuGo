package showcase

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v4"

	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// SeedFile is the seed manifest SeedManifest renders.
const SeedFile = "290-showcase-routines.yaml"

// SeedTarget names the seeded rows the showcase seed attaches to.
type SeedTarget struct {
	AccountID string
	// BotByRealm is the existing seeded bot each realm's routines attach to, so
	// the seed adds presets without exceeding a plan's bot limit.
	BotByRealm map[Realm]string
	ChannelID  string
	CreatedAt  string
}

// AcmeSeedTarget is the default project for tests (org acme, docs/spec/SEED.md).
var AcmeSeedTarget = SeedTarget{
	AccountID: "01J0000000000000000000ACME",
	BotByRealm: map[Realm]string{
		RealmAtHome:      "01J0SEED0000000000000B0T01",
		RealmAtWork:      "01J0SEED0000000000000B0T02",
		RealmForFounders: "01J0SEED0000000000000B0T03",
		RealmForBuilders: "01J0SEED0000000000000B0T04",
	},
	ChannelID: "01J0SEED0000000000000CH001",
	CreatedAt: "2026-01-03T00:00:00Z",
}

// seedModel keeps seeded presets offline: enabling one runs the fake engine
// until the owner picks a real model.
var seedModel = map[string]any{"engine": "fake", "model": "fake-smart"}

type seedSection struct {
	Entity       string           `yaml:"entity"`
	NaturalKey   []string         `yaml:"natural_key"`
	TenantScoped bool             `yaml:"tenant_scoped"`
	Records      []map[string]any `yaml:"records"`
}

type seedDoc struct {
	Version   int           `yaml:"version"`
	Name      string        `yaml:"name"`
	DependsOn []string      `yaml:"depends_on"`
	Sections  []seedSection `yaml:"sections"`
}

const seedHeader = `# Showcase routine presets (CAP-SHOWCASE-TASKS, docs/spec/SEED.md).
# GENERATED from internal/roster/showcase/manifests by SeedManifest; do not edit by hand.
# Regenerate: HUGO_UPDATE_SEED=1 go test ./internal/roster/showcase -run TestAC7_SeedManifestMatchesCatalog
# Every hugo.smldev.net template's routines, triggers and DAG steps attach DISABLED to
# the existing acme bots (home=atlas, work=scout, founders=ledger, builders=relay) with
# the offline fake engine, so the presets are visible without exceeding plan limits.
`

// SeedManifest renders the seed manifest that pre-installs every template's
// routines on target's bots. Output is deterministic.
func SeedManifest(ctx context.Context, cat *Catalog, integrations *intcatalog.Catalog, target SeedTarget) ([]byte, error) {
	if cat == nil {
		return nil, fmt.Errorf("%w: showcase catalog is required", ports.ErrInvalidInput)
	}
	routines := seedSection{Entity: "routines", NaturalKey: []string{"account_id", "bot_id", "name"}, TenantScoped: true}
	triggers := seedSection{Entity: "routine_triggers", NaturalKey: []string{"id"}, TenantScoped: true}
	steps := seedSection{Entity: "routine_steps", NaturalKey: []string{"account_id", "routine_id", "step_key"}, TenantScoped: true}

	for ti, m := range cat.List("") {
		botID := target.BotByRealm[m.Realm]
		if botID == "" {
			return nil, fmt.Errorf("%w: no seed bot for realm %s", ports.ErrInvalidInput, m.Realm)
		}
		bindings := map[string]string{ChannelBinding: target.ChannelID}
		for _, b := range m.Bots {
			bindings[BotBinding(b.Key)] = botID
		}
		plan, err := Render(ctx, m, nil, integrations)
		if err != nil {
			return nil, err
		}
		ri, trg, stp := 0, 0, 0
		for _, step := range plan.Steps {
			if step.Operation != OpCreateRoutine {
				continue
			}
			bound, err := bindValue(step.Body, bindings)
			if err != nil {
				return nil, fmt.Errorf("%s/%s: %w", m.ID, step.Key, err)
			}
			body := bound.(map[string]any)
			ri++
			routineID := fmt.Sprintf("01J0SEEDSHWC0000%02dRTN%05d", ti+1, ri)
			rec := map[string]any{
				"id":             routineID,
				"account_id":     target.AccountID,
				"bot_id":         botID,
				"name":           "showcase-" + m.ID + "-" + strings.TrimPrefix(step.Key, "routine:"),
				"instruction":    body["instruction"],
				"model":          seedModel,
				"enabled":        false,
				"remember_items": body["remember_items"],
				"retry":          body["retry"],
				"workflow_mode":  body["workflow_mode"],
				"version":        1,
			}
			if bt, ok := body["briefing_template"]; ok {
				rec["briefing_template"] = bt
			}
			routines.Records = append(routines.Records, rec)

			for _, raw := range asSlice(body["triggers"]) {
				t := raw.(map[string]any)
				trg++
				triggers.Records = append(triggers.Records, map[string]any{
					"id":         fmt.Sprintf("01J0SEEDSHWC0000%02dTRG%05d", ti+1, trg),
					"account_id": target.AccountID,
					"routine_id": routineID,
					"kind":       t["kind"],
					"spec":       t["spec"],
				})
			}
			for _, raw := range asSlice(body["steps"]) {
				s := raw.(map[string]any)
				stp++
				srec := map[string]any{
					"id":             fmt.Sprintf("01J0SEEDSHWC0000%02dSTP%05d", ti+1, stp),
					"account_id":     target.AccountID,
					"routine_id":     routineID,
					"step_key":       s["step_key"],
					"title":          s["title"],
					"step_order":     s["step_order"],
					"depends_on":     s["depends_on"],
					"tool_or_prompt": s["tool_or_prompt"],
					"timeout_sec":    s["timeout_sec"],
					"retry_policy":   map[string]any{},
					"on_failure":     s["on_failure"],
					"created_at":     target.CreatedAt,
				}
				if c, ok := s["condition_cel"]; ok {
					srec["condition_cel"] = c
				}
				if rp, ok := s["retry_policy"]; ok {
					srec["retry_policy"] = rp
				}
				steps.Records = append(steps.Records, srec)
			}
		}
	}

	doc := seedDoc{
		Version:   1,
		Name:      strings.TrimSuffix(SeedFile, ".yaml"),
		DependsOn: []string{"020-accounts", "110-bots", "140-routines"},
		Sections:  []seedSection{routines, triggers, steps},
	}
	var buf bytes.Buffer
	buf.WriteString(seedHeader)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}
