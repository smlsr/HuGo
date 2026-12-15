// Package api implements the YAML-driven API contract verification runner
// executing cases in tests/plan/cases/api/*.yaml against the ingress
// (docs/spec/VERIFICATION.md).
package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	apigen "github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idp"
	hugodev "github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/tests/harness/report"
	"go.yaml.in/yaml/v4"
)

const (
	// DefaultBaseURL is the canonical local ingress URL.
	DefaultBaseURL = "https://hugo.localtest.me"
	// DefaultTimeout is the per-request HTTP timeout.
	DefaultTimeout = 15 * time.Second

	maxResponseBodyBytes = 4 << 20
)

// TokenMintFunc produces a Bearer token for a persona email and account slug.
type TokenMintFunc func(email, account string) (string, error)

// Shard represents a 1-indexed shard selector (Current of Total).
type Shard struct {
	Current int
	Total   int
}

// ParseShard parses a shard string in "<current>/<total>" format (e.g. "1/4").
// An empty string returns a zero Shard and nil error.
func ParseShard(raw string) (Shard, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Shard{}, nil
	}
	left, right, ok := strings.Cut(trimmed, "/")
	if !ok {
		return Shard{}, fmt.Errorf("invalid shard %q: expected <current>/<total>", trimmed)
	}
	cur, err := strconv.Atoi(strings.TrimSpace(left))
	if err != nil {
		return Shard{}, fmt.Errorf("invalid shard %q: %w", trimmed, err)
	}
	tot, err := strconv.Atoi(strings.TrimSpace(right))
	if err != nil {
		return Shard{}, fmt.Errorf("invalid shard %q: %w", trimmed, err)
	}
	if cur < 1 || tot < 1 || cur > tot {
		return Shard{}, fmt.Errorf("invalid shard %q: current must be between 1 and total", trimmed)
	}
	return Shard{Current: cur, Total: tot}, nil
}

// CaseSpec is the YAML input schema accepted from tests/plan/cases/api/*.yaml.
// It supports both catalog matrix entries (operationId + allow/deny/cross_tenant,
// as in tests/plan/cases/api/operations.yaml) and explicit per-case entries
// (method, path, persona, expected_status/expected_statuses, expected_json).
type CaseSpec struct {
	ID               string            `yaml:"id"`
	Name             string            `yaml:"name"`
	OperationID      string            `yaml:"operationId"`
	Area             string            `yaml:"area"`
	Tags             []string          `yaml:"tags"`
	Method           string            `yaml:"method"`
	Path             string            `yaml:"path"`
	Persona          string            `yaml:"persona"`
	Account          string            `yaml:"account"`
	Allow            []string          `yaml:"allow"`
	Deny             []string          `yaml:"deny"`
	CrossTenant      string            `yaml:"cross_tenant"`
	Headers          map[string]string `yaml:"headers"`
	Query            map[string]string `yaml:"query"`
	PathParams       map[string]string `yaml:"path_params"`
	Body             any               `yaml:"body"`
	ExpectedStatus   int               `yaml:"expected_status"`
	ExpectedStatuses []int             `yaml:"expected_statuses"`
	ExpectedJSON     map[string]any    `yaml:"expected_json"`
	ValidateSchema   *bool             `yaml:"validate_schema"`
	Skip             bool              `yaml:"skip"`
	SkipReason       string            `yaml:"skip_reason"`
	AllowPlanned     bool              `yaml:"allow_planned"`
	SourceFile       string            `yaml:"-"`
}

// ExpandedCase is a single concrete HTTP invocation derived from a CaseSpec.
type ExpandedCase struct {
	ID               string
	Name             string
	OperationID      string
	Area             string
	Tags             []string
	Method           string
	PathTemplate     string
	Persona          string
	Account          string
	Headers          map[string]string
	Query            map[string]string
	PathParams       map[string]string
	Body             any
	ExpectedStatuses []int
	Expected2xx      bool
	ExpectedJSON     map[string]any
	ValidateSchema   bool
	Skip             bool
	SkipReason       string
	AllowPlanned     bool
	SourceFile       string
}

// CaseResult captures the execution outcome of one ExpandedCase.
type CaseResult struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	OperationID      string   `json:"operation_id,omitempty"`
	Area             string   `json:"area,omitempty"`
	Persona          string   `json:"persona,omitempty"`
	Method           string   `json:"method"`
	URL              string   `json:"url"`
	Status           string   `json:"status"`
	ExpectedStatuses []int    `json:"expected_statuses,omitempty"`
	ActualStatus     int      `json:"actual_status,omitempty"`
	DurationMS       int64    `json:"duration_ms"`
	Error            string   `json:"error,omitempty"`
	SchemaErrors     []string `json:"schema_errors,omitempty"`
}

// RunResult holds all case outcomes for an API contract runner execution.
type RunResult struct {
	Passed         bool         `json:"passed"`
	Total          int          `json:"total"`
	UnshardedTotal int          `json:"unsharded_total"`
	PassCnt        int          `json:"passed_count"`
	FailCnt        int          `json:"failed_count"`
	SkipCnt        int          `json:"skipped_count"`
	Cases          []CaseResult `json:"cases"`
}

// ToReportCases converts API case results into the unified report format.
func (r RunResult) ToReportCases() []report.CaseResult {
	out := make([]report.CaseResult, 0, len(r.Cases))
	for _, c := range r.Cases {
		st := report.StatusFail
		switch c.Status {
		case string(report.StatusPass):
			st = report.StatusPass
		case string(report.StatusSkip):
			st = report.StatusSkip
		}
		errText := c.Error
		if len(c.SchemaErrors) > 0 {
			joined := strings.Join(c.SchemaErrors, "; ")
			if errText != "" {
				errText += "; " + joined
			} else {
				errText = joined
			}
		}
		area := c.Area
		if area == "" {
			area = report.SourceAPI
		}
		out = append(out, report.CaseResult{
			ID:         c.ID,
			Name:       c.Name,
			Source:     report.SourceAPI,
			Area:       area,
			Project:    report.SourceAPI,
			Persona:    c.Persona,
			Method:     c.Method,
			URL:        c.URL,
			Status:     st,
			DurationMS: c.DurationMS,
			Error:      report.SanitizeError(errText),
		})
	}
	return out
}

// RunnerOptions configures the API contract runner.
type RunnerOptions struct {
	BaseURL            string
	Env                string
	CasesDir           string
	UsersFile          string
	WorkDir            string
	Area               string
	Shard              string
	AllowPlanned       bool
	InsecureSkipVerify *bool
	Timeout            time.Duration
	HTTPClient         *http.Client
	OpenAPISpec        *openapi3.T
	TokenMintFunc      TokenMintFunc
	DefaultPathParams  map[string]string
}

type casesEnvelope struct {
	Cases []CaseSpec `yaml:"cases"`
}

var (
	defaultSpecOnce sync.Once
	defaultSpec     *openapi3.T
	defaultSpecErr  error

	pathParamPattern = regexp.MustCompile(`\{([^}]+)\}`)

	// builtinPathParams covers every path parameter declared in api/openapi/paths/*.yaml
	// and tests/plan/cases/api/operations.yaml so catalog cases never emit unresolved placeholders.
	builtinPathParams = map[string]string{
		"accountId":      "acme",
		"adminId":        "plat-admin-2",
		"approvalId":     "appr-seed-1",
		"backendId":      "backend-seed-1",
		"botId":          "atlas",
		"channelId":      "ops",
		"computerId":     "comp-seed-1",
		"conversationId": "conv-seed-1",
		"credentialId":   "01J00000000000000000000031",
		"deviceId":       "dev-seed-1",
		"endpointId":     "endpoint-seed-1",
		"entryId":        "01J000000000000000000KN001",
		"fireId":         "fire-seed-1",
		"handoffId":      "01J00000000000000000000401",
		"id":             "seed-1",
		"integrationId":  "01JTEAMPERM00000000INT0001",
		"inviteId":       "01J0000000000000000000IV01",
		"keyId":          "key-seed-1",
		"modelId":        "01J0000000000000000PBM0001",
		"name":           "notes.md",
		"notificationId": "01J00000000000000000000501",
		"overrideId":     "01J0SEED000000000000AMP002",
		"pid":            "1",
		"planId":         "pro",
		"platform":       "web",
		"profileId":      "01J0SEED000000000000MP0001",
		"providerId":     "fake",
		"publisherId":    "acme",
		"requestId":      "signin-seed-1",
		"routineId":      "morning-brief",
		"runId":          "run-seed-1",
		"secretId":       "platform-secret-1",
		"selectionId":    "01J0SEED000000000000SEL001",
		"serverId":       "fixture",
		"sessionId":      "teach-seed-1",
		"sha":            "0000000000000000000000000000000000000001",
		"skillId":        "skill-seed-1",
		"templateId":     "home-morning",
		"tokenClass":     "companion_daemon",
		"tokenId":        "token-seed-1",
		"tool":           "echo",
		"userId":         "user-seed-1",
		"version":        "1.0.0",
		// Convenience defaults for custom explicit cases.
		"blobId":    "blob-seed-1",
		"memberId":  "member-seed-1",
		"pluginId":  "acme-crm",
		"namespace": "acme",
		"slug":      "acme-crm",
		"revision":  "1",
		"path":      "notes.md",
		"token":     "webhook-seed-token",
		// CR-018 planned operations.
		"attachmentId": "01J0000000000000000000AF01",
		"boardId":      "01J0000000000000000000BD01",
		"dmId":         "01J0000000000000000000DM01",
		"eventId":      "01J0000000000000000000CE01",
		"grantId":      "01J0000000000000000000PG01",
		"key":          "report.last_sent_at",
		"memberKind":   "bot",
		"postId":       "01J0000000000000000000PS01",
		"slotId":       "turn.clock",
		"topicId":      "01J0000000000000000000TP01",
		"transferId":   "01J0000000000000000000TX01",
	}
)

func loadDefaultOpenAPISpec() (*openapi3.T, error) {
	defaultSpecOnce.Do(func() {
		defaultSpec, defaultSpecErr = apigen.GetSpec()
	})
	return defaultSpec, defaultSpecErr
}

// LoadCases reads every *.yaml / *.yml file under casesDir in deterministic lexical order.
func LoadCases(casesDir string) ([]CaseSpec, error) {
	info, err := os.Stat(casesDir)
	if err != nil {
		return nil, fmt.Errorf("stat api cases dir %q: %w", casesDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("api cases path %q is not a directory", casesDir)
	}

	var files []string
	err = filepath.WalkDir(casesDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext == ".yaml" || ext == ".yml" {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk api cases dir %q: %w", casesDir, err)
	}
	sort.Strings(files)

	var all []CaseSpec
	for _, f := range files {
		fileCases, err := LoadCasesFile(f)
		if err != nil {
			return nil, err
		}
		all = append(all, fileCases...)
	}
	return all, nil
}

// LoadCasesFile parses a single YAML case file (supporting YAML anchors/aliases).
func LoadCasesFile(path string) ([]CaseSpec, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read api case file %q: %w", path, err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse api case file %q: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}

	var specs []CaseSpec
	switch doc.Content[0].Kind {
	case yaml.SequenceNode:
		if err := doc.Decode(&specs); err != nil {
			return nil, fmt.Errorf("parse api case list %q: %w", path, err)
		}
	case yaml.MappingNode:
		var env casesEnvelope
		if err := doc.Decode(&env); err != nil {
			return nil, fmt.Errorf("parse api case file %q: %w", path, err)
		}
		specs = env.Cases
	default:
		return nil, fmt.Errorf("parse api case file %q: expected YAML mapping or sequence", path)
	}

	for i := range specs {
		specs[i].SourceFile = path
		specs[i].Method = strings.ToUpper(strings.TrimSpace(specs[i].Method))
		specs[i].Path = strings.TrimSpace(specs[i].Path)
		if specs[i].Method == "" {
			return nil, fmt.Errorf("%s case %d: method is required", path, i)
		}
		if specs[i].Path == "" {
			return nil, fmt.Errorf("%s case %d: path is required", path, i)
		}
	}
	return specs, nil
}

type personaDirectory struct {
	byRole     map[string]idp.User
	byEmail    map[string]idp.User
	crossOwner idp.User
}

func loadPersonaDirectory(usersFile string) (*personaDirectory, error) {
	pd := &personaDirectory{
		byRole:  make(map[string]idp.User),
		byEmail: make(map[string]idp.User),
		crossOwner: idp.User{
			Email:   "owner@globex.test",
			Account: "globex",
			Groups:  []string{"hugo-owners"},
		},
	}
	if strings.TrimSpace(usersFile) == "" {
		return pd, nil
	}
	dir, err := idp.LoadUsersFile(usersFile)
	if err != nil {
		return nil, fmt.Errorf("load personas from %q: %w", usersFile, err)
	}
	for _, u := range dir.Users {
		email := strings.ToLower(strings.TrimSpace(u.Email))
		pd.byEmail[email] = u
		if !u.EmailVerified || len(u.Groups) == 0 || len(u.Accounts) > 1 {
			continue
		}
		role := groupToRole(u.Groups[0])
		if role == "" {
			continue
		}
		if u.Account == "acme" || (role == "operator" && u.Account == "platform") {
			if _, exists := pd.byRole[role]; !exists {
				pd.byRole[role] = u
			}
		}
		if u.Account == "globex" && role == "owner" {
			pd.crossOwner = u
		}
	}
	return pd, nil
}

func groupToRole(group string) string {
	switch strings.TrimSpace(group) {
	case "hugo-owners":
		return "owner"
	case "hugo-admins":
		return "admin"
	case "hugo-members":
		return "member"
	case "hugo-viewers":
		return "viewer"
	case "hugo-approvers":
		return "approver"
	case "hugo-operators":
		return "operator"
	default:
		return ""
	}
}

func (pd *personaDirectory) resolve(personaOrRole, accountOverride string) (email, account string) {
	trimmed := strings.TrimSpace(personaOrRole)
	lower := strings.ToLower(trimmed)
	if lower == "" || lower == "anonymous" || lower == "anon" || lower == "none" {
		return "", ""
	}
	if strings.Contains(lower, "@") {
		acct := strings.TrimSpace(accountOverride)
		if acct == "" {
			if u, ok := pd.byEmail[lower]; ok && u.Account != "" {
				acct = u.Account
			} else {
				acct = hugodev.DefaultAccount
			}
		}
		return lower, acct
	}
	if u, ok := pd.byRole[lower]; ok {
		acct := strings.TrimSpace(accountOverride)
		if acct == "" {
			acct = u.Account
		}
		return strings.ToLower(u.Email), acct
	}
	// Fallback deterministic mapping if usersFile was omitted in unit tests.
	switch lower {
	case "owner", "admin", "member", "viewer", "approver":
		acct := strings.TrimSpace(accountOverride)
		if acct == "" {
			acct = hugodev.DefaultAccount
		}
		return lower + "@" + acct + ".test", acct
	case "operator":
		return "operator@hugo.test", "platform"
	default:
		acct := strings.TrimSpace(accountOverride)
		if acct == "" {
			acct = hugodev.DefaultAccount
		}
		return lower, acct
	}
}

// ExpandCases converts parsed CaseSpecs into concrete ExpandedCases, applying
// area and shard filters cleanly.
func ExpandCases(specs []CaseSpec, usersFile, areaFilter, shardSpec string) ([]ExpandedCase, error) {
	cases, _, err := ExpandCasesWithTotal(specs, usersFile, areaFilter, shardSpec)
	return cases, err
}

// ExpandCasesWithTotal converts parsed CaseSpecs into concrete ExpandedCases
// and also returns the total count of cases matching areaFilter prior to sharding.
func ExpandCasesWithTotal(specs []CaseSpec, usersFile, areaFilter, shardSpec string) ([]ExpandedCase, int, error) {
	openAPISpec, _ := loadDefaultOpenAPISpec()
	return ExpandCasesWithSpec(specs, openAPISpec, usersFile, areaFilter, shardSpec)
}

// ExpandCasesWithSpec converts parsed CaseSpecs into concrete ExpandedCases,
// enriching each case with matching OpenAPI operation tags from openAPISpec
// (falling back to the embedded OpenAPI spec when openAPISpec is nil) before
// applying areaFilter and shardSpec.
func ExpandCasesWithSpec(specs []CaseSpec, openAPISpec *openapi3.T, usersFile, areaFilter, shardSpec string) ([]ExpandedCase, int, error) {
	pd, err := loadPersonaDirectory(usersFile)
	if err != nil {
		return nil, 0, err
	}
	shard, err := ParseShard(shardSpec)
	if err != nil {
		return nil, 0, err
	}
	if openAPISpec == nil {
		openAPISpec, _ = loadDefaultOpenAPISpec()
	}

	var expanded []ExpandedCase
	for idx, spec := range specs {
		baseID := strings.TrimSpace(spec.ID)
		if baseID == "" {
			baseID = strings.TrimSpace(spec.OperationID)
		}
		if baseID == "" {
			baseID = fmt.Sprintf("case-%d-%s-%s", idx+1, strings.ToLower(spec.Method), sanitizeID(spec.Path))
		}
		baseName := strings.TrimSpace(spec.Name)
		if baseName == "" {
			if spec.OperationID != "" {
				baseName = fmt.Sprintf("%s (%s %s)", spec.OperationID, spec.Method, spec.Path)
			} else {
				baseName = fmt.Sprintf("%s %s", spec.Method, spec.Path)
			}
		}

		validateSchema := true
		if spec.ValidateSchema != nil {
			validateSchema = *spec.ValidateSchema
		}

		var opTags []string
		if op := findOpenAPIOperation(openAPISpec, spec.OperationID, spec.Method, spec.Path); op != nil {
			opTags = op.Tags
		}
		mergedTags := mergeUniqueTags(spec.Tags, opTags)

		area := strings.TrimSpace(spec.Area)
		if area == "" {
			if len(opTags) > 0 && strings.TrimSpace(opTags[0]) != "" {
				area = strings.ToLower(strings.TrimSpace(opTags[0]))
			} else {
				area = deriveAreaFromPath(spec.Path)
			}
		}

		isMatrix := len(spec.Allow) > 0 || len(spec.Deny) > 0 || (spec.CrossTenant != "" && !strings.EqualFold(strings.TrimSpace(spec.CrossTenant), "n/a"))
		if isMatrix {
			for _, role := range spec.Allow {
				email, acct := pd.resolve(role, spec.Account)
				label := strings.TrimSpace(role)
				if label == "" {
					label = "anonymous"
				}
				c := ExpandedCase{
					ID:               fmt.Sprintf("%s:allow:%s", baseID, sanitizeID(label)),
					Name:             fmt.Sprintf("%s [allow %s]", baseName, label),
					OperationID:      spec.OperationID,
					Area:             area,
					Tags:             mergedTags,
					Method:           spec.Method,
					PathTemplate:     spec.Path,
					Persona:          email,
					Account:          acct,
					Headers:          cloneStringMap(spec.Headers),
					Query:            cloneStringMap(spec.Query),
					PathParams:       cloneStringMap(spec.PathParams),
					Body:             spec.Body,
					ExpectedStatuses: explicitStatuses(spec.ExpectedStatus, spec.ExpectedStatuses),
					Expected2xx:      len(explicitStatuses(spec.ExpectedStatus, spec.ExpectedStatuses)) == 0,
					ExpectedJSON:     spec.ExpectedJSON,
					ValidateSchema:   validateSchema,
					Skip:             spec.Skip,
					SkipReason:       spec.SkipReason,
					AllowPlanned:     spec.AllowPlanned,
					SourceFile:       spec.SourceFile,
				}
				expanded = append(expanded, c)
			}

			for _, role := range spec.Deny {
				email, acct := pd.resolve(role, spec.Account)
				label := strings.TrimSpace(role)
				wantStatus := http.StatusForbidden
				if email == "" {
					wantStatus = http.StatusUnauthorized
				}
				c := ExpandedCase{
					ID:               fmt.Sprintf("%s:deny:%s", baseID, sanitizeID(label)),
					Name:             fmt.Sprintf("%s [deny %s]", baseName, label),
					OperationID:      spec.OperationID,
					Area:             area,
					Tags:             mergedTags,
					Method:           spec.Method,
					PathTemplate:     spec.Path,
					Persona:          email,
					Account:          acct,
					Headers:          cloneStringMap(spec.Headers),
					Query:            cloneStringMap(spec.Query),
					PathParams:       cloneStringMap(spec.PathParams),
					Body:             spec.Body,
					ExpectedStatuses: []int{wantStatus},
					ValidateSchema:   validateSchema,
					Skip:             spec.Skip,
					SkipReason:       spec.SkipReason,
					AllowPlanned:     spec.AllowPlanned,
					SourceFile:       spec.SourceFile,
				}
				expanded = append(expanded, c)
			}

			if ct := strings.TrimSpace(spec.CrossTenant); ct != "" && !strings.EqualFold(ct, "n/a") {
				wantStatus, err := strconv.Atoi(ct)
				if err != nil {
					return nil, 0, fmt.Errorf("%s (%s): invalid cross_tenant status %q: %w", spec.SourceFile, baseID, ct, err)
				}
				crossEmail := strings.ToLower(strings.TrimSpace(pd.crossOwner.Email))
				crossAcct := strings.TrimSpace(pd.crossOwner.Account)
				if crossAcct == "" {
					crossAcct = "globex"
				}
				c := ExpandedCase{
					ID:               fmt.Sprintf("%s:cross-tenant:%s", baseID, sanitizeID(crossEmail)),
					Name:             fmt.Sprintf("%s [cross-tenant %s -> %d]", baseName, crossEmail, wantStatus),
					OperationID:      spec.OperationID,
					Area:             area,
					Tags:             mergedTags,
					Method:           spec.Method,
					PathTemplate:     spec.Path,
					Persona:          crossEmail,
					Account:          crossAcct,
					Headers:          cloneStringMap(spec.Headers),
					Query:            cloneStringMap(spec.Query),
					PathParams:       cloneStringMap(spec.PathParams),
					Body:             spec.Body,
					ExpectedStatuses: []int{wantStatus},
					ValidateSchema:   validateSchema,
					Skip:             spec.Skip,
					SkipReason:       spec.SkipReason,
					AllowPlanned:     spec.AllowPlanned,
					SourceFile:       spec.SourceFile,
				}
				expanded = append(expanded, c)
			}
			continue
		}

		// Explicit single-case entry.
		email, acct := pd.resolve(spec.Persona, spec.Account)
		statuses := explicitStatuses(spec.ExpectedStatus, spec.ExpectedStatuses)
		expected2xx := false
		if len(statuses) == 0 {
			statuses = []int{http.StatusOK}
		}
		expanded = append(expanded, ExpandedCase{
			ID:               baseID,
			Name:             baseName,
			OperationID:      spec.OperationID,
			Area:             area,
			Tags:             mergedTags,
			Method:           spec.Method,
			PathTemplate:     spec.Path,
			Persona:          email,
			Account:          acct,
			Headers:          cloneStringMap(spec.Headers),
			Query:            cloneStringMap(spec.Query),
			PathParams:       cloneStringMap(spec.PathParams),
			Body:             spec.Body,
			ExpectedStatuses: statuses,
			Expected2xx:      expected2xx,
			ExpectedJSON:     spec.ExpectedJSON,
			ValidateSchema:   validateSchema,
			Skip:             spec.Skip,
			SkipReason:       spec.SkipReason,
			AllowPlanned:     spec.AllowPlanned,
			SourceFile:       spec.SourceFile,
		})
	}

	filtered := filterByArea(expanded, areaFilter)
	unshardedTotal := len(filtered)
	if shard.Total > 0 {
		var sharded []ExpandedCase
		for i, c := range filtered {
			if (i % shard.Total) == (shard.Current - 1) {
				sharded = append(sharded, c)
			}
		}
		return sharded, unshardedTotal, nil
	}
	return filtered, unshardedTotal, nil
}

func mergeUniqueTags(lists ...[]string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, list := range lists {
		for _, raw := range list {
			t := strings.TrimSpace(raw)
			if t == "" {
				continue
			}
			key := strings.ToLower(t)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, t)
		}
	}
	return out
}

func filterByArea(cases []ExpandedCase, areaFilter string) []ExpandedCase {
	needle := strings.ToLower(strings.TrimSpace(areaFilter))
	if needle == "" || needle == "all" || needle == "api" {
		return cases
	}
	var out []ExpandedCase
	for _, c := range cases {
		if strings.EqualFold(c.Area, needle) {
			out = append(out, c)
			continue
		}
		fileBase := strings.TrimSuffix(filepath.Base(c.SourceFile), filepath.Ext(c.SourceFile))
		if strings.EqualFold(fileBase, needle) {
			out = append(out, c)
			continue
		}
		matched := false
		for _, tag := range c.Tags {
			if strings.EqualFold(strings.TrimSpace(tag), needle) {
				matched = true
				break
			}
		}
		if matched {
			out = append(out, c)
		}
	}
	return out
}

func deriveAreaFromPath(path string) string {
	trimmed := strings.TrimPrefix(path, "/api/v1/")
	trimmed = strings.TrimPrefix(trimmed, "/")
	seg, _, _ := strings.Cut(trimmed, "/")
	seg, _, _ = strings.Cut(seg, ":")
	if seg == "" {
		return "api"
	}
	return strings.ToLower(seg)
}

func explicitStatuses(single int, multi []int) []int {
	var out []int
	if single > 0 {
		out = append(out, single)
	}
	for _, code := range multi {
		if code > 0 {
			out = append(out, code)
		}
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func sanitizeID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' || r == '@' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// Run loads all YAML cases under opts.CasesDir and executes them against opts.BaseURL.
func Run(ctx context.Context, opts RunnerOptions) (RunResult, error) {
	if strings.TrimSpace(opts.CasesDir) == "" {
		opts.CasesDir = filepath.Join("tests", "plan", "cases", "api")
	}
	specs, err := LoadCases(opts.CasesDir)
	if err != nil {
		return RunResult{}, err
	}
	cases, unshardedTotal, err := ExpandCasesWithSpec(specs, opts.OpenAPISpec, opts.UsersFile, opts.Area, opts.Shard)
	if err != nil {
		return RunResult{}, err
	}
	res, err := RunExpanded(ctx, cases, opts)
	if err != nil {
		return RunResult{}, err
	}
	res.UnshardedTotal = unshardedTotal
	return res, nil
}

// RunExpanded executes a pre-expanded slice of API cases.
func RunExpanded(ctx context.Context, cases []ExpandedCase, opts RunnerOptions) (RunResult, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	env := strings.ToLower(strings.TrimSpace(opts.Env))
	if env == "" {
		env = strings.ToLower(strings.TrimSpace(os.Getenv("HUGO_ENV")))
		if env == "" {
			env = hugodev.DefaultEnv
		}
	}

	insecure := env == "local" || env == "ci" || env == "dev"
	if opts.InsecureSkipVerify != nil {
		insecure = *opts.InsecureSkipVerify
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	client := opts.HTTPClient
	if client == nil {
		dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
		tr := &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}, //nolint:gosec // local/ci/dev self-signed Caddy CA only
			// Force HTTP/1.1 so WebSocket 101 Switching Protocols upgrades succeed over TLS.
			TLSNextProto: make(map[string]func(string, *tls.Conn) http.RoundTripper),
			DialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
				conn, err := dialer.DialContext(dialCtx, network, addr)
				if err == nil {
					return conn, nil
				}
				host, port, splitErr := net.SplitHostPort(addr)
				if splitErr == nil && strings.HasSuffix(strings.ToLower(host), ".localtest.me") {
					return dialer.DialContext(dialCtx, network, net.JoinHostPort("127.0.0.1", port))
				}
				return nil, err
			},
		}
		client = &http.Client{
			Timeout:   timeout,
			Transport: tr,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}

	spec := opts.OpenAPISpec
	if spec == nil {
		loaded, err := loadDefaultOpenAPISpec()
		if err != nil {
			return RunResult{}, fmt.Errorf("load openapi spec: %w", err)
		}
		spec = loaded
	}

	mintFn := opts.TokenMintFunc
	if mintFn == nil {
		signingKey := os.Getenv("SESSION_SIGNING_KEY")
		mintFn = func(email, account string) (string, error) {
			return hugodev.MintToken(hugodev.MintOptions{
				User:       email,
				Account:    account,
				TTL:        hugodev.DefaultTTL,
				Env:        env,
				Issuer:     baseURL,
				SigningKey: signingKey,
				WorkDir:    opts.WorkDir,
			})
		}
	}

	tokenCache := make(map[string]string)
	res := RunResult{
		Passed:         true,
		UnshardedTotal: len(cases),
		Cases:          make([]CaseResult, 0, len(cases)),
	}

	for _, c := range cases {
		caseRes := executeCase(ctx, client, spec, baseURL, c, opts, mintFn, tokenCache)
		res.Cases = append(res.Cases, caseRes)
		res.Total++
		switch caseRes.Status {
		case string(report.StatusPass):
			res.PassCnt++
		case string(report.StatusSkip):
			res.SkipCnt++
		default:
			res.FailCnt++
			res.Passed = false
		}
	}

	return res, nil
}

func executeCase(
	ctx context.Context,
	client *http.Client,
	spec *openapi3.T,
	baseURL string,
	c ExpandedCase,
	opts RunnerOptions,
	mintFn TokenMintFunc,
	tokenCache map[string]string,
) CaseResult {
	resolvedPath := expandPathTemplate(c.PathTemplate, c.PathParams, opts.DefaultPathParams)
	fullURL := buildRequestURL(baseURL, resolvedPath, c.Query)

	out := CaseResult{
		ID:               c.ID,
		Name:             c.Name,
		OperationID:      c.OperationID,
		Area:             c.Area,
		Persona:          c.Persona,
		Method:           c.Method,
		URL:              fullURL,
		ExpectedStatuses: c.ExpectedStatuses,
	}

	if c.Skip {
		out.Status = string(report.StatusSkip)
		if c.SkipReason != "" {
			out.Error = c.SkipReason
		}
		return out
	}

	var op *openapi3.Operation
	if spec != nil {
		op = findOpenAPIOperation(spec, c.OperationID, c.Method, c.PathTemplate)
	}
	isWebSocketOp := containsInt(c.ExpectedStatuses, http.StatusSwitchingProtocols) || operationDocuments101(op)
	expect101ForSuccess := c.Expected2xx && operationOnlySuccessIs101(op)

	var bodyReader io.Reader
	requestContentType := ""
	payload := c.Body
	if payload != nil {
		requestContentType = "application/json"
	} else if op != nil {
		if synthBody, ct, ok := SynthesizeRequestBody(op, c.Method); ok {
			payload = synthBody
			requestContentType = ct
		}
	}

	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			out.Status = string(report.StatusFail)
			out.Error = fmt.Sprintf("marshal request body: %v", err)
			return out
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, c.Method, fullURL, bodyReader)
	if err != nil {
		out.Status = string(report.StatusFail)
		out.Error = fmt.Sprintf("build request: %v", err)
		return out
	}
	req.Header.Set("Accept", "application/json")
	if requestContentType != "" {
		req.Header.Set("Content-Type", requestContentType)
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	if isWebSocketOp {
		if err := applyWebSocketUpgradeHeaders(req); err != nil {
			out.Status = string(report.StatusFail)
			out.Error = fmt.Sprintf("build websocket upgrade headers: %v", err)
			return out
		}
	}

	if c.Persona != "" && req.Header.Get("Authorization") == "" {
		cacheKey := c.Persona + "|" + c.Account
		tok, ok := tokenCache[cacheKey]
		if !ok {
			minted, mintErr := mintFn(c.Persona, c.Account)
			if mintErr != nil {
				out.Status = string(report.StatusFail)
				out.Error = fmt.Sprintf("mint persona token: %v", mintErr)
				return out
			}
			tok = minted
			tokenCache[cacheKey] = tok
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	start := time.Now()
	resp, err := client.Do(req)
	out.DurationMS = time.Since(start).Milliseconds()
	if err != nil {
		out.Status = string(report.StatusFail)
		out.Error = fmt.Sprintf("http request failed: %v", err)
		return out
	}
	defer resp.Body.Close()

	out.ActualStatus = resp.StatusCode

	var respBytes []byte
	if resp.StatusCode == http.StatusSwitchingProtocols {
		// Immediately close the upgraded stream without io.ReadAll, which would
		// block until timeout on a live WebSocket connection.
		_ = resp.Body.Close()
	} else {
		var readErr error
		respBytes, readErr = io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
		if readErr != nil {
			out.Status = string(report.StatusFail)
			out.Error = fmt.Sprintf("read response body: %v", readErr)
			return out
		}
	}

	allowPlanned := opts.AllowPlanned || c.AllowPlanned
	if resp.StatusCode == http.StatusNotImplemented && allowPlanned && !containsInt(c.ExpectedStatuses, http.StatusNotImplemented) {
		out.Status = string(report.StatusSkip)
		out.Error = "planned operation returned 501 (allowed by allow_planned)"
		return out
	}

	if !statusMatches(resp.StatusCode, c.ExpectedStatuses, c.Expected2xx, expect101ForSuccess) {
		out.Status = string(report.StatusFail)
		out.Error = fmt.Sprintf("unexpected HTTP status %d (expected %s)", resp.StatusCode, formatExpectedStatuses(c.ExpectedStatuses, c.Expected2xx, expect101ForSuccess))
		return out
	}

	if len(c.ExpectedJSON) > 0 {
		if len(bytes.TrimSpace(respBytes)) == 0 {
			out.Status = string(report.StatusFail)
			out.Error = "expected_json specified but response body was empty"
			return out
		}
		var decoded any
		if err := json.Unmarshal(respBytes, &decoded); err != nil {
			out.Status = string(report.StatusFail)
			out.Error = fmt.Sprintf("decode JSON response: %v", err)
			return out
		}
		if err := matchExpectedJSON(decoded, c.ExpectedJSON, "$"); err != nil {
			out.Status = string(report.StatusFail)
			out.Error = fmt.Sprintf("expected_json mismatch: %v", err)
			return out
		}
	}

	if c.ValidateSchema && spec != nil {
		if schemaErrs := validateAgainstOpenAPI(spec, c, resp.StatusCode, resp.Header.Get("Content-Type"), respBytes); len(schemaErrs) > 0 {
			out.Status = string(report.StatusFail)
			out.SchemaErrors = schemaErrs
			out.Error = "openapi response schema validation failed"
			return out
		}
	}

	out.Status = string(report.StatusPass)
	return out
}

// SynthesizeRequestBody produces a minimal schema-valid JSON request body and
// Content-Type for an OpenAPI operation when a catalog matrix case omits body.
func SynthesizeRequestBody(op *openapi3.Operation, method string) (any, string, bool) {
	if op == nil || op.RequestBody == nil || op.RequestBody.Value == nil || len(op.RequestBody.Value.Content) == 0 {
		return nil, "", false
	}
	upperMethod := strings.ToUpper(strings.TrimSpace(method))
	isMutation := upperMethod == http.MethodPost || upperMethod == http.MethodPut || upperMethod == http.MethodPatch
	if !op.RequestBody.Value.Required && !isMutation {
		return nil, "", false
	}

	mediaType, media := selectJSONRequestMedia(op.RequestBody.Value.Content)
	if media == nil {
		return nil, "", false
	}
	if media.Schema == nil || media.Schema.Value == nil {
		return map[string]any{}, mediaType, true
	}

	synth := synthesizeValueFromSchema(media.Schema.Value, make(map[*openapi3.Schema]bool), 0)
	if synth == nil {
		synth = map[string]any{}
	}
	return synth, mediaType, true
}

func selectJSONRequestMedia(content openapi3.Content) (string, *openapi3.MediaType) {
	if mt := content.Get("application/json"); mt != nil {
		return "application/json", mt
	}
	keys := make([]string, 0, len(content))
	for k := range content {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if isJSONContentType(k) && content[k] != nil {
			return k, content[k]
		}
	}
	return "", nil
}

func synthesizeValueFromSchema(schema *openapi3.Schema, visited map[*openapi3.Schema]bool, depth int) any {
	if schema == nil || depth > 8 || visited[schema] {
		return map[string]any{}
	}
	visited[schema] = true
	defer delete(visited, schema)

	if len(schema.AllOf) > 0 {
		merged := make(map[string]any)
		var fallback any
		hasMap := false
		for _, sub := range schema.AllOf {
			if sub == nil || sub.Value == nil {
				continue
			}
			val := synthesizeValueFromSchema(sub.Value, visited, depth+1)
			if m, ok := val.(map[string]any); ok {
				hasMap = true
				for k, v := range m {
					merged[k] = v
				}
			} else if fallback == nil {
				fallback = val
			}
		}
		if hasMap {
			for _, reqName := range schema.Required {
				if _, exists := merged[reqName]; exists {
					continue
				}
				if prop := schema.Properties[reqName]; prop != nil && prop.Value != nil {
					merged[reqName] = synthesizeValueFromSchema(prop.Value, visited, depth+1)
				} else {
					merged[reqName] = "seed-" + reqName
				}
			}
			return merged
		}
		if fallback != nil {
			return fallback
		}
	}

	for _, branchSet := range [][]*openapi3.SchemaRef{schema.OneOf, schema.AnyOf} {
		if len(branchSet) == 0 {
			continue
		}
		for _, sub := range branchSet {
			if sub == nil || sub.Value == nil {
				continue
			}
			if primarySchemaType(sub.Value) == "null" {
				continue
			}
			return synthesizeValueFromSchema(sub.Value, visited, depth+1)
		}
	}

	if len(schema.Enum) > 0 {
		for _, e := range schema.Enum {
			if e != nil {
				return e
			}
		}
		return schema.Enum[0]
	}

	if schema.Default != nil {
		return schema.Default
	}

	switch primarySchemaType(schema) {
	case "object":
		obj := make(map[string]any)
		for _, reqName := range schema.Required {
			if prop := schema.Properties[reqName]; prop != nil && prop.Value != nil {
				obj[reqName] = synthesizeValueFromSchema(prop.Value, visited, depth+1)
			} else {
				obj[reqName] = "seed-" + reqName
			}
		}
		if schema.MinProps > uint64(len(obj)) {
			propNames := make([]string, 0, len(schema.Properties))
			for k := range schema.Properties {
				propNames = append(propNames, k)
			}
			sort.Strings(propNames)
			for _, name := range propNames {
				if uint64(len(obj)) >= schema.MinProps {
					break
				}
				if _, exists := obj[name]; exists {
					continue
				}
				if prop := schema.Properties[name]; prop != nil && prop.Value != nil {
					obj[name] = synthesizeValueFromSchema(prop.Value, visited, depth+1)
				} else {
					obj[name] = "seed-" + name
				}
			}
			for i := 1; uint64(len(obj)) < schema.MinProps; i++ {
				key := fmt.Sprintf("field_%d", i)
				if _, exists := obj[key]; !exists {
					obj[key] = "seed"
				}
			}
		}
		return obj
	case "array":
		count := int(schema.MinItems)
		arr := make([]any, 0, count)
		for i := 0; i < count; i++ {
			if schema.Items != nil && schema.Items.Value != nil {
				arr = append(arr, synthesizeValueFromSchema(schema.Items.Value, visited, depth+1))
			} else {
				arr = append(arr, "item")
			}
		}
		return arr
	case "string":
		return synthesizeString(schema)
	case "integer":
		return synthesizeInteger(schema)
	case "number":
		return synthesizeNumber(schema)
	case "boolean":
		return true
	case "null":
		return nil
	default:
		return map[string]any{}
	}
}

func primarySchemaType(schema *openapi3.Schema) string {
	if schema.Type != nil {
		for _, t := range *schema.Type {
			if t != "" && t != "null" {
				return t
			}
		}
		for _, t := range *schema.Type {
			if t != "" {
				return t
			}
		}
	}
	if len(schema.Properties) > 0 || len(schema.Required) > 0 {
		return "object"
	}
	if schema.Items != nil {
		return "array"
	}
	return "object"
}

func synthesizeString(schema *openapi3.Schema) string {
	if ex, ok := schema.Example.(string); ok && ex != "" {
		if schema.VisitJSON(ex, openapi3.EnableJSONSchema2020()) == nil {
			return ex
		}
	}

	var val string
	switch strings.ToLower(strings.TrimSpace(schema.Format)) {
	case "date-time":
		val = "2026-01-01T00:00:00Z"
	case "date":
		val = "2026-01-01"
	case "time":
		val = "00:00:00Z"
	case "email", "idn-email":
		val = "owner@acme.test"
	case "uri", "url", "iri":
		val = "https://hugo.localtest.me/"
	case "uuid":
		val = "00000000-0000-4000-8000-000000000001"
	case "byte":
		val = "aHVnbw=="
	case "hostname":
		val = "hugo.localtest.me"
	case "ipv4":
		val = "127.0.0.1"
	case "ipv6":
		val = "::1"
	case "ulid":
		val = "01J00000000000000000000001"
	default:
		switch {
		case (strings.Contains(schema.Pattern, "0-9A-HJKMNP-TV-Z") || strings.Contains(schema.Pattern, "0-9A-Z")) && strings.Contains(schema.Pattern, "{26}"):
			val = "01J00000000000000000000001"
		case strings.Contains(schema.Pattern, "[0-9a-f]") && strings.Contains(schema.Pattern, "{32}"):
			val = strings.Repeat("0", 31) + "1"
		case strings.Contains(schema.Pattern, "[0-9a-f]") && strings.Contains(schema.Pattern, "{40}"):
			val = "0000000000000000000000000000000000000001"
		case strings.Contains(schema.Pattern, "[0-9a-f]") && strings.Contains(schema.Pattern, "{64}"):
			val = strings.Repeat("0", 63) + "1"
		case strings.HasPrefix(schema.Pattern, "^@"):
			val = "@atlas"
		default:
			val = "seed"
		}
	}

	if schema.MinLength > 0 && uint64(len(val)) < schema.MinLength {
		val += strings.Repeat("a", int(schema.MinLength)-len(val))
	}
	if schema.MaxLength != nil && *schema.MaxLength > 0 && uint64(len(val)) > *schema.MaxLength {
		val = val[:*schema.MaxLength]
	}
	return val
}

func synthesizeInteger(schema *openapi3.Schema) int64 {
	val := int64(1)
	if schema.Min != nil {
		minVal := int64(math.Ceil(*schema.Min))
		if schema.ExclusiveMin.IsTrue() && float64(minVal) <= *schema.Min {
			minVal++
		}
		if val < minVal {
			val = minVal
		}
	}
	if schema.ExclusiveMin.Value != nil {
		minVal := int64(math.Floor(*schema.ExclusiveMin.Value)) + 1
		if val < minVal {
			val = minVal
		}
	}
	if schema.Max != nil {
		maxVal := int64(math.Floor(*schema.Max))
		if schema.ExclusiveMax.IsTrue() && float64(maxVal) >= *schema.Max {
			maxVal--
		}
		if val > maxVal {
			val = maxVal
		}
	}
	if schema.ExclusiveMax.Value != nil {
		maxVal := int64(math.Ceil(*schema.ExclusiveMax.Value)) - 1
		if val > maxVal {
			val = maxVal
		}
	}
	if schema.MultipleOf != nil && *schema.MultipleOf >= 1 {
		step := int64(*schema.MultipleOf)
		if step > 0 && val%step != 0 {
			val = ((val / step) + 1) * step
			if schema.Max != nil && float64(val) > *schema.Max {
				val -= step
			}
			if schema.ExclusiveMax.Value != nil && float64(val) >= *schema.ExclusiveMax.Value {
				val -= step
			}
		}
	}
	return val
}

func synthesizeNumber(schema *openapi3.Schema) float64 {
	val := 1.0
	if schema.Min != nil {
		minVal := *schema.Min
		if schema.ExclusiveMin.IsTrue() {
			minVal += 0.5
		}
		if val < minVal {
			val = minVal
		}
	}
	if schema.ExclusiveMin.Value != nil {
		minVal := *schema.ExclusiveMin.Value + 0.5
		if val < minVal {
			val = minVal
		}
	}
	if schema.Max != nil {
		maxVal := *schema.Max
		if schema.ExclusiveMax.IsTrue() {
			maxVal -= 0.5
		}
		if val > maxVal {
			val = maxVal
		}
	}
	if schema.ExclusiveMax.Value != nil {
		maxVal := *schema.ExclusiveMax.Value - 0.5
		if val > maxVal {
			val = maxVal
		}
	}
	if schema.MultipleOf != nil && *schema.MultipleOf > 0 {
		step := *schema.MultipleOf
		k := math.Ceil(val / step)
		val = k * step
		if schema.Max != nil && val > *schema.Max {
			val = (k - 1) * step
		}
		if schema.ExclusiveMax.Value != nil && val >= *schema.ExclusiveMax.Value {
			val = (k - 1) * step
		}
	}
	return val
}

func expandPathTemplate(tmpl string, caseParams, defaultParams map[string]string) string {
	return pathParamPattern.ReplaceAllStringFunc(tmpl, func(match string) string {
		name := strings.TrimSuffix(strings.TrimPrefix(match, "{"), "}")
		if v, ok := caseParams[name]; ok && v != "" {
			return url.PathEscape(v)
		}
		if v, ok := defaultParams[name]; ok && v != "" {
			return url.PathEscape(v)
		}
		if v, ok := builtinPathParams[name]; ok && v != "" {
			return url.PathEscape(v)
		}
		return "seed-" + url.PathEscape(name)
	})
}

func buildRequestURL(baseURL, path string, query map[string]string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := baseURL + path
	if len(query) == 0 {
		return u
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return u
	}
	q := parsed.Query()
	keys := make([]string, 0, len(query))
	for k := range query {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		q.Set(k, query[k])
	}
	parsed.RawQuery = q.Encode()
	return parsed.String()
}

func operationDocuments101(op *openapi3.Operation) bool {
	return op != nil && op.Responses != nil && op.Responses.Value("101") != nil
}

func operationDocuments2xx(op *openapi3.Operation) bool {
	if op == nil || op.Responses == nil {
		return false
	}
	if op.Responses.Value("2XX") != nil {
		return true
	}
	for status := range op.Responses.Map() {
		if len(status) == 3 && status[0] == '2' {
			return true
		}
	}
	return false
}

func operationOnlySuccessIs101(op *openapi3.Operation) bool {
	return operationDocuments101(op) && !operationDocuments2xx(op)
}

func applyWebSocketUpgradeHeaders(req *http.Request) error {
	if req.Header.Get("Connection") == "" {
		req.Header.Set("Connection", "Upgrade")
	}
	if req.Header.Get("Upgrade") == "" {
		req.Header.Set("Upgrade", "websocket")
	}
	if req.Header.Get("Sec-WebSocket-Version") == "" {
		req.Header.Set("Sec-WebSocket-Version", "13")
	}
	if req.Header.Get("Sec-WebSocket-Key") == "" {
		var keyBytes [16]byte
		if _, err := rand.Read(keyBytes[:]); err != nil {
			return err
		}
		req.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString(keyBytes[:]))
	}
	return nil
}

func statusMatches(actual int, expected []int, expect2xx bool, expect101 bool) bool {
	if expect2xx {
		if expect101 {
			return actual == http.StatusSwitchingProtocols
		}
		return actual >= 200 && actual < 300
	}
	return containsInt(expected, actual)
}

func containsInt(slice []int, target int) bool {
	for _, v := range slice {
		if v == target {
			return true
		}
	}
	return false
}

func formatExpectedStatuses(expected []int, expect2xx bool, expect101 bool) string {
	if expect2xx {
		if expect101 {
			return "101"
		}
		return "2xx"
	}
	parts := make([]string, len(expected))
	for i, code := range expected {
		parts[i] = strconv.Itoa(code)
	}
	return strings.Join(parts, "|")
}

func normalizeMediaType(ct string) string {
	lower := strings.ToLower(strings.TrimSpace(ct))
	mimeType, _, _ := strings.Cut(lower, ";")
	return strings.TrimSpace(mimeType)
}

func isJSONContentType(ct string) bool {
	mimeType := normalizeMediaType(ct)
	return mimeType == "application/json" || strings.HasSuffix(mimeType, "+json")
}

func matchDocumentedMediaType(content openapi3.Content, mimeType string) *openapi3.MediaType {
	for k, mt := range content {
		if strings.EqualFold(normalizeMediaType(k), mimeType) {
			return mt
		}
	}
	if typePart, _, ok := strings.Cut(mimeType, "/"); ok {
		wildcard := typePart + "/*"
		for k, mt := range content {
			if strings.EqualFold(normalizeMediaType(k), wildcard) {
				return mt
			}
		}
	}
	for k, mt := range content {
		if normalizeMediaType(k) == "*/*" {
			return mt
		}
	}
	return nil
}

func documentedMediaTypes(content openapi3.Content) string {
	keys := make([]string, 0, len(content))
	for k := range content {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

func validateAgainstOpenAPI(spec *openapi3.T, c ExpandedCase, statusCode int, contentType string, respBytes []byte) []string {
	op := findOpenAPIOperation(spec, c.OperationID, c.Method, c.PathTemplate)
	if op == nil {
		return []string{fmt.Sprintf("operation %s %s (operationId=%q) not found in OpenAPI spec", c.Method, c.PathTemplate, c.OperationID)}
	}
	opLabel := op.OperationID
	if opLabel == "" {
		opLabel = fmt.Sprintf("%s %s", c.Method, c.PathTemplate)
	}
	if op.Responses == nil {
		return []string{fmt.Sprintf("operation %s has no documented responses", opLabel)}
	}

	statusStr := strconv.Itoa(statusCode)
	respRef := op.Responses.Value(statusStr)
	if respRef == nil {
		respRef = op.Responses.Value(fmt.Sprintf("%dXX", statusCode/100))
	}
	if respRef == nil {
		respRef = op.Responses.Default()
	}
	if respRef == nil || respRef.Value == nil {
		return []string{fmt.Sprintf("HTTP status %d is not documented for operation %s", statusCode, opLabel)}
	}

	trimmedBody := bytes.TrimSpace(respBytes)
	if len(respRef.Value.Content) == 0 {
		if (statusCode == http.StatusNoContent || statusCode == http.StatusNotModified) && len(trimmedBody) > 0 {
			return []string{fmt.Sprintf("HTTP status %d must not include a response body", statusCode)}
		}
		return nil
	}

	mimeType := normalizeMediaType(contentType)
	if mimeType == "" {
		return []string{fmt.Sprintf("missing Content-Type header for status %d; documented media types: %s", statusCode, documentedMediaTypes(respRef.Value.Content))}
	}

	media := matchDocumentedMediaType(respRef.Value.Content, mimeType)
	if media == nil {
		return []string{fmt.Sprintf("unexpected Content-Type %q for status %d; documented media types: %s", mimeType, statusCode, documentedMediaTypes(respRef.Value.Content))}
	}

	if len(trimmedBody) == 0 {
		return []string{fmt.Sprintf("empty response body for status %d with documented media type %s", statusCode, mimeType)}
	}

	if isJSONContentType(mimeType) {
		var decoded any
		if err := json.Unmarshal(trimmedBody, &decoded); err != nil {
			return []string{fmt.Sprintf("invalid JSON response body for %s: %v", mimeType, err)}
		}
		if media.Schema != nil && media.Schema.Value != nil {
			if err := media.Schema.Value.VisitJSON(decoded, openapi3.EnableJSONSchema2020()); err != nil {
				return []string{err.Error()}
			}
		}
	}

	return nil
}

func findOpenAPIOperation(spec *openapi3.T, operationID, method, pathTemplate string) *openapi3.Operation {
	if spec == nil || spec.Paths == nil {
		return nil
	}
	if pathItem := spec.Paths.Find(pathTemplate); pathItem != nil {
		if op := pathItem.GetOperation(method); op != nil {
			return op
		}
	}
	if operationID != "" {
		for _, pathItem := range spec.Paths.Map() {
			if pathItem == nil {
				continue
			}
			for _, op := range pathItem.Operations() {
				if op != nil && strings.EqualFold(op.OperationID, operationID) {
					return op
				}
			}
		}
	}
	return nil
}

// matchExpectedJSON asserts that actual satisfies every key/value specified in expected
// (deep subset match for objects, exact length & element match for slices, numeric-aware equality).
func matchExpectedJSON(actual any, expected any, path string) error {
	switch exp := expected.(type) {
	case map[string]any:
		actMap, ok := actual.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: expected JSON object, got %T", path, actual)
		}
		keys := make([]string, 0, len(exp))
		for k := range exp {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			actVal, exists := actMap[k]
			if !exists {
				return fmt.Errorf("%s.%s: missing required field", path, k)
			}
			if err := matchExpectedJSON(actVal, exp[k], path+"."+k); err != nil {
				return err
			}
		}
		return nil
	case []any:
		actSlice, ok := actual.([]any)
		if !ok {
			return fmt.Errorf("%s: expected JSON array, got %T", path, actual)
		}
		if len(actSlice) != len(exp) {
			return fmt.Errorf("%s: expected array length %d, got %d", path, len(exp), len(actSlice))
		}
		for i := range exp {
			if err := matchExpectedJSON(actSlice[i], exp[i], fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		return nil
	default:
		if af, aok := toFloat64(actual); aok {
			if ef, eok := toFloat64(expected); eok {
				if math.Abs(af-ef) < 1e-9 {
					return nil
				}
				return fmt.Errorf("%s: expected %v, got %v", path, expected, actual)
			}
		}
		if reflect.DeepEqual(actual, expected) {
			return nil
		}
		return fmt.Errorf("%s: expected %v (%T), got %v (%T)", path, expected, expected, actual, actual)
	}
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

// RunSmokeChecks executes fast live ingress & fake IdP readiness checks used by
// `make verify-smoke` and returns them as unified report CaseResults.
func RunSmokeChecks(ctx context.Context, baseURL, env string, insecureOverride *bool, client *http.Client) []report.CaseResult {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	env = strings.ToLower(strings.TrimSpace(env))
	if env == "" {
		env = hugodev.DefaultEnv
	}
	insecure := env == "local" || env == "ci" || env == "dev"
	if insecureOverride != nil {
		insecure = *insecureOverride
	}

	if client == nil {
		dialer := &net.Dialer{Timeout: 5 * time.Second}
		tr := &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}, //nolint:gosec // local/ci/dev self-signed Caddy CA only
			DialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
				conn, err := dialer.DialContext(dialCtx, network, addr)
				if err == nil {
					return conn, nil
				}
				host, port, splitErr := net.SplitHostPort(addr)
				if splitErr == nil && strings.HasSuffix(strings.ToLower(host), ".localtest.me") {
					return dialer.DialContext(dialCtx, network, net.JoinHostPort("127.0.0.1", port))
				}
				return nil, err
			},
		}
		client = &http.Client{Timeout: DefaultTimeout, Transport: tr}
	}

	type probe struct {
		id     string
		name   string
		path   string
		verify func(status int, body []byte) error
	}
	probes := []probe{
		{
			id:   "smoke-ingress-ready",
			name: "Ingress readiness (/_ready/ingress)",
			path: "/_ready/ingress",
			verify: func(status int, body []byte) error {
				if status != http.StatusOK {
					return fmt.Errorf("expected HTTP 200, got %d", status)
				}
				var m map[string]any
				if err := json.Unmarshal(body, &m); err != nil {
					return fmt.Errorf("invalid json: %w", err)
				}
				if m["status"] != "ok" {
					return errors.New("expected status=ok")
				}
				return nil
			},
		},
		{
			id:   "smoke-fake-idp-discovery",
			name: "Fake OIDC IdP discovery (/fake/idp/.well-known/openid-configuration)",
			path: "/fake/idp/.well-known/openid-configuration",
			verify: func(status int, body []byte) error {
				if status != http.StatusOK {
					return fmt.Errorf("expected HTTP 200, got %d", status)
				}
				var m map[string]any
				if err := json.Unmarshal(body, &m); err != nil {
					return fmt.Errorf("invalid json: %w", err)
				}
				if m["issuer"] == nil || m["jwks_uri"] == nil || m["token_endpoint"] == nil {
					return errors.New("discovery document missing required OIDC endpoints")
				}
				return nil
			},
		},
	}

	results := make([]report.CaseResult, 0, len(probes))
	for _, p := range probes {
		targetURL := baseURL + p.path
		start := time.Now()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			results = append(results, report.CaseResult{
				ID:     p.id,
				Name:   p.name,
				Source: report.SourceAPI,
				Area:   "smoke",
				Method: http.MethodGet,
				URL:    targetURL,
				Status: report.StatusFail,
				Error:  err.Error(),
			})
			continue
		}
		resp, err := client.Do(req)
		dur := time.Since(start).Milliseconds()
		if err != nil {
			results = append(results, report.CaseResult{
				ID:         p.id,
				Name:       p.name,
				Source:     report.SourceAPI,
				Area:       "smoke",
				Method:     http.MethodGet,
				URL:        targetURL,
				Status:     report.StatusFail,
				DurationMS: dur,
				Error:      err.Error(),
			})
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
		_ = resp.Body.Close()

		checkErr := p.verify(resp.StatusCode, body)
		st := report.StatusPass
		errText := ""
		if checkErr != nil {
			st = report.StatusFail
			errText = checkErr.Error()
		}
		results = append(results, report.CaseResult{
			ID:         p.id,
			Name:       p.name,
			Source:     report.SourceAPI,
			Area:       "smoke",
			Project:    report.SourceAPI,
			Method:     http.MethodGet,
			URL:        targetURL,
			Status:     st,
			DurationMS: dur,
			Error:      errText,
		})
	}
	return results
}
