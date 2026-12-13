package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultTimeout bounds skill script execution when neither the manifest nor
	// the request specifies a timeout.
	DefaultTimeout = 30 * time.Second

	// MaxTimeout is the hard upper bound on per-invocation skill script execution.
	MaxTimeout = 10 * time.Minute

	// DefaultKillGracePeriod is the grace window between SIGTERM and SIGKILL
	// when terminating a timed-out or canceled host script process group.
	DefaultKillGracePeriod = 100 * time.Millisecond

	// DefaultMaxOutputBytes is the combined stdout+stderr output cap (10 MiB).
	DefaultMaxOutputBytes = ports.ExecMaxOutputBytes

	// SecretEnvPrefix prefixes environment variables injected for declared skill secrets.
	SecretEnvPrefix = "HUGO_SECRET_"

	venvDirName = ".venv"
)

// SecretDeliveryMode controls whether resolved vault credentials are injected
// via environment variables or JSON stdin. Secrets are NEVER passed via argv.
type SecretDeliveryMode string

const (
	// SecretDeliveryEnv injects resolved credentials as HUGO_SECRET_* env vars.
	SecretDeliveryEnv SecretDeliveryMode = "env"
	// SecretDeliveryStdin injects resolved credentials as JSON on standard input.
	SecretDeliveryStdin SecretDeliveryMode = "stdin"
)

// HostSandboxMode controls bubblewrap process isolation when executing scripts
// on host placement (when no companion ports.Box is configured).
type HostSandboxMode int

const (
	// HostSandboxAuto enforces bubblewrap (bwrap) on Linux and runs isolated
	// direct execution on non-Linux hosts.
	HostSandboxAuto HostSandboxMode = iota
	// HostSandboxRequired always requires bubblewrap and fails closed with
	// ErrSandboxUnavailable when bwrap is absent.
	HostSandboxRequired
	// HostSandboxDirect runs isolated host execution without bwrap (private
	// TMPDIR, scrubbed env, Setpgid process-group kill). Intended only for test
	// environments where Linux user namespaces / bwrap are unavailable.
	HostSandboxDirect
)

// HostSandboxSpec describes the filesystem isolation layout applied by
// bubblewrap for host-placed skill script execution.
type HostSandboxSpec struct {
	Command        string
	Args           []string
	WorkDir        string
	HomeDir        string
	HugoDataDir    string
	ExtraMaskPaths []string
	DisableNetwork bool
	// StatFunc optionally overrides os.Stat for deterministic unit tests.
	StatFunc func(string) (os.FileInfo, error)
}

var allowedHostEnvKeys = map[string]struct{}{
	"PATH":   {},
	"LANG":   {},
	"LC_ALL": {},
	"TERM":   {},
	"TZ":     {},
}

// BuildBwrapArgs constructs deterministic Linux bubblewrap arguments isolating
// a host-placed skill script with a private /tmp, read-only root filesystem,
// writable skill workspace, new session, PID namespace, and masked ~/.hugo
// (making ~/.hugo/hugo.db, hugod.db, and keychain files inaccessible).
func BuildBwrapArgs(spec HostSandboxSpec) ([]string, error) {
	if strings.TrimSpace(spec.Command) == "" {
		return nil, fmt.Errorf("%w: sandbox command must not be empty", ports.ErrInvalidInput)
	}
	wd := strings.TrimSpace(spec.WorkDir)
	if wd == "" {
		return nil, fmt.Errorf("%w: sandbox work directory must not be empty", ports.ErrInvalidInput)
	}
	if strings.ContainsRune(wd, '\x00') {
		return nil, fmt.Errorf("%w: sandbox work directory contains NUL byte", ports.ErrInvalidInput)
	}
	cleanWD := filepath.Clean(wd)

	statFn := spec.StatFunc
	if statFn == nil {
		statFn = os.Stat
	}

	// Resolve HUGO's data directory (~/.hugo, holding hugo.db / hugod.db /
	// keychain fallback) so it is always masked inside bubblewrap.
	hugoDir := strings.TrimSpace(spec.HugoDataDir)
	if hugoDir == "" && strings.TrimSpace(spec.HomeDir) != "" {
		hugoDir = filepath.Join(filepath.Clean(spec.HomeDir), ".hugo")
	}
	cleanHugoDir := cleanHostPath(hugoDir)
	if cleanHugoDir != "" && cleanWD == cleanHugoDir {
		return nil, fmt.Errorf("%w: sandbox work directory cannot equal HUGO data directory %q", ports.ErrPathEscape, cleanHugoDir)
	}
	workInsideHugo := cleanHugoDir != "" && isPathWithin(cleanWD, cleanHugoDir)

	args := []string{
		"--die-with-parent",
		"--unshare-pid",
		"--new-session",
	}
	if spec.DisableNetwork {
		args = append(args, "--unshare-net")
	}
	args = append(args,
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
	)

	// When WorkDir lives inside ~/.hugo (e.g. ~/.hugo/skills/<name>), mask
	// ~/.hugo with an empty tmpfs BEFORE bind-mounting WorkDir so hugo.db and
	// sibling data stay inaccessible while the skill workspace remains mounted.
	if workInsideHugo {
		args = appendBwrapMask(args, cleanHugoDir, statFn)
	}

	args = append(args,
		"--bind", cleanWD, cleanWD,
		"--chdir", cleanWD,
	)

	maskSet := make(map[string]struct{}, len(spec.ExtraMaskPaths))
	for _, raw := range spec.ExtraMaskPaths {
		if p := cleanHostPath(raw); p != "" {
			maskSet[p] = struct{}{}
		}
	}
	masked := make([]string, 0, len(maskSet))
	for p := range maskSet {
		masked = append(masked, p)
	}
	sort.Strings(masked)
	for _, p := range masked {
		args = appendBwrapMask(args, p, statFn)
	}

	// Otherwise mask ~/.hugo AFTER --bind WorkDir so even a WorkDir enclosing
	// HomeDir can never expose ~/.hugo/hugo.db.
	if cleanHugoDir != "" && !workInsideHugo {
		args = appendBwrapMask(args, cleanHugoDir, statFn)
	}

	args = append(args, "--", spec.Command)
	args = append(args, spec.Args...)
	return args, nil
}

func isPathWithin(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func cleanHostPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsRune(trimmed, '\x00') {
		return ""
	}
	return filepath.Clean(trimmed)
}

func appendBwrapMask(args []string, p string, statFn func(string) (os.FileInfo, error)) []string {
	info, err := statFn(p)
	if err != nil {
		return args
	}
	if info.IsDir() {
		return append(args, "--tmpfs", p)
	}
	return append(args, "--ro-bind", "/dev/null", p)
}

func shouldUseHostBwrap(mode HostSandboxMode, goos string) bool {
	switch mode {
	case HostSandboxRequired:
		return true
	case HostSandboxDirect:
		return false
	default:
		return goos == "linux"
	}
}

func resolveBwrapBinary(explicit string, lookPath func(string) (string, error)) (string, error) {
	if p := strings.TrimSpace(explicit); p != "" {
		return p, nil
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	p, err := lookPath("bwrap")
	if err != nil || strings.TrimSpace(p) == "" {
		return "", ErrSandboxUnavailable
	}
	return p, nil
}

// ScrubHostEnv builds a minimal allowlisted environment for host script
// execution, stripping all ambient daemon/cloud secrets and merging only the
// explicitly resolved skill secret environment variables.
func ScrubHostEnv(hostEnv []string, secretEnv map[string]string, workDir, tmpDir string, sandboxed bool) []string {
	envMap := make(map[string]string, len(allowedHostEnvKeys)+len(secretEnv)+5)
	for _, kv := range hostEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if _, allowed := allowedHostEnvKeys[k]; allowed {
			envMap[k] = v
		}
	}
	if _, hasPath := envMap["PATH"]; !hasPath {
		envMap["PATH"] = "/usr/local/bin:/usr/bin:/bin"
	}
	if sandboxed {
		envMap["TMPDIR"] = "/tmp"
	} else if tmpDir != "" {
		envMap["TMPDIR"] = tmpDir
	}
	if workDir != "" {
		envMap["HOME"] = workDir
	}
	envMap["PYTHONNOUSERSITE"] = "1"
	envMap["PYTHONDONTWRITEBYTECODE"] = "1"

	for k, v := range secretEnv {
		if strings.TrimSpace(k) == "" || strings.ContainsRune(k, '=') || strings.ContainsRune(k, '\x00') {
			continue
		}
		envMap[k] = v
	}

	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

// SecretEnvVarName formats a credential reference name (e.g. "acme-crm-demo")
// into its primary environment variable name ("HUGO_SECRET_ACME_CRM_DEMO").
func SecretEnvVarName(refName string) string {
	return SecretEnvPrefix + sanitizeEnvToken(refName)
}

// SecretFieldEnvVarName formats a credential reference name and payload field
// into a field-specific environment variable name
// (e.g. "HUGO_SECRET_ACME_CRM_DEMO_PASSWORD").
func SecretFieldEnvVarName(refName, field string) string {
	return SecretEnvPrefix + sanitizeEnvToken(refName) + "_" + sanitizeEnvToken(field)
}

func sanitizeEnvToken(raw string) string {
	var sb strings.Builder
	prevUnderscore := false
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
			sb.WriteRune(unicode.ToUpper(r))
			prevUnderscore = false
		default:
			if sb.Len() > 0 && !prevUnderscore {
				sb.WriteByte('_')
				prevUnderscore = true
			}
		}
	}
	out := strings.Trim(sb.String(), "_")
	if out == "" {
		return "VALUE"
	}
	if out[0] >= '0' && out[0] <= '9' {
		return "V_" + out
	}
	return out
}

// scrubberChain applies the per-invocation named *vault.Scrubber first (so
// declared secrets render as `[secret:<refName>]`) and then any shared run-level
// ports.SecretScrubber.
type scrubberChain struct {
	local  *vault.Scrubber
	shared ports.SecretScrubber
}

func newScrubberChain(shared ports.SecretScrubber) *scrubberChain {
	return &scrubberChain{
		local:  vault.NewScrubber(),
		shared: shared,
	}
}

func (c *scrubberChain) RegisterNamed(name, secret string) {
	if c == nil || secret == "" {
		return
	}
	c.local.RegisterNamed(name, secret)
	if c.shared != nil {
		if named, ok := c.shared.(vault.NamedSecretScrubber); ok {
			named.RegisterNamed(name, secret)
		} else {
			c.shared.Register(secret)
		}
	}
}

func (c *scrubberChain) ScrubString(in string) string {
	if c == nil || in == "" {
		return in
	}
	out := c.local.ScrubString(in)
	if c.shared != nil {
		out = c.shared.ScrubString(out)
	}
	return out
}

func (c *scrubberChain) ScrubBytes(in []byte) []byte {
	if c == nil || len(in) == 0 {
		return in
	}
	out := c.local.ScrubBytes(in)
	if c.shared != nil {
		out = c.shared.ScrubBytes(out)
	}
	return out
}

type scrubbedError struct {
	cause error
	msg   string
}

func (e *scrubbedError) Error() string { return e.msg }
func (e *scrubbedError) Unwrap() error { return e.cause }

func (c *scrubberChain) ScrubError(err error) error {
	if err == nil || c == nil {
		return err
	}
	orig := err.Error()
	clean := c.ScrubString(orig)
	if clean == orig {
		return err
	}
	return &scrubbedError{cause: err, msg: clean}
}

type resolvedSecrets struct {
	env      map[string]string
	stdin    []byte
	scrubber *scrubberChain
}

// resolveDeclaredSecrets validates that every requested secret reference is
// explicitly declared in the approved script's manifest.json `secrets[]`,
// resolves each credential via ports.CredentialVault, registers every secret
// value in the live SecretScrubber as `[secret:<refName>]`, and maps values
// strictly to env vars or JSON stdin (never argv).
func (r *Runner) resolveDeclaredSecrets(
	ctx context.Context,
	accountID, botID, conversationID, runID, runOrigin, actor string,
	mode ports.PolicyMode,
	effectiveKind ports.ActionKind,
	tainted bool,
	skill *ResolvedSkill,
	scriptSpec loader.ScriptSpec,
	reqSecretRefs []string,
	reqStdin []byte,
	delivery SecretDeliveryMode,
	explicitOrigin string,
) (resolvedSecrets, error) {
	sc := newScrubberChain(r.scrubber)

	declaredSet := make(map[string]struct{}, len(scriptSpec.Secrets))
	declaredOrder := make([]string, 0, len(scriptSpec.Secrets))
	for _, raw := range scriptSpec.Secrets {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, dup := declaredSet[name]; !dup {
			declaredSet[name] = struct{}{}
			declaredOrder = append(declaredOrder, name)
		}
	}

	var refsToResolve []string
	if len(reqSecretRefs) > 0 {
		seen := make(map[string]struct{}, len(reqSecretRefs))
		for _, raw := range reqSecretRefs {
			name := strings.TrimSpace(raw)
			if name == "" {
				continue
			}
			if _, ok := declaredSet[name]; !ok {
				return resolvedSecrets{scrubber: sc}, fmt.Errorf("%w: secret %q is not declared in manifest.json scripts[].secrets", ErrUndeclaredSecret, name)
			}
			if _, dup := seen[name]; !dup {
				seen[name] = struct{}{}
				refsToResolve = append(refsToResolve, name)
			}
		}
	} else {
		refsToResolve = declaredOrder
	}

	if len(refsToResolve) == 0 {
		return resolvedSecrets{
			stdin:    slices.Clone(reqStdin),
			scrubber: sc,
		}, nil
	}
	if r.vault == nil {
		return resolvedSecrets{scrubber: sc}, ErrVaultRequired
	}

	origin := strings.TrimSpace(explicitOrigin)
	if origin == "" && skill != nil && skill.Manifest != nil {
		origin = defaultOriginFromManifestSites(skill.Manifest.Sites)
	}

	vaultCtx := vault.WithRunID(ctx, runID)
	if actor != "" {
		vaultCtx = vault.WithActor(vaultCtx, actor)
	}
	vaultCtx = vault.WithPolicyContext(vaultCtx, vault.PolicyContext{
		ConversationID: conversationID,
		RunID:          runID,
		Origin:         runOrigin,
		Mode:           mode,
		Kind:           effectiveKind,
		Tainted:        tainted,
	})

	envMap := make(map[string]string, len(refsToResolve)*2)
	stdinSecrets := make(map[string]map[string]string, len(refsToResolve))

	for _, refName := range refsToResolve {
		resolved, err := r.vault.ResolveForAction(vaultCtx, ports.ResolveCredentialRequest{
			CredentialName: refName,
			BotID:          botID,
			Tool:           SkillRunScriptToolName,
			Origin:         origin,
		})
		if err != nil {
			return resolvedSecrets{scrubber: sc}, sc.ScrubError(fmt.Errorf("resolve secret %q: %w", refName, err))
		}

		// Register every resolved secret value immediately BEFORE building env/stdin
		// so even any downstream error or partial output is scrubbed as `[secret:<refName>]`.
		fieldKeys := make([]string, 0, len(resolved.Payload))
		for k := range resolved.Payload {
			fieldKeys = append(fieldKeys, k)
		}
		sort.Strings(fieldKeys)

		for _, k := range fieldKeys {
			val := resolved.Payload[k]
			if val == "" {
				continue
			}
			if k == "username" && resolved.Meta.UsernameHint != nil && val == *resolved.Meta.UsernameHint {
				continue
			}
			sc.RegisterNamed(refName, val)
		}

		if delivery == SecretDeliveryStdin {
			cp := make(map[string]string, len(resolved.Payload))
			for _, k := range fieldKeys {
				cp[k] = resolved.Payload[k]
			}
			stdinSecrets[refName] = cp
			continue
		}

		for _, k := range fieldKeys {
			envMap[SecretFieldEnvVarName(refName, k)] = resolved.Payload[k]
		}
		if primary, ok := pickPrimarySecretValue(resolved.Payload, resolved.Meta.UsernameHint); ok {
			envMap[SecretEnvVarName(refName)] = primary
		}
	}

	if delivery == SecretDeliveryStdin {
		payload := map[string]any{
			"secrets": stdinSecrets,
		}
		if len(reqStdin) > 0 {
			payload["stdin"] = string(reqStdin)
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			return resolvedSecrets{scrubber: sc}, sc.ScrubError(fmt.Errorf("encode stdin secrets: %w", err))
		}
		encoded = append(encoded, '\n')
		return resolvedSecrets{
			stdin:    encoded,
			scrubber: sc,
		}, nil
	}

	return resolvedSecrets{
		env:      envMap,
		stdin:    slices.Clone(reqStdin),
		scrubber: sc,
	}, nil
}

func pickPrimarySecretValue(payload map[string]string, usernameHint *string) (string, bool) {
	if len(payload) == 0 {
		return "", false
	}
	if len(payload) == 1 {
		for _, v := range payload {
			if v != "" {
				return v, true
			}
		}
		return "", false
	}
	preferred := []string{"api_token", "token", "password", "secret", "value", "totp_seed"}
	for _, k := range preferred {
		if v := payload[k]; v != "" {
			return v, true
		}
	}
	keys := make([]string, 0, len(payload))
	for k := range payload {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := payload[k]
		if v == "" {
			continue
		}
		if k == "username" && usernameHint != nil && v == *usernameHint {
			continue
		}
		return v, true
	}
	return "", false
}

func defaultOriginFromManifestSites(sites []string) string {
	for _, raw := range sites {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if strings.Contains(s, "://") {
			// Strip wildcard suffix while keeping a concrete path ("https://host/*" -> "https://host/").
			if idx := strings.Index(s, "*"); idx >= 0 {
				prefix := s[:idx]
				// Skip wildcard host patterns like https://*.example.com/*
				if strings.HasSuffix(prefix, "://") {
					continue
				}
				return prefix
			}
			return s
		}
		if strings.HasPrefix(s, "*.") || strings.Contains(s, "*") {
			continue
		}
		return "https://" + s + "/"
	}
	return ""
}

// cappedOutputBuffer bounds total captured bytes across stdout and stderr while
// streaming bytes through a live *vault.Scrubber ScrubbingWriter so secrets are
// never partially leaked across chunk or truncation boundaries.
type cappedOutputBuffer struct {
	remaining *atomic.Int64
	truncated *atomic.Bool
	mu        sync.Mutex
	buf       bytes.Buffer
}

func newCappedOutputBuffer(remaining *atomic.Int64, truncated *atomic.Bool) *cappedOutputBuffer {
	return &cappedOutputBuffer{
		remaining: remaining,
		truncated: truncated,
	}
}

func (w *cappedOutputBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		rem := w.remaining.Load()
		if rem <= 0 {
			w.truncated.Store(true)
			return len(p), nil
		}
		take := int64(len(p))
		if take > rem {
			take = rem
		}
		if w.remaining.CompareAndSwap(rem, rem-take) {
			w.mu.Lock()
			_, _ = w.buf.Write(p[:take])
			w.mu.Unlock()
			if take < int64(len(p)) {
				w.truncated.Store(true)
			}
			return len(p), nil
		}
	}
}

func (w *cappedOutputBuffer) Bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.buf.Bytes())
}

func validateRequirementsFile(reqFile string) (string, error) {
	trimmed := strings.TrimSpace(reqFile)
	if trimmed == "" {
		return "", nil
	}
	if err := ports.ValidateSkillFilePath(trimmed); err != nil {
		return "", fmt.Errorf("%w: invalid requirementsFile %q: %v", ports.ErrInvalidInput, trimmed, err)
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("%w: requirementsFile must not start with '-'", ports.ErrInvalidInput)
	}
	return trimmed, nil
}

func buildScriptArgv(pythonBin string, rt ports.SkillScriptRuntime, scriptPath string, args []string) []string {
	var argv []string
	switch rt {
	case ports.SkillScriptRuntimePython3:
		bin := pythonBin
		if bin == "" {
			bin = "python3"
		}
		argv = make([]string, 0, 2+len(args))
		argv = append(argv, bin, scriptPath)
		argv = append(argv, args...)
	case ports.SkillScriptRuntimeBash:
		argv = make([]string, 0, 3+len(args))
		argv = append(argv, "bash", "--", scriptPath)
		argv = append(argv, args...)
	}
	return argv
}

func resolveBoxCwd(reqWorkDir, skillBoxWorkDir, skillName, skillID string) (string, error) {
	raw := strings.TrimSpace(reqWorkDir)
	if raw == "" {
		raw = strings.TrimSpace(skillBoxWorkDir)
	}
	if raw == "" {
		dirName := strings.TrimSpace(skillName)
		if dirName == "" {
			dirName = skillID
		}
		raw = path.Join(".hugo/skills", dirName)
	}
	if strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: invalid box working directory", ports.ErrPathEscape)
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: box working directory escapes home", ports.ErrPathEscape)
		}
	}
	var cleaned string
	if strings.HasPrefix(raw, "/") {
		cleaned = path.Clean(raw)
		if cleaned != ports.BoxHomeDir && !strings.HasPrefix(cleaned, ports.BoxHomeDir+"/") {
			return "", fmt.Errorf("%w: box working directory %q outside %s", ports.ErrPathEscape, raw, ports.BoxHomeDir)
		}
	} else {
		cleaned = path.Clean(path.Join(ports.BoxHomeDir, raw))
		if cleaned != ports.BoxHomeDir && !strings.HasPrefix(cleaned, ports.BoxHomeDir+"/") {
			return "", fmt.Errorf("%w: box working directory %q escapes %s", ports.ErrPathEscape, raw, ports.BoxHomeDir)
		}
	}
	return cleaned, nil
}

func (r *Runner) execInBox(
	ctx context.Context,
	box ports.Box,
	skill *ResolvedSkill,
	scriptSpec loader.ScriptSpec,
	req ports.SkillScriptRequest,
	rt ports.SkillScriptRuntime,
	scriptSHA256 string,
	timeout time.Duration,
	secrets resolvedSecrets,
) (ports.SkillScriptResult, error) {
	cwd, err := resolveBoxCwd(req.WorkDir, skill.BoxWorkDir, skill.Name, skill.ID)
	if err != nil {
		return ports.SkillScriptResult{}, err
	}

	// Optional TOCTOU check: if the box already has the materialized script file
	// on disk, verify its SHA-256 matches scriptSHA256 before running.
	if bf := box.Files(); bf != nil {
		scriptBoxPath := path.Join(cwd, req.ScriptPath)
		if readRes, readErr := bf.Read(ctx, ports.FileReadRequest{Path: scriptBoxPath}); readErr == nil && readRes != nil {
			sum := sha256Hex(readRes.Data)
			if sum != scriptSHA256 {
				return ports.SkillScriptResult{}, fmt.Errorf("%w: materialized box script %q digest %s does not match approved digest %s",
					ports.ErrDigestMismatch, req.ScriptPath, sum, scriptSHA256)
			}
		} else if readErr != nil && !errors.Is(readErr, ports.ErrBoxFileNotFound) && !errors.Is(readErr, ports.ErrNotFound) {
			return ports.SkillScriptResult{}, secrets.scrubber.ScrubError(fmt.Errorf("verify box script %q: %w", req.ScriptPath, readErr))
		}
	}

	pythonBin := "python3"
	if rt == ports.SkillScriptRuntimePython3 && strings.TrimSpace(scriptSpec.RequirementsFile) != "" {
		reqFile, reqErr := validateRequirementsFile(scriptSpec.RequirementsFile)
		if reqErr != nil {
			return ports.SkillScriptResult{}, reqErr
		}
		venvPython, venvErr := r.ensureBoxVenv(ctx, box, cwd, reqFile, timeout)
		if venvErr != nil {
			return ports.SkillScriptResult{}, secrets.scrubber.ScrubError(venvErr)
		}
		pythonBin = venvPython
	}

	argv := buildScriptArgv(pythonBin, rt, req.ScriptPath, req.Args)
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var remaining atomic.Int64
	remaining.Store(int64(r.maxOutputBytes))
	var truncated atomic.Bool

	stdoutCap := newCappedOutputBuffer(&remaining, &truncated)
	stderrCap := newCappedOutputBuffer(&remaining, &truncated)
	stdoutScrub := secrets.scrubber.local.NewScrubbingWriter(stdoutCap)
	stderrScrub := secrets.scrubber.local.NewScrubbingWriter(stderrCap)

	chunks := make(chan ports.ExecChunk, 64)
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		for ch := range chunks {
			switch ch.Stream {
			case ports.ExecStreamStderr:
				_, _ = stderrScrub.Write(ch.Data)
			default:
				_, _ = stdoutScrub.Write(ch.Data)
			}
		}
	}()

	start := r.now()
	timeoutMs := int(timeout / time.Millisecond)
	if timeoutMs <= 0 {
		timeoutMs = 1
	}
	execRes, execErr := box.Exec(execCtx, ports.ExecRequest{
		Argv:      argv,
		Cwd:       cwd,
		Env:       secrets.env,
		TimeoutMs: timeoutMs,
		Stdin:     secrets.stdin,
	}, chunks)
	<-drainDone
	_ = stdoutScrub.Close()
	_ = stderrScrub.Close()
	elapsed := r.now().Sub(start)
	if elapsed < 0 {
		elapsed = 0
	}

	stdoutBytes := secrets.scrubber.ScrubBytes(stdoutCap.Bytes())
	stderrBytes := secrets.scrubber.ScrubBytes(stderrCap.Bytes())

	res := ports.SkillScriptResult{
		Stdout:    string(stdoutBytes),
		Stderr:    string(stderrBytes),
		Duration:  elapsed,
		Truncated: truncated.Load(),
		OutputSHA: computeOutputSHA(stdoutBytes, stderrBytes),
	}
	if execRes != nil {
		res.ExitCode = execRes.ExitCode
		res.TimedOut = execRes.TimedOut
		if execRes.Truncated {
			res.Truncated = true
		}
	}
	if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		if execRes == nil {
			res.ExitCode = -1
		}
	}
	if execErr != nil {
		// If the command simply timed out and produced an ExecResult, return the
		// scrubbed result cleanly without leaking secret material in errors.
		if res.TimedOut && execRes != nil && errors.Is(execErr, context.DeadlineExceeded) {
			return res, nil
		}
		return res, secrets.scrubber.ScrubError(execErr)
	}
	return res, nil
}

// ensureBoxVenv provisions a skill-local Python virtualenv inside the companion
// computer for scriptSpec.RequirementsFile without exposing any vaulted secrets
// during `python3 -m venv` or `pip install`.
func (r *Runner) ensureBoxVenv(ctx context.Context, box ports.Box, cwd, requirementsFile string, timeout time.Duration) (string, error) {
	venvRel := path.Join(venvDirName, "bin", "python3")
	venvAbs := path.Join(cwd, venvRel)
	if bf := box.Files(); bf != nil {
		if _, err := bf.Stat(ctx, ports.FileStatRequest{Path: venvAbs}); err == nil {
			return venvRel, nil
		}
	}

	venvCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	timeoutMs := int(timeout / time.Millisecond)
	if timeoutMs <= 0 {
		timeoutMs = 1
	}

	runStep := func(argv []string) error {
		ch := make(chan ports.ExecChunk, 16)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for range ch {
			}
		}()
		res, err := box.Exec(venvCtx, ports.ExecRequest{
			Argv:      argv,
			Cwd:       cwd,
			Env:       nil, // Never expose vaulted credentials to venv/pip setup.
			TimeoutMs: timeoutMs,
		}, ch)
		<-done
		if err != nil {
			return err
		}
		if res != nil && (res.TimedOut || res.ExitCode != 0) {
			return fmt.Errorf("venv setup %v exited with code %d (timed_out=%t)", argv[0], res.ExitCode, res.TimedOut)
		}
		return nil
	}

	if err := runStep([]string{"python3", "-m", "venv", venvDirName}); err != nil {
		return "", fmt.Errorf("create skill venv: %w", err)
	}
	pipBin := path.Join(venvDirName, "bin", "pip")
	if err := runStep([]string{pipBin, "install", "--no-input", "--disable-pip-version-check", "-r", requirementsFile}); err != nil {
		return "", fmt.Errorf("install skill requirements %q: %w", requirementsFile, err)
	}
	return venvRel, nil
}

func (r *Runner) execOnHost(
	ctx context.Context,
	skill *ResolvedSkill,
	scriptSpec loader.ScriptSpec,
	req ports.SkillScriptRequest,
	rt ports.SkillScriptRuntime,
	scriptSHA256 string,
	timeout time.Duration,
	secrets resolvedSecrets,
) (ports.SkillScriptResult, error) {
	workDir := strings.TrimSpace(req.WorkDir)
	if workDir == "" && skill != nil {
		workDir = strings.TrimSpace(skill.WorkDir)
	}
	if workDir == "" {
		return ports.SkillScriptResult{}, fmt.Errorf("%w: host work directory is required when Box is not configured", ports.ErrInvalidInput)
	}
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		return ports.SkillScriptResult{}, fmt.Errorf("resolve host work directory: %w", err)
	}
	absWorkDir = filepath.Clean(absWorkDir)

	// Verify the on-disk script inside absWorkDir via os.OpenRoot (rejects symlink
	// escapes) and re-check its SHA-256 right before spawning (prevents TOCTOU).
	if err := verifyHostScriptDigest(absWorkDir, req.ScriptPath, scriptSHA256); err != nil {
		return ports.SkillScriptResult{}, err
	}

	useBwrap := shouldUseHostBwrap(r.hostSandboxMode, r.goos)
	bwrapBin := ""
	if useBwrap {
		bwrapBin, err = resolveBwrapBinary(r.bwrapBinary, r.lookPath)
		if err != nil {
			return ports.SkillScriptResult{}, err
		}
	}

	homeDir := strings.TrimSpace(r.hostHomeDir)
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}

	var privateTmp string
	if !useBwrap {
		privateTmp, err = os.MkdirTemp("", "hugo-skill-tmp-*")
		if err != nil {
			return ports.SkillScriptResult{}, fmt.Errorf("create private temp dir: %w", err)
		}
		defer func() { _ = os.RemoveAll(privateTmp) }()
	}

	pythonBin := "python3"
	if rt == ports.SkillScriptRuntimePython3 && strings.TrimSpace(scriptSpec.RequirementsFile) != "" {
		reqFile, reqErr := validateRequirementsFile(scriptSpec.RequirementsFile)
		if reqErr != nil {
			return ports.SkillScriptResult{}, reqErr
		}
		venvPython, venvErr := r.ensureHostVenv(ctx, absWorkDir, homeDir, privateTmp, useBwrap, bwrapBin, reqFile, timeout)
		if venvErr != nil {
			return ports.SkillScriptResult{}, secrets.scrubber.ScrubError(venvErr)
		}
		pythonBin = venvPython
	}

	argv := buildScriptArgv(pythonBin, rt, req.ScriptPath, req.Args)
	cmdName := argv[0]
	cmdArgs := argv[1:]
	if useBwrap {
		bwrapArgs, bwrapErr := BuildBwrapArgs(HostSandboxSpec{
			Command:        cmdName,
			Args:           cmdArgs,
			WorkDir:        absWorkDir,
			HomeDir:        homeDir,
			HugoDataDir:    r.hugoDataDir,
			ExtraMaskPaths: r.extraMaskPaths,
			DisableNetwork: r.disableHostNet,
		})
		if bwrapErr != nil {
			return ports.SkillScriptResult{}, bwrapErr
		}
		cmdName = bwrapBin
		cmdArgs = bwrapArgs
	}

	env := ScrubHostEnv(r.hostBaseEnv(), secrets.env, absWorkDir, privateTmp, useBwrap)
	return r.spawnHostProcess(ctx, cmdName, cmdArgs, absWorkDir, env, secrets.stdin, timeout, secrets.scrubber)
}

func verifyHostScriptDigest(absWorkDir, scriptPath, expectedSHA256 string) error {
	root, err := os.OpenRoot(absWorkDir)
	if err != nil {
		return fmt.Errorf("open skill workspace root: %w", err)
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(filepath.FromSlash(scriptPath))
	if err != nil {
		return fmt.Errorf("%w: open materialized script %q: %v", ports.ErrPathEscape, scriptPath, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat materialized script %q: %w", scriptPath, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: script %q is not a regular file", ports.ErrPathEscape, scriptPath)
	}
	data, err := io.ReadAll(io.LimitReader(f, ports.MaxSkillBundleBytes+1))
	if err != nil {
		return fmt.Errorf("read materialized script %q: %w", scriptPath, err)
	}
	if int64(len(data)) > ports.MaxSkillBundleBytes {
		return fmt.Errorf("%w: script %q exceeds max bundle size", ports.ErrInvalidInput, scriptPath)
	}
	gotSHA := sha256Hex(data)
	if gotSHA != expectedSHA256 {
		return fmt.Errorf("%w: materialized host script %q digest %s does not match approved digest %s",
			ports.ErrDigestMismatch, scriptPath, gotSHA, expectedSHA256)
	}
	return nil
}

func (r *Runner) ensureHostVenv(
	ctx context.Context,
	absWorkDir, homeDir, privateTmp string,
	useBwrap bool,
	bwrapBin, requirementsFile string,
	timeout time.Duration,
) (string, error) {
	venvRel := filepath.Join(venvDirName, "bin", "python3")
	if info, err := os.Stat(filepath.Join(absWorkDir, venvRel)); err == nil && !info.IsDir() {
		return filepath.ToSlash(venvRel), nil
	}

	// Never expose vaulted secrets to venv creation or pip install.
	env := ScrubHostEnv(r.hostBaseEnv(), nil, absWorkDir, privateTmp, useBwrap)
	runStep := func(command string, args ...string) error {
		cName := command
		cArgs := args
		if useBwrap {
			var err error
			cArgs, err = BuildBwrapArgs(HostSandboxSpec{
				Command:        command,
				Args:           args,
				WorkDir:        absWorkDir,
				HomeDir:        homeDir,
				HugoDataDir:    r.hugoDataDir,
				ExtraMaskPaths: r.extraMaskPaths,
				DisableNetwork: r.disableHostNet,
			})
			if err != nil {
				return err
			}
			cName = bwrapBin
		}
		res, err := r.spawnHostProcess(ctx, cName, cArgs, absWorkDir, env, nil, timeout, newScrubberChain(r.scrubber))
		if err != nil {
			return err
		}
		if res.TimedOut || res.ExitCode != 0 {
			return fmt.Errorf("venv setup %s exited with code %d (timed_out=%t)", command, res.ExitCode, res.TimedOut)
		}
		return nil
	}

	if err := runStep("python3", "-m", "venv", venvDirName); err != nil {
		return "", fmt.Errorf("create host skill venv: %w", err)
	}
	pipBin := filepath.Join(venvDirName, "bin", "pip")
	if err := runStep(pipBin, "install", "--no-input", "--disable-pip-version-check", "-r", requirementsFile); err != nil {
		return "", fmt.Errorf("install host skill requirements %q: %w", requirementsFile, err)
	}
	return filepath.ToSlash(venvRel), nil
}

func (r *Runner) spawnHostProcess(
	ctx context.Context,
	cmdName string,
	cmdArgs []string,
	absWorkDir string,
	env []string,
	stdin []byte,
	timeout time.Duration,
	sc *scrubberChain,
) (ports.SkillScriptResult, error) {
	if err := ctx.Err(); err != nil {
		return ports.SkillScriptResult{}, err
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var remaining atomic.Int64
	remaining.Store(int64(r.maxOutputBytes))
	var truncated atomic.Bool

	stdoutCap := newCappedOutputBuffer(&remaining, &truncated)
	stderrCap := newCappedOutputBuffer(&remaining, &truncated)
	stdoutScrub := sc.local.NewScrubbingWriter(stdoutCap)
	stderrScrub := sc.local.NewScrubbingWriter(stderrCap)

	cmd := exec.CommandContext(execCtx, cmdName, cmdArgs...)
	cmd.Dir = absWorkDir
	cmd.Env = env
	configureProcessGroup(cmd)
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	cmd.Stdout = stdoutScrub
	cmd.Stderr = stderrScrub

	var killed atomic.Bool
	cmd.Cancel = func() error {
		killed.Store(true)
		if cmd.Process != nil {
			killProcessGroup(cmd.Process.Pid, r.killGracePeriod)
		}
		return nil
	}
	cmd.WaitDelay = r.killGracePeriod + 250*time.Millisecond

	start := r.now()
	if err := cmd.Start(); err != nil {
		return ports.SkillScriptResult{}, sc.ScrubError(fmt.Errorf("start skill script: %w", err))
	}
	pgid := cmd.Process.Pid

	waitErr := cmd.Wait()
	if killed.Load() {
		waitProcessGroupGone(pgid)
	}

	_ = stdoutScrub.Close()
	_ = stderrScrub.Close()

	elapsed := r.now().Sub(start)
	if elapsed < 0 {
		elapsed = 0
	}

	stdoutBytes := sc.ScrubBytes(stdoutCap.Bytes())
	stderrBytes := sc.ScrubBytes(stderrCap.Bytes())

	timedOut := errors.Is(execCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
	res := ports.SkillScriptResult{
		ExitCode:  exitCodeFromWaitError(waitErr),
		Stdout:    string(stdoutBytes),
		Stderr:    string(stderrBytes),
		Duration:  elapsed,
		TimedOut:  timedOut,
		Truncated: truncated.Load(),
		OutputSHA: computeOutputSHA(stdoutBytes, stderrBytes),
	}

	if ctx.Err() != nil && !timedOut {
		return res, ctx.Err()
	}
	return res, nil
}

func (r *Runner) hostBaseEnv() []string {
	if r.baseEnv != nil {
		return r.baseEnv
	}
	return os.Environ()
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func computeOutputSHA(stdout, stderr []byte) string {
	h := sha256.New()
	_, _ = h.Write(stdout)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(stderr)
	return hex.EncodeToString(h.Sum(nil))
}

func currentGOOS() string {
	return runtime.GOOS
}
