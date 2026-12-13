// Tests for CAP-MDL-CLI (`hugo models` commands and reusable selection flags).
package models

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/core"
)

const (
	testBearerToken = "hugo_sk_secret_bearer_token_do_not_leak_98765"
	testOpaqueToken = "opaque-secret-token-never-echo-443322"
	testBYOKSecret  = "sk-ant-byok-secret-key-never-echo-112233"
	testBotID       = "01JFA0000000000000000ATLAS"
	testProfileID   = "01J00000000000000000000M01"
	testPolicyID    = "01J00000000000000000000P01"
)

type recordedReq struct {
	Method         string
	Path           string
	Query          string
	Authorization  string
	IdempotencyKey string
	Body           map[string]any
}

type fakeModelsServer struct {
	mu           sync.Mutex
	profiles     map[string]gen.ModelProfile
	policy       gen.AccountModelPolicy
	policyItems  []gen.AccountModelPolicy
	requests     []recordedReq
	nextProfSeq  int
	conflictNext bool
	forbidNext   bool
	leakSecret   string
}

func newFakeModelsServer(t *testing.T) (*fakeModelsServer, *httptest.Server) {
	t.Helper()
	t0 := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	fs := &fakeModelsServer{
		profiles: map[string]gen.ModelProfile{
			testProfileID: {
				Id:                     testProfileID,
				Scope:                  gen.ModelProfileScopeAccount,
				Slug:                   "adaptive-neon",
				Name:                   "Adaptive NEON",
				Instructions:           "use NEON model adjusting thinking based on complexity",
				FallbackModelRef:       "cloud:google/gemini-4-neon",
				DefaultReasoningEffort: gen.ModelReasoningEffortAuto,
				IsDefault:              true,
				LockedByOrg:            false,
				Version:                1,
				CreatedAt:              t0,
				UpdatedAt:              t0,
			},
		},
		policy: gen.AccountModelPolicy{
			Id:                     testPolicyID,
			LockMode:               gen.ModelLockModeCurated,
			AllowedModes:           []gen.ModelRoutingMode{gen.ModelRoutingModeCloud, gen.ModelRoutingModeProfile, gen.ModelRoutingModeManual},
			DefaultCloudModel:      strPtr("cloud:google/gemini-4-neon"),
			AllowLocalByok:         true,
			AllowCustomProfileText: true,
			MaxReasoningEffort:     gen.ModelReasoningEffortHigh,
			MaxCostTier:            gen.ModelCostTierFlagship,
			Version:                1,
			UpdatedAt:              t0,
		},
	}
	fs.policyItems = []gen.AccountModelPolicy{fs.policy}

	srv := httptest.NewServer(http.HandlerFunc(fs.serveHTTP))
	t.Cleanup(srv.Close)
	return fs, srv
}

func (f *fakeModelsServer) record(r *http.Request, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec := recordedReq{
		Method:         r.Method,
		Path:           r.URL.Path,
		Query:          r.URL.RawQuery,
		Authorization:  r.Header.Get("Authorization"),
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	}
	if len(body) > 0 {
		var m map[string]any
		if json.Unmarshal(body, &m) == nil {
			rec.Body = m
		}
	}
	f.requests = append(f.requests, rec)
}

func (f *fakeModelsServer) lastRequest() recordedReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return recordedReq{}
	}
	return f.requests[len(f.requests)-1]
}

func (f *fakeModelsServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	var rawBody []byte
	if r.Body != nil {
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(r.Body)
		rawBody = buf.Bytes()
	}
	f.record(r, rawBody)

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/models/catalog":
		f.handleCatalog(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/model-profiles":
		f.handleListProfiles(w)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/model-profiles":
		f.handleCreateProfile(w, rawBody)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/model-profiles:test":
		f.handleTestProfile(w, rawBody)
	case strings.HasPrefix(r.URL.Path, "/api/v1/model-profiles/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/model-profiles/")
		switch r.Method {
		case http.MethodGet:
			f.handleGetProfile(w, id)
		case http.MethodPatch:
			f.handleUpdateProfile(w, id, rawBody)
		case http.MethodDelete:
			f.handleDeleteProfile(w, id)
		default:
			writeProblem(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		}
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/model-policy":
		f.handleGetPolicy(w)
	case r.Method == http.MethodPut && r.URL.Path == "/api/v1/model-policy":
		f.handlePutPolicy(w, rawBody)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/model-policy/effective":
		f.handleGetEffectivePolicy(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/bots/") && strings.HasSuffix(r.URL.Path, "/runs/select"):
		f.handleSelectRunModel(w, rawBody)
	default:
		writeProblem(w, http.StatusNotFound, "not_found", "unknown route")
	}
}

func (f *fakeModelsServer) handleCatalog(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	pol := f.policy
	f.mu.Unlock()

	aliasesNeon := []string{"neon", "gemini-4-neon"}
	aliasesLocal := []string{"llama3"}
	items := []gen.SelectionCandidate{
		{
			ModelRef:                "cloud:google/gemini-4-neon",
			ProviderScope:           gen.ModelProviderScopeCloud,
			Provider:                "google",
			ModelId:                 "gemini-4-neon",
			Aliases:                 &aliasesNeon,
			CostTier:                gen.ModelCostTierStandard,
			SupportsReasoningEffort: boolPtr(true),
			SupportsTools:           boolPtr(true),
			SupportsVision:          boolPtr(true),
		},
		{
			ModelRef:                "local:ollama/llama3:8b",
			ProviderScope:           gen.ModelProviderScopeLocal,
			Provider:                "ollama",
			ModelId:                 "llama3:8b",
			Aliases:                 &aliasesLocal,
			CostTier:                gen.ModelCostTierEconomy,
			SupportsReasoningEffort: boolPtr(false),
			SupportsTools:           boolPtr(true),
			SupportsVision:          boolPtr(false),
		},
	}

	if scope := r.URL.Query().Get("scope"); scope != "" {
		filtered := make([]gen.SelectionCandidate, 0, len(items))
		for _, it := range items {
			if string(it.ProviderScope) == scope {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}

	var botPtr *string
	if b := r.URL.Query().Get("bot_id"); b != "" {
		botPtr = &b
	}

	cat := gen.SelectableModelCatalog{
		Items: items,
		EffectivePolicy: gen.EffectiveModelPolicy{
			BotId:                  botPtr,
			LockMode:               pol.LockMode,
			AllowedModes:           pol.AllowedModes,
			DefaultCloudModel:      pol.DefaultCloudModel,
			AllowLocalByok:         pol.AllowLocalByok,
			AllowCustomProfileText: pol.AllowCustomProfileText,
			MaxReasoningEffort:     pol.MaxReasoningEffort,
			MaxCostTier:            pol.MaxCostTier,
			AppliedPolicyIds:       []string{pol.Id},
		},
	}
	writeJSONResp(w, http.StatusOK, cat)
}

func (f *fakeModelsServer) handleListProfiles(w http.ResponseWriter) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := make([]gen.ModelProfile, 0, len(f.profiles))
	for _, p := range f.profiles {
		items = append(items, p)
	}
	writeJSONResp(w, http.StatusOK, gen.ModelProfileList{Items: items})
}

func (f *fakeModelsServer) handleGetProfile(w http.ResponseWriter, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.profiles[id]
	if !ok {
		writeProblem(w, http.StatusNotFound, "not_found", "profile not found")
		return
	}
	writeJSONResp(w, http.StatusOK, p)
}

func (f *fakeModelsServer) handleCreateProfile(w http.ResponseWriter, rawBody []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.forbidNext {
		f.forbidNext = false
		detail := "forbidden for member role"
		if f.leakSecret != "" {
			detail = fmt.Sprintf("forbidden token=%s byok=%s user=owner@acme.test", f.leakSecret, testBYOKSecret)
		}
		writeProblem(w, http.StatusForbidden, "forbidden", detail)
		return
	}
	if f.conflictNext {
		f.conflictNext = false
		writeProblem(w, http.StatusConflict, "conflict", "slug already exists")
		return
	}

	var req gen.CreateModelProfileRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeProblem(w, http.StatusBadRequest, "bad_request", "invalid json")
		return
	}
	f.nextProfSeq++
	id := fmt.Sprintf("01J00000000000000000000C%02d", f.nextProfSeq)
	effort := gen.ModelReasoningEffortAuto
	if req.DefaultReasoningEffort != nil {
		effort = *req.DefaultReasoningEffort
	}
	now := time.Date(2026, 12, 10, 15, 5, 0, 0, time.UTC)
	prof := gen.ModelProfile{
		Id:                     id,
		Scope:                  req.Scope,
		BotId:                  req.BotId,
		Slug:                   req.Slug,
		Name:                   req.Name,
		Description:            req.Description,
		Instructions:           req.Instructions,
		FallbackModelRef:       req.FallbackModelRef,
		DefaultReasoningEffort: effort,
		IsDefault:              req.IsDefault != nil && *req.IsDefault,
		LockedByOrg:            req.LockedByOrg != nil && *req.LockedByOrg,
		Version:                1,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	f.profiles[id] = prof
	writeJSONResp(w, http.StatusCreated, prof)
}

func (f *fakeModelsServer) handleUpdateProfile(w http.ResponseWriter, id string, rawBody []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.profiles[id]
	if !ok {
		writeProblem(w, http.StatusNotFound, "not_found", "profile not found")
		return
	}
	var req gen.UpdateModelProfileRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeProblem(w, http.StatusBadRequest, "bad_request", "invalid json")
		return
	}
	if req.Version != p.Version {
		detail := fmt.Sprintf("stale version %d != %d", req.Version, p.Version)
		if f.leakSecret != "" {
			detail += " Bearer " + f.leakSecret
		}
		writeProblem(w, http.StatusConflict, "version_conflict", detail)
		return
	}
	if req.Name != nil {
		p.Name = *req.Name
	}
	if req.Instructions != nil {
		p.Instructions = *req.Instructions
	}
	if req.FallbackModelRef != nil {
		p.FallbackModelRef = *req.FallbackModelRef
	}
	if req.DefaultReasoningEffort != nil {
		p.DefaultReasoningEffort = *req.DefaultReasoningEffort
	}
	p.Version++
	f.profiles[id] = p
	writeJSONResp(w, http.StatusOK, p)
}

func (f *fakeModelsServer) handleDeleteProfile(w http.ResponseWriter, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conflictNext {
		f.conflictNext = false
		writeProblem(w, http.StatusConflict, "profile_in_use", "profile referenced by active policy")
		return
	}
	if _, ok := f.profiles[id]; !ok {
		writeProblem(w, http.StatusNotFound, "not_found", "profile not found")
		return
	}
	delete(f.profiles, id)
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeModelsServer) handleTestProfile(w http.ResponseWriter, rawBody []byte) {
	var req gen.TestModelProfileRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeProblem(w, http.StatusBadRequest, "bad_request", "invalid json")
		return
	}
	latency := int32(18)
	complexity := gen.ModelComplexityExpert
	rationale := "Matched Adaptive NEON with high effort for complex architecture prompt."
	dec := gen.SelectDecision{
		SelectionId:     "01J00000000000000000000S01",
		ModeRequested:   gen.ModelRoutingModeProfile,
		ProfileId:       req.ProfileId,
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ProviderScope:   gen.ModelProviderScopeCloud,
		Provider:        strPtr("google"),
		ModelId:         strPtr("gemini-4-neon"),
		ReasoningEffort: gen.ModelReasoningEffortHigh,
		Complexity:      &complexity,
		RationaleShort:  &rationale,
		DecisionSource:  gen.ModelDecisionSourceRouterFast,
		RouterLatencyMs: &latency,
		Staged:          false,
	}
	writeJSONResp(w, http.StatusOK, dec)
}

func (f *fakeModelsServer) handleGetPolicy(w http.ResponseWriter) {
	f.mu.Lock()
	pol := f.policy
	items := append([]gen.AccountModelPolicy(nil), f.policyItems...)
	f.mu.Unlock()
	writeJSONResp(w, http.StatusOK, gen.AccountModelPolicyBundle{
		DefaultPolicy: &pol,
		Items:         items,
	})
}

func (f *fakeModelsServer) handlePutPolicy(w http.ResponseWriter, rawBody []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var req gen.PutAccountModelPolicyRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeProblem(w, http.StatusBadRequest, "bad_request", "invalid json")
		return
	}
	f.policy.LockMode = req.LockMode
	if req.AllowedModes != nil {
		f.policy.AllowedModes = *req.AllowedModes
	} else if req.LockMode == gen.ModelLockModeCloudAutoOnly {
		f.policy.AllowedModes = []gen.ModelRoutingMode{gen.ModelRoutingModeCloud}
	}
	if req.AllowLocalByok != nil {
		f.policy.AllowLocalByok = *req.AllowLocalByok
	} else if req.LockMode == gen.ModelLockModeCloudAutoOnly {
		f.policy.AllowLocalByok = false
	}
	if req.AllowCustomProfileText != nil {
		f.policy.AllowCustomProfileText = *req.AllowCustomProfileText
	} else if req.LockMode == gen.ModelLockModeCloudAutoOnly {
		f.policy.AllowCustomProfileText = false
	}
	if req.MaxReasoningEffort != nil {
		f.policy.MaxReasoningEffort = *req.MaxReasoningEffort
	}
	if req.LockedProfileId != nil {
		f.policy.LockedProfileId = req.LockedProfileId
	}
	if req.DefaultCloudModel != nil {
		if strings.TrimSpace(*req.DefaultCloudModel) == "" {
			f.policy.DefaultCloudModel = nil
		} else {
			v := strings.TrimSpace(*req.DefaultCloudModel)
			f.policy.DefaultCloudModel = &v
		}
	}
	f.policy.Version++
	f.policyItems = []gen.AccountModelPolicy{f.policy}
	writeJSONResp(w, http.StatusOK, f.policy)
}

func (f *fakeModelsServer) handleGetEffectivePolicy(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	pol := f.policy
	f.mu.Unlock()
	var botPtr, rolePtr *string
	if b := r.URL.Query().Get("bot_id"); b != "" {
		botPtr = &b
	}
	if rn := r.URL.Query().Get("role_name"); rn != "" {
		rolePtr = &rn
	}
	writeJSONResp(w, http.StatusOK, gen.EffectiveModelPolicy{
		BotId:                  botPtr,
		RoleName:               rolePtr,
		LockMode:               pol.LockMode,
		AllowedModes:           pol.AllowedModes,
		DefaultCloudModel:      pol.DefaultCloudModel,
		LockedProfileId:        pol.LockedProfileId,
		AllowLocalByok:         pol.AllowLocalByok,
		AllowCustomProfileText: pol.AllowCustomProfileText,
		MaxReasoningEffort:     pol.MaxReasoningEffort,
		MaxCostTier:            pol.MaxCostTier,
		AppliedPolicyIds:       []string{pol.Id},
	})
}

func (f *fakeModelsServer) handleSelectRunModel(w http.ResponseWriter, rawBody []byte) {
	f.mu.Lock()
	pol := f.policy
	f.mu.Unlock()

	var req gen.SelectRunModelRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeProblem(w, http.StatusBadRequest, "bad_request", "invalid json")
		return
	}
	mode := gen.ModelSelectionModeCloud
	if req.Selection != nil && req.Selection.Mode != "" {
		mode = req.Selection.Mode
	}
	if pol.LockMode == gen.ModelLockModeCloudAutoOnly && req.Selection != nil && mode != gen.ModelSelectionModeCloud {
		writeProblem(w, http.StatusForbidden, "model_policy_violation", "account locked to cloud_auto_only")
		return
	}
	if pol.LockMode == gen.ModelLockModeProfileLocked && req.Selection != nil && mode != gen.ModelSelectionModeProfile {
		writeProblem(w, http.StatusForbidden, "model_policy_violation", "account locked to profile_locked")
		return
	}

	target := "cloud:google/gemini-4-neon"
	scope := gen.ModelProviderScopeCloud
	if req.Selection != nil && req.Selection.ModelRef != nil && *req.Selection.ModelRef != "" {
		target = *req.Selection.ModelRef
		if strings.HasPrefix(target, "local:") {
			scope = gen.ModelProviderScopeLocal
		}
	}
	staged := req.StagePrompt != nil && *req.StagePrompt
	convID := "01J00000000000000000000C10"
	if req.ConversationId != nil && *req.ConversationId != "" {
		convID = *req.ConversationId
	}
	dec := gen.SelectDecision{
		SelectionId:     "01J00000000000000000000S10",
		ConversationId:  &convID,
		ModeRequested:   gen.ModelRoutingMode(mode),
		ResolvedTarget:  target,
		ProviderScope:   scope,
		ReasoningEffort: gen.ModelReasoningEffortMedium,
		DecisionSource:  gen.ModelDecisionSourceRouterFast,
		Staged:          staged,
	}
	writeJSONResp(w, http.StatusOK, dec)
}

func writeJSONResp(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeProblem(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(gen.Problem{
		Type:   "https://hugo.localtest.me/problems/" + code,
		Title:  code,
		Status: status,
		Code:   code,
		Detail: &detail,
	})
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

func runModelsCLI(t *testing.T, cloudURL, token string, args ...string) (string, string, int, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	opts := &core.Options{
		Cloud: cloudURL,
		Token: token,
	}
	deps := &core.Deps{
		Stdout:  &stdout,
		Stderr:  &stderr,
		Env:     map[string]string{},
		Options: opts,
		IdempotencyKeyFn: func() string {
			return "idem-auto-test-key"
		},
	}

	root := &cobra.Command{
		Use:                "hugo",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
	}
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.PersistentFlags().StringVar(&opts.Cloud, "cloud", opts.Cloud, "")
	root.PersistentFlags().BoolVar(&opts.JSON, "json", false, "")
	root.PersistentFlags().StringVar(&opts.Token, "token", opts.Token, "")
	root.AddCommand(NewCommand(deps))
	root.SetArgs(append([]string{"models"}, args...))

	err := root.ExecuteContext(context.Background())
	if err == nil {
		return stdout.String(), stderr.String(), 0, nil
	}
	var exitErr *core.ExitError
	if errors.As(err, &exitErr) {
		if exitErr.Msg != "" {
			_, _ = fmt.Fprintf(&stderr, "hugo: %s\n", exitErr.Msg)
		}
		return stdout.String(), stderr.String(), exitErr.Code, err
	}
	var usageErr *core.UsageError
	if errors.As(err, &usageErr) {
		_, _ = fmt.Fprintf(&stderr, "hugo: %s\n", usageErr.Msg)
		return stdout.String(), stderr.String(), 2, err
	}
	_, _ = fmt.Fprintf(&stderr, "hugo: %s\n", err.Error())
	return stdout.String(), stderr.String(), 1, err
}

func TestAC1_ModelsCatalogPlainAndJSON(t *testing.T) {
	fs, srv := newFakeModelsServer(t)

	// JSON output with --bot filter
	out, errOut, code, err := runModelsCLI(t, srv.URL, testBearerToken, "catalog", "--bot", testBotID, "--json")
	if code != 0 || err != nil {
		t.Fatalf("catalog --json exit=%d err=%v stderr=%s", code, err, errOut)
	}
	var cat gen.SelectableModelCatalog
	if uErr := json.Unmarshal([]byte(out), &cat); uErr != nil {
		t.Fatalf("unmarshal catalog json: %v\nraw=%s", uErr, out)
	}
	if cat.EffectivePolicy.LockMode != gen.ModelLockModeCurated {
		t.Fatalf("lock_mode = %q, want curated", cat.EffectivePolicy.LockMode)
	}
	if len(cat.Items) != 2 {
		t.Fatalf("items len = %d, want 2 (cloud + local)", len(cat.Items))
	}
	if cat.Items[0].ModelRef != "cloud:google/gemini-4-neon" || cat.Items[1].ModelRef != "local:ollama/llama3:8b" {
		t.Fatalf("unexpected model refs: %+v", cat.Items)
	}
	req := fs.lastRequest()
	if !strings.Contains(req.Query, "bot_id="+testBotID) {
		t.Fatalf("expected bot_id query param, got %q", req.Query)
	}
	if req.Authorization != "Bearer "+testBearerToken {
		t.Fatalf("expected Authorization header to be sent")
	}

	// Plain output shows active policy lock banner + cloud:* and local:* entries
	out, errOut, code, err = runModelsCLI(t, srv.URL, testBearerToken, "catalog")
	if code != 0 || err != nil {
		t.Fatalf("catalog plain exit=%d err=%v stderr=%s", code, err, errOut)
	}
	for _, want := range []string{"Policy: lock_mode=curated", "cloud:google/gemini-4-neon", "local:ollama/llama3:8b"} {
		if !strings.Contains(out, want) {
			t.Fatalf("catalog plain output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, testBearerToken) || strings.Contains(errOut, testBearerToken) {
		t.Fatalf("bearer token leaked in catalog output")
	}
}

func TestAC2_ModelsProfilesCRUDTestAndProblemErrors(t *testing.T) {
	fs, srv := newFakeModelsServer(t)

	// 1. Create profile with explicit Idempotency-Key
	out, errOut, code, err := runModelsCLI(t, srv.URL, testBearerToken,
		"profiles", "create",
		"--scope", "bot",
		"--bot", testBotID,
		"--name", "Tiered Haiku NEON Opus",
		"--instructions", "use haiku for easy, neon for med-large, and opus for anything above",
		"--fallback", "cloud:google/gemini-4-neon",
		"--idempotency-key", "idem-create-001",
		"--json",
	)
	if code != 0 || err != nil {
		t.Fatalf("profiles create exit=%d err=%v stderr=%s", code, err, errOut)
	}
	var created gen.ModelProfile
	if uErr := json.Unmarshal([]byte(out), &created); uErr != nil {
		t.Fatalf("decode created profile: %v", uErr)
	}
	if created.Id == "" || created.Scope != gen.ModelProfileScopeBot || created.Slug != "tiered-haiku-neon-opus" {
		t.Fatalf("unexpected created profile: %+v", created)
	}
	if got := fs.lastRequest().IdempotencyKey; got != "idem-create-001" {
		t.Fatalf("create Idempotency-Key = %q, want idem-create-001", got)
	}

	// 2. List profiles
	out, errOut, code, err = runModelsCLI(t, srv.URL, testBearerToken, "profiles", "list")
	if code != 0 || err != nil {
		t.Fatalf("profiles list exit=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, "Adaptive NEON") || !strings.Contains(out, "Tiered Haiku NEON Opus") {
		t.Fatalf("profiles list output missing profiles:\n%s", out)
	}

	// 3. Get profile
	out, errOut, code, err = runModelsCLI(t, srv.URL, testBearerToken, "profiles", "get", created.Id)
	if code != 0 || err != nil {
		t.Fatalf("profiles get exit=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, created.Id) || !strings.Contains(out, "cloud:google/gemini-4-neon") {
		t.Fatalf("profiles get output incomplete:\n%s", out)
	}

	// 4. Update profile with auto Idempotency-Key and valid version
	out, errOut, code, err = runModelsCLI(t, srv.URL, testBearerToken,
		"profiles", "update", created.Id,
		"--version", "1",
		"--instructions", "prefer neon for standard coding",
		"--json",
	)
	if code != 0 || err != nil {
		t.Fatalf("profiles update exit=%d err=%v stderr=%s", code, err, errOut)
	}
	if got := fs.lastRequest().IdempotencyKey; got != "idem-auto-test-key" {
		t.Fatalf("update Idempotency-Key = %q, want idem-auto-test-key", got)
	}
	var updated gen.ModelProfile
	if uErr := json.Unmarshal([]byte(out), &updated); uErr != nil {
		t.Fatalf("decode updated profile: %v", uErr)
	}
	if updated.Version != 2 {
		t.Fatalf("updated version = %d, want 2", updated.Version)
	}

	// 5. Update with stale version -> 409 problem+json without token leakage
	fs.mu.Lock()
	fs.leakSecret = testOpaqueToken
	fs.mu.Unlock()
	out, errOut, code, _ = runModelsCLI(t, srv.URL, testOpaqueToken,
		"profiles", "update", created.Id,
		"--version", "1",
		"--instructions", "stale update",
	)
	if code != 1 {
		t.Fatalf("stale update exit=%d, want 1", code)
	}
	if !strings.Contains(errOut, "HTTP 409") || !strings.Contains(errOut, "version_conflict") {
		t.Fatalf("expected 409 version_conflict in stderr, got: %q", errOut)
	}
	if strings.Contains(out+errOut, testOpaqueToken) {
		t.Fatalf("opaque bearer token leaked in 409 error: %q", errOut)
	}

	// 6. Create forbidden -> 403 problem+json with token, BYOK secret, and email scrubbed
	fs.mu.Lock()
	fs.forbidNext = true
	fs.leakSecret = testBearerToken
	fs.mu.Unlock()
	out, errOut, code, _ = runModelsCLI(t, srv.URL, testBearerToken,
		"profiles", "create",
		"--scope", "account",
		"--name", "Admin Only",
		"--instructions", "use opus",
		"--fallback", "cloud:anthropic/claude-opus-4-6",
	)
	if code != 1 {
		t.Fatalf("forbidden create exit=%d, want 1", code)
	}
	if !strings.Contains(errOut, "HTTP 403") || !strings.Contains(errOut, "forbidden") {
		t.Fatalf("expected 403 forbidden in stderr, got: %q", errOut)
	}
	for _, secret := range []string{testBearerToken, testBYOKSecret, "owner@acme.test"} {
		if strings.Contains(out+errOut, secret) {
			t.Fatalf("sensitive string %q leaked in 403 output: %q", secret, errOut)
		}
	}

	// 7. Test profile dry-run
	out, errOut, code, err = runModelsCLI(t, srv.URL, testBearerToken,
		"profiles", "test",
		"--profile", created.Id,
		"--prompt", "Design a distributed consensus engine",
		"--json",
	)
	if code != 0 || err != nil {
		t.Fatalf("profiles test exit=%d err=%v stderr=%s", code, err, errOut)
	}
	var dec gen.SelectDecision
	if uErr := json.Unmarshal([]byte(out), &dec); uErr != nil {
		t.Fatalf("decode test decision: %v", uErr)
	}
	if dec.ResolvedTarget != "cloud:google/gemini-4-neon" || dec.ReasoningEffort != gen.ModelReasoningEffortHigh {
		t.Fatalf("unexpected test decision: %+v", dec)
	}

	// 8. Delete profile
	out, errOut, code, err = runModelsCLI(t, srv.URL, testBearerToken, "profiles", "delete", created.Id)
	if code != 0 || err != nil {
		t.Fatalf("profiles delete exit=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, "Deleted model profile "+created.Id) {
		t.Fatalf("unexpected delete output: %q", out)
	}
}

func TestAC3_ModelsPolicyAndSelectEnforcement(t *testing.T) {
	fs, srv := newFakeModelsServer(t)

	// 1. Policy get
	out, errOut, code, err := runModelsCLI(t, srv.URL, testBearerToken, "policy", "get")
	if code != 0 || err != nil {
		t.Fatalf("policy get exit=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, "Lock Mode:") || !strings.Contains(out, "curated") {
		t.Fatalf("unexpected policy get output:\n%s", out)
	}

	// 2. Policy effective with --bot and --role
	out, errOut, code, err = runModelsCLI(t, srv.URL, testBearerToken, "policy", "effective", "--bot", testBotID, "--role", "member", "--json")
	if code != 0 || err != nil {
		t.Fatalf("policy effective exit=%d err=%v stderr=%s", code, err, errOut)
	}
	var eff gen.EffectiveModelPolicy
	if uErr := json.Unmarshal([]byte(out), &eff); uErr != nil {
		t.Fatalf("decode effective policy: %v", uErr)
	}
	if eff.BotId == nil || *eff.BotId != testBotID || eff.RoleName == nil || *eff.RoleName != "member" {
		t.Fatalf("unexpected effective policy: %+v", eff)
	}

	// 3. Select dry-run in manual mode while curated allows it
	out, errOut, code, err = runModelsCLI(t, srv.URL, testBearerToken,
		"select",
		"--bot", testBotID,
		"--mode", "manual",
		"--model", "local:ollama/llama3:8b",
		"--prompt", "Summarize this diff",
		"--dry-run",
		"--idempotency-key", "idem-sel-001",
		"--json",
	)
	if code != 0 || err != nil {
		t.Fatalf("select dry-run exit=%d err=%v stderr=%s", code, err, errOut)
	}
	var dec gen.SelectDecision
	if uErr := json.Unmarshal([]byte(out), &dec); uErr != nil {
		t.Fatalf("decode select decision: %v", uErr)
	}
	if dec.ResolvedTarget != "local:ollama/llama3:8b" || dec.Staged {
		t.Fatalf("unexpected dry-run select decision: %+v", dec)
	}
	if got := fs.lastRequest().IdempotencyKey; got != "idem-sel-001" {
		t.Fatalf("select Idempotency-Key = %q, want idem-sel-001", got)
	}

	// 4. Policy set --lock-mode cloud_auto_only
	out, errOut, code, err = runModelsCLI(t, srv.URL, testBearerToken,
		"policy", "set",
		"--lock-mode", "cloud_auto_only",
		"--allow-local=false",
		"--allow-custom-text=false",
		"--max-effort", "high",
		"--allowed-modes", "cloud",
		"--idempotency-key", "idem-pol-001",
	)
	if code != 0 || err != nil {
		t.Fatalf("policy set exit=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, "cloud_auto_only") {
		t.Fatalf("expected cloud_auto_only in policy set output:\n%s", out)
	}
	if got := fs.lastRequest().IdempotencyKey; got != "idem-pol-001" {
		t.Fatalf("policy set Idempotency-Key = %q, want idem-pol-001", got)
	}

	// 5. Select --mode manual now returns 403 model_policy_violation with non-zero exit
	out, errOut, code, _ = runModelsCLI(t, srv.URL, testBearerToken,
		"select",
		"--bot", testBotID,
		"--mode", "manual",
		"--model", "cloud:anthropic/claude-opus-4-6",
	)
	if code != 1 {
		t.Fatalf("select under cloud_auto_only exit=%d, want 1", code)
	}
	if !strings.Contains(errOut, "HTTP 403") || !strings.Contains(errOut, "model_policy_violation") {
		t.Fatalf("expected 403 model_policy_violation in stderr, got: %q", errOut)
	}
	if strings.Contains(out+errOut, testBearerToken) {
		t.Fatalf("bearer token leaked in select error: %q", errOut)
	}

	// 6. Select --mode cloud still succeeds under cloud_auto_only
	out, errOut, code, err = runModelsCLI(t, srv.URL, testBearerToken,
		"select",
		"--bot", testBotID,
		"--mode", "cloud",
		"--prompt", "Hello atlas",
	)
	if code != 0 || err != nil {
		t.Fatalf("select cloud under lockdown exit=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, "cloud:google/gemini-4-neon") || !strings.Contains(out, "Staged:") {
		t.Fatalf("unexpected select plain output:\n%s", out)
	}
}

func TestAC4_SelectionFlagsHelpersAndUsageValidation(t *testing.T) {
	// 1. Unset flags return (nil, nil)
	var unset SelectionFlags
	if unset.IsSet() {
		t.Fatalf("empty SelectionFlags should not report IsSet()")
	}
	sel, err := unset.Build()
	if err != nil || sel != nil {
		t.Fatalf("empty Build() = (%+v, %v), want (nil, nil)", sel, err)
	}

	// 2. Bind onto a pflag.FlagSet and parse --model-mode, --profile, --profile-text, --model, --reasoning-effort
	var bound SelectionFlags
	fs := pflag.NewFlagSet("chat", pflag.ContinueOnError)
	bound.Bind(fs)
	if err := fs.Parse([]string{"--model-mode", "profile", "--profile", testProfileID, "--reasoning-effort", "high"}); err != nil {
		t.Fatalf("parse profile flags: %v", err)
	}
	if !bound.IsSet() {
		t.Fatalf("bound flags should report IsSet()")
	}
	sel, err = bound.Build()
	if err != nil {
		t.Fatalf("Build profile flags: %v", err)
	}
	if sel.Mode != gen.ModelSelectionModeProfile || sel.ProfileId == nil || *sel.ProfileId != testProfileID || sel.ReasoningEffort == nil || *sel.ReasoningEffort != gen.ModelSelectionReasoningEffortHigh {
		t.Fatalf("unexpected profile selection: %+v", sel)
	}

	// 3. Inferred manual mode with canonical local:* ref
	manual := SelectionFlags{ModelRef: "local:ollama/qwen3-coder:32b"}
	sel, err = manual.Build()
	if err != nil {
		t.Fatalf("Build manual local ref: %v", err)
	}
	if sel.Mode != gen.ModelSelectionModeManual || sel.ModelRef == nil || *sel.ModelRef != "local:ollama/qwen3-coder:32b" {
		t.Fatalf("unexpected manual selection: %+v", sel)
	}

	// 4. Reject mutually exclusive --profile and --profile-text
	both := SelectionFlags{Mode: "profile", ProfileID: testProfileID, ProfileText: "use haiku"}
	if _, err := both.Build(); err == nil {
		t.Fatalf("expected error for mutually exclusive --profile and --profile-text")
	}

	// 5. Reject un-namespaced model ref without echoing raw secret-like input (G-024)
	badRef := SelectionFlags{Mode: "manual", ModelRef: testBYOKSecret}
	_, err = badRef.Build()
	if err == nil {
		t.Fatalf("expected error for un-namespaced model ref")
	}
	var usageErr *core.UsageError
	if !errors.As(err, &usageErr) {
		t.Fatalf("expected UsageError, got %T: %v", err, err)
	}
	if strings.Contains(err.Error(), testBYOKSecret) {
		t.Fatalf("UsageError leaked raw argument: %q", err.Error())
	}

	// 6. String() / LogValue() never echoes BYOK secrets
	if strings.Contains(badRef.String(), testBYOKSecret) {
		t.Fatalf("SelectionFlags.String() leaked secret: %q", badRef.String())
	}
	if strings.Contains(badRef.LogValue().String(), testBYOKSecret) {
		t.Fatalf("SelectionFlags.LogValue() leaked secret: %q", badRef.LogValue().String())
	}

	// 7. Usage validation on CLI subcommands returns exit code 2 without echoing bad args
	_, errOut, code, _ := runModelsCLI(t, "http://127.0.0.1:1", testBearerToken, "policy", "set", "--lock-mode", "profile_locked")
	if code != 2 || !strings.Contains(errOut, "--locked-profile") {
		t.Fatalf("expected exit 2 requiring --locked-profile, got code=%d stderr=%q", code, errOut)
	}
	_, errOut, code, _ = runModelsCLI(t, "http://127.0.0.1:1", testBearerToken, "select")
	if code != 2 || !strings.Contains(errOut, "--bot") {
		t.Fatalf("expected exit 2 requiring --bot, got code=%d stderr=%q", code, errOut)
	}
}

func TestBugbot1_SelectionFlagsRedactsSecretsInLogAndString(t *testing.T) {
	secrets := []string{
		testOpaqueToken,
		testBearerToken,
		testBYOKSecret,
		"Bearer " + testOpaqueToken,
		"owner@acme.test",
		"cloud:openai/" + testBYOKSecret,
		"opaque_provider_key_9f8e7d6c5b4a3210",
	}

	for _, sec := range secrets {
		flags := SelectionFlags{
			Mode:            sec,
			ProfileID:       sec,
			ProfileText:     sec,
			ModelRef:        sec,
			ReasoningEffort: sec,
		}
		strOut := flags.String()
		logOut := flags.LogValue().String()
		for _, out := range []string{strOut, logOut} {
			if strings.Contains(out, sec) {
				t.Fatalf("secret %q leaked into output: %q", sec, out)
			}
			if strings.Contains(out, testBYOKSecret) || strings.Contains(out, testOpaqueToken) || strings.Contains(out, testBearerToken) || strings.Contains(out, "owner@acme.test") {
				t.Fatalf("sensitive material leaked into output: %q", out)
			}
			if !strings.Contains(out, "[REDACTED]") {
				t.Fatalf("expected [REDACTED] placeholder for secret %q, got: %q", sec, out)
			}
		}
	}

	// Valid allowlisted values and canonical ULID / cloud: / local: refs remain visible
	validCloud := SelectionFlags{
		Mode:            "profile",
		ProfileID:       testProfileID,
		ProfileText:     "never print raw instructions",
		ModelRef:        "cloud:google/gemini-4-neon",
		ReasoningEffort: "high",
	}
	for _, out := range []string{validCloud.String(), validCloud.LogValue().String()} {
		for _, want := range []string{"profile", testProfileID, "cloud:google/gemini-4-neon", "high"} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected valid field %q preserved in %q", want, out)
			}
		}
		if strings.Contains(out, "never print raw instructions") {
			t.Fatalf("raw ProfileText must never appear in %q", out)
		}
	}

	validLocal := SelectionFlags{
		Mode:            "manual",
		ModelRef:        "local:ollama/qwen3-coder:32b",
		ReasoningEffort: "auto",
	}
	for _, out := range []string{validLocal.String(), validLocal.LogValue().String()} {
		if !strings.Contains(out, "local:ollama/qwen3-coder:32b") || !strings.Contains(out, "manual") || !strings.Contains(out, "auto") {
			t.Fatalf("expected valid local ref preserved in %q", out)
		}
	}
}

func TestBugbot2_SelectOmitsSelectionWhenUnsetAndRejectsEffortWithoutMode(t *testing.T) {
	fs, srv := newFakeModelsServer(t)

	// Switch org policy to profile_locked (which forbids explicit mode: cloud)
	_, errOut, code, err := runModelsCLI(t, srv.URL, testBearerToken,
		"policy", "set",
		"--lock-mode", "profile_locked",
		"--locked-profile", testProfileID,
		"--allowed-modes", "profile",
	)
	if code != 0 || err != nil {
		t.Fatalf("policy set profile_locked exit=%d err=%v stderr=%s", code, err, errOut)
	}

	// 1. `hugo models select --bot <id> --prompt "..."` with no selection flags omits `selection`
	// so server precedence (conversation -> bot -> policy) applies and does NOT fail with 403.
	out, errOut, code, err := runModelsCLI(t, srv.URL, testBearerToken,
		"select",
		"--bot", testBotID,
		"--prompt", "Use default precedence",
		"--dry-run",
		"--json",
	)
	if code != 0 || err != nil {
		t.Fatalf("select without flags under profile_locked exit=%d err=%v stderr=%s", code, err, errOut)
	}
	req := fs.lastRequest()
	if _, hasSelection := req.Body["selection"]; hasSelection {
		t.Fatalf("expected omitted selection field in request body, got: %+v", req.Body)
	}
	var dec gen.SelectDecision
	if uErr := json.Unmarshal([]byte(out), &dec); uErr != nil {
		t.Fatalf("decode select decision: %v", uErr)
	}

	// 2. Passing ONLY --effort without --mode/--profile/--profile-text/--model returns exit 2
	// rather than silently forcing mode=cloud.
	reqCountBefore := len(fs.requests)
	_, errOut, code, _ = runModelsCLI(t, srv.URL, testBearerToken,
		"select",
		"--bot", testBotID,
		"--effort", "high",
	)
	if code != 2 {
		t.Fatalf("select --effort without mode exit=%d, want 2; stderr=%q", code, errOut)
	}
	if len(fs.requests) != reqCountBefore {
		t.Fatalf("expected zero HTTP calls when --effort is supplied without mode")
	}

	// 3. SelectionFlags with only ReasoningEffort also returns UsageError instead of forcing cloud
	onlyEffort := SelectionFlags{ReasoningEffort: "high"}
	_, err = onlyEffort.Build()
	var usageErr *core.UsageError
	if !errors.As(err, &usageErr) {
		t.Fatalf("expected UsageError for ReasoningEffort without mode, got %T: %v", err, err)
	}
}

func TestBugbot3_PolicySetDefaultCloudModelValidationAndClearing(t *testing.T) {
	fs, srv := newFakeModelsServer(t)

	// 1. Reject local:* ref client-side with exit code 2 and zero HTTP requests
	reqCountBefore := len(fs.requests)
	_, errOut, code, _ := runModelsCLI(t, srv.URL, testBearerToken,
		"policy", "set",
		"--lock-mode", "curated",
		"--default-cloud-model", "local:ollama/llama3:8b",
	)
	if code != 2 {
		t.Fatalf("policy set --default-cloud-model local:* exit=%d, want 2; stderr=%q", code, errOut)
	}
	if !strings.Contains(errOut, "cloud:<provider>/<model>") {
		t.Fatalf("expected cloud namespace error in stderr, got: %q", errOut)
	}
	if strings.Contains(errOut, "local:ollama/llama3:8b") {
		t.Fatalf("UsageError must not echo raw arg: %q", errOut)
	}
	if len(fs.requests) != reqCountBefore {
		t.Fatalf("expected zero HTTP calls when --default-cloud-model uses local:*")
	}

	// 2. Accept valid cloud:* model ref
	out, errOut, code, err := runModelsCLI(t, srv.URL, testBearerToken,
		"policy", "set",
		"--lock-mode", "curated",
		"--default-cloud-model", "cloud:anthropic/claude-sonnet-4-5",
		"--json",
	)
	if code != 0 || err != nil {
		t.Fatalf("policy set valid cloud default exit=%d err=%v stderr=%s", code, err, errOut)
	}
	var updated gen.AccountModelPolicy
	if uErr := json.Unmarshal([]byte(out), &updated); uErr != nil {
		t.Fatalf("decode updated policy: %v", uErr)
	}
	if updated.DefaultCloudModel == nil || *updated.DefaultCloudModel != "cloud:anthropic/claude-sonnet-4-5" {
		t.Fatalf("unexpected default_cloud_model: %+v", updated.DefaultCloudModel)
	}

	// 3. Allow clearing with --default-cloud-model ""
	out, errOut, code, err = runModelsCLI(t, srv.URL, testBearerToken,
		"policy", "set",
		"--lock-mode", "curated",
		"--default-cloud-model", "",
		"--json",
	)
	if code != 0 || err != nil {
		t.Fatalf("policy set clear default_cloud_model exit=%d err=%v stderr=%s", code, err, errOut)
	}
	req := fs.lastRequest()
	rawDCM, hasKey := req.Body["default_cloud_model"]
	if !hasKey || rawDCM != "" {
		t.Fatalf("expected explicit empty default_cloud_model in PUT body, got: %+v", req.Body)
	}
	var cleared gen.AccountModelPolicy
	if uErr := json.Unmarshal([]byte(out), &cleared); uErr != nil {
		t.Fatalf("decode cleared policy: %v", uErr)
	}
	if cleared.DefaultCloudModel != nil {
		t.Fatalf("expected cleared DefaultCloudModel == nil, got %q", *cleared.DefaultCloudModel)
	}
}
