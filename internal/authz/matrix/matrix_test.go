package matrix

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	casbinconfig "github.com/hugo-ai/hugo/config/casbin"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

// TestAC2_ExtraPolicyRowWithoutMatrixCellFailsNamingRow covers AC-2:
// Given a `p` row is added to policy.csv without a matrix cell, when the test
// runs, then it fails naming the offending row and its line number.
func TestAC2_ExtraPolicyRowWithoutMatrixCellFailsNamingRow(t *testing.T) {
	basePolicy := strings.TrimRight(casbinconfig.PolicyCSV, "\n") + "\n"
	nextLine := strings.Count(basePolicy, "\n") + 1

	cases := []struct {
		name      string
		extraRow  string
		wantSub   []string
		wantIsErr error
	}{
		{
			name:      "unmapped_object_action",
			extraRow:  "p, role:member, *, orphan_resource, write, allow",
			wantSub:   []string{"orphan_resource", "p, role:member, *, orphan_resource, write, allow", "no matching matrix cell"},
			wantIsErr: ErrPolicyDrift,
		},
		{
			name:      "disallowed_role_for_existing_pair",
			extraRow:  "p, role:viewer, *, bot, admin, allow",
			wantSub:   []string{"p, role:viewer, *, bot, admin, allow", "is deny"},
			wantIsErr: ErrPolicyDrift,
		},
		{
			name:      "explicit_deny_row_not_in_matrix",
			extraRow:  "p, role:viewer, *, bot, admin, deny",
			wantSub:   []string{"p, role:viewer, *, bot, admin, deny", "effect allow"},
			wantIsErr: ErrPolicyDrift,
		},
		{
			name:      "tenant_scoped_domain_in_global_policy",
			extraRow:  "p, role:owner, acct:acme, bot, admin, allow",
			wantSub:   []string{"p, role:owner, acct:acme, bot, admin, allow", "domain *"},
			wantIsErr: ErrPolicyDrift,
		},
		{
			name:      "wildcard_keymatch2_row_without_matrix_cell",
			extraRow:  "p, role:member, *, bot/*, admin, allow",
			wantSub:   []string{"p, role:member, *, bot/*, admin, allow", "no matching matrix cell"},
			wantIsErr: ErrPolicyDrift,
		},
		{
			name:      "unknown_role_row",
			extraRow:  "p, role:superadmin, *, orphan_resource, admin, allow",
			wantSub:   []string{"p, role:superadmin, *, orphan_resource, admin, allow", "superadmin"},
			wantIsErr: authzload.ErrUnknownRole,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			mutated := basePolicy + tc.extraRow + "\n"
			err := VerifyPolicyCoverage(mutated, generatedMatrixCells)
			if err == nil {
				t.Fatalf("expected failure when extra row %q is added to policy.csv, got nil", tc.extraRow)
			}
			if !errors.Is(err, ErrPolicyDrift) {
				t.Fatalf("expected ErrPolicyDrift, got %v", err)
			}
			if !errors.Is(err, tc.wantIsErr) {
				t.Fatalf("expected error wrapping %v, got %v", tc.wantIsErr, err)
			}
			msg := err.Error()
			wantLine := "line " + strconv.Itoa(nextLine)
			if !strings.Contains(msg, wantLine) {
				t.Errorf("error %q did not name offending %s", msg, wantLine)
			}
			for _, sub := range tc.wantSub {
				if !strings.Contains(msg, sub) {
					t.Errorf("error %q did not include %q", msg, sub)
				}
			}
		})
	}

	t.Run("disallowed_role_also_fails_evaluator_cell_assertion", func(t *testing.T) {
		mutated := basePolicy + "p, role:viewer, *, bot, admin, allow\n"
		ev, err := NewSeededRoleEvaluator(casbinconfig.ModelConf, mutated)
		if err != nil {
			t.Fatalf("NewSeededRoleEvaluator: %v", err)
		}
		if !ev.Enforce("user:viewer", "acct:acme", "bot", "admin") {
			t.Fatal("expected mutated policy to grant viewer bot:admin so cell assertion catches drift")
		}
	})

	t.Run("missing_allow_row_from_policy_csv_is_detected", func(t *testing.T) {
		target := "p, role:owner, *, scim, admin, allow\n"
		if !strings.Contains(basePolicy, target) {
			t.Fatalf("baseline policy.csv missing expected row %q", target)
		}
		trimmed := strings.Replace(basePolicy, target, "", 1)
		err := VerifyPolicyCoverage(trimmed, generatedMatrixCells)
		if !errors.Is(err, ErrPolicyDrift) {
			t.Fatalf("expected ErrPolicyDrift for missing allow row, got %v", err)
		}
		if !strings.Contains(err.Error(), "scim, admin, allow") {
			t.Fatalf("expected error to name missing scim:admin row, got %q", err.Error())
		}
	})
}

// TestAC3_CleanCheckoutGenerateAndContracts covers AC-3:
// Verifies that `go generate ./internal/authz/matrix/...` deterministically
// reproduces the committed matrix_gen_test.go from docs/spec/AUTH-TENANCY.md,
// validates Casbin model semantics (keyMatch2, deny-overrides, transitive g),
// checks spec parser rejection of malformed/conflicting tables, and verifies
// structured auth.auth_matrix_test logging.
func TestAC3_CleanCheckoutGenerateAndContracts(t *testing.T) {
	root := repoRoot(t)
	specPath := filepath.Join(root, "docs", "spec", "AUTH-TENANCY.md")
	genTestPath := filepath.Join(root, "internal", "authz", "matrix", "matrix_gen_test.go")

	t.Run("generated_file_matches_spec_deterministically", func(t *testing.T) {
		m, err := ParseSpecFile(specPath)
		if err != nil {
			t.Fatalf("ParseSpecFile: %v", err)
		}
		wantSrc, err := GenerateTestSource(m)
		if err != nil {
			t.Fatalf("GenerateTestSource: %v", err)
		}
		gotSrc, err := os.ReadFile(genTestPath)
		if err != nil {
			t.Fatalf("read %s: %v", genTestPath, err)
		}
		if !bytes.Equal(gotSrc, wantSrc) {
			t.Fatal("matrix_gen_test.go is out of sync with docs/spec/AUTH-TENANCY.md; run `go generate ./internal/authz/matrix/...`")
		}
		if len(m.Roles) != 6 || len(m.Pairs) != 104 || len(m.Cells) != 624 {
			t.Fatalf("unexpected matrix dimensions: roles=%d pairs=%d cells=%d, want 6/104/624",
				len(m.Roles), len(m.Pairs), len(m.Cells))
		}
	})

	t.Run("go_generate_cli_reproduces_matrix_gen_test_go", func(t *testing.T) {
		tmpOut := filepath.Join(t.TempDir(), "matrix_gen_test.go")
		cmd := exec.CommandContext(context.Background(), "go", "run", "gen.go", "-spec", specPath, "-out", tmpOut)
		cmd.Dir = filepath.Join(root, "internal", "authz", "matrix")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go run gen.go failed: %v\n%s", err, string(out))
		}
		generated, err := os.ReadFile(tmpOut)
		if err != nil {
			t.Fatalf("read generated file: %v", err)
		}
		committed, err := os.ReadFile(genTestPath)
		if err != nil {
			t.Fatalf("read committed file: %v", err)
		}
		if !bytes.Equal(generated, committed) {
			t.Fatal("gen.go CLI output differs from committed matrix_gen_test.go")
		}

		// Also verify NewEvaluatorFromFiles + PolicyRows against real on-disk assets.
		ev, err := NewEvaluatorFromFiles(
			filepath.Join(root, "config", "casbin", "model.conf"),
			filepath.Join(root, "config", "casbin", "policy.csv"),
		)
		if err != nil {
			t.Fatalf("NewEvaluatorFromFiles: %v", err)
		}
		if got := len(ev.PolicyRows()); got != 300 {
			t.Fatalf("PolicyRows len = %d, want 300", got)
		}
	})

	t.Run("casbin_model_semantics_keymatch2_deny_override_and_transitive_g", func(t *testing.T) {
		customPolicy := strings.Join([]string{
			"p, role:member, *, bot/:id, read, allow",
			"p, role:member, acct:acme, bot/locked, read, deny",
			"p, role:admin, *, workspace/*, write, allow",
		}, "\n") + "\n"

		ev, err := NewEvaluator(casbinconfig.ModelConf, customPolicy)
		if err != nil {
			t.Fatalf("NewEvaluator: %v", err)
		}
		// Transitive role hierarchy with a cycle to verify termination.
		ev.AddGrouping("user:alice", "group:eng", "acct:acme")
		ev.AddGrouping("group:eng", "group:cycle", "acct:acme")
		ev.AddGrouping("group:cycle", "group:eng", "acct:acme")
		ev.AddGrouping("group:eng", "role:member", "acct:acme")
		ev.AddGrouping("user:bob", "role:admin", "acct:acme")

		if !ev.Enforce("user:alice", "acct:acme", "bot/atlas", "read") {
			t.Error("expected transitive g + keyMatch2 bot/:id to allow bot/atlas")
		}
		if ev.Enforce("user:alice", "acct:acme", "bot/atlas/sub", "read") {
			t.Error("expected keyMatch2 bot/:id not to match nested path bot/atlas/sub")
		}
		if ev.Enforce("user:alice", "acct:acme", "bot/locked", "read") {
			t.Error("expected explicit deny row to override allow row")
		}
		if ev.Enforce("user:alice", "acct:globex", "bot/atlas", "read") {
			t.Error("expected domain isolation to deny user:alice in acct:globex")
		}
		if !ev.Enforce("user:bob", "acct:acme", "workspace/a/b/c", "write") {
			t.Error("expected keyMatch2 workspace/* to match nested path")
		}
		if ev.Enforce("user:bob", "acct:acme", "workspace", "write") {
			t.Error("expected keyMatch2 workspace/* not to match bare workspace without slash")
		}

		if _, err := NewEvaluator("[request_definition]\nr = sub, obj, act\n", customPolicy); !errors.Is(err, authzload.ErrInvalidModel) {
			t.Fatalf("expected ErrInvalidModel for invalid model.conf, got %v", err)
		}
	})

	t.Run("parser_rejects_malformed_and_conflicting_specs", func(t *testing.T) {
		badSpecs := []struct {
			name    string
			md      string
			wantErr error
		}{
			{
				name:    "no_tables",
				md:      "# AUTH-TENANCY\nNo matrix here.\n",
				wantErr: ErrInvalidSpec,
			},
			{
				name: "missing_role_column",
				md: strings.Join([]string{
					"| obj | act | owner | admin | member | viewer | approver |",
					"| --- | --- | --- | --- | --- | --- | --- |",
					"| `bot` | `read` | allow | allow | allow | allow | allow |",
				}, "\n"),
				wantErr: ErrInvalidSpec,
			},
			{
				name: "duplicate_role_column",
				md: strings.Join([]string{
					"| obj | act | owner | admin | member | viewer | approver | operator | platform_operator |",
					"| --- | --- | --- | --- | --- | --- | --- | --- | --- |",
					"| `bot` | `read` | allow | allow | allow | allow | allow | deny | deny |",
				}, "\n"),
				wantErr: ErrInvalidSpec,
			},
			{
				name: "invalid_cell_value",
				md: strings.Join([]string{
					"| obj | act | owner | admin | member | viewer | approver | operator |",
					"| --- | --- | --- | --- | --- | --- | --- | --- |",
					"| `bot` | `read` | maybe | allow | allow | allow | allow | deny |",
				}, "\n"),
				wantErr: ErrInvalidSpec,
			},
			{
				name: "conflicting_duplicate_rows",
				md: strings.Join([]string{
					"| obj | act | owner | admin | member | viewer | approver | operator |",
					"| --- | --- | --- | --- | --- | --- | --- | --- |",
					"| `bot` | `read` | allow | allow | allow | allow | allow | deny |",
					"| `bot` | `read` | allow | allow | allow | deny | allow | deny |",
				}, "\n"),
				wantErr: ErrConflictingCell,
			},
		}

		for _, tc := range badSpecs {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				if _, err := ParseSpec(strings.NewReader(tc.md)); !errors.Is(err, tc.wantErr) {
					t.Fatalf("ParseSpec(%s): got err=%v, want %v", tc.name, err, tc.wantErr)
				}
			})
		}
	})

	t.Run("structured_logging_auth_matrix_test", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
		LogOutcome(context.Background(), logger, slog.LevelInfo, "passed", 624, 104, 6)

		var rec map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
			t.Fatalf("unmarshal structured log: %v (raw=%q)", err, buf.String())
		}
		if rec["msg"] != "auth.auth_matrix_test" {
			t.Fatalf("unexpected msg %v, want auth.auth_matrix_test", rec["msg"])
		}
		for _, field := range []string{"account_id", "bot_id", "run_id", "outcome", "cells", "pairs", "roles"} {
			if _, ok := rec[field]; !ok {
				t.Errorf("auth.auth_matrix_test log missing field %q", field)
			}
		}
	})
}
