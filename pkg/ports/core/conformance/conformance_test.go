package conformance_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type sampleEntity struct {
	ID      string
	Label   string
	Version int64
}

// TestAC1_ConformanceSuitesPassOnInMemoryFakes verifies AC-1:
// Given the in-memory fakes, when the conformance suites run, then all pass.
func TestAC1_ConformanceSuitesPassOnInMemoryFakes(t *testing.T) {
	start := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	conformance.RunAll(t, conformance.CoreFactory[sampleEntity]{
		NewRepo: func(t *testing.T) conformance.RepoFixture[sampleEntity] {
			tx := fakes.NewMemoryTx()
			repo := fakes.NewMemoryRepo(
				func(e sampleEntity) string { return e.ID },
				fakes.WithTx[sampleEntity](tx),
				fakes.WithFilterMatch(func(e sampleEntity, k, v string) bool {
					return k == "label" && e.Label == v
				}),
			)
			return conformance.RepoFixture[sampleEntity]{
				Repo: repo,
				Tx:   tx,
				NewItem: func(id, label string) sampleEntity {
					return sampleEntity{ID: id, Label: label, Version: 1}
				},
				IDOf:         func(e sampleEntity) string { return e.ID },
				LabelOf:      func(e sampleEntity) string { return e.Label },
				FilterKey:    "label",
				TenantScoped: true,
			}
		},
		NewVersionedRepo: func(t *testing.T) conformance.VersionedRepoFixture[sampleEntity] {
			tx := fakes.NewMemoryTx()
			repo := fakes.NewMemoryRepo(
				func(e sampleEntity) string { return e.ID },
				fakes.WithTx[sampleEntity](tx),
				fakes.WithVersionCheck(func(e sampleEntity) int64 { return e.Version }),
			)
			return conformance.VersionedRepoFixture[sampleEntity]{
				Repo: repo,
				Tx:   tx,
				NewItem: func(id, label string, version int64) sampleEntity {
					return sampleEntity{ID: id, Label: label, Version: version}
				},
				IDOf:         func(e sampleEntity) string { return e.ID },
				LabelOf:      func(e sampleEntity) string { return e.Label },
				VersionOf:    func(e sampleEntity) int64 { return e.Version },
				TenantScoped: true,
			}
		},
		NewFireClaimer: func(t *testing.T) conformance.FireClaimerFixture[sampleEntity] {
			tx := fakes.NewMemoryTx()
			claimer := fakes.NewMemoryFireClaimer(
				func(e sampleEntity) string { return e.ID },
				fakes.WithFireTx[sampleEntity](tx),
			)
			return conformance.FireClaimerFixture[sampleEntity]{
				Claimer: claimer,
				Tx:      tx,
				NewRun: func(fireID string) sampleEntity {
					return sampleEntity{ID: fireID, Label: "routine-run", Version: 1}
				},
				TenantScoped: true,
			}
		},
		NewBalanceLedger: func(t *testing.T) conformance.BalanceLedgerFixture {
			tx := fakes.NewMemoryTx()
			ledger := fakes.NewMemoryBalanceLedger(fakes.WithLedgerTx(tx))
			return conformance.BalanceLedgerFixture{
				Ledger: ledger,
				Tx:     tx,
				SeedBalance: func(t *testing.T, accountID string, balanceMicros int64) {
					ledger.SetBalance(accountID, balanceMicros)
				},
			}
		},
		NewSecrets: func(t *testing.T) ports.Secrets {
			return fakes.NewMemorySecrets()
		},
		NewBlobs: func(t *testing.T) ports.Blobs {
			return fakes.NewMemoryBlobs(fakes.NewFakeClock(start))
		},
		NewBus: func(t *testing.T) ports.Bus {
			return fakes.NewMemoryBus(fakes.NewFakeClock(start))
		},
		NewClock: func(t *testing.T) (ports.Clock, func(d time.Duration)) {
			clk := fakes.NewFakeClock(start)
			return clk, func(d time.Duration) { clk.Advance(d) }
		},
		NewCommands: func(t *testing.T) ports.Commands {
			return fakes.NewMemoryCommands(fakes.NewFakeClock(start))
		},
		NewAppliers: func(t *testing.T) ports.Appliers {
			return fakes.NewMemoryAppliers()
		},
		NewForwarder: func(t *testing.T) conformance.ForwarderFixture {
			fwd := fakes.NewFakeForwarder()
			fwd.RegisterDevice("dev-online", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Hugo-Device", "dev-online")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			}))
			return conformance.ForwarderFixture{
				Forwarder:       fwd,
				OnlineDeviceID:  "dev-online",
				OfflineDeviceID: "dev-offline",
				ExpectedBody:    `{"status":"ok"}`,
				ExpectedHeader:  "X-Hugo-Device",
				ExpectedValue:   "dev-online",
			}
		},
	})

	t.Run("GlobalScopeRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[sampleEntity] {
			tx := fakes.NewMemoryTx()
			repo := fakes.NewMemoryRepo(
				func(e sampleEntity) string { return e.ID },
				fakes.WithTx[sampleEntity](tx),
				fakes.WithGlobalScope[sampleEntity](),
			)
			return conformance.RepoFixture[sampleEntity]{
				Repo: repo,
				Tx:   tx,
				NewItem: func(id, label string) sampleEntity {
					return sampleEntity{ID: id, Label: label, Version: 1}
				},
				IDOf:         func(e sampleEntity) string { return e.ID },
				LabelOf:      func(e sampleEntity) string { return e.Label },
				TenantScoped: false,
			}
		})
	})

	t.Run("RealClock", func(t *testing.T) {
		conformance.RunClockSuite(t, func(t *testing.T) (ports.Clock, func(d time.Duration)) {
			return ports.RealClock{}, nil
		})
	})
}

// TestAC2_BlobsGetUnknownSHAReturnsErrNotFound verifies AC-2:
// Given Blobs.Get for an unknown sha, when called, then it returns
// ports.ErrNotFound and never a nil reader with nil error.
func TestAC2_BlobsGetUnknownSHAReturnsErrNotFound(t *testing.T) {
	blobs := fakes.NewMemoryBlobs(fakes.NewFakeClock(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)))
	ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

	unknownSHAs := []string{
		strings.Repeat("0", 64),
		strings.Repeat("f", 64),
		"unknown-sha",
		"",
	}
	for _, sha := range unknownSHAs {
		rc, _, err := blobs.Get(ctx, sha)
		if rc == nil && err == nil {
			t.Fatalf("Blobs.Get(%q) returned nil reader with nil error", sha)
		}
		if !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Blobs.Get(%q): want ports.ErrNotFound, got %v", sha, err)
		}
		if rc != nil {
			_ = rc.Close()
			t.Fatalf("Blobs.Get(%q): expected nil reader on ErrNotFound", sha)
		}
	}
}

// TestAC3_CorePortsContractsAndHelpers verifies AC-3:
// All core port helpers, per-aggregate repository bindings, and sentinel error
// contracts behave consistently from a clean checkout.
func TestAC3_CorePortsContractsAndHelpers(t *testing.T) {
	// Account context helpers fail closed for nil/empty contexts.
	if _, ok := ports.AccountFromContext(nil); ok { //nolint:staticcheck // intentional nil-context contract test
		t.Fatalf("AccountFromContext(nil) should be false")
	}
	if _, err := ports.RequireAccount(context.Background()); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("RequireAccount(Background): want ErrMissingAccount, got %v", err)
	}
	if _, err := ports.RequireAccount(ports.WithAccount(context.Background(), "   ")); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("RequireAccount(blank): want ErrMissingAccount, got %v", err)
	}
	gotAcct, err := ports.RequireAccount(ports.WithAccount(context.Background(), "  "+conformance.AcmeAccountID+" "))
	if err != nil || gotAcct != conformance.AcmeAccountID {
		t.Fatalf("RequireAccount(trimmed): want %q, got %q err=%v", conformance.AcmeAccountID, gotAcct, err)
	}

	// Pagination limit normalization.
	if got := (ports.ListOpts{}).NormalizeLimit(); got != ports.DefaultPageLimit {
		t.Fatalf("default limit: want %d, got %d", ports.DefaultPageLimit, got)
	}
	if got := (ports.ListOpts{Limit: -5}).NormalizeLimit(); got != ports.DefaultPageLimit {
		t.Fatalf("negative limit: want %d, got %d", ports.DefaultPageLimit, got)
	}
	if got := (ports.ListOpts{Limit: 999}).NormalizeLimit(); got != ports.MaxPageLimit {
		t.Fatalf("max limit: want %d, got %d", ports.MaxPageLimit, got)
	}
	if got := (ports.ListOpts{Limit: 25}).NormalizeLimit(); got != 25 {
		t.Fatalf("valid limit: want 25, got %d", got)
	}

	// Blob helpers.
	validSHA := strings.Repeat("a1", 32)
	if !ports.IsValidSHA256(validSHA) {
		t.Fatalf("IsValidSHA256 rejected valid digest %q", validSHA)
	}
	for _, bad := range []string{"", "short", strings.Repeat("A1", 32), strings.Repeat("g1", 32)} {
		if ports.IsValidSHA256(bad) {
			t.Fatalf("IsValidSHA256 accepted invalid digest %q", bad)
		}
	}
	if key := ports.BlobObjectKey(conformance.AcmeAccountID, validSHA); key != "accounts/"+conformance.AcmeAccountID+"/blobs/"+validSHA {
		t.Fatalf("BlobObjectKey mismatch: got %q", key)
	}

	// SecretRef round-trip.
	for _, raw := range []string{"keychain:mcp/github/token", "gsm:DATABASE_URL", "env:HUGO_ENV"} {
		ref, parseErr := ports.ParseSecretRef(raw)
		if parseErr != nil {
			t.Fatalf("ParseSecretRef(%q): %v", raw, parseErr)
		}
		if ref.String() != raw {
			t.Fatalf("SecretRef.String(): want %q, got %q", raw, ref.String())
		}
	}

	// Verify per-aggregate repo interfaces and store auxiliary ports are satisfied by fakes.
	repo := fakes.NewMemoryRepo(func(e sampleEntity) string { return e.ID })
	claimer := fakes.NewMemoryFireClaimer(func(e sampleEntity) string { return e.ID })
	ledger := fakes.NewMemoryBalanceLedger()
	var (
		_ ports.FireClaimer[sampleEntity]             = claimer
		_ ports.BalanceLedger                         = ledger
		_ ports.AccountRepo[sampleEntity]             = repo
		_ ports.UserRepo[sampleEntity]                = repo
		_ ports.MembershipRepo[sampleEntity]          = repo
		_ ports.GrantRepo[sampleEntity]               = repo
		_ ports.SessionRepo[sampleEntity]             = repo
		_ ports.APIKeyRepo[sampleEntity]              = repo
		_ ports.OIDCProviderRepo[sampleEntity]        = repo
		_ ports.SSOGroupMappingRepo[sampleEntity]     = repo
		_ ports.PushTokenRepo[sampleEntity]           = repo
		_ ports.DeviceRepo[sampleEntity]              = repo
		_ ports.DeviceEventRepo[sampleEntity]         = repo
		_ ports.CommandRepo[sampleEntity]             = repo
		_ ports.BotLeaseRepo[sampleEntity]            = repo
		_ ports.BlobMetaRepo[sampleEntity]            = repo
		_ ports.BotRepo[sampleEntity]                 = repo
		_ ports.ChannelRepo[sampleEntity]             = repo
		_ ports.ConversationRepo[sampleEntity]        = repo
		_ ports.MessageRepo[sampleEntity]             = repo
		_ ports.RunRepo[sampleEntity]                 = repo
		_ ports.ToolCallRepo[sampleEntity]            = repo
		_ ports.AssignmentRepo[sampleEntity]          = repo
		_ ports.MemoryFileRepo[sampleEntity]          = repo
		_ ports.MemoryJournalRepo[sampleEntity]       = repo
		_ ports.ApprovalRepo[sampleEntity]            = repo
		_ ports.PolicyRuleRepo[sampleEntity]          = repo
		_ ports.AuditEventRepo[sampleEntity]          = repo
		_ ports.RoutineRepo[sampleEntity]             = repo
		_ ports.RoutineRunRepo[sampleEntity]          = repo
		_ ports.WebhookEndpointRepo[sampleEntity]     = repo
		_ ports.InboundEmailRepo[sampleEntity]        = repo
		_ ports.MCPServerRepo[sampleEntity]           = repo
		_ ports.SkillRepo[sampleEntity]               = repo
		_ ports.TeachRecordingRepo[sampleEntity]      = repo
		_ ports.PluginInstallRepo[sampleEntity]       = repo
		_ ports.RegistryPluginRepo[sampleEntity]      = repo
		_ ports.ComputerRepo[sampleEntity]            = repo
		_ ports.SignInRequestRepo[sampleEntity]       = repo
		_ ports.PlanRepo[sampleEntity]                = repo
		_ ports.EntitlementOverrideRepo[sampleEntity] = repo
		_ ports.KeyEscrowRepo[sampleEntity]           = repo
		_ ports.PriceListRepo[sampleEntity]           = repo
		_ ports.VirtualKeyRepo[sampleEntity]          = repo
		_ ports.CreditBalanceRepo[sampleEntity]       = repo
		_ ports.UsageLedgerRepo[sampleEntity]         = repo
		_ ports.InvoiceRepo[sampleEntity]             = repo
	)
}
