package catalog_test

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/agent/prompts/catalog"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

type specSlotRow struct {
	ID          string
	Placement   collab.PromptPlacement
	Locked      bool
	LowestScope catalog.ScopeKind
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "..", "..", "..", ".."))
}

func parsePromptsSpecTable(md string) []specSlotRow {
	var rows []specSlotRow
	inSection := false
	scanner := bufio.NewScanner(strings.NewReader(md))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "## 3. Slot catalog") {
			inSection = true
			continue
		}
		if inSection && strings.HasPrefix(line, "## ") {
			break
		}
		if !inSection || !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) < 5 {
			continue
		}
		idCell := strings.TrimSpace(cells[0])
		if strings.EqualFold(idCell, "slot id") || strings.Trim(idCell, "-: ") == "" {
			continue
		}
		placementCell := strings.TrimSpace(cells[1])
		lockedCell := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(cells[2], "*", "")))
		lowestCell := strings.TrimSpace(cells[3])

		// Split multi-slot rows like "`approval.autoreview.system`, `approval.autoreview.user`".
		rawIDs := strings.Split(idCell, ",")
		rawPlacements := strings.Split(placementCell, ",")
		for i, rawID := range rawIDs {
			id := strings.Trim(strings.TrimSpace(rawID), "`")
			if id == "" {
				continue
			}
			pStr := strings.TrimSpace(placementCell)
			if i < len(rawPlacements) && len(rawPlacements) == len(rawIDs) {
				pStr = strings.TrimSpace(rawPlacements[i])
			}
			// "side_system + side_user" maps to side_system primary placement.
			if strings.Contains(pStr, "+") {
				pStr = strings.TrimSpace(strings.Split(pStr, "+")[0])
			}
			locked := strings.HasPrefix(lockedCell, "yes")
			rows = append(rows, specSlotRow{
				ID:          id,
				Placement:   collab.PromptPlacement(pStr),
				Locked:      locked,
				LowestScope: catalog.ScopeKind(lowestCell),
			})
		}
	}
	return rows
}

// TestCatalogMatchesPromptsSpec fails if the Go catalog diverges from the
// living docs/spec/PROMPTS.md §3 slot catalog table.
func TestCatalogMatchesPromptsSpec(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "docs", "spec", "PROMPTS.md"))
	if err != nil {
		t.Fatalf("read docs/spec/PROMPTS.md: %v", err)
	}
	specRows := parsePromptsSpecTable(string(raw))
	if len(specRows) < 40 {
		t.Fatalf("parsed only %d slot rows from PROMPTS.md; expected >= 40", len(specRows))
	}

	all := catalog.All()
	byID := make(map[string]catalog.Slot, len(all))
	for _, s := range all {
		if _, dup := byID[s.ID]; dup {
			t.Errorf("duplicate slot id %q in catalog", s.ID)
		}
		byID[s.ID] = s
	}

	specIDs := make(map[string]bool, len(specRows))
	for _, row := range specRows {
		specIDs[row.ID] = true
		got, ok := byID[row.ID]
		if !ok {
			t.Errorf("slot %q declared in docs/spec/PROMPTS.md is missing from catalog", row.ID)
			continue
		}
		if got.Placement != row.Placement {
			t.Errorf("slot %q placement = %q, spec = %q", row.ID, got.Placement, row.Placement)
		}
		if got.Locked != row.Locked {
			t.Errorf("slot %q locked = %v, spec = %v", row.ID, got.Locked, row.Locked)
		}
		if got.LowestScope != row.LowestScope {
			t.Errorf("slot %q lowest_scope = %q, spec = %q", row.ID, got.LowestScope, row.LowestScope)
		}
		if !got.AllowsLevel(row.LowestScope) {
			t.Errorf("slot %q Levels %v does not include LowestScope %q", row.ID, got.Levels, row.LowestScope)
		}
	}

	for id := range byID {
		if !specIDs[id] {
			t.Errorf("slot %q exists in catalog but is missing from docs/spec/PROMPTS.md", id)
		}
	}
}

// TestAllDefaultTemplatesValidateAndRender ensures every shipped slot template
// passes strict AST validation, untrusted fencing, and MaxBytes bounds.
func TestAllDefaultTemplatesValidateAndRender(t *testing.T) {
	for _, slot := range catalog.All() {
		slot := slot
		t.Run(slot.ID, func(t *testing.T) {
			if err := render.ValidateTemplate(slot, slot.DefaultTemplate); err != nil {
				t.Fatalf("ValidateTemplate(%s) failed: %v", slot.ID, err)
			}
			if slot.MaxBytes <= 0 {
				t.Errorf("slot %s has non-positive MaxBytes %d", slot.ID, slot.MaxBytes)
			}
			if len(slot.DefaultChecksum()) != 64 {
				t.Errorf("slot %s checksum len = %d, want 64", slot.ID, len(slot.DefaultChecksum()))
			}
		})
	}
}
