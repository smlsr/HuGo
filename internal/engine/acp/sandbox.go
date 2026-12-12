package acp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ErrSandboxUnavailable is returned on Linux when bubblewrap (bwrap) isolation
// is required but no bwrap executable is available.
var ErrSandboxUnavailable = errors.New("acp: bubblewrap (bwrap) required on Linux but not found")

// SandboxMode controls bubblewrap process isolation for spawned ACP agents.
type SandboxMode int

const (
	// SandboxAuto enforces bubblewrap on Linux and runs directly on non-Linux hosts.
	SandboxAuto SandboxMode = iota
	// SandboxRequired always wraps the spawned ACP agent in bubblewrap (failing closed if unavailable).
	SandboxRequired
	// SandboxDisabled disables bubblewrap wrapping (intended only for unit/fixture tests).
	SandboxDisabled
)

// SandboxSpec describes the filesystem isolation layout applied by bubblewrap.
type SandboxSpec struct {
	Provider            string
	Command             string
	Args                []string
	WorkDir             string
	HomeDir             string
	HugoDataDir         string
	ProviderSignInPaths map[string][]string
	ExtraMaskPaths      []string
	ReadOnlySignIn      bool
	// StatFunc optionally overrides os.Stat for deterministic unit tests.
	StatFunc func(string) (os.FileInfo, error)
}

// DefaultProviderSignInPaths returns the canonical per-CLI sign-in files and
// directories under homeDir so other engines' credentials are masked when
// launching one ACP provider (docs/spec/DESIGN.md §15).
func DefaultProviderSignInPaths(homeDir string) map[string][]string {
	if strings.TrimSpace(homeDir) == "" {
		return nil
	}
	h := filepath.Clean(homeDir)
	return map[string][]string{
		"claude": {
			filepath.Join(h, ".claude"),
			filepath.Join(h, ".claude.json"),
		},
		"codex": {
			filepath.Join(h, ".codex"),
		},
		"gemini": {
			filepath.Join(h, ".gemini"),
			filepath.Join(h, ".config", "gemini"),
		},
		"cursor": {
			filepath.Join(h, ".cursor"),
		},
		"aider": {
			filepath.Join(h, ".aider"),
			filepath.Join(h, ".config", "aider"),
		},
		"copilot": {
			filepath.Join(h, ".config", "github-copilot"),
		},
	}
}

func shouldUseSandbox(mode SandboxMode, goos string) bool {
	switch mode {
	case SandboxRequired:
		return true
	case SandboxDisabled:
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

// BuildBwrapArgs constructs deterministic bubblewrap arguments isolating an ACP
// agent process with a private /tmp, read-only root filesystem, writable
// workspace, masked HUGO state (~/.hugo including hugo.db / hugod.db), and
// masked sign-in directories/files belonging to all other CLI providers.
func BuildBwrapArgs(spec SandboxSpec) ([]string, error) {
	if strings.TrimSpace(spec.Command) == "" {
		return nil, errors.New("acp: sandbox command must not be empty")
	}
	statFn := spec.StatFunc
	if statFn == nil {
		statFn = os.Stat
	}

	args := []string{
		"--die-with-parent",
		"--unshare-pid",
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
	}

	if wd := strings.TrimSpace(spec.WorkDir); wd != "" {
		cleanWD := filepath.Clean(wd)
		args = append(args, "--bind", cleanWD, cleanWD, "--chdir", cleanWD)
	}

	signInMap := spec.ProviderSignInPaths
	if signInMap == nil && strings.TrimSpace(spec.HomeDir) != "" {
		signInMap = DefaultProviderSignInPaths(spec.HomeDir)
	}

	activeProvider := strings.ToLower(strings.TrimSpace(spec.Provider))
	activeSet := make(map[string]struct{})
	if activePaths, ok := signInMap[activeProvider]; ok {
		bindFlag := "--bind"
		if spec.ReadOnlySignIn {
			bindFlag = "--ro-bind"
		}
		for _, raw := range activePaths {
			p := cleanAbsPath(raw)
			if p == "" {
				continue
			}
			activeSet[p] = struct{}{}
			if _, err := statFn(p); err == nil {
				args = append(args, bindFlag, p, p)
			}
		}
	}

	// Collect sibling providers' sign-in paths plus explicit ExtraMaskPaths in
	// deterministic sorted order.
	maskSet := make(map[string]struct{})
	for prov, paths := range signInMap {
		if strings.EqualFold(prov, activeProvider) {
			continue
		}
		for _, raw := range paths {
			p := cleanAbsPath(raw)
			if p == "" {
				continue
			}
			if _, isActive := activeSet[p]; isActive {
				continue
			}
			maskSet[p] = struct{}{}
		}
	}
	for _, raw := range spec.ExtraMaskPaths {
		if p := cleanAbsPath(raw); p != "" {
			maskSet[p] = struct{}{}
		}
	}

	masked := make([]string, 0, len(maskSet))
	for p := range maskSet {
		masked = append(masked, p)
	}
	sort.Strings(masked)

	for _, p := range masked {
		args = appendMaskPath(args, p, statFn)
	}

	// Always mask HUGO's data directory (~/.hugo, holding hugo.db / hugod.db /
	// keychain fallback) last so it cannot be exposed even if WorkDir overlaps HomeDir.
	hugoDir := strings.TrimSpace(spec.HugoDataDir)
	if hugoDir == "" && strings.TrimSpace(spec.HomeDir) != "" {
		hugoDir = filepath.Join(filepath.Clean(spec.HomeDir), ".hugo")
	}
	if p := cleanAbsPath(hugoDir); p != "" {
		args = appendMaskPath(args, p, statFn)
	}

	args = append(args, "--", spec.Command)
	args = append(args, spec.Args...)
	return args, nil
}

func cleanAbsPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}

func appendMaskPath(args []string, p string, statFn func(string) (os.FileInfo, error)) []string {
	info, err := statFn(p)
	if err != nil {
		return args
	}
	if info.IsDir() {
		return append(args, "--tmpfs", p)
	}
	return append(args, "--ro-bind", "/dev/null", p)
}

var allowedChildEnvKeys = map[string]struct{}{
	"PATH":            {},
	"HOME":            {},
	"USER":            {},
	"LOGNAME":         {},
	"SHELL":           {},
	"LANG":            {},
	"LC_ALL":          {},
	"TERM":            {},
	"TZ":              {},
	"XDG_CONFIG_HOME": {},
	"XDG_CACHE_HOME":  {},
	"XDG_DATA_HOME":   {},
	"XDG_RUNTIME_DIR": {},
}

// ScrubChildEnv constructs a minimal allowlisted environment for the spawned
// ACP agent process, stripping all HUGO and third-party secret variables.
func ScrubChildEnv(hostEnv []string, extraEnv []string, sandboxed bool) []string {
	envMap := make(map[string]string, len(allowedChildEnvKeys)+len(extraEnv)+1)
	for _, kv := range hostEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if _, allowed := allowedChildEnvKeys[k]; allowed {
			envMap[k] = v
		}
	}
	if sandboxed {
		envMap["TMPDIR"] = "/tmp"
	}
	for _, kv := range extraEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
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
		out = append(out, fmt.Sprintf("%s=%s", k, envMap[k]))
	}
	return out
}

func currentGOOS() string {
	return runtime.GOOS
}
