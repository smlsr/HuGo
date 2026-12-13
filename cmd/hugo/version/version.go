// Package version formats build-time stamped CLI version metadata from
// internal/buildinfo without hard-coding version literals or reading git at runtime.
package version

import (
	"fmt"
	"io"
	"os"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/cmd/hugo/core"
	"github.com/hugo-ai/hugo/internal/buildinfo"
)

// Info holds the build-time stamped CLI version, commit, and target platform.
type Info struct {
	Version     string `json:"version"`
	BaseVersion string `json:"baseVersion"`
	Build       string `json:"build"`
	Commit      string `json:"commit"`
	ShortHash   string `json:"shortHash"`
	BuildDate   string `json:"buildDate"`
	Platform    string `json:"platform"`
	GoVersion   string `json:"goVersion"`
}

// Current returns the build-time stamped metadata for this binary.
func Current() Info {
	return Info{
		Version:     buildinfo.FullVersion(),
		BaseVersion: buildinfo.BaseVersion,
		Build:       buildinfo.BuildNumber,
		Commit:      buildinfo.Commit(),
		ShortHash:   buildinfo.ShortHash(),
		BuildDate:   buildinfo.Built(),
		Platform:    runtime.GOOS + "/" + runtime.GOARCH,
		GoVersion:   runtime.Version(),
	}
}

// Line returns the canonical 5-part version string.
func (i Info) Line() string {
	return i.Version
}

// Details returns a human-readable single-line summary including commit, build date, and platform.
func (i Info) Details() string {
	return fmt.Sprintf(
		"hugo %s (commit %s, built %s, platform %s, %s)",
		i.Version,
		i.ShortHash,
		i.BuildDate,
		i.Platform,
		i.GoVersion,
	)
}

// Map returns the JSON-serializable metadata map.
func (i Info) Map() map[string]any {
	return map[string]any{
		"version":     i.Version,
		"baseVersion": i.BaseVersion,
		"build":       i.Build,
		"commit":      i.Commit,
		"shortHash":   i.ShortHash,
		"buildDate":   i.BuildDate,
		"platform":    i.Platform,
		"goVersion":   i.GoVersion,
	}
}

// Write emits the current CLI build metadata to w (defaulting to os.Stdout if nil)
// as JSON or plain text.
func Write(w io.Writer, asJSON, verbose bool) error {
	if w == nil {
		w = os.Stdout
	}
	info := Current()
	if asJSON {
		return core.WriteJSON(w, info.Map())
	}
	if verbose {
		_, err := fmt.Fprintln(w, info.Details())
		return err
	}
	_, err := fmt.Fprintln(w, info.Line())
	return err
}

// NewCommand wraps core.NewVersionCommand with `--verbose` support so local
// invocations can print full build-time commit, build date, and platform details
// while honoring `--socket`, `--cloud`, `HUGOD_SOCKET`, and `HUGO_CLOUD_URL`.
func NewCommand(deps *core.Deps) *cobra.Command {
	var verbose bool
	cmd := core.NewVersionCommand(deps)
	baseRunE := cmd.RunE
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "Print version with commit, build date, and platform")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		if verbose {
			if deps == nil {
				return Write(os.Stdout, false, true)
			}
			target, err := deps.ResolveTarget(false, false)
			if err != nil {
				return err
			}
			if target.Kind == core.TargetNone {
				asJSON := deps.Options != nil && deps.Options.JSON
				return Write(deps.Stdout, asJSON, true)
			}
		}
		return baseRunE(c, args)
	}
	return cmd
}
