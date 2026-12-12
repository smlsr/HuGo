package ports

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	// MaxSkillBundleBytes is the maximum aggregate byte size of all files in a
	// multi-file skill bundle (10 MiB, per docs/spec/EXTENSIONS.md and D-041).
	MaxSkillBundleBytes int64 = 10 * 1024 * 1024

	// MaxSkillBundleFiles is the maximum number of files in a single multi-file
	// skill bundle (per docs/spec/EXTENSIONS.md and D-041).
	MaxSkillBundleFiles = 50
)

// SkillScriptRuntime identifies an allowed script interpreter declared in a
// skill's manifest.json (D-041).
type SkillScriptRuntime string

const (
	// SkillScriptRuntimePython3 runs Python 3 scripts inside the sandbox.
	SkillScriptRuntimePython3 SkillScriptRuntime = "python3"
	// SkillScriptRuntimeBash runs Bash scripts inside the sandbox.
	SkillScriptRuntimeBash SkillScriptRuntime = "bash"
)

// Valid reports whether r is a supported skill script runtime.
func (r SkillScriptRuntime) Valid() bool {
	return r == SkillScriptRuntimePython3 || r == SkillScriptRuntimeBash
}

// SkillFile describes one content-addressed file belonging to a specific
// revision of a multi-file skill bundle (`skill_files` table in
// 0009_capabilities.sql / bot/0002_capabilities.sql).
type SkillFile struct {
	SkillID     string    `json:"skill_id"`
	Revision    int       `json:"revision"`
	Path        string    `json:"path"`
	AccountID   string    `json:"account_id"`
	BlobSHA     string    `json:"blob_sha"`
	Size        int64     `json:"size"`
	ContentType string    `json:"content_type"`
	Executable  bool      `json:"executable"`
	SHA256      string    `json:"sha256"`
	CreatedAt   time.Time `json:"created_at"`
}

// SkillScriptApproval records explicit human digest-pinned consent to execute
// one script path at an exact SHA-256 content digest (`skill_script_approvals`
// table in 0009_capabilities.sql / bot/0002_capabilities.sql).
type SkillScriptApproval struct {
	ID           string             `json:"id"`
	AccountID    string             `json:"account_id"`
	SkillID      string             `json:"skill_id"`
	ScriptPath   string             `json:"script_path"`
	ScriptSHA256 string             `json:"script_sha256"`
	Runtime      SkillScriptRuntime `json:"runtime"`
	ApprovedBy   string             `json:"approved_by"`
	ApprovedAt   time.Time          `json:"approved_at"`
	RevokedAt    *time.Time         `json:"revoked_at,omitempty"`
}

// SkillScriptRequest describes one sandboxed skill script execution submitted
// to SkillScriptRunner.RunScript (owned by CAP-SKILL-EXEC).
type SkillScriptRequest struct {
	AccountID  string             `json:"account_id,omitempty"`
	BotID      string             `json:"bot_id,omitempty"`
	RunID      string             `json:"run_id,omitempty"`
	SkillID    string             `json:"skill_id"`
	Revision   int                `json:"revision"`
	ScriptPath string             `json:"script_path"`
	Runtime    SkillScriptRuntime `json:"runtime"`
	Args       []string           `json:"args,omitempty"`
	Stdin      []byte             `json:"-"`
	Timeout    time.Duration      `json:"timeout,omitempty"`
	SecretRefs []string           `json:"secret_refs,omitempty"`
	WorkDir    string             `json:"work_dir,omitempty"`
	Tainted    bool               `json:"tainted,omitempty"`
}

// SkillScriptResult captures the scrubbed output and exit status of a
// SkillScriptRunner.RunScript invocation.
type SkillScriptResult struct {
	ExitCode  int           `json:"exit_code"`
	Stdout    string        `json:"stdout"`
	Stderr    string        `json:"stderr"`
	Duration  time.Duration `json:"duration"`
	TimedOut  bool          `json:"timed_out,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
	OutputSHA string        `json:"output_sha,omitempty"`
}

// ValidateSkillFilePath enforces the CR-003 / D-041 multi-file skill path
// allowlist: relative POSIX paths only, no "..", no leading slash, no
// backslashes or control characters, restricted to SKILL.md, manifest.json,
// replay.yaml, or paths under scripts/, references/, or assets/.
func ValidateSkillFilePath(path string) error {
	if path == "" {
		return fmt.Errorf("%w: empty skill file path", ErrInvalidInput)
	}
	if strings.HasPrefix(path, "/") || strings.HasSuffix(path, "/") {
		return fmt.Errorf("%w: skill file path must be relative without trailing slash", ErrInvalidInput)
	}
	if strings.ContainsRune(path, '\\') {
		return fmt.Errorf("%w: skill file path must use POSIX forward slashes", ErrInvalidInput)
	}
	for _, r := range path {
		if r == 0 || unicode.IsControl(r) {
			return fmt.Errorf("%w: skill file path contains control character", ErrInvalidInput)
		}
	}
	segs := strings.Split(path, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: skill file path contains illegal segment", ErrInvalidInput)
		}
	}
	switch path {
	case "SKILL.md", "manifest.json", "replay.yaml":
		return nil
	}
	if len(segs) >= 2 {
		switch segs[0] {
		case "scripts", "references", "assets":
			return nil
		}
	}
	return fmt.Errorf("%w: skill file path outside allowed skill layout", ErrInvalidInput)
}

// ComputeSkillBundleDigest computes the canonical SHA-256 digest of a skill
// bundle over sorted (path, sha256, mode) entries (D-041).
func ComputeSkillBundleDigest(files []SkillFile) string {
	ordered := slices.Clone(files)
	slices.SortFunc(ordered, func(a, b SkillFile) int {
		return strings.Compare(a.Path, b.Path)
	})
	h := sha256.New()
	for _, f := range ordered {
		mode := "0644"
		if f.Executable {
			mode = "0755"
		}
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\n", f.Path, f.SHA256, mode)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SkillFileRepo persists and materializes content-addressed multi-file skill
// bundles scoped to the caller's account via RequireAccount(ctx) (D-041).
type SkillFileRepo interface {
	ListFiles(ctx context.Context, skillID string, revision int) ([]SkillFile, error)
	GetFile(ctx context.Context, skillID string, revision int, path string) (SkillFile, error)
	PutFile(ctx context.Context, file SkillFile) error
	DeleteFile(ctx context.Context, skillID string, revision int, path string) error
	Materialize(ctx context.Context, skillID string, revision int, destDir string) (string, error)
}

// SkillScriptApprovalRepo stores digest-pinned human approvals for executable
// skill scripts scoped to the caller's account via RequireAccount(ctx) (D-041).
type SkillScriptApprovalRepo interface {
	Lookup(ctx context.Context, skillID, scriptPath, scriptSHA256 string) (SkillScriptApproval, error)
	Record(ctx context.Context, approval SkillScriptApproval) error
	Revoke(ctx context.Context, id string, revokedAt time.Time) error
	ListBySkill(ctx context.Context, skillID string) ([]SkillScriptApproval, error)
}

// SkillScriptRunner executes an approved Python or Bash script from a skill
// bundle inside a sandboxed workspace (implemented by CAP-SKILL-EXEC).
type SkillScriptRunner interface {
	RunScript(ctx context.Context, req SkillScriptRequest) (SkillScriptResult, error)
}
