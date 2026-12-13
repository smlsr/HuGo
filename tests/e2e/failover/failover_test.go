package failover_test

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/cloud/placement"
	routinescloud "github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	syncingest "github.com/hugo-ai/hugo/internal/sync/ingest"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestVerE2EFailover_AC1_HostKillCompanionTakeoverMemoryAndRoutineOnce verifies
// VER-E2E-FAILOVER AC-1 and Deliverable 1:
//   - Bot `atlas` uses placement `host_with_failover`.
//   - Host is killed abruptly mid-conversation while an in-flight run is active.
//   - Within 60 s (45 s lease TTL + deterministic activation), companion takes
//     over with fence=2, hydrates the exact same MEMORY.md and conversation
//     history from cloud, answers the next message through the cloud forwarder,
//     and increments OTel `hugo.lease.takeovers{reason="expiry"}` by exactly 1.
//   - Host's interrupted mid-conversation run transitions to `interrupted` with
//     a rerun approval card.
//   - A due scheduled routine (`morning-brief`) fires exactly once on the
//     companion even across repeated/concurrent scheduler ticks.
func TestVerE2EFailover_AC1_HostKillCompanionTakeoverMemoryAndRoutineOnce(t *testing.T) {
	c := newFailoverCluster(t)

	hostFence, turn1MsgCount := startHostConversationAndInFlightRun(t, c)
	c.logDrillOutcome(c.ctx, atlasBotID, hostInFlightRunID, "host_active")

	// Kill the host container mid-conversation and trigger failover past the 45 s TTL.
	simulatedElapsed := lease.DefaultLeaseTTL + time.Second
	if simulatedElapsed >= failoverSLA {
		t.Fatalf("simulated failover elapsed %s must stay under %s SLA", simulatedElapsed, failoverSLA)
	}
	outcome, wallElapsed := runFailoverToCompanion(t, c)
	c.logDrillOutcome(c.ctx, atlasBotID, hostInFlightRunID, "companion_takeover")

	if outcome.LeaseTransition.Lease.DeviceID != companionDeviceID {
		t.Fatalf("takeover holder = %q, want companion %q", outcome.LeaseTransition.Lease.DeviceID, companionDeviceID)
	}
	if outcome.LeaseTransition.Lease.Fence != hostFence+1 {
		t.Fatalf("takeover fence = %d, want %d", outcome.LeaseTransition.Lease.Fence, hostFence+1)
	}
	if !outcome.LeaseTransition.Takeover || outcome.LeaseTransition.Reason != lease.TakeoverReasonExpiry {
		t.Fatalf("takeover = (%v, %q), want (true, %q)",
			outcome.LeaseTransition.Takeover, outcome.LeaseTransition.Reason, lease.TakeoverReasonExpiry)
	}

	// Verify host's mid-conversation in-flight run was marked interrupted + rerun card posted.
	interruptedRun := c.cloudRun(hostInFlightRunID)
	if interruptedRun.Status != placement.RunStatusInterrupted {
		t.Fatalf("in-flight host run status = %q, want %q", interruptedRun.Status, placement.RunStatusInterrupted)
	}
	if len(outcome.InterruptedRuns) == 0 || outcome.InterruptedRuns[0].Action != placement.ActionRerunCardPosted {
		t.Fatalf("expected rerun approval card for interrupted chat run, got %+v", outcome.InterruptedRuns)
	}

	// Send the next message in the same conversation through the cloud forwarder.
	// TargetResolver must automatically route over the companion's yamux tunnel.
	answerStart := time.Now()
	turn2 := c.sendMessageThroughCloud(atlasBotID, failoverConvID, "What is our Q4 launch codename now?")
	answerElapsed := simulatedElapsed + wallElapsed + time.Since(answerStart)
	if answerElapsed >= failoverSLA {
		t.Fatalf("total failover + companion answer duration %s exceeded %s SLA", answerElapsed, failoverSLA)
	}
	if turn2.Status != http.StatusOK {
		t.Fatalf("companion turn 2 HTTP status = %d, want 200 (body=%s)", turn2.Status, string(turn2.Body))
	}
	if turn2.Target.DeviceID != companionDeviceID {
		t.Fatalf("turn 2 routed to %q, want companion %q", turn2.Target.DeviceID, companionDeviceID)
	}
	if turn2.ResponderDevice != companionDeviceID {
		t.Fatalf("turn 2 responder device = %q, want companion %q", turn2.ResponderDevice, companionDeviceID)
	}
	if !strings.Contains(turn2.ReplyText, memoryCodenameToken) {
		t.Fatalf("companion reply %q did not reference remembered memory codename %q", turn2.ReplyText, memoryCodenameToken)
	}
	c.logDrillOutcome(c.ctx, atlasBotID, turn2.RunID, "companion_answered")

	// Assert the companion model driver received BOTH the hydrated MEMORY.md
	// codename in System and the pre-failover conversation history in Messages.
	compReqs := c.companion.driver.Requests()
	if len(compReqs) == 0 {
		t.Fatalf("expected companion driver to handle turn 2")
	}
	lastReq := compReqs[len(compReqs)-1]
	if !strings.Contains(joinBlocksText(lastReq.System), memoryCodenameFact) {
		t.Fatalf("companion System prompt missing hydrated MEMORY.md fact %q", memoryCodenameFact)
	}
	if len(lastReq.Messages) < turn1MsgCount+1 {
		t.Fatalf("companion saw %d conversation messages, want at least %d (turn 1 history + turn 2 prompt)",
			len(lastReq.Messages), turn1MsgCount+1)
	}

	// Wait for companion's turn 2 messages (fence=2) to sync to cloud SQLite.
	wantCloudMsgs := turn1MsgCount + 2
	waitForCondition(t, 5*time.Second, "companion turn 2 messages synced to cloud", func() bool {
		return len(c.cloudMessages(failoverConvID)) >= wantCloudMsgs
	})

	// Verify OTel counter hugo.lease.takeovers incremented by exactly 1 with
	// zero entity IDs and valid service.version, and passes otel_assert.py.
	takeoverCounts, rm := c.collectLeaseTakeoverCounts()
	if takeoverCounts[lease.TakeoverReasonExpiry] != 1 {
		t.Fatalf("%s{reason=%q} = %d, want 1 (all=%v)",
			telemetry.MetricLeaseTakeovers, lease.TakeoverReasonExpiry,
			takeoverCounts[lease.TakeoverReasonExpiry], takeoverCounts)
	}
	if total := takeoverCounts[lease.TakeoverReasonExpiry] + takeoverCounts[lease.TakeoverReasonRelease] + takeoverCounts[lease.TakeoverReasonPin]; total != 1 {
		t.Fatalf("total %s = %d, want 1 (all=%v)", telemetry.MetricLeaseTakeovers, total, takeoverCounts)
	}
	c.verifyMetricsWithOtelAssert(rm)

	// Due routine (`morning-brief`, weekday 09:00 America/New_York = 14:00:00Z)
	// must fire exactly once on the companion across repeated and concurrent ticks.
	c.clock.Set(time.Date(2026, 12, 14, 14, 0, 5, 0, time.UTC))

	firstTick, err := c.scheduler.Tick(c.ctx)
	if err != nil {
		t.Fatalf("scheduler.Tick(1): %v", err)
	}
	if len(firstTick) != 1 || !firstTick[0].Claimed || !firstTick[0].Dispatched {
		t.Fatalf("first scheduler tick = %+v, want 1 claimed+dispatched morning-brief fire", firstTick)
	}
	if firstTick[0].DeviceID != companionDeviceID || firstTick[0].Fence != 2 {
		t.Fatalf("routine dispatched to (device=%q, fence=%d), want (%q, 2)",
			firstTick[0].DeviceID, firstTick[0].Fence, companionDeviceID)
	}

	// Repeat ticks and concurrent duplicate Dispatch attempts for the same minute
	// must all deduplicate cleanly via atomic fire_id ClaimFire.
	secondTick, err := c.scheduler.Tick(c.ctx)
	if err != nil {
		t.Fatalf("scheduler.Tick(2): %v", err)
	}
	if len(secondTick) != 0 {
		t.Fatalf("second scheduler tick fired %d duplicate routines, want 0", len(secondTick))
	}

	scheduledAt := time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC)
	dupRoutine := fire.Routine{
		ID:          morningBriefRoutineID,
		AccountID:   acmeAccountID,
		BotID:       atlasBotID,
		Name:        "morning-brief",
		Instruction: "Summarize overnight CRM leads and #ops highlights into a concise morning brief.",
		Enabled:     true,
		Retry:       "safe",
		Version:     1,
	}
	dupTrigger := fire.Trigger{
		ID:        morningBriefTriggerID,
		AccountID: acmeAccountID,
		RoutineID: morningBriefRoutineID,
		Kind:      fire.TriggerSchedule,
		Spec:      json.RawMessage(`{"cron":"0 9 * * 1-5","tz":"America/New_York","lateness_window":"1h"}`),
	}

	var wg sync.WaitGroup
	dupClaimed := make([]bool, 4)
	fireErrs := make([]error, 4)
	for i := range dupClaimed {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, fireErr := c.dispatcher.Fire(c.ctx, routinescloud.DispatchRequest{
				Routine:     dupRoutine,
				Trigger:     dupTrigger,
				ScheduledAt: scheduledAt,
			})
			fireErrs[idx] = fireErr
			if fireErr == nil && res.Claimed {
				dupClaimed[idx] = true
			}
		}(i)
	}
	wg.Wait()
	for i, claimed := range dupClaimed {
		if fireErrs[i] != nil {
			t.Fatalf("concurrent duplicate Fire[%d] returned unexpected error: %v", i, fireErrs[i])
		}
		if claimed {
			t.Fatalf("concurrent duplicate Fire[%d] unexpectedly claimed already-fired morning-brief", i)
		}
	}

	// Wait for companion to execute morning-brief over its live command inbox stream.
	waitForCondition(t, 5*time.Second, "companion executed due routine morning-brief once", func() bool {
		return c.companion.driver.RoutineCalls() == 1
	})
	if got := c.host.driver.RoutineCalls(); got != 0 {
		t.Fatalf("killed host executed %d routine runs, want 0", got)
	}
	if runs := c.cloudRoutineRuns(morningBriefRoutineID); len(runs) != 1 {
		t.Fatalf("cloud routine_runs count = %d, want exactly 1 (%+v)", len(runs), runs)
	}

	c.logDrillOutcome(c.ctx, atlasBotID, firstTick[0].FireID, "routine_fired_once")

	// Verify structured ver.ver_e2e_failover log schema and zero secret/content leakage.
	c.assertFailoverLogSchema(
		[]string{"host_active", "companion_takeover", "companion_answered", "routine_fired_once"},
		[]string{"What is our Q4 launch codename now?", "Confirm launch codename before maintenance.", ownerEmail},
	)
}

// TestVerE2EFailover_AC2_WakingHostStaleFenceEventsRejectedNoDuplicateMessages
// verifies VER-E2E-FAILOVER AC-2:
//   - After companion takes over at fence=2 and answers turn 2, the killed host
//     wakes up, reconnects its tunnel, and uploads buffered late events stamped
//     with the superseded fence=1 (a late duplicate message.created and a late
//     run.finished for the interrupted run).
//   - Cloud ingest rejects every stale-fence event (`reason="stale_fence"`),
//     advances AckSeq via tombstones so the outbox does not wedge, projects zero
//     duplicate or late messages into cloud `messages`, and preserves the
//     interrupted run's terminal `interrupted` status.
func TestVerE2EFailover_AC2_WakingHostStaleFenceEventsRejectedNoDuplicateMessages(t *testing.T) {
	c := newFailoverCluster(t)

	hostFence, _ := startHostConversationAndInFlightRun(t, c)
	outcome, _ := runFailoverToCompanion(t, c)
	compFence := outcome.LeaseTransition.Lease.Fence
	if compFence != hostFence+1 {
		t.Fatalf("companion fence = %d, want %d", compFence, hostFence+1)
	}

	// Companion answers turn 2 and syncs its fence=2 messages to cloud.
	turn2 := c.sendMessageThroughCloud(atlasBotID, failoverConvID, "Continue work on companion.")
	if turn2.Status != http.StatusOK || turn2.ResponderDevice != companionDeviceID {
		t.Fatalf("companion turn 2 failed: status=%d responder=%q", turn2.Status, turn2.ResponderDevice)
	}
	waitForCondition(t, 5*time.Second, "companion turn 2 messages synced to cloud", func() bool {
		return len(c.cloudMessages(failoverConvID)) >= 4
	})

	baselineMsgs := c.cloudMessages(failoverConvID)
	baselineCount := len(baselineMsgs)
	existingMsgID := baselineMsgs[len(baselineMsgs)-1].ID

	// Host wakes up and appends late events locally still stamped with stale fence=1.
	now := c.clock.Now()
	lateMsgID := "01J0LATE000000000000MSG001"
	staleMsgEnv, err := c.host.events.Append(c.ctx, eventlog.AppendRequest{
		BotID:          atlasBotID,
		ConversationID: failoverConvID,
		RunID:          hostInFlightRunID,
		Fence:          &hostFence,
		At:             now,
		Event: gen.MessageCreatedEvent{
			ID:             lateMsgID,
			Role:           "assistant",
			Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "STALE HOST LATE DUPLICATE REPLY"}},
			ConversationID: failoverConvID,
			RunID:          hostInFlightRunID,
			CreatedAt:      now.Format(time.RFC3339Nano),
		},
	})
	if err != nil {
		t.Fatalf("host append stale message.created: %v", err)
	}

	staleRunFinishEnv, err := c.host.events.Append(c.ctx, eventlog.AppendRequest{
		BotID:          atlasBotID,
		ConversationID: failoverConvID,
		RunID:          hostInFlightRunID,
		Fence:          &hostFence,
		At:             now,
		Event: gen.RunFinishedEvent{
			RunID:   hostInFlightRunID,
			Status:  "done",
			EndedAt: now.Format(time.RFC3339Nano),
		},
	})
	if err != nil {
		t.Fatalf("host append stale run.finished: %v", err)
	}

	// Host reconnects its real WebSocket + yamux tunnel; its outbox drains the
	// stale fence=1 batch directly into cloud sync ingest.
	c.connectHost()
	c.host.outbox.Notify()

	// Cloud ingest must advance AckSeq via sync.rejected.stale_fence tombstones
	// so the waking host's outbox does not retry indefinitely.
	waitForCondition(t, 5*time.Second, "waking host stale-fence events acked via tombstone", func() bool {
		return c.host.outbox.AckedSeq() >= staleRunFinishEnv.Seq
	})

	// Also verify direct IngestBatch rejection payload and replay idempotency
	// for both a brand-new late message ID and a duplicate replay of an existing message ID.
	staleDupData, err := json.Marshal(gen.MessageCreatedEvent{
		ID:             existingMsgID,
		Role:           "assistant",
		Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "STALE OVERWRITE ATTEMPT"}},
		ConversationID: failoverConvID,
		RunID:          hostInFlightRunID,
		CreatedAt:      now.Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("marshal stale dup message: %v", err)
	}
	staleNewData, err := json.Marshal(gen.MessageCreatedEvent{
		ID:             "01J0LATE000000000000MSG002",
		Role:           "assistant",
		Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "STALE SECOND LATE MESSAGE"}},
		ConversationID: failoverConvID,
		RunID:          hostInFlightRunID,
		CreatedAt:      now.Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("marshal stale new message: %v", err)
	}

	directSeq1 := staleRunFinishEnv.Seq + 1
	directSeq2 := staleRunFinishEnv.Seq + 2
	directBatch := syncingest.BatchRequest{
		DeviceID: hostDeviceID,
		Events: []gen.EventEnvelope{
			{
				AccountID:      acmeAccountID,
				DeviceID:       hostDeviceID,
				Seq:            directSeq1,
				BotID:          atlasBotID,
				ConversationID: failoverConvID,
				RunID:          hostInFlightRunID,
				Fence:          hostFence,
				Type:           string(gen.EventTypeMessageCreated),
				At:             now,
				Data:           staleDupData,
			},
			{
				AccountID:      acmeAccountID,
				DeviceID:       hostDeviceID,
				Seq:            directSeq2,
				BotID:          atlasBotID,
				ConversationID: failoverConvID,
				RunID:          hostInFlightRunID,
				Fence:          hostFence,
				Type:           string(gen.EventTypeMessageCreated),
				At:             now,
				Data:           staleNewData,
			},
		},
	}

	batchRes, err := c.ingestor.IngestBatch(c.ctx, directBatch)
	if err != nil {
		t.Fatalf("IngestBatch(stale fence): %v", err)
	}
	if batchRes.Accepted != 0 {
		t.Fatalf("stale batch Accepted = %d, want 0", batchRes.Accepted)
	}
	if len(batchRes.Rejected) != 2 {
		t.Fatalf("stale batch Rejected count = %d, want 2 (%+v)", len(batchRes.Rejected), batchRes.Rejected)
	}
	for _, rej := range batchRes.Rejected {
		if rej.Reason != syncingest.ReasonStaleFence {
			t.Fatalf("rejected reason = %q, want %q", rej.Reason, syncingest.ReasonStaleFence)
		}
		if rej.PresentedFence != hostFence || rej.CurrentFence != compFence {
			t.Fatalf("rejected fences = (presented=%d, current=%d), want (%d, %d)",
				rej.PresentedFence, rej.CurrentFence, hostFence, compFence)
		}
	}

	// Replaying the exact same stale batch is idempotent and yields zero accepted rows.
	replayRes, err := c.ingestor.IngestBatch(c.ctx, directBatch)
	if err != nil {
		t.Fatalf("IngestBatch(stale replay): %v", err)
	}
	if replayRes.Accepted != 0 {
		t.Fatalf("replayed stale batch Accepted = %d, want 0", replayRes.Accepted)
	}

	// Verify cloud messages table has zero duplicate or late stale-fence messages.
	afterMsgs := c.cloudMessages(failoverConvID)
	if len(afterMsgs) != baselineCount {
		t.Fatalf("cloud message count changed from %d to %d after stale upload: %v",
			baselineCount, len(afterMsgs), extractMessageTexts(afterMsgs))
	}
	for _, m := range afterMsgs {
		if m.ID == lateMsgID || m.ID == "01J0LATE000000000000MSG002" {
			t.Fatalf("stale-fence message %q leaked into cloud messages table", m.ID)
		}
		if strings.Contains(string(m.Blocks), "STALE ") {
			t.Fatalf("stale-fence content leaked into message %q: %s", m.ID, string(m.Blocks))
		}
	}

	// Verify stale run.finished did NOT clobber the interrupted status of hostInFlightRunID.
	if runRow := c.cloudRun(hostInFlightRunID); runRow.Status != placement.RunStatusInterrupted {
		t.Fatalf("interrupted run status = %q after stale run.finished, want %q", runRow.Status, placement.RunStatusInterrupted)
	}

	// Verify tombstone row was written for the outbox-drained stale message without
	// preserving stale message content.
	var tombType string
	var tombPayload string
	if err := c.db.WithContext(c.ctx).
		Table("device_events").
		Select("type, payload").
		Where("account_id = ? AND device_id = ? AND seq = ?", acmeAccountID, hostDeviceID, staleMsgEnv.Seq).
		Row().Scan(&tombType, &tombPayload); err != nil {
		t.Fatalf("query stale tombstone seq=%d: %v", staleMsgEnv.Seq, err)
	}
	if tombType != syncingest.EventTypeRejectedStaleFence {
		t.Fatalf("device_events seq=%d type = %q, want %q", staleMsgEnv.Seq, tombType, syncingest.EventTypeRejectedStaleFence)
	}
	if strings.Contains(tombPayload, "STALE HOST LATE DUPLICATE REPLY") {
		t.Fatalf("stale tombstone leaked rejected message content: %s", tombPayload)
	}

	// Cross-tenant negative check: acme device submitting a globex-scoped envelope fails closed.
	crossTenantBatch := syncingest.BatchRequest{
		DeviceID: hostDeviceID,
		Events: []gen.EventEnvelope{
			{
				AccountID: globexAccountID,
				DeviceID:  hostDeviceID,
				Seq:       directSeq2 + 1,
				BotID:     atlasBotID,
				Fence:     compFence,
				Type:      string(gen.EventTypeMessageCreated),
				At:        now,
				Data:      staleNewData,
			},
		},
	}
	if _, err := c.ingestor.IngestBatch(c.ctx, crossTenantBatch); !errors.Is(err, ports.ErrConflict) && !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant IngestBatch err = %v, want ErrConflict or ErrNotFound", err)
	}

	c.logDrillOutcome(c.ctx, atlasBotID, hostInFlightRunID, "stale_fence_rejected")
	c.assertFailoverLogSchema([]string{"stale_fence_rejected"}, []string{"STALE HOST LATE DUPLICATE REPLY"})
}

// TestVerE2EFailover_AC3_VerifyFailoverFacetAndSeededStackContract verifies
// VER-E2E-FAILOVER AC-3 (`make test FACET=failover` contract on the seeded
// stack: testplan matrix, Q5/E2E-06 catalogs, seed manifests, and optional live
// ingress health check when HUGO_STACK_URL is set).
func TestVerE2EFailover_AC3_VerifyFailoverFacetAndSeededStackContract(t *testing.T) {
	root := repoRootDir(t)

	// 1. Verify tests/plan/runner/matrix.yaml registers the failover facet cleanly.
	matrixBytes, err := os.ReadFile(filepath.Join(root, "tests", "plan", "runner", "matrix.yaml"))
	if err != nil {
		t.Fatalf("read matrix.yaml: %v", err)
	}
	matrixText := string(matrixBytes)
	for _, want := range []string{
		"name: failover",
		"command: go test ./tests/e2e/failover/...",
		"owner_ticket: VER-E2E-FAILOVER",
	} {
		if !strings.Contains(matrixText, want) {
			t.Fatalf("tests/plan/runner/matrix.yaml missing %q", want)
		}
	}

	// 2. Verify Q5 acceptance query and E2E-06 failover scenario reference this drill.
	queriesBytes, err := os.ReadFile(filepath.Join(root, "tests", "plan", "cases", "acceptance", "queries.yaml"))
	if err != nil {
		t.Fatalf("read queries.yaml: %v", err)
	}
	if !strings.Contains(string(queriesBytes), "go test ./tests/e2e/failover/...") {
		t.Fatalf("tests/plan/cases/acceptance/queries.yaml missing failover Q5 command")
	}

	e2eBytes, err := os.ReadFile(filepath.Join(root, "tests", "plan", "cases", "e2e", "scenarios.yaml"))
	if err != nil {
		t.Fatalf("read scenarios.yaml: %v", err)
	}
	if !strings.Contains(string(e2eBytes), "E2E-06") {
		t.Fatalf("tests/plan/cases/e2e/scenarios.yaml missing E2E-06 Failover scenario")
	}

	// 3. Verify canonical seeded entities align with seed/manifests/*.yaml.
	manifestChecks := []struct {
		file  string
		needs []string
	}{
		{"seed/manifests/210-devices.yaml", []string{hostDeviceID, companionDeviceID, "acme-host-01", "acme-companion-01"}},
		{"seed/manifests/220-computers.yaml", []string{companionComputerID, "Atlas box", companionDeviceID}},
		{"seed/manifests/110-bots.yaml", []string{atlasBotID, acmeAccountID, "name: atlas"}},
		{"seed/manifests/140-routines.yaml", []string{morningBriefRoutineID, morningBriefTriggerID, "name: morning-brief"}},
		{"seed/manifests/160-memory.yaml", []string{atlasBotID, "path: MEMORY.md", "path: shared/MEMORY.md"}},
	}
	for _, mc := range manifestChecks {
		raw, readErr := os.ReadFile(filepath.Join(root, mc.file))
		if readErr != nil {
			t.Fatalf("read %s: %v", mc.file, readErr)
		}
		text := string(raw)
		for _, needle := range mc.needs {
			if !strings.Contains(text, needle) {
				t.Fatalf("%s missing expected seeded entry %q", mc.file, needle)
			}
		}
	}

	// 4. When pointed at a running seeded stack (e.g. https://hugo.localtest.me),
	// probe /api/v1/healthz and verify buildinfo version/commit stamping.
	if stackURL := strings.TrimSpace(os.Getenv("HUGO_STACK_URL")); stackURL != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(stackURL, "/")+"/api/v1/healthz", nil)
		if reqErr != nil {
			t.Fatalf("build healthz request: %v", reqErr)
		}
		resp, doErr := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if doErr != nil {
			t.Fatalf("probe %s/api/v1/healthz: %v", stackURL, doErr)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s/api/v1/healthz status = %d, want 200", stackURL, resp.StatusCode)
		}
		if gotVer := strings.TrimSpace(resp.Header.Get("X-Hugo-Version")); gotVer == "" {
			t.Fatalf("%s/api/v1/healthz missing X-Hugo-Version header", stackURL)
		}
	}
}

// TestVerE2EFailover_AC4_ListDrillChecksAndNoForbiddenImports satisfies
// VER-E2E-FAILOVER AC-4 (`go test ./tests/e2e/failover/... -run List`) and
// NFR-1 from a clean checkout without requiring Docker or external services.
func TestVerE2EFailover_AC4_ListDrillChecksAndNoForbiddenImports(t *testing.T) {
	checks := []string{
		"AC1:host_kill_companion_takeover_within_60s_same_memory_takeovers_counter_routine_once",
		"AC2:waking_host_stale_fence_events_rejected_no_duplicate_messages",
		"AC3:verify_failover_facet_and_seeded_stack_contract",
		"AC4:list_drill_checks_and_nfr1_compliance",
		"HANDBACK:host_returns_does_not_grab_lease_until_release",
		"HANDBACK:host_only_placement_refuses_failover",
		"HANDBACK:explicit_pin_handback_to_host",
	}
	if len(checks) != 7 {
		t.Fatalf("expected 7 failover drill checks, got %d", len(checks))
	}
	if strings.TrimSpace(buildinfo.FullVersion()) == "" {
		t.Fatalf("buildinfo.FullVersion() must not be empty")
	}

	// NFR-1 static compliance scan across tests/e2e/failover/*.go.
	dir := filepath.Join(repoRootDir(t), "tests", "e2e", "failover")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}

	forbiddenImportPrefixes := []string{
		"github.com/DataDog/",
		"gopkg.in/DataDog/",
		"github.com/prometheus/",
		"github.com/cactus/go-statsd-client",
		"github.com/smira/go-statsd",
	}
	forbiddenCodePatterns := []string{
		"if role ==",
		"if role !=",
		"time.Sleep(",
	}

	fset := token.NewFileSet()
	var goFileCount int
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		goFileCount++
		fullPath := filepath.Join(dir, entry.Name())
		parsed, parseErr := parser.ParseFile(fset, fullPath, nil, parser.ImportsOnly)
		if parseErr != nil {
			t.Fatalf("parse imports of %s: %v", entry.Name(), parseErr)
		}
		for _, imp := range parsed.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			for _, prefix := range forbiddenImportPrefixes {
				if strings.HasPrefix(importPath, prefix) {
					t.Fatalf("%s imports forbidden vendor telemetry package %q", entry.Name(), importPath)
				}
			}
		}

		raw, readErr := os.ReadFile(fullPath)
		if readErr != nil {
			t.Fatalf("read %s: %v", entry.Name(), readErr)
		}
		src := string(raw)
		if entry.Name() == "failover_test.go" {
			idx := strings.Index(src, "func TestVerE2EFailover_AC4_ListDrillChecksAndNoForbiddenImports")
			if idx >= 0 {
				src = src[:idx]
			}
		}
		for _, pat := range forbiddenCodePatterns {
			if strings.Contains(src, pat) {
				t.Fatalf("%s contains forbidden pattern %q", entry.Name(), pat)
			}
		}
	}
	if goFileCount < 3 {
		t.Fatalf("expected at least 3 Go files in tests/e2e/failover, found %d", goFileCount)
	}
	for _, chk := range checks {
		t.Logf("failover-drill-check: %s", chk)
	}
}
