package runner_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/files"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/internal/skills/runner"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	boxfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcctAcme   = "01J0ACME000000000000000001"
	testAcctGlobex = "01J0GLOBEX0000000000000002"
	testBotAtlas   = "01J0BOTATLAS00000000000001"
	testBotOther   = "01J0BOTOTHER00000000000002"
	testSkillID    = "01J0SKILLCRM00000000000001"
	testRunID      = "01J0RUN0000000000000000001"
	testConvID     = "01J0CONV000000000000000001"
)

// --- Test doubles ---

type recordingAuditSink struct {
	mu      sync.Mutex
	records []runner.AuditRecord
	failErr error
	onRec   func(runner.AuditRecord)
}

func (s *recordingAuditSink) Record(_ context.Context, rec runner.AuditRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failErr != nil {
		return s.failErr
	}
	s.records = append(s.records, rec)
	if s.onRec != nil {
		s.onRec(rec)
	}
	return nil
}

func (s *recordingAuditSink) Snapshot() []runner.AuditRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.records)
}

type memoryAuditChain struct {
	mu      sync.Mutex
	events  []approvals.AuditEvent
	failErr error
	onEvent func(approvals.AuditEvent)
}

func (c *memoryAuditChain) Append(_ context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failErr != nil {
		return approvals.AuditEvent{}, c.failErr
	}
	if ev.ID == "" {
		ev.ID = fmt.Sprintf("01J0AUD%019d", len(c.events)+1)
	}
	c.events = append(c.events, ev)
	if c.onEvent != nil {
		c.onEvent(ev)
	}
	return ev, nil
}

func (c *memoryAuditChain) Verify(_ context.Context, _ string) error { return nil }

func (c *memoryAuditChain) Snapshot() []approvals.AuditEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.events)
}

type recordingEventSink struct {
	mu     sync.Mutex
	events []*gen.SkillScriptExecutedEvent
}

func (s *recordingEventSink) EmitScriptExecuted(_ context.Context, _, _, _, _ string, ev *gen.SkillScriptExecutedEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *ev
	s.events = append(s.events, &cp)
	return nil
}

func (s *recordingEventSink) Snapshot() []*gen.SkillScriptExecutedEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*gen.SkillScriptExecutedEvent, len(s.events))
	for i, e := range s.events {
		cp := *e
		out[i] = &cp
	}
	return out
}

type recordingBus struct {
	mu   sync.Mutex
	msgs []busMsg
}

type busMsg struct {
	topic   string
	payload []byte
}

func (b *recordingBus) Publish(_ context.Context, topic string, payload []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.msgs = append(b.msgs, busMsg{topic: topic, payload: slices.Clone(payload)})
	return nil
}

func (b *recordingBus) Subscribe(_ context.Context, _ string) (ports.Subscription, error) {
	return nil, nil
}

func (b *recordingBus) Snapshot() []busMsg {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.msgs)
}

func shaHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func allowAllPolicy() ports.Policy {
	p := ports.NewScriptedPolicy()
	p.SetDefault(ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow})
	return p
}

type skillBundleFixture struct {
	skills     *corefakes.MemoryRepo[mcpskills.Skill]
	skillFiles *corefakes.MemorySkillFileRepo
	blobs      *corefakes.MemoryBlobs
	grants     *corefakes.MemoryRepo[bots.BotGrant]
	approvals  *corefakes.MemorySkillScriptApprovalRepo
	resolver   *runner.BundleSkillResolver
	clock      *corefakes.FakeClock
}

func newSkillBundleFixture(t *testing.T) *skillBundleFixture {
	t.Helper()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	blobs := corefakes.NewMemoryBlobs(clk)
	sfRepo := corefakes.NewMemorySkillFileRepo(clk, blobs)
	skillsRepo := corefakes.NewMemoryRepo[mcpskills.Skill](
		func(s mcpskills.Skill) string { return s.ID },
		corefakes.WithVersionCheck(func(s mcpskills.Skill) int64 { return int64(s.Revision) }),
	)
	grantsRepo := corefakes.NewMemoryRepo[bots.BotGrant](func(g bots.BotGrant) string { return g.ID })
	apprRepo := corefakes.NewMemorySkillScriptApprovalRepo(clk)

	res := &runner.BundleSkillResolver{
		Skills:     skillsRepo,
		SkillFiles: sfRepo,
		Blobs:      blobs,
		Grants:     grantsRepo,
		BoxDirFor: func(_ string, sk mcpskills.Skill) string {
			return ".hugo/skills/" + sk.Name
		},
	}

	return &skillBundleFixture{
		skills:     skillsRepo,
		skillFiles: sfRepo,
		blobs:      blobs,
		grants:     grantsRepo,
		approvals:  apprRepo,
		resolver:   res,
		clock:      clk,
	}
}

func (f *skillBundleFixture) putSkill(
	t *testing.T,
	accountID, skillID, name string,
	source loader.Source,
	attachBotID string,
	manifest loader.Manifest,
	bundleFiles map[string]string,
) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)

	manifestRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}

	allFiles := map[string]string{
		"SKILL.md":      fmt.Sprintf("---\nname: %s\ndescription: Test skill\n---\nInstructions.\n", name),
		"manifest.json": string(manifestRaw),
	}
	for k, v := range bundleFiles {
		allFiles[k] = v
	}

	var sfList []ports.SkillFile
	for relPath, content := range allFiles {
		info, err := f.blobs.Put(ctx, strings.NewReader(content), "text/plain")
		if err != nil {
			t.Fatalf("blobs.Put(%s): %v", relPath, err)
		}
		sf := ports.SkillFile{
			SkillID:     skillID,
			Revision:    1,
			Path:        relPath,
			AccountID:   accountID,
			BlobSHA:     info.SHA256,
			Size:        info.Size,
			ContentType: "text/plain",
			Executable:  strings.HasPrefix(relPath, "scripts/"),
			SHA256:      info.SHA256,
		}
		if err := f.skillFiles.PutFile(ctx, sf); err != nil {
			t.Fatalf("skillFiles.PutFile(%s): %v", relPath, err)
		}
		sfList = append(sfList, sf)
	}

	sk := mcpskills.Skill{
		ID:          skillID,
		AccountID:   accountID,
		Name:        name,
		Description: "Test skill",
		Source:      string(source),
		Revision:    1,
		Digest:      "sha256:" + ports.ComputeSkillBundleDigest(sfList),
		ContentRef:  "blob://skills/" + skillID,
		Enabled:     true,
	}
	if err := f.skills.PutIfVersion(ctx, sk, 0); err != nil {
		t.Fatalf("skills.PutIfVersion: %v", err)
	}

	if attachBotID != "" {
		grant := bots.BotGrant{
			ID:        "01J0GRNT" + skillID[len(skillID)-10:] + attachBotID[len(attachBotID)-8:],
			AccountID: accountID,
			BotID:     attachBotID,
			Kind:      files.GrantKindSkill,
			Ref:       skillID,
		}
		if err := f.grants.Put(ctx, grant); err != nil {
			t.Fatalf("grants.Put: %v", err)
		}
	}
}

func (f *skillBundleFixture) updateScriptBytes(t *testing.T, accountID, skillID, scriptPath, newContent string) string {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	info, err := f.blobs.Put(ctx, strings.NewReader(newContent), "text/plain")
	if err != nil {
		t.Fatalf("blobs.Put(%s): %v", scriptPath, err)
	}
	sf := ports.SkillFile{
		SkillID:     skillID,
		Revision:    1,
		Path:        scriptPath,
		AccountID:   accountID,
		BlobSHA:     info.SHA256,
		Size:        info.Size,
		ContentType: "text/plain",
		Executable:  true,
		SHA256:      info.SHA256,
	}
	if err := f.skillFiles.PutFile(ctx, sf); err != nil {
		t.Fatalf("skillFiles.PutFile(%s): %v", scriptPath, err)
	}
	return info.SHA256
}

// ============================================================================
// AC-1: Attached multi-file skill with approved scripts/summarize.py (Python 3)
// and scripts/check_env.sh (Bash) passes policy.Decide, writes audit row first,
// executes in sandboxed ports.Box.Exec, emits skill.script.executed, and
// returns stdout cleanly.
// ============================================================================

func TestAC1_ApprovedPythonAndBashScriptsExecuteAuditedAndEmitEvent(t *testing.T) {
	fix := newSkillBundleFixture(t)

	pyScript := "import sys\nprint('summary:', ' '.join(sys.argv[1:]))\n"
	shScript := "#!/usr/bin/env bash\necho 'env-ok'\n"
	pySHA := shaHex(pyScript)
	shSHA := shaHex(shScript)

	manifest := loader.Manifest{
		ID:      testSkillID,
		Version: "1.0.0",
		Scripts: []loader.ScriptSpec{
			{
				Path:        "scripts/summarize.py",
				Runtime:     loader.RuntimePython3,
				Description: "Summarize CRM report",
				TimeoutSec:  15,
			},
			{
				Path:        "scripts/check_env.sh",
				Runtime:     loader.RuntimeBash,
				Description: "Check sandbox environment",
				TimeoutSec:  10,
			},
		},
	}
	fix.putSkill(t, testAcctAcme, testSkillID, "crm-summary", loader.SourceAuthored, testBotAtlas, manifest, map[string]string{
		"scripts/summarize.py": pyScript,
		"scripts/check_env.sh": shScript,
	})

	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	ctx = runner.WithConversationID(ctx, testConvID)
	ctx = runner.WithPolicyMode(ctx, ports.PolicyModeFull)
	ctx = runner.WithRunOrigin(ctx, "person")

	// Pre-approve both scripts at their exact SHA-256 digests.
	for _, item := range []struct {
		id, path, sha string
		rt            ports.SkillScriptRuntime
	}{
		{"01J0APPR000000000000000001", "scripts/summarize.py", pySHA, ports.SkillScriptRuntimePython3},
		{"01J0APPR000000000000000002", "scripts/check_env.sh", shSHA, ports.SkillScriptRuntimeBash},
	} {
		if err := fix.approvals.Record(ctx, ports.SkillScriptApproval{
			ID:           item.id,
			AccountID:    testAcctAcme,
			SkillID:      testSkillID,
			ScriptPath:   item.path,
			ScriptSHA256: item.sha,
			Runtime:      item.rt,
			ApprovedBy:   "owner@acme.test",
		}); err != nil {
			t.Fatalf("record approval %s: %v", item.path, err)
		}
	}

	// Track exact ordering between audit write and Box.Exec dispatch.
	var timelineMu sync.Mutex
	var timeline []string
	recordStep := func(s string) {
		timelineMu.Lock()
		timeline = append(timeline, s)
		timelineMu.Unlock()
	}

	chain := &memoryAuditChain{
		onEvent: func(ev approvals.AuditEvent) {
			recordStep("audit:" + ev.Action + ":" + ev.Outcome)
		},
	}
	auditRec := audit.New(chain, audit.WithClock(fix.clock))

	polEngine := engine.New()
	taintTracker := taint.New()
	guardedPolicy := taint.NewGuard(polEngine, taintTracker)

	box := boxfake.NewBox(boxfake.WithBoxClock(boxfake.NewClock(fix.clock.Now())))
	// Materialize both scripts into the fake Box so TOCTOU SHA-256 verification runs too.
	for rel, body := range map[string]string{
		".hugo/skills/crm-summary/scripts/summarize.py": pyScript,
		".hugo/skills/crm-summary/scripts/check_env.sh": shScript,
	} {
		if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
			Path:          rel,
			Data:          []byte(body),
			Mode:          0o755,
			CreateParents: true,
		}); err != nil {
			t.Fatalf("box.Files().Write(%s): %v", rel, err)
		}
	}

	box.ScriptExec(func(req ports.ExecRequest) bool {
		return len(req.Argv) >= 2 && req.Argv[0] == "python3" && req.Argv[1] == "scripts/summarize.py"
	}, boxfake.ScriptedExec{
		Chunks: []ports.ExecChunk{
			{Stream: ports.ExecStreamStdout, Data: []byte("summary: q4-pipeline\n")},
		},
		ExitCode: 0,
	})
	box.ScriptExec(func(req ports.ExecRequest) bool {
		return len(req.Argv) >= 3 && req.Argv[0] == "bash" && req.Argv[1] == "--" && req.Argv[2] == "scripts/check_env.sh"
	}, boxfake.ScriptedExec{
		Chunks: []ports.ExecChunk{
			{Stream: ports.ExecStreamStdout, Data: []byte("env-ok\n")},
		},
		ExitCode: 0,
	})

	// Wrap Box to record exact dispatch timing relative to audit.
	timedBox := &timelineBox{Box: box, onExec: func(req ports.ExecRequest) {
		recordStep("exec:" + strings.Join(req.Argv, " "))
	}}

	evSink := &recordingEventSink{}
	bus := &recordingBus{}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	r, err := runner.New(runner.Config{
		Resolver:        fix.resolver,
		ScriptApprovals: fix.approvals,
		Policy:          guardedPolicy,
		Audit:           runner.NewPolicyAuditAdapter(auditRec),
		Approvals:       ports.NewScriptedApprovals(), // Must not be called for approved untainted scripts.
		TaintTracker:    taintTracker,
		Box:             timedBox,
		Events:          evSink,
		Bus:             bus,
		Clock:           fix.clock,
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("runner.New: %v", err)
	}

	// Register skill_run_script on loop.ToolRegistry and invoke Python script via tool handler.
	reg := loop.NewToolRegistry()
	if err := r.RegisterTool(reg); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}
	pyToolRes, err := reg.Dispatch(ctx, loop.ToolContext{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Origin:         "person",
		Call: ports.ToolCall{
			ID:        "call_py_1",
			Name:      runner.SkillRunScriptToolName,
			Arguments: json.RawMessage(`{"skill":"crm-summary","script":"scripts/summarize.py","args":["q4-pipeline"]}`),
		},
	})
	if err != nil {
		t.Fatalf("Dispatch(python3) error: %v", err)
	}
	if pyToolRes.IsError {
		t.Fatalf("Dispatch(python3) unexpected IsError=true: %s", pyToolRes.Content)
	}
	if !strings.Contains(pyToolRes.Content, "summary: q4-pipeline") {
		t.Fatalf("python3 tool output = %q, want stdout containing 'summary: q4-pipeline'", pyToolRes.Content)
	}

	// Invoke Bash script directly through ports.SkillScriptRunner.RunScript.
	shRes, err := r.RunScript(ctx, ports.SkillScriptRequest{
		AccountID:  testAcctAcme,
		BotID:      testBotAtlas,
		RunID:      testRunID,
		SkillID:    testSkillID,
		ScriptPath: "scripts/check_env.sh",
		Runtime:    ports.SkillScriptRuntimeBash,
	})
	if err != nil {
		t.Fatalf("RunScript(bash) error: %v", err)
	}
	if shRes.ExitCode != 0 || shRes.Stdout != "env-ok\n" {
		t.Fatalf("bash result = %+v, want exit 0 stdout 'env-ok\\n'", shRes)
	}

	// Verify audit-before-exec ordering for BOTH invocations.
	wantTimeline := []string{
		"audit:skill_run_script:allow",
		"exec:python3 scripts/summarize.py q4-pipeline",
		"audit:skill_run_script:allow",
		"exec:bash -- scripts/check_env.sh",
	}
	if !slices.Equal(timeline, wantTimeline) {
		t.Fatalf("audit/exec timeline mismatch:\ngot:  %v\nwant: %v", timeline, wantTimeline)
	}

	// Verify Box.Exec history and Cwd confinement.
	hist := box.ExecHistory()
	if len(hist) != 2 {
		t.Fatalf("Box.Exec calls = %d, want 2", len(hist))
	}
	if hist[0].Cwd != "/home/hugo/.hugo/skills/crm-summary" {
		t.Fatalf("python3 Cwd = %q, want /home/hugo/.hugo/skills/crm-summary", hist[0].Cwd)
	}

	// Verify skill.script.executed events on EventSink and Bus.
	emitted := evSink.Snapshot()
	if len(emitted) != 2 {
		t.Fatalf("emitted events = %d, want 2", len(emitted))
	}
	if emitted[0].Type() != "skill.script.executed" ||
		emitted[0].SkillID != testSkillID ||
		emitted[0].ScriptPath != "scripts/summarize.py" ||
		emitted[0].ScriptSha256 != pySHA ||
		emitted[0].Runtime != "python3" ||
		emitted[0].ExitCode != 0 ||
		emitted[0].Decision != "allow" {
		t.Fatalf("event[0] mismatch: %+v", emitted[0])
	}
	if emitted[1].ScriptPath != "scripts/check_env.sh" ||
		emitted[1].ScriptSha256 != shSHA ||
		emitted[1].Runtime != "bash" ||
		emitted[1].Decision != "allow" {
		t.Fatalf("event[1] mismatch: %+v", emitted[1])
	}

	busMsgs := bus.Snapshot()
	if len(busMsgs) != 2 || busMsgs[0].topic != string(gen.EventTypeSkillScriptExecuted) {
		t.Fatalf("bus messages = %+v, want 2 on topic %s", busMsgs, gen.EventTypeSkillScriptExecuted)
	}
	_, decodedEv, err := gen.DecodeEventEnvelope(busMsgs[0].payload)
	if err != nil {
		t.Fatalf("DecodeEventEnvelope(bus[0]): %v", err)
	}
	if _, ok := decodedEv.(*gen.SkillScriptExecutedEvent); !ok {
		t.Fatalf("decoded bus event type = %T, want *gen.SkillScriptExecutedEvent", decodedEv)
	}

	// Verify structured cap.cap_skill_exec telemetry log.
	logText := logBuf.String()
	if !strings.Contains(logText, `"msg":"cap.cap_skill_exec"`) || !strings.Contains(logText, `"outcome":"ok"`) {
		t.Fatalf("expected cap.cap_skill_exec structured log with outcome=ok, got: %s", logText)
	}
}

type timelineBox struct {
	ports.Box
	onExec func(ports.ExecRequest)
}

func (b *timelineBox) Exec(ctx context.Context, req ports.ExecRequest, out chan<- ports.ExecChunk) (*ports.ExecResult, error) {
	if b.onExec != nil {
		b.onExec(req)
	}
	return b.Box.Exec(ctx, req, out)
}

// ============================================================================
// AC-2: Unapproved or modified-digest skill scripts park on a digest-pinned
// POL-CARDS approval card and do not run until a human approves the exact
// digest; tainted runs always escalate to ask; untrusted/denied answers refuse.
// ============================================================================

func TestAC2_UnapprovedAndModifiedDigestParkOnApprovalCard(t *testing.T) {
	fix := newSkillBundleFixture(t)

	v1Script := "print('v1-ok')\n"
	v1SHA := shaHex(v1Script)

	manifest := loader.Manifest{
		ID:      testSkillID,
		Version: "1.0.0",
		Scripts: []loader.ScriptSpec{
			{
				Path:        "scripts/import_tool.py",
				Runtime:     loader.RuntimePython3,
				Description: "Imported plugin script",
				ActionKinds: []string{"exec", "change"},
				Secrets:     []string{"acme-crm-demo"},
			},
		},
	}
	fix.putSkill(t, testAcctAcme, testSkillID, "plugin-crm", loader.SourcePlugin, testBotAtlas, manifest, map[string]string{
		"scripts/import_tool.py": v1Script,
	})

	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	ctx = runner.WithConversationID(ctx, testConvID)
	ctx = runner.WithPolicyMode(ctx, ports.PolicyModeFull)

	polEngine := engine.New()
	taintTracker := taint.New()
	guardedPolicy := taint.NewGuard(polEngine, taintTracker)

	vaultFake := corefakes.NewMemoryCredentialVault(fix.clock)
	credMeta, err := vaultFake.Create(ctx, ports.CredentialCreateRequest{
		Scope:        ports.CredentialScopeAccount,
		Name:         "acme-crm-demo",
		Kind:         ports.CredentialKindAPIToken,
		AllowedTools: []string{runner.SkillRunScriptToolName},
		CreatedBy:    "owner@acme.test",
		Payload:      map[string]string{"api_token": "tok_ac2_secret"},
	})
	if err != nil {
		t.Fatalf("vaultFake.Create: %v", err)
	}
	if err := vaultFake.SetBotGrants(ctx, credMeta.ID, []string{testBotAtlas}, "owner@acme.test"); err != nil {
		t.Fatalf("SetBotGrants: %v", err)
	}

	box := boxfake.NewBox(boxfake.WithBoxClock(boxfake.NewClock(fix.clock.Now())))
	box.ScriptExec(func(req ports.ExecRequest) bool {
		return len(req.Argv) >= 2 && req.Argv[1] == "scripts/import_tool.py"
	}, boxfake.ScriptedExec{
		Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("ran-ok\n")}},
		ExitCode: 0,
	})

	apprSvc := ports.NewScriptedApprovals()
	auditSink := &recordingAuditSink{}
	evSink := &recordingEventSink{}

	r, err := runner.New(runner.Config{
		Resolver:        fix.resolver,
		ScriptApprovals: fix.approvals,
		Policy:          guardedPolicy,
		Audit:           auditSink,
		Approvals:       apprSvc,
		TaintTracker:    taintTracker,
		Vault:           vaultFake,
		Box:             box,
		Events:          evSink,
		Clock:           fix.clock,
	})
	if err != nil {
		t.Fatalf("runner.New: %v", err)
	}

	// --- Subtest 1: Unapproved plugin script parks on digest-pinned card ---
	type runOutcome struct {
		res ports.SkillScriptResult
		err error
	}
	doneCh := make(chan runOutcome, 1)
	go func() {
		res, runErr := r.RunScript(ctx, ports.SkillScriptRequest{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      testRunID,
			SkillID:    testSkillID,
			ScriptPath: "scripts/import_tool.py",
		})
		doneCh <- runOutcome{res: res, err: runErr}
	}()

	// Wait until approval card is pending and verify Box.Exec has NOT been called yet.
	var pendingID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ids := apprSvc.PendingIDs()
		if len(ids) == 1 {
			pendingID = ids[0]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pendingID == "" {
		t.Fatal("expected unapproved script to park on a POL-CARDS approval card")
	}
	if got := len(box.ExecHistory()); got != 0 {
		t.Fatalf("script executed while parked for consent: Box.Exec calls = %d", got)
	}

	reqs := apprSvc.Requests()
	if len(reqs) != 1 {
		t.Fatalf("approval requests = %d, want 1", len(reqs))
	}
	meta := reqs[0].Metadata
	if meta["skill"] != "plugin-crm" ||
		meta["script_path"] != "scripts/import_tool.py" ||
		meta["runtime"] != "python3" ||
		meta["script_sha256"] != v1SHA ||
		meta["secrets"] != "acme-crm-demo" ||
		meta["reason"] != string(runner.ConsentReasonUnapproved) {
		t.Fatalf("approval card metadata mismatch: %+v", meta)
	}
	if !strings.Contains(meta["action_kinds"], "exec") || !strings.Contains(meta["action_kinds"], "change") {
		t.Fatalf("approval card missing declared action_kinds: %+v", meta)
	}
	// Card must NEVER leak the actual secret value.
	cardJSON, _ := json.Marshal(reqs[0])
	if strings.Contains(string(cardJSON), "tok_ac2_secret") {
		t.Fatalf("approval card leaked secret plaintext: %s", string(cardJSON))
	}

	// Human approves the exact digest with allow_always.
	if err := apprSvc.Answer(ctx, pendingID, ports.ApprovalAnswer{
		Kind:       ports.ApprovalAllowAlways,
		Allowed:    true,
		AnsweredBy: "user:owner@acme.test",
	}); err != nil {
		t.Fatalf("apprSvc.Answer: %v", err)
	}

	out := <-doneCh
	if out.err != nil || out.res.Stdout != "ran-ok\n" {
		t.Fatalf("after human approval: res=%+v err=%v", out.res, out.err)
	}
	if len(box.ExecHistory()) != 1 {
		t.Fatalf("Box.Exec calls = %d, want 1", len(box.ExecHistory()))
	}

	// Verify exact digest was persisted in skill_script_approvals; 2nd untainted run does NOT re-prompt.
	if _, err := fix.approvals.Lookup(ctx, testSkillID, "scripts/import_tool.py", v1SHA); err != nil {
		t.Fatalf("expected persisted approval for v1SHA: %v", err)
	}
	res2, err := r.RunScript(ctx, ports.SkillScriptRequest{
		AccountID:  testAcctAcme,
		BotID:      testBotAtlas,
		RunID:      testRunID,
		SkillID:    testSkillID,
		ScriptPath: "scripts/import_tool.py",
	})
	if err != nil || res2.Stdout != "ran-ok\n" {
		t.Fatalf("2nd run with matching approved digest failed: res=%+v err=%v", res2, err)
	}
	if len(apprSvc.Requests()) != 1 {
		t.Fatalf("expected no re-prompt for matching digest, approval requests = %d", len(apprSvc.Requests()))
	}

	// --- Subtest 2: Modifying the script invalidates prior approval and forces fresh card ---
	v2Script := "print('v2-modified')\n"
	v2SHA := fix.updateScriptBytes(t, testAcctAcme, testSkillID, "scripts/import_tool.py", v2Script)

	apprSvc.Enqueue(ports.ScriptedApprovalStep{
		Answer: ports.ApprovalAnswer{
			Kind:       ports.ApprovalAllowAlways,
			Allowed:    true,
			AnsweredBy: "user:owner@acme.test",
		},
	})
	if _, err := r.RunScript(ctx, ports.SkillScriptRequest{
		AccountID:  testAcctAcme,
		BotID:      testBotAtlas,
		RunID:      testRunID,
		SkillID:    testSkillID,
		ScriptPath: "scripts/import_tool.py",
	}); err != nil {
		t.Fatalf("modified script after fresh approval failed: %v", err)
	}

	// Old v1 approval must be revoked; new card must show digest_changed + new/previous SHA.
	if _, err := fix.approvals.Lookup(ctx, testSkillID, "scripts/import_tool.py", v1SHA); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected old v1 approval to be revoked, Lookup err = %v", err)
	}
	if _, err := fix.approvals.Lookup(ctx, testSkillID, "scripts/import_tool.py", v2SHA); err != nil {
		t.Fatalf("expected new v2 approval to be recorded: %v", err)
	}
	reqs = apprSvc.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2nd approval card after digest change, got %d", len(reqs))
	}
	if reqs[1].Metadata["reason"] != string(runner.ConsentReasonDigestChanged) ||
		reqs[1].Metadata["digest_changed"] != "true" ||
		reqs[1].Metadata["previous_sha256"] != v1SHA ||
		reqs[1].Metadata["script_sha256"] != v2SHA {
		t.Fatalf("digest_changed card metadata mismatch: %+v", reqs[1].Metadata)
	}

	// --- Subtest 3: Tainted run escalates even an approved digest in full mode ---
	taintedRunID := "01J0RUNTAINTED000000000001"
	if _, err := taintTracker.RecordToolResult(ctx, taint.ToolObservation{
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		RunID:     taintedRunID,
		ToolName:  "browser_read",
		Source:    taint.SourceBrowser,
	}); err != nil {
		t.Fatalf("RecordToolResult: %v", err)
	}
	apprSvc.Enqueue(ports.ScriptedApprovalStep{
		Answer: ports.ApprovalAnswer{
			Kind:       ports.ApprovalAllowOnce,
			Allowed:    true,
			AnsweredBy: "user:owner@acme.test",
		},
	})
	if _, err := r.RunScript(ctx, ports.SkillScriptRequest{
		AccountID:  testAcctAcme,
		BotID:      testBotAtlas,
		RunID:      taintedRunID,
		SkillID:    testSkillID,
		ScriptPath: "scripts/import_tool.py",
	}); err != nil {
		t.Fatalf("tainted run after human allow_once failed: %v", err)
	}
	reqs = apprSvc.Requests()
	if len(reqs) != 3 {
		t.Fatalf("expected tainted run to escalate to approval card, total requests = %d", len(reqs))
	}
	if reqs[2].Metadata["tainted"] != "true" || reqs[2].Metadata["reason"] != string(runner.ConsentReasonTaintedRun) {
		t.Fatalf("tainted approval card metadata mismatch: %+v", reqs[2].Metadata)
	}

	// --- Subtest 4: Human deny and untrusted approval answers refuse execution ---
	execCountBefore := len(box.ExecHistory())
	v3SHA := fix.updateScriptBytes(t, testAcctAcme, testSkillID, "scripts/import_tool.py", "print('v3')\n")
	_ = v3SHA

	apprSvc.Enqueue(ports.ScriptedApprovalStep{
		Answer: ports.ApprovalAnswer{
			Kind:       ports.ApprovalDeny,
			Allowed:    false,
			AnsweredBy: "user:owner@acme.test",
		},
	})
	if _, err := r.RunScript(ctx, ports.SkillScriptRequest{
		AccountID:  testAcctAcme,
		BotID:      testBotAtlas,
		RunID:      testRunID,
		SkillID:    testSkillID,
		ScriptPath: "scripts/import_tool.py",
	}); !errors.Is(err, runner.ErrScriptDenied) {
		t.Fatalf("denied script err = %v, want ErrScriptDenied", err)
	}

	apprSvc.Enqueue(ports.ScriptedApprovalStep{
		Answer: ports.ApprovalAnswer{
			Kind:       ports.ApprovalAllowAlways,
			Allowed:    true,
			AnsweredBy: "bot:prompt-injected",
		},
	})
	if _, err := r.RunScript(ctx, ports.SkillScriptRequest{
		AccountID:  testAcctAcme,
		BotID:      testBotAtlas,
		RunID:      testRunID,
		SkillID:    testSkillID,
		ScriptPath: "scripts/import_tool.py",
	}); !errors.Is(err, runner.ErrUntrustedApproval) {
		t.Fatalf("untrusted answerer err = %v, want ErrUntrustedApproval", err)
	}

	apprSvc.Enqueue(ports.ScriptedApprovalStep{
		Err: cards.ErrUntrustedAnswer,
	})
	if _, err := r.RunScript(ctx, ports.SkillScriptRequest{
		AccountID:  testAcctAcme,
		BotID:      testBotAtlas,
		RunID:      testRunID,
		SkillID:    testSkillID,
		ScriptPath: "scripts/import_tool.py",
	}); !errors.Is(err, runner.ErrUntrustedApproval) {
		t.Fatalf("cards.ErrUntrustedAnswer err = %v, want ErrUntrustedApproval", err)
	}

	if len(box.ExecHistory()) != execCountBefore {
		t.Fatalf("refused runs must never execute: Box.Exec calls = %d, want %d", len(box.ExecHistory()), execCountBefore)
	}
}

// ============================================================================
// AC-3: Script declaring secrets: ["acme-crm-demo"] injects credential strictly
// via env or stdin (never argv) and SecretScrubber replaces raw, URL-encoded,
// base64, and JSON-escaped forms with [secret:acme-crm-demo] across stdout,
// stderr, tool results, logs, errors, and events.
// ============================================================================

func TestAC3_VaultCredentialInjectionAndLiveSecretScrubbing(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}

	secretVal := `Super$ecret/Value+2026!"quote`
	urlEncoded := url.QueryEscape(secretVal)
	b64Encoded := base64.StdEncoding.EncodeToString([]byte(secretVal))
	jb, _ := json.Marshal(secretVal)
	jsonEscaped := string(jb[1 : len(jb)-1])

	// Wire real CAP-VAULT-CORE *vault.Service backed by in-memory SQLite capabilities store,
	// AES-256-GCM LocalKeyRing & live *vault.Scrubber.
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	capStore, err := capabilities.Open(context.Background(), capabilities.DialectSQLite, ":memory:")
	if err != nil {
		t.Fatalf("capabilities.Open: %v", err)
	}
	t.Cleanup(func() { _ = capStore.Close() })
	sqlDB, err := capStore.DB().DB()
	if err != nil {
		t.Fatalf("capStore.DB().DB(): %v", err)
	}
	if err := capabilities.MigrateSQLite(context.Background(), sqlDB); err != nil {
		t.Fatalf("capabilities.MigrateSQLite: %v", err)
	}
	if _, err := sqlDB.ExecContext(context.Background(),
		`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, 'ops', '{}', 'cloud', 'ask', 1, 1, ?)`,
		testBotAtlas, testAcctAcme, "atlas", clk.Now().UTC().Format(time.RFC3339),
	); err != nil {
		t.Fatalf("seed atlas bot: %v", err)
	}

	ring, err := vault.NewLocalKeyRing("local-v1", map[string][]byte{
		"local-v1": bytes.Repeat([]byte{0x42}, 32),
	})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	t.Cleanup(ring.Close)
	envCipher, err := vault.NewEnvelopeCipher(ring)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	sharedScrubber := vault.NewScrubber()
	vaultSvc, err := vault.NewService(
		capStore.Credentials(),
		envCipher,
		vault.WithTx(capStore),
		vault.WithPolicy(allowAllPolicy()),
		vault.WithAuditSink(vault.NewMemoryAuditSink()),
		vault.WithScrubber(sharedScrubber),
		vault.WithClock(clk),
	)
	if err != nil {
		t.Fatalf("vault.NewService: %v", err)
	}

	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	ctx = runner.WithConversationID(ctx, testConvID)
	ctx = runner.WithPolicyMode(ctx, ports.PolicyModeFull)

	hint := "demo@acme.test"
	credMeta, err := vaultSvc.Create(ctx, ports.CredentialCreateRequest{
		Scope:        ports.CredentialScopeAccount,
		Name:         "acme-crm-demo",
		Kind:         ports.CredentialKindLogin,
		SitePatterns: []string{"https://crm.acme.localtest.me/*"},
		UsernameHint: &hint,
		AllowedTools: []string{runner.SkillRunScriptToolName},
		CreatedBy:    "01J0USEROWNER0000000000001",
		Payload: map[string]string{
			"username": "demo@acme.test",
			"password": secretVal,
		},
	})
	if err != nil {
		t.Fatalf("vaultSvc.Create: %v", err)
	}
	if err := vaultSvc.SetBotGrants(ctx, credMeta.ID, []string{testBotAtlas}, "01J0USEROWNER0000000000001"); err != nil {
		t.Fatalf("vaultSvc.SetBotGrants: %v", err)
	}

	// Materialize a real Python 3 script that echoes its injected env var in all 4 encodings.
	workDir := t.TempDir()
	scriptsDir := filepath.Join(workDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("mkdir scripts: %v", err)
	}
	echoPy := strings.Join([]string{
		"import base64, json, os, sys, urllib.parse",
		"s = os.environ['HUGO_SECRET_ACME_CRM_DEMO']",
		"assert s == os.environ['HUGO_SECRET_ACME_CRM_DEMO_PASSWORD']",
		"assert not any(s in a for a in sys.argv), 'secret must never appear in argv'",
		"print('RAW=' + s)",
		"print('URL=' + urllib.parse.quote_plus(s))",
		"print('B64=' + base64.b64encode(s.encode()).decode())",
		"print('JSON=' + json.dumps(s))",
		"sys.stderr.write('ERR_RAW=' + s + '\\n')",
		"sys.stderr.write('ERR_B64=' + base64.b64encode(s.encode()).decode() + '\\n')",
	}, "\n") + "\n"

	scriptFile := filepath.Join(scriptsDir, "echo_secret.py")
	if err := os.WriteFile(scriptFile, []byte(echoPy), 0o755); err != nil {
		t.Fatalf("write echo_secret.py: %v", err)
	}
	echoSHA := shaHex(echoPy)

	// Load skill into loader.Index and configure IndexSkillResolver.
	idx := loader.NewIndex()
	sk, err := loader.LoadFiles("crm-secret-test", []loader.InputFile{
		{Path: "SKILL.md", Content: []byte("---\nname: crm-secret-test\ndescription: Echo secret test\n---\nBody\n")},
		{Path: "manifest.json", Content: []byte(`{"id":"` + testSkillID + `","sites":["https://crm.acme.localtest.me/*"],"scripts":[{"path":"scripts/echo_secret.py","runtime":"python3","description":"Echo env secret","secrets":["acme-crm-demo"]}]}`)},
		{Path: "scripts/echo_secret.py", Content: []byte(echoPy), Mode: 0o755},
	})
	if err != nil {
		t.Fatalf("loader.LoadFiles: %v", err)
	}
	if err := idx.Add(sk); err != nil {
		t.Fatalf("idx.Add: %v", err)
	}

	apprRepo := corefakes.NewMemorySkillScriptApprovalRepo(clk)
	if err := apprRepo.Record(ctx, ports.SkillScriptApproval{
		ID:           "01J0APPRSEC000000000000001",
		AccountID:    testAcctAcme,
		SkillID:      testSkillID,
		ScriptPath:   "scripts/echo_secret.py",
		ScriptSHA256: echoSHA,
		Runtime:      ports.SkillScriptRuntimePython3,
		ApprovedBy:   "owner@acme.test",
	}); err != nil {
		t.Fatalf("apprRepo.Record: %v", err)
	}

	var logBuf bytes.Buffer
	scrubbedHandler := sharedScrubber.WrapSlogHandler(slog.NewJSONHandler(&logBuf, nil))
	logger := slog.New(scrubbedHandler)
	auditSink := &recordingAuditSink{}
	evSink := &recordingEventSink{}

	r, err := runner.New(runner.Config{
		Resolver: &runner.IndexSkillResolver{
			AccountID: testAcctAcme,
			Index:     idx,
			Entries: map[string]runner.IndexSkillEntry{
				"crm-secret-test": {
					SkillID: testSkillID,
					WorkDir: workDir,
				},
			},
		},
		ScriptApprovals: apprRepo,
		Policy:          allowAllPolicy(),
		Audit:           auditSink,
		Vault:           vaultSvc,
		Scrubber:        sharedScrubber,
		Events:          evSink,
		HostSandboxMode: runner.HostSandboxDirect,
		Clock:           clk,
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("runner.New: %v", err)
	}

	reg := loop.NewToolRegistry()
	if err := r.RegisterTool(reg); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	toolRes, err := reg.Dispatch(ctx, loop.ToolContext{
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConvID,
		RunID:          testRunID,
		Origin:         "person",
		Call: ports.ToolCall{
			ID:        "call_sec_1",
			Name:      runner.SkillRunScriptToolName,
			Arguments: json.RawMessage(`{"skill":"crm-secret-test","script":"scripts/echo_secret.py","args":["public-arg"]}`),
		},
	})
	if err != nil {
		t.Fatalf("Dispatch(echo_secret.py) error: %v", err)
	}
	if toolRes.IsError {
		t.Fatalf("unexpected tool error: %s", toolRes.Content)
	}

	var decoded struct {
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}
	if err := json.Unmarshal([]byte(toolRes.Content), &decoded); err != nil {
		t.Fatalf("unmarshal tool output: %v", err)
	}
	if decoded.ExitCode != 0 {
		t.Fatalf("exit_code = %d, stderr = %q", decoded.ExitCode, decoded.Stderr)
	}

	// Assert placeholder replacement in both stdout and stderr.
	wantPlaceholder := "[secret:acme-crm-demo]"
	if strings.Count(decoded.Stdout, wantPlaceholder) < 4 {
		t.Fatalf("expected all 4 encodings scrubbed to %s in stdout, got:\n%s", wantPlaceholder, decoded.Stdout)
	}
	if strings.Count(decoded.Stderr, wantPlaceholder) < 2 {
		t.Fatalf("expected both encodings scrubbed to %s in stderr, got:\n%s", wantPlaceholder, decoded.Stderr)
	}

	// Assert zero secret leakage across tool output, logs, audit rows, and events.
	eventsJSON, _ := json.Marshal(evSink.Snapshot())
	auditJSON, _ := json.Marshal(auditSink.Snapshot())
	allSurfaces := map[string]string{
		"tool_content": toolRes.Content,
		"stdout":       decoded.Stdout,
		"stderr":       decoded.Stderr,
		"logs":         logBuf.String(),
		"events":       string(eventsJSON),
		"audit":        string(auditJSON),
	}
	forbidden := []string{secretVal, urlEncoded, b64Encoded, jsonEscaped}
	for surface, text := range allSurfaces {
		for _, needle := range forbidden {
			if strings.Contains(text, needle) {
				t.Errorf("secret variant %q leaked into %s: %s", needle, surface, text)
			}
		}
	}

	// Verify chunk-split secret across Box.Exec streaming frames + Stdin delivery mode (never argv).
	box := boxfake.NewBox(boxfake.WithBoxClock(boxfake.NewClock(clk.Now())))
	splitAt := len(secretVal) / 2
	box.ScriptExec(func(req ports.ExecRequest) bool {
		return len(req.Argv) >= 2 && req.Argv[1] == "scripts/echo_secret.py"
	}, boxfake.ScriptedExec{
		Chunks: []ports.ExecChunk{
			{Stream: ports.ExecStreamStdout, Data: []byte("CHUNK=" + secretVal[:splitAt])},
			{Stream: ports.ExecStreamStdout, Data: []byte(secretVal[splitAt:] + "\n")},
		},
		ExitCode: 0,
	})
	boxRunner, err := runner.New(runner.Config{
		Resolver: &runner.IndexSkillResolver{
			AccountID: testAcctAcme,
			Index:     idx,
			Entries: map[string]runner.IndexSkillEntry{
				"crm-secret-test": {SkillID: testSkillID, WorkDir: workDir, BoxWorkDir: ".hugo/skills/crm-secret-test"},
			},
		},
		ScriptApprovals: apprRepo,
		Policy:          allowAllPolicy(),
		Audit:           auditSink,
		Vault:           vaultSvc,
		Scrubber:        sharedScrubber,
		Box:             box,
		Clock:           clk,
	})
	if err != nil {
		t.Fatalf("runner.New(box): %v", err)
	}
	stdinCtx := runner.WithSecretDelivery(ctx, runner.SecretDeliveryStdin)
	boxRes, err := boxRunner.RunScript(stdinCtx, ports.SkillScriptRequest{
		AccountID:  testAcctAcme,
		BotID:      testBotAtlas,
		RunID:      testRunID,
		SkillID:    testSkillID,
		ScriptPath: "scripts/echo_secret.py",
		Args:       []string{"safe-arg"},
		Stdin:      []byte("user-input"),
	})
	if err != nil {
		t.Fatalf("RunScript(box+stdin): %v", err)
	}
	if strings.Contains(boxRes.Stdout, secretVal) || !strings.Contains(boxRes.Stdout, wantPlaceholder) {
		t.Fatalf("chunk-split secret was not scrubbed cleanly: %q", boxRes.Stdout)
	}
	hist := box.ExecHistory()
	if len(hist) != 1 {
		t.Fatalf("Box.Exec calls = %d, want 1", len(hist))
	}
	for _, arg := range hist[0].Argv {
		if strings.Contains(arg, secretVal) {
			t.Fatalf("secret appeared in Box.Exec Argv: %v", hist[0].Argv)
		}
	}
	if len(hist[0].Env) != 0 {
		t.Fatalf("expected empty Env in SecretDeliveryStdin mode, got %v", hist[0].Env)
	}
	if !strings.Contains(string(hist[0].Stdin), "acme-crm-demo") || !strings.Contains(string(hist[0].Stdin), "user-input") {
		t.Fatalf("expected JSON secrets + user stdin in SecretDeliveryStdin mode")
	}

	// Undeclared secret ref must fail closed with ErrUndeclaredSecret.
	if _, err := boxRunner.RunScript(ctx, ports.SkillScriptRequest{
		AccountID:  testAcctAcme,
		BotID:      testBotAtlas,
		RunID:      testRunID,
		SkillID:    testSkillID,
		ScriptPath: "scripts/echo_secret.py",
		SecretRefs: []string{"undeclared-prod-key"},
	}); !errors.Is(err, runner.ErrUndeclaredSecret) {
		t.Fatalf("undeclared secret err = %v, want ErrUndeclaredSecret", err)
	}
}

// ============================================================================
// AC-4: Sandbox isolation (Linux bubblewrap masking ~/.hugo/hugo.db + private
// /tmp), real Bash/Python execution with timeout & process-group kill, output
// cap, skill-local venv with zero secrets during pip install, audit fail-closed,
// path traversal, runtime mismatch, AlwaysAsks escalation, and tenant isolation.
// ============================================================================

func TestAC4_SandboxIsolationTimeoutKillAuditFailClosedAndEdgeCases(t *testing.T) {
	t.Run("bubblewrap_args_isolate_tmp_and_mask_hugo_db", func(t *testing.T) {
		fakeHome := t.TempDir()
		hugoDir := filepath.Join(fakeHome, ".hugo")
		if err := os.MkdirAll(hugoDir, 0o700); err != nil {
			t.Fatalf("mkdir .hugo: %v", err)
		}
		if err := os.WriteFile(filepath.Join(hugoDir, "hugo.db"), []byte("sqlite-secret"), 0o600); err != nil {
			t.Fatalf("write hugo.db: %v", err)
		}
		workDir := filepath.Join(fakeHome, "workspace", "skill-a")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatalf("mkdir workDir: %v", err)
		}

		args, err := runner.BuildBwrapArgs(runner.HostSandboxSpec{
			Command:        "python3",
			Args:           []string{"scripts/run.py"},
			WorkDir:        workDir,
			HomeDir:        fakeHome,
			DisableNetwork: true,
		})
		if err != nil {
			t.Fatalf("BuildBwrapArgs: %v", err)
		}
		joined := strings.Join(args, " ")
		for _, mustHave := range []string{
			"--die-with-parent",
			"--unshare-pid",
			"--new-session",
			"--unshare-net",
			"--ro-bind / /",
			"--dev /dev",
			"--proc /proc",
			"--tmpfs /tmp",
			"--bind " + workDir + " " + workDir,
			"--chdir " + workDir,
			"--tmpfs " + hugoDir,
			"-- python3 scripts/run.py",
		} {
			if !strings.Contains(joined, mustHave) {
				t.Errorf("bwrap args missing %q\nfull args: %v", mustHave, args)
			}
		}

		// Verify ~/.hugo mask appears AFTER --bind workDir so even overlapping dirs cannot expose hugo.db.
		bindIdx := strings.Index(joined, "--bind "+workDir)
		maskIdx := strings.Index(joined, "--tmpfs "+hugoDir)
		if maskIdx <= bindIdx {
			t.Fatalf("expected --tmpfs %s (%d) after --bind %s (%d)", hugoDir, maskIdx, workDir, bindIdx)
		}

		// When WorkDir lives inside ~/.hugo/skills/skill-a, --tmpfs ~/.hugo must precede --bind WorkDir
		// so ~/.hugo/hugo.db remains hidden while the skill's own directory stays mounted.
		nestedWorkDir := filepath.Join(hugoDir, "skills", "skill-a")
		if err := os.MkdirAll(nestedWorkDir, 0o755); err != nil {
			t.Fatalf("mkdir nestedWorkDir: %v", err)
		}
		nestedArgs, err := runner.BuildBwrapArgs(runner.HostSandboxSpec{
			Command: "python3",
			Args:    []string{"scripts/run.py"},
			WorkDir: nestedWorkDir,
			HomeDir: fakeHome,
		})
		if err != nil {
			t.Fatalf("BuildBwrapArgs(nested): %v", err)
		}
		nestedJoined := strings.Join(nestedArgs, " ")
		nestedMaskIdx := strings.Index(nestedJoined, "--tmpfs "+hugoDir)
		nestedBindIdx := strings.Index(nestedJoined, "--bind "+nestedWorkDir)
		if nestedMaskIdx < 0 || nestedBindIdx < 0 || nestedMaskIdx >= nestedBindIdx {
			t.Fatalf("expected --tmpfs %s (%d) BEFORE --bind %s (%d)\nargs: %v", hugoDir, nestedMaskIdx, nestedWorkDir, nestedBindIdx, nestedArgs)
		}

		// WorkDir == ~/.hugo must fail closed with ErrPathEscape.
		if _, err := runner.BuildBwrapArgs(runner.HostSandboxSpec{
			Command: "python3",
			Args:    []string{"scripts/run.py"},
			WorkDir: hugoDir,
			HomeDir: fakeHome,
		}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("WorkDir == ~/.hugo err = %v, want ErrPathEscape", err)
		}
	})

	t.Run("host_sandbox_required_fails_closed_when_bwrap_missing", func(t *testing.T) {
		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		workDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(workDir, "scripts"), 0o755); err != nil {
			t.Fatalf("mkdir scripts: %v", err)
		}
		scriptBody := "echo hi\n"
		if err := os.WriteFile(filepath.Join(workDir, "scripts", "hi.sh"), []byte(scriptBody), 0o755); err != nil {
			t.Fatalf("write hi.sh: %v", err)
		}

		idx := loader.NewIndex()
		sk, err := loader.LoadFiles("bwrap-test", []loader.InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: bwrap-test\ndescription: bwrap\n---\nBody\n")},
			{Path: "manifest.json", Content: []byte(`{"id":"` + testSkillID + `","scripts":[{"path":"scripts/hi.sh","runtime":"bash","description":"hi"}]}`)},
			{Path: "scripts/hi.sh", Content: []byte(scriptBody), Mode: 0o755},
		})
		if err != nil {
			t.Fatalf("LoadFiles: %v", err)
		}
		_ = idx.Add(sk)

		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		apprRepo := corefakes.NewMemorySkillScriptApprovalRepo(clk)
		_ = apprRepo.Record(ctx, ports.SkillScriptApproval{
			ID:           "01J0APPRBW0000000000000001",
			AccountID:    testAcctAcme,
			SkillID:      testSkillID,
			ScriptPath:   "scripts/hi.sh",
			ScriptSHA256: shaHex(scriptBody),
			Runtime:      ports.SkillScriptRuntimeBash,
			ApprovedBy:   "owner@acme.test",
		})

		r, err := runner.New(runner.Config{
			Resolver: &runner.IndexSkillResolver{
				AccountID: testAcctAcme,
				Index:     idx,
				Entries:   map[string]runner.IndexSkillEntry{"bwrap-test": {SkillID: testSkillID, WorkDir: workDir}},
			},
			ScriptApprovals: apprRepo,
			Policy:          allowAllPolicy(),
			Audit:           &recordingAuditSink{},
			HostSandboxMode: runner.HostSandboxRequired,
			LookPath: func(name string) (string, error) {
				return "", exec.ErrNotFound
			},
			GOOS:  "linux",
			Clock: clk,
		})
		if err != nil {
			t.Fatalf("runner.New: %v", err)
		}
		_, err = r.RunScript(ctx, ports.SkillScriptRequest{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      testRunID,
			SkillID:    testSkillID,
			ScriptPath: "scripts/hi.sh",
		})
		if !errors.Is(err, runner.ErrSandboxUnavailable) {
			t.Fatalf("missing bwrap err = %v, want ErrSandboxUnavailable", err)
		}
	})

	t.Run("timeout_kills_process_group_and_caps_output_and_scrubs_ambient_env", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix process-group kill test")
		}
		if _, err := exec.LookPath("bash"); err != nil {
			t.Skip("bash not available")
		}

		workDir := t.TempDir()
		scriptsDir := filepath.Join(workDir, "scripts")
		if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
			t.Fatalf("mkdir scripts: %v", err)
		}

		pidFile := filepath.Join(workDir, "child.pid")
		hangScript := fmt.Sprintf("#!/usr/bin/env bash\nsleep 30 &\necho $! > %q\nwait\n", pidFile)
		closedPipesHangScript := "#!/usr/bin/env bash\nexec >&- 2>&-\nsleep 30\n"
		spamScript := "#!/usr/bin/env bash\nhead -c 65536 /dev/zero | tr '\\0' 'A'\n"
		envCheckScript := "#!/usr/bin/env bash\necho \"AMBIENT=${HUGO_DATABASE_URL:-unset}\"\n"

		for name, body := range map[string]string{
			"hang.sh":        hangScript,
			"closed_hang.sh": closedPipesHangScript,
			"spam.sh":        spamScript,
			"env_check.sh":   envCheckScript,
		} {
			if err := os.WriteFile(filepath.Join(scriptsDir, name), []byte(body), 0o755); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}

		idx := loader.NewIndex()
		sk, err := loader.LoadFiles("host-ops", []loader.InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: host-ops\ndescription: host ops\n---\nBody\n")},
			{Path: "manifest.json", Content: []byte(`{"id":"` + testSkillID + `","scripts":[
				{"path":"scripts/hang.sh","runtime":"bash","description":"hang"},
				{"path":"scripts/closed_hang.sh","runtime":"bash","description":"closed pipes hang"},
				{"path":"scripts/spam.sh","runtime":"bash","description":"spam"},
				{"path":"scripts/env_check.sh","runtime":"bash","description":"env check"}
			]}`)},
			{Path: "scripts/hang.sh", Content: []byte(hangScript), Mode: 0o755},
			{Path: "scripts/closed_hang.sh", Content: []byte(closedPipesHangScript), Mode: 0o755},
			{Path: "scripts/spam.sh", Content: []byte(spamScript), Mode: 0o755},
			{Path: "scripts/env_check.sh", Content: []byte(envCheckScript), Mode: 0o755},
		})
		if err != nil {
			t.Fatalf("LoadFiles: %v", err)
		}
		_ = idx.Add(sk)

		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		apprRepo := corefakes.NewMemorySkillScriptApprovalRepo(ports.RealClock{})
		for i, item := range []struct{ p, body string }{
			{"scripts/hang.sh", hangScript},
			{"scripts/closed_hang.sh", closedPipesHangScript},
			{"scripts/spam.sh", spamScript},
			{"scripts/env_check.sh", envCheckScript},
		} {
			_ = apprRepo.Record(ctx, ports.SkillScriptApproval{
				ID:           fmt.Sprintf("01J0APPRHO000000000000000%d", i+1),
				AccountID:    testAcctAcme,
				SkillID:      testSkillID,
				ScriptPath:   item.p,
				ScriptSHA256: shaHex(item.body),
				Runtime:      ports.SkillScriptRuntimeBash,
				ApprovedBy:   "owner@acme.test",
			})
		}

		r, err := runner.New(runner.Config{
			Resolver: &runner.IndexSkillResolver{
				AccountID: testAcctAcme,
				Index:     idx,
				Entries:   map[string]runner.IndexSkillEntry{"host-ops": {SkillID: testSkillID, WorkDir: workDir}},
			},
			ScriptApprovals: apprRepo,
			Policy:          allowAllPolicy(),
			Audit:           &recordingAuditSink{},
			HostSandboxMode: runner.HostSandboxDirect,
			MaxOutputBytes:  1024,
			KillGracePeriod: 50 * time.Millisecond,
			BaseEnv: []string{
				"PATH=" + os.Getenv("PATH"),
				"HUGO_DATABASE_URL=postgres://leaked:secret@db/hugo",
				"AWS_SECRET_ACCESS_KEY=aws-secret-never-visible",
			},
		})
		if err != nil {
			t.Fatalf("runner.New: %v", err)
		}

		// 1. Timeout kills both parent bash and background `sleep 30` grandchild.
		hangRes, err := r.RunScript(ctx, ports.SkillScriptRequest{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      testRunID,
			SkillID:    testSkillID,
			ScriptPath: "scripts/hang.sh",
			Timeout:    250 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("RunScript(hang.sh) err: %v", err)
		}
		if !hangRes.TimedOut {
			t.Fatalf("expected TimedOut=true, got %+v", hangRes)
		}
		if rawPID, readErr := os.ReadFile(pidFile); readErr == nil {
			if childPID, parseErr := strconv.Atoi(strings.TrimSpace(string(rawPID))); parseErr == nil && childPID > 0 {
				if killErr := syscall.Kill(childPID, 0); !errors.Is(killErr, syscall.ESRCH) {
					_ = syscall.Kill(childPID, syscall.SIGKILL)
					t.Fatalf("expected grandchild pid %d to be dead (ESRCH), got %v", childPID, killErr)
				}
			}
		}

		// 1b. Script that closes stdout/stderr early still times out promptly.
		closedStart := time.Now()
		closedRes, err := r.RunScript(ctx, ports.SkillScriptRequest{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      testRunID,
			SkillID:    testSkillID,
			ScriptPath: "scripts/closed_hang.sh",
			Timeout:    200 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("RunScript(closed_hang.sh) err: %v", err)
		}
		if !closedRes.TimedOut {
			t.Fatalf("expected closed_hang.sh TimedOut=true, got %+v", closedRes)
		}
		if elapsed := time.Since(closedStart); elapsed > 2*time.Second {
			t.Fatalf("closed_hang.sh took %v, expected prompt timeout kill", elapsed)
		}

		// 2. Output cap truncates 64 KiB stream to <= 1024 bytes.
		spamRes, err := r.RunScript(ctx, ports.SkillScriptRequest{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      testRunID,
			SkillID:    testSkillID,
			ScriptPath: "scripts/spam.sh",
		})
		if err != nil {
			t.Fatalf("RunScript(spam.sh) err: %v", err)
		}
		if !spamRes.Truncated || len(spamRes.Stdout) > 1024 {
			t.Fatalf("expected Truncated=true and len<=1024, got truncated=%v len=%d", spamRes.Truncated, len(spamRes.Stdout))
		}

		// 3. Ambient daemon secrets are stripped from child env.
		envRes, err := r.RunScript(ctx, ports.SkillScriptRequest{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      testRunID,
			SkillID:    testSkillID,
			ScriptPath: "scripts/env_check.sh",
		})
		if err != nil {
			t.Fatalf("RunScript(env_check.sh) err: %v", err)
		}
		if strings.TrimSpace(envRes.Stdout) != "AMBIENT=unset" {
			t.Fatalf("ambient secret leaked into script env: %q", envRes.Stdout)
		}
	})

	t.Run("skill_local_venv_runs_pip_without_secrets_and_caches_venv", func(t *testing.T) {
		fix := newSkillBundleFixture(t)
		pyScript := "import pkg\nprint('venv-ok')\n"
		pySHA := shaHex(pyScript)
		manifest := loader.Manifest{
			ID:      testSkillID,
			Version: "1.0.0",
			Scripts: []loader.ScriptSpec{
				{
					Path:             "scripts/analyze.py",
					Runtime:          loader.RuntimePython3,
					Description:      "Run with skill-local venv",
					Secrets:          []string{"acme-crm-demo"},
					RequirementsFile: "scripts/requirements.txt",
				},
			},
		}
		fix.putSkill(t, testAcctAcme, testSkillID, "venv-skill", loader.SourceAuthored, testBotAtlas, manifest, map[string]string{
			"scripts/analyze.py":       pyScript,
			"scripts/requirements.txt": "requests==2.32.3\n",
		})

		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		_ = fix.approvals.Record(ctx, ports.SkillScriptApproval{
			ID:           "01J0APPRVN0000000000000001",
			AccountID:    testAcctAcme,
			SkillID:      testSkillID,
			ScriptPath:   "scripts/analyze.py",
			ScriptSHA256: pySHA,
			Runtime:      ports.SkillScriptRuntimePython3,
			ApprovedBy:   "owner@acme.test",
		})

		vaultFake := corefakes.NewMemoryCredentialVault(fix.clock)
		meta, _ := vaultFake.Create(ctx, ports.CredentialCreateRequest{
			Scope:        ports.CredentialScopeAccount,
			Name:         "acme-crm-demo",
			Kind:         ports.CredentialKindAPIToken,
			AllowedTools: []string{runner.SkillRunScriptToolName},
			CreatedBy:    "owner@acme.test",
			Payload:      map[string]string{"api_token": "tok_venv_secret"},
		})
		_ = vaultFake.SetBotGrants(ctx, meta.ID, []string{testBotAtlas}, "owner@acme.test")

		box := boxfake.NewBox(boxfake.WithBoxClock(boxfake.NewClock(fix.clock.Now())))
		box.ScriptExec(func(req ports.ExecRequest) bool {
			return len(req.Argv) >= 3 && req.Argv[0] == "python3" && req.Argv[1] == "-m" && req.Argv[2] == "venv"
		}, boxfake.ScriptedExec{ExitCode: 0})
		box.ScriptExec(func(req ports.ExecRequest) bool {
			return len(req.Argv) >= 2 && req.Argv[0] == ".venv/bin/pip" && req.Argv[1] == "install"
		}, boxfake.ScriptedExec{ExitCode: 0})
		box.ScriptExec(func(req ports.ExecRequest) bool {
			return len(req.Argv) >= 2 && req.Argv[0] == ".venv/bin/python3" && req.Argv[1] == "scripts/analyze.py"
		}, boxfake.ScriptedExec{
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("venv-ok\n")}},
			ExitCode: 0,
		})

		r, err := runner.New(runner.Config{
			Resolver:        fix.resolver,
			ScriptApprovals: fix.approvals,
			Policy:          allowAllPolicy(),
			Audit:           &recordingAuditSink{},
			Vault:           vaultFake,
			Box:             box,
			Clock:           fix.clock,
		})
		if err != nil {
			t.Fatalf("runner.New: %v", err)
		}

		res, err := r.RunScript(ctx, ports.SkillScriptRequest{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      testRunID,
			SkillID:    testSkillID,
			ScriptPath: "scripts/analyze.py",
		})
		if err != nil || res.Stdout != "venv-ok\n" {
			t.Fatalf("venv RunScript: res=%+v err=%v", res, err)
		}

		hist := box.ExecHistory()
		if len(hist) != 3 {
			t.Fatalf("expected 3 Box.Exec calls (venv, pip, python), got %d: %+v", len(hist), hist)
		}
		// Crucial security invariant: venv and pip install NEVER receive vaulted secrets in Env!
		if len(hist[0].Env) != 0 || len(hist[1].Env) != 0 {
			t.Fatalf("vaulted secrets must never be passed to venv/pip setup: venv=%v pip=%v", hist[0].Env, hist[1].Env)
		}
		if hist[2].Env["HUGO_SECRET_ACME_CRM_DEMO"] != "tok_venv_secret" {
			t.Fatalf("expected secret env on script execution call, got %v", hist[2].Env)
		}

		// Once .venv/bin/python3 exists in box, subsequent call skips venv/pip setup.
		_, _ = box.Files().Write(ctx, ports.FileWriteRequest{
			Path:          ".hugo/skills/venv-skill/.venv/bin/python3",
			Data:          []byte("#!/bin/sh\n"),
			Mode:          0o755,
			CreateParents: true,
		})
		if _, err := r.RunScript(ctx, ports.SkillScriptRequest{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      testRunID,
			SkillID:    testSkillID,
			ScriptPath: "scripts/analyze.py",
		}); err != nil {
			t.Fatalf("cached venv RunScript failed: %v", err)
		}
		if len(box.ExecHistory()) != 4 {
			t.Fatalf("expected cached venv to run only 1 additional Box.Exec (total 4), got %d", len(box.ExecHistory()))
		}
	})

	t.Run("audit_fail_closed_path_traversal_runtime_mismatch_always_asks_and_tenant_isolation", func(t *testing.T) {
		fix := newSkillBundleFixture(t)
		pyScript := "print('ok')\n"
		pySHA := shaHex(pyScript)
		manifest := loader.Manifest{
			ID:      testSkillID,
			Version: "1.0.0",
			Scripts: []loader.ScriptSpec{
				{
					Path:        "scripts/send_report.py",
					Runtime:     loader.RuntimePython3,
					Description: "Send report externally",
					ActionKinds: []string{"read", "send"},
				},
			},
		}
		fix.putSkill(t, testAcctAcme, testSkillID, "sender", loader.SourceAuthored, testBotAtlas, manifest, map[string]string{
			"scripts/send_report.py": pyScript,
		})

		acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)
		acmeCtx = runner.WithPolicyMode(acmeCtx, ports.PolicyModeFull)
		_ = fix.approvals.Record(acmeCtx, ports.SkillScriptApproval{
			ID:           "01J0APPRFC0000000000000001",
			AccountID:    testAcctAcme,
			SkillID:      testSkillID,
			ScriptPath:   "scripts/send_report.py",
			ScriptSHA256: pySHA,
			Runtime:      ports.SkillScriptRuntimePython3,
			ApprovedBy:   "owner@acme.test",
		})

		// 1. Fail-closed on audit failure (zero Box.Exec calls).
		box := boxfake.NewBox(boxfake.WithBoxClock(boxfake.NewClock(fix.clock.Now())))
		failingAudit := &recordingAuditSink{failErr: errors.New("disk full")}
		rFailAudit, err := runner.New(runner.Config{
			Resolver:        fix.resolver,
			ScriptApprovals: fix.approvals,
			Policy:          allowAllPolicy(),
			Audit:           failingAudit,
			Box:             box,
			Clock:           fix.clock,
		})
		if err != nil {
			t.Fatalf("runner.New: %v", err)
		}
		if _, err := rFailAudit.RunScript(acmeCtx, ports.SkillScriptRequest{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      testRunID,
			SkillID:    testSkillID,
			ScriptPath: "scripts/send_report.py",
		}); !errors.Is(err, audit.ErrAuditUnavailable) {
			t.Fatalf("failing audit err = %v, want audit.ErrAuditUnavailable", err)
		}
		if len(box.ExecHistory()) != 0 {
			t.Fatalf("Box.Exec must never run when audit fails, calls = %d", len(box.ExecHistory()))
		}

		// 2. AlwaysAsks declared actionKind (`send`) outranks `exec` even in full mode.
		polEngine := engine.New()
		apprSvc := ports.NewScriptedApprovals(ports.ApprovalAnswer{
			Kind:       ports.ApprovalAllowOnce,
			Allowed:    true,
			AnsweredBy: "user:owner@acme.test",
		})
		box.ScriptExec(func(req ports.ExecRequest) bool { return true }, boxfake.ScriptedExec{
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("sent\n")}},
			ExitCode: 0,
		})
		rStrict, err := runner.New(runner.Config{
			Resolver:        fix.resolver,
			ScriptApprovals: fix.approvals,
			Policy:          polEngine,
			Audit:           &recordingAuditSink{},
			Approvals:       apprSvc,
			Box:             box,
			Clock:           fix.clock,
		})
		if err != nil {
			t.Fatalf("runner.New(strict): %v", err)
		}
		if _, err := rStrict.RunScript(acmeCtx, ports.SkillScriptRequest{
			AccountID:  testAcctAcme,
			BotID:      testBotAtlas,
			RunID:      testRunID,
			SkillID:    testSkillID,
			ScriptPath: "scripts/send_report.py",
		}); err != nil {
			t.Fatalf("AlwaysAsks script after approval failed: %v", err)
		}
		if reqs := apprSvc.Requests(); len(reqs) != 1 || reqs[0].Decision.Kind != ports.ActionKindSend {
			t.Fatalf("expected strictest ActionKindSend on approval card, got %+v", reqs)
		}

		// 3. Path traversal, non-scripts/ path, undeclared script, runtime mismatch.
		for _, tc := range []struct {
			name string
			req  ports.SkillScriptRequest
			want error
		}{
			{
				name: "traversal",
				req:  ports.SkillScriptRequest{BotID: testBotAtlas, SkillID: testSkillID, ScriptPath: "scripts/../../etc/passwd"},
				want: ports.ErrPathEscape,
			},
			{
				name: "outside_scripts_dir",
				req:  ports.SkillScriptRequest{BotID: testBotAtlas, SkillID: testSkillID, ScriptPath: "references/notes.md"},
				want: ports.ErrPathEscape,
			},
			{
				name: "undeclared_script",
				req:  ports.SkillScriptRequest{BotID: testBotAtlas, SkillID: testSkillID, ScriptPath: "scripts/hidden.py"},
				want: runner.ErrUndeclaredScript,
			},
			{
				name: "runtime_mismatch",
				req:  ports.SkillScriptRequest{BotID: testBotAtlas, SkillID: testSkillID, ScriptPath: "scripts/send_report.py", Runtime: ports.SkillScriptRuntimeBash},
				want: runner.ErrRuntimeMismatch,
			},
			{
				name: "unattached_bot",
				req:  ports.SkillScriptRequest{BotID: testBotOther, SkillID: testSkillID, ScriptPath: "scripts/send_report.py"},
				want: ports.ErrNotFound,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := rStrict.RunScript(acmeCtx, tc.req); !errors.Is(err, tc.want) {
					t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
				}
			})
		}

		// 4. Cross-tenant isolation: globex cannot resolve or execute acme's skill (returns 404 ErrNotFound).
		globexCtx := ports.WithAccount(context.Background(), testAcctGlobex)
		if _, err := rStrict.RunScript(globexCtx, ports.SkillScriptRequest{
			BotID:      testBotAtlas,
			SkillID:    testSkillID,
			ScriptPath: "scripts/send_report.py",
		}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant RunScript err = %v, want ErrNotFound", err)
		}
	})
}

// Ensure io import is referenced if needed.
var _ io.Reader = (*bytes.Reader)(nil)
