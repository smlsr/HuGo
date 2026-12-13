package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	browserrouter "github.com/hugo-ai/hugo/internal/browser/router"
	conversationsapi "github.com/hugo-ai/hugo/internal/cloud/api/conversations"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	"github.com/hugo-ai/hugo/internal/vault"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func TestWireCloudPolicy_ZeroStartupWarningsAcrossRoles(t *testing.T) {
	ctx := context.Background()
	clk := wireTestClock{now: time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)}

	const kmsKeyRef = "projects/hugo-517401/locations/us-central1/keyRings/hugo-dev-keyring/cryptoKeys/data"

	for _, role := range []app.Role{app.RoleAPI, app.RoleHub, app.RoleScheduler, app.RoleWorker} {
		t.Run(string(role), func(t *testing.T) {
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

			sec := corefakes.NewMemorySecrets()
			if err := sec.Put(ctx, vault.DefaultKMSKeySecretRef, kmsKeyRef); err != nil {
				t.Fatalf("seed KMS_KEY_DATA: %v", err)
			}

			a, err := app.New(ctx, app.Config{
				Role: role,
				Env:  "dev",
			},
				app.WithClock(clk),
				app.WithSecrets(sec),
				app.WithRegistrations(func(a *app.App) {
					a.Logger = logger
					if role.UsesPostgres() {
						coreSt := openWireTestCoreStore(t)
						a.Repos.Register("core.store", coreSt)
						capSt, err := capabilities.NewFromGORM(coreSt.DB(), capabilities.DialectSQLite)
						if err != nil {
							t.Fatalf("capabilities.NewFromGORM: %v", err)
						}
						a.Repos.Register(capabilities.RepoNameCredentials, capSt.Credentials())
					}
					wireCloudPolicy(a)
					vault.WireCloud(a)
					browserrouter.WireCloud(a)
					if role != app.RoleAPI {
						conversationsapi.WireApp(a)
					}
				}),
			)
			if err != nil {
				t.Fatalf("app.New(%s): %v", role, err)
			}
			t.Cleanup(func() { _ = a.Close(ctx) })

			if a.Policy == nil {
				t.Fatalf("role %s: expected wireCloudPolicy to set a.Policy", role)
			}
			if role == app.RoleAPI || role == app.RoleWorker {
				if browserrouter.ForCloudApp(a) == nil {
					t.Fatalf("role %s: expected browserrouter.WireCloud to register router cleanly", role)
				}
			} else if browserrouter.ForCloudApp(a) != nil {
				t.Fatalf("role %s: expected browserrouter.WireCloud to skip non-browser role", role)
			}
			if role.UsesPostgres() {
				if _, ok := a.Repos.Lookup("approvals.audit_chain"); !ok {
					t.Fatalf("role %s: expected approvals.audit_chain registered", role)
				}
				if _, ok := a.Repos.Lookup("policy.audit_recorder"); !ok {
					t.Fatalf("role %s: expected policy.audit_recorder registered", role)
				}
				if role == app.RoleAPI || role == app.RoleWorker {
					if _, ok := a.Repos.Lookup(vault.CloudRepoKeyCredentialVault); !ok {
						t.Fatalf("role %s: expected vault.WireCloud to register credential_vault cleanly", role)
					}
				} else if _, ok := a.Repos.Lookup(vault.CloudRepoKeyCredentialVault); ok {
					t.Fatalf("role %s: expected vault.WireCloud to skip non-vault role", role)
				}
			}

			for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				var rec map[string]any
				if err := json.Unmarshal([]byte(line), &rec); err != nil {
					continue
				}
				lvl, _ := rec["level"].(string)
				if strings.EqualFold(lvl, "WARN") || strings.EqualFold(lvl, "ERROR") {
					t.Fatalf("role %s: unexpected %s log at startup: %s", role, lvl, line)
				}
			}
		})
	}
}
