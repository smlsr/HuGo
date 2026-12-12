package selector

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

func TestResolvePriceRowCloudRef_ColonTaggedAndNonCloudScopes(t *testing.T) {
	tests := []struct {
		name    string
		row     priceListRow
		wantRef string
		wantOK  bool
	}{
		{
			name: "slashed openai fine-tuned model with colons",
			row: priceListRow{
				Model:         "openai/ft:gpt-4o-mini:acme:tag:1",
				UpstreamModel: "openai/ft:gpt-4o-mini:acme:tag:1",
			},
			wantRef: "cloud:openai/ft:gpt-4o-mini:acme:tag:1",
			wantOK:  true,
		},
		{
			name: "slashed bedrock version-colon model",
			row: priceListRow{
				Model:         "bedrock/anthropic.claude-3-5-sonnet-20241022-v2:0",
				UpstreamModel: "bedrock/anthropic.claude-3-5-sonnet-20241022-v2:0",
			},
			wantRef: "cloud:bedrock/anthropic.claude-3-5-sonnet-20241022-v2:0",
			wantOK:  true,
		},
		{
			name: "bare fine-tuned model qualified with provider",
			row: priceListRow{
				Model:         "ft:gpt-4o-mini:acme:tag:1",
				Provider:      "openai",
				UpstreamModel: "ft:gpt-4o-mini:acme:tag:1",
			},
			wantRef: "cloud:openai/ft:gpt-4o-mini:acme:tag:1",
			wantOK:  true,
		},
		{
			name: "bare bedrock colon-tagged model qualified with provider",
			row: priceListRow{
				Model:         "anthropic.claude-3-5-sonnet-20241022-v2:0",
				Provider:      "bedrock",
				UpstreamModel: "anthropic.claude-3-5-sonnet-20241022-v2:0",
			},
			wantRef: "cloud:bedrock/anthropic.claude-3-5-sonnet-20241022-v2:0",
			wantOK:  true,
		},
		{
			name: "bare colon model without provider falls back to slashed upstream_model",
			row: priceListRow{
				Model:         "ft:gpt-4o-mini:acme:tag:1",
				UpstreamModel: "openai/ft:gpt-4o-mini:acme:tag:1",
			},
			wantRef: "cloud:openai/ft:gpt-4o-mini:acme:tag:1",
			wantOK:  true,
		},
		{
			name: "empty model falls back to bare colon upstream_model qualified with provider",
			row: priceListRow{
				Model:         "",
				Provider:      "openai",
				UpstreamModel: "ft:gpt-4o-mini:acme:tag:2",
			},
			wantRef: "cloud:openai/ft:gpt-4o-mini:acme:tag:2",
			wantOK:  true,
		},
		{
			name: "explicit cloud-prefixed colon model",
			row: priceListRow{
				Model: "cloud:openai/ft:gpt-4o-mini:acme:tag:1",
			},
			wantRef: "cloud:openai/ft:gpt-4o-mini:acme:tag:1",
			wantOK:  true,
		},
		{
			name: "explicit local scope rejected without falling back to upstream_model",
			row: priceListRow{
				Model:         "local:ollama/llama3.3:8b",
				Provider:      "ollama",
				UpstreamModel: "openai/gpt-5",
			},
			wantOK: false,
		},
		{
			name: "uppercase LOCAL scope rejected",
			row: priceListRow{
				Model:    "LOCAL:ollama/llama3.3:latest",
				Provider: "ollama",
			},
			wantOK: false,
		},
		{
			name: "bare local-prefixed model rejected even with provider",
			row: priceListRow{
				Model:    "local:llama3.3",
				Provider: "ollama",
			},
			wantOK: false,
		},
		{
			name: "local-prefixed upstream_model fallback rejected",
			row: priceListRow{
				Model:         "",
				UpstreamModel: "local:ollama/llama3.3:8b",
			},
			wantOK: false,
		},
		{
			name: "unknown scope prefix before slash rejected by provider validation",
			row: priceListRow{
				Model:         "byok:openai/gpt-5",
				UpstreamModel: "openai/gpt-5",
			},
			wantOK: false,
		},
		{
			name: "malformed explicit cloud prefix rejected without upstream fallback",
			row: priceListRow{
				Model:         "cloud:invalid-no-slash",
				UpstreamModel: "openai/gpt-5",
			},
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := resolvePriceRowCloudRef(tc.row)
			if ok != tc.wantOK {
				t.Fatalf("resolvePriceRowCloudRef(%+v) ok = %v (ref=%q), want ok=%v", tc.row, ok, got.String(), tc.wantOK)
			}
			if tc.wantOK && got.String() != tc.wantRef {
				t.Fatalf("resolvePriceRowCloudRef(%+v) = %q, want %q", tc.row, got.String(), tc.wantRef)
			}
		})
	}
}

func TestPriceListCatalogProvider_ColonTaggedModelsAndLocalRejection(t *testing.T) {
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "aliases-colon.db")
	sqlDB, err := sql.Open("sqlite", dbFile)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	cs, err := corestore.NewFromSQLDB(sqlDB, corestore.DialectSQLite, slog.New(slog.NewJSONHandler(io.Discard, nil)), ports.RealClock{})
	if err != nil {
		t.Fatalf("core.NewFromSQLDB: %v", err)
	}

	ddl := `CREATE TABLE price_list (
		model TEXT PRIMARY KEY,
		provider TEXT NOT NULL DEFAULT '',
		upstream_model TEXT NOT NULL,
		enabled BOOLEAN NOT NULL DEFAULT 1,
		aliases TEXT NOT NULL DEFAULT '[]',
		cost_tier TEXT NOT NULL DEFAULT 'standard',
		supports_reasoning_effort BOOLEAN NOT NULL DEFAULT 0,
		router_eligible BOOLEAN NOT NULL DEFAULT 1,
		sku_kind TEXT NOT NULL DEFAULT 'llm',
		effective_from DATETIME NOT NULL DEFAULT '2026-01-01T00:00:00Z',
		effective_to DATETIME
	)`
	if err := cs.DB().Exec(ddl).Error; err != nil {
		t.Fatalf("create price_list: %v", err)
	}

	inserts := []string{
		`INSERT INTO price_list (model, provider, upstream_model, enabled, cost_tier, router_eligible) VALUES ('openai/ft:gpt-4o-mini:acme:tag:1', 'openai', 'openai/ft:gpt-4o-mini:acme:tag:1', 1, 'flagship', 0)`,
		`INSERT INTO price_list (model, provider, upstream_model, enabled, cost_tier, router_eligible) VALUES ('bedrock/anthropic.claude-3-5-sonnet-20241022-v2:0', 'bedrock', 'bedrock/anthropic.claude-3-5-sonnet-20241022-v2:0', 1, 'standard', 1)`,
		`INSERT INTO price_list (model, provider, upstream_model, enabled, cost_tier, router_eligible) VALUES ('ft:gpt-4o-mini:acme:bare:2', 'openai', 'ft:gpt-4o-mini:acme:bare:2', 1, 'economy', 1)`,
		`INSERT INTO price_list (model, provider, upstream_model, enabled, cost_tier, router_eligible) VALUES ('local:ollama/llama3.3:8b', 'ollama', 'local:ollama/llama3.3:8b', 1, 'economy', 1)`,
	}
	for _, stmt := range inserts {
		if err := cs.DB().Exec(stmt).Error; err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}

	fixedClock := staticTestClock{now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
	prov := NewPriceListCatalogProvider(cs.DB(), DefaultCloudCatalog()).WithClock(fixedClock)
	cands, err := prov.ListCloudCandidates(ctx)
	if err != nil {
		t.Fatalf("ListCloudCandidates: %v", err)
	}

	byRef := make(map[string]modelselect.SelectionCandidate, len(cands))
	for _, c := range cands {
		byRef[c.Ref] = c
	}

	ftSlashed, ok := byRef["cloud:openai/ft:gpt-4o-mini:acme:tag:1"]
	if !ok || ftSlashed.CostTier != modelselect.CostTierFlagship || ftSlashed.RouterEligible {
		t.Fatalf("expected slashed colon-tagged ft model (flagship, router_eligible=false), got ok=%v cand=%+v", ok, ftSlashed)
	}
	bedrock, ok := byRef["cloud:bedrock/anthropic.claude-3-5-sonnet-20241022-v2:0"]
	if !ok || bedrock.CostTier != modelselect.CostTierStandard || !bedrock.RouterEligible {
		t.Fatalf("expected bedrock colon-tagged model (standard, router_eligible=true), got ok=%v cand=%+v", ok, bedrock)
	}
	ftBare, ok := byRef["cloud:openai/ft:gpt-4o-mini:acme:bare:2"]
	if !ok || ftBare.CostTier != modelselect.CostTierEconomy || !ftBare.RouterEligible {
		t.Fatalf("expected bare colon-tagged ft model qualified by provider (economy, router_eligible=true), got ok=%v cand=%+v", ok, ftBare)
	}
	for ref := range byRef {
		if ref == "local:ollama/llama3.3:8b" || ref == "cloud:ollama/local:ollama/llama3.3:8b" {
			t.Fatalf("local-scoped row unexpectedly leaked into cloud catalog: %q", ref)
		}
	}
}

type staticTestClock struct {
	now time.Time
}

func (c staticTestClock) Now() time.Time                         { return c.now }
func (c staticTestClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
