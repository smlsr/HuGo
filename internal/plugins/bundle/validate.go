package bundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	// placeholderRE matches `${VAR}` or `${...}` template placeholders.
	placeholderRE = regexp.MustCompile(`\$\{[^}]*\}`)

	// nameRE enforces 1–64 lowercase ASCII letters, digits, dots, or hyphens,
	// starting and ending with an alphanumeric character.
	nameRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,62}[a-z0-9])?$`)

	// semverRE enforces SemVer 2.0.0 (`MAJOR.MINOR.PATCH[-prerelease][+build]`).
	semverRE = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`)

	// exactPipVersionRE matches an exact PEP 440 style pinned version (e.g., 1.2.3, 1.2.3.4, 1.2.3rc1).
	exactPipVersionRE = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)+(?:(?:a|b|rc|post|dev)[0-9]+)?$`)

	// secretNameRE enforces uppercase env-var style secret names (e.g. ACME_API_KEY).
	secretNameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

	// hex64RE matches a lowercase 64-character SHA-256 hex digest.
	hex64RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

	// npmPkgNameRE matches valid scoped (`@scope/pkg`) or unscoped (`pkg`) npm package names.
	npmPkgNameRE = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)

	// pyPkgNameRE matches PEP 508 distribution names (optional extras e.g. pkg[extra]).
	pyPkgNameRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?(?:\[[A-Za-z0-9._,-]+\])?$`)

	// goModPathRE matches Go module paths (must contain a dot in host segment).
	goModPathRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*\.[a-zA-Z]{2,}(?:/[A-Za-z0-9._~-]+)+$`)

	// dockerTagSemverRE matches explicit version tags like 1.2.3 or v1.2.3-alpine.
	dockerTagSemverRE = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z._-]+)?$`)

	// nonPublicPrefixes lists IANA special-purpose / non-globally-routable IP ranges
	// (RFC 6890) beyond netip.Addr's built-in IsPrivate/IsLoopback/IsLinkLocal helpers.
	nonPublicPrefixes = mustParsePrefixes([]string{
		"0.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"172.16.0.0/12",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.168.0.0/16",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"224.0.0.0/4",
		"240.0.0.0/4",
		"::/128",
		"::1/128",
		"::ffff:0:0/96",
		"64:ff9b::/96",
		"64:ff9b:1::/48",
		"100::/64",
		"2001::/32",
		"2001:2::/48",
		"2001:db8::/32",
		"2002::/16",
		"fc00::/7",
		"fe80::/10",
		"ff00::/8",
	})

	recognizedMetadataFiles = map[string]struct{}{
		"plugin.json":  {},
		"mcp.json":     {},
		"hugo.json":    {},
		"README.md":    {},
		"LICENSE":      {},
		"LICENSE.md":   {},
		"CHANGELOG.md": {},
		"icon.png":     {},
		"icon.svg":     {},
	}

	forbiddenBotTemplateKeys = map[string]struct{}{
		"api_key":         {},
		"apikey":          {},
		"password":        {},
		"passwd":          {},
		"secret":          {},
		"secrets":         {},
		"token":           {},
		"access_token":    {},
		"refresh_token":   {},
		"private_key":     {},
		"privatekey":      {},
		"connections":     {},
		"credential_data": {},
	}
)

func mustParsePrefixes(cidrs []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, s := range cidrs {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

// Resolver resolves hostnames to IP addresses for remote MCP endpoint validation.
type Resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// ResolverFunc adapts a function to Resolver.
type ResolverFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

// LookupIPAddr invokes f(ctx, host).
func (f ResolverFunc) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	return f(ctx, host)
}

// ValidateOption configures optional behavior for Validate.
type ValidateOption func(*validateConfig)

type validateConfig struct {
	resolver     Resolver
	allowedHosts map[string]struct{}
	logger       *slog.Logger
	accountID    string
	botID        string
	runID        string
}

func defaultValidateConfig(opts []ValidateOption) validateConfig {
	cfg := validateConfig{
		resolver:     net.DefaultResolver,
		allowedHosts: make(map[string]struct{}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.resolver == nil {
		cfg.resolver = net.DefaultResolver
	}
	return cfg
}

// WithResolver injects a deterministic DNS resolver (used in offline tests and
// custom network policies instead of live system DNS).
func WithResolver(r Resolver) ValidateOption {
	return func(c *validateConfig) {
		if r != nil {
			c.resolver = r
		}
	}
}

// WithAllowedHosts explicitly opts in specific HTTPS hostnames (such as local
// development ingress `hugo.localtest.me`) to bypass private-IP resolution checks.
// Empty by default so production validation always fails closed.
func WithAllowedHosts(hosts ...string) ValidateOption {
	return func(c *validateConfig) {
		for _, h := range hosts {
			norm := normalizeHost(h)
			if norm != "" {
				c.allowedHosts[norm] = struct{}{}
			}
		}
	}
}

// WithValidateLogger attaches a structured slog.Logger for plg.plg_bundle events.
func WithValidateLogger(l *slog.Logger) ValidateOption {
	return func(c *validateConfig) {
		c.logger = l
	}
}

// WithValidateLogContext attaches tenant, bot, and run identifiers to plg.plg_bundle logs.
func WithValidateLogContext(accountID, botID, runID string) ValidateOption {
	return func(c *validateConfig) {
		c.accountID = strings.TrimSpace(accountID)
		c.botID = strings.TrimSpace(botID)
		c.runID = strings.TrimSpace(runID)
	}
}

// ValidatedMCPServer represents one validated remote HTTPS MCP server from mcp.json.
type ValidatedMCPServer struct {
	Name    string            `json:"name"`
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

// SkippedPart documents an unsupported file, field, or transport found in a
// plugin bundle so nothing is ever silently dropped.
type SkippedPart struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

// ValidationIssue records one concrete validation failure.
type ValidationIssue struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
	Err     error  `json:"-"`
}

// ValidationError aggregates one or more validation issues and supports
// errors.Is matching against every underlying sentinel error.
type ValidationError struct {
	Issues []ValidationIssue
}

// Error returns a concise, secret-free summary of all validation failures.
func (e *ValidationError) Error() string {
	if e == nil || len(e.Issues) == 0 {
		return "plugin bundle validation failed"
	}
	parts := make([]string, 0, len(e.Issues))
	for _, iss := range e.Issues {
		if iss.Path != "" {
			parts = append(parts, fmt.Sprintf("%s (%s): %s", iss.Code, iss.Path, iss.Message))
		} else {
			parts = append(parts, fmt.Sprintf("%s: %s", iss.Code, iss.Message))
		}
	}
	return "plugin bundle validation failed: " + strings.Join(parts, "; ")
}

// Unwrap exposes every underlying sentinel error for errors.Is / errors.As.
func (e *ValidationError) Unwrap() []error {
	if e == nil || len(e.Issues) == 0 {
		return nil
	}
	errs := make([]error, 0, len(e.Issues))
	for _, iss := range e.Issues {
		if iss.Err != nil {
			errs = append(errs, iss.Err)
		}
	}
	return errs
}

// ValidationReport summarizes every validated capability and every skipped part
// produced by Validate.
type ValidationReport struct {
	Name         string               `json:"name"`
	Version      string               `json:"version"`
	Digest       string               `json:"digest"`
	MCPServers   []ValidatedMCPServer `json:"mcp_servers,omitempty"`
	StdioServers []StdioServerSpec    `json:"stdio_servers,omitempty"`
	Skills       []*loader.Skill      `json:"skills,omitempty"`
	SkillScripts []SkillScriptSpec    `json:"skill_scripts,omitempty"`
	Routines     []RoutineSpec        `json:"routines,omitempty"`
	BotTemplates []BotTemplateSpec    `json:"bot_templates,omitempty"`
	Policies     []PolicyFileSpec     `json:"policies,omitempty"`
	PageRules    []PageRule           `json:"page_rules,omitempty"`
	Skipped      []SkippedPart        `json:"skipped,omitempty"`
}

// Validate performs full safety and contract validation of b without mutating b.
// It validates naming rules, SemVer, `${VAR}` placeholder rejection, public HTTPS
// remote MCP endpoints (rejecting private/non-public IP ranges with
// `private_endpoint`), pinned package versions for stdio servers, SKL-LOADER
// skill validation, bidirectional `hugo.json` `permissions.skillScripts[]`
// SHA-256 verification, routines, bot templates, CEL policies, and page rules,
// while recording every unsupported file/field/transport in report.Skipped.
func Validate(ctx context.Context, b *Bundle, opts ...ValidateOption) (*ValidationReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := defaultValidateConfig(opts)

	report, err := validateBundle(ctx, b, cfg)
	emitValidateLog(ctx, cfg, b, report, err)
	return report, err
}

func validateBundle(ctx context.Context, b *Bundle, cfg validateConfig) (*ValidationReport, error) {
	if b == nil {
		return nil, &ValidationError{Issues: []ValidationIssue{{
			Code:    "missing_manifest",
			Path:    "plugin.json",
			Message: "bundle is nil",
			Err:     ErrMissingManifest,
		}}}
	}

	var issues []ValidationIssue
	addIssue := func(code, p, msg string, sentinel error) {
		issues = append(issues, ValidationIssue{
			Code:    code,
			Path:    p,
			Message: msg,
			Err:     sentinel,
		})
	}

	report := &ValidationReport{
		Name:    b.Manifest.Name,
		Version: b.Manifest.Version,
		Digest:  b.CanonicalDigest(),
	}

	// 1. Validate raw file map bounds and path safety (protects against direct struct construction).
	fileModes := make(map[string]uint32, len(b.Entries))
	for _, e := range b.Entries {
		fileModes[e.Path] = canonicalFileMode(os.FileMode(e.Mode))
	}

	allPaths := make([]string, 0, len(b.Files))
	var totalBytes int64
	for p, data := range b.Files {
		if _, err := ValidateBundlePath(p); err != nil {
			addIssue("path_escape", p, err.Error(), ErrPathEscape)
			continue
		}
		allPaths = append(allPaths, p)
		totalBytes += int64(len(data))
	}
	slices.Sort(allPaths)

	if len(b.Files) > MaxBundleFiles {
		addIssue("too_many_files", "", fmt.Sprintf("bundle contains %d files (max %d)", len(b.Files), MaxBundleFiles), ErrTooManyFiles)
	}
	if totalBytes > MaxBundleBytes {
		addIssue("bundle_too_large", "", fmt.Sprintf("bundle total size %d exceeds %d bytes", totalBytes, MaxBundleBytes), ErrBundleTooLarge)
	}
	if len(b.Files) > 0 {
		if _, hasManifest := b.Files["plugin.json"]; !hasManifest {
			addIssue("missing_manifest", "plugin.json", "plugin.json is required", ErrMissingManifest)
		}
	}

	// 2. Record unknown top-level JSON fields as skipped (never silently dropped).
	for _, k := range b.unknownManifestFields {
		report.Skipped = append(report.Skipped, SkippedPart{
			Path:   "plugin.json#" + k,
			Kind:   "unsupported_field",
			Reason: fmt.Sprintf("unsupported top-level field %q in plugin.json", k),
		})
	}
	for _, k := range b.unknownMCPFields {
		report.Skipped = append(report.Skipped, SkippedPart{
			Path:   "mcp.json#" + k,
			Kind:   "unsupported_field",
			Reason: fmt.Sprintf("unsupported top-level field %q in mcp.json", k),
		})
	}
	for _, k := range b.unknownHugoFields {
		report.Skipped = append(report.Skipped, SkippedPart{
			Path:   "hugo.json#" + k,
			Kind:   "unsupported_field",
			Reason: fmt.Sprintf("unsupported top-level field %q in hugo.json", k),
		})
	}

	// 3. Validate plugin.json identity metadata.
	validateManifest(b.Manifest, addIssue)

	// 4. Validate mcp.json remote endpoints and collect skipped unsupported transports.
	remoteNames := make(map[string]struct{})
	if b.MCP != nil {
		validateMCP(ctx, b.MCP, cfg, report, remoteNames, addIssue)
	}

	// 5. Validate skills under skills/<dir>/.
	consumed := make(map[string]struct{}, len(allPaths))
	for k := range recognizedMetadataFiles {
		consumed[k] = struct{}{}
	}
	skillByDir, skillByName := validateSkills(b.Files, fileModes, allPaths, consumed, report, addIssue)

	// 6. Validate hugo.json permissions, stdioServers, skillScripts, references, and pageRules.
	listedRoutines := make(map[string]struct{})
	listedBots := make(map[string]struct{})
	listedPolicies := make(map[string]struct{})
	if b.Hugo != nil {
		validateHugo(b.Hugo, b.Files, remoteNames, skillByDir, skillByName, report, listedRoutines, listedBots, listedPolicies, addIssue)
	}

	// 7. Bidirectional skill script validation: every script file under skills/<dir>/scripts/
	// must be declared in hugo.json permissions.skillScripts[] with matching SHA-256 and runtime.
	validateSkillScripts(b.Hugo, b.Files, skillByDir, report, addIssue)

	// 8. Validate routines (`routines/*.yaml` / `*.yml`).
	validateRoutines(b.Files, allPaths, listedRoutines, consumed, report, addIssue)

	// 9. Validate bot templates (`bots/*.yaml` / `*.yml`).
	validateBotTemplates(b.Files, allPaths, listedBots, consumed, report, addIssue)

	// 10. Validate CEL policy files (`policies/*.cel.yaml`).
	validatePolicies(b.Files, allPaths, listedPolicies, consumed, report, addIssue)

	// 11. List every remaining unrecognized file as skipped (never silently dropped).
	for _, p := range allPaths {
		if _, ok := consumed[p]; ok {
			continue
		}
		report.Skipped = append(report.Skipped, SkippedPart{
			Path:   p,
			Kind:   "unsupported_file",
			Reason: "unsupported file path in plugin bundle",
		})
	}

	slices.SortFunc(report.Skipped, func(a, b SkippedPart) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Kind, b.Kind)
	})

	if len(issues) > 0 {
		return report, &ValidationError{Issues: issues}
	}
	return report, nil
}

// ValidateName verifies that name satisfies HUGO's plugin/server naming rules:
// 1 to 64 lowercase ASCII letters, digits, dots, or hyphens, starting and ending
// with an alphanumeric character, without consecutive dots (`..`).
func ValidateName(name string) error {
	if containsPlaceholder(name) {
		return fmt.Errorf("%w: name contains placeholder", ErrPlaceholderRejected)
	}
	if len(name) == 0 || len(name) > MaxNameLen {
		return fmt.Errorf("%w: name %q must be 1..%d characters", ErrInvalidName, name, MaxNameLen)
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("%w: name %q must not contain '..'", ErrInvalidName, name)
	}
	if !nameRE.MatchString(name) {
		return fmt.Errorf("%w: name %q must contain only lowercase letters, digits, dots, or hyphens", ErrInvalidName, name)
	}
	return nil
}

// ValidateSemVer verifies that v is a valid SemVer 2.0.0 version string.
func ValidateSemVer(v string) error {
	if containsPlaceholder(v) {
		return fmt.Errorf("%w: version contains placeholder", ErrPlaceholderRejected)
	}
	if len(v) == 0 || len(v) > MaxNameLen || !semverRE.MatchString(v) {
		return fmt.Errorf("%w: version %q must be valid SemVer (e.g. 1.4.0)", ErrInvalidVersion, v)
	}
	return nil
}

func containsPlaceholder(s string) bool {
	return placeholderRE.MatchString(s)
}

func validateManifest(m PluginJSON, addIssue func(code, p, msg string, sentinel error)) {
	if err := ValidateName(m.Name); err != nil {
		code := "invalid_name"
		if errors.Is(err, ErrPlaceholderRejected) {
			code = "placeholder_rejected"
		}
		addIssue(code, "plugin.json#name", err.Error(), err)
	}
	if err := ValidateSemVer(m.Version); err != nil {
		code := "invalid_version"
		if errors.Is(err, ErrPlaceholderRejected) {
			code = "placeholder_rejected"
		}
		addIssue(code, "plugin.json#version", err.Error(), err)
	}
	desc := strings.TrimSpace(m.Description)
	if desc == "" {
		addIssue("invalid_manifest", "plugin.json#description", "description is required", ErrInvalidManifest)
	} else if utf8.RuneCountInString(desc) > MaxDescriptionRunes {
		addIssue("invalid_manifest", "plugin.json#description", fmt.Sprintf("description exceeds %d characters", MaxDescriptionRunes), ErrInvalidManifest)
	}
	if m.Author.URL != "" {
		if containsPlaceholder(m.Author.URL) {
			addIssue("placeholder_rejected", "plugin.json#author.url", "author.url must not contain ${VAR} placeholder", ErrPlaceholderRejected)
		} else if u, err := url.Parse(m.Author.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
			addIssue("invalid_manifest", "plugin.json#author.url", "author.url must be a valid http(s) URL without userinfo", ErrInvalidManifest)
		}
	}
}

func validateMCP(
	ctx context.Context,
	doc *MCPJSON,
	cfg validateConfig,
	report *ValidationReport,
	remoteNames map[string]struct{},
	addIssue func(code, p, msg string, sentinel error),
) {
	names := make([]string, 0, len(doc.MCPServers))
	for k := range doc.MCPServers {
		names = append(names, k)
	}
	slices.Sort(names)

	for _, name := range names {
		sc := doc.MCPServers[name]
		fieldPath := "mcp.json#mcpServers." + name

		if err := ValidateName(name); err != nil {
			code := "invalid_name"
			if errors.Is(err, ErrPlaceholderRejected) {
				code = "placeholder_rejected"
			}
			addIssue(code, fieldPath, err.Error(), err)
			continue
		}

		// Reject ${VAR} placeholders across all fields of every MCP server entry.
		placeholderFound := false
		if containsPlaceholder(sc.URL) {
			addIssue("placeholder_rejected", fieldPath+".url", "MCP server URL must not contain ${VAR} placeholder", ErrPlaceholderRejected)
			placeholderFound = true
		}
		if containsPlaceholder(sc.Command) {
			addIssue("placeholder_rejected", fieldPath+".command", "MCP server command must not contain ${VAR} placeholder", ErrPlaceholderRejected)
			placeholderFound = true
		}
		for _, a := range sc.Args {
			if containsPlaceholder(a) {
				addIssue("placeholder_rejected", fieldPath+".args", "MCP server args must not contain ${VAR} placeholder", ErrPlaceholderRejected)
				placeholderFound = true
				break
			}
		}
		headerKeys := make([]string, 0, len(sc.Headers))
		for hk := range sc.Headers {
			headerKeys = append(headerKeys, hk)
		}
		slices.Sort(headerKeys)
		for _, hk := range headerKeys {
			hv := sc.Headers[hk]
			if containsPlaceholder(hk) || containsPlaceholder(hv) {
				addIssue("placeholder_rejected", fieldPath+".headers."+hk, "MCP server headers must not contain ${VAR} placeholder", ErrPlaceholderRejected)
				placeholderFound = true
			}
		}
		if placeholderFound {
			continue
		}

		transport := strings.ToLower(strings.TrimSpace(sc.Type))
		switch transport {
		case "streamable-http", "sse":
			if err := validateRemoteEndpoint(ctx, cfg, sc.URL); err != nil {
				code := "invalid_mcp"
				switch {
				case errors.Is(err, ErrPrivateEndpoint):
					code = "private_endpoint"
				case errors.Is(err, ErrInsecureEndpoint):
					code = "insecure_endpoint"
				case errors.Is(err, ErrEndpointResolution):
					code = "endpoint_resolution"
				case errors.Is(err, ErrPlaceholderRejected):
					code = "placeholder_rejected"
				}
				addIssue(code, fieldPath+".url", err.Error(), err)
				continue
			}
			remoteNames[name] = struct{}{}
			report.MCPServers = append(report.MCPServers, ValidatedMCPServer{
				Name:    name,
				Type:    transport,
				URL:     sc.URL,
				Headers: maps.Clone(sc.Headers),
			})
		case "":
			if strings.TrimSpace(sc.Command) != "" {
				report.Skipped = append(report.Skipped, SkippedPart{
					Path:   fieldPath,
					Kind:   "mcp_server",
					Reason: "stdio MCP servers in mcp.json are unsupported; declare pinned stdioServers in hugo.json",
				})
			} else {
				addIssue("invalid_mcp", fieldPath+".type", "MCP server type is required (streamable-http or sse)", ErrInvalidMCP)
			}
		case "stdio":
			report.Skipped = append(report.Skipped, SkippedPart{
				Path:   fieldPath,
				Kind:   "mcp_server",
				Reason: "stdio MCP servers in mcp.json are unsupported; declare pinned stdioServers in hugo.json",
			})
		default:
			report.Skipped = append(report.Skipped, SkippedPart{
				Path:   fieldPath,
				Kind:   "mcp_server",
				Reason: fmt.Sprintf("unsupported MCP server transport %q (supported remote types: streamable-http, sse)", sc.Type),
			})
		}
	}
}

func validateRemoteEndpoint(ctx context.Context, cfg validateConfig, rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return fmt.Errorf("%w: remote MCP URL is required", ErrInsecureEndpoint)
	}
	if trimmed != rawURL {
		return fmt.Errorf("%w: remote MCP URL must not have leading or trailing whitespace", ErrInsecureEndpoint)
	}
	if containsPlaceholder(trimmed) {
		return fmt.Errorf("%w: remote MCP URL contains ${VAR} placeholder", ErrPlaceholderRejected)
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("%w: remote MCP URL contains whitespace or control character", ErrInsecureEndpoint)
		}
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w: invalid URL", ErrInsecureEndpoint)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("%w: remote MCP URL must use https scheme (got %q)", ErrInsecureEndpoint, u.Scheme)
	}
	if u.User != nil {
		return fmt.Errorf("%w: remote MCP URL must not embed credentials", ErrInsecureEndpoint)
	}
	rawHost := u.Hostname()
	if rawHost == "" {
		return fmt.Errorf("%w: remote MCP URL missing host", ErrInsecureEndpoint)
	}
	if portStr := u.Port(); portStr != "" {
		p, perr := strconv.Atoi(portStr)
		if perr != nil || p < 1 || p > 65535 {
			return fmt.Errorf("%w: invalid port %q", ErrInsecureEndpoint, portStr)
		}
	}

	host := normalizeHost(rawHost)
	if host == "" {
		return fmt.Errorf("%w: remote MCP URL missing host", ErrInsecureEndpoint)
	}

	// Explicit opt-in allowlist (empty by default).
	if _, ok := cfg.allowedHosts[host]; ok {
		return nil
	}

	if isReservedLocalHost(host) {
		return fmt.Errorf("%w: host %q targets a reserved local or internal domain", ErrPrivateEndpoint, host)
	}

	// Reject IPv6 zone identifiers (e.g. fe80::1%eth0) as link-local/private.
	if strings.Contains(host, "%") {
		return fmt.Errorf("%w: IPv6 zone identifier in host %q is not allowed", ErrPrivateEndpoint, host)
	}

	if addr, perr := netip.ParseAddr(host); perr == nil {
		if !isPublicIP(addr) {
			return fmt.Errorf("%w: endpoint IP %s is in a private or non-public range", ErrPrivateEndpoint, addr.Unmap())
		}
		return nil
	}

	// Reject single-label hostnames (e.g. internal cluster services or decimal/hex IPs
	// like 2130706433 / 0x7f000001) and numeric-TLD octal/shorthand IPv4 literals
	// (e.g. 0177.0.0.1, 127.1) before DNS resolution.
	if !isPublicDNSName(host) {
		return fmt.Errorf("%w: host %q is not a public DNS hostname", ErrPrivateEndpoint, host)
	}

	addrs, err := cfg.resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("%w: unable to resolve host %q: %v", ErrEndpointResolution, host, err)
	}
	if len(addrs) == 0 {
		return fmt.Errorf("%w: host %q resolved to no IP addresses", ErrEndpointResolution, host)
	}

	for _, ipAddr := range addrs {
		if ipAddr.Zone != "" {
			return fmt.Errorf("%w: host %q resolved to scoped IP address", ErrPrivateEndpoint, host)
		}
		addr, ok := netip.AddrFromSlice(ipAddr.IP)
		if !ok {
			return fmt.Errorf("%w: host %q resolved to invalid IP", ErrPrivateEndpoint, host)
		}
		if !isPublicIP(addr) {
			return fmt.Errorf("%w: host %q resolved to non-public address %s", ErrPrivateEndpoint, host, addr.Unmap())
		}
	}
	return nil
}

func normalizeHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

func isReservedLocalHost(host string) bool {
	if host == "localhost" || host == "instance-data" || host == "metadata.google.internal" {
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func isPublicDNSName(host string) bool {
	if !strings.Contains(host, ".") {
		return false
	}
	labels := strings.Split(host, ".")
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return false
	}
	// Public DNS TLDs are alphabetic or punycode (`xn--...`), never starting with a digit.
	if tld[0] >= '0' && tld[0] <= '9' {
		return false
	}
	for _, lbl := range labels {
		if lbl == "" || len(lbl) > 63 || lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return false
		}
		for i := 0; i < len(lbl); i++ {
			c := lbl[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

func isPublicIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	if addr.Zone() != "" {
		return false
	}
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return false
	}
	for _, pfx := range nonPublicPrefixes {
		if pfx.Contains(addr) {
			return false
		}
	}
	return true
}

func validateHugo(
	h *HugoJSON,
	files map[string][]byte,
	remoteNames map[string]struct{},
	skillByDir map[string]*loader.Skill,
	skillByName map[string]*loader.Skill,
	report *ValidationReport,
	listedRoutines map[string]struct{},
	listedBots map[string]struct{},
	listedPolicies map[string]struct{},
	addIssue func(code, p, msg string, sentinel error),
) {
	if strings.TrimSpace(h.Hugo) != "1" {
		addIssue("invalid_hugo", "hugo.json#hugo", fmt.Sprintf("hugo schema version must be \"1\" (got %q)", h.Hugo), ErrInvalidHugo)
	}
	if h.MinHugoVersion != "" {
		if err := ValidateSemVer(h.MinHugoVersion); err != nil {
			addIssue("invalid_hugo", "hugo.json#minHugoVersion", err.Error(), ErrInvalidHugo)
		}
	}

	for i, site := range h.Permissions.Sites {
		p := fmt.Sprintf("hugo.json#permissions.sites[%d]", i)
		if containsPlaceholder(site) {
			addIssue("placeholder_rejected", p, "site pattern must not contain ${VAR} placeholder", ErrPlaceholderRejected)
			continue
		}
		trimmed := strings.TrimSpace(site)
		if trimmed == "" || trimmed != site || strings.ContainsAny(site, " \t\r\n") {
			addIssue("invalid_hugo", p, fmt.Sprintf("invalid site entry %q", site), ErrInvalidHugo)
		}
	}

	for i, ak := range h.Permissions.ActionKinds {
		p := fmt.Sprintf("hugo.json#permissions.actionKinds[%d]", i)
		if !kinds.Valid(ports.ActionKind(ak)) {
			addIssue("invalid_hugo", p, fmt.Sprintf("unknown actionKind %q", ak), ErrInvalidHugo)
		}
	}

	seenSecrets := make(map[string]struct{}, len(h.Permissions.Secrets))
	for i, sec := range h.Permissions.Secrets {
		p := fmt.Sprintf("hugo.json#permissions.secrets[%d]", i)
		if containsPlaceholder(sec.Name) || containsPlaceholder(sec.Label) || containsPlaceholder(sec.Help) {
			addIssue("placeholder_rejected", p, "secret declaration must not contain ${VAR} placeholder", ErrPlaceholderRejected)
			continue
		}
		if !secretNameRE.MatchString(sec.Name) {
			addIssue("invalid_hugo", p+".name", fmt.Sprintf("invalid secret name %q (must match [A-Z][A-Z0-9_]*)", sec.Name), ErrInvalidHugo)
			continue
		}
		if _, dup := seenSecrets[sec.Name]; dup {
			addIssue("invalid_hugo", p+".name", fmt.Sprintf("duplicate secret name %q", sec.Name), ErrInvalidHugo)
			continue
		}
		seenSecrets[sec.Name] = struct{}{}
		if strings.TrimSpace(sec.Label) == "" {
			addIssue("invalid_hugo", p+".label", fmt.Sprintf("secret %q requires a non-empty label", sec.Name), ErrInvalidHugo)
		}
	}

	seenStdio := make(map[string]struct{}, len(h.Permissions.StdioServers))
	for i, st := range h.Permissions.StdioServers {
		p := fmt.Sprintf("hugo.json#permissions.stdioServers[%d]", i)
		if err := ValidateName(st.Name); err != nil {
			code := "invalid_name"
			if errors.Is(err, ErrPlaceholderRejected) {
				code = "placeholder_rejected"
			}
			addIssue(code, p+".name", err.Error(), err)
			continue
		}
		if _, dup := seenStdio[st.Name]; dup {
			addIssue("invalid_hugo", p+".name", fmt.Sprintf("duplicate stdio server name %q", st.Name), ErrInvalidHugo)
			continue
		}
		if _, conflict := remoteNames[st.Name]; conflict {
			addIssue("invalid_hugo", p+".name", fmt.Sprintf("stdio server %q collides with remote mcp.json server of the same name", st.Name), ErrInvalidHugo)
			continue
		}
		seenStdio[st.Name] = struct{}{}

		if st.RunsOn != "computer" && st.RunsOn != "host" {
			addIssue("invalid_hugo", p+".runsOn", fmt.Sprintf("stdio server %q runsOn must be \"computer\" or \"host\" (got %q)", st.Name, st.RunsOn), ErrInvalidHugo)
			continue
		}

		if containsPlaceholder(st.Command) {
			addIssue("placeholder_rejected", p+".command", "stdio server command must not contain ${VAR} placeholder", ErrPlaceholderRejected)
			continue
		}
		hasArgPlaceholder := false
		for _, a := range st.Args {
			if containsPlaceholder(a) {
				addIssue("placeholder_rejected", p+".args", "stdio server args must not contain ${VAR} placeholder", ErrPlaceholderRejected)
				hasArgPlaceholder = true
				break
			}
		}
		if hasArgPlaceholder {
			continue
		}

		if err := validatePinnedStdioServer(st); err != nil {
			addIssue("unpinned_stdio", p, err.Error(), err)
			continue
		}
		report.StdioServers = append(report.StdioServers, StdioServerSpec{
			Name:    st.Name,
			Command: st.Command,
			Args:    slices.Clone(st.Args),
			RunsOn:  st.RunsOn,
		})
	}

	// Validate declared file references in hugo.json.
	for i, rp := range h.Routines {
		fieldPath := fmt.Sprintf("hugo.json#routines[%d]", i)
		clean, err := ValidateBundlePath(rp)
		if err != nil {
			addIssue("path_escape", fieldPath, err.Error(), ErrPathEscape)
			continue
		}
		if !strings.HasPrefix(clean, "routines/") || (!strings.HasSuffix(clean, ".yaml") && !strings.HasSuffix(clean, ".yml")) {
			addIssue("invalid_routine", fieldPath, fmt.Sprintf("routine path %q must be routines/*.yaml", rp), ErrInvalidRoutine)
			continue
		}
		if _, exists := files[clean]; !exists {
			addIssue("invalid_routine", fieldPath, fmt.Sprintf("declared routine %q does not exist in bundle", clean), ErrInvalidRoutine)
			continue
		}
		listedRoutines[clean] = struct{}{}
	}

	for i, bp := range h.BotTemplates {
		fieldPath := fmt.Sprintf("hugo.json#botTemplates[%d]", i)
		clean, err := ValidateBundlePath(bp)
		if err != nil {
			addIssue("path_escape", fieldPath, err.Error(), ErrPathEscape)
			continue
		}
		if !strings.HasPrefix(clean, "bots/") || (!strings.HasSuffix(clean, ".yaml") && !strings.HasSuffix(clean, ".yml")) {
			addIssue("invalid_bot_template", fieldPath, fmt.Sprintf("bot template path %q must be bots/*.yaml", bp), ErrInvalidBotTemplate)
			continue
		}
		if _, exists := files[clean]; !exists {
			addIssue("invalid_bot_template", fieldPath, fmt.Sprintf("declared bot template %q does not exist in bundle", clean), ErrInvalidBotTemplate)
			continue
		}
		listedBots[clean] = struct{}{}
	}

	for i, pp := range h.Policies {
		fieldPath := fmt.Sprintf("hugo.json#policies[%d]", i)
		clean, err := ValidateBundlePath(pp)
		if err != nil {
			addIssue("path_escape", fieldPath, err.Error(), ErrPathEscape)
			continue
		}
		if !strings.HasPrefix(clean, "policies/") || !strings.HasSuffix(clean, ".cel.yaml") {
			addIssue("invalid_policy", fieldPath, fmt.Sprintf("policy path %q must be policies/*.cel.yaml", pp), ErrInvalidPolicy)
			continue
		}
		if _, exists := files[clean]; !exists {
			addIssue("invalid_policy", fieldPath, fmt.Sprintf("declared policy %q does not exist in bundle", clean), ErrInvalidPolicy)
			continue
		}
		listedPolicies[clean] = struct{}{}
	}

	// Validate pageRules[].
	for i, pr := range h.PageRules {
		p := fmt.Sprintf("hugo.json#pageRules[%d]", i)
		if containsPlaceholder(pr.Match) || containsPlaceholder(pr.OfferSkill) {
			addIssue("placeholder_rejected", p, "pageRule must not contain ${VAR} placeholder", ErrPlaceholderRejected)
			continue
		}
		match := strings.TrimSpace(pr.Match)
		if match == "" || !strings.HasPrefix(strings.ToLower(match), "https://") || strings.ContainsAny(match, " \t\r\n") {
			addIssue("invalid_hugo", p+".match", fmt.Sprintf("pageRule match %q must be an https:// URL pattern", pr.Match), ErrInvalidHugo)
			continue
		}
		if u, uerr := url.Parse(strings.ReplaceAll(match, "*", "wildcard")); uerr != nil || u.User != nil || u.Hostname() == "" {
			addIssue("invalid_hugo", p+".match", fmt.Sprintf("pageRule match %q must be a valid https:// URL pattern without credentials", pr.Match), ErrInvalidHugo)
			continue
		}
		skillRef := strings.TrimSpace(pr.OfferSkill)
		if skillRef == "" {
			addIssue("invalid_hugo", p+".offerSkill", "pageRule offerSkill is required", ErrInvalidHugo)
			continue
		}
		if _, okDir := skillByDir[skillRef]; !okDir {
			if _, okName := skillByName[skillRef]; !okName {
				addIssue("invalid_hugo", p+".offerSkill", fmt.Sprintf("pageRule offerSkill %q does not match any skill in bundle", skillRef), ErrInvalidHugo)
				continue
			}
		}
		report.PageRules = append(report.PageRules, PageRule{Match: match, OfferSkill: skillRef})
	}
}

func validatePinnedStdioServer(st StdioServerSpec) error {
	cmd := strings.TrimSpace(st.Command)
	if cmd == "" || cmd != st.Command || strings.ContainsAny(cmd, " \t\r\n;|&$`<>\\") {
		return fmt.Errorf("%w: stdio server %q has invalid command %q", ErrUnpinnedStdio, st.Name, st.Command)
	}

	switch cmd {
	case "npx", "bunx":
		return validateNPXStylePinned(st.Name, st.Args)
	case "npm", "pnpm", "yarn":
		return validatePkgManagerExecPinned(st.Name, cmd, st.Args)
	case "uvx", "pipx":
		return validatePythonRunnerPinned(st.Name, st.Args)
	case "docker", "podman":
		return validateContainerPinned(st.Name, st.Args)
	case "go":
		return validateGoRunPinned(st.Name, st.Args)
	default:
		return fmt.Errorf("%w: stdio server %q command %q must use a pinned package runner (npx, bunx, npm, pnpm, yarn, uvx, pipx, docker, podman, go)", ErrUnpinnedStdio, st.Name, cmd)
	}
}

func validateNPXStylePinned(serverName string, args []string) error {
	var specs []string
	var positional string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-c" || arg == "--call" || strings.HasPrefix(arg, "--call=") {
			return fmt.Errorf("%w: stdio server %q must not invoke shell command via %s", ErrUnpinnedStdio, serverName, arg)
		}
		if arg == "--" {
			if i+1 < len(args) && positional == "" {
				positional = args[i+1]
			}
			break
		}
		if strings.HasPrefix(arg, "--package=") {
			specs = append(specs, strings.TrimPrefix(arg, "--package="))
			continue
		}
		if arg == "-p" || arg == "--package" {
			if i+1 >= len(args) {
				return fmt.Errorf("%w: stdio server %q missing argument after %s", ErrUnpinnedStdio, serverName, arg)
			}
			i++
			specs = append(specs, args[i])
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		positional = arg
		break
	}

	if len(specs) == 0 {
		if positional == "" {
			return fmt.Errorf("%w: stdio server %q missing pinned package argument", ErrUnpinnedStdio, serverName)
		}
		specs = append(specs, positional)
	}

	for _, spec := range specs {
		if err := validatePinnedNPMSpec(spec); err != nil {
			return fmt.Errorf("%w: stdio server %q: %v", ErrUnpinnedStdio, serverName, err)
		}
	}
	return nil
}

func validatePkgManagerExecPinned(serverName, cmd string, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("%w: stdio server %q %s requires exec/dlx with a pinned package version", ErrUnpinnedStdio, serverName, cmd)
	}
	sub := args[0]
	if sub != "exec" && sub != "dlx" {
		return fmt.Errorf("%w: stdio server %q %s subcommand %q must be exec or dlx", ErrUnpinnedStdio, serverName, cmd, sub)
	}
	return validateNPXStylePinned(serverName, args[1:])
}

func validatePinnedNPMSpec(spec string) error {
	if spec == "" || strings.Contains(spec, "://") || strings.HasPrefix(spec, "git+") ||
		strings.HasPrefix(spec, "github:") || strings.HasPrefix(spec, "file:") ||
		strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "/") {
		return fmt.Errorf("package %q must be a registry package pinned to an exact SemVer", spec)
	}

	// For scoped packages `@scope/name@1.2.3`, the version separator `@` is after index 0.
	idx := strings.LastIndexByte(spec, '@')
	if idx <= 0 {
		return fmt.Errorf("package %q is missing an exact @<version> pin", spec)
	}
	pkg := spec[:idx]
	ver := spec[idx+1:]
	if !npmPkgNameRE.MatchString(pkg) {
		return fmt.Errorf("invalid npm package name %q", pkg)
	}
	if !semverRE.MatchString(ver) {
		return fmt.Errorf("package %q version %q must be an exact SemVer (ranges and tags like latest/^/~ are rejected)", spec, ver)
	}
	return nil
}

func validatePythonRunnerPinned(serverName string, args []string) error {
	var specs []string
	var positional string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) && positional == "" {
				positional = args[i+1]
			}
			break
		}
		if strings.HasPrefix(arg, "--from=") {
			specs = append(specs, strings.TrimPrefix(arg, "--from="))
			continue
		}
		if strings.HasPrefix(arg, "--with=") {
			specs = append(specs, strings.TrimPrefix(arg, "--with="))
			continue
		}
		if arg == "--from" || arg == "--with" {
			if i+1 >= len(args) {
				return fmt.Errorf("%w: stdio server %q missing argument after %s", ErrUnpinnedStdio, serverName, arg)
			}
			i++
			specs = append(specs, args[i])
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		positional = arg
		break
	}

	if len(specs) == 0 {
		if positional == "" {
			return fmt.Errorf("%w: stdio server %q missing pinned Python package", ErrUnpinnedStdio, serverName)
		}
		specs = append(specs, positional)
	}

	for _, spec := range specs {
		if err := validatePinnedPythonSpec(spec); err != nil {
			return fmt.Errorf("%w: stdio server %q: %v", ErrUnpinnedStdio, serverName, err)
		}
	}
	return nil
}

func validatePinnedPythonSpec(spec string) error {
	if spec == "" || strings.Contains(spec, "://") || strings.Contains(spec, "git+") ||
		strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "/") {
		return fmt.Errorf("package %q must be a PyPI package pinned with ==<version>", spec)
	}
	pkg, ver, ok := strings.Cut(spec, "==")
	if !ok || strings.ContainsAny(ver, ",<>~!*=") {
		return fmt.Errorf("package %q must pin an exact version with ==<version>", spec)
	}
	if !pyPkgNameRE.MatchString(pkg) {
		return fmt.Errorf("invalid Python package name %q", pkg)
	}
	if !exactPipVersionRE.MatchString(ver) {
		return fmt.Errorf("package %q version %q must be an exact pinned version", spec, ver)
	}
	return nil
}

func validateContainerPinned(serverName string, args []string) error {
	if len(args) < 2 || args[0] != "run" {
		return fmt.Errorf("%w: stdio server %q container runner requires 'run <pinned-image>'", ErrUnpinnedStdio, serverName)
	}

	flagsWithValue := map[string]struct{}{
		"-e": {}, "--env": {}, "--env-file": {},
		"-v": {}, "--volume": {}, "--mount": {},
		"-p": {}, "--publish": {}, "--network": {},
		"-u": {}, "--user": {}, "-w": {}, "--workdir": {},
		"--name": {}, "--entrypoint": {}, "--memory": {}, "--cpus": {},
		"--platform": {}, "--pull": {}, "--label": {}, "-l": {},
	}

	image := ""
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				image = args[i+1]
			}
			break
		}
		if strings.HasPrefix(arg, "-") {
			if !strings.Contains(arg, "=") {
				if _, takesVal := flagsWithValue[arg]; takesVal {
					i++
				}
			}
			continue
		}
		image = arg
		break
	}
	if image == "" {
		return fmt.Errorf("%w: stdio server %q missing container image", ErrUnpinnedStdio, serverName)
	}

	// Accept image@sha256:<64hex>.
	if repo, digest, hasDigest := strings.Cut(image, "@"); hasDigest {
		if repo == "" || !strings.HasPrefix(digest, "sha256:") || !hex64RE.MatchString(strings.TrimPrefix(digest, "sha256:")) {
			return fmt.Errorf("%w: stdio server %q image %q has invalid digest pin", ErrUnpinnedStdio, serverName, image)
		}
		return nil
	}

	// Otherwise require explicit SemVer tag (reject untagged or :latest/:main/:edge).
	lastSlash := strings.LastIndexByte(image, '/')
	lastColon := strings.LastIndexByte(image, ':')
	if lastColon <= lastSlash || lastColon == len(image)-1 {
		return fmt.Errorf("%w: stdio server %q image %q must pin a digest (@sha256:...) or exact SemVer tag", ErrUnpinnedStdio, serverName, image)
	}
	tag := image[lastColon+1:]
	if !dockerTagSemverRE.MatchString(tag) {
		return fmt.Errorf("%w: stdio server %q image %q tag %q must be an exact SemVer or @sha256 digest", ErrUnpinnedStdio, serverName, image, tag)
	}
	return nil
}

func validateGoRunPinned(serverName string, args []string) error {
	if len(args) < 2 || args[0] != "run" {
		return fmt.Errorf("%w: stdio server %q go runner requires 'run <module>@v<semver>'", ErrUnpinnedStdio, serverName)
	}
	target := ""
	for i := 1; i < len(args); i++ {
		if strings.HasPrefix(args[i], "-") {
			continue
		}
		target = args[i]
		break
	}
	mod, ver, ok := strings.Cut(target, "@")
	if !ok || !goModPathRE.MatchString(mod) || !strings.HasPrefix(ver, "v") || !semverRE.MatchString(strings.TrimPrefix(ver, "v")) {
		return fmt.Errorf("%w: stdio server %q target %q must be <module>@v<semver>", ErrUnpinnedStdio, serverName, target)
	}
	return nil
}

func validateSkills(
	files map[string][]byte,
	fileModes map[string]uint32,
	allPaths []string,
	consumed map[string]struct{},
	report *ValidationReport,
	addIssue func(code, p, msg string, sentinel error),
) (byDir map[string]*loader.Skill, byName map[string]*loader.Skill) {
	byDir = make(map[string]*loader.Skill)
	byName = make(map[string]*loader.Skill)

	grouped := make(map[string][]loader.InputFile)
	for _, p := range allPaths {
		if !strings.HasPrefix(p, "skills/") {
			continue
		}
		rest := strings.TrimPrefix(p, "skills/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			consumed[p] = struct{}{}
			report.Skipped = append(report.Skipped, SkippedPart{
				Path:   p,
				Kind:   "unsupported_file",
				Reason: "file directly under skills/ is outside any skills/<name>/ folder",
			})
			continue
		}
		skillDir := rest[:slash]
		innerPath := rest[slash+1:]
		consumed[p] = struct{}{}
		grouped[skillDir] = append(grouped[skillDir], loader.InputFile{
			Path:    innerPath,
			Content: files[p],
			Mode:    fileModes[p],
		})
	}

	dirs := make([]string, 0, len(grouped))
	for d := range grouped {
		dirs = append(dirs, d)
	}
	slices.Sort(dirs)

	for _, skillDir := range dirs {
		if err := ValidateName(skillDir); err != nil {
			addIssue("invalid_skill", "skills/"+skillDir, fmt.Sprintf("invalid skill folder name %q: %v", skillDir, err), ErrInvalidSkill)
			continue
		}
		sk, err := loader.LoadFiles("skills/"+skillDir, grouped[skillDir], loader.WithSource(loader.SourcePlugin))
		if err != nil {
			addIssue("invalid_skill", "skills/"+skillDir, err.Error(), fmt.Errorf("%w: %v", ErrInvalidSkill, err))
			continue
		}
		byDir[skillDir] = sk
		byName[sk.Name] = sk
		report.Skills = append(report.Skills, sk)
	}

	return byDir, byName
}

func validateSkillScripts(
	h *HugoJSON,
	files map[string][]byte,
	skillByDir map[string]*loader.Skill,
	report *ValidationReport,
	addIssue func(code, p, msg string, sentinel error),
) {
	type scriptKey struct {
		skill  string
		script string // canonical "scripts/<...>"
	}
	declared := make(map[scriptKey]SkillScriptSpec)
	attempted := make(map[scriptKey]struct{})

	if h != nil {
		for i, sc := range h.Permissions.SkillScripts {
			fieldPath := fmt.Sprintf("hugo.json#permissions.skillScripts[%d]", i)
			skillDir := strings.TrimSpace(sc.Skill)
			if skillDir == "" || skillDir != sc.Skill || strings.ContainsAny(skillDir, "/\\\x00") {
				addIssue("invalid_skill_script", fieldPath+".skill", fmt.Sprintf("invalid skill name %q", sc.Skill), ErrInvalidSkillScript)
				continue
			}

			normScript, serr := normalizeSkillScriptPath(sc.Script)
			if serr != nil {
				addIssue("invalid_skill_script", fieldPath+".script", fmt.Sprintf("script %q: %v", sc.Script, serr), ErrInvalidSkillScript)
				continue
			}
			fullPath := "skills/" + skillDir + "/" + normScript

			key := scriptKey{skill: skillDir, script: normScript}
			if _, dup := attempted[key]; dup {
				addIssue("invalid_skill_script", fieldPath, fmt.Sprintf("duplicate skillScript declaration for %q", fullPath), ErrInvalidSkillScript)
				continue
			}
			attempted[key] = struct{}{}

			if !sc.Runtime.Valid() {
				addIssue("invalid_skill_script", fieldPath+".runtime", fmt.Sprintf("script %q has unsupported runtime %q (allowed: python3, bash)", fullPath, sc.Runtime), ErrInvalidSkillScript)
				continue
			}
			if sc.Runtime == loader.RuntimePython3 && !strings.HasSuffix(normScript, ".py") {
				addIssue("invalid_skill_script", fieldPath+".runtime", fmt.Sprintf("python3 script %q must end with .py", fullPath), ErrInvalidSkillScript)
				continue
			}
			if sc.Runtime == loader.RuntimeBash && !strings.HasSuffix(normScript, ".sh") {
				addIssue("invalid_skill_script", fieldPath+".runtime", fmt.Sprintf("bash script %q must end with .sh", fullPath), ErrInvalidSkillScript)
				continue
			}

			wantHex, herr := normalizeSHA256Hex(sc.SHA256)
			if herr != nil {
				addIssue("invalid_skill_script", fieldPath+".sha256", fmt.Sprintf("script %q has invalid sha256: %v", fullPath, herr), ErrInvalidSkillScript)
				continue
			}

			sk, skillExists := skillByDir[skillDir]
			if !skillExists {
				addIssue("invalid_skill_script", fieldPath, fmt.Sprintf("declared script %q references missing skill %q", fullPath, skillDir), ErrInvalidSkillScript)
				continue
			}

			raw, fileExists := files[fullPath]
			if !fileExists {
				addIssue("invalid_skill_script", fieldPath, fmt.Sprintf("declared script %q does not exist in bundle", fullPath), ErrInvalidSkillScript)
				continue
			}

			sum := sha256.Sum256(raw)
			gotHex := hex.EncodeToString(sum[:])
			if gotHex != wantHex {
				addIssue("invalid_skill_script", fullPath, fmt.Sprintf("skill script %q sha256 mismatch (declared %s, actual %s)", fullPath, wantHex, gotHex), ErrInvalidSkillScript)
				continue
			}

			if spec, ok := sk.ScriptSpecByPath(normScript); ok && spec.Runtime != sc.Runtime {
				addIssue("invalid_skill_script", fullPath, fmt.Sprintf("skill script %q runtime %q mismatches skill manifest runtime %q", fullPath, sc.Runtime, spec.Runtime), ErrInvalidSkillScript)
				continue
			}

			normSpec := SkillScriptSpec{
				Skill:   skillDir,
				Script:  normScript,
				Runtime: sc.Runtime,
				SHA256:  wantHex,
			}
			declared[key] = normSpec
			report.SkillScripts = append(report.SkillScripts, normSpec)
		}
	}

	// Reverse check: every executable script file under skills/<dir>/scripts/ MUST
	// be declared in hugo.json permissions.skillScripts[].
	skillDirs := make([]string, 0, len(skillByDir))
	for d := range skillByDir {
		skillDirs = append(skillDirs, d)
	}
	slices.Sort(skillDirs)

	for _, skillDir := range skillDirs {
		sk := skillByDir[skillDir]
		reqFiles := make(map[string]struct{})
		if sk.Manifest != nil {
			for _, msc := range sk.Manifest.Scripts {
				if msc.RequirementsFile != "" {
					reqFiles[msc.RequirementsFile] = struct{}{}
				}
			}
		}

		for _, bf := range sk.Scripts {
			if _, isReq := reqFiles[bf.Path]; isReq && !strings.HasSuffix(bf.Path, ".py") && !strings.HasSuffix(bf.Path, ".sh") {
				continue
			}
			fullPath := "skills/" + skillDir + "/" + bf.Path
			key := scriptKey{skill: skillDir, script: bf.Path}
			if _, ok := attempted[key]; !ok {
				addIssue(
					"undeclared_skill_script",
					fullPath,
					fmt.Sprintf("skill script %q is undeclared in hugo.json permissions.skillScripts[]", fullPath),
					ErrInvalidSkillScript,
				)
			}
		}
	}
}

func normalizeSkillScriptPath(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("script path is required")
	}
	candidate := raw
	if !strings.HasPrefix(candidate, "scripts/") {
		if strings.Contains(candidate, "/") || strings.Contains(candidate, "\\") {
			return "", fmt.Errorf("script path %q must be under scripts/", raw)
		}
		candidate = "scripts/" + candidate
	}
	clean, err := loader.ValidateRelativePath(candidate)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(clean, "scripts/") {
		return "", fmt.Errorf("script path %q must be under scripts/", raw)
	}
	return clean, nil
}

func normalizeSHA256Hex(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "sha256:")
	if !hex64RE.MatchString(s) {
		return "", errors.New("must be 64 lowercase hex characters")
	}
	return s, nil
}

func validateRoutines(
	files map[string][]byte,
	allPaths []string,
	listed map[string]struct{},
	consumed map[string]struct{},
	report *ValidationReport,
	addIssue func(code, p, msg string, sentinel error),
) {
	pathSet := make(map[string]struct{}, len(listed))
	for p := range listed {
		pathSet[p] = struct{}{}
	}
	for _, p := range allPaths {
		if strings.HasPrefix(p, "routines/") && (strings.HasSuffix(p, ".yaml") || strings.HasSuffix(p, ".yml")) {
			pathSet[p] = struct{}{}
		}
	}

	routinePaths := make([]string, 0, len(pathSet))
	for p := range pathSet {
		routinePaths = append(routinePaths, p)
	}
	slices.Sort(routinePaths)

	for _, p := range routinePaths {
		consumed[p] = struct{}{}
		raw, ok := files[p]
		if !ok {
			addIssue("invalid_routine", p, "routine file missing", ErrInvalidRoutine)
			continue
		}
		spec, err := parseAndValidateRoutine(p, raw)
		if err != nil {
			code := "invalid_routine"
			if errors.Is(err, ErrPlaceholderRejected) {
				code = "placeholder_rejected"
			}
			addIssue(code, p, err.Error(), err)
			continue
		}
		report.Routines = append(report.Routines, spec)
	}
}

func parseAndValidateRoutine(p string, raw []byte) (RoutineSpec, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return RoutineSpec{}, fmt.Errorf("%w: empty routine file", ErrInvalidRoutine)
	}

	var spec RoutineSpec
	dec := yaml.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&spec); err != nil {
		return RoutineSpec{}, fmt.Errorf("%w: %v", ErrInvalidRoutine, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return RoutineSpec{}, fmt.Errorf("%w: multiple YAML documents are not allowed", ErrInvalidRoutine)
	}
	spec.Path = p

	if err := validateRoutineSpec(&spec); err != nil {
		return RoutineSpec{}, err
	}
	return spec, nil
}

func validateRoutineSpec(spec *RoutineSpec) error {
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Instruction = strings.TrimSpace(spec.Instruction)
	if spec.Name == "" {
		return fmt.Errorf("%w: routine name is required", ErrInvalidRoutine)
	}
	if spec.Instruction == "" {
		return fmt.Errorf("%w: routine %q instruction is required", ErrInvalidRoutine, spec.Name)
	}
	if len(spec.Triggers) == 0 {
		return fmt.Errorf("%w: routine %q requires at least one trigger", ErrInvalidRoutine, spec.Name)
	}

	for i, tr := range spec.Triggers {
		if containsPlaceholder(tr.Kind) || containsPlaceholder(tr.Cron) || containsPlaceholder(tr.Preset) ||
			containsPlaceholder(tr.TZ) || containsPlaceholder(tr.Timezone) || containsPlaceholder(tr.At) || containsPlaceholder(tr.RunAt) {
			return fmt.Errorf("%w: routine %q trigger[%d] contains ${VAR} placeholder", ErrPlaceholderRejected, spec.Name, i)
		}
		if hasPlaceholderInAny(tr.Extra) {
			return fmt.Errorf("%w: routine %q trigger[%d] contains ${VAR} placeholder", ErrPlaceholderRejected, spec.Name, i)
		}

		kind := fire.TriggerKind(strings.TrimSpace(tr.Kind))
		if !kind.Valid() {
			return fmt.Errorf("%w: routine %q trigger[%d] has unsupported kind %q", ErrInvalidRoutine, spec.Name, i, tr.Kind)
		}

		switch kind {
		case fire.TriggerSchedule:
			payload, err := json.Marshal(cloud.ScheduleSpec{
				Cron:     tr.Cron,
				Preset:   tr.Preset,
				TZ:       tr.TZ,
				Timezone: tr.Timezone,
			})
			if err != nil {
				return fmt.Errorf("%w: routine %q trigger[%d]: %v", ErrInvalidRoutine, spec.Name, i, err)
			}
			if _, err := cloud.ParseScheduleSpec(payload); err != nil {
				return fmt.Errorf("%w: routine %q trigger[%d]: %v", ErrInvalidRoutine, spec.Name, i, err)
			}
		case fire.TriggerOnce:
			payload, err := json.Marshal(cloud.OnceSpec{
				At:       tr.At,
				RunAt:    tr.RunAt,
				TZ:       tr.TZ,
				Timezone: tr.Timezone,
			})
			if err != nil {
				return fmt.Errorf("%w: routine %q trigger[%d]: %v", ErrInvalidRoutine, spec.Name, i, err)
			}
			if _, err := cloud.ParseOnceSpec(payload); err != nil {
				return fmt.Errorf("%w: routine %q trigger[%d]: %v", ErrInvalidRoutine, spec.Name, i, err)
			}
		}
	}
	return nil
}

func validateBotTemplates(
	files map[string][]byte,
	allPaths []string,
	listed map[string]struct{},
	consumed map[string]struct{},
	report *ValidationReport,
	addIssue func(code, p, msg string, sentinel error),
) {
	pathSet := make(map[string]struct{}, len(listed))
	for p := range listed {
		pathSet[p] = struct{}{}
	}
	for _, p := range allPaths {
		if strings.HasPrefix(p, "bots/") && (strings.HasSuffix(p, ".yaml") || strings.HasSuffix(p, ".yml")) {
			pathSet[p] = struct{}{}
		}
	}

	botPaths := make([]string, 0, len(pathSet))
	for p := range pathSet {
		botPaths = append(botPaths, p)
	}
	slices.Sort(botPaths)

	for _, p := range botPaths {
		consumed[p] = struct{}{}
		raw, ok := files[p]
		if !ok {
			addIssue("invalid_bot_template", p, "bot template file missing", ErrInvalidBotTemplate)
			continue
		}
		spec, err := parseAndValidateBotTemplate(p, raw)
		if err != nil {
			code := "invalid_bot_template"
			if errors.Is(err, ErrPlaceholderRejected) {
				code = "placeholder_rejected"
			}
			addIssue(code, p, err.Error(), err)
			continue
		}
		report.BotTemplates = append(report.BotTemplates, spec)
	}
}

func parseAndValidateBotTemplate(p string, raw []byte) (BotTemplateSpec, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return BotTemplateSpec{}, fmt.Errorf("%w: empty bot template file", ErrInvalidBotTemplate)
	}

	// Inspect generic YAML node tree first to reject forbidden secret-bearing keys
	// and multiple YAML documents.
	var rootNode yaml.Node
	nodeDec := yaml.NewDecoder(bytes.NewReader(trimmed))
	if err := nodeDec.Decode(&rootNode); err != nil {
		return BotTemplateSpec{}, fmt.Errorf("%w: %v", ErrInvalidBotTemplate, err)
	}
	var extra any
	if err := nodeDec.Decode(&extra); err != io.EOF {
		return BotTemplateSpec{}, fmt.Errorf("%w: multiple YAML documents are not allowed", ErrInvalidBotTemplate)
	}
	if badKey := findForbiddenBotTemplateKey(&rootNode); badKey != "" {
		return BotTemplateSpec{}, fmt.Errorf("%w: bot template must not contain secret or connection field %q", ErrInvalidBotTemplate, badKey)
	}

	var spec BotTemplateSpec
	if err := rootNode.Decode(&spec); err != nil {
		return BotTemplateSpec{}, fmt.Errorf("%w: %v", ErrInvalidBotTemplate, err)
	}
	spec.Path = p
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Instructions = strings.TrimSpace(spec.Instructions)

	if spec.Name == "" {
		return BotTemplateSpec{}, fmt.Errorf("%w: bot template name is required", ErrInvalidBotTemplate)
	}
	if spec.Instructions == "" {
		return BotTemplateSpec{}, fmt.Errorf("%w: bot template %q instructions are required", ErrInvalidBotTemplate, spec.Name)
	}
	if containsPlaceholder(spec.Name) || containsPlaceholder(spec.Avatar) || hasPlaceholderInAny(spec.BrowserRouting) {
		return BotTemplateSpec{}, fmt.Errorf("%w: bot template %q must not contain ${VAR} placeholder", ErrPlaceholderRejected, spec.Name)
	}
	if spec.ApprovalMode != "" {
		switch spec.ApprovalMode {
		case "ask", "auto", "full":
		default:
			return BotTemplateSpec{}, fmt.Errorf("%w: bot template %q has invalid approval_mode %q (allowed: ask, auto, full)", ErrInvalidBotTemplate, spec.Name, spec.ApprovalMode)
		}
	}
	if spec.Models != nil {
		for _, m := range []string{spec.Models.Main, spec.Models.Computer, spec.Models.Approval, spec.Models.Upkeep} {
			if containsPlaceholder(m) {
				return BotTemplateSpec{}, fmt.Errorf("%w: bot template %q models must not contain ${VAR} placeholder", ErrPlaceholderRejected, spec.Name)
			}
		}
	}
	if spec.Grants != nil {
		for _, list := range [][]string{spec.Grants.MCP, spec.Grants.Skills, spec.Grants.Builtin, spec.Grants.Delegate, spec.Grants.Credentials} {
			for _, item := range list {
				if containsPlaceholder(item) {
					return BotTemplateSpec{}, fmt.Errorf("%w: bot template %q grants must not contain ${VAR} placeholder", ErrPlaceholderRejected, spec.Name)
				}
			}
		}
	}
	for i := range spec.Routines {
		if err := validateRoutineSpec(&spec.Routines[i]); err != nil {
			if errors.Is(err, ErrPlaceholderRejected) {
				return BotTemplateSpec{}, err
			}
			return BotTemplateSpec{}, fmt.Errorf("%w: %v", ErrInvalidBotTemplate, err)
		}
	}
	return spec, nil
}

func findForbiddenBotTemplateKey(node *yaml.Node) string {
	if node == nil {
		return ""
	}
	switch node.Kind {
	case yaml.DocumentNode:
		for _, child := range node.Content {
			if k := findForbiddenBotTemplateKey(child); k != "" {
				return k
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			kNode := node.Content[i]
			vNode := node.Content[i+1]
			keyLower := strings.ToLower(strings.TrimSpace(kNode.Value))
			if _, forbidden := forbiddenBotTemplateKeys[keyLower]; forbidden {
				return kNode.Value
			}
			if k := findForbiddenBotTemplateKey(vNode); k != "" {
				return k
			}
		}
	case yaml.SequenceNode:
		for _, child := range node.Content {
			if k := findForbiddenBotTemplateKey(child); k != "" {
				return k
			}
		}
	case yaml.AliasNode:
		return findForbiddenBotTemplateKey(node.Alias)
	}
	return ""
}

func validatePolicies(
	files map[string][]byte,
	allPaths []string,
	listed map[string]struct{},
	consumed map[string]struct{},
	report *ValidationReport,
	addIssue func(code, p, msg string, sentinel error),
) {
	pathSet := make(map[string]struct{}, len(listed))
	for p := range listed {
		pathSet[p] = struct{}{}
	}
	for _, p := range allPaths {
		if strings.HasPrefix(p, "policies/") && strings.HasSuffix(p, ".cel.yaml") {
			pathSet[p] = struct{}{}
		}
	}

	policyPaths := make([]string, 0, len(pathSet))
	for p := range pathSet {
		policyPaths = append(policyPaths, p)
	}
	slices.Sort(policyPaths)

	for _, p := range policyPaths {
		consumed[p] = struct{}{}
		raw, ok := files[p]
		if !ok {
			addIssue("invalid_policy", p, "policy file missing", ErrInvalidPolicy)
			continue
		}
		specs, err := cel.ParseYAML(bytes.NewReader(raw), cel.ScopePlugin, p)
		if err != nil {
			addIssue("invalid_policy", p, err.Error(), fmt.Errorf("%w: %v", ErrInvalidPolicy, err))
			continue
		}
		if len(specs) == 0 {
			addIssue("invalid_policy", p, "policy file must define at least one rule", ErrInvalidPolicy)
			continue
		}
		if _, err := cel.Compile(specs); err != nil {
			addIssue("invalid_policy", p, err.Error(), fmt.Errorf("%w: %v", ErrInvalidPolicy, err))
			continue
		}
		report.Policies = append(report.Policies, PolicyFileSpec{
			Path:  p,
			Rules: specs,
		})
	}
}

func hasPlaceholderInAny(v any) bool {
	switch node := v.(type) {
	case string:
		return containsPlaceholder(node)
	case map[string]any:
		for k, val := range node {
			if containsPlaceholder(k) || hasPlaceholderInAny(val) {
				return true
			}
		}
	case []any:
		for _, elem := range node {
			if hasPlaceholderInAny(elem) {
				return true
			}
		}
	}
	return false
}

func emitValidateLog(ctx context.Context, cfg validateConfig, b *Bundle, report *ValidationReport, err error) {
	if cfg.logger == nil {
		return
	}
	outcome := "ok"
	pluginName := ""
	pluginVersion := ""
	digest := ""
	fileCount := 0
	skippedCount := 0
	if b != nil {
		pluginName = b.Manifest.Name
		pluginVersion = b.Manifest.Version
		digest = b.CanonicalDigest()
		fileCount = len(b.Entries)
	}
	if report != nil {
		skippedCount = len(report.Skipped)
	}
	if err != nil {
		outcome = outcomeForError(err)
	}
	cfg.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("account_id", cfg.accountID),
		slog.String("bot_id", cfg.botID),
		slog.String("run_id", cfg.runID),
		slog.String("outcome", outcome),
		slog.String("op", "validate"),
		slog.String("plugin_name", pluginName),
		slog.String("plugin_version", pluginVersion),
		slog.String("digest", digest),
		slog.Int("file_count", fileCount),
		slog.Int("skipped_count", skippedCount),
	)
}

func outcomeForError(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrPrivateEndpoint):
		return "private_endpoint"
	case errors.Is(err, ErrInsecureEndpoint):
		return "insecure_endpoint"
	case errors.Is(err, ErrEndpointResolution):
		return "endpoint_resolution"
	case errors.Is(err, ErrPlaceholderRejected):
		return "placeholder_rejected"
	case errors.Is(err, ErrInvalidName):
		return "invalid_name"
	case errors.Is(err, ErrInvalidVersion):
		return "invalid_version"
	case errors.Is(err, ErrUnpinnedStdio):
		return "unpinned_stdio"
	case errors.Is(err, ErrInvalidSkill):
		return "invalid_skill"
	case errors.Is(err, ErrInvalidSkillScript):
		return "invalid_skill_script"
	case errors.Is(err, ErrInvalidRoutine):
		return "invalid_routine"
	case errors.Is(err, ErrInvalidBotTemplate):
		return "invalid_bot_template"
	case errors.Is(err, ErrInvalidPolicy):
		return "invalid_policy"
	case errors.Is(err, ErrDecompressionBomb):
		return "decompression_bomb"
	case errors.Is(err, ErrBundleTooLarge):
		return "bundle_too_large"
	case errors.Is(err, ErrTooManyFiles):
		return "too_many_files"
	case errors.Is(err, ErrPathEscape):
		return "path_escape"
	case errors.Is(err, ErrMissingManifest):
		return "missing_manifest"
	case errors.Is(err, ErrInvalidManifest):
		return "invalid_manifest"
	case errors.Is(err, ErrInvalidMCP):
		return "invalid_mcp"
	case errors.Is(err, ErrInvalidHugo):
		return "invalid_hugo"
	case errors.Is(err, ErrInvalidArchive):
		return "invalid_archive"
	default:
		return "error"
	}
}
