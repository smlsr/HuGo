package fakes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestCapabilitiesSkillFileAndApprovalFakes(t *testing.T) {
	clk := NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	blobs := NewMemoryBlobs(clk)
	files := NewMemorySkillFileRepo(clk, blobs)
	approvals := NewMemorySkillScriptApprovalRepo(clk)
	runner := NewFakeSkillScriptRunner(ScriptedScriptStep{
		Result: ports.SkillScriptResult{ExitCode: 0, Stdout: "ok\n"},
	})

	noAcct := context.Background()
	acme := ports.WithAccount(noAcct, "01J0ACME000000000000000001")
	globex := ports.WithAccount(noAcct, "01J0GLBX000000000000000002")

	// Path validation rejects traversal, absolute paths, and unlisted roots.
	for _, bad := range []string{"", "/etc/passwd", "../secret.sh", "scripts/../SKILL.md", `scripts\run.sh`, "unknown/file.txt", "scripts/"} {
		if err := ports.ValidateSkillFilePath(bad); !errors.Is(err, ports.ErrInvalidInput) {
			t.Errorf("ValidateSkillFilePath(%q) = %v, want ErrInvalidInput", bad, err)
		}
	}

	scriptBody := []byte("#!/usr/bin/env bash\necho hi\n")
	info, err := blobs.Put(acme, bytes.NewReader(scriptBody), "text/x-shellscript")
	if err != nil {
		t.Fatalf("blobs.Put: %v", err)
	}
	sf := ports.SkillFile{
		SkillID:     "01J0SKIL000000000000000001",
		Revision:    1,
		Path:        "scripts/check.sh",
		BlobSHA:     info.SHA256,
		Size:        info.Size,
		ContentType: info.ContentType,
		Executable:  true,
		SHA256:      info.SHA256,
	}
	if err := files.PutFile(noAcct, sf); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("PutFile without account: got %v, want ErrMissingAccount", err)
	}
	if err := files.PutFile(acme, sf); err != nil {
		t.Fatalf("PutFile acme: %v", err)
	}
	if _, err := files.GetFile(globex, sf.SkillID, 1, sf.Path); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetFile: got %v, want ErrNotFound", err)
	}

	dest := t.TempDir()
	digest, err := files.Materialize(acme, sf.SkillID, 1, dest)
	if err != nil {
		t.Fatalf("Materialize: %v", err)
	}
	if digest != ports.ComputeSkillBundleDigest([]ports.SkillFile{sf}) {
		t.Fatalf("digest mismatch: got %q", digest)
	}
	gotBytes, err := os.ReadFile(filepath.Join(dest, "scripts", "check.sh"))
	if err != nil || !bytes.Equal(gotBytes, scriptBody) {
		t.Fatalf("materialized file mismatch: err=%v data=%q", err, gotBytes)
	}

	// Approval record, lookup, tenant isolation, and revoke.
	if err := approvals.Record(acme, ports.SkillScriptApproval{
		ID:           "01J0APPR000000000000000001",
		SkillID:      sf.SkillID,
		ScriptPath:   sf.Path,
		ScriptSHA256: info.SHA256,
		Runtime:      ports.SkillScriptRuntimeBash,
		ApprovedBy:   "01J0USER000000000000000001",
	}); err != nil {
		t.Fatalf("Record approval: %v", err)
	}
	if _, err := approvals.Lookup(globex, sf.SkillID, sf.Path, info.SHA256); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Lookup: got %v, want ErrNotFound", err)
	}
	gotAppr, err := approvals.Lookup(acme, sf.SkillID, sf.Path, info.SHA256)
	if err != nil || gotAppr.ID != "01J0APPR000000000000000001" {
		t.Fatalf("Lookup acme: got (%+v, %v)", gotAppr, err)
	}
	if err := approvals.Revoke(acme, gotAppr.ID, clk.Now()); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := approvals.Lookup(acme, sf.SkillID, sf.Path, info.SHA256); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Lookup after Revoke: got %v, want ErrNotFound", err)
	}

	res, err := runner.RunScript(acme, ports.SkillScriptRequest{
		SkillID:    sf.SkillID,
		Revision:   1,
		ScriptPath: sf.Path,
		Runtime:    ports.SkillScriptRuntimeBash,
	})
	if err != nil || res.ExitCode != 0 || res.Stdout != "ok\n" || len(runner.Calls()) != 1 {
		t.Fatalf("RunScript unexpected: res=%+v err=%v calls=%d", res, err, len(runner.Calls()))
	}
}

func TestCapabilitiesKnowledgeFake(t *testing.T) {
	clk := NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	tx := NewMemoryTx()
	repo := NewMemoryKnowledgeRepo(clk, tx)

	noAcct := context.Background()
	acme := ports.WithAccount(noAcct, "01J0ACME000000000000000001")
	globex := ports.WithAccount(noAcct, "01J0GLBX000000000000000002")

	entry := ports.KnowledgeEntry{
		Layer:     ports.KnowledgeLayerAgent,
		ScopeID:   "01J0BOT0000000000000000001",
		Key:       "report-style",
		Title:     "Report Style",
		Content:   "Always include metrics table.",
		Status:    ports.KnowledgeStatusActive,
		UpdatedBy: "bot:atlas",
	}
	if _, err := repo.PutIfRev(noAcct, entry, 0, ports.KnowledgeRevision{}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("PutIfRev without account: got %v, want ErrMissingAccount", err)
	}
	v1, err := repo.PutIfRev(acme, entry, 0, ports.KnowledgeRevision{Summary: "initial"})
	if err != nil || v1.Rev != 1 {
		t.Fatalf("PutIfRev v1: got (%+v, %v)", v1, err)
	}
	if _, err := repo.Get(globex, v1.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Get: got %v, want ErrNotFound", err)
	}

	// Stale baseRev must return ErrConflict without mutating.
	stale := v1
	stale.Content = "corrupted"
	if _, err := repo.PutIfRev(acme, stale, 99, ports.KnowledgeRevision{Summary: "stale"}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("stale PutIfRev: got %v, want ErrConflict", err)
	}
	unchanged, err := repo.Get(acme, v1.ID)
	if err != nil || unchanged.Content != entry.Content || unchanged.Rev != 1 {
		t.Fatalf("entry mutated after stale PutIfRev: %+v err=%v", unchanged, err)
	}

	// Matching baseRev increments rev and records revision; Undo restores prior content.
	v1.Content = "Updated style with summary."
	v2, err := repo.PutIfRev(acme, v1, 1, ports.KnowledgeRevision{Summary: "v2"})
	if err != nil || v2.Rev != 2 {
		t.Fatalf("PutIfRev v2: got (%+v, %v)", v2, err)
	}
	v3, err := repo.Undo(acme, v2.ID, 1, "user:owner")
	if err != nil || v3.Rev != 3 || v3.Content != entry.Content {
		t.Fatalf("Undo: got (%+v, %v)", v3, err)
	}
	revs, err := repo.ListRevisions(acme, v2.ID, ports.ListOpts{})
	if err != nil || len(revs.Items) != 3 {
		t.Fatalf("ListRevisions: got %d err=%v", len(revs.Items), err)
	}

	// Promote to global_knowledge creates proposed entry; Approve transitions to active.
	promoted, err := repo.Promote(acme, v3.ID, ports.KnowledgeLayerGlobal, "01J0ACME000000000000000001", "bot:atlas")
	if err != nil || promoted.Status != ports.KnowledgeStatusProposed || promoted.Layer != ports.KnowledgeLayerGlobal {
		t.Fatalf("Promote: got (%+v, %v)", promoted, err)
	}
	approved, err := repo.ApproveProposal(acme, promoted.ID, "01J0USER000000000000000001", promoted.Rev)
	if err != nil || approved.Status != ports.KnowledgeStatusActive || approved.Rev != 2 {
		t.Fatalf("ApproveProposal: got (%+v, %v)", approved, err)
	}

	// Tx rollback restores pre-tx state.
	sentinel := errors.New("abort")
	_ = tx.InTx(acme, func(txCtx context.Context) error {
		approved.Content = "rolled back"
		if _, err := repo.PutIfRev(txCtx, approved, approved.Rev, ports.KnowledgeRevision{Summary: "tx"}); err != nil {
			return err
		}
		return sentinel
	})
	afterTx, err := repo.Get(acme, approved.ID)
	if err != nil || afterTx.Rev != 2 {
		t.Fatalf("InTx rollback failed: got %+v err=%v", afterTx, err)
	}
}

func TestCapabilitiesVaultAndScrubberFakes(t *testing.T) {
	clk := NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	vault := NewMemoryCredentialVault(clk)

	noAcct := context.Background()
	acme := ports.WithAccount(noAcct, "01J0ACME000000000000000001")
	globex := ports.WithAccount(noAcct, "01J0GLBX000000000000000002")

	const secretPassword = "S3cr3t!Pass/word+2026="
	sum := sha256.Sum256([]byte(secretPassword))

	meta, err := vault.Create(acme, ports.CredentialCreateRequest{
		Scope:        ports.CredentialScopeAccount,
		Name:         "acme-crm-demo",
		Kind:         ports.CredentialKindLogin,
		SitePatterns: []string{"https://crm.acme.localtest.me/*", "https://*.acme.test/app/*"},
		Ciphertext:   sum[:],
		DEKWrapped:   []byte("wrapped-dek"),
		KeyVersion:   "kms-v1",
		AllowedTools: []string{"browser_use_credential"},
		CreatedBy:    "01J0USER000000000000000001",
		Payload:      map[string]string{"username": "demo@acme.test", "password": secretPassword},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := vault.GetMeta(globex, meta.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetMeta: got %v, want ErrNotFound", err)
	}

	// Ensure metadata JSON and structured logs never contain secret values.
	metaJSON, err := json.Marshal(meta)
	if err != nil || strings.Contains(string(metaJSON), secretPassword) {
		t.Fatalf("CredentialMeta leaked secret in JSON: err=%v", err)
	}

	// Un-granted bot is refused.
	if _, err := vault.ResolveForAction(acme, ports.ResolveCredentialRequest{
		CredentialID: meta.ID,
		BotID:        "01J0BOT0000000000000000001",
		Tool:         "browser_use_credential",
		Origin:       "https://crm.acme.localtest.me/login",
	}); !errors.Is(err, ports.ErrCredentialGrantDenied) {
		t.Fatalf("ResolveForAction without grant: got %v, want ErrCredentialGrantDenied", err)
	}

	if err := vault.SetBotGrants(acme, meta.ID, []string{"01J0BOT0000000000000000001"}, "01J0USER000000000000000001"); err != nil {
		t.Fatalf("SetBotGrants: %v", err)
	}

	// Disallowed origins (scheme downgrade, evil suffix, userinfo) must be rejected.
	for _, badOrigin := range []string{
		"http://crm.acme.localtest.me/login",
		"https://evilacme.test/app/login",
		"https://user:pass@crm.acme.localtest.me/login",
		"https://sub.acme.test/other",
	} {
		if _, err := vault.ResolveForAction(acme, ports.ResolveCredentialRequest{
			CredentialID: meta.ID,
			BotID:        "01J0BOT0000000000000000001",
			Tool:         "browser_use_credential",
			Origin:       badOrigin,
		}); !errors.Is(err, ports.ErrOriginNotAllowed) {
			t.Errorf("ResolveForAction(%q) = %v, want ErrOriginNotAllowed", badOrigin, err)
		}
	}

	resolved, err := vault.ResolveForAction(acme, ports.ResolveCredentialRequest{
		CredentialID: meta.ID,
		BotID:        "01J0BOT0000000000000000001",
		Tool:         "browser_use_credential",
		Origin:       "https://crm.acme.localtest.me/login",
	})
	if err != nil || resolved.Payload["password"] != secretPassword {
		t.Fatalf("ResolveForAction allowed: err=%v", err)
	}

	// ResolvedCredential must redact Payload from both JSON and slog.
	resJSON, _ := json.Marshal(resolved)
	if strings.Contains(string(resJSON), secretPassword) {
		t.Fatalf("ResolvedCredential leaked secret in JSON")
	}
	var logBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&logBuf, nil)).Info("resolve", slog.Any("cred", resolved))
	if strings.Contains(logBuf.String(), secretPassword) {
		t.Fatalf("ResolvedCredential leaked secret in slog: %s", logBuf.String())
	}

	// SecretScrubber strips raw, URL-encoded, and base64 encodings.
	scrubber := NewMemorySecretScrubber()
	scrubber.Register(secretPassword)
	dirty := strings.Join([]string{
		"raw=" + secretPassword,
		"q=" + url.QueryEscape(secretPassword),
		"b64=" + base64.StdEncoding.EncodeToString([]byte(secretPassword)),
		"rb64=" + base64.RawURLEncoding.EncodeToString([]byte(secretPassword)),
	}, " ")
	clean := scrubber.ScrubString(dirty)
	for _, needle := range []string{
		secretPassword,
		url.QueryEscape(secretPassword),
		base64.StdEncoding.EncodeToString([]byte(secretPassword)),
		base64.RawURLEncoding.EncodeToString([]byte(secretPassword)),
	} {
		if strings.Contains(clean, needle) {
			t.Errorf("ScrubString left %q in output %q", needle, clean)
		}
	}
	cleanBytes := scrubber.ScrubBytes([]byte(dirty))
	if string(cleanBytes) != clean {
		t.Errorf("ScrubBytes mismatch: got %q, want %q", string(cleanBytes), clean)
	}

	// Rotate CAS & Revoke.
	if _, err := vault.Rotate(acme, ports.CredentialRotateRequest{
		ID:              meta.ID,
		ExpectedVersion: 99,
		KeyVersion:      "kms-v2",
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("Rotate stale version: got %v, want ErrConflict", err)
	}
	rotated, err := vault.Rotate(acme, ports.CredentialRotateRequest{
		ID:              meta.ID,
		ExpectedVersion: 1,
		KeyVersion:      "kms-v2",
		Ciphertext:      []byte(hex.EncodeToString(sum[:])),
	})
	if err != nil || rotated.Version != 2 || rotated.KeyVersion != "kms-v2" {
		t.Fatalf("Rotate: got (%+v, %v)", rotated, err)
	}
	if err := vault.Revoke(acme, meta.ID, clk.Now()); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := vault.ResolveForAction(acme, ports.ResolveCredentialRequest{
		CredentialID: meta.ID,
		BotID:        "01J0BOT0000000000000000001",
		Origin:       "https://crm.acme.localtest.me/login",
	}); !errors.Is(err, ports.ErrCredentialRevoked) {
		t.Fatalf("ResolveForAction after Revoke: got %v, want ErrCredentialRevoked", err)
	}
}
