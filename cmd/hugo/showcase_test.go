package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	showcaseapi "github.com/hugo-ai/hugo/internal/cloud/api/showcase"
	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	rostershowcase "github.com/hugo-ai/hugo/internal/roster/showcase"
)

const showcaseTestToken = "showcase-cli-test-token-9f8e"

type recordedCall struct {
	Method, Path, IdempotencyKey, Authorization string
	Body                                        map[string]any
}

type showcaseStubAPI struct {
	mu    sync.Mutex
	calls []recordedCall
	next  int
}

func (s *showcaseStubAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	s.mu.Lock()
	s.calls = append(s.calls, recordedCall{
		Method: r.Method, Path: r.URL.Path,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
		Authorization:  r.Header.Get("Authorization"),
		Body:           body,
	})
	s.next++
	id := fmt.Sprintf("01J0SHWCASECLI00000000%04d", s.next)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodPut {
		_, _ = w.Write([]byte(`{"items":[]}`))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
}

func newShowcaseCLIServer(t *testing.T) (*httptest.Server, *showcaseStubAPI) {
	t.Helper()
	cat, err := rostershowcase.Default()
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	integrations, err := intcatalog.New()
	if err != nil {
		t.Fatalf("integrations: %v", err)
	}
	h, err := showcaseapi.NewHandler(showcaseapi.Config{Catalog: cat, Integrations: integrations})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	showcaseRoutes := gen.HandlerFromMux(showcaseapi.WrapServer(gen.Unimplemented{}, h), chi.NewRouter())
	stub := &showcaseStubAPI{}
	mux := http.NewServeMux()
	mux.Handle("/api/v1/showcase-templates", showcaseRoutes)
	mux.Handle("/api/v1/showcase-templates/", showcaseRoutes)
	mux.Handle("/", stub)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, stub
}

func runShowcaseCLI(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	full := append([]string{"--cloud", srv.URL, "--token", showcaseTestToken}, args...)
	code := run(context.Background(), full, &out, &errBuf, map[string]string{})
	return code, out.String(), errBuf.String()
}

// TestAC1_ShowcaseCLIListShowPlanAndCreate drives `hugo showcase` end to end:
// list/show/plan read the real handler, and create applies the rendered plan
// in order with bound ids, scoped Idempotency-Keys and the caller's token.
func TestAC1_ShowcaseCLIListShowPlanAndCreate(t *testing.T) {
	srv, stub := newShowcaseCLIServer(t)

	code, out, errOut := runShowcaseCLI(t, srv, "showcase", "list")
	if code != 0 || !strings.Contains(out, "ID") || !strings.Contains(out, "founder-ops") || !strings.Contains(out, "home-morning") {
		t.Fatalf("list exit=%d out=%q err=%q", code, out, errOut)
	}
	code, out, _ = runShowcaseCLI(t, srv, "--json", "showcase", "list", "--realm", "at_home")
	var list struct {
		Items []gen.ShowcaseTemplateSummary `json:"items"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &list) != nil || len(list.Items) == 0 {
		t.Fatalf("list --json exit=%d out=%q", code, out)
	}
	for _, it := range list.Items {
		if it.Realm != "at_home" {
			t.Errorf("realm filter leaked %s", it.Id)
		}
	}
	if code, _, _ := runShowcaseCLI(t, srv, "showcase", "list", "--realm", "at_school"); code != 2 {
		t.Errorf("invalid realm exit=%d, want 2", code)
	}

	code, out, _ = runShowcaseCLI(t, srv, "showcase", "show", "work-expenses")
	if code != 0 || !strings.Contains(out, "tool ") || !strings.Contains(out, "routine ") {
		t.Fatalf("show exit=%d out=%q", code, out)
	}

	code, out, _ = runShowcaseCLI(t, srv, "--json", "showcase", "plan", "founder-ops", "--var", "churn_alert_count=5", "--var", "alert_channel=#growth")
	var plan rostershowcase.Plan
	if code != 0 || json.Unmarshal([]byte(out), &plan) != nil {
		t.Fatalf("plan exit=%d out=%q", code, out)
	}
	if plan.Variables["churn_alert_count"] != float64(5) || plan.Variables["alert_channel"] != "#growth" {
		t.Fatalf("plan variables = %v", plan.Variables)
	}
	if code, _, _ := runShowcaseCLI(t, srv, "showcase", "plan", "founder-ops", "--var", "no-equals"); code != 2 {
		t.Errorf("malformed --var exit=%d, want 2", code)
	}
	code, _, errOut = runShowcaseCLI(t, srv, "showcase", "plan", "founder-ops", "--var", "churn_alert_count=lots")
	if code == 0 || !strings.Contains(errOut, "422") {
		t.Errorf("mistyped --var exit=%d err=%q, want a 422 failure", code, errOut)
	}
	code, _, errOut = runShowcaseCLI(t, srv, "showcase", "show", "no-such-template")
	if code == 0 || !strings.Contains(errOut, "404") {
		t.Errorf("unknown template exit=%d err=%q", code, errOut)
	}

	code, out, errOut = runShowcaseCLI(t, srv, "--json", "showcase", "create", "builder-pr-squad", "--idempotency-scope", "cli-scope-1")
	if code != 0 {
		t.Fatalf("create exit=%d err=%q", code, errOut)
	}
	var res rostershowcase.Result
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("decode create result: %v (%q)", err, out)
	}
	m := mustShowcase(t, "builder-pr-squad")
	if len(res.Bots) != len(m.Bots) || len(res.Routines) != len(m.Routines) || (m.Channel != nil && res.ChannelID == "") {
		t.Fatalf("create result = %+v", res)
	}

	stub.mu.Lock()
	calls := append([]recordedCall(nil), stub.calls...)
	stub.mu.Unlock()
	if len(calls) == 0 {
		t.Fatalf("no API calls recorded")
	}
	botIDs := map[string]bool{}
	for _, id := range res.Bots {
		botIDs[id] = true
	}
	sawRoutine := false
	for i, c := range calls {
		if c.Authorization != "Bearer "+showcaseTestToken {
			t.Errorf("call %d %s %s without the caller's token", i, c.Method, c.Path)
		}
		if !strings.HasPrefix(c.IdempotencyKey, "cli-scope-1:builder-pr-squad:") {
			t.Errorf("call %d idempotency key = %q", i, c.IdempotencyKey)
		}
		if strings.Contains(fmt.Sprint(c.Body), "{{") {
			t.Errorf("call %d %s sent an unbound reference: %v", i, c.Path, c.Body)
		}
		if strings.HasSuffix(c.Path, "/routines") {
			sawRoutine = true
			botID := strings.TrimSuffix(strings.TrimPrefix(c.Path, "/api/v1/bots/"), "/routines")
			if !botIDs[botID] {
				t.Errorf("routine created on unbound bot %q", botID)
			}
		}
	}
	if calls[0].Path != "/api/v1/bots/import" || !sawRoutine {
		t.Fatalf("unexpected call order: first=%s sawRoutine=%v", calls[0].Path, sawRoutine)
	}
	if strings.Contains(errOut, showcaseTestToken) || strings.Contains(out, showcaseTestToken) {
		t.Fatalf("CLI echoed the bearer token")
	}
}

func mustShowcase(t *testing.T, id string) rostershowcase.Manifest {
	t.Helper()
	cat, err := rostershowcase.Default()
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	m, err := cat.Get(id)
	if err != nil {
		t.Fatalf("Get(%s): %v", id, err)
	}
	return m
}
