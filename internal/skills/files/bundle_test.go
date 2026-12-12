// Acceptance tests for CAP-SKILL-FILES (`internal/skills/files/`).
package files

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
	boxfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// Compile-time assertions that production GORM stores satisfy the port
// interfaces required by Manager.Config.
var (
	_ ports.VersionedRepo[mcpskills.Skill] = (*mcpskills.SkillRepo)(nil)
	_ ports.Repo[mcpskills.SkillRevision]  = (*mcpskills.SkillRevisionRepo)(nil)
	_ ports.SkillFileRepo                  = (*capabilities.SkillFileRepo)(nil)
	_ ports.SkillScriptApprovalRepo        = (*capabilities.SkillScriptApprovalRepo)(nil)
	_ ports.Repo[bots.BotGrant]            = (*bots.BotGrantRepo)(nil)
	_ ports.BotRepo[bots.Bot]              = (*bots.BotRepo)(nil)
	_ ports.Tx                             = (*capabilities.Store)(nil)
)

const (
	acmeAccountID   = "01J0ACCTACME00000000000001"
	globexAccountID = "01J0ACCTGLBX00000000000002"
	atlasBotID      = "01J0BOTATLAS00000000000001"
	scoutBotID      = "01J0BOTSCOUT00000000000002"
	globexBotID     = "01J0BOTGLBXX00000000000003"
	csvSkillID      = "01J0SKLCSV0000000000000001"
	ownedSkillID    = "01J0SKLOWN0000000000000002"
	otherSkillID    = "01J0SKLOTH0000000000000003"
	globexSkillID   = "01J0SKLGLB0000000000000004"
	ownerUserID     = "01J0USROWNER00000000000001"
)

type testHarness struct {
	tx        *fakes.MemoryTx
	clock     *fakes.FakeClock
	blobs     *countingBlobs
	skills    *fakes.MemoryRepo[mcpskills.Skill]
	revisions *fakes.MemoryRepo[mcpskills.SkillRevision]
	files     *fakes.MemorySkillFileRepo
	grants    *fakes.MemoryRepo[bots.BotGrant]
	botsRepo  *fakes.MemoryRepo[bots.Bot]
	approvals *fakes.MemorySkillScriptApprovalRepo
	logBuf    *syncBuffer
	mgr       *Manager
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// countingBlobs wraps MemoryBlobs to record Put counts and optionally inject
// corrupted bytes on Get for SHA-256 verification testing.
type countingBlobs struct {
	inner    *fakes.MemoryBlobs
	mu       sync.Mutex
	putCount int
	corrupt  map[string][]byte
}

func newCountingBlobs(clk ports.Clock) *countingBlobs {
	return &countingBlobs{
		inner:   fakes.NewMemoryBlobs(clk),
		corrupt: make(map[string][]byte),
	}
}

func (c *countingBlobs) Put(ctx context.Context, body io.Reader, contentType string) (ports.BlobInfo, error) {
	info, err := c.inner.Put(ctx, body, contentType)
	if err == nil {
		c.mu.Lock()
		c.putCount++
		c.mu.Unlock()
	}
	return info, err
}

func (c *countingBlobs) Get(ctx context.Context, sha string) (io.ReadCloser, ports.BlobInfo, error) {
	c.mu.Lock()
	tampered, isTampered := c.corrupt[sha]
	c.mu.Unlock()
	if isTampered {
		return io.NopCloser(bytes.NewReader(tampered)), ports.BlobInfo{
			SHA256: sha,
			Size:   int64(len(tampered)),
		}, nil
	}
	return c.inner.Get(ctx, sha)
}

func (c *countingBlobs) SignedUploadURL(ctx context.Context, req ports.SignedUploadRequest) (ports.SignedURL, error) {
	return c.inner.SignedUploadURL(ctx, req)
}

func (c *countingBlobs) Exists(ctx context.Context, sha string) (bool, error) {
	return c.inner.Exists(ctx, sha)
}

func (c *countingBlobs) Puts() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.putCount
}

func (c *countingBlobs) Tamper(sha string, badBytes []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.corrupt[sha] = append([]byte(nil), badBytes...)
}

func newTestHarness(t *testing.T) *testHarness {
	t.Helper()
	tx := fakes.NewMemoryTx()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
	blobs := newCountingBlobs(clk)

	skillsRepo := fakes.NewMemoryRepo[mcpskills.Skill](
		func(s mcpskills.Skill) string { return s.ID },
		fakes.WithTx[mcpskills.Skill](tx),
		fakes.WithVersionCheck(func(s mcpskills.Skill) int64 { return int64(s.Revision) }),
		fakes.WithFilterMatch(func(s mcpskills.Skill, key, val string) bool {
			switch key {
			case "bot_id":
				return s.BotID != nil && *s.BotID == val
			case "name":
				return s.Name == val
			case "source":
				return s.Source == val
			default:
				return true
			}
		}),
	)

	revRepo := fakes.NewMemoryRepo[mcpskills.SkillRevision](
		func(r mcpskills.SkillRevision) string {
			return mcpskills.EncodeSkillRevisionID(r.SkillID, r.Revision)
		},
		fakes.WithTx[mcpskills.SkillRevision](tx),
	)

	grantsRepo := fakes.NewMemoryRepo[bots.BotGrant](
		func(g bots.BotGrant) string { return g.ID },
		fakes.WithTx[bots.BotGrant](tx),
		fakes.WithFilterMatch(func(g bots.BotGrant, key, val string) bool {
			switch key {
			case "bot_id":
				return g.BotID == val
			case "kind":
				return g.Kind == val
			case "ref":
				return g.Ref == val
			default:
				return true
			}
		}),
	)

	botsRepo := fakes.NewMemoryRepo[bots.Bot](
		func(b bots.Bot) string { return b.ID },
		fakes.WithTx[bots.Bot](tx),
	)

	skillFilesRepo := fakes.NewMemorySkillFileRepo(clk, blobs)
	approvalsRepo := fakes.NewMemorySkillScriptApprovalRepo(clk)

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	mgr, err := NewManager(Config{
		Skills:          skillsRepo,
		Revisions:       revRepo,
		SkillFiles:      skillFilesRepo,
		Blobs:           blobs,
		Grants:          grantsRepo,
		Bots:            botsRepo,
		ScriptApprovals: approvalsRepo,
		Tx:              tx,
		Clock:           clk,
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	globexCtx := ports.WithAccount(context.Background(), globexAccountID)

	for _, b := range []bots.Bot{
		{ID: atlasBotID, AccountID: acmeAccountID, Name: "atlas", Placement: "host", ApprovalMode: "ask", Version: 1},
		{ID: scoutBotID, AccountID: acmeAccountID, Name: "scout", Placement: "companion", ApprovalMode: "ask", Version: 1},
	} {
		if err := botsRepo.Put(acmeCtx, b); err != nil {
			t.Fatalf("seed acme bot %s: %v", b.Name, err)
		}
	}
	if err := botsRepo.Put(globexCtx, bots.Bot{
		ID: globexBotID, AccountID: globexAccountID, Name: "globex-bot", Placement: "host", ApprovalMode: "ask", Version: 1,
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}

	atlasRef := atlasBotID
	for _, sk := range []mcpskills.Skill{
		{
			ID:          csvSkillID,
			AccountID:   acmeAccountID,
			BotID:       nil, // account-scoped custom multi-file skill
			Name:        "csv-report",
			Description: "Summarize CSV files into markdown reports.",
			Source:      "authored",
			Revision:    1,
			Digest:      "sha256:seed",
			ContentRef:  "blob:seed",
			Enabled:     true,
		},
		{
			ID:          ownedSkillID,
			AccountID:   acmeAccountID,
			BotID:       &atlasRef, // bot-owned skill
			Name:        "atlas-helper",
			Description: "Atlas local helper skill.",
			Source:      "authored",
			Revision:    1,
			Digest:      "sha256:seed-owned",
			ContentRef:  "blob:seed-owned",
			Enabled:     true,
		},
		{
			ID:          otherSkillID,
			AccountID:   acmeAccountID,
			BotID:       nil,
			Name:        "invoice-audit",
			Description: "Audit vendor invoices.",
			Source:      "authored",
			Revision:    1,
			Digest:      "sha256:seed-other",
			ContentRef:  "blob:seed-other",
			Enabled:     true,
		},
	} {
		if err := skillsRepo.Put(acmeCtx, sk); err != nil {
			t.Fatalf("seed acme skill %s: %v", sk.Name, err)
		}
	}

	if err := skillsRepo.Put(globexCtx, mcpskills.Skill{
		ID:          globexSkillID,
		AccountID:   globexAccountID,
		Name:        "globex-secret-skill",
		Description: "Globex private skill.",
		Source:      "authored",
		Revision:    1,
		Digest:      "sha256:globex",
		ContentRef:  "blob:globex",
		Enabled:     true,
	}); err != nil {
		t.Fatalf("seed globex skill: %v", err)
	}

	return &testHarness{
		tx:        tx,
		clock:     clk,
		blobs:     blobs,
		skills:    skillsRepo,
		revisions: revRepo,
		files:     skillFilesRepo,
		grants:    grantsRepo,
		botsRepo:  botsRepo,
		approvals: approvalsRepo,
		logBuf:    logBuf,
		mgr:       mgr,
	}
}

func sampleCSVBundleInputs() []PutFileInput {
	skillMD := `---
name: csv-report
description: Summarize CSV files into markdown reports.
---

# CSV Report

## Inputs
- path: CSV file path

## Steps
1. Run scripts/summarize.py on the CSV.

## How to check
Verify totals match row count.

## Return
Markdown summary table.

## If something fails
Explain the parse error.
`
	manifest := `{
  "id": "csv-report",
  "version": "1.0.0",
  "triggerTerms": ["csv report", "summarize csv"],
  "scripts": [
    {
      "path": "scripts/summarize.py",
      "runtime": "python3",
      "description": "Compute summary statistics from a CSV file."
    }
  ]
}`
	summarizePy := "#!/usr/bin/env python3\nimport csv, sys\nprint('ok')\n"
	schemaMD := "# Schema\n\nColumns: id, amount_usd, status\n"

	return []PutFileInput{
		{Path: "SKILL.md", Content: []byte(skillMD), Author: "owner@acme.test"},
		{Path: "manifest.json", Content: []byte(manifest), Author: "owner@acme.test"},
		{Path: "scripts/summarize.py", Content: []byte(summarizePy), Executable: true, Author: "owner@acme.test"},
		{Path: "references/schema.md", Content: []byte(schemaMD), Author: "owner@acme.test"},
	}
}

// TestAC1_MultiFileBundleSyncRevisionAndMaterialize verifies AC-1:
// Given a custom multi-file skill (`SKILL.md`, `manifest.json`,
// `scripts/summarize.py`, `references/schema.md`), when files are added and
// attached to bot `atlas`, then blobs sync, `skills.revision` increments
// atomically, and `Materialize` writes byte-verified files into `atlas`'s
// workspace (both host and companion computer).
func TestAC1_MultiFileBundleSyncRevisionAndMaterialize(t *testing.T) {
	h := newTestHarness(t)
	ctx := WithRunID(ports.WithAccount(context.Background(), acmeAccountID), "01J0RUN0000000000000000001")

	inputs := sampleCSVBundleInputs()
	// Add files incrementally via PutFile and assert atomic revision bump each time.
	var lastRes MutationResult
	for i, in := range inputs {
		res, err := h.mgr.PutFile(ctx, csvSkillID, in)
		if err != nil {
			t.Fatalf("PutFile(%s): %v", in.Path, err)
		}
		wantRev := 1 + i + 1
		if res.Revision != wantRev {
			t.Fatalf("PutFile(%s) Revision = %d, want %d", in.Path, res.Revision, wantRev)
		}
		if res.FileCount != i+1 {
			t.Fatalf("PutFile(%s) FileCount = %d, want %d", in.Path, res.FileCount, i+1)
		}
		sk, err := h.skills.Get(ctx, csvSkillID)
		if err != nil {
			t.Fatalf("skills.Get: %v", err)
		}
		if sk.Revision != wantRev {
			t.Fatalf("persisted skills.revision = %d, want %d", sk.Revision, wantRev)
		}
		if sk.Digest != res.Digest {
			t.Fatalf("persisted skills.digest = %q, want %q", sk.Digest, res.Digest)
		}
		// Verify immutable skill_revisions row was recorded.
		revRow, err := h.revisions.Get(ctx, mcpskills.EncodeSkillRevisionID(csvSkillID, wantRev))
		if err != nil {
			t.Fatalf("revisions.Get(rev %d): %v", wantRev, err)
		}
		if revRow.Digest != res.Digest {
			t.Fatalf("skill_revisions[%d].Digest = %q, want %q", wantRev, revRow.Digest, res.Digest)
		}
		lastRes = res
	}

	// Verify content-addressed blobs exist and GetFile returns byte-verified content.
	listed, err := h.mgr.ListFiles(ctx, csvSkillID, 0)
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	if len(listed) != 4 {
		t.Fatalf("ListFiles count = %d, want 4", len(listed))
	}
	for _, f := range listed {
		exists, err := h.blobs.Exists(ctx, f.BlobSHA)
		if err != nil || !exists {
			t.Fatalf("blob %s for %s missing (exists=%v, err=%v)", f.BlobSHA, f.Path, exists, err)
		}
		fc, err := h.mgr.GetFile(ctx, csvSkillID, 0, f.Path)
		if err != nil {
			t.Fatalf("GetFile(%s): %v", f.Path, err)
		}
		if sha256Hex(fc.Content) != f.SHA256 {
			t.Fatalf("GetFile(%s) sha256 mismatch", f.Path)
		}
	}

	// Verify bundle parses cleanly through SKL-LOADER and digests match byte-for-byte.
	loadedSkill, err := h.mgr.ValidateBundle(ctx, csvSkillID, 0)
	if err != nil {
		t.Fatalf("ValidateBundle: %v", err)
	}
	if loadedSkill.Digest != lastRes.Digest {
		t.Fatalf("loader digest = %q, bundle manager digest = %q", loadedSkill.Digest, lastRes.Digest)
	}

	// Also populate atlas's bot-owned skill so MaterializeBot syncs BOTH skills.bot_id and bot_grants.
	ownedMD := "---\nname: atlas-helper\ndescription: Atlas local helper skill.\n---\n\n# Atlas Helper\n"
	if _, err := h.mgr.PutFile(ctx, ownedSkillID, PutFileInput{
		Path: "SKILL.md", Content: []byte(ownedMD), Author: "owner@acme.test",
	}); err != nil {
		t.Fatalf("PutFile owned skill: %v", err)
	}

	// Attach account-scoped csv-report skill to bot atlas.
	if _, err := h.mgr.AttachBotSkill(ctx, atlasBotID, csvSkillID); err != nil {
		t.Fatalf("AttachBotSkill: %v", err)
	}

	// Materialize all attached skills into atlas's host workspace (~/.hugo/skills/<skill>/).
	hostHome := t.TempDir()
	hostSkillsDir := DefaultHostSkillsDir(hostHome)
	hostRes, err := h.mgr.MaterializeBot(ctx, atlasBotID, WorkspaceTarget{HostSkillsDir: hostSkillsDir})
	if err != nil {
		t.Fatalf("MaterializeBot(host): %v", err)
	}
	if len(hostRes.Skills) != 2 {
		t.Fatalf("MaterializeBot(host) skill count = %d, want 2", len(hostRes.Skills))
	}

	csvHostDir := filepath.Join(hostSkillsDir, "csv-report")
	for _, in := range inputs {
		diskPath := filepath.Join(csvHostDir, filepath.FromSlash(in.Path))
		gotBytes, err := os.ReadFile(diskPath)
		if err != nil {
			t.Fatalf("read materialized %s: %v", in.Path, err)
		}
		if !bytes.Equal(gotBytes, in.Content) {
			t.Fatalf("materialized %s content mismatch", in.Path)
		}
		info, err := os.Stat(diskPath)
		if err != nil {
			t.Fatalf("stat materialized %s: %v", in.Path, err)
		}
		wantExec := in.Executable
		gotExec := info.Mode().Perm()&0o111 != 0
		if gotExec != wantExec {
			t.Fatalf("materialized %s executable = %v (mode %04o), want %v", in.Path, gotExec, info.Mode().Perm(), wantExec)
		}
	}

	// Verify SKL-LOADER loads the materialized host folder directly and matches digest.
	diskLoaded, err := loader.Load(csvHostDir, loader.WithRevision(lastRes.Revision))
	if err != nil {
		t.Fatalf("loader.Load(materialized host dir): %v", err)
	}
	if diskLoaded.Digest != lastRes.Digest {
		t.Fatalf("disk loader.Digest = %q, want %q", diskLoaded.Digest, lastRes.Digest)
	}

	// Materialize into a companion computer via ports.Box.Files.
	box := boxfake.NewBox()
	boxRes, err := h.mgr.MaterializeBot(ctx, atlasBotID, WorkspaceTarget{Box: box})
	if err != nil {
		t.Fatalf("MaterializeBot(box): %v", err)
	}
	if len(boxRes.Skills) != 2 {
		t.Fatalf("MaterializeBot(box) skill count = %d, want 2", len(boxRes.Skills))
	}
	for _, in := range inputs {
		readRes, err := box.Files().Read(ctx, ports.FileReadRequest{
			Path: ".hugo/skills/csv-report/" + in.Path,
		})
		if err != nil {
			t.Fatalf("box.Files().Read(%s): %v", in.Path, err)
		}
		if !bytes.Equal(readRes.Data, in.Content) {
			t.Fatalf("box materialized %s bytes mismatch", in.Path)
		}
	}

	// Delete references/schema.md -> revision increments atomically, old revision stays intact,
	// and re-materialization prunes the stale file on both host and companion box.
	delRes, err := h.mgr.DeleteFile(ctx, csvSkillID, "references/schema.md", DeleteFileInput{Author: "owner@acme.test"})
	if err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if delRes.Revision != lastRes.Revision+1 || delRes.FileCount != 3 {
		t.Fatalf("DeleteFile result = rev %d / %d files, want rev %d / 3 files", delRes.Revision, delRes.FileCount, lastRes.Revision+1)
	}
	// Earlier revision remains readable.
	if _, err := h.mgr.GetFile(ctx, csvSkillID, lastRes.Revision, "references/schema.md"); err != nil {
		t.Fatalf("old revision file should remain readable: %v", err)
	}
	// Current revision no longer has references/schema.md.
	if _, err := h.mgr.GetFile(ctx, csvSkillID, 0, "references/schema.md"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("deleted file in current rev err = %v, want ErrNotFound", err)
	}

	if _, err := h.mgr.MaterializeBot(ctx, atlasBotID, WorkspaceTarget{HostSkillsDir: hostSkillsDir}); err != nil {
		t.Fatalf("re-materialize host: %v", err)
	}
	if _, err := os.Stat(filepath.Join(csvHostDir, "references", "schema.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale host file references/schema.md was not pruned (err=%v)", err)
	}
	if _, err := h.mgr.MaterializeBot(ctx, atlasBotID, WorkspaceTarget{Box: box}); err != nil {
		t.Fatalf("re-materialize box: %v", err)
	}
	if _, err := box.Files().Stat(ctx, ports.FileStatRequest{Path: ".hugo/skills/csv-report/references/schema.md"}); !errors.Is(err, ports.ErrBoxFileNotFound) {
		t.Fatalf("stale box file references/schema.md was not pruned (err=%v)", err)
	}
}

// TestAC2_RejectPathEscapeSymlinkOversizeZeroPartialWrites verifies AC-2:
// Given an upload attempting `../escape.sh`, an absolute path `/etc/passwd`,
// a symlink, or a > 10 MB payload, when validated, then it is rejected with
// `ports.ErrPathEscape`/`ports.ErrInvalidInput` and zero partial writes occur.
func TestAC2_RejectPathEscapeSymlinkOversizeZeroPartialWrites(t *testing.T) {
	h := newTestHarness(t)
	ctx := ports.WithAccount(context.Background(), acmeAccountID)

	beforeSkill, err := h.skills.Get(ctx, csvSkillID)
	if err != nil {
		t.Fatalf("skills.Get: %v", err)
	}
	beforePuts := h.blobs.Puts()

	// 1. Path escape & absolute & disallowed paths -> ports.ErrPathEscape.
	escapePaths := []string{
		"../escape.sh",
		"scripts/../../escape.sh",
		"/etc/passwd",
		"C:scripts/run.py",
		`scripts\bad.py`,
		"scripts/ok.py\x00.txt",
		"scripts/./run.py",
		"scripts//run.py",
		"secrets/token.txt",
		"evil.sh",
		".env",
	}
	for _, badPath := range escapePaths {
		_, err := h.mgr.PutFile(ctx, csvSkillID, PutFileInput{
			Path:    badPath,
			Content: []byte("echo pwned"),
		})
		if !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("PutFile(%q) err = %v, want ports.ErrPathEscape", badPath, err)
		}
	}

	// 2. Empty path -> ports.ErrInvalidInput.
	if _, err := h.mgr.PutFile(ctx, csvSkillID, PutFileInput{Path: "", Content: []byte("x")}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("PutFile(empty) err = %v, want ports.ErrInvalidInput", err)
	}

	// 3. Symlink mode on PutFile -> ports.ErrPathEscape.
	if _, err := h.mgr.PutFile(ctx, csvSkillID, PutFileInput{
		Path:    "scripts/link.sh",
		Content: []byte("/etc/passwd"),
		Mode:    os.ModeSymlink | 0o777,
	}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("PutFile(symlink mode) err = %v, want ports.ErrPathEscape", err)
	}

	// 4. Actual filesystem symlink inside source directory on PutFromDir -> ports.ErrPathEscape.
	srcDir := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: x\ndescription: y\n---\n"), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, "scripts"), 0o755); err != nil {
		t.Fatalf("mkdir scripts: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(srcDir, "scripts", "leak.sh")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := h.mgr.PutFromDir(ctx, csvSkillID, srcDir, "owner@acme.test"); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("PutFromDir(with symlink) err = %v, want ports.ErrPathEscape", err)
	}

	// 5. Payload > 10 MiB -> ports.ErrInvalidInput / ErrBundleTooLarge.
	oversize := make([]byte, MaxBundleBytes+1)
	if _, err := h.mgr.PutFile(ctx, csvSkillID, PutFileInput{
		Path:    "assets/huge.bin",
		Content: oversize,
	}); !errors.Is(err, ports.ErrInvalidInput) || !errors.Is(err, ErrBundleTooLarge) {
		t.Fatalf("PutFile(>10MiB) err = %v, want ErrBundleTooLarge/ErrInvalidInput", err)
	}

	// 6. Multi-file batch where a later file is invalid -> ZERO partial writes.
	if _, err := h.mgr.PutFiles(ctx, csvSkillID, []PutFileInput{
		{Path: "SKILL.md", Content: []byte("valid")},
		{Path: "scripts/ok.py", Content: []byte("print(1)")},
		{Path: "../escape.sh", Content: []byte("bad")},
	}, "owner@acme.test", ""); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("PutFiles(batch with escape) err = %v, want ports.ErrPathEscape", err)
	}

	// Assert ZERO partial writes across all rejections above.
	if gotPuts := h.blobs.Puts(); gotPuts != beforePuts {
		t.Fatalf("blob writes after rejected uploads = %d, want 0 (zero partial writes)", gotPuts-beforePuts)
	}
	afterSkill, err := h.skills.Get(ctx, csvSkillID)
	if err != nil {
		t.Fatalf("skills.Get after rejections: %v", err)
	}
	if afterSkill.Revision != beforeSkill.Revision {
		t.Fatalf("skills.revision changed on rejected uploads: got %d, want %d", afterSkill.Revision, beforeSkill.Revision)
	}
	filesNow, err := h.mgr.ListFiles(ctx, csvSkillID, 0)
	if err != nil {
		t.Fatalf("ListFiles after rejections: %v", err)
	}
	if len(filesNow) != 0 {
		t.Fatalf("expected 0 skill_files after rejected uploads, got %d", len(filesNow))
	}

	// 7. File-count cap (> 50 files) -> ErrTooManyFiles / ports.ErrInvalidInput, zero partial writes.
	batch50 := make([]PutFileInput, 0, MaxBundleFiles)
	for i := 0; i < MaxBundleFiles; i++ {
		batch50 = append(batch50, PutFileInput{
			Path:    fmt.Sprintf("assets/f%02d.txt", i),
			Content: []byte("ok"),
		})
	}
	res50, err := h.mgr.PutFiles(ctx, csvSkillID, batch50, "owner@acme.test", "")
	if err != nil {
		t.Fatalf("PutFiles(50 files): %v", err)
	}
	if res50.FileCount != MaxBundleFiles {
		t.Fatalf("FileCount = %d, want %d", res50.FileCount, MaxBundleFiles)
	}
	putsAt50 := h.blobs.Puts()
	if _, err := h.mgr.PutFile(ctx, csvSkillID, PutFileInput{
		Path:    "assets/f51.txt",
		Content: []byte("overflow"),
	}); !errors.Is(err, ports.ErrInvalidInput) || !errors.Is(err, ErrTooManyFiles) {
		t.Fatalf("51st file err = %v, want ErrTooManyFiles/ErrInvalidInput", err)
	}
	if h.blobs.Puts() != putsAt50 {
		t.Fatalf("51st rejected file wrote to blob store")
	}

	// 8. Aggregate byte cap across multiple files (> 10 MiB total) -> zero partial writes.
	if _, err := h.mgr.PutFile(ctx, otherSkillID, PutFileInput{
		Path:    "assets/part1.bin",
		Content: make([]byte, 6*1024*1024),
	}); err != nil {
		t.Fatalf("PutFile 6MiB: %v", err)
	}
	putsAfterPart1 := h.blobs.Puts()
	if _, err := h.mgr.PutFile(ctx, otherSkillID, PutFileInput{
		Path:    "assets/part2.bin",
		Content: make([]byte, 5*1024*1024),
	}); !errors.Is(err, ports.ErrInvalidInput) || !errors.Is(err, ErrBundleTooLarge) {
		t.Fatalf("PutFile exceeding aggregate 10MiB err = %v, want ErrBundleTooLarge", err)
	}
	if h.blobs.Puts() != putsAfterPart1 {
		t.Fatalf("rejected aggregate-oversize file wrote to blob store")
	}

	// 9. Host Materialize symlink confinement: reject symlinked destination and symlinked subdir.
	if _, err := h.mgr.PutFiles(ctx, ownedSkillID, sampleCSVBundleInputs(), "owner@acme.test", ""); err != nil {
		t.Fatalf("seed ownedSkillID: %v", err)
	}
	outsideTarget := t.TempDir()
	symlinkDest := filepath.Join(t.TempDir(), "dest-link")
	if err := os.Symlink(outsideTarget, symlinkDest); err != nil {
		t.Fatalf("symlink dest: %v", err)
	}
	if _, err := h.mgr.MaterializeSkillToHost(ctx, ownedSkillID, 0, symlinkDest); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("MaterializeSkillToHost(symlink dest) err = %v, want ports.ErrPathEscape", err)
	}
	if entries, _ := os.ReadDir(outsideTarget); len(entries) != 0 {
		t.Fatalf("symlink destination leaked %d files outside root", len(entries))
	}

	// Pre-existing symlinked subdir `scripts` inside real destDir must also fail before writing ANY file.
	realDest := t.TempDir()
	if err := os.Symlink(outsideTarget, filepath.Join(realDest, "scripts")); err != nil {
		t.Fatalf("symlink scripts: %v", err)
	}
	if _, err := h.mgr.MaterializeSkillToHost(ctx, ownedSkillID, 0, realDest); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("MaterializeSkillToHost(symlink scripts/) err = %v, want ports.ErrPathEscape", err)
	}
	if _, err := os.Stat(filepath.Join(realDest, "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected zero partial writes when scripts/ is a symlink, but SKILL.md exists")
	}

	// 10. SHA-256 verification BEFORE workspace materialization: tamper one blob -> reject with ErrDigestMismatch
	// and write ZERO files to destination.
	listedOwned, err := h.mgr.ListFiles(ctx, ownedSkillID, 0)
	if err != nil {
		t.Fatalf("ListFiles ownedSkillID: %v", err)
	}
	for _, f := range listedOwned {
		if f.Path == "scripts/summarize.py" {
			h.blobs.Tamper(f.BlobSHA, []byte("# tampered bytes of matching length? no!"))
		}
	}
	tamperDest := t.TempDir()
	if _, err := h.mgr.MaterializeSkillToHost(ctx, ownedSkillID, 0, tamperDest); !errors.Is(err, ports.ErrDigestMismatch) {
		t.Fatalf("MaterializeSkillToHost(tampered blob) err = %v, want ports.ErrDigestMismatch", err)
	}
	if entries, _ := os.ReadDir(tamperDest); len(entries) != 0 {
		t.Fatalf("tampered blob left %d partial files in workspace", len(entries))
	}

	// 11. MaterializeBot with unsafe skill directory name or escaping box path -> ports.ErrPathEscape, zero partial writes.
	badNameSkillID := "01J0SKLBAD0000000000000009"
	if err := h.skills.Put(ctx, mcpskills.Skill{
		ID:          badNameSkillID,
		AccountID:   acmeAccountID,
		Name:        "../escape-skill",
		Description: "Bad name",
		Source:      "authored",
		Revision:    1,
		Digest:      "sha256:bad",
		ContentRef:  "blob:bad",
		Enabled:     true,
	}); err != nil {
		t.Fatalf("seed bad-name skill: %v", err)
	}
	if _, err := h.mgr.PutFile(ctx, badNameSkillID, PutFileInput{Path: "SKILL.md", Content: []byte("x")}); err != nil {
		t.Fatalf("PutFile bad-name skill: %v", err)
	}
	if _, err := h.mgr.AttachBotSkill(ctx, scoutBotID, badNameSkillID); err != nil {
		t.Fatalf("AttachBotSkill bad-name skill: %v", err)
	}
	badBotDest := t.TempDir()
	if _, err := h.mgr.MaterializeBot(ctx, scoutBotID, WorkspaceTarget{HostSkillsDir: badBotDest}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("MaterializeBot(unsafe skill name) err = %v, want ports.ErrPathEscape", err)
	}
	if entries, _ := os.ReadDir(badBotDest); len(entries) != 0 {
		t.Fatalf("unsafe skill name wrote %d entries", len(entries))
	}
	box := boxfake.NewBox()
	if _, err := h.mgr.MaterializeBot(ctx, atlasBotID, WorkspaceTarget{Box: box, BoxSkillsDir: "/etc/evil"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("MaterializeBot(escaping box path) err = %v, want ports.ErrPathEscape", err)
	}
}

// TestAC3_AttachDetachBotSkillPreservesOtherGrants verifies AC-3:
// Given `attachBotSkill` and `detachBotSkill` for `atlas`, when called, then
// only the target `skill` grant changes while existing MCP, builtin, and
// delegate grants stay intact.
func TestAC3_AttachDetachBotSkillPreservesOtherGrants(t *testing.T) {
	h := newTestHarness(t)
	ctx := ports.WithAccount(context.Background(), acmeAccountID)

	// Seed unrelated grants on atlas: mcp, builtin, delegate, and another skill grant.
	seedGrants := []bots.BotGrant{
		{ID: "01J0GRNTMCP000000000000001", AccountID: acmeAccountID, BotID: atlasBotID, Kind: "mcp", Ref: "github"},
		{ID: "01J0GRNTBLT000000000000002", AccountID: acmeAccountID, BotID: atlasBotID, Kind: "builtin", Ref: "browser"},
		{ID: "01J0GRNTDLG000000000000003", AccountID: acmeAccountID, BotID: atlasBotID, Kind: "delegate", Ref: scoutBotID},
		{ID: "01J0GRNTSKL000000000000004", AccountID: acmeAccountID, BotID: atlasBotID, Kind: "skill", Ref: otherSkillID},
	}
	for _, g := range seedGrants {
		if err := h.grants.Put(ctx, g); err != nil {
			t.Fatalf("seed grant %s: %v", g.Kind, err)
		}
	}

	// Attach csv-report to atlas twice (must be idempotent).
	g1, err := h.mgr.AttachBotSkill(ctx, atlasBotID, csvSkillID)
	if err != nil {
		t.Fatalf("AttachBotSkill #1: %v", err)
	}
	if g1.Kind != GrantKindSkill || g1.Ref != csvSkillID || g1.BotID != atlasBotID {
		t.Fatalf("unexpected grant: %+v", g1)
	}
	g2, err := h.mgr.AttachBotSkill(ctx, atlasBotID, csvSkillID)
	if err != nil {
		t.Fatalf("AttachBotSkill #2 (idempotent): %v", err)
	}
	if g2.ID != g1.ID {
		t.Fatalf("idempotent AttachBotSkill created duplicate grant %q != %q", g2.ID, g1.ID)
	}

	// Verify all 4 original grants + 1 new skill grant are present.
	allAfterAttach, err := h.mgr.listAllBotGrants(ctx, atlasBotID)
	if err != nil {
		t.Fatalf("listAllBotGrants: %v", err)
	}
	if len(allAfterAttach) != 5 {
		t.Fatalf("grant count after attach = %d, want 5", len(allAfterAttach))
	}
	assertHasGrant(t, allAfterAttach, "mcp", "github")
	assertHasGrant(t, allAfterAttach, "builtin", "browser")
	assertHasGrant(t, allAfterAttach, "delegate", scoutBotID)
	assertHasGrant(t, allAfterAttach, "skill", otherSkillID)
	assertHasGrant(t, allAfterAttach, "skill", csvSkillID)

	// Materialize both skills, then detach csv-report and verify PruneDetached cleans it up.
	if _, err := h.mgr.PutFiles(ctx, csvSkillID, sampleCSVBundleInputs(), "owner@acme.test", ""); err != nil {
		t.Fatalf("PutFiles csv: %v", err)
	}
	if _, err := h.mgr.PutFile(ctx, otherSkillID, PutFileInput{
		Path: "SKILL.md", Content: []byte("---\nname: invoice-audit\ndescription: Audit invoices.\n---\n"),
	}); err != nil {
		t.Fatalf("PutFile other: %v", err)
	}
	hostDir := DefaultHostSkillsDir(t.TempDir())
	if _, err := h.mgr.MaterializeBot(ctx, atlasBotID, WorkspaceTarget{HostSkillsDir: hostDir}); err != nil {
		t.Fatalf("MaterializeBot before detach: %v", err)
	}

	// Detach csv-report twice (must be idempotent and preserve all other grants).
	if err := h.mgr.DetachBotSkill(ctx, atlasBotID, csvSkillID); err != nil {
		t.Fatalf("DetachBotSkill #1: %v", err)
	}
	if err := h.mgr.DetachBotSkill(ctx, atlasBotID, csvSkillID); err != nil {
		t.Fatalf("DetachBotSkill #2 (idempotent): %v", err)
	}

	allAfterDetach, err := h.mgr.listAllBotGrants(ctx, atlasBotID)
	if err != nil {
		t.Fatalf("listAllBotGrants after detach: %v", err)
	}
	if len(allAfterDetach) != 4 {
		t.Fatalf("grant count after detach = %d, want 4", len(allAfterDetach))
	}
	assertHasGrant(t, allAfterDetach, "mcp", "github")
	assertHasGrant(t, allAfterDetach, "builtin", "browser")
	assertHasGrant(t, allAfterDetach, "delegate", scoutBotID)
	assertHasGrant(t, allAfterDetach, "skill", otherSkillID)
	for _, g := range allAfterDetach {
		if g.Kind == GrantKindSkill && g.Ref == csvSkillID {
			t.Fatalf("detached skill grant still present: %+v", g)
		}
	}

	// Re-materialize with PruneDetached=true removes csv-report/ while preserving invoice-audit/.
	if _, err := h.mgr.MaterializeBot(ctx, atlasBotID, WorkspaceTarget{HostSkillsDir: hostDir, PruneDetached: true}); err != nil {
		t.Fatalf("MaterializeBot after detach: %v", err)
	}
	if _, err := os.Stat(filepath.Join(hostDir, "csv-report")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected detached csv-report/ to be pruned, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(hostDir, "invoice-audit", "SKILL.md")); err != nil {
		t.Fatalf("expected attached invoice-audit/SKILL.md to stay intact: %v", err)
	}
}

// TestAC4_TenantIsolationApprovalsConcurrencyAndTelemetry verifies AC-4 and NFRs:
// tenant isolation, missing-account fail-closed, script approval invalidation on
// script SHA-256 change, idempotency keys, concurrent revision CAS safety under
// -race, and structured cap.cap_skill_files logging without leaking content.
func TestAC4_TenantIsolationApprovalsConcurrencyAndTelemetry(t *testing.T) {
	h := newTestHarness(t)
	acmeCtx := WithRunID(ports.WithAccount(context.Background(), acmeAccountID), "01J0RUNAC40000000000000001")
	globexCtx := ports.WithAccount(context.Background(), globexAccountID)
	noAcctCtx := context.Background()

	// 1. Missing account context fails closed with ports.ErrMissingAccount.
	if _, err := h.mgr.PutFile(noAcctCtx, csvSkillID, PutFileInput{Path: "SKILL.md", Content: []byte("x")}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("PutFile(no account) err = %v, want ErrMissingAccount", err)
	}
	if _, err := h.mgr.ListFiles(noAcctCtx, csvSkillID, 0); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("ListFiles(no account) err = %v, want ErrMissingAccount", err)
	}
	if _, err := h.mgr.GetFile(noAcctCtx, csvSkillID, 0, "SKILL.md"); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("GetFile(no account) err = %v, want ErrMissingAccount", err)
	}
	if _, err := h.mgr.DeleteFile(noAcctCtx, csvSkillID, "SKILL.md"); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("DeleteFile(no account) err = %v, want ErrMissingAccount", err)
	}
	if _, err := h.mgr.AttachBotSkill(noAcctCtx, atlasBotID, csvSkillID); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("AttachBotSkill(no account) err = %v, want ErrMissingAccount", err)
	}
	if err := h.mgr.DetachBotSkill(noAcctCtx, atlasBotID, csvSkillID); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("DetachBotSkill(no account) err = %v, want ErrMissingAccount", err)
	}
	if _, err := h.mgr.MaterializeBot(noAcctCtx, atlasBotID, WorkspaceTarget{HostSkillsDir: t.TempDir()}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("MaterializeBot(no account) err = %v, want ErrMissingAccount", err)
	}

	// Populate acme skill with a script containing a secret marker to ensure logs never echo content.
	secretMarker := "DO_NOT_LOG_SUPER_SECRET_BODY_99999"
	v1Script := "#!/usr/bin/env python3\n# " + secretMarker + "\nprint('v1')\n"
	putRes, err := h.mgr.PutFile(acmeCtx, csvSkillID, PutFileInput{
		Path:           "scripts/summarize.py",
		Content:        []byte(v1Script),
		Executable:     true,
		Author:         "owner@acme.test",
		IdempotencyKey: "idem-key-1",
	})
	if err != nil {
		t.Fatalf("PutFile acme: %v", err)
	}

	// 2. Cross-tenant isolation: globex gets ErrNotFound on every operation targeting acme's skill or atlas.
	if _, err := h.mgr.GetFile(globexCtx, csvSkillID, 0, "scripts/summarize.py"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetFile err = %v, want ErrNotFound", err)
	}
	if _, err := h.mgr.ListFiles(globexCtx, csvSkillID, 0); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant ListFiles err = %v, want ErrNotFound", err)
	}
	if _, err := h.mgr.PutFile(globexCtx, csvSkillID, PutFileInput{Path: "SKILL.md", Content: []byte("hijack")}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant PutFile err = %v, want ErrNotFound", err)
	}
	if _, err := h.mgr.DeleteFile(globexCtx, csvSkillID, "scripts/summarize.py"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant DeleteFile err = %v, want ErrNotFound", err)
	}
	if _, err := h.mgr.AttachBotSkill(globexCtx, globexBotID, csvSkillID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant AttachBotSkill(acme skill to globex bot) err = %v, want ErrNotFound", err)
	}
	if _, err := h.mgr.AttachBotSkill(globexCtx, atlasBotID, globexSkillID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant AttachBotSkill(globex skill to atlas) err = %v, want ErrNotFound", err)
	}
	if _, err := h.mgr.MaterializeSkillToHost(globexCtx, csvSkillID, 0, t.TempDir()); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant MaterializeSkillToHost err = %v, want ErrNotFound", err)
	}
	if _, err := h.mgr.MaterializeBot(globexCtx, atlasBotID, WorkspaceTarget{HostSkillsDir: t.TempDir()}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant MaterializeBot err = %v, want ErrNotFound", err)
	}

	// 3. Idempotency-Key retry returns identical result without bumping revision; payload mismatch returns ErrConflict.
	retryRes, err := h.mgr.PutFile(acmeCtx, csvSkillID, PutFileInput{
		Path:           "scripts/summarize.py",
		Content:        []byte(v1Script),
		Executable:     true,
		Author:         "owner@acme.test",
		IdempotencyKey: "idem-key-1",
	})
	if err != nil {
		t.Fatalf("idempotent retry PutFile: %v", err)
	}
	if retryRes.Revision != putRes.Revision || retryRes.Digest != putRes.Digest {
		t.Fatalf("idempotent retry bumped revision: got rev %d, want %d", retryRes.Revision, putRes.Revision)
	}
	if _, err := h.mgr.PutFile(acmeCtx, csvSkillID, PutFileInput{
		Path:           "scripts/summarize.py",
		Content:        []byte("different payload"),
		Executable:     true,
		Author:         "owner@acme.test",
		IdempotencyKey: "idem-key-1",
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("idempotency key reuse with different payload err = %v, want ErrConflict", err)
	}

	// 4. Script approval invalidation when scripts/summarize.py changes SHA-256.
	v1SHA := sha256Hex([]byte(v1Script))
	if err := h.approvals.Record(acmeCtx, ports.SkillScriptApproval{
		SkillID:      csvSkillID,
		ScriptPath:   "scripts/summarize.py",
		ScriptSHA256: v1SHA,
		Runtime:      ports.SkillScriptRuntimePython3,
		ApprovedBy:   ownerUserID,
	}); err != nil {
		t.Fatalf("Record script approval: %v", err)
	}
	if _, err := h.approvals.Lookup(acmeCtx, csvSkillID, "scripts/summarize.py", v1SHA); err != nil {
		t.Fatalf("Lookup active approval before edit: %v", err)
	}
	if _, err := h.mgr.PutFile(acmeCtx, csvSkillID, PutFileInput{
		Path:       "scripts/summarize.py",
		Content:    []byte("#!/usr/bin/env python3\nprint('v2')\n"),
		Executable: true,
		Author:     "owner@acme.test",
	}); err != nil {
		t.Fatalf("PutFile v2 script: %v", err)
	}
	if _, err := h.approvals.Lookup(acmeCtx, csvSkillID, "scripts/summarize.py", v1SHA); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected old script approval to be revoked after script edit, got err=%v", err)
	}

	// 5. Concurrent writers on the same skill under -race: CAS guarantees no lost updates.
	const workers = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := h.mgr.PutFile(acmeCtx, otherSkillID, PutFileInput{
				Path:    fmt.Sprintf("references/note-%d.md", idx),
				Content: []byte(fmt.Sprintf("note %d", idx)),
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)

	succeeded := 0
	for err := range errs {
		if err == nil {
			succeeded++
		} else if !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("unexpected concurrent PutFile error: %v", err)
		}
	}
	if succeeded < 1 {
		t.Fatalf("expected at least 1 concurrent writer to succeed, got %d", succeeded)
	}
	finalOther, err := h.skills.Get(acmeCtx, otherSkillID)
	if err != nil {
		t.Fatalf("skills.Get otherSkillID: %v", err)
	}
	if finalOther.Revision != 1+succeeded {
		t.Fatalf("final revision = %d, want %d (1 + %d successes)", finalOther.Revision, 1+succeeded, succeeded)
	}
	finalFiles, err := h.mgr.ListFiles(acmeCtx, otherSkillID, 0)
	if err != nil {
		t.Fatalf("ListFiles otherSkillID: %v", err)
	}
	if len(finalFiles) != succeeded {
		t.Fatalf("final file count = %d, want %d", len(finalFiles), succeeded)
	}

	// 6. Structured logging emits cap.cap_skill_files with required fields and NEVER logs file content.
	rawLogs := h.logBuf.String()
	if strings.Contains(rawLogs, secretMarker) {
		t.Fatalf("structured logs leaked file content!")
	}
	foundEvent := false
	for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		if rec["msg"] == LogEvent && rec["account_id"] == acmeAccountID && rec["run_id"] == "01J0RUNAC40000000000000001" {
			if rec["outcome"] == nil || rec["version"] == nil || rec["commit"] == nil {
				t.Fatalf("log event missing required fields: %v", rec)
			}
			foundEvent = true
			break
		}
	}
	if !foundEvent {
		t.Fatalf("expected structured %s log event with account_id and run_id; logs:\n%s", LogEvent, rawLogs)
	}
}

func assertHasGrant(t *testing.T, grants []bots.BotGrant, kind, ref string) {
	t.Helper()
	for _, g := range grants {
		if g.Kind == kind && g.Ref == ref {
			return
		}
	}
	t.Fatalf("missing expected grant (kind=%q, ref=%q) in %+v", kind, ref, grants)
}
