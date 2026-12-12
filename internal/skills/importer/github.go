// Package importer implements GitHub pinned-commit multi-file skill importing
// with CR-003 / D-041 import-as-unapproved script consent gating and off-turn
// automatic skill proposal drafting (ticket SKL-IMPORT, docs/spec/EXTENSIONS.md).
package importer

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for SKL-IMPORT.
	LogEvent = "skl.skl_import"

	// SkillRunScriptToolName is the canonical tool name for sandboxed skill
	// script execution governed by CR-003 / D-041 digest-pinned consent.
	SkillRunScriptToolName = "skill_run_script"

	// DefaultGitHubAPIBaseURL is the default GitHub REST API base URL.
	DefaultGitHubAPIBaseURL = "https://api.github.com"

	// DefaultHTTPTimeout caps outbound GitHub API requests.
	DefaultHTTPTimeout = 15 * time.Second

	// MaxBundleFiles and MaxBundleBytes mirror D-041 skill bundle caps.
	MaxBundleFiles = loader.MaxBundleFiles
	MaxBundleBytes = loader.MaxBundleBytes

	// MaxTreeEntries bounds recursive GitHub tree parsing against repo bombs.
	MaxTreeEntries = 10_000

	// MaxSkillsPerImport bounds how many skills may be discovered in one preview/add.
	MaxSkillsPerImport = 100

	maxMetaBodyBytes     int64 = 1 * 1024 * 1024
	maxTreeBodyBytes     int64 = 16 * 1024 * 1024
	maxBlobEnvelopeBytes int64 = 16 * 1024 * 1024
	maxIdemEntries             = 4096
	githubPinPrefix            = "github:"
)

var (
	// ErrInvalidGitHubURL indicates the supplied URL is not a valid HTTPS GitHub
	// repository, folder, commit, or SKILL.md URL.
	ErrInvalidGitHubURL = fmt.Errorf("%w: invalid GitHub skill URL", ports.ErrInvalidInput)

	// ErrUnpinnedCommit indicates a commit SHA is not a 40-character hexadecimal SHA.
	ErrUnpinnedCommit = fmt.Errorf("%w: commit SHA must be a 40-character hex commit", ports.ErrInvalidInput)

	// ErrCommitMismatch indicates a previewed or resolved commit SHA does not match
	// the pinned commit SHA requested for import.
	ErrCommitMismatch = fmt.Errorf("%w: pinned commit SHA mismatch", ports.ErrConflict)

	// ErrTreeTruncated indicates GitHub truncated the recursive repository tree.
	ErrTreeTruncated = errors.New("skills importer: GitHub repository tree was truncated")

	// ErrNoSkillsFound indicates no supported skill folders were found or selected.
	ErrNoSkillsFound = fmt.Errorf("%w: no supported skills found", ports.ErrNotFound)

	// ErrDuplicateSkillName indicates two selected skills in one import share a name.
	ErrDuplicateSkillName = fmt.Errorf("%w: duplicate skill name in import", ports.ErrConflict)

	// ErrSecretInSkill indicates skill files contain raw secret material.
	ErrSecretInSkill = skillstore.ErrSecretInSkill

	// ErrScriptNotApproved indicates a skill script lacks a matching digest-pinned
	// approval row in skill_script_approvals and no approval workflow is configured.
	ErrScriptNotApproved = errors.New("skills importer: skill script requires human digest-pinned approval")

	// ErrScriptApprovalDenied indicates a person denied the script execution card.
	ErrScriptApprovalDenied = errors.New("skills importer: skill script approval denied")

	// ErrUntrustedApprover indicates an untrusted actor attempted to approve a
	// script execution or accept a skill proposal.
	ErrUntrustedApprover = errors.New("skills importer: untrusted actor cannot approve")

	// ErrPolicyDenied indicates policy.Decide denied the operation.
	ErrPolicyDenied = errors.New("skills importer: action denied by policy")
)

var (
	reGitHubOwner  = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	reGitHubRepo   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	reHex40        = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	reHex64        = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	reHeaderSecret = regexp.MustCompile(`(?i)\b(cookie|set-cookie|x-bf-vk|x-api-key|x-hugo-token|x-auth-token)\b(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|(\[REDACTED\]|[^\r\n;,"'}\]]+))`)
)

// GitHubTarget identifies a validated GitHub repository, optional ref, and
// optional subdirectory parsed from a user-supplied URL.
type GitHubTarget struct {
	Owner   string `json:"owner"`
	Repo    string `json:"repo"`
	Ref     string `json:"ref,omitempty"`
	Subpath string `json:"subpath,omitempty"`
	RawURL  string `json:"raw_url"`
}

// GitHubPin captures the immutable pinned provenance recorded in
// skill_revisions.author for every GitHub-imported skill.
type GitHubPin struct {
	Owner      string `json:"owner"`
	Repo       string `json:"repo"`
	CommitSHA  string `json:"commit_sha"`
	FolderPath string `json:"folder_path,omitempty"`
}

// IsCommitSHA reports whether s is a valid 40-character hexadecimal Git commit SHA.
func IsCommitSHA(s string) bool {
	return reHex40.MatchString(strings.TrimSpace(s))
}

// FormatGitHubPin formats canonical pinned GitHub provenance for skill_revisions.author.
func FormatGitHubPin(owner, repo, commitSHA, folderPath string) string {
	commit := strings.ToLower(strings.TrimSpace(commitSHA))
	folder := strings.Trim(strings.TrimSpace(folderPath), "/")
	if folder == "" || folder == "." {
		return fmt.Sprintf("%s%s/%s@%s", githubPinPrefix, owner, repo, commit)
	}
	return fmt.Sprintf("%s%s/%s@%s:%s", githubPinPrefix, owner, repo, commit, folder)
}

// ParseGitHubPin parses a canonical GitHub pin previously written by FormatGitHubPin.
func ParseGitHubPin(author string) (GitHubPin, bool) {
	trimmed := strings.TrimSpace(author)
	if !strings.HasPrefix(trimmed, githubPinPrefix) {
		return GitHubPin{}, false
	}
	rest := strings.TrimPrefix(trimmed, githubPinPrefix)
	repoPart, afterAt, ok := strings.Cut(rest, "@")
	if !ok {
		return GitHubPin{}, false
	}
	owner, repo, ok := strings.Cut(repoPart, "/")
	if !ok || !reGitHubOwner.MatchString(owner) || !isValidGitHubRepo(repo) {
		return GitHubPin{}, false
	}
	commitSHA, folderPath, _ := strings.Cut(afterAt, ":")
	if !IsCommitSHA(commitSHA) {
		return GitHubPin{}, false
	}
	return GitHubPin{
		Owner:      owner,
		Repo:       repo,
		CommitSHA:  strings.ToLower(commitSHA),
		FolderPath: strings.Trim(folderPath, "/"),
	}, true
}

// ParseGitHubURL parses and validates a GitHub repository, tree folder, commit,
// or SKILL.md blob URL. Only HTTPS URLs targeting github.com (or explicitly
// allowlisted hosts) without embedded credentials, query strings, fragments, or
// path traversal are accepted.
func ParseGitHubURL(raw string, allowedHosts ...string) (GitHubTarget, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return GitHubTarget{}, fmt.Errorf("%w: URL is required", ErrInvalidGitHubURL)
	}
	for _, r := range trimmed {
		if r == 0 || unicode.IsControl(r) {
			return GitHubTarget{}, fmt.Errorf("%w: URL contains control characters", ErrInvalidGitHubURL)
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return GitHubTarget{}, fmt.Errorf("%w: %v", ErrInvalidGitHubURL, err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return GitHubTarget{}, fmt.Errorf("%w: scheme %q must be https", ErrInvalidGitHubURL, u.Scheme)
	}
	if u.User != nil {
		return GitHubTarget{}, fmt.Errorf("%w: embedded URL credentials are not allowed", ErrInvalidGitHubURL)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return GitHubTarget{}, fmt.Errorf("%w: query parameters and fragments are not allowed", ErrInvalidGitHubURL)
	}

	host := strings.ToLower(u.Hostname())
	if !isAllowedGitHubHost(host, allowedHosts) {
		return GitHubTarget{}, fmt.Errorf("%w: host %q is not allowed", ErrInvalidGitHubURL, host)
	}
	if u.Port() != "" && !slices.ContainsFunc(allowedHosts, func(h string) bool {
		return strings.EqualFold(strings.TrimSpace(h), strings.ToLower(u.Host))
	}) {
		return GitHubTarget{}, fmt.Errorf("%w: custom port is not allowed", ErrInvalidGitHubURL)
	}

	if strings.ContainsRune(u.Path, '\\') {
		return GitHubTarget{}, fmt.Errorf("%w: backslashes are not allowed", ErrInvalidGitHubURL)
	}
	cleanPath := strings.Trim(u.Path, "/")
	if cleanPath == "" {
		return GitHubTarget{}, fmt.Errorf("%w: missing owner and repository", ErrInvalidGitHubURL)
	}
	rawSegs := strings.Split(cleanPath, "/")
	for _, seg := range rawSegs {
		if seg == "" || seg == "." || seg == ".." {
			return GitHubTarget{}, fmt.Errorf("%w: illegal path segment in URL", ErrInvalidGitHubURL)
		}
	}
	if len(rawSegs) < 2 {
		return GitHubTarget{}, fmt.Errorf("%w: URL must include owner and repository", ErrInvalidGitHubURL)
	}

	owner := rawSegs[0]
	repo := strings.TrimSuffix(rawSegs[1], ".git")
	if !reGitHubOwner.MatchString(owner) || !isValidGitHubRepo(repo) {
		return GitHubTarget{}, fmt.Errorf("%w: invalid owner or repository name", ErrInvalidGitHubURL)
	}

	target := GitHubTarget{
		Owner: owner,
		Repo:  repo,
	}

	switch len(rawSegs) {
	case 2:
		// Repository root at default branch.
	default:
		kind := rawSegs[2]
		switch kind {
		case "tree":
			if len(rawSegs) < 4 {
				return GitHubTarget{}, fmt.Errorf("%w: /tree/ URL requires a ref", ErrInvalidGitHubURL)
			}
			if err := validateRefSegment(rawSegs[3]); err != nil {
				return GitHubTarget{}, err
			}
			target.Ref = rawSegs[3]
			if len(rawSegs) > 4 {
				sub, err := validateSubpath(strings.Join(rawSegs[4:], "/"))
				if err != nil {
					return GitHubTarget{}, err
				}
				target.Subpath = sub
			}
		case "commit":
			if len(rawSegs) != 4 || !IsCommitSHA(rawSegs[3]) {
				return GitHubTarget{}, fmt.Errorf("%w: /commit/ URL requires a 40-hex commit SHA", ErrInvalidGitHubURL)
			}
			target.Ref = strings.ToLower(rawSegs[3])
		case "blob":
			if len(rawSegs) < 5 {
				return GitHubTarget{}, fmt.Errorf("%w: /blob/ URL requires a ref and SKILL.md path", ErrInvalidGitHubURL)
			}
			if err := validateRefSegment(rawSegs[3]); err != nil {
				return GitHubTarget{}, err
			}
			if rawSegs[len(rawSegs)-1] != "SKILL.md" {
				return GitHubTarget{}, fmt.Errorf("%w: /blob/ URL must target SKILL.md", ErrInvalidGitHubURL)
			}
			target.Ref = rawSegs[3]
			if len(rawSegs) > 5 {
				sub, err := validateSubpath(strings.Join(rawSegs[4:len(rawSegs)-1], "/"))
				if err != nil {
					return GitHubTarget{}, err
				}
				target.Subpath = sub
			}
		default:
			return GitHubTarget{}, fmt.Errorf("%w: unsupported GitHub URL path %q", ErrInvalidGitHubURL, kind)
		}
	}

	canonicalHost := host
	if canonicalHost == "www.github.com" {
		canonicalHost = "github.com"
	}
	target.RawURL = buildCanonicalGitHubURL(canonicalHost, target)
	return target, nil
}

// GitHubTreeEntry describes one entry in a GitHub recursive Git tree response.
type GitHubTreeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

// GitHubTree represents the recursive tree at a single pinned commit SHA.
type GitHubTree struct {
	SHA       string            `json:"sha"`
	Entries   []GitHubTreeEntry `json:"tree"`
	Truncated bool              `json:"truncated"`
}

// GitHubClient abstracts read-only GitHub REST API calls used during preview
// so unit tests use recorded HTTP fixtures or doubles with zero live calls.
type GitHubClient interface {
	DefaultBranch(ctx context.Context, owner, repo string) (string, error)
	ResolveCommit(ctx context.Context, owner, repo, ref string) (string, error)
	GetTree(ctx context.Context, owner, repo, commitSHA string) (GitHubTree, error)
	GetBlob(ctx context.Context, owner, repo, blobSHA string, maxBytes int64) ([]byte, error)
}

// HTTPGitHubClientConfig configures HTTPGitHubClient.
type HTTPGitHubClientConfig struct {
	// APIBaseURL defaults to https://api.github.com. Tests inject an httptest.Server URL.
	APIBaseURL string
	// HTTPClient optionally overrides the HTTP client.
	HTTPClient *http.Client
	// Token optionally supplies a bearer token (never logged or returned in errors).
	Token string
	// TokenProvider optionally resolves a bearer token dynamically per request.
	TokenProvider func(ctx context.Context) (string, error)
	// UserAgent overrides the default User-Agent header.
	UserAgent string
}

// HTTPGitHubClient implements GitHubClient over GitHub REST API v3.
type HTTPGitHubClient struct {
	baseURL       *url.URL
	httpClient    *http.Client
	token         string
	tokenProvider func(ctx context.Context) (string, error)
	userAgent     string
}

// NewHTTPGitHubClient constructs an HTTPGitHubClient with bounded timeouts and
// cross-host redirect protection.
func NewHTTPGitHubClient(cfg HTTPGitHubClientConfig) (*HTTPGitHubClient, error) {
	rawBase := strings.TrimSpace(cfg.APIBaseURL)
	if rawBase == "" {
		rawBase = DefaultGitHubAPIBaseURL
	}
	parsed, err := url.Parse(strings.TrimRight(rawBase, "/"))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return nil, fmt.Errorf("%w: invalid GitHub API base URL", ports.ErrInvalidInput)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w: API base URL must not contain credentials", ports.ErrInvalidInput)
	}

	baseClient := cfg.HTTPClient
	if baseClient == nil {
		baseClient = &http.Client{Timeout: DefaultHTTPTimeout}
	}
	// Clone the client so we enforce same-origin redirects and never leak auth
	// tokens across hosts without mutating the caller's *http.Client.
	cloned := *baseClient
	allowedHost := strings.ToLower(parsed.Host)
	allowedScheme := strings.ToLower(parsed.Scheme)
	origCheck := baseClient.CheckRedirect
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("skills importer: too many redirects")
		}
		if !strings.EqualFold(req.URL.Host, allowedHost) || !strings.EqualFold(req.URL.Scheme, allowedScheme) {
			return errors.New("skills importer: cross-origin redirect blocked")
		}
		req.Header.Del("Authorization")
		if origCheck != nil {
			return origCheck(req, via)
		}
		return nil
	}

	ua := strings.TrimSpace(cfg.UserAgent)
	if ua == "" {
		ua = "hugo-skill-importer/" + buildinfo.FullVersion()
	}
	return &HTTPGitHubClient{
		baseURL:       parsed,
		httpClient:    &cloned,
		token:         strings.TrimSpace(cfg.Token),
		tokenProvider: cfg.TokenProvider,
		userAgent:     ua,
	}, nil
}

// DefaultBranch fetches the repository's default branch name.
func (c *HTTPGitHubClient) DefaultBranch(ctx context.Context, owner, repo string) (string, error) {
	if !reGitHubOwner.MatchString(owner) || !isValidGitHubRepo(repo) {
		return "", ErrInvalidGitHubURL
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s", c.baseURL.String(), url.PathEscape(owner), url.PathEscape(repo))
	body, err := c.doGET(ctx, endpoint, maxMetaBodyBytes)
	if err != nil {
		return "", err
	}
	var payload struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("skills importer: decode repository metadata: %w", err)
	}
	branch := strings.TrimSpace(payload.DefaultBranch)
	if branch == "" {
		return "", fmt.Errorf("%w: repository default branch is empty", ports.ErrInvalidInput)
	}
	return branch, nil
}

// ResolveCommit resolves a branch, tag, or commit ref to an exact 40-hex commit SHA.
func (c *HTTPGitHubClient) ResolveCommit(ctx context.Context, owner, repo, ref string) (string, error) {
	if !reGitHubOwner.MatchString(owner) || !isValidGitHubRepo(repo) {
		return "", ErrInvalidGitHubURL
	}
	if err := validateRefSegment(ref); err != nil {
		return "", err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/commits/%s", c.baseURL.String(), url.PathEscape(owner), url.PathEscape(repo), escapeRefPath(ref))
	body, err := c.doGET(ctx, endpoint, maxMetaBodyBytes)
	if err != nil {
		return "", err
	}
	var payload struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("skills importer: decode commit metadata: %w", err)
	}
	sha := strings.ToLower(strings.TrimSpace(payload.SHA))
	if !IsCommitSHA(sha) {
		return "", fmt.Errorf("%w: GitHub returned invalid commit SHA", ErrUnpinnedCommit)
	}
	return sha, nil
}

// GetTree fetches the recursive Git tree pinned to commitSHA.
func (c *HTTPGitHubClient) GetTree(ctx context.Context, owner, repo, commitSHA string) (GitHubTree, error) {
	if !reGitHubOwner.MatchString(owner) || !isValidGitHubRepo(repo) {
		return GitHubTree{}, ErrInvalidGitHubURL
	}
	commit := strings.ToLower(strings.TrimSpace(commitSHA))
	if !IsCommitSHA(commit) {
		return GitHubTree{}, ErrUnpinnedCommit
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/git/trees/%s?recursive=1", c.baseURL.String(), url.PathEscape(owner), url.PathEscape(repo), commit)
	body, err := c.doGET(ctx, endpoint, maxTreeBodyBytes)
	if err != nil {
		return GitHubTree{}, err
	}
	var tree GitHubTree
	if err := json.Unmarshal(body, &tree); err != nil {
		return GitHubTree{}, fmt.Errorf("skills importer: decode git tree: %w", err)
	}
	if tree.Truncated {
		return GitHubTree{}, ErrTreeTruncated
	}
	return tree, nil
}

// GetBlob downloads and decodes a Git blob by exact blob SHA with a strict byte limit.
func (c *HTTPGitHubClient) GetBlob(ctx context.Context, owner, repo, blobSHA string, maxBytes int64) ([]byte, error) {
	if !reGitHubOwner.MatchString(owner) || !isValidGitHubRepo(repo) {
		return nil, ErrInvalidGitHubURL
	}
	sha := strings.ToLower(strings.TrimSpace(blobSHA))
	if !IsCommitSHA(sha) {
		return nil, fmt.Errorf("%w: invalid git blob SHA", ports.ErrInvalidInput)
	}
	if maxBytes <= 0 || maxBytes > MaxBundleBytes {
		maxBytes = MaxBundleBytes
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/git/blobs/%s", c.baseURL.String(), url.PathEscape(owner), url.PathEscape(repo), sha)
	body, err := c.doGET(ctx, endpoint, maxBlobEnvelopeBytes)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		Size     int64  `json:"size"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("skills importer: decode git blob: %w", err)
	}
	if payload.Size < 0 || payload.Size > maxBytes {
		return nil, loader.ErrBundleTooLarge
	}
	switch strings.ToLower(strings.TrimSpace(payload.Encoding)) {
	case "base64":
		cleaned := strings.ReplaceAll(strings.ReplaceAll(payload.Content, "\n", ""), "\r", "")
		if int64(base64.StdEncoding.DecodedLen(len(cleaned))) > maxBytes+4 {
			return nil, loader.ErrBundleTooLarge
		}
		decoded, err := base64.StdEncoding.DecodeString(cleaned)
		if err != nil {
			return nil, fmt.Errorf("skills importer: decode base64 blob: %w", err)
		}
		if int64(len(decoded)) > maxBytes {
			return nil, loader.ErrBundleTooLarge
		}
		return decoded, nil
	case "utf-8", "utf8", "":
		raw := []byte(payload.Content)
		if int64(len(raw)) > maxBytes {
			return nil, loader.ErrBundleTooLarge
		}
		return raw, nil
	default:
		return nil, fmt.Errorf("%w: unsupported git blob encoding %q", ports.ErrInvalidInput, payload.Encoding)
	}
}

func (c *HTTPGitHubClient) doGET(ctx context.Context, endpoint string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", c.userAgent)

	token := c.token
	if c.tokenProvider != nil {
		resolved, err := c.tokenProvider(ctx)
		if err != nil {
			return nil, errors.New("skills importer: failed to resolve GitHub credentials")
		}
		if strings.TrimSpace(resolved) != "" {
			token = strings.TrimSpace(resolved)
		}
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		var known []string
		if token != "" {
			known = []string{token}
		}
		return nil, fmt.Errorf("skills importer: GitHub request failed: %s", scrubErrorText(err.Error(), known))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: GitHub resource not found", ports.ErrNotFound)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("skills importer: GitHub access refused (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("skills importer: GitHub returned HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("skills importer: read GitHub response: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, loader.ErrBundleTooLarge
	}
	return data, nil
}

// GitHubImporterConfig configures a GitHubImporter.
type GitHubImporterConfig struct {
	// Store persists imported skills, revisions, blobs, and skill_files (required for Add).
	Store *skillstore.Store
	// Client performs read-only GitHub API lookups (defaults to NewHTTPGitHubClient).
	Client GitHubClient
	// AllowedHosts optionally permits additional GitHub hostnames in user URLs.
	AllowedHosts []string
	// Clock overrides wall time (defaults to ports.RealClock{}).
	Clock ports.Clock
	// Telemetry wires logger and tracer from initialized telemetry.Providers.
	Telemetry *telemetry.Providers
	// Logger overrides the structured logger for skl.skl_import events.
	Logger *slog.Logger
	// Tracer overrides the OpenTelemetry tracer.
	Tracer trace.Tracer
	// KnownSecrets registers additional runtime secret values forbidden in skill bundles.
	KnownSecrets []string
}

// PreviewRequest describes a GitHub skill repository or folder preview.
type PreviewRequest struct {
	URL       string `json:"url"`
	Ref       string `json:"ref,omitempty"`
	CommitSHA string `json:"commit_sha,omitempty"`
	Subpath   string `json:"subpath,omitempty"`
	BotID     string `json:"bot_id,omitempty"`
	RunID     string `json:"run_id,omitempty"`
}

// PreviewScript describes a validated script bundled in an imported skill.
// Per CR-003 / D-041, imported scripts ALWAYS start unapproved (`Approved: false`).
type PreviewScript struct {
	Path             string                   `json:"path"`
	Runtime          ports.SkillScriptRuntime `json:"runtime"`
	SHA256           string                   `json:"sha256"`
	Size             int64                    `json:"size"`
	Description      string                   `json:"description,omitempty"`
	ActionKinds      []ports.ActionKind       `json:"action_kinds,omitempty"`
	Secrets          []string                 `json:"secrets,omitempty"`
	RequirementsFile string                   `json:"requirements_file,omitempty"`
	Approved         bool                     `json:"approved"`
}

// PreviewSkill captures one validated skill discovered during a GitHub preview.
type PreviewSkill struct {
	Name         string             `json:"name"`
	Description  string             `json:"description"`
	FolderPath   string             `json:"folder_path"`
	Digest       string             `json:"digest"`
	FileCount    int                `json:"file_count"`
	TotalBytes   int64              `json:"total_bytes"`
	Files        []loader.InputFile `json:"-"`
	FilePaths    []string           `json:"file_paths"`
	Scripts      []PreviewScript    `json:"scripts,omitempty"`
	SkippedFiles []string           `json:"skipped_files,omitempty"`
}

// SkippedFolder records a candidate skill folder that failed validation during preview.
type SkippedFolder struct {
	FolderPath string `json:"folder_path"`
	Reason     string `json:"reason"`
}

// PreviewResult contains the commit-pinned preview of supported skills in a GitHub repo/folder.
type PreviewResult struct {
	Target    GitHubTarget    `json:"target"`
	CommitSHA string          `json:"commit_sha"`
	Skills    []PreviewSkill  `json:"skills"`
	Skipped   []SkippedFolder `json:"skipped,omitempty"`
}

// AddRequest adds previewed (or freshly previewed) GitHub skills into the tenant skill store
// pinned to the exact commit SHA.
type AddRequest struct {
	Preview        *PreviewResult `json:"preview,omitempty"`
	URL            string         `json:"url,omitempty"`
	Ref            string         `json:"ref,omitempty"`
	CommitSHA      string         `json:"commit_sha,omitempty"`
	Subpath        string         `json:"subpath,omitempty"`
	Selected       []string       `json:"selected,omitempty"`
	BotID          *string        `json:"bot_id,omitempty"`
	Scope          loader.Scope   `json:"scope,omitempty"`
	ConversationID string         `json:"conversation_id,omitempty"`
	RunID          string         `json:"run_id,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
}

// ImportedSkill summarizes one persisted skill imported from a pinned GitHub commit.
type ImportedSkill struct {
	SkillID     string          `json:"skill_id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Revision    int             `json:"revision"`
	Digest      string          `json:"digest"`
	Enabled     bool            `json:"enabled"`
	Owner       string          `json:"owner"`
	Repo        string          `json:"repo"`
	FolderPath  string          `json:"folder_path"`
	CommitSHA   string          `json:"commit_sha"`
	Pin         string          `json:"pin"`
	FileCount   int             `json:"file_count"`
	Scripts     []PreviewScript `json:"scripts,omitempty"`
}

// AddResult reports all skills added by GitHubImporter.Add.
type AddResult struct {
	Owner     string          `json:"owner"`
	Repo      string          `json:"repo"`
	CommitSHA string          `json:"commit_sha"`
	Skills    []ImportedSkill `json:"skills"`
	Skipped   []SkippedFolder `json:"skipped,omitempty"`
}

type addIdemKey struct {
	accountID string
	key       string
}

type addIdemEntry struct {
	reqHash string
	result  AddResult
}

// GitHubImporter previews and imports single- and multi-file skill bundles from
// GitHub repositories or folder URLs pinned to an immutable 40-hex commit SHA.
type GitHubImporter struct {
	store        *skillstore.Store
	client       GitHubClient
	allowedHosts []string
	clock        ports.Clock
	logger       *slog.Logger
	tracer       trace.Tracer
	knownSecrets []string

	idemMu    sync.Mutex
	idemOrder []addIdemKey
	idemCache map[addIdemKey]addIdemEntry
}

// NewGitHubImporter constructs a validated GitHubImporter.
func NewGitHubImporter(cfg GitHubImporterConfig) (*GitHubImporter, error) {
	client := cfg.Client
	if client == nil {
		var err error
		client, err = NewHTTPGitHubClient(HTTPGitHubClientConfig{})
		if err != nil {
			return nil, err
		}
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	logger, tracer := resolveTelemetry(cfg.Telemetry, cfg.Logger, cfg.Tracer)
	return &GitHubImporter{
		store:        cfg.Store,
		client:       client,
		allowedHosts: slices.Clone(cfg.AllowedHosts),
		clock:        clock,
		logger:       logger,
		tracer:       tracer,
		knownSecrets: slices.Clone(cfg.KnownSecrets),
		idemCache:    make(map[addIdemKey]addIdemEntry),
	}, nil
}

// Preview resolves req.URL to an immutable 40-hex commit SHA, scans all skill
// folders at that commit, validates every multi-file bundle (SKILL.md,
// manifest.json, replay.yaml, scripts/*.py|*.sh, references/*, assets/*), and
// returns supported skills alongside any skipped folders without mutating state.
func (g *GitHubImporter) Preview(ctx context.Context, req PreviewRequest) (*PreviewResult, error) {
	ctx, span := g.tracer.Start(ctx, "skills.importer.github.preview")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}

	target, err := ParseGitHubURL(req.URL, g.allowedHosts...)
	if err != nil {
		g.logEvent(ctx, acct, req.BotID, req.RunID, "invalid_url", "preview", "", 0, 0)
		return nil, err
	}
	if sub := strings.TrimSpace(req.Subpath); sub != "" {
		cleanSub, serr := validateSubpath(sub)
		if serr != nil {
			g.logEvent(ctx, acct, req.BotID, req.RunID, "invalid_subpath", "preview", "", 0, 0)
			return nil, serr
		}
		target.Subpath = cleanSub
	}

	pinnedReqSHA := strings.ToLower(strings.TrimSpace(req.CommitSHA))
	if pinnedReqSHA != "" && !IsCommitSHA(pinnedReqSHA) {
		g.logEvent(ctx, acct, req.BotID, req.RunID, "unpinned_commit", "preview", "", 0, 0)
		return nil, ErrUnpinnedCommit
	}

	ref := pinnedReqSHA
	if ref == "" {
		ref = strings.TrimSpace(req.Ref)
	}
	if ref == "" {
		ref = target.Ref
	}
	if ref == "" {
		defBranch, derr := g.client.DefaultBranch(ctx, target.Owner, target.Repo)
		if derr != nil {
			span.RecordError(derr)
			span.SetStatus(codes.Error, "default_branch_failed")
			g.logEvent(ctx, acct, req.BotID, req.RunID, outcomeForErr(derr), "preview", "", 0, 0)
			return nil, derr
		}
		ref = defBranch
	}

	commitSHA, err := g.client.ResolveCommit(ctx, target.Owner, target.Repo, ref)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "resolve_commit_failed")
		g.logEvent(ctx, acct, req.BotID, req.RunID, outcomeForErr(err), "preview", "", 0, 0)
		return nil, err
	}
	commitSHA = strings.ToLower(strings.TrimSpace(commitSHA))
	if !IsCommitSHA(commitSHA) {
		g.logEvent(ctx, acct, req.BotID, req.RunID, "unpinned_commit", "preview", "", 0, 0)
		return nil, ErrUnpinnedCommit
	}
	if pinnedReqSHA != "" && commitSHA != pinnedReqSHA {
		g.logEvent(ctx, acct, req.BotID, req.RunID, "commit_mismatch", "preview", commitSHA, 0, 0)
		return nil, fmt.Errorf("%w: resolved %s, expected %s", ErrCommitMismatch, commitSHA, pinnedReqSHA)
	}
	target.Ref = ref

	tree, err := g.client.GetTree(ctx, target.Owner, target.Repo, commitSHA)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "get_tree_failed")
		g.logEvent(ctx, acct, req.BotID, req.RunID, outcomeForErr(err), "preview", commitSHA, 0, 0)
		return nil, err
	}
	if tree.Truncated {
		g.logEvent(ctx, acct, req.BotID, req.RunID, "tree_truncated", "preview", commitSHA, 0, 0)
		return nil, ErrTreeTruncated
	}
	if len(tree.Entries) > MaxTreeEntries {
		g.logEvent(ctx, acct, req.BotID, req.RunID, "tree_too_large", "preview", commitSHA, 0, 0)
		return nil, fmt.Errorf("%w: repository tree exceeds %d entries", ports.ErrInvalidInput, MaxTreeEntries)
	}

	candidates := discoverCandidateFolders(tree.Entries, target.Subpath)
	if len(candidates) > MaxSkillsPerImport {
		g.logEvent(ctx, acct, req.BotID, req.RunID, "too_many_skills", "preview", commitSHA, 0, 0)
		return nil, fmt.Errorf("%w: repository contains more than %d skill folders", ports.ErrInvalidInput, MaxSkillsPerImport)
	}

	scope := loader.ScopeAccount
	if strings.TrimSpace(req.BotID) != "" {
		scope = loader.ScopeBot
	}

	res := &PreviewResult{
		Target:    target,
		CommitSHA: commitSHA,
	}

	for _, cand := range candidates {
		skill, skipped := g.loadCandidateSkill(ctx, target.Owner, target.Repo, cand, scope)
		if skipped != nil {
			res.Skipped = append(res.Skipped, *skipped)
			continue
		}
		res.Skills = append(res.Skills, *skill)
	}

	slices.SortFunc(res.Skills, func(a, b PreviewSkill) int {
		if c := strings.Compare(a.FolderPath, b.FolderPath); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	slices.SortFunc(res.Skipped, func(a, b SkippedFolder) int {
		return strings.Compare(a.FolderPath, b.FolderPath)
	})

	span.SetAttributes(
		attribute.String("skills.commit_sha", commitSHA),
		attribute.Int("skills.preview.supported", len(res.Skills)),
		attribute.Int("skills.preview.skipped", len(res.Skipped)),
	)
	g.logEvent(ctx, acct, req.BotID, req.RunID, "ok", "preview", commitSHA, len(res.Skills), len(res.Skipped))
	return res, nil
}

// Add persists supported skills from req.Preview (or freshly previewed from
// req.URL) pinned to the exact 40-hex commit SHA. Imported multi-file bundles
// retain validated scripts/*.py and scripts/*.sh with their SHA-256 recorded in
// skill_files while keeping skill_script_approvals empty (CR-003 / D-041).
func (g *GitHubImporter) Add(ctx context.Context, req AddRequest) (*AddResult, error) {
	ctx, span := g.tracer.Start(ctx, "skills.importer.github.add")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if g.store == nil {
		return nil, fmt.Errorf("%w: skill store is required for Add", ports.ErrInvalidInput)
	}

	botIDStr := derefString(req.BotID)

	preview := req.Preview
	if preview == nil {
		var perr error
		preview, perr = g.Preview(ctx, PreviewRequest{
			URL:       req.URL,
			Ref:       req.Ref,
			CommitSHA: req.CommitSHA,
			Subpath:   req.Subpath,
			BotID:     botIDStr,
			RunID:     req.RunID,
		})
		if perr != nil {
			return nil, perr
		}
	} else {
		commitSHA := strings.ToLower(strings.TrimSpace(preview.CommitSHA))
		if !IsCommitSHA(commitSHA) {
			g.logEvent(ctx, acct, botIDStr, req.RunID, "unpinned_commit", "add", "", 0, 0)
			return nil, ErrUnpinnedCommit
		}
		if reqCommit := strings.ToLower(strings.TrimSpace(req.CommitSHA)); reqCommit != "" {
			if !IsCommitSHA(reqCommit) {
				return nil, ErrUnpinnedCommit
			}
			if reqCommit != commitSHA {
				g.logEvent(ctx, acct, botIDStr, req.RunID, "commit_mismatch", "add", commitSHA, 0, 0)
				return nil, fmt.Errorf("%w: preview commit %s differs from requested %s", ErrCommitMismatch, commitSHA, reqCommit)
			}
		}
		if !reGitHubOwner.MatchString(preview.Target.Owner) || !isValidGitHubRepo(preview.Target.Repo) {
			return nil, ErrInvalidGitHubURL
		}
	}

	commitSHA := strings.ToLower(strings.TrimSpace(preview.CommitSHA))
	selected, err := selectPreviewSkills(preview.Skills, req.Selected)
	if err != nil {
		g.logEvent(ctx, acct, botIDStr, req.RunID, outcomeForErr(err), "add", commitSHA, 0, len(preview.Skipped))
		return nil, err
	}
	if len(selected) == 0 {
		g.logEvent(ctx, acct, botIDStr, req.RunID, "not_found", "add", commitSHA, 0, len(preview.Skipped))
		return nil, ErrNoSkillsFound
	}

	scope := req.Scope
	if scope == "" {
		if botIDStr != "" {
			scope = loader.ScopeBot
		} else {
			scope = loader.ScopeAccount
		}
	}
	if !scope.Valid() {
		return nil, fmt.Errorf("%w: %q", loader.ErrInvalidScope, scope)
	}

	// Re-validate every selected skill before writing anything so tampered
	// Preview structs, secret material, or duplicate names fail atomically.
	seenNames := make(map[string]struct{}, len(selected))
	validated := make([]PreviewSkill, 0, len(selected))
	for _, ps := range selected {
		for _, f := range ps.Files {
			if containsSecret(string(f.Content), g.knownSecrets) {
				g.logEvent(ctx, acct, botIDStr, req.RunID, "secret_rejected", "add", commitSHA, 0, len(preview.Skipped))
				return nil, ErrSecretInSkill
			}
		}
		loaded, lerr := loader.LoadFiles(folderLabelForPreview(ps.FolderPath, ps.Name), ps.Files,
			loader.WithContext(ctx),
			loader.WithSource(loader.SourceAuthored),
			loader.WithScope(scope),
			loader.WithRevision(1),
		)
		if lerr != nil {
			return nil, lerr
		}
		if ps.Digest != "" && !strings.EqualFold(ps.Digest, loaded.Digest) {
			return nil, fmt.Errorf("%w: skill %q digest changed since preview", skillstore.ErrDigestMismatch, loaded.Name)
		}
		if _, dup := seenNames[loaded.Name]; dup {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateSkillName, loaded.Name)
		}
		seenNames[loaded.Name] = struct{}{}
		ps.Name = loaded.Name
		ps.Description = loaded.Description
		ps.Digest = loaded.Digest
		ps.Scripts = buildPreviewScripts(loaded)
		validated = append(validated, ps)
	}

	idemKey := strings.TrimSpace(req.IdempotencyKey)
	reqHash := ""
	if idemKey != "" {
		reqHash = hashAddRequest(preview.Target.Owner, preview.Target.Repo, commitSHA, botIDStr, scope, validated)
		if cached, hit, conflict := g.lookupAddIdem(acct, idemKey, reqHash); conflict {
			g.logEvent(ctx, acct, botIDStr, req.RunID, "conflict", "add", commitSHA, 0, 0)
			return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
		} else if hit {
			g.logEvent(ctx, acct, botIDStr, req.RunID, "idempotent_replay", "add", commitSHA, len(cached.Skills), len(cached.Skipped))
			return cloneAddResult(&cached), nil
		}
	}

	var botPtr *string
	if botIDStr != "" {
		b := botIDStr
		botPtr = &b
	}

	out := AddResult{
		Owner:     preview.Target.Owner,
		Repo:      preview.Target.Repo,
		CommitSHA: commitSHA,
		Skills:    make([]ImportedSkill, 0, len(validated)),
		Skipped:   slices.Clone(preview.Skipped),
	}

	for _, ps := range validated {
		pin := FormatGitHubPin(preview.Target.Owner, preview.Target.Repo, commitSHA, ps.FolderPath)
		childIdem := ""
		if idemKey != "" {
			childIdem = fmt.Sprintf("gh:%s:%s:%s", idemKey, ps.FolderPath, ps.Name)
		}
		// Imported multi-file bundles retain validated scripts/*.py and scripts/*.sh
		// in skill_files with exact SHA-256 digests, and Store.Create never writes
		// any skill_script_approvals rows so scripts remain strictly unapproved
		// until explicit human digest-pinned consent (CR-003 / D-041).
		saved, cerr := g.store.Create(ctx, skillstore.CreateRequest{
			BotID:          botPtr,
			Source:         loader.SourceAuthored,
			Scope:          scope,
			Files:          cloneInputFiles(ps.Files),
			Author:         pin,
			RunID:          strings.TrimSpace(req.RunID),
			ConversationID: strings.TrimSpace(req.ConversationID),
			ExpectedDigest: ps.Digest,
			IdempotencyKey: childIdem,
		})
		if cerr != nil {
			span.RecordError(cerr)
			span.SetStatus(codes.Error, "store_create_failed")
			g.logEvent(ctx, acct, botIDStr, req.RunID, outcomeForErr(cerr), "add", commitSHA, len(out.Skills), len(out.Skipped))
			return nil, cerr
		}

		scripts := make([]PreviewScript, len(ps.Scripts))
		for idx, sc := range ps.Scripts {
			sc.Approved = false
			scripts[idx] = sc
		}
		out.Skills = append(out.Skills, ImportedSkill{
			SkillID:     saved.Skill.ID,
			Name:        saved.Skill.Name,
			Description: saved.Skill.Description,
			Revision:    saved.Skill.Revision,
			Digest:      saved.Skill.Digest,
			Enabled:     saved.Skill.Enabled,
			Owner:       preview.Target.Owner,
			Repo:        preview.Target.Repo,
			FolderPath:  ps.FolderPath,
			CommitSHA:   commitSHA,
			Pin:         pin,
			FileCount:   len(saved.Files),
			Scripts:     scripts,
		})
	}

	if idemKey != "" {
		g.storeAddIdem(acct, idemKey, reqHash, out)
	}

	span.SetAttributes(
		attribute.String("skills.commit_sha", commitSHA),
		attribute.Int("skills.added", len(out.Skills)),
	)
	g.logEvent(ctx, acct, botIDStr, req.RunID, "ok", "add", commitSHA, len(out.Skills), len(out.Skipped))
	return cloneAddResult(&out), nil
}

// --- CR-003 / D-041 Digest-Pinned Script Execution Consent Gate ---

// ScriptConsentGateConfig configures ScriptConsentGate.
type ScriptConsentGateConfig struct {
	// SkillFiles resolves the stored file SHA-256 for (skill_id, revision, script_path). Required.
	SkillFiles ports.SkillFileRepo
	// Skills optionally resolves a skill's current revision when req.Revision == 0.
	Skills ports.SkillRepo[mcpskills.Skill]
	// ScriptApprovals reads and persists digest-pinned script approvals. Required.
	ScriptApprovals ports.SkillScriptApprovalRepo
	// Approvals parks unapproved skill_run_script calls on a digest-pinned card (e.g. *cards.Service).
	Approvals ports.Approvals
	// CardReader optionally verifies persisted POL-CARDS approval details (auto-wired from *cards.Service).
	CardReader skillstore.ApprovalCardReader
	// Policy optionally evaluates policy.Decide (ActionKindExec) before execution.
	Policy ports.Policy
	// Runner executes the script only after digest-pinned consent and policy checks pass. Required.
	Runner ports.SkillScriptRunner
	// Clock overrides wall time (defaults to ports.RealClock{}).
	Clock ports.Clock
	// Telemetry wires logger and tracer from initialized telemetry.Providers.
	Telemetry *telemetry.Providers
	// Logger overrides the structured logger for skl.skl_import events.
	Logger *slog.Logger
	// Tracer overrides the OpenTelemetry tracer.
	Tracer trace.Tracer
}

// ScriptConsentGate wraps a ports.SkillScriptRunner to enforce CR-003 / D-041
// digest-pinned consent on imported multi-file skill scripts: unapproved or
// modified scripts park on a digest-pinned approval card before execution.
type ScriptConsentGate struct {
	skillFiles      ports.SkillFileRepo
	skills          ports.SkillRepo[mcpskills.Skill]
	scriptApprovals ports.SkillScriptApprovalRepo
	approvals       ports.Approvals
	cardReader      skillstore.ApprovalCardReader
	policy          ports.Policy
	runner          ports.SkillScriptRunner
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
}

var _ ports.SkillScriptRunner = (*ScriptConsentGate)(nil)

// NewScriptConsentGate constructs a validated ScriptConsentGate.
func NewScriptConsentGate(cfg ScriptConsentGateConfig) (*ScriptConsentGate, error) {
	if cfg.SkillFiles == nil {
		return nil, fmt.Errorf("%w: SkillFiles repository is required", ports.ErrInvalidInput)
	}
	if cfg.ScriptApprovals == nil {
		return nil, fmt.Errorf("%w: ScriptApprovals repository is required", ports.ErrInvalidInput)
	}
	if cfg.Runner == nil {
		return nil, fmt.Errorf("%w: SkillScriptRunner is required", ports.ErrInvalidInput)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	cardReader := cfg.CardReader
	if cardReader == nil && cfg.Approvals != nil {
		if cr, ok := cfg.Approvals.(skillstore.ApprovalCardReader); ok {
			cardReader = cr
		}
	}
	logger, tracer := resolveTelemetry(cfg.Telemetry, cfg.Logger, cfg.Tracer)
	return &ScriptConsentGate{
		skillFiles:      cfg.SkillFiles,
		skills:          cfg.Skills,
		scriptApprovals: cfg.ScriptApprovals,
		approvals:       cfg.Approvals,
		cardReader:      cardReader,
		policy:          cfg.Policy,
		runner:          cfg.Runner,
		clock:           clock,
		logger:          logger,
		tracer:          tracer,
	}, nil
}

// RunScript verifies that req.ScriptPath's exact SHA-256 in skill_files has an
// active digest-pinned approval in skill_script_approvals; if unapproved (such
// as any newly imported GitHub skill script) or modified, it parks on a
// digest-pinned approval card and records human consent before executing.
func (g *ScriptConsentGate) RunScript(ctx context.Context, req ports.SkillScriptRequest) (ports.SkillScriptResult, error) {
	ctx, span := g.tracer.Start(ctx, "skills.importer.script_consent_gate")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return ports.SkillScriptResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.SkillScriptResult{}, err
	}
	if strings.TrimSpace(req.SkillID) == "" || !req.Runtime.Valid() {
		return ports.SkillScriptResult{}, fmt.Errorf("%w: skill_id and valid runtime are required", ports.ErrInvalidInput)
	}
	cleanPath, err := loader.ValidateRelativePath(req.ScriptPath)
	if err != nil || !strings.HasPrefix(cleanPath, "scripts/") {
		return ports.SkillScriptResult{}, fmt.Errorf("%w: script_path must be under scripts/", ports.ErrInvalidInput)
	}
	if err := validateScriptRuntimeExtension(cleanPath, req.Runtime); err != nil {
		return ports.SkillScriptResult{}, err
	}

	rev := req.Revision
	if rev <= 0 {
		if g.skills == nil {
			return ports.SkillScriptResult{}, fmt.Errorf("%w: revision is required", ports.ErrInvalidInput)
		}
		sk, gerr := g.skills.Get(ctx, req.SkillID)
		if gerr != nil {
			return ports.SkillScriptResult{}, gerr
		}
		rev = sk.Revision
	}

	fileMeta, err := g.skillFiles.GetFile(ctx, req.SkillID, rev, cleanPath)
	if err != nil {
		return ports.SkillScriptResult{}, err
	}
	scriptSHA := strings.ToLower(strings.TrimSpace(fileMeta.SHA256))
	if !reHex64.MatchString(scriptSHA) {
		return ports.SkillScriptResult{}, fmt.Errorf("%w: stored script has invalid SHA-256", ports.ErrDigestMismatch)
	}

	needsConsent := req.Tainted
	if !needsConsent {
		ap, lerr := g.scriptApprovals.Lookup(ctx, req.SkillID, cleanPath, scriptSHA)
		switch {
		case lerr == nil && ap.RevokedAt == nil && strings.EqualFold(ap.ScriptSHA256, scriptSHA) && ap.Runtime == req.Runtime:
			needsConsent = false
		case lerr == nil:
			needsConsent = true
		case errors.Is(lerr, ports.ErrNotFound):
			needsConsent = true
		default:
			return ports.SkillScriptResult{}, lerr
		}
	}

	if needsConsent {
		if g.approvals == nil {
			logImportEvent(ctx, g.logger, acct, req.BotID, req.RunID, "script_unapproved", "skill_run_script")
			return ports.SkillScriptResult{}, ErrScriptNotApproved
		}
		if err := g.requestDigestPinnedConsent(ctx, acct, req, cleanPath, scriptSHA); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "script_consent_failed")
			return ports.SkillScriptResult{}, err
		}
	}

	if g.policy != nil {
		callArgs, _ := json.Marshal(map[string]any{
			"skill_id":      req.SkillID,
			"script_path":   cleanPath,
			"script_sha256": scriptSHA,
			"runtime":       req.Runtime,
		})
		dec, perr := g.policy.Decide(ctx, ports.PolicyRequest{
			AccountID: acct,
			BotID:     strings.TrimSpace(req.BotID),
			RunID:     strings.TrimSpace(req.RunID),
			Mode:      ports.PolicyModeAsk,
			Tainted:   req.Tainted,
			Call:      ports.ToolCall{Name: SkillRunScriptToolName, Arguments: callArgs},
			Kind:      ports.ActionKindExec,
			Target:    "skill:" + req.SkillID + "/" + cleanPath,
			Metadata: map[string]string{
				"skill_id":      req.SkillID,
				"script_path":   cleanPath,
				"script_sha256": scriptSHA,
				"runtime":       string(req.Runtime),
			},
		})
		if perr != nil {
			return ports.SkillScriptResult{}, perr
		}
		if dec.Outcome == ports.PolicyOutcomeDeny {
			logImportEvent(ctx, g.logger, acct, req.BotID, req.RunID, "policy_denied", "skill_run_script")
			return ports.SkillScriptResult{}, fmt.Errorf("%w: %s", ErrPolicyDenied, dec.Reason)
		}
	}

	execReq := req
	execReq.AccountID = acct
	execReq.Revision = rev
	execReq.ScriptPath = cleanPath
	res, err := g.runner.RunScript(ctx, execReq)
	if err != nil {
		logImportEvent(ctx, g.logger, acct, req.BotID, req.RunID, outcomeForErr(err), "skill_run_script")
		return ports.SkillScriptResult{}, err
	}
	logImportEvent(ctx, g.logger, acct, req.BotID, req.RunID, "ok", "skill_run_script")
	return res, nil
}

func (g *ScriptConsentGate) requestDigestPinnedConsent(
	ctx context.Context,
	acct string,
	req ports.SkillScriptRequest,
	scriptPath string,
	scriptSHA string,
) error {
	callArgs, _ := json.Marshal(map[string]any{
		"skill_id":      req.SkillID,
		"script_path":   scriptPath,
		"script_sha256": scriptSHA,
		"runtime":       req.Runtime,
	})
	reason := "skill_script_unapproved"
	if req.Tainted {
		reason = "untrusted_context_escalation"
	}
	summary := fmt.Sprintf("Approve skill script %s (%s) for skill %s pinned to sha256:%s", scriptPath, req.Runtime, req.SkillID, scriptSHA)
	ans, err := g.approvals.Await(ctx, ports.ApprovalRequest{
		AccountID: acct,
		BotID:     strings.TrimSpace(req.BotID),
		RunID:     strings.TrimSpace(req.RunID),
		Call:      ports.ToolCall{Name: SkillRunScriptToolName, Arguments: callArgs},
		Decision: ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindExec,
			Reason:  reason,
			Step:    "script_consent",
		},
		Summary: summary,
		Metadata: map[string]string{
			"skill_id":      req.SkillID,
			"script_path":   scriptPath,
			"script_sha256": scriptSHA,
			"runtime":       string(req.Runtime),
			"target":        "skill:" + req.SkillID + "/" + scriptPath,
			"tainted":       strconv.FormatBool(req.Tainted),
		},
	})
	if err != nil {
		logImportEvent(ctx, g.logger, acct, req.BotID, req.RunID, "approval_error", "skill_run_script")
		return err
	}

	approved := ans.Allowed && (ans.Kind == "" || ans.Kind.Allowed())
	if !approved {
		logImportEvent(ctx, g.logger, acct, req.BotID, req.RunID, "approval_denied", "skill_run_script")
		return ErrScriptApprovalDenied
	}
	if isUntrustedActor(ans.AnsweredBy) {
		logImportEvent(ctx, g.logger, acct, req.BotID, req.RunID, "untrusted_approver_blocked", "skill_run_script")
		return ErrUntrustedApprover
	}

	if g.cardReader != nil && strings.TrimSpace(ans.ApprovalID) != "" {
		card, gerr := g.cardReader.Get(ctx, strings.TrimSpace(ans.ApprovalID))
		if gerr != nil {
			return gerr
		}
		if card.Approval.Status != approvals.ApprovalStatusAnswered || card.Approval.Answer == nil {
			return ErrScriptNotApproved
		}
		if !ports.ApprovalAnswerKind(*card.Approval.Answer).Allowed() {
			return ErrScriptApprovalDenied
		}
		if card.Approval.AnsweredBy != nil && isUntrustedActor(*card.Approval.AnsweredBy) {
			return ErrUntrustedApprover
		}
		if !strings.Contains(card.Approval.Summary, "sha256:"+scriptSHA) || !strings.Contains(card.Approval.Summary, scriptPath) {
			return fmt.Errorf("%w: approval card digest does not match script %s", ports.ErrDigestMismatch, scriptPath)
		}
	}

	// Persist reusable digest-pinned approval on untainted allow_always /
	// allow_conversation (or default approval kind); allow_once and tainted runs
	// grant only this single execution without creating a reusable approval row.
	if !req.Tainted && ans.Kind != ports.ApprovalAllowOnce {
		if err := g.scriptApprovals.Record(ctx, ports.SkillScriptApproval{
			ID:           mcpskills.NewULID(),
			AccountID:    acct,
			SkillID:      req.SkillID,
			ScriptPath:   scriptPath,
			ScriptSHA256: scriptSHA,
			Runtime:      req.Runtime,
			ApprovedBy:   strings.TrimSpace(ans.AnsweredBy),
			ApprovedAt:   g.clock.Now().UTC(),
		}); err != nil {
			return err
		}
	}
	return nil
}

// --- Internal discovery & validation helpers ---

type candidateFolder struct {
	folderPath string // repository-relative folder path ("" for repo root)
	entries    []candidateEntry
}

type candidateEntry struct {
	relPath string
	entry   GitHubTreeEntry
}

func discoverCandidateFolders(entries []GitHubTreeEntry, subpath string) []candidateFolder {
	prefix := strings.Trim(strings.TrimSpace(subpath), "/")
	folderSet := make(map[string]struct{})
	for _, e := range entries {
		if e.Type != "blob" {
			continue
		}
		if !isWithinSubpath(e.Path, prefix) {
			continue
		}
		if e.Path == "SKILL.md" {
			folderSet[""] = struct{}{}
		} else if strings.HasSuffix(e.Path, "/SKILL.md") {
			folderSet[strings.TrimSuffix(e.Path, "/SKILL.md")] = struct{}{}
		}
	}
	if len(folderSet) == 0 {
		return nil
	}

	folders := make([]string, 0, len(folderSet))
	for f := range folderSet {
		folders = append(folders, f)
	}
	// Sort longest path first when assigning ownership so nested skill folders
	// do not leak into a parent folder.
	slices.SortFunc(folders, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})

	byFolder := make(map[string][]candidateEntry, len(folders))
	for _, e := range entries {
		if e.Type == "tree" {
			continue
		}
		if !isWithinSubpath(e.Path, prefix) {
			continue
		}
		for _, f := range folders {
			rel, ok := relativeToFolder(e.Path, f)
			if ok {
				byFolder[f] = append(byFolder[f], candidateEntry{relPath: rel, entry: e})
				break
			}
		}
	}

	// Return deterministic ascending folder order.
	slices.Sort(folders)
	out := make([]candidateFolder, 0, len(folders))
	for _, f := range folders {
		ents := byFolder[f]
		slices.SortFunc(ents, func(a, b candidateEntry) int {
			return strings.Compare(a.relPath, b.relPath)
		})
		out = append(out, candidateFolder{folderPath: f, entries: ents})
	}
	return out
}

func (g *GitHubImporter) loadCandidateSkill(
	ctx context.Context,
	owner, repo string,
	cand candidateFolder,
	scope loader.Scope,
) (*PreviewSkill, *SkippedFolder) {
	displayPath := cand.folderPath
	if displayPath == "" {
		displayPath = "."
	}

	var skippedFiles []string
	var manifestEntry *candidateEntry
	var candidateBlobs []candidateEntry

	for _, ce := range cand.entries {
		// Reject symlinks and git submodules immediately as security violations.
		if ce.entry.Mode == "120000" || ce.entry.Mode == "160000" || ce.entry.Type == "commit" {
			return nil, &SkippedFolder{
				FolderPath: displayPath,
				Reason:     fmt.Sprintf("disallowed git entry %q (mode %s): symlinks and submodules are forbidden", ce.relPath, ce.entry.Mode),
			}
		}
		if hasTraversalOrControl(ce.relPath) {
			return nil, &SkippedFolder{
				FolderPath: displayPath,
				Reason:     fmt.Sprintf("path %q escapes allowed skill folder", ce.relPath),
			}
		}
		if _, err := loader.ValidateRelativePath(ce.relPath); err != nil {
			skippedFiles = append(skippedFiles, ce.relPath)
			continue
		}
		if ce.relPath == "manifest.json" {
			cp := ce
			manifestEntry = &cp
		}
		candidateBlobs = append(candidateBlobs, ce)
	}

	// If manifest.json exists, fetch it first so any declared requirementsFile
	// under scripts/ is recognized alongside *.py and *.sh scripts.
	reqFiles := make(map[string]struct{})
	var manifestBytes []byte
	if manifestEntry != nil {
		if manifestEntry.entry.Size > MaxBundleBytes {
			return nil, &SkippedFolder{FolderPath: displayPath, Reason: "manifest.json exceeds bundle byte cap"}
		}
		b, err := g.client.GetBlob(ctx, owner, repo, manifestEntry.entry.SHA, MaxBundleBytes)
		if err != nil {
			return nil, &SkippedFolder{FolderPath: displayPath, Reason: fmt.Sprintf("failed to fetch manifest.json: %s", scrubErrorText(err.Error(), g.knownSecrets))}
		}
		manifestBytes = b
		var partial struct {
			Scripts []struct {
				RequirementsFile string `json:"requirementsFile"`
			} `json:"scripts"`
		}
		if json.Unmarshal(b, &partial) == nil {
			for _, sc := range partial.Scripts {
				if rf := strings.TrimSpace(sc.RequirementsFile); rf != "" {
					reqFiles[rf] = struct{}{}
				}
			}
		}
	}

	// Filter scripts/ entries to validated *.py, *.sh, and declared requirementsFile;
	// record unsupported files under scripts/ in skippedFiles so arbitrary binaries
	// are never imported silently.
	allowedBlobs := make([]candidateEntry, 0, len(candidateBlobs))
	for _, ce := range candidateBlobs {
		if strings.HasPrefix(ce.relPath, "scripts/") {
			ext := strings.ToLower(path.Ext(ce.relPath))
			_, isReqFile := reqFiles[ce.relPath]
			if ext != ".py" && ext != ".sh" && !isReqFile {
				skippedFiles = append(skippedFiles, ce.relPath)
				continue
			}
		}
		allowedBlobs = append(allowedBlobs, ce)
	}

	if len(allowedBlobs) > MaxBundleFiles {
		return nil, &SkippedFolder{FolderPath: displayPath, Reason: fmt.Sprintf("skill bundle exceeds %d files", MaxBundleFiles)}
	}

	var predictedBytes int64
	for _, ce := range allowedBlobs {
		if ce.entry.Size < 0 || ce.entry.Size > MaxBundleBytes-predictedBytes {
			return nil, &SkippedFolder{FolderPath: displayPath, Reason: fmt.Sprintf("skill bundle exceeds %d bytes", MaxBundleBytes)}
		}
		predictedBytes += ce.entry.Size
	}

	inputFiles := make([]loader.InputFile, 0, len(allowedBlobs))
	filePaths := make([]string, 0, len(allowedBlobs))
	var totalBytes int64

	for _, ce := range allowedBlobs {
		var data []byte
		if ce.relPath == "manifest.json" && manifestBytes != nil {
			data = manifestBytes
		} else {
			remaining := MaxBundleBytes - totalBytes
			if remaining <= 0 {
				return nil, &SkippedFolder{FolderPath: displayPath, Reason: fmt.Sprintf("skill bundle exceeds %d bytes", MaxBundleBytes)}
			}
			var berr error
			data, berr = g.client.GetBlob(ctx, owner, repo, ce.entry.SHA, remaining)
			if berr != nil {
				return nil, &SkippedFolder{FolderPath: displayPath, Reason: fmt.Sprintf("failed to fetch %s: %s", ce.relPath, scrubErrorText(berr.Error(), g.knownSecrets))}
			}
		}
		if int64(len(data)) > MaxBundleBytes-totalBytes {
			return nil, &SkippedFolder{FolderPath: displayPath, Reason: fmt.Sprintf("skill bundle exceeds %d bytes", MaxBundleBytes)}
		}
		totalBytes += int64(len(data))

		if containsSecret(string(data), g.knownSecrets) {
			return nil, &SkippedFolder{FolderPath: displayPath, Reason: "skill content contains secret material"}
		}

		mode := uint32(0o644)
		if ce.entry.Mode == "100755" {
			mode = 0o755
		}
		inputFiles = append(inputFiles, loader.InputFile{
			Path:    ce.relPath,
			Content: data,
			Mode:    mode,
		})
		filePaths = append(filePaths, ce.relPath)
	}

	loaded, err := loader.LoadFiles(folderLabelForPreview(cand.folderPath, repo), inputFiles,
		loader.WithContext(ctx),
		loader.WithSource(loader.SourceAuthored),
		loader.WithScope(scope),
		loader.WithRevision(1),
	)
	if err != nil {
		return nil, &SkippedFolder{
			FolderPath: displayPath,
			Reason:     scrubErrorText(err.Error(), g.knownSecrets),
		}
	}

	slices.Sort(filePaths)
	slices.Sort(skippedFiles)

	return &PreviewSkill{
		Name:         loaded.Name,
		Description:  loaded.Description,
		FolderPath:   displayPath,
		Digest:       loaded.Digest,
		FileCount:    len(inputFiles),
		TotalBytes:   totalBytes,
		Files:        inputFiles,
		FilePaths:    filePaths,
		Scripts:      buildPreviewScripts(loaded),
		SkippedFiles: skippedFiles,
	}, nil
}

func buildPreviewScripts(loaded *loader.Skill) []PreviewScript {
	if loaded == nil || len(loaded.Scripts) == 0 {
		return nil
	}
	var out []PreviewScript
	for _, bf := range loaded.Scripts {
		spec, declared := loaded.ScriptSpecByPath(bf.Path)
		var rt ports.SkillScriptRuntime
		if declared {
			rt = ports.SkillScriptRuntime(spec.Runtime)
		} else {
			switch strings.ToLower(path.Ext(bf.Path)) {
			case ".py":
				rt = ports.SkillScriptRuntimePython3
			case ".sh":
				rt = ports.SkillScriptRuntimeBash
			default:
				// Non-executable helper (e.g. requirements.txt) is stored in bundle files
				// but is not an executable script entry.
				continue
			}
		}
		ps := PreviewScript{
			Path:     bf.Path,
			Runtime:  rt,
			SHA256:   bf.SHA256,
			Size:     bf.Size,
			Approved: false,
		}
		if declared {
			ps.Description = spec.Description
			if len(spec.ActionKinds) > 0 {
				ps.ActionKinds = make([]ports.ActionKind, len(spec.ActionKinds))
				for idx, ak := range spec.ActionKinds {
					ps.ActionKinds[idx] = ports.ActionKind(ak)
				}
			}
			ps.Secrets = slices.Clone(spec.Secrets)
			ps.RequirementsFile = spec.RequirementsFile
		}
		out = append(out, ps)
	}
	slices.SortFunc(out, func(a, b PreviewScript) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out
}

func selectPreviewSkills(available []PreviewSkill, selected []string) ([]PreviewSkill, error) {
	if len(selected) == 0 {
		return slices.Clone(available), nil
	}
	byName := make(map[string]PreviewSkill, len(available))
	byFolder := make(map[string]PreviewSkill, len(available))
	for _, s := range available {
		byName[s.Name] = s
		byFolder[s.FolderPath] = s
	}
	seen := make(map[string]struct{}, len(selected))
	var out []PreviewSkill
	for _, raw := range selected {
		key := strings.TrimSpace(raw)
		if key == "" {
			continue
		}
		s, ok := byName[key]
		if !ok {
			s, ok = byFolder[strings.Trim(key, "/")]
		}
		if !ok {
			return nil, fmt.Errorf("%w: selected skill %q not found in preview", ports.ErrNotFound, key)
		}
		if _, dup := seen[s.FolderPath+"\x00"+s.Name]; dup {
			continue
		}
		seen[s.FolderPath+"\x00"+s.Name] = struct{}{}
		out = append(out, s)
	}
	return out, nil
}

func (g *GitHubImporter) lookupAddIdem(acct, key, reqHash string) (AddResult, bool, bool) {
	g.idemMu.Lock()
	defer g.idemMu.Unlock()
	rec, ok := g.idemCache[addIdemKey{accountID: acct, key: key}]
	if !ok {
		return AddResult{}, false, false
	}
	if rec.reqHash != reqHash {
		return AddResult{}, false, true
	}
	return rec.result, true, false
}

func (g *GitHubImporter) storeAddIdem(acct, key, reqHash string, res AddResult) {
	g.idemMu.Lock()
	defer g.idemMu.Unlock()
	k := addIdemKey{accountID: acct, key: key}
	if _, exists := g.idemCache[k]; !exists {
		if len(g.idemOrder) >= maxIdemEntries {
			evict := g.idemOrder[0]
			g.idemOrder = g.idemOrder[1:]
			delete(g.idemCache, evict)
		}
		g.idemOrder = append(g.idemOrder, k)
	}
	g.idemCache[k] = addIdemEntry{reqHash: reqHash, result: *cloneAddResult(&res)}
}

func hashAddRequest(owner, repo, commitSHA, botID string, scope loader.Scope, skills []PreviewSkill) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "gh-add\x00%s\x00%s\x00%s\x00%s\x00%s\n", owner, repo, commitSHA, botID, scope)
	for _, s := range skills {
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\n", s.FolderPath, s.Name, s.Digest)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func cloneAddResult(r *AddResult) *AddResult {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Skipped = slices.Clone(r.Skipped)
	cp.Skills = make([]ImportedSkill, len(r.Skills))
	for i, sk := range r.Skills {
		sk.Scripts = slices.Clone(sk.Scripts)
		for j := range sk.Scripts {
			sk.Scripts[j].ActionKinds = slices.Clone(sk.Scripts[j].ActionKinds)
			sk.Scripts[j].Secrets = slices.Clone(sk.Scripts[j].Secrets)
		}
		cp.Skills[i] = sk
	}
	return &cp
}

func (g *GitHubImporter) logEvent(ctx context.Context, accountID, botID, runID, outcome, op, commitSHA string, skillsCount, skippedCount int) {
	logImportEvent(ctx, g.logger, accountID, botID, runID, outcome, op,
		slog.String("commit_sha", strings.TrimSpace(commitSHA)),
		slog.Int("skills_count", skillsCount),
		slog.Int("skipped_count", skippedCount),
	)
}

// --- Shared package helpers ---

func resolveTelemetry(tp *telemetry.Providers, logger *slog.Logger, tracer trace.Tracer) (*slog.Logger, trace.Tracer) {
	if tp != nil {
		if logger == nil && tp.Logger != nil {
			logger = tp.Logger
		}
		if tracer == nil && tp.TracerProvider != nil {
			tracer = tp.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer(telemetry.InstrumentationName)
	}
	return logger, tracer
}

func logImportEvent(ctx context.Context, logger *slog.Logger, accountID, botID, runID, outcome, op string, extra ...slog.Attr) {
	if logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	attrs := make([]any, 0, 5+len(extra))
	attrs = append(attrs,
		slog.String("account_id", strings.TrimSpace(accountID)),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", strings.TrimSpace(runID)),
		slog.String("outcome", strings.TrimSpace(outcome)),
		slog.String("op", strings.TrimSpace(op)),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	logger.InfoContext(ctx, LogEvent, attrs...)
}

func isAllowedGitHubHost(host string, allowedHosts []string) bool {
	if host == "github.com" || host == "www.github.com" {
		return true
	}
	for _, h := range allowedHosts {
		candidate := strings.ToLower(strings.TrimSpace(h))
		if candidate == "" {
			continue
		}
		if candidate == host {
			return true
		}
		if parsedHost, _, err := netSplitHostPortSafe(candidate); err == nil && parsedHost == host {
			return true
		}
	}
	return false
}

func netSplitHostPortSafe(raw string) (string, string, error) {
	u, err := url.Parse("https://" + raw)
	if err != nil {
		return "", "", err
	}
	return strings.ToLower(u.Hostname()), u.Port(), nil
}

func isValidGitHubRepo(repo string) bool {
	if repo == "" || repo == "." || repo == ".." || strings.Contains(repo, "..") {
		return false
	}
	return reGitHubRepo.MatchString(repo)
}

func validateRefSegment(ref string) error {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || len(trimmed) > 256 {
		return fmt.Errorf("%w: invalid git ref", ErrInvalidGitHubURL)
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return fmt.Errorf("%w: git ref cannot start or end with slash", ErrInvalidGitHubURL)
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, " \t\r\n\\~^:?*[") {
		return fmt.Errorf("%w: illegal characters in git ref", ErrInvalidGitHubURL)
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: illegal segment in git ref", ErrInvalidGitHubURL)
		}
	}
	return nil
}

func escapeRefPath(ref string) string {
	segs := strings.Split(strings.TrimSpace(ref), "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

func validateSubpath(sub string) (string, error) {
	trimmed := strings.Trim(strings.TrimSpace(sub), "/")
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsRune(trimmed, '\\') || strings.HasPrefix(sub, "/") {
		return "", fmt.Errorf("%w: subpath must be a relative POSIX path", ErrInvalidGitHubURL)
	}
	for _, r := range trimmed {
		if r == 0 || unicode.IsControl(r) {
			return "", fmt.Errorf("%w: subpath contains control characters", ErrInvalidGitHubURL)
		}
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: illegal segment in subpath", ErrInvalidGitHubURL)
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned != trimmed {
		return "", fmt.Errorf("%w: non-canonical subpath", ErrInvalidGitHubURL)
	}
	return cleaned, nil
}

func buildCanonicalGitHubURL(host string, t GitHubTarget) string {
	base := fmt.Sprintf("https://%s/%s/%s", host, t.Owner, t.Repo)
	if t.Ref == "" {
		return base
	}
	if t.Subpath == "" {
		return fmt.Sprintf("%s/tree/%s", base, t.Ref)
	}
	return fmt.Sprintf("%s/tree/%s/%s", base, t.Ref, t.Subpath)
}

func isWithinSubpath(entryPath, prefix string) bool {
	if prefix == "" {
		return true
	}
	return entryPath == prefix || strings.HasPrefix(entryPath, prefix+"/")
}

func relativeToFolder(entryPath, folder string) (string, bool) {
	if folder == "" {
		return entryPath, true
	}
	if !strings.HasPrefix(entryPath, folder+"/") {
		return "", false
	}
	return strings.TrimPrefix(entryPath, folder+"/"), true
}

func hasTraversalOrControl(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.ContainsRune(p, '\\') {
		return true
	}
	for _, r := range p {
		if r == 0 || unicode.IsControl(r) {
			return true
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func folderLabelForPreview(folderPath, fallback string) string {
	clean := strings.Trim(strings.TrimSpace(folderPath), "/")
	if clean == "" || clean == "." {
		if strings.TrimSpace(fallback) != "" {
			return strings.TrimSpace(fallback)
		}
		return "imported-skill"
	}
	return path.Base(clean)
}

func validateScriptRuntimeExtension(scriptPath string, rt ports.SkillScriptRuntime) error {
	ext := strings.ToLower(path.Ext(scriptPath))
	switch rt {
	case ports.SkillScriptRuntimePython3:
		if ext != ".py" {
			return fmt.Errorf("%w: python3 script %q must end in .py", ports.ErrInvalidInput, scriptPath)
		}
	case ports.SkillScriptRuntimeBash:
		if ext != ".sh" {
			return fmt.Errorf("%w: bash script %q must end in .sh", ports.ErrInvalidInput, scriptPath)
		}
	default:
		return fmt.Errorf("%w: unsupported runtime %q", ports.ErrInvalidInput, rt)
	}
	return nil
}

func isUntrustedActor(actor string) bool {
	trimmed := strings.TrimSpace(actor)
	if trimmed == "" {
		return true
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{
		"bot:",
		"agent:",
		"mcp:",
		"page:",
		"email:",
		"mail:",
		"routine:",
		"webhook:",
		"file:",
		"system:",
		"autolearn:",
		"model:",
		"assistant:",
		"untrusted:",
		"plugin:",
		"script:",
		"tool:",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	switch lower {
	case "bot", "agent", "mcp", "page", "email", "routine", "webhook", "file", "system", "autolearn", "model", "assistant", "untrusted", "unknown":
		return true
	}
	return false
}

func containsSecret(text string, knownSecrets []string) bool {
	if text == "" {
		return false
	}
	if telemetry.ScrubString(text, false) != text {
		return true
	}
	if reHeaderSecret.MatchString(text) {
		return true
	}
	for _, sec := range knownSecrets {
		if sec == "" {
			continue
		}
		for _, v := range secretVariants(sec) {
			if v != "" && strings.Contains(text, v) {
				return true
			}
		}
	}
	return false
}

func scrubForModel(text string, knownSecrets []string) string {
	if text == "" {
		return ""
	}
	out := telemetry.ScrubString(text, false)
	out = reHeaderSecret.ReplaceAllString(out, `$1$2`+telemetry.RedactedPlaceholder)
	for _, sec := range knownSecrets {
		if sec == "" {
			continue
		}
		for _, v := range secretVariants(sec) {
			if v != "" {
				out = strings.ReplaceAll(out, v, telemetry.RedactedPlaceholder)
			}
		}
	}
	return out
}

func scrubErrorText(text string, knownSecrets []string) string {
	return scrubForModel(text, knownSecrets)
}

func secretVariants(secret string) []string {
	return []string{
		secret,
		url.QueryEscape(secret),
		url.PathEscape(secret),
		base64.StdEncoding.EncodeToString([]byte(secret)),
		base64.RawStdEncoding.EncodeToString([]byte(secret)),
		base64.URLEncoding.EncodeToString([]byte(secret)),
		base64.RawURLEncoding.EncodeToString([]byte(secret)),
	}
}

func cloneInputFiles(in []loader.InputFile) []loader.InputFile {
	out := make([]loader.InputFile, len(in))
	for i, f := range in {
		out[i] = loader.InputFile{
			Path:    f.Path,
			Content: slices.Clone(f.Content),
			Mode:    f.Mode,
		}
	}
	return out
}

func boolPtr(v bool) *bool { return &v }

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func checkCtx(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func outcomeForErr(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrInvalidGitHubURL):
		return "invalid_url"
	case errors.Is(err, ErrUnpinnedCommit):
		return "unpinned_commit"
	case errors.Is(err, ErrCommitMismatch):
		return "commit_mismatch"
	case errors.Is(err, ErrTreeTruncated):
		return "tree_truncated"
	case errors.Is(err, ErrSecretInSkill):
		return "secret_rejected"
	case errors.Is(err, ErrUntrustedApprover):
		return "untrusted_approver_blocked"
	case errors.Is(err, ErrScriptNotApproved):
		return "script_unapproved"
	case errors.Is(err, ErrScriptApprovalDenied):
		return "approval_denied"
	case errors.Is(err, ErrPolicyDenied):
		return "policy_denied"
	case errors.Is(err, ports.ErrNotFound):
		return "not_found"
	case errors.Is(err, ports.ErrConflict):
		return "conflict"
	case errors.Is(err, ports.ErrInvalidInput):
		return "invalid_input"
	default:
		return "error"
	}
}

// Keep cards package referenced for callers passing *cards.Service.
var _ skillstore.ApprovalCardReader = (*cards.Service)(nil)
