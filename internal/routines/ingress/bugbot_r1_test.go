package ingress_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/ingress"
	storebots "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// strictSchemedSecrets enforces ports.ParseSecretRef on every Get call and
// records all requested refs so tests fail immediately if bare schemeless
// secret names are ever passed to ports.Secrets.Get.
type strictSchemedSecrets struct {
	mu         sync.Mutex
	values     map[string]string
	calls      []string
	schemeless []string
}

func newStrictSchemedSecrets(values map[string]string) *strictSchemedSecrets {
	cp := make(map[string]string, len(values))
	for k, v := range values {
		cp[k] = v
	}
	return &strictSchemedSecrets{values: cp}
}

func (s *strictSchemedSecrets) Get(_ context.Context, ref string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, ref)
	if _, err := ports.ParseSecretRef(ref); err != nil {
		s.schemeless = append(s.schemeless, ref)
		return "", ports.ErrInvalidSecretRef
	}
	v, ok := s.values[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (s *strictSchemedSecrets) Put(_ context.Context, ref, value string) error {
	if _, err := ports.ParseSecretRef(ref); err != nil {
		return ports.ErrInvalidSecretRef
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[ref] = value
	return nil
}

func (s *strictSchemedSecrets) Delete(_ context.Context, ref string) error {
	if _, err := ports.ParseSecretRef(ref); err != nil {
		return ports.ErrInvalidSecretRef
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, ref)
	return nil
}

func (s *strictSchemedSecrets) SchemelessCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.schemeless))
	copy(out, s.schemeless)
	return out
}

type seededCloudDB struct {
	dbPath   string
	core     *corestore.Store
	devStore *devices.Store
	rtnStore *storeroutines.Store
	fixedNow time.Time
}

func openSeededCloudDB(t *testing.T, fixedNow time.Time) *seededCloudDB {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "bugbot_r1.db")
	clk := corefakes.NewFakeClock(fixedNow)

	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	core, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("core.Migrate: %v", err)
	}
	sqlDB, err := core.DB().DB()
	if err != nil {
		t.Fatalf("core.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}
	migrateSQLiteRoutineCloudTables(t, sqlDB)

	if err := core.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow}); err != nil {
		t.Fatalf("seed acme account: %v", err)
	}
	ownerName := "Owner Acme"
	if err := core.Users().Put(ctx, corestore.User{ID: acmeOwnerUserID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: fixedNow}); err != nil {
		t.Fatalf("seed owner user: %v", err)
	}
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault policy: %v", err)
	}
	enfSeed, err := enforcer.New(enforcer.Config{DB: core.DB()})
	if err != nil {
		t.Fatalf("enforcer.New seed: %v", err)
	}
	if _, err := enfSeed.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerUserID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("seed owner grant: %v", err)
	}
	_ = enfSeed.Close(ctx)

	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	botStore, _ := storebots.New(core.DB(), storebots.DialectSQLite, storebots.WithClock(clk))
	devStore, _ := devices.NewStore(core.DB(), devices.DialectSQLite, storebotsClockOpt(clk))
	rtnStore, _ := storeroutines.NewFromGORM(storeroutines.DialectSQLite, core.DB())

	_ = botStore.Bots().Put(acmeCtx, storebots.Bot{
		ID: acmeBotAtlasID, AccountID: acmeAccountID, Name: "Atlas", Instructions: "Seeded bot",
		Models: storebots.JSON(`{}`), Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow,
	})
	_ = devStore.Devices.Put(acmeCtx, devices.Device{
		ID: acmeDeviceID, AccountID: acmeAccountID, Name: "atlas-host", Kind: devices.DeviceKindDesktop,
		PublicKey: []byte("ed25519-test-pubkey-32-bytes-000"), CreatedAt: fixedNow,
	})
	_ = devStore.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID: acmeBotAtlasID, AccountID: acmeAccountID, DeviceID: acmeDeviceID, Fence: 1, ExpiresAt: fixedNow.Add(24 * time.Hour),
	})
	_ = rtnStore.Routines().Put(acmeCtx, storeroutines.Routine{
		ID: acmeWebhookRoutine, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Name: "Wired Webhook", Instruction: "Handle webhook", Enabled: true, Retry: "none", Version: 1,
	})
	_ = rtnStore.Triggers().Put(acmeCtx, storeroutines.RoutineTrigger{
		ID: acmeWebhookTrigID, AccountID: acmeAccountID, RoutineID: acmeWebhookRoutine, Kind: string(fire.TriggerWebhook), Spec: storeroutines.JSONB(`{}`),
	})
	_ = rtnStore.Routines().Put(acmeCtx, storeroutines.Routine{
		ID: acmeEmailRoutine, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Name: "Wired Email", Instruction: "Handle email", Enabled: true, Retry: "none", Version: 1,
	})
	_ = rtnStore.Triggers().Put(acmeCtx, storeroutines.RoutineTrigger{
		ID: acmeEmailTrigID, AccountID: acmeAccountID, RoutineID: acmeEmailRoutine, Kind: string(fire.TriggerEmail), Spec: storeroutines.JSONB(`{}`),
	})

	return &seededCloudDB{
		dbPath:   dbPath,
		core:     core,
		devStore: devStore,
		rtnStore: rtnStore,
		fixedNow: fixedNow,
	}
}

func storebotsClockOpt(clk ports.Clock) devices.StoreOption {
	return devices.WithClock(clk)
}

func bootWiredCloudPod(t *testing.T, db *seededCloudDB, cfg app.Config, clk ports.Clock, secrets ports.Secrets, cmds ports.Commands) *app.App {
	t.Helper()
	t.Setenv("OTEL_SDK_DISABLED", "true")
	if cfg.Role == "" {
		cfg.Role = app.RoleAPI
	}
	if cfg.Env == "" {
		cfg.Env = "local"
	}
	memBlobs := corefakes.NewMemoryBlobs(clk)
	logBuf := &syncBuffer{}
	cloudApp, err := app.New(context.Background(), cfg,
		app.WithClock(clk),
		app.WithSecrets(secrets),
		app.WithTelemetryOptions(
			telemetry.WithLogWriter(logBuf),
			telemetry.WithWarningWriter(io.Discard),
			telemetry.WithDisableRetry(),
			telemetry.WithExportTimeout(50*time.Millisecond),
		),
		app.WithRegistrations(
			func(a *app.App) {
				a.Blobs = memBlobs
				if cmds != nil {
					a.Commands = cmds
				} else {
					a.Commands = lease.NewCommandAdapter(db.devStore.Commands)
				}
				a.Repos.Register("core.store", db.core)
				a.Repos.Register("devices.store", db.devStore)
			},
			enforcer.WireApp,
			ingress.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("bootWiredCloudPod app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })
	return cloudApp
}

// TestBugbotR1_1_ResolveMailVerifierUsesSchemedSecretRefs verifies Finding 1:
// resolveMailVerifier resolves MAIL_INBOUND_SECRET via SecretIDs (gsm:/env:)
// and "env:MAIL_INBOUND_SECRET" before os.Getenv, and NEVER passes a bare
// schemeless secret name to a.Secrets.Get.
func TestBugbotR1_1_ResolveMailVerifierUsesSchemedSecretRefs(t *testing.T) {
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("MAIL_INBOUND_SECRET", "")
	t.Setenv("HUGO_WEBHOOK_SEALING_KEY", "")

	fixedNow := time.Date(2026, 6, 1, 15, 30, 0, 0, time.UTC)
	mailPayload := []byte(`{"message_id":"<m1@vendor.test>","from":"alerts@vendor.test","to":["atlas+acme@inbound.hugo.app"],"subject":"Ping","text":"hello"}`)

	cases := []struct {
		name       string
		secretIDs  map[string]string
		storeVals  map[string]string
		envVal     string
		wantSecret string
	}{
		{
			name:       "mapped_bare_secret_id_normalizes_to_gsm",
			secretIDs:  map[string]string{"MAIL_INBOUND_SECRET": "hugo-mail-inbound-secret"},
			storeVals:  map[string]string{"gsm:hugo-mail-inbound-secret": "gsm-mail-secret-1"},
			wantSecret: "gsm-mail-secret-1",
		},
		{
			name:       "mapped_explicit_gsm_ref",
			secretIDs:  map[string]string{"MAIL_INBOUND_SECRET": "gsm:prod-mail-key"},
			storeVals:  map[string]string{"gsm:prod-mail-key": "gsm-mail-secret-2"},
			wantSecret: "gsm-mail-secret-2",
		},
		{
			name:       "mapped_explicit_env_ref",
			secretIDs:  map[string]string{"MAIL_INBOUND_SECRET": "env:ALT_MAIL_SECRET"},
			storeVals:  map[string]string{"env:ALT_MAIL_SECRET": "alt-env-mail-secret"},
			wantSecret: "alt-env-mail-secret",
		},
		{
			name:       "env_schemed_secret_via_ports_secrets",
			storeVals:  map[string]string{"env:MAIL_INBOUND_SECRET": "schemed-env-mail-secret"},
			wantSecret: "schemed-env-mail-secret",
		},
		{
			name: "env_ref_pointing_to_gsm_expands_cleanly",
			storeVals: map[string]string{
				"env:MAIL_INBOUND_SECRET":    "gsm:indirected-mail-secret",
				"gsm:indirected-mail-secret": "expanded-gsm-mail-secret",
			},
			wantSecret: "expanded-gsm-mail-secret",
		},
		{
			name:       "os_getenv_fallback_when_store_returns_not_found",
			storeVals:  map[string]string{},
			envVal:     "os-fallback-mail-secret",
			wantSecret: "os-fallback-mail-secret",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MAIL_INBOUND_SECRET", tc.envVal)
			db := openSeededCloudDB(t, fixedNow)
			clk := corefakes.NewFakeClock(fixedNow)
			sec := newStrictSchemedSecrets(tc.storeVals)
			if _, hasKMS := sec.values["env:KMS_KEY_DATA"]; !hasKMS {
				sec.values["env:KMS_KEY_DATA"] = "kms-shared-test-key-0123456789abcdef"
			}

			pod := bootWiredCloudPod(t, db, app.Config{
				Role:      app.RoleAPI,
				Env:       "local",
				SecretIDs: tc.secretIDs,
			}, clk, sec, nil)

			if bad := sec.SchemelessCalls(); len(bad) != 0 {
				t.Fatalf("a.Secrets.Get received bare schemeless refs: %v", bad)
			}

			rec := doReq(t, pod.Router, http.MethodPost, "/api/v1/inbound-email", mailPayload, map[string]string{
				"Content-Type":          "application/json",
				ingress.HeaderSignature: ingress.SignPayload(tc.wantSecret, mailPayload),
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("inbound email status=%d body=%s, want 200", rec.Code, rec.Body.String())
			}

			// Wrong secret must fail closed with 401.
			badRec := doReq(t, pod.Router, http.MethodPost, "/api/v1/inbound-email", mailPayload, map[string]string{
				"Content-Type":          "application/json",
				ingress.HeaderSignature: ingress.SignPayload("wrong-secret", mailPayload),
			})
			if badRec.Code != http.StatusUnauthorized {
				t.Fatalf("bad signature status=%d, want 401", badRec.Code)
			}
		})
	}
}

// TestBugbotR1_2_WebhookSealerDeterministicAcrossPodsAndRestarts verifies Finding 2:
// multi-replica hugo-cloud pods derive the exact same cluster-shared HKDF sealing
// key from KMS_KEY_DATA (or WEBHOOK_SEALING_KEY override / SESSION_SIGNING_KEY),
// never silently falling back to per-pod ephemeral keys in multi-replica envs.
func TestBugbotR1_2_WebhookSealerDeterministicAcrossPodsAndRestarts(t *testing.T) {
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("HUGO_WEBHOOK_SEALING_KEY", "")
	t.Setenv("WEBHOOK_SEALING_KEY", "")
	t.Setenv("KMS_KEY_DATA", "")

	fixedNow := time.Now().UTC().Truncate(time.Second)

	t.Run("kms_key_data_shared_across_two_pods_verifies_rotated_secret", func(t *testing.T) {
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		secA := newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"gsm:cluster-kms-key":     "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		})
		secB := newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		})

		podA := bootWiredCloudPod(t, db, app.Config{
			Role:      app.RoleAPI,
			Env:       "local",
			SecretIDs: map[string]string{"KMS_KEY_DATA": "cluster-kms-key"},
		}, clk, secA, nil)
		podB := bootWiredCloudPod(t, db, app.Config{
			Role: app.RoleAPI,
			Env:  "local",
		}, clk, secB, nil)

		if bad := append(secA.SchemelessCalls(), secB.SchemelessCalls()...); len(bad) > 0 {
			t.Fatalf("unexpected schemeless secret refs: %v", bad)
		}

		// Pod A rotates webhook secret.
		rotRec := doReq(t, podA.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
			"Content-Type":  "application/json",
		})
		if rotRec.Code != http.StatusOK {
			t.Fatalf("podA rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
		}
		var ep gen.WebhookEndpoint
		if err := json.Unmarshal(rotRec.Body.Bytes(), &ep); err != nil {
			t.Fatalf("decode rotate resp: %v", err)
		}
		if ep.Id == nil || ep.Secret == nil || *ep.Secret == "" {
			t.Fatalf("rotate missing id/secret: %+v", ep)
		}

		// Pod B (completely separate instance) verifies signed webhook using Pod A's sealed row!
		body := []byte(`{"event":"cross-pod-kms-verify"}`)
		hookRec := doReq(t, podB.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, map[string]string{
			"Content-Type":          "application/json",
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		})
		if hookRec.Code != http.StatusOK {
			t.Fatalf("podB receiveWebhook status=%d body=%s, want 200", hookRec.Code, hookRec.Body.String())
		}
		var hookResp gen.WebhookEndpoint
		_ = json.Unmarshal(hookRec.Body.Bytes(), &hookResp)
		if hookResp.Dispatched == nil || !*hookResp.Dispatched {
			t.Fatalf("expected dispatched=true on podB, got %+v", hookResp)
		}
	})

	t.Run("kms_key_ring_rotation_unseals_previous_version_on_new_pod", func(t *testing.T) {
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		podOld := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "v1=kms-v1-secret-material-0123456789",
		}), nil)
		podNew := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "v2=kms-v2-secret-material-fedcba9876,v1=kms-v1-secret-material-0123456789",
		}), nil)

		rotRec := doReq(t, podOld.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
			"Content-Type":  "application/json",
		})
		if rotRec.Code != http.StatusOK {
			t.Fatalf("podOld rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		body := []byte(`{"event":"after-kms-ring-rotation"}`)
		hookRec := doReq(t, podNew.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, map[string]string{
			"Content-Type":          "application/json",
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		})
		if hookRec.Code != http.StatusOK {
			t.Fatalf("podNew verify after ring rotation status=%d body=%s, want 200", hookRec.Code, hookRec.Body.String())
		}
	})

	t.Run("explicit_webhook_sealing_key_overrides_kms_key_data", func(t *testing.T) {
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		podA := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "kms-base-key-0123456789abcdef",
			"env:WEBHOOK_SEALING_KEY": "explicit-override-sealing-key-xyz",
		}), nil)
		podB := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "kms-base-key-0123456789abcdef",
			"env:WEBHOOK_SEALING_KEY": "explicit-override-sealing-key-xyz",
		}), nil)
		podKMSOnly := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "kms-base-key-0123456789abcdef",
		}), nil)

		rotRec := doReq(t, podA.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
		})
		if rotRec.Code != http.StatusOK {
			t.Fatalf("podA override rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		body := []byte(`{"event":"override-check"}`)
		sig := ingress.SignPayload(*ep.Secret, body)

		// Pod B (with matching override) verifies cleanly.
		if rec := doReq(t, podB.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, map[string]string{ingress.HeaderSignature: sig}); rec.Code != http.StatusOK {
			t.Fatalf("podB with override status=%d body=%s, want 200", rec.Code, rec.Body.String())
		}
		// Pod without override cannot unseal because explicit override was used instead of KMS_KEY_DATA.
		if rec := doReq(t, podKMSOnly.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, map[string]string{ingress.HeaderSignature: sig}); rec.Code != http.StatusUnauthorized {
			t.Fatalf("podKMSOnly status=%d, want 401 (override key must take precedence)", rec.Code)
		}
	})

	t.Run("public_gcp_kms_resource_path_falls_back_to_session_signing_key", func(t *testing.T) {
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		podWithPath := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, newStrictSchemedSecrets(map[string]string{
			"env:KMS_KEY_DATA":        "projects/demo-proj/locations/us-central1/keyRings/hugo/cryptoKeys/kek",
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
		}), nil)
		podSessionOnly := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
		}), nil)

		rotRec := doReq(t, podWithPath.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
		})
		if rotRec.Code != http.StatusOK {
			t.Fatalf("podWithPath rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		body := []byte(`{"event":"gcp-kms-path-skipped"}`)
		rec := doReq(t, podSessionOnly.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, map[string]string{
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("podSessionOnly verify status=%d body=%s, want 200 (public KMS path must not be used as symmetric key)", rec.Code, rec.Body.String())
		}
	})

	t.Run("non_local_env_fails_closed_when_no_sealing_key_configured", func(t *testing.T) {
		t.Setenv("SESSION_SIGNING_KEY", "")
		t.Setenv("KMS_KEY_DATA", "")
		t.Setenv("WEBHOOK_SEALING_KEY", "")
		t.Setenv("HUGO_WEBHOOK_SEALING_KEY", "")

		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		pod := bootWiredCloudPod(t, db, app.Config{
			Role: app.RoleAPI,
			Env:  "staging",
		}, clk, newStrictSchemedSecrets(nil), nil)

		rec := doReq(t, pod.Router, http.MethodGet, "/readyz", nil, nil)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("staging /readyz without sealing key status=%d body=%s, want 503", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "routines.webhook_sealer") {
			t.Fatalf("expected routines.webhook_sealer readiness failure in body: %s", rec.Body.String())
		}
	})
}

// TestBugbotR1_3_CrossMinuteRetriesDeduplicatedAcrossPodsAndRestarts verifies Finding 3:
// cross-minute webhook and email retries arriving on a DIFFERENT hugo-cloud pod
// (or after pod restart), concurrent cross-minute races across pods, Redis SET NX PX
// deduplication, and deterministic ScheduledAt from X-Hugo-Timestamp never dispatch
// duplicate routine runs.
func TestBugbotR1_3_CrossMinuteRetriesDeduplicatedAcrossPodsAndRestarts(t *testing.T) {
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("KMS_KEY_DATA", "shared-kms-key-for-dedupe-tests-0123456789")
	t.Setenv("MAIL_INBOUND_SECRET", testInboundSecret)

	t.Run("cross_minute_webhook_and_email_retry_across_two_pods_no_redis", func(t *testing.T) {
		fixedNow := time.Now().UTC().Truncate(time.Minute).Add(10 * time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		sharedCmds := &recordingCommands{}
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		sec := newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "shared-kms-key-for-dedupe-tests-0123456789",
			"env:MAIL_INBOUND_SECRET": testInboundSecret,
		})

		podA := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, sec, sharedCmds)

		rotRec := doReq(t, podA.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
		})
		if rotRec.Code != http.StatusOK {
			t.Fatalf("podA rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		// 1. Webhook arrives on Pod A at 15:30:10Z (NO X-Hugo-Timestamp header).
		body := []byte(`{"order":"ord-cross-pod-1"}`)
		headers := map[string]string{
			"Content-Type":          "application/json",
			"Idempotency-Key":       "delivery-cross-pod-1",
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		}
		firstRec := doReq(t, podA.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
		if firstRec.Code != http.StatusOK {
			t.Fatalf("podA webhook status=%d body=%s", firstRec.Code, firstRec.Body.String())
		}
		var firstResp gen.WebhookEndpoint
		_ = json.Unmarshal(firstRec.Body.Bytes(), &firstResp)
		if firstResp.Dispatched == nil || !*firstResp.Dispatched || firstResp.Duplicate == nil || *firstResp.Duplicate {
			t.Fatalf("podA first webhook want dispatched=true duplicate=false, got %+v", firstResp)
		}
		if len(sharedCmds.All()) != 1 {
			t.Fatalf("commands after podA = %d, want 1", len(sharedCmds.All()))
		}

		// 2. Advance clock by 7 minutes (cross-minute!) and boot a BRAND-NEW Pod B over the same DB.
		clk.Advance(7 * time.Minute)
		podB := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, sec, sharedCmds)

		retryRec := doReq(t, podB.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
		if retryRec.Code != http.StatusOK {
			t.Fatalf("podB cross-minute retry status=%d body=%s", retryRec.Code, retryRec.Body.String())
		}
		var retryResp gen.WebhookEndpoint
		_ = json.Unmarshal(retryRec.Body.Bytes(), &retryResp)
		if retryResp.Duplicate == nil || !*retryResp.Duplicate || retryResp.Dispatched == nil || *retryResp.Dispatched {
			t.Fatalf("podB retry want duplicate=true dispatched=false, got %+v", retryResp)
		}
		if retryResp.FireId == nil || firstResp.FireId == nil || *retryResp.FireId != *firstResp.FireId {
			t.Fatalf("podB duplicate fire_id=%v, want %v", retryResp.FireId, firstResp.FireId)
		}
		if retryResp.BlobSha == nil || firstResp.BlobSha == nil || *retryResp.BlobSha != *firstResp.BlobSha {
			t.Fatalf("podB duplicate blob_sha=%v, want %v", retryResp.BlobSha, firstResp.BlobSha)
		}
		if len(sharedCmds.All()) != 1 {
			t.Fatalf("cross-minute retry on podB dispatched duplicate command! total=%d", len(sharedCmds.All()))
		}

		// 3. Same check for inbound email across Pod A -> +7 minutes -> fresh Pod C.
		mailBody := []byte(`{"message_id":"<cross-pod-email-1@vendor.test>","from":"alerts@vendor.test","to":["atlas+acme@inbound.hugo.app"],"subject":"Cross Pod Mail","text":"body"}`)
		mailHeaders := map[string]string{
			"Content-Type":          "application/json",
			ingress.HeaderSignature: ingress.SignPayload(testInboundSecret, mailBody),
		}
		mailFirst := doReq(t, podA.Router, http.MethodPost, "/api/v1/inbound-email", mailBody, mailHeaders)
		if mailFirst.Code != http.StatusOK {
			t.Fatalf("podA email status=%d body=%s", mailFirst.Code, mailFirst.Body.String())
		}
		if len(sharedCmds.All()) != 2 {
			t.Fatalf("commands after podA email = %d, want 2", len(sharedCmds.All()))
		}

		clk.Advance(7 * time.Minute)
		podC := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, sec, sharedCmds)
		mailRetry := doReq(t, podC.Router, http.MethodPost, "/api/v1/inbound-email", mailBody, mailHeaders)
		if mailRetry.Code != http.StatusOK {
			t.Fatalf("podC cross-minute email retry status=%d body=%s", mailRetry.Code, mailRetry.Body.String())
		}
		var mailRetryResp gen.WebhookEndpoint
		_ = json.Unmarshal(mailRetry.Body.Bytes(), &mailRetryResp)
		if mailRetryResp.Duplicate == nil || !*mailRetryResp.Duplicate || mailRetryResp.Dispatched == nil || *mailRetryResp.Dispatched {
			t.Fatalf("podC email retry want duplicate=true dispatched=false, got %+v", mailRetryResp)
		}
		if len(sharedCmds.All()) != 2 {
			t.Fatalf("cross-minute email retry on podC dispatched duplicate command! total=%d", len(sharedCmds.All()))
		}
	})

	t.Run("concurrent_cross_minute_race_across_two_pods_dispatches_once", func(t *testing.T) {
		baseMin := time.Now().UTC().Truncate(time.Minute)
		tA := baseMin.Add(59 * time.Second)
		tB := baseMin.Add(61 * time.Second)
		db := openSeededCloudDB(t, tA)
		sharedCmds := &recordingCommands{}
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		sec := newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "shared-kms-key-race-test-0123456789",
		})

		podA := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, corefakes.NewFakeClock(tA), sec, sharedCmds)
		podB := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, corefakes.NewFakeClock(tB), sec, sharedCmds)

		rotRec := doReq(t, podA.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
		})
		if rotRec.Code != http.StatusOK {
			t.Fatalf("race rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		body := []byte(`{"event":"straddling-minute-race"}`)
		headers := map[string]string{
			"Content-Type":          "application/json",
			"Idempotency-Key":       "race-minute-boundary-1",
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		results := make([]gen.WebhookEndpoint, 2)
		codes := make([]int, 2)
		for i, pod := range []*app.App{podA, podB} {
			wg.Add(1)
			go func(idx int, p *app.App) {
				defer wg.Done()
				<-start
				rec := doReq(t, p.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
				codes[idx] = rec.Code
				_ = json.Unmarshal(rec.Body.Bytes(), &results[idx])
			}(i, pod)
		}
		close(start)
		wg.Wait()

		dispatchedCount := 0
		duplicateCount := 0
		for i := 0; i < 2; i++ {
			if codes[i] != http.StatusOK {
				t.Fatalf("pod %d status=%d, want 200", i, codes[i])
			}
			if results[i].Dispatched != nil && *results[i].Dispatched {
				dispatchedCount++
			}
			if results[i].Duplicate != nil && *results[i].Duplicate {
				duplicateCount++
			}
		}
		if dispatchedCount != 1 || duplicateCount != 1 {
			t.Fatalf("concurrent cross-minute race: dispatched=%d duplicate=%d, want 1 and 1", dispatchedCount, duplicateCount)
		}
		if len(sharedCmds.All()) != 1 {
			t.Fatalf("concurrent cross-minute race dispatched %d commands, want 1", len(sharedCmds.All()))
		}
	})

	t.Run("redis_set_nx_px_cross_pod_dedupe", func(t *testing.T) {
		redisAddr, redisState := startFakeRedisDedupeServer(t, "secret-redis-pw")
		fixedNow := time.Now().UTC().Truncate(time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		sharedCmds := &recordingCommands{}
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		sec := newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "shared-kms-key-redis-test-0123456789",
		})

		redisURL := "redis://:secret-redis-pw@" + redisAddr + "/0"
		podA := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local", RedisURL: redisURL}, clk, sec, sharedCmds)
		podB := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local", RedisURL: redisURL}, clk, sec, sharedCmds)

		rotRec := doReq(t, podA.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
		})
		if rotRec.Code != http.StatusOK {
			t.Fatalf("redis rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		body := []byte(`{"event":"redis-cross-pod"}`)
		headers := map[string]string{
			"Content-Type":          "application/json",
			"Idempotency-Key":       "redis-dedupe-key-1",
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		}

		firstRec := doReq(t, podA.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
		if firstRec.Code != http.StatusOK {
			t.Fatalf("podA status=%d body=%s", firstRec.Code, firstRec.Body.String())
		}
		var firstResp gen.WebhookEndpoint
		_ = json.Unmarshal(firstRec.Body.Bytes(), &firstResp)

		clk.Advance(10 * time.Minute)
		retryRec := doReq(t, podB.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
		if retryRec.Code != http.StatusOK {
			t.Fatalf("podB status=%d body=%s", retryRec.Code, retryRec.Body.String())
		}
		var retryResp gen.WebhookEndpoint
		_ = json.Unmarshal(retryRec.Body.Bytes(), &retryResp)
		if retryResp.Duplicate == nil || !*retryResp.Duplicate || retryResp.Dispatched == nil || *retryResp.Dispatched {
			t.Fatalf("podB Redis duplicate expected duplicate=true dispatched=false, got %+v", retryResp)
		}
		if retryResp.FireId == nil || firstResp.FireId == nil || *retryResp.FireId != *firstResp.FireId {
			t.Fatalf("podB Redis fire_id=%v, want %v", retryResp.FireId, firstResp.FireId)
		}
		if len(sharedCmds.All()) != 1 {
			t.Fatalf("commands = %d, want 1", len(sharedCmds.All()))
		}
		if redisState.SetNXCount() < 2 {
			t.Fatalf("expected Redis SET NX calls >= 2, got %d", redisState.SetNXCount())
		}
	})

	t.Run("provider_timestamp_header_produces_deterministic_fire_id_across_minutes", func(t *testing.T) {
		fx := setupIngressFixture(t)
		body := []byte(`{"event":"ts-header-determinism"}`)
		providerTS := fx.clock.Now().UTC().Format(time.RFC3339)

		rec1 := doReq(t, fx.router, http.MethodPost, "/api/v1/hooks/"+acmeWebhookEpID, body, map[string]string{
			"Content-Type":          "application/json",
			"Idempotency-Key":       "ts-det-1",
			ingress.HeaderTimestamp: providerTS,
			ingress.HeaderSignature: ingress.SignPayload(initialWebhookSec, body),
		})
		if rec1.Code != http.StatusOK {
			t.Fatalf("first status=%d body=%s", rec1.Code, rec1.Body.String())
		}
		var r1 gen.WebhookEndpoint
		_ = json.Unmarshal(rec1.Body.Bytes(), &r1)
		wantFireID := fire.FireID(acmeWebhookRoutine, acmeWebhookTrigID, fx.clock.Now().UTC(), "ts-det-1")
		if r1.FireId == nil || *r1.FireId != wantFireID {
			t.Fatalf("fire_id=%v, want %s", r1.FireId, wantFireID)
		}

		// Even on a brand-new handler with an empty dedupe cache 12 minutes later,
		// the same X-Hugo-Timestamp derives the exact same fire_id and ClaimFire
		// in routine_runs deduplicates it atomically!
		fx.clock.Advance(12 * time.Minute)
		freshDisp, err := cloud.NewDispatcher(cloud.DispatcherConfig{
			Runs: &testRunStore{repo: fx.rtnStore.Runs()},
			Leases: cloud.LeaseResolverFunc(func(callCtx context.Context, botID string) (cloud.LeaseHolder, error) {
				l, err := fx.devStore.BotLeases.Get(callCtx, botID)
				if err != nil {
					return cloud.LeaseHolder{}, cloud.ErrNoLeaseHolder
				}
				return cloud.LeaseHolder{
					BotID:     l.BotID,
					AccountID: l.AccountID,
					DeviceID:  l.DeviceID,
					Fence:     l.Fence,
					ExpiresAt: l.ExpiresAt,
					Reachable: true,
				}, nil
			}),
			Commands: fx.cmds,
			Bus:      fx.bus,
			Clock:    fx.clock,
		})
		if err != nil {
			t.Fatalf("fresh NewDispatcher: %v", err)
		}
		freshHandler, err := ingress.NewHandler(ingress.Config{
			Routines:       fx.rtnStore.Routines(),
			Triggers:       fx.rtnStore.Triggers(),
			Webhooks:       fx.rtnStore.Webhooks(),
			EndpointLookup: ingress.NewStoreEndpointLookup(fx.core.Accounts(), fx.rtnStore.Webhooks()),
			InboundEmails:  fx.rtnStore.InboundEmails(),
			MailVerifier:   ingress.NewHMACInboundMailVerifier(testInboundSecret),
			BotAddresses:   ingress.NewStoreBotAddressResolver(fx.core.Accounts(), fx.botStore.Bots()),
			Blobs:          fx.blobs,
			Dispatcher:     freshDisp,
			Sealer:         fx.sealer,
			Clock:          fx.clock,
		})
		if err != nil {
			t.Fatalf("fresh NewHandler: %v", err)
		}
		freshRec := httptest.NewRecorder()
		freshReq := httptest.NewRequest(http.MethodPost, "/api/v1/hooks/"+acmeWebhookEpID, bytes.NewReader(body))
		freshReq.Header.Set("Content-Type", "application/json")
		freshReq.Header.Set("Idempotency-Key", "ts-det-1")
		freshReq.Header.Set(ingress.HeaderTimestamp, providerTS)
		freshReq.Header.Set(ingress.HeaderSignature, ingress.SignPayload(initialWebhookSec, body))
		freshHandler.ReceiveWebhook(freshRec, freshReq, acmeWebhookEpID, gen.ReceiveWebhookParams{})
		if freshRec.Code != http.StatusOK {
			t.Fatalf("fresh handler retry status=%d body=%s", freshRec.Code, freshRec.Body.String())
		}
		var r2 gen.WebhookEndpoint
		_ = json.Unmarshal(freshRec.Body.Bytes(), &r2)
		if r2.Duplicate == nil || !*r2.Duplicate || r2.Dispatched == nil || *r2.Dispatched {
			t.Fatalf("expected ClaimFire duplicate=true dispatched=false, got %+v", r2)
		}
		if r2.FireId == nil || *r2.FireId != wantFireID {
			t.Fatalf("fresh retry fire_id=%v, want %s", r2.FireId, wantFireID)
		}
		if len(fx.cmds.All()) != 1 {
			t.Fatalf("commands=%d, want 1", len(fx.cmds.All()))
		}
	})

	t.Run("transient_dispatch_failure_releases_dedupe_claim_for_retry", func(t *testing.T) {
		t.Setenv("OTEL_SDK_DISABLED", "true")
		fixedNow := time.Now().UTC().Truncate(time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		failOnce := true
		var mu sync.Mutex
		var calls int
		flakyDispatcher := ingress.FireDispatcherFunc(func(ctx context.Context, req cloud.DispatchRequest) (cloud.DispatchResult, error) {
			mu.Lock()
			defer mu.Unlock()
			calls++
			if failOnce {
				failOnce = false
				return cloud.DispatchResult{}, errors.New("transient dispatch outage")
			}
			return cloud.DispatchResult{
				FireID:     fire.FireID(req.Routine.ID, req.Trigger.ID, req.ScheduledAt, req.EventID),
				Claimed:    true,
				Dispatched: true,
				Status:     fire.StatusDispatched,
			}, nil
		})
		sec := newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "shared-kms-key-release-test-0123456789",
		})
		memBlobs := corefakes.NewMemoryBlobs(clk)
		pod, err := app.New(context.Background(), app.Config{Role: app.RoleAPI, Env: "local"},
			app.WithClock(clk),
			app.WithSecrets(sec),
			app.WithTelemetryOptions(
				telemetry.WithLogWriter(io.Discard),
				telemetry.WithWarningWriter(io.Discard),
				telemetry.WithDisableRetry(),
				telemetry.WithExportTimeout(50*time.Millisecond),
			),
			app.WithRegistrations(
				func(a *app.App) {
					a.Blobs = memBlobs
					a.Repos.Register("core.store", db.core)
					a.Repos.Register("devices.store", db.devStore)
					a.Repos.Register("routines.dispatcher", flakyDispatcher)
				},
				enforcer.WireApp,
				ingress.WireApp,
			),
		)
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = pod.Close(context.Background()) })

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		rotRec := doReq(t, pod.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
		})
		if rotRec.Code != http.StatusOK {
			t.Fatalf("transient test rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		body := []byte(`{"event":"retry-after-transient-error"}`)
		headers := map[string]string{
			"Idempotency-Key":       "transient-key-1",
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		}

		// First attempt fails -> claim must be released.
		r1 := doReq(t, pod.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
		if r1.Code < 500 {
			t.Fatalf("first attempt status=%d, want 5xx", r1.Code)
		}
		// Retry succeeds cleanly!
		r2 := doReq(t, pod.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
		if r2.Code != http.StatusOK {
			t.Fatalf("retry after transient failure status=%d body=%s, want 200", r2.Code, r2.Body.String())
		}
		var resp2 gen.WebhookEndpoint
		_ = json.Unmarshal(r2.Body.Bytes(), &resp2)
		if resp2.Dispatched == nil || !*resp2.Dispatched || resp2.Duplicate == nil || *resp2.Duplicate {
			t.Fatalf("retry should succeed and dispatch, got %+v", resp2)
		}
	})
}

// TestBugbotR1_4_WebhookURLUsesBaseURLAndSanitizesHost verifies Finding 4:
// WireApp populates Config.BaseURL from a.Config.BaseURL (HUGO_BASE_URL,
// falling back to HUGO_PUBLIC_BASE_URL), and fallback Host/X-Forwarded-Proto
// resolution strictly validates hosts and accepts only the first valid http/https token.
func TestBugbotR1_4_WebhookURLUsesBaseURLAndSanitizesHost(t *testing.T) {
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("HUGO_BASE_URL", "")
	t.Setenv("HUGO_PUBLIC_BASE_URL", "")

	fixedNow := time.Now().UTC().Truncate(time.Second)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	t.Run("wireapp_prefers_config_base_url_and_ignores_spoofed_host", func(t *testing.T) {
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		sec := newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "kms-url-test-0123456789",
		})

		pod := bootWiredCloudPod(t, db, app.Config{
			Role:    app.RoleAPI,
			Env:     "local",
			BaseURL: "https://cloud.acme.example/",
		}, clk, sec, nil)

		cloudTok, err := dev.MintToken(dev.MintOptions{
			User:       "owner@acme.test",
			Account:    "acme",
			Env:        "local",
			Issuer:     "https://cloud.acme.example",
			SigningKey: testSigningKeyHex,
			TTL:        5 * time.Minute,
		})
		if err != nil {
			t.Fatalf("MintToken(cloud.acme.example): %v", err)
		}

		req := httptest.NewRequest(http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", bytes.NewReader([]byte(`{}`)))
		req.Host = "evil.attacker.test"
		req.Header.Set("X-Forwarded-Proto", "javascript")
		req.Header.Set("Authorization", "Bearer "+cloudTok)
		rec := httptest.NewRecorder()
		pod.Router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("rotate status=%d body=%s", rec.Code, rec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rec.Body.Bytes(), &ep)
		wantPrefix := "https://cloud.acme.example/api/v1/hooks/"
		if ep.Url == nil || !strings.HasPrefix(*ep.Url, wantPrefix) {
			t.Fatalf("webhook url=%v, want prefix %q (must ignore spoofed Host/proto)", ep.Url, wantPrefix)
		}
	})

	t.Run("wireapp_falls_back_to_hugo_public_base_url", func(t *testing.T) {
		t.Setenv("HUGO_BASE_URL", "")
		t.Setenv("HUGO_PUBLIC_BASE_URL", "https://hooks.acme.example")

		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		sec := newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "kms-url-fallback-0123456789",
		})

		pod := bootWiredCloudPod(t, db, app.Config{
			Role:    app.RoleAPI,
			Env:     "local",
			BaseURL: ingress.DefaultBaseURL,
		}, clk, sec, nil)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", bytes.NewReader([]byte(`{}`)))
		req.Host = "spoofed.local"
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		rec := httptest.NewRecorder()
		pod.Router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("rotate status=%d body=%s", rec.Code, rec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rec.Body.Bytes(), &ep)
		if ep.Url == nil || !strings.HasPrefix(*ep.Url, "https://hooks.acme.example/api/v1/hooks/") {
			t.Fatalf("webhook url=%v, want HUGO_PUBLIC_BASE_URL prefix", ep.Url)
		}
	})

	t.Run("fallback_host_and_forwarded_proto_sanitized_strictly", func(t *testing.T) {
		fx := setupIngressFixture(t)
		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		noBaseHandler, err := ingress.NewHandler(ingress.Config{
			Routines: fx.rtnStore.Routines(),
			Triggers: fx.rtnStore.Triggers(),
			Webhooks: fx.rtnStore.Webhooks(),
			Blobs:    fx.blobs,
			Dispatcher: ingress.FireDispatcherFunc(func(context.Context, cloud.DispatchRequest) (cloud.DispatchResult, error) {
				return cloud.DispatchResult{}, nil
			}),
			Sealer:  fx.sealer,
			BaseURL: "",
			Clock:   fx.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler(empty BaseURL): %v", err)
		}

		cases := []struct {
			name       string
			host       string
			proto      string
			wantPrefix string
		}{
			{
				name:       "valid_host_first_forwarded_proto_token",
				host:       "ingress.acme.test:8443",
				proto:      "https, http",
				wantPrefix: "https://ingress.acme.test:8443/api/v1/hooks/",
			},
			{
				name:       "spoofed_javascript_forwarded_proto_rejected",
				host:       "ingress.acme.test",
				proto:      "javascript, https",
				wantPrefix: "https://ingress.acme.test/api/v1/hooks/",
			},
			{
				name:       "spoofed_host_with_path_falls_back_to_default",
				host:       "evil.test/steal",
				proto:      "https",
				wantPrefix: ingress.DefaultBaseURL + "/api/v1/hooks/",
			},
			{
				name:       "spoofed_host_with_userinfo_falls_back_to_default",
				host:       "user@evil.test",
				proto:      "https",
				wantPrefix: ingress.DefaultBaseURL + "/api/v1/hooks/",
			},
			{
				name:       "spoofed_host_with_comma_falls_back_to_default",
				host:       "a.test,b.test",
				proto:      "https",
				wantPrefix: ingress.DefaultBaseURL + "/api/v1/hooks/",
			},
			{
				name:       "spoofed_host_with_bad_port_falls_back_to_default",
				host:       "evil.test:99999",
				proto:      "https",
				wantPrefix: ingress.DefaultBaseURL + "/api/v1/hooks/",
			},
			{
				name:       "loopback_defaults_to_http_when_proto_invalid",
				host:       "127.0.0.1:8080",
				proto:      "ftp",
				wantPrefix: "http://127.0.0.1:8080/api/v1/hooks/",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook", nil).WithContext(ctx)
				req.Host = tc.host
				if tc.proto != "" {
					req.Header.Set("X-Forwarded-Proto", tc.proto)
				}
				rec := httptest.NewRecorder()
				noBaseHandler.GetRoutineWebhook(rec, req, acmeWebhookRoutine)
				if rec.Code != http.StatusOK {
					t.Fatalf("GetRoutineWebhook status=%d body=%s", rec.Code, rec.Body.String())
				}
				var ep gen.WebhookEndpoint
				_ = json.Unmarshal(rec.Body.Bytes(), &ep)
				if ep.Url == nil || !strings.HasPrefix(*ep.Url, tc.wantPrefix) {
					t.Fatalf("url=%v, want prefix %q", ep.Url, tc.wantPrefix)
				}
			})
		}
	})
}

// TestBugbotR1_5_EmailTriggerMatchesFailsClosedAndStrictSender verifies Finding 5:
// emailTriggerMatches fails CLOSED on malformed trigger JSON specs, enforces
// strict mail.ParseAddress parsing, matches exact normalized email when a full
// address filter is configured, and matches exact domain only when a domain
// filter (@domain or bare domain) is configured.
func TestBugbotR1_5_EmailTriggerMatchesFailsClosedAndStrictSender(t *testing.T) {
	cases := []struct {
		name         string
		spec         string
		from         string
		subject      string
		wantDispatch bool
	}{
		{
			name:         "corrupt_json_spec_fails_closed",
			spec:         `{"from": broken_json`,
			from:         "alice@example.com",
			subject:      "Hello",
			wantDispatch: false,
		},
		{
			name:         "wrong_type_json_spec_fails_closed",
			spec:         `{"from": 12345}`,
			from:         "alice@example.com",
			subject:      "Hello",
			wantDispatch: false,
		},
		{
			name:         "exact_email_filter_matches_case_and_display_name",
			spec:         `{"from": "alice@example.com"}`,
			from:         "Alice Smith <ALICE@EXAMPLE.COM>",
			subject:      "Report",
			wantDispatch: true,
		},
		{
			name:         "exact_email_filter_rejects_other_local_part",
			spec:         `{"from": "alice@example.com"}`,
			from:         "bob@example.com",
			subject:      "Report",
			wantDispatch: false,
		},
		{
			name:         "exact_email_filter_rejects_malformed_from",
			spec:         `{"from": "alice@example.com"}`,
			from:         "not-an-email-address",
			subject:      "Report",
			wantDispatch: false,
		},
		{
			name:         "domain_filter_with_at_matches_exact_domain",
			spec:         `{"from": "@example.com"}`,
			from:         "Bob <bob@Example.COM>",
			subject:      "Alert",
			wantDispatch: true,
		},
		{
			name:         "domain_filter_without_at_matches_exact_domain",
			spec:         `{"from": "example.com"}`,
			from:         "carol@example.com",
			subject:      "Alert",
			wantDispatch: true,
		},
		{
			name:         "domain_filter_rejects_subdomain_suffix_spoof",
			spec:         `{"from": "@example.com"}`,
			from:         "carol@sub.example.com",
			subject:      "Alert",
			wantDispatch: false,
		},
		{
			name:         "domain_filter_rejects_superdomain_suffix_spoof",
			spec:         `{"from": "@example.com"}`,
			from:         "carol@notexample.com",
			subject:      "Alert",
			wantDispatch: false,
		},
		{
			name:         "domain_filter_rejects_unparseable_from_header",
			spec:         `{"from": "@example.com"}`,
			from:         "broken<bob@example.com>trailing",
			subject:      "Alert",
			wantDispatch: false,
		},
		{
			name:         "malformed_at_only_filter_fails_closed",
			spec:         `{"from": "@"}`,
			from:         "alice@example.com",
			subject:      "Alert",
			wantDispatch: false,
		},
		{
			name:         "malformed_empty_domain_filter_fails_closed",
			spec:         `{"from": "alice@"}`,
			from:         "alice@example.com",
			subject:      "Alert",
			wantDispatch: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := setupIngressFixture(t, func(o *fixtureOpts) {
				o.mailVerifier = ingress.NewHMACInboundMailVerifier(testInboundSecret)
			})
			ctx := ports.WithAccount(context.Background(), acmeAccountID)

			// Replace the email trigger spec directly via SQL so corrupt JSON rows
			// (which Put rejects on write) still test fail-closed read-time evaluation.
			sqlDB, err := fx.core.DB().DB()
			if err != nil {
				t.Fatalf("core.DB().DB(): %v", err)
			}
			if _, err := sqlDB.ExecContext(ctx, `UPDATE routine_triggers SET spec = ? WHERE id = ? AND account_id = ?`, tc.spec, acmeEmailTrigID, acmeAccountID); err != nil {
				t.Fatalf("update trigger spec: %v", err)
			}

			payload, _ := json.Marshal(map[string]any{
				"message_id": "<" + tc.name + "@sender.test>",
				"from":       tc.from,
				"to":         []string{"atlas+acme@inbound.hugo.app"},
				"subject":    tc.subject,
				"text":       "body",
			})
			rec := doReq(t, fx.router, http.MethodPost, "/api/v1/inbound-email", payload, map[string]string{
				"Content-Type":          "application/json",
				ingress.HeaderSignature: ingress.SignPayload(testInboundSecret, payload),
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("inbound email status=%d body=%s", rec.Code, rec.Body.String())
			}
			gotCmds := len(fx.cmds.All())
			if tc.wantDispatch && gotCmds != 1 {
				t.Fatalf("spec=%s from=%q: dispatched=%d, want 1", tc.spec, tc.from, gotCmds)
			}
			if !tc.wantDispatch && gotCmds != 0 {
				t.Fatalf("spec=%s from=%q: dispatched=%d, want 0 (must fail closed / reject sender)", tc.spec, tc.from, gotCmds)
			}
		})
	}
}

// TestBugbotR1_6_RotateIdempotencyKeyReuseAcrossRoutinesReturns409 verifies Finding 6:
// RotateRoutineWebhook does not rewrite Idempotency-Key with scopeIdempotencyKey, so
// replaying on the same routine replays 200 with the same secret while reusing the same
// Idempotency-Key across a different routine returns 409 idempotency_key_reuse.
func TestBugbotR1_6_RotateIdempotencyKeyReuseAcrossRoutinesReturns409(t *testing.T) {
	fx := setupIngressFixture(t)
	ctx := ports.WithAccount(context.Background(), acmeAccountID)

	const secondRoutineID = "01JRTN00000000000000000099"
	if err := fx.rtnStore.Routines().Put(ctx, storeroutines.Routine{
		ID:          secondRoutineID,
		AccountID:   acmeAccountID,
		BotID:       acmeBotAtlasID,
		Name:        "Second Routine",
		Instruction: "Second webhook handler",
		Enabled:     true,
		Retry:       "none",
		Version:     1,
	}); err != nil {
		t.Fatalf("seed second routine: %v", err)
	}

	ownerTok := mintToken(t, "owner@acme.test", "acme")
	const idemKey = "rotate-key-shared-001"
	headers := map[string]string{
		"Authorization":   "Bearer " + ownerTok,
		"Content-Type":    "application/json",
		"Idempotency-Key": idemKey,
	}

	// 1. First rotation on Routine A succeeds (200).
	recA1 := doReq(t, fx.router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), headers)
	if recA1.Code != http.StatusOK {
		t.Fatalf("routine A first rotate status=%d body=%s, want 200", recA1.Code, recA1.Body.String())
	}
	var respA1 gen.WebhookEndpoint
	_ = json.Unmarshal(recA1.Body.Bytes(), &respA1)
	if respA1.Secret == nil || *respA1.Secret == "" {
		t.Fatalf("routine A rotate missing secret")
	}

	// 2. Exact replay on Routine A with same Idempotency-Key returns identical 200 + secret.
	recA2 := doReq(t, fx.router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), headers)
	if recA2.Code != http.StatusOK {
		t.Fatalf("routine A replay status=%d body=%s, want 200", recA2.Code, recA2.Body.String())
	}
	var respA2 gen.WebhookEndpoint
	_ = json.Unmarshal(recA2.Body.Bytes(), &respA2)
	if respA2.Secret == nil || *respA2.Secret != *respA1.Secret {
		t.Fatalf("routine A replay returned different secret")
	}

	// 3. Reusing the SAME Idempotency-Key on Routine B must return 409 idempotency_key_reuse!
	recB := doReq(t, fx.router, http.MethodPost, "/api/v1/routines/"+secondRoutineID+"/webhook:rotate", []byte(`{}`), headers)
	if recB.Code != http.StatusConflict {
		t.Fatalf("routine B reuse status=%d body=%s, want 409 Conflict", recB.Code, recB.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(recB.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 409 problem: %v (body=%s)", err, recB.Body.String())
	}
	if prob.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("409 problem code=%q, want %q", prob.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// Verify Routine B did NOT get provisioned a webhook endpoint.
	if _, err := fx.rtnStore.Webhooks().GetByRoutine(ctx, secondRoutineID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("routine B webhook should not exist after 409 reuse, err=%v", err)
	}

	// 4. Another tenant (Globex) using the same Idempotency-Key is isolated and succeeds.
	const globexBotID = "01J9B0TG10BEX0000000000001"
	const globexRoutineID = "01J9RTNG10BEX0000000000001"
	globexCtx := ports.WithAccount(context.Background(), globexAccountID)
	if err := fx.botStore.Bots().Put(globexCtx, storebots.Bot{
		ID: globexBotID, AccountID: globexAccountID, Name: "GlobexBot", Instructions: "Globex bot",
		Models: storebots.JSON(`{}`), Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fx.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}
	if err := fx.rtnStore.Routines().Put(globexCtx, storeroutines.Routine{
		ID: globexRoutineID, AccountID: globexAccountID, BotID: globexBotID, Name: "Globex Webhook",
		Instruction: "Handle globex webhook", Enabled: true, Retry: "none", Version: 1,
	}); err != nil {
		t.Fatalf("seed globex routine: %v", err)
	}
	globexReq := httptest.NewRequest(http.MethodPost, "/api/v1/routines/"+globexRoutineID+"/webhook:rotate", bytes.NewReader([]byte(`{}`))).WithContext(globexCtx)
	globexReq.Header.Set("Content-Type", "application/json")
	globexReq.Header.Set("Idempotency-Key", idemKey)
	globexRec := httptest.NewRecorder()
	fx.handler.RotateRoutineWebhook(globexRec, globexReq, globexRoutineID, gen.RotateRoutineWebhookParams{})
	if globexRec.Code != http.StatusOK {
		t.Fatalf("globex tenant rotate with same key status=%d body=%s, want 200", globexRec.Code, globexRec.Body.String())
	}
}

// --- Minimal in-process fake Redis RESP server for Testing Finding 3 ---

type fakeRedisState struct {
	mu         sync.Mutex
	kv         map[string]string
	setNXCount int
}

func (f *fakeRedisState) SetNXCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.setNXCount
}

func startFakeRedisDedupeServer(t *testing.T, requirePassword string) (string, *fakeRedisState) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake redis: %v", err)
	}
	state := &fakeRedisState{kv: make(map[string]string)}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFakeRedisConn(conn, requirePassword, state)
		}
	}()
	return ln.Addr().String(), state
}

func serveFakeRedisConn(conn net.Conn, requirePassword string, state *fakeRedisState) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	authed := requirePassword == ""

	for {
		args, err := readFakeRESPCommand(r)
		if err != nil {
			return
		}
		if len(args) == 0 {
			continue
		}
		cmd := strings.ToUpper(args[0])
		switch cmd {
		case "AUTH":
			pass := ""
			if len(args) == 2 {
				pass = args[1]
			} else if len(args) >= 3 {
				pass = args[2]
			}
			if pass == requirePassword {
				authed = true
				_, _ = w.WriteString("+OK\r\n")
			} else {
				_, _ = w.WriteString("-ERR invalid password\r\n")
			}
		case "PING":
			if !authed {
				_, _ = w.WriteString("-NOAUTH Authentication required.\r\n")
			} else {
				_, _ = w.WriteString("+PONG\r\n")
			}
		case "SELECT":
			_, _ = w.WriteString("+OK\r\n")
		case "SET":
			if !authed || len(args) < 3 {
				_, _ = w.WriteString("-ERR syntax\r\n")
				break
			}
			key, val := args[1], args[2]
			nx := false
			for _, flag := range args[3:] {
				if strings.EqualFold(flag, "NX") {
					nx = true
				}
			}
			state.mu.Lock()
			if nx {
				state.setNXCount++
				if _, exists := state.kv[key]; exists {
					state.mu.Unlock()
					_, _ = w.WriteString("$-1\r\n")
					break
				}
			}
			state.kv[key] = val
			state.mu.Unlock()
			_, _ = w.WriteString("+OK\r\n")
		case "GET":
			if !authed || len(args) < 2 {
				_, _ = w.WriteString("-ERR syntax\r\n")
				break
			}
			state.mu.Lock()
			val, ok := state.kv[args[1]]
			state.mu.Unlock()
			if !ok {
				_, _ = w.WriteString("$-1\r\n")
			} else {
				_, _ = fmt.Fprintf(w, "$%d\r\n%s\r\n", len(val), val)
			}
		case "DEL":
			if !authed || len(args) < 2 {
				_, _ = w.WriteString("-ERR syntax\r\n")
				break
			}
			deleted := 0
			state.mu.Lock()
			for _, k := range args[1:] {
				if _, ok := state.kv[k]; ok {
					delete(state.kv, k)
					deleted++
				}
			}
			state.mu.Unlock()
			_, _ = fmt.Fprintf(w, ":%d\r\n", deleted)
		default:
			_, _ = w.WriteString("-ERR unknown command\r\n")
		}
		if err := w.Flush(); err != nil {
			return
		}
	}
}

func readFakeRESPCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return nil, errors.New("expected RESP array")
	}
	count, err := strconv.Atoi(line[1:])
	if err != nil || count < 0 {
		return nil, errors.New("invalid RESP array count")
	}
	args := make([]string, 0, count)
	for i := 0; i < count; i++ {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimRight(hdr, "\r\n")
		if !strings.HasPrefix(hdr, "$") {
			return nil, errors.New("expected bulk string")
		}
		n, err := strconv.Atoi(hdr[1:])
		if err != nil || n < 0 {
			return nil, errors.New("invalid bulk length")
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:n]))
	}
	return args, nil
}
