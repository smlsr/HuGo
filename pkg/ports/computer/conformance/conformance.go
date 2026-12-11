// Package conformance provides the reusable lifecycle conformance suite that every
// ports.Provider and ports.Box implementation (fake, Docker, Fly, E2B) must pass.
package conformance

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// DialFunc opens a ports.Box client for a running computer identified by ref and ep.
type DialFunc func(ctx context.Context, ref ports.Ref, ep ports.Endpoint) (ports.Box, error)

// Suite configures a computer provider conformance run.
type Suite struct {
	// Provider is the ports.Provider implementation under test.
	Provider ports.Provider
	// Dial connects to hugo-boxd on a running machine.
	Dial DialFunc
	// Spec optionally overrides the default Spec passed to Provider.Create.
	Spec *ports.Spec
	// ExecArgv optionally overrides the command executed in the exec step (default: ["echo", "hugo-conformance-ok"]).
	ExecArgv []string
	// ExpectStdout optionally overrides the substring expected on stdout (default: "hugo-conformance-ok").
	ExpectStdout string
}

// Run executes the full companion computer lifecycle conformance suite:
// describe -> create -> state_running -> endpoint_and_health -> exec -> write_and_read ->
// path_escape -> stop -> start -> file_persists -> destroy -> state_gone.
func Run(t *testing.T, suite Suite) {
	t.Helper()

	if suite.Provider == nil {
		t.Fatal("conformance.Run: Provider is nil")
	}
	if suite.Dial == nil {
		t.Fatal("conformance.Run: Dial is nil")
	}

	ctx := context.Background()
	spec := ports.Spec{
		ComputerID: "comp-conformance-01",
		BotID:      "bot-atlas",
		Size:       ports.ComputerSizeStandard,
		Region:     "local",
		Image:      "registry.hugo.example/computer:test",
		BoxToken:   "conformance-box-token",
		Timezone:   "UTC",
		Locale:     "en_US.UTF-8",
		Labels: map[string]string{
			"account": "acme",
			"bot":     "atlas",
		},
	}
	if suite.Spec != nil {
		spec = *suite.Spec
	}
	execArgv := suite.ExecArgv
	if len(execArgv) == 0 {
		execArgv = []string{"echo", "hugo-conformance-ok"}
	}
	expectStdout := suite.ExpectStdout
	if expectStdout == "" {
		expectStdout = "hugo-conformance-ok"
	}

	t.Run("describe", func(t *testing.T) {
		id := suite.Provider.ID()
		if id == "" {
			t.Fatal("Provider.ID() returned empty string")
		}
		desc := suite.Provider.Describe()
		if desc.ID != id {
			t.Fatalf("Describe().ID = %q, want %q", desc.ID, id)
		}
		if desc.Label == "" {
			t.Fatal("Describe().Label is empty")
		}
	})

	var ref ports.Ref
	var destroyed bool

	t.Run("create", func(t *testing.T) {
		got, err := suite.Provider.Create(ctx, spec)
		if err != nil {
			t.Fatalf("Create() error = %v", err)
		}
		if got == nil {
			t.Fatal("Create() returned nil Ref")
		}
		if got.Provider != suite.Provider.ID() {
			t.Fatalf("Ref.Provider = %q, want %q", got.Provider, suite.Provider.ID())
		}
		if got.ProviderRef == "" {
			t.Fatal("Ref.ProviderRef is empty")
		}
		ref = *got
	})
	if ref.ProviderRef == "" {
		return
	}
	t.Cleanup(func() {
		if !destroyed {
			_ = suite.Provider.Destroy(context.Background(), ref)
		}
	})

	t.Run("state_running", func(t *testing.T) {
		st, err := suite.Provider.State(ctx, ref)
		if err != nil {
			t.Fatalf("State() error = %v", err)
		}
		if st != ports.StateRunning {
			t.Fatalf("State() = %q, want %q", st, ports.StateRunning)
		}
	})

	var box ports.Box
	t.Run("endpoint_and_health", func(t *testing.T) {
		ep, err := suite.Provider.Endpoint(ctx, ref)
		if err != nil {
			t.Fatalf("Endpoint() error = %v", err)
		}
		if ep.URL == "" {
			t.Fatal("Endpoint().URL is empty")
		}
		b, err := suite.Dial(ctx, ref, ep)
		if err != nil {
			t.Fatalf("Dial() error = %v", err)
		}
		if b == nil {
			t.Fatal("Dial() returned nil Box")
		}
		health, err := b.Health(ctx)
		if err != nil {
			t.Fatalf("Box.Health() error = %v", err)
		}
		if health == nil || health.Version == "" {
			t.Fatalf("Box.Health() returned empty version: %+v", health)
		}
		box = b
	})
	if box == nil {
		return
	}

	t.Run("exec", func(t *testing.T) {
		ch := make(chan ports.ExecChunk, 32)
		var stdout bytes.Buffer
		drained := make(chan struct{})
		go func() {
			defer close(drained)
			for chunk := range ch {
				if chunk.Stream == ports.ExecStreamStdout {
					stdout.Write(chunk.Data)
				}
			}
		}()
		res, err := box.Exec(ctx, ports.ExecRequest{Argv: execArgv}, ch)
		<-drained
		if err != nil {
			t.Fatalf("Box.Exec() error = %v", err)
		}
		if res == nil {
			t.Fatal("Box.Exec() returned nil ExecResult")
		}
		if res.ExitCode != 0 {
			t.Fatalf("ExecResult.ExitCode = %d, want 0", res.ExitCode)
		}
		if res.TimedOut {
			t.Fatal("ExecResult.TimedOut = true, want false")
		}
		if !strings.Contains(stdout.String(), expectStdout) {
			t.Fatalf("Exec stdout = %q, want substring %q", stdout.String(), expectStdout)
		}
	})

	const persistPath = "workspace/conformance.txt"
	persistPayload := []byte("persisted-across-stop-start\n")

	t.Run("write_and_read", func(t *testing.T) {
		wr, err := box.Files().Write(ctx, ports.FileWriteRequest{
			Path:          persistPath,
			Data:          persistPayload,
			CreateParents: true,
		})
		if err != nil {
			t.Fatalf("Files().Write() error = %v", err)
		}
		if wr.BytesWritten != int64(len(persistPayload)) {
			t.Fatalf("BytesWritten = %d, want %d", wr.BytesWritten, len(persistPayload))
		}
		rd, err := box.Files().Read(ctx, ports.FileReadRequest{Path: persistPath})
		if err != nil {
			t.Fatalf("Files().Read() error = %v", err)
		}
		if !bytes.Equal(rd.Data, persistPayload) {
			t.Fatalf("Read().Data = %q, want %q", rd.Data, persistPayload)
		}
		st, err := box.Files().Stat(ctx, ports.FileStatRequest{Path: persistPath})
		if err != nil {
			t.Fatalf("Files().Stat() error = %v", err)
		}
		if st.Entry.IsDir || st.Entry.Size != int64(len(persistPayload)) {
			t.Fatalf("Stat() = %+v, want file size %d", st.Entry, len(persistPayload))
		}
		ls, err := box.Files().List(ctx, ports.FileListRequest{Path: "workspace"})
		if err != nil {
			t.Fatalf("Files().List() error = %v", err)
		}
		found := false
		for _, entry := range ls.Entries {
			if entry.Name == "conformance.txt" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("List(workspace) missing conformance.txt: %+v", ls.Entries)
		}
	})

	t.Run("path_escape", func(t *testing.T) {
		for _, badPath := range []string{"../../etc/passwd", "/etc/passwd"} {
			if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
				Path: badPath,
				Data: []byte("nope"),
			}); !errors.Is(err, ports.ErrPathEscape) {
				t.Fatalf("Files().Write(%q) error = %v, want %v", badPath, err, ports.ErrPathEscape)
			}
		}
	})

	t.Run("stop", func(t *testing.T) {
		if err := suite.Provider.Stop(ctx, ref); err != nil {
			t.Fatalf("Stop() error = %v", err)
		}
		st, err := suite.Provider.State(ctx, ref)
		if err != nil {
			t.Fatalf("State() after Stop error = %v", err)
		}
		if st != ports.StateStopped && st != ports.StatePaused {
			t.Fatalf("State() after Stop = %q, want stopped or paused", st)
		}
	})

	t.Run("start", func(t *testing.T) {
		if err := suite.Provider.Start(ctx, ref); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		st, err := suite.Provider.State(ctx, ref)
		if err != nil {
			t.Fatalf("State() after Start error = %v", err)
		}
		if st != ports.StateRunning {
			t.Fatalf("State() after Start = %q, want %q", st, ports.StateRunning)
		}
	})

	t.Run("file_persists", func(t *testing.T) {
		ep, err := suite.Provider.Endpoint(ctx, ref)
		if err != nil {
			t.Fatalf("Endpoint() after Start error = %v", err)
		}
		reBox, err := suite.Dial(ctx, ref, ep)
		if err != nil {
			t.Fatalf("Dial() after Start error = %v", err)
		}
		rd, err := reBox.Files().Read(ctx, ports.FileReadRequest{Path: persistPath})
		if err != nil {
			t.Fatalf("Files().Read() after Stop/Start error = %v", err)
		}
		if !bytes.Equal(rd.Data, persistPayload) {
			t.Fatalf("persisted file data = %q, want %q", rd.Data, persistPayload)
		}
	})

	t.Run("destroy", func(t *testing.T) {
		if err := suite.Provider.Destroy(ctx, ref); err != nil {
			t.Fatalf("Destroy() error = %v", err)
		}
		destroyed = true
	})

	t.Run("state_gone", func(t *testing.T) {
		st, err := suite.Provider.State(ctx, ref)
		if err != nil {
			t.Fatalf("State() after Destroy error = %v", err)
		}
		if st != ports.StateGone {
			t.Fatalf("State() after Destroy = %q, want %q", st, ports.StateGone)
		}
	})
}
