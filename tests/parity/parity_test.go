// Host-to-companion parity verification suite for Ticket: RUN-PARITY.
package parity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/loop"
)

func waitForRunTerminal(t *testing.T, ctx context.Context, label string, ep EntryPoint, runID string) {
	t.Helper()
	if strings.TrimSpace(runID) == "" {
		t.Fatalf("%s waitForRunTerminal called with empty run_id", label)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := ep.Do(ctx, "GET", "/api/v1/runs/"+runID, nil, nil)
		if err != nil {
			t.Fatalf("%s poll getRun(%s) failed: %v", label, runID, err)
		}
		if resp.Status == 200 {
			if st, ok := ExtractJSONField(resp.Body, "status"); ok && loop.RunStatus(st).IsTerminal() {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s run %s did not reach a terminal status before deadline (last status=%d body=%s)", label, runID, resp.Status, string(resp.Raw))
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s context cancelled waiting for run %s: %v", label, runID, ctx.Err())
		case <-time.After(15 * time.Millisecond):
		}
	}
}

// normalizeDistinctApprovalCards aligns card-specific descriptive fields
// (kind, summary, detail) when live-stack mode answers two distinct seeded open
// approval cards (APR001 on local hugod vs APR002 through hugo-cloud) so both
// endpoints prove live 200 answered parity without colliding on one shared card.
// Top-level keys, status ("answered"), answer ("allow_once"), and volatile
// ID/timestamp structure are still strictly compared.
func normalizeDistinctApprovalCards(resp ParityResponse) ParityResponse {
	m, ok := resp.Body.(map[string]any)
	if !ok {
		return resp
	}
	cp := make(map[string]any, len(m))
	for k, v := range m {
		switch k {
		case "kind", "summary", "detail":
			cp[k] = "<APPROVAL_FIXTURE_FIELD>"
		default:
			cp[k] = v
		}
	}
	resp.Body = cp
	return resp
}

// TestRunParity_AC1_AllDomainsMatchLocalAndCloud verifies RUN-PARITY AC-1:
// every case in cases.yaml returns the same HTTP status and equivalent body
// (modulo volatile IDs and timestamps) from both hugod's local API and
// hugo-cloud through the tunnel across bots, conversations, messages, runs,
// approvals, routines, skills, and memory.
func TestRunParity_AC1_AllDomainsMatchLocalAndCloud(t *testing.T) {
	cases, err := LoadCases("cases.yaml")
	if err != nil {
		t.Fatalf("LoadCases: %v", err)
	}

	localEP, cloudEP := NewParityPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for _, tc := range cases {
		tc := tc
		t.Run(tc.ID+"_"+tc.OperationID, func(t *testing.T) {
			localPath := substituteVars(tc.Path, localEP.Vars())
			cloudPath := substituteVars(tc.Path, cloudEP.Vars())

			localBody, err := marshalCaseBody(tc.Body, localEP.Vars())
			if err != nil {
				t.Fatalf("marshal local body: %v", err)
			}
			cloudBody, err := marshalCaseBody(tc.Body, cloudEP.Vars())
			if err != nil {
				t.Fatalf("marshal cloud body: %v", err)
			}

			localResp, err := localEP.Do(ctx, tc.Method, localPath, tc.Headers, localBody)
			if err != nil {
				t.Fatalf("local %s %s failed: %v", tc.Method, localPath, err)
			}
			cloudResp, err := cloudEP.Do(ctx, tc.Method, cloudPath, tc.Headers, cloudBody)
			if err != nil {
				t.Fatalf("cloud %s %s failed: %v", tc.Method, cloudPath, err)
			}

			if tc.ExpectedStatus > 0 && localResp.Status != tc.ExpectedStatus {
				t.Fatalf("operation %s local status=%d want=%d raw=%s",
					tc.OperationID, localResp.Status, tc.ExpectedStatus, string(localResp.Raw))
			}

			cmpLocal, cmpCloud := localResp, cloudResp
			if tc.OperationID == "answerApproval" &&
				localEP.Vars()["answer_approval_id"] != cloudEP.Vars()["answer_approval_id"] {
				cmpLocal = normalizeDistinctApprovalCards(localResp)
				cmpCloud = normalizeDistinctApprovalCards(cloudResp)
			}

			if err := CompareResponses(tc.OperationID, cmpLocal, cmpCloud); err != nil {
				t.Fatalf("parity drift for %s (%s %s): %v\nlocal=%s\ncloud=%s",
					tc.OperationID, tc.Method, tc.Path, err, string(localResp.Raw), string(cloudResp.Raw))
			}

			for varName, expr := range tc.Capture {
				var lv, cv string
				var lok, cok bool
				if hdr, ok := strings.CutPrefix(expr, "header:"); ok {
					key := strings.ToLower(strings.TrimSpace(hdr))
					lv, lok = localResp.Headers[key]
					cv, cok = cloudResp.Headers[key]
				} else {
					lv, lok = ExtractJSONField(localResp.Body, expr)
					cv, cok = ExtractJSONField(cloudResp.Body, expr)
				}
				if !lok || lv == "" {
					t.Fatalf("operation %s failed to capture local %s at %q from %s (headers=%v)",
						tc.OperationID, varName, expr, string(localResp.Raw), localResp.Headers)
				}
				if !cok || cv == "" {
					t.Fatalf("operation %s failed to capture cloud %s at %q from %s (headers=%v)",
						tc.OperationID, varName, expr, string(cloudResp.Raw), cloudResp.Headers)
				}
				localEP.Vars()[varName] = lv
				cloudEP.Vars()[varName] = cv
			}

			// Wait for async message runs to reach a terminal status on both
			// endpoints before the subsequent listMessages check runs.
			if tc.OperationID == "sendMessage" {
				waitForRunTerminal(t, ctx, "local", localEP, localEP.Vars()["run_id"])
				waitForRunTerminal(t, ctx, "cloud", cloudEP, cloudEP.Vars()["run_id"])
			}
		})
	}
}

// TestRunParity_AC2_MissingCloudFieldReportsOperationAndField verifies RUN-PARITY AC-2:
// when a field is present locally and absent through the cloud (top-level, nested,
// or inside an array), comparison fails naming both the operationId and field path.
func TestRunParity_AC2_MissingCloudFieldReportsOperationAndField(t *testing.T) {
	tests := []struct {
		name      string
		opID      string
		localJSON string
		cloudJSON string
		wantField string
	}{
		{
			name:      "top-level field missing in cloud",
			opID:      "getBot",
			localJSON: `{"id":"01J0SEED0000000000000B0T01","name":"atlas","approval_mode":"ask","memory_on":true}`,
			cloudJSON: `{"id":"01J0SEED0000000000000B0T99","name":"atlas","approval_mode":"ask"}`,
			wantField: "memory_on",
		},
		{
			name:      "nested field missing in cloud",
			opID:      "getRoutine",
			localJSON: `{"id":"01J0SEED000000000000RTN001","name":"Brief","workflow":{"mode":"single","retry":"safe"}}`,
			cloudJSON: `{"id":"01J0SEED000000000000RTN099","name":"Brief","workflow":{"mode":"single"}}`,
			wantField: "workflow.retry",
		},
		{
			name:      "array item field missing in cloud",
			opID:      "listSkills",
			localJSON: `{"items":[{"id":"01J0SEED000000000000SK0001","name":"triage","enabled":true}]}`,
			cloudJSON: `{"items":[{"id":"01J0SEED000000000000SK0099","name":"triage"}]}`,
			wantField: "items[0].enabled",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			lBody, err := DecodeJSONBody([]byte(tc.localJSON))
			if err != nil {
				t.Fatalf("decode local: %v", err)
			}
			cBody, err := DecodeJSONBody([]byte(tc.cloudJSON))
			if err != nil {
				t.Fatalf("decode cloud: %v", err)
			}
			cmpErr := CompareResponses(tc.opID,
				ParityResponse{Status: 200, Body: lBody},
				ParityResponse{Status: 200, Body: cBody},
			)
			if cmpErr == nil {
				t.Fatalf("expected parity failure for missing cloud field %q on %s", tc.wantField, tc.opID)
			}
			var ce *ComparisonError
			if !errors.As(cmpErr, &ce) {
				t.Fatalf("expected *ComparisonError, got %T: %v", cmpErr, cmpErr)
			}
			msg := ce.Error()
			if !strings.Contains(msg, tc.opID) {
				t.Fatalf("error %q must name operationId %q", msg, tc.opID)
			}
			if !strings.Contains(msg, tc.wantField) {
				t.Fatalf("error %q must name missing field %q", msg, tc.wantField)
			}
			found := false
			for _, d := range ce.Diffs {
				if d.OperationID == tc.opID && d.Field == tc.wantField && d.Kind == "missing_in_cloud" {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected FieldDiff(op=%s, field=%s, kind=missing_in_cloud), got %+v", tc.opID, tc.wantField, ce.Diffs)
			}
		})
	}
}

// TestRunParity_AC3_VerifyParityCasesCatalogAndFacet verifies RUN-PARITY AC-3:
// cases.yaml covers all 8 required domains (bots, conversations, messages, runs,
// approvals, routines, skills, memory) and maps cleanly to the test-plan parity facet.
func TestRunParity_AC3_VerifyParityCasesCatalogAndFacet(t *testing.T) {
	cases, err := LoadCases("cases.yaml")
	if err != nil {
		t.Fatalf("LoadCases: %v", err)
	}
	requiredDomains := []string{
		"bots", "conversations", "messages", "runs",
		"approvals", "routines", "skills", "memory",
	}
	seen := make(map[string]int, len(requiredDomains))
	for _, c := range cases {
		seen[c.Domain]++
	}
	for _, d := range requiredDomains {
		if seen[d] == 0 {
			t.Errorf("cases.yaml missing required parity domain %q", d)
		}
	}

	matrixPath := filepath.Join(repoRootDir(t), "tests", "plan", "runner", "matrix.yaml")
	raw, err := os.ReadFile(matrixPath)
	if err != nil {
		t.Fatalf("read matrix.yaml: %v", err)
	}
	content := string(raw)
	if !strings.Contains(content, "name: parity") || !strings.Contains(content, "tests/parity/cases.yaml") {
		t.Fatalf("tests/plan/runner/matrix.yaml missing parity facet pointing to tests/parity/cases.yaml")
	}
}

// TestRunParity_AC4_DeterminismAndStackModeConfig verifies RUN-PARITY AC-4:
// volatile ID/timestamp normalization is deterministic and HUGO_STACK_URL switches
// the harness cleanly into live-stack mode without affecting default hermetic runs.
func TestRunParity_AC4_DeterminismAndStackModeConfig(t *testing.T) {
	lBody, _ := DecodeJSONBody([]byte(`{"id":"01J0SEED0000000000000B0T01","created_at":"2026-12-12T10:00:00Z","name":"atlas"}`))
	cBody, _ := DecodeJSONBody([]byte(`{"id":"01J0SEED0000000000000B0T99","created_at":"2026-12-12T11:30:45.123Z","name":"atlas"}`))
	if err := CompareResponses("getBot",
		ParityResponse{Status: 200, Body: lBody},
		ParityResponse{Status: 200, Body: cBody},
	); err != nil {
		t.Fatalf("expected volatile ID/timestamp parity pass, got %v", err)
	}

	t.Setenv("HUGO_STACK_URL", "https://hugo.localtest.me/")
	t.Setenv("HUGO_HUGOD_URL", "")
	t.Setenv("HUGO_STACK_TOKEN", "cloud-jwt-token")
	t.Setenv("HUGO_HUGOD_TOKEN", "hugod-install-token")
	cfg, ok := StackConfigFromEnv()
	if !ok {
		t.Fatalf("expected StackConfigFromEnv() ok=true when HUGO_STACK_URL is set")
	}
	if cfg.CloudBaseURL != "https://hugo.localtest.me" || cfg.HugodBaseURL != "http://127.0.0.1:7717" {
		t.Fatalf("unexpected StackConfigFromEnv URLs: %+v", cfg)
	}
	if cfg.CloudToken != "cloud-jwt-token" || cfg.HugodToken != "hugod-install-token" {
		t.Fatalf("expected distinct cloud/hugod tokens, got %+v", cfg)
	}
	if cfg.LocalApprovalID != parityApprovalID || cfg.CloudApprovalID != parityCloudApprovalID || cfg.LocalApprovalID == cfg.CloudApprovalID {
		t.Fatalf("expected distinct local/cloud approval IDs, got local=%q cloud=%q", cfg.LocalApprovalID, cfg.CloudApprovalID)
	}
}
