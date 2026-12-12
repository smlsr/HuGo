// Package cli implements the `hugo plugin` developer and operator workflow:
// init, validate, pack, publish, install, and publisher signing key setup
// (ticket PLG-CLI, docs/spec/EXTENSIONS.md, docs/spec/DESIGN.md §13).
package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for PLG-CLI.
	LogEvent = "plg.plg_cli"

	// DefaultPluginVersion is the initial SemVer written by `hugo plugin init`.
	DefaultPluginVersion = "0.1.0"

	// DefaultPluginLicense is the default SPDX license written by `hugo plugin init`.
	DefaultPluginLicense = "Apache-2.0"

	// DefaultPluginAuthor is the fallback author name written by `hugo plugin init`.
	DefaultPluginAuthor = "HUGO Developer"

	pluginSchemaURL = "https://agent-plugins.org/schemas/1.1.0/plugin.schema.json"
	mcpSchemaURL    = "https://agent-plugins.org/schemas/1.1.0/mcp.schema.json"
	fallbackMinHugo = "0.1.0"
)

var (
	// ErrPluginExists indicates the target scaffold directory already contains a plugin.
	ErrPluginExists = fmt.Errorf("%w: plugin directory already exists", ports.ErrConflict)

	placeholderPattern = regexp.MustCompile(`\$\{[^}]*\}`)
)

// ScaffoldOptions configures `Scaffold` (`hugo plugin init`).
type ScaffoldOptions struct {
	Name        string
	Dir         string
	Version     string
	Description string
	Author      string
	License     string
	MCPURL      string
	SkillName   string
	Force       bool
}

// ScaffoldResult reports the files created by `Scaffold`.
type ScaffoldResult struct {
	Name      string   `json:"name"`
	Version   string   `json:"version"`
	Dir       string   `json:"dir"`
	MCPServer string   `json:"mcp_server"`
	Skill     string   `json:"skill"`
	Files     []string `json:"files"`
}

// Scaffold creates a minimal, valid HUGO plugin directory containing plugin.json,
// mcp.json, hugo.json, one MCP server (pinned stdio in hugo.json by default, or
// remote streamable-http in mcp.json when MCPURL is provided), one bundled skill
// (`skills/<skill>/SKILL.md`), and README.md.
func Scaffold(opts ScaffoldOptions) (*ScaffoldResult, error) {
	name := strings.TrimSpace(opts.Name)
	if err := bundle.ValidateName(name); err != nil {
		return nil, fmt.Errorf("plugin init: %w", err)
	}

	version := strings.TrimSpace(opts.Version)
	if version == "" {
		version = DefaultPluginVersion
	}
	if err := bundle.ValidateSemVer(version); err != nil {
		return nil, fmt.Errorf("plugin init: %w", err)
	}

	skillName := strings.TrimSpace(opts.SkillName)
	if skillName == "" {
		skillName = name
	}
	if err := bundle.ValidateName(skillName); err != nil {
		return nil, fmt.Errorf("plugin init: skill name: %w", err)
	}

	description := strings.TrimSpace(opts.Description)
	if description == "" {
		description = fmt.Sprintf("Minimal HUGO plugin scaffold for %s.", name)
	}
	if placeholderPattern.MatchString(description) {
		return nil, fmt.Errorf("plugin init: description: %w", bundle.ErrPlaceholderRejected)
	}

	author := strings.TrimSpace(opts.Author)
	if author == "" {
		author = DefaultPluginAuthor
	}
	if placeholderPattern.MatchString(author) {
		return nil, fmt.Errorf("plugin init: author: %w", bundle.ErrPlaceholderRejected)
	}

	license := strings.TrimSpace(opts.License)
	if license == "" {
		license = DefaultPluginLicense
	}
	if placeholderPattern.MatchString(license) {
		return nil, fmt.Errorf("plugin init: license: %w", bundle.ErrPlaceholderRejected)
	}

	mcpURL := strings.TrimSpace(opts.MCPURL)
	if placeholderPattern.MatchString(mcpURL) {
		return nil, fmt.Errorf("plugin init: mcp url: %w", bundle.ErrPlaceholderRejected)
	}

	targetDir := strings.TrimSpace(opts.Dir)
	if targetDir == "" {
		targetDir = name
	}
	targetDir = filepath.Clean(targetDir)

	if !opts.Force {
		if info, err := os.Lstat(filepath.Join(targetDir, "plugin.json")); err == nil && info != nil {
			return nil, fmt.Errorf("%w: %s already contains plugin.json (pass --force to overwrite)", ErrPluginExists, targetDir)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("plugin init: inspect target directory: %w", err)
		}
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return nil, fmt.Errorf("plugin init: create plugin directory: %w", err)
	}

	files, err := renderScaffoldFiles(name, version, description, author, license, mcpURL, skillName)
	if err != nil {
		return nil, err
	}

	root, err := os.OpenRoot(targetDir)
	if err != nil {
		return nil, fmt.Errorf("plugin init: open plugin root: %w", err)
	}
	defer func() { _ = root.Close() }()

	if err := root.MkdirAll(filepath.Join("skills", skillName), 0o755); err != nil {
		return nil, fmt.Errorf("plugin init: create skills directory: %w", err)
	}

	written := make([]string, 0, len(files))
	for relPath := range files {
		written = append(written, relPath)
	}
	slices.Sort(written)

	for _, relPath := range written {
		if err := writeFileInRoot(root, relPath, files[relPath]); err != nil {
			return nil, fmt.Errorf("plugin init: write %s: %w", relPath, err)
		}
	}

	return &ScaffoldResult{
		Name:      name,
		Version:   version,
		Dir:       targetDir,
		MCPServer: name,
		Skill:     skillName,
		Files:     written,
	}, nil
}

func renderScaffoldFiles(name, version, description, author, license, mcpURL, skillName string) (map[string][]byte, error) {
	pluginDoc := bundle.PluginJSON{
		Schema:      pluginSchemaURL,
		Name:        name,
		Version:     version,
		Description: description,
		Author:      bundle.Author{Name: author},
		License:     license,
		Keywords:    []string{"hugo", name},
	}

	mcpDoc := bundle.MCPJSON{
		Schema:     mcpSchemaURL,
		MCPServers: map[string]bundle.MCPServerConfig{},
	}

	hugoDoc := bundle.HugoJSON{
		Hugo:           "1",
		MinHugoVersion: defaultMinHugoVersion(),
		Permissions: bundle.Permissions{
			Sites:       []string{},
			ActionKinds: []string{"read"},
			Secrets:     []bundle.SecretSpec{},
		},
		Routines:     []string{},
		BotTemplates: []string{},
		Policies:     []string{},
		PageRules:    []bundle.PageRule{},
	}

	if mcpURL != "" {
		mcpDoc.MCPServers[name] = bundle.MCPServerConfig{
			Type: "streamable-http",
			URL:  mcpURL,
		}
		hugoDoc.Permissions.StdioServers = []bundle.StdioServerSpec{}
	} else {
		hugoDoc.Permissions.StdioServers = []bundle.StdioServerSpec{
			{
				Name:    name,
				Command: "npx",
				Args:    []string{"-y", fmt.Sprintf("@hugo-plugins/%s@%s", name, version)},
				RunsOn:  "computer",
			},
		}
	}

	pluginBytes, err := marshalPrettyJSON(pluginDoc)
	if err != nil {
		return nil, fmt.Errorf("plugin init: encode plugin.json: %w", err)
	}
	mcpBytes, err := marshalPrettyJSON(mcpDoc)
	if err != nil {
		return nil, fmt.Errorf("plugin init: encode mcp.json: %w", err)
	}
	hugoBytes, err := marshalPrettyJSON(hugoDoc)
	if err != nil {
		return nil, fmt.Errorf("plugin init: encode hugo.json: %w", err)
	}

	skillPath := fmt.Sprintf("skills/%s/SKILL.md", skillName)
	return map[string][]byte{
		"plugin.json": pluginBytes,
		"mcp.json":    mcpBytes,
		"hugo.json":   hugoBytes,
		skillPath:     []byte(renderSkillMarkdown(name, skillName)),
		"README.md":   []byte(renderReadmeMarkdown(name, version, skillName)),
	}, nil
}

func defaultMinHugoVersion() string {
	base := strings.TrimSpace(buildinfo.BaseVersion)
	if base != "" && base != "0.0.0" && bundle.ValidateSemVer(base) == nil {
		return base
	}
	return fallbackMinHugo
}

func marshalPrettyJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeFileInRoot(root *os.Root, relPath string, data []byte) error {
	f, err := root.OpenFile(filepath.FromSlash(relPath), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, bytes.NewReader(data)); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func renderSkillMarkdown(pluginName, skillName string) string {
	return fmt.Sprintf(`---
name: %s
description: Minimal example skill bundled with the %s HUGO plugin.
---

# %s

## Inputs
- `+"`query`"+`: The item or record to look up.

## Steps
1. Inspect the user's request and confirm the required `+"`query`"+` input is present.
2. Call the `+"`%s`"+` MCP server to retrieve matching read-only information.
3. Summarize the relevant fields clearly without echoing raw tokens or credentials.

## How to check
Verify that the MCP tool returned a successful response matching `+"`query`"+`.

## Return
A concise summary of the matching result.

## If something fails
Report the failure clearly and stop without retrying mutating actions.
`, skillName, pluginName, skillName, pluginName)
}

func renderReadmeMarkdown(name, version, skillName string) string {
	return fmt.Sprintf(`# %s (%s)

Minimal HUGO plugin scaffold containing:
- One MCP server (`+"`%s`"+`)
- One bundled skill (`+"`skills/%s/SKILL.md`"+`)

## Workflow

`+"```sh"+`
hugo plugin validate
hugo plugin pack
hugo plugin publish
hugo plugin install %s-%s.hugoplugin
`+"```"+`
`, name, version, name, skillName, name, version)
}
