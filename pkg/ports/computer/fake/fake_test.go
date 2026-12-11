package fake_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/computer/fake"
)

// TestAC2_FakePathEscapeReturnsErrPathEscape verifies AC-2:
// Given Exec with a path outside the home directory in Files.Write, when called on the fake,
// then it returns ports.ErrPathEscape.
func TestAC2_FakePathEscapeReturnsErrPathEscape(t *testing.T) {
	ctx := context.Background()
	box := fake.NewBox()

	escapePaths := []struct {
		name string
		path string
	}{
		{name: "relative_parent_traversal", path: "../../etc/passwd"},
		{name: "nested_parent_traversal", path: "workspace/../../../etc/shadow"},
		{name: "absolute_outside_home", path: "/etc/passwd"},
		{name: "sibling_prefix_spoof", path: "/home/hugo-other/secret.txt"},
		{name: "home_root_file_write", path: "/home/hugo"},
		{name: "null_byte", path: "workspace/bad\x00name"},
		{name: "backslash_escape", path: `..\..\etc\passwd`},
	}

	for _, tc := range escapePaths {
		t.Run("files_write_"+tc.name, func(t *testing.T) {
			if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
				Path: tc.path,
				Data: []byte("malicious"),
			}); !errors.Is(err, ports.ErrPathEscape) {
				t.Fatalf("Files().Write(%q) err = %v, want %v", tc.path, err, ports.ErrPathEscape)
			}
		})
	}

	t.Run("files_read_and_stat_and_delete_escape", func(t *testing.T) {
		if _, err := box.Files().Read(ctx, ports.FileReadRequest{Path: "../../etc/passwd"}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Files().Read escape err = %v, want %v", err, ports.ErrPathEscape)
		}
		if _, err := box.Files().Stat(ctx, ports.FileStatRequest{Path: "/etc/passwd"}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Files().Stat escape err = %v, want %v", err, ports.ErrPathEscape)
		}
		if _, err := box.Files().Delete(ctx, ports.FileDeleteRequest{Path: "../outside"}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Files().Delete escape err = %v, want %v", err, ports.ErrPathEscape)
		}
		if _, err := box.Files().List(ctx, ports.FileListRequest{Path: "/etc"}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Files().List escape err = %v, want %v", err, ports.ErrPathEscape)
		}
	})

	t.Run("symlink_escape", func(t *testing.T) {
		if err := box.AddSymlink("workspace/escape-link", "/etc"); err != nil {
			t.Fatalf("AddSymlink() err = %v", err)
		}
		if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
			Path: "workspace/escape-link/passwd",
			Data: []byte("nope"),
		}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Files().Write through escaping symlink err = %v, want %v", err, ports.ErrPathEscape)
		}
		if _, err := box.Files().Read(ctx, ports.FileReadRequest{
			Path: "workspace/escape-link/passwd",
		}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Files().Read through escaping symlink err = %v, want %v", err, ports.ErrPathEscape)
		}
		// Symlink pointing outside /home/hugo and traversing back in must still be rejected.
		if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
			Path: "workspace/escape-link/../home/hugo/workspace/bounced.txt",
			Data: []byte("nope"),
		}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Files().Write bouncing out and back via absolute symlink err = %v, want %v", err, ports.ErrPathEscape)
		}
		if err := box.AddSymlink("workspace/rel-bounce", "../../home/hugo/workspace/bounced.txt"); err != nil {
			t.Fatalf("AddSymlink(rel-bounce) err = %v", err)
		}
		if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
			Path: "workspace/rel-bounce",
			Data: []byte("nope"),
		}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Files().Write bouncing out and back via relative symlink err = %v, want %v", err, ports.ErrPathEscape)
		}
		// Symlink to home root followed by ".." escapes home.
		if err := box.AddSymlink("workspace/home-link", ports.BoxHomeDir); err != nil {
			t.Fatalf("AddSymlink(home-link) err = %v", err)
		}
		if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
			Path: "workspace/home-link/../etc/passwd",
			Data: []byte("nope"),
		}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Files().Write across home-link/.. err = %v, want %v", err, ports.ErrPathEscape)
		}
		// Symlink cycle must fail with ErrPathEscape.
		if err := box.AddSymlink("workspace/cycle-a", "cycle-b"); err != nil {
			t.Fatalf("AddSymlink(cycle-a) err = %v", err)
		}
		if err := box.AddSymlink("workspace/cycle-b", "cycle-a"); err != nil {
			t.Fatalf("AddSymlink(cycle-b) err = %v", err)
		}
		if _, err := box.Files().Read(ctx, ports.FileReadRequest{Path: "workspace/cycle-a"}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Files().Read on symlink cycle err = %v, want %v", err, ports.ErrPathEscape)
		}
	})

	t.Run("exec_cwd_escape", func(t *testing.T) {
		for _, badCwd := range []string{"../../etc", "/etc", "/home/hugo2"} {
			ch := make(chan ports.ExecChunk, 4)
			_, err := box.Exec(ctx, ports.ExecRequest{
				Argv: []string{"pwd"},
				Cwd:  badCwd,
			}, ch)
			if !errors.Is(err, ports.ErrPathEscape) {
				t.Fatalf("Exec(Cwd=%q) err = %v, want %v", badCwd, err, ports.ErrPathEscape)
			}
			// Channel must be closed even on error.
			if _, ok := <-ch; ok {
				t.Fatalf("Exec(Cwd=%q) left output channel open on error", badCwd)
			}
		}
	})

	t.Run("nothing_written_to_vfs", func(t *testing.T) {
		ls, err := box.Files().List(ctx, ports.FileListRequest{Path: ports.BoxHomeDir, Recursive: true})
		if err != nil {
			t.Fatalf("Files().List() err = %v", err)
		}
		for _, entry := range ls.Entries {
			if !entry.IsDir {
				t.Fatalf("unexpected file written during escape attempts: %+v", entry)
			}
		}
	})
}

// TestAC3_ContractTypesAndWireJSON verifies AC-3 contract invariants:
// JSON-RPC 2.0 request/result structs serialize cleanly and secrets (Spec.BoxToken) are never serialized.
func TestAC3_ContractTypesAndWireJSON(t *testing.T) {
	spec := ports.Spec{
		ComputerID: "comp-01",
		BotID:      "bot-atlas",
		Size:       ports.ComputerSizeStandard,
		Region:     "us-east",
		Image:      "registry.hugo.example/computer:0.1.0",
		BoxToken:   "super-secret-box-token",
		Timezone:   "America/New_York",
		Labels:     map[string]string{"account": "acme"},
	}
	rawSpec, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("json.Marshal(Spec) err = %v", err)
	}
	if strings.Contains(string(rawSpec), "super-secret-box-token") {
		t.Fatalf("Spec JSON leaked BoxToken: %s", string(rawSpec))
	}

	params, err := json.Marshal(ports.ExecRequest{
		Argv:      []string{"echo", "hello"},
		Cwd:       "workspace",
		Env:       map[string]string{"FOO": "bar"},
		TimeoutMs: 5000,
	})
	if err != nil {
		t.Fatalf("json.Marshal(ExecRequest) err = %v", err)
	}
	strID := ports.NewBoxRPCStringID("req-1")
	rpcReq := ports.BoxRPCRequest{
		JSONRPC: ports.BoxRPCVersion,
		ID:      &strID,
		Method:  ports.BoxMethodExec,
		Params:  params,
	}
	wire, err := json.Marshal(rpcReq)
	if err != nil {
		t.Fatalf("json.Marshal(BoxRPCRequest) err = %v", err)
	}
	var decoded ports.BoxRPCRequest
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(BoxRPCRequest) err = %v", err)
	}
	if decoded.JSONRPC != "2.0" || decoded.Method != ports.BoxMethodExec || decoded.ID == nil || !decoded.ID.Equal(strID) || decoded.ID.String() != "req-1" {
		t.Fatalf("decoded BoxRPCRequest = %+v", decoded)
	}

	// JSON-RPC 2.0 numeric ID and notification (omitted id).
	numID := ports.NewBoxRPCNumberID(42)
	numReq := ports.BoxRPCRequest{JSONRPC: ports.BoxRPCVersion, ID: &numID, Method: ports.BoxMethodHealthGet}
	numWire, err := json.Marshal(numReq)
	if err != nil || !strings.Contains(string(numWire), `"id":42`) {
		t.Fatalf("numeric BoxRPCRequest wire = (%s, %v)", string(numWire), err)
	}
	var decodedNum ports.BoxRPCRequest
	if err := json.Unmarshal(numWire, &decodedNum); err != nil || decodedNum.ID == nil || !decodedNum.ID.Equal(numID) {
		t.Fatalf("unmarshaled numeric BoxRPCRequest = (%+v, %v)", decodedNum, err)
	}

	notifWire, err := json.Marshal(ports.BoxRPCRequest{JSONRPC: ports.BoxRPCVersion, Method: ports.BoxMethodExec})
	if err != nil || strings.Contains(string(notifWire), `"id"`) {
		t.Fatalf("notification BoxRPCRequest must omit id: (%s, %v)", string(notifWire), err)
	}

	// JSON-RPC 2.0 response must always include "id", emitting "id":null when unset/unknown.
	rpcErr := &ports.BoxRPCError{Code: ports.BoxRPCErrorPathEscape, Message: "path escape"}
	if !strings.Contains(rpcErr.Error(), "path escape") {
		t.Fatalf("BoxRPCError.Error() = %q", rpcErr.Error())
	}
	parseErrResp := ports.BoxRPCResponse{JSONRPC: ports.BoxRPCVersion, Error: rpcErr}
	respWire, err := json.Marshal(parseErrResp)
	if err != nil || !strings.Contains(string(respWire), `"id":null`) {
		t.Fatalf("BoxRPCResponse with zero ID must emit id:null, got (%s, %v)", string(respWire), err)
	}
	var decodedResp ports.BoxRPCResponse
	if err := json.Unmarshal(respWire, &decodedResp); err != nil || !decodedResp.ID.IsNull() {
		t.Fatalf("unmarshaled null-id BoxRPCResponse = (%+v, %v)", decodedResp, err)
	}

	// Non-string/number/null IDs must be rejected on unmarshal.
	for _, bad := range []string{`{"jsonrpc":"2.0","id":true}`, `{"jsonrpc":"2.0","id":{}}`, `{"jsonrpc":"2.0","id":[]}`} {
		var r ports.BoxRPCResponse
		if err := json.Unmarshal([]byte(bad), &r); err == nil {
			t.Fatalf("expected error unmarshaling invalid JSON-RPC id %s", bad)
		}
	}
}

func TestFakeProvider_IdleTimerWithFakeClock(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	clk := fake.NewClock(start)
	prov := fake.NewProvider(
		fake.WithClock(clk),
		fake.WithIdleTimeout(15*time.Minute),
	)

	ref, err := prov.Create(ctx, ports.Spec{
		ComputerID: "comp-idle",
		BotID:      "bot-atlas",
		Size:       ports.ComputerSizeSmall,
		Labels:     map[string]string{"account": "acme"},
	})
	if err != nil {
		t.Fatalf("Create() err = %v", err)
	}

	// Activity at 10m resets the 15m idle timer.
	clk.Advance(10 * time.Minute)
	box, err := prov.Box(*ref)
	if err != nil {
		t.Fatalf("Box() err = %v", err)
	}
	if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
		Path: "workspace/ping.txt",
		Data: []byte("alive"),
	}); err != nil {
		t.Fatalf("Write() err = %v", err)
	}

	// At t=20m (10m since last write), machine must still be running.
	clk.Advance(10 * time.Minute)
	st, err := prov.State(ctx, *ref)
	if err != nil {
		t.Fatalf("State() err = %v", err)
	}
	if st != ports.StateRunning {
		t.Fatalf("State() at 10m idle = %q, want running", st)
	}

	// Open a screen viewer: active viewer must prevent idle sleep even past 15m.
	sess, err := box.Screen().Open(ctx, ports.ScreenOpenRequest{
		BotID:      "bot-atlas",
		Mode:       ports.ScreenModeBrowser,
		Capability: ports.ScreenCapabilityView,
	})
	if err != nil {
		t.Fatalf("Screen().Open() err = %v", err)
	}
	clk.Advance(20 * time.Minute)
	st, err = prov.State(ctx, *ref)
	if err != nil {
		t.Fatalf("State() with active viewer err = %v", err)
	}
	if st != ports.StateRunning {
		t.Fatalf("State() with active viewer = %q, want running", st)
	}

	// Revoke viewer: full 15m idle window must restart from revoke time.
	if err := box.Screen().Revoke(ctx, ports.ScreenRevokeRequest{SessionID: sess.SessionID}); err != nil {
		t.Fatalf("Screen().Revoke() err = %v", err)
	}
	clk.Advance(14*time.Minute + 59*time.Second)
	st, err = prov.State(ctx, *ref)
	if err != nil {
		t.Fatalf("State() at 14m59s after revoke err = %v", err)
	}
	if st != ports.StateRunning {
		t.Fatalf("State() at 14m59s after revoke = %q, want running", st)
	}
	clk.Advance(time.Second)
	st, err = prov.State(ctx, *ref)
	if err != nil {
		t.Fatalf("State() after idle timeout err = %v", err)
	}
	if st != ports.StateStopped {
		t.Fatalf("State() after 15m idle = %q, want stopped", st)
	}

	// Calling Endpoint or Box RPC on stopped machine fails with ErrComputerNotRunning.
	if _, err := prov.Endpoint(ctx, *ref); !errors.Is(err, ports.ErrComputerNotRunning) {
		t.Fatalf("Endpoint() while stopped err = %v, want %v", err, ports.ErrComputerNotRunning)
	}
	if _, err := box.Health(ctx); !errors.Is(err, ports.ErrComputerNotRunning) {
		t.Fatalf("Box.Health() while stopped err = %v, want %v", err, ports.ErrComputerNotRunning)
	}

	// Start wakes it back up and preserves files.
	if err := prov.Start(ctx, *ref); err != nil {
		t.Fatalf("Start() err = %v", err)
	}
	rd, err := box.Files().Read(ctx, ports.FileReadRequest{Path: "workspace/ping.txt"})
	if err != nil || string(rd.Data) != "alive" {
		t.Fatalf("Read() after wake = (%+v, %v), want (alive, nil)", rd, err)
	}
}

func TestFakeProvider_AlwaysOnAndListAndErrors(t *testing.T) {
	ctx := context.Background()
	clk := fake.NewClock(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
	prov := fake.NewProvider(
		fake.WithClock(clk),
		fake.WithIdleTimeout(15*time.Minute),
	)

	alwaysOnRef, err := prov.Create(ctx, ports.Spec{
		ComputerID: "comp-always",
		Size:       ports.ComputerSizeLarge,
		Labels:     map[string]string{"account": "acme", "always_on": "true"},
	})
	if err != nil {
		t.Fatalf("Create(always_on) err = %v", err)
	}
	clk.Advance(2 * time.Hour)
	st, err := prov.State(ctx, *alwaysOnRef)
	if err != nil || st != ports.StateRunning {
		t.Fatalf("always_on State() = (%q, %v), want (running, nil)", st, err)
	}

	list, err := prov.List(ctx, map[string]string{"account": "acme"})
	if err != nil || len(list) != 1 || list[0].Ref.ProviderRef != alwaysOnRef.ProviderRef {
		t.Fatalf("List(account=acme) = (%+v, %v)", list, err)
	}
	empty, err := prov.List(ctx, map[string]string{"account": "globex"})
	if err != nil || len(empty) != 0 {
		t.Fatalf("List(account=globex) = (%+v, %v), want empty", empty, err)
	}

	prov.SetRateLimited(true)
	if _, err := prov.Create(ctx, ports.Spec{ComputerID: "c2"}); !errors.Is(err, ports.ErrProviderRateLimited) {
		t.Fatalf("Create() while rate limited err = %v, want %v", err, ports.ErrProviderRateLimited)
	}
	prov.SetRateLimited(false)

	prov.SetAvailable(false)
	if _, err := prov.Create(ctx, ports.Spec{ComputerID: "c3"}); !errors.Is(err, ports.ErrProviderUnavailable) {
		t.Fatalf("Create() while unavailable err = %v, want %v", err, ports.ErrProviderUnavailable)
	}
}

func TestFakeBox_ScriptedExecTimeoutAndCancel(t *testing.T) {
	ctx := context.Background()
	clk := fake.NewClock(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
	box := fake.NewBox(fake.WithBoxClock(clk))

	box.ScriptExec(fake.MatchCommand("deploy"), fake.ScriptedExec{
		Chunks: []ports.ExecChunk{
			{Stream: ports.ExecStreamStdout, Data: []byte("step 1\n")},
			{Stream: ports.ExecStreamStderr, Data: []byte("warn\n")},
			{Stream: ports.ExecStreamStdout, Data: []byte("done\n")},
		},
		ExitCode: 0,
	})

	ch := make(chan ports.ExecChunk, 8)
	res, err := box.Exec(ctx, ports.ExecRequest{Argv: []string{"deploy", "--dry-run"}}, ch)
	if err != nil {
		t.Fatalf("scripted Exec err = %v", err)
	}
	if res.ExitCode != 0 || res.TimedOut {
		t.Fatalf("ExecResult = %+v, want exit 0 not timed out", res)
	}
	var got []ports.ExecChunk
	for c := range ch {
		got = append(got, c)
	}
	if len(got) != 3 || string(got[1].Data) != "warn\n" || got[1].Stream != ports.ExecStreamStderr {
		t.Fatalf("unexpected chunks: %+v", got)
	}

	// Deterministic timeout using fake clock.
	box.ScriptExec(fake.MatchArgv("sleep", "60"), fake.ScriptedExec{
		Delay:    60 * time.Second,
		ExitCode: 0,
	})
	done := make(chan *ports.ExecResult, 1)
	errCh := make(chan error, 1)
	go func() {
		r, e := box.Exec(ctx, ports.ExecRequest{
			Argv:      []string{"sleep", "60"},
			TimeoutMs: 1000,
		}, nil)
		done <- r
		errCh <- e
	}()
	// Wait until both delay and timeout timers are registered on the fake clock.
	for clk.PendingTimers() < 2 {
		time.Sleep(time.Millisecond)
	}
	clk.Advance(time.Second)

	if err := <-errCh; err != nil {
		t.Fatalf("timed-out Exec err = %v", err)
	}
	tr := <-done
	if tr == nil || !tr.TimedOut {
		t.Fatalf("ExecResult = %+v, want TimedOut=true", tr)
	}

	if len(box.ExecHistory()) != 2 {
		t.Fatalf("ExecHistory len = %d, want 2", len(box.ExecHistory()))
	}
}

func TestFakeBox_BrowserThrottleAndScreenLeaseInput(t *testing.T) {
	ctx := context.Background()
	clk := fake.NewClock(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
	box := fake.NewBox(fake.WithBoxClock(clk))

	// Two bots get separate browser profiles and PIDs.
	b1, err := box.Browser().Ensure(ctx, ports.BrowserEnsureRequest{BotID: "atlas"})
	if err != nil {
		t.Fatalf("Ensure(atlas) err = %v", err)
	}
	b2, err := box.Browser().Ensure(ctx, ports.BrowserEnsureRequest{BotID: "scout"})
	if err != nil {
		t.Fatalf("Ensure(scout) err = %v", err)
	}
	if b1.ProfileDir == b2.ProfileDir || b1.PID == b2.PID {
		t.Fatalf("bots must have isolated profiles and PIDs: %+v vs %+v", b1, b2)
	}

	// First restart succeeds; second within 10m is throttled; after 10m succeeds again.
	r1, err := box.Browser().Restart(ctx, ports.BrowserRestartRequest{BotID: "atlas", Reason: "hung"})
	if err != nil || !r1.Restarted || r1.Throttled {
		t.Fatalf("first Restart = (%+v, %v)", r1, err)
	}
	clk.Advance(5 * time.Minute)
	r2, err := box.Browser().Restart(ctx, ports.BrowserRestartRequest{BotID: "atlas", Reason: "hung_again"})
	if err != nil || r2.Restarted || !r2.Throttled {
		t.Fatalf("second Restart within 10m = (%+v, %v), want Throttled=true", r2, err)
	}
	clk.Advance(5 * time.Minute)
	r3, err := box.Browser().Restart(ctx, ports.BrowserRestartRequest{BotID: "atlas", Reason: "recovered"})
	if err != nil || !r3.Restarted || r3.Throttled {
		t.Fatalf("third Restart after 10m = (%+v, %v), want Restarted=true", r3, err)
	}

	// Screen view-only rejects input; control with valid lease accepts input; stale fence rejected.
	viewSess, err := box.Screen().Open(ctx, ports.ScreenOpenRequest{
		BotID:      "atlas",
		Mode:       ports.ScreenModeBrowser,
		Capability: ports.ScreenCapabilityView,
	})
	if err != nil {
		t.Fatalf("Open(view) err = %v", err)
	}
	ctrlSess, err := box.Screen().Open(ctx, ports.ScreenOpenRequest{
		BotID:      "atlas",
		Mode:       ports.ScreenModeDesktop,
		Capability: ports.ScreenCapabilityControl,
	})
	if err != nil {
		t.Fatalf("Open(control) err = %v", err)
	}
	lease1, err := box.Screen().AcquireLease(ctx, ports.ScreenLeaseRequest{
		BotID:      "atlas",
		Holder:     "owner@acme.test",
		Kind:       "takeover",
		TTLSeconds: 60,
	})
	if err != nil {
		t.Fatalf("AcquireLease() err = %v", err)
	}
	if _, err := box.Input(ctx, ports.InputRequest{
		BotID:     "atlas",
		SessionID: viewSess.SessionID,
		Fence:     lease1.Fence,
		Kind:      ports.InputKindClick,
		X:         100,
		Y:         200,
	}); !errors.Is(err, ports.ErrBoxForbidden) {
		t.Fatalf("Input on view-only session err = %v, want %v", err, ports.ErrBoxForbidden)
	}

	if res, err := box.Input(ctx, ports.InputRequest{
		BotID:     "atlas",
		SessionID: ctrlSess.SessionID,
		Fence:     lease1.Fence,
		Kind:      ports.InputKindClick,
		X:         100,
		Y:         200,
		Button:    "left",
	}); err != nil || !res.Accepted {
		t.Fatalf("Input on control session with valid lease = (%+v, %v)", res, err)
	}

	// New lease supersedes lease1; stale fence must return ErrBoxLeaseLost.
	lease2, err := box.Screen().AcquireLease(ctx, ports.ScreenLeaseRequest{
		BotID:      "atlas",
		Holder:     "bot:atlas",
		Kind:       "bot",
		TTLSeconds: 60,
	})
	if err != nil || lease2.Fence <= lease1.Fence {
		t.Fatalf("AcquireLease(2) = (%+v, %v)", lease2, err)
	}
	if _, err := box.Input(ctx, ports.InputRequest{
		BotID:     "atlas",
		SessionID: ctrlSess.SessionID,
		Fence:     lease1.Fence,
		Kind:      ports.InputKindType,
		Text:      "stale",
	}); !errors.Is(err, ports.ErrBoxLeaseLost) {
		t.Fatalf("Input with stale fence err = %v, want %v", err, ports.ErrBoxLeaseLost)
	}
}

func TestFakeBox_FileWatchAndConcurrentAccess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	box := fake.NewBox()

	events := make(chan ports.FileWatchEvent, 8)
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- box.Files().Watch(ctx, ports.FileWatchRequest{
			Path:      "workspace",
			Recursive: true,
		}, events)
	}()

	// Allow watcher registration before writing; use a small retry loop on writes if needed.
	time.Sleep(5 * time.Millisecond)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			path := "workspace/f" + string(rune('0'+idx)) + ".txt"
			payload := []byte("hello")
			if _, err := box.Files().Write(context.Background(), ports.FileWriteRequest{
				Path: path,
				Data: payload,
			}); err != nil {
				t.Errorf("concurrent Write(%s) err = %v", path, err)
			}
			rd, err := box.Files().Read(context.Background(), ports.FileReadRequest{Path: path})
			if err != nil || !bytes.Equal(rd.Data, payload) {
				t.Errorf("concurrent Read(%s) = (%v, %v)", path, rd, err)
			}
		}(i)
	}
	wg.Wait()

	cancel()
	if err := <-watchDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("Watch() err = %v, want context.Canceled", err)
	}
}

func TestFakeBox_FilesOffsetDeleteAndScreenFramesAndHealthUptime(t *testing.T) {
	ctx := context.Background()
	clk := fake.NewClock(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
	box := fake.NewBox(fake.WithBoxClock(clk), fake.WithBoxVersion("0.1.0-test"))

	if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
		Path: "workspace/notes.txt",
		Data: []byte("abcdefghij"),
	}); err != nil {
		t.Fatalf("Write() err = %v", err)
	}
	rd, err := box.Files().Read(ctx, ports.FileReadRequest{
		Path:   "workspace/notes.txt",
		Offset: 2,
		Limit:  4,
	})
	if err != nil || string(rd.Data) != "cdef" || rd.EOF || rd.Size != 10 {
		t.Fatalf("Read(offset=2,limit=4) = (%+v, %v)", rd, err)
	}

	del, err := box.Files().Delete(ctx, ports.FileDeleteRequest{Path: "workspace/notes.txt"})
	if err != nil || !del.Deleted {
		t.Fatalf("Delete() = (%+v, %v)", del, err)
	}
	if _, err := box.Files().Read(ctx, ports.FileReadRequest{Path: "workspace/notes.txt"}); !errors.Is(err, ports.ErrBoxFileNotFound) {
		t.Fatalf("Read() after Delete err = %v, want %v", err, ports.ErrBoxFileNotFound)
	}

	// Screen frames stream and close on Revoke.
	sess, err := box.Screen().Open(ctx, ports.ScreenOpenRequest{
		BotID:      "atlas",
		Mode:       ports.ScreenModeBrowser,
		Capability: ports.ScreenCapabilityView,
	})
	if err != nil {
		t.Fatalf("Screen().Open() err = %v", err)
	}
	frames := make(chan ports.ScreenFrame, 4)
	framesDone := make(chan error, 1)
	go func() {
		framesDone <- box.Screen().Frames(ctx, sess.SessionID, frames)
	}()
	if err := box.EmitFrame(ports.ScreenFrame{
		SessionID: sess.SessionID,
		Format:    "png",
		Width:     1280,
		Height:    800,
		Data:      []byte{0x89, 'P', 'N', 'G'},
		Seq:       1,
	}); err != nil {
		t.Fatalf("EmitFrame() err = %v", err)
	}
	gotFrame := <-frames
	if gotFrame.Seq != 1 || gotFrame.Format != "png" {
		t.Fatalf("received frame = %+v", gotFrame)
	}
	if err := box.Screen().Revoke(ctx, ports.ScreenRevokeRequest{SessionID: sess.SessionID}); err != nil {
		t.Fatalf("Revoke() err = %v", err)
	}
	if err := <-framesDone; err != nil {
		t.Fatalf("Frames() after Revoke err = %v, want nil", err)
	}

	// Health uptime reflects fake clock advancement.
	clk.Advance(42 * time.Second)
	h, err := box.Health(ctx)
	if err != nil {
		t.Fatalf("Health() err = %v", err)
	}
	if h.Version != "0.1.0-test" || h.UptimeSeconds != 42 {
		t.Fatalf("Health() = %+v, want version=0.1.0-test uptime=42", h)
	}
}

func TestFakeClock_ChronologicalOrderingAndStopInCallback(t *testing.T) {
	start := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	clk := fake.NewClock(start)

	var order []string
	var t2 *fake.Timer
	clk.AfterFunc(5*time.Second, func() {
		if got := clk.Now(); !got.Equal(start.Add(5 * time.Second)) {
			t.Errorf("timer1 saw Now=%v, want %v", got, start.Add(5*time.Second))
		}
		order = append(order, "t1")
		// Cancelling timer2 from timer1 must prevent timer2 from firing within the same Advance.
		if !t2.Stop() {
			t.Errorf("t2.Stop() = false, want true")
		}
		// Scheduling a new timer inside the remaining Advance window must fire at its exact deadline.
		clk.AfterFunc(3*time.Second, func() {
			if got := clk.Now(); !got.Equal(start.Add(8 * time.Second)) {
				t.Errorf("timer3 saw Now=%v, want %v", got, start.Add(8*time.Second))
			}
			order = append(order, "t3")
		})
	})
	t2 = clk.AfterFunc(10*time.Second, func() {
		order = append(order, "t2-should-not-fire")
	})

	clk.Advance(15 * time.Second)

	if got := clk.Now(); !got.Equal(start.Add(15 * time.Second)) {
		t.Fatalf("final Now=%v, want %v", got, start.Add(15*time.Second))
	}
	if strings.Join(order, ",") != "t1,t3" {
		t.Fatalf("timer firing order = %v, want [t1 t3]", order)
	}
}

func TestFakeBox_InHomeSymlinkDotDotAndDeleteSemantics(t *testing.T) {
	ctx := context.Background()
	box := fake.NewBox()

	// Step-by-step POSIX semantics: ".." after a symlink applies to the symlink target's parent.
	if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
		Path: "a/b/target.txt",
		Data: []byte("from-a-b"),
	}); err != nil {
		t.Fatalf("Write(a/b/target.txt) err = %v", err)
	}
	if err := box.AddSymlink("workspace/link", "/home/hugo/a/b/sub"); err != nil {
		t.Fatalf("AddSymlink() err = %v", err)
	}
	rd, err := box.Files().Read(ctx, ports.FileReadRequest{Path: "workspace/link/../target.txt"})
	if err != nil || string(rd.Data) != "from-a-b" {
		t.Fatalf("Read(workspace/link/../target.txt) = (%+v, %v), want from-a-b", rd, err)
	}

	// Deleting a symlink removes only the symlink, preserving its target file.
	if err := box.AddSymlink("workspace/file-link", "/home/hugo/a/b/target.txt"); err != nil {
		t.Fatalf("AddSymlink(file-link) err = %v", err)
	}
	if del, err := box.Files().Delete(ctx, ports.FileDeleteRequest{Path: "workspace/file-link"}); err != nil || !del.Deleted {
		t.Fatalf("Delete(file-link) = (%+v, %v), want Deleted=true", del, err)
	}
	if rd, err := box.Files().Read(ctx, ports.FileReadRequest{Path: "a/b/target.txt"}); err != nil || string(rd.Data) != "from-a-b" {
		t.Fatalf("target file must survive symlink deletion: (%+v, %v)", rd, err)
	}

	// Non-recursive delete of a directory containing only a symlink must fail with ErrBoxDirNotEmpty.
	if _, err := box.Files().Delete(ctx, ports.FileDeleteRequest{Path: "workspace", Recursive: false}); !errors.Is(err, ports.ErrBoxDirNotEmpty) {
		t.Fatalf("non-recursive Delete(workspace with symlink) err = %v, want %v", err, ports.ErrBoxDirNotEmpty)
	}
	// Non-recursive delete of a directory containing a file must fail with ErrBoxDirNotEmpty.
	if _, err := box.Files().Delete(ctx, ports.FileDeleteRequest{Path: "a/b", Recursive: false}); !errors.Is(err, ports.ErrBoxDirNotEmpty) {
		t.Fatalf("non-recursive Delete(a/b with file) err = %v, want %v", err, ports.ErrBoxDirNotEmpty)
	}
	// Recursive delete removes files, subdirs, and symlinks cleanly.
	if del, err := box.Files().Delete(ctx, ports.FileDeleteRequest{Path: "workspace", Recursive: true}); err != nil || !del.Deleted {
		t.Fatalf("recursive Delete(workspace) = (%+v, %v), want Deleted=true", del, err)
	}
	if _, err := box.Files().Read(ctx, ports.FileReadRequest{Path: "workspace/link/../target.txt"}); !errors.Is(err, ports.ErrBoxFileNotFound) {
		t.Fatalf("symlink under recursively deleted dir should be gone, err = %v", err)
	}
	// Empty directory can be deleted non-recursively.
	if _, err := box.Files().Write(ctx, ports.FileWriteRequest{Path: "empty/tmp.txt", Data: []byte("x")}); err != nil {
		t.Fatalf("Write(empty/tmp.txt) err = %v", err)
	}
	if _, err := box.Files().Delete(ctx, ports.FileDeleteRequest{Path: "empty/tmp.txt"}); err != nil {
		t.Fatalf("Delete(empty/tmp.txt) err = %v", err)
	}
	if del, err := box.Files().Delete(ctx, ports.FileDeleteRequest{Path: "empty", Recursive: false}); err != nil || !del.Deleted {
		t.Fatalf("non-recursive Delete(empty dir) = (%+v, %v), want Deleted=true", del, err)
	}
}

func TestFakeBox_InputRejectsCrossBotSession(t *testing.T) {
	ctx := context.Background()
	box := fake.NewBox()

	atlasSess, err := box.Screen().Open(ctx, ports.ScreenOpenRequest{
		BotID:      "atlas",
		Mode:       ports.ScreenModeDesktop,
		Capability: ports.ScreenCapabilityControl,
	})
	if err != nil {
		t.Fatalf("Screen().Open(atlas) err = %v", err)
	}
	scoutLease, err := box.Screen().AcquireLease(ctx, ports.ScreenLeaseRequest{
		BotID:      "scout",
		Holder:     "owner@acme.test",
		Kind:       "takeover",
		TTLSeconds: 60,
	})
	if err != nil {
		t.Fatalf("AcquireLease(scout) err = %v", err)
	}
	if _, err := box.Input(ctx, ports.InputRequest{
		BotID:     "scout",
		SessionID: atlasSess.SessionID,
		Fence:     scoutLease.Fence,
		Kind:      ports.InputKindClick,
		X:         10,
		Y:         20,
	}); !errors.Is(err, ports.ErrBoxForbidden) {
		t.Fatalf("cross-bot SessionID Input err = %v, want %v", err, ports.ErrBoxForbidden)
	}
}
