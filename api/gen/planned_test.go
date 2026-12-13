package gen

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

type problemResponse struct {
	Type        string `json:"type"`
	Title       string `json:"title"`
	Status      int    `json:"status"`
	Code        string `json:"code"`
	Detail      string `json:"detail"`
	OperationID string `json:"operation_id"`
	Ticket      string `json:"x-ticket"`
}

func TestPlannedRouterMountsAllOpenAPIOperations(t *testing.T) {
	allOps, err := AllOperations()
	if err != nil {
		t.Fatalf("AllOperations() error: %v", err)
	}
	if len(allOps) == 0 {
		t.Fatalf("expected OpenAPI operations, got 0")
	}

	if _, err := PlannedOperations(); err != nil {
		t.Fatalf("PlannedOperations() error: %v", err)
	}

	r := NewPlannedRouter()
	registered := make(map[OperationKey]bool)
	err = chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		registered[OperationKey{Method: strings.ToUpper(method), Path: route}] = true
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk error: %v", err)
	}

	for key, op := range allOps {
		if !registered[key] {
			t.Errorf("OpenAPI operation %s %s (%s) not registered on Chi router", key.Method, key.Path, op.OperationID)
		}
		if op.Status == StatusPlanned && op.Ticket == "" {
			t.Errorf("planned operation %s %s (%s) missing x-ticket", key.Method, key.Path, op.OperationID)
		}
	}
	for key := range registered {
		if _, ok := allOps[key]; !ok {
			t.Errorf("Chi router registered undocumented route %s %s", key.Method, key.Path)
		}
	}
}

func TestPlannedRouterReturns501ProblemJSON(t *testing.T) {
	spec, err := GetSpec()
	if err != nil {
		t.Fatalf("GetSpec() error: %v", err)
	}
	markPlanned := func(path, method, ticket string) {
		pi := spec.Paths.Find(path)
		if pi == nil {
			t.Fatalf("missing path %s in embedded spec", path)
		}
		op := pi.GetOperation(method)
		if op == nil {
			t.Fatalf("missing operation %s %s in embedded spec", method, path)
		}
		if op.Extensions == nil {
			op.Extensions = map[string]any{}
		}
		op.Extensions["x-status"] = StatusPlanned
		op.Extensions["x-ticket"] = ticket
	}
	markPlanned("/api/v1/platform/otel/status", http.MethodGet, "CR-014")
	markPlanned("/api/v1/platform/otel/config", http.MethodPut, "CR-014")
	markPlanned("/api/v1/platform/otel/reload", http.MethodPost, "CR-014")
	markPlanned("/api/v1/platform/bifrost/status", http.MethodGet, "CR-014")
	markPlanned("/api/v1/platform/bifrost/providers/{providerId}/secret", http.MethodPut, "CR-014")

	r := NewPlannedRouter(WithPlannedSpec(spec))

	cases := []struct {
		name         string
		method       string
		target       string
		wantOpID     string
		wantTicketID string
	}{
		{
			name:         "getPlatformOtelStatus",
			method:       http.MethodGet,
			target:       "/api/v1/platform/otel/status",
			wantOpID:     "GetPlatformOtelStatus",
			wantTicketID: "CR-014",
		},
		{
			name:         "putPlatformOtelConfig",
			method:       http.MethodPut,
			target:       "/api/v1/platform/otel/config",
			wantOpID:     "PutPlatformOtelConfig",
			wantTicketID: "CR-014",
		},
		{
			name:         "reloadPlatformOtelConfig",
			method:       http.MethodPost,
			target:       "/api/v1/platform/otel/reload",
			wantOpID:     "ReloadPlatformOtelConfig",
			wantTicketID: "CR-014",
		},
		{
			name:         "getPlatformBifrostStatus",
			method:       http.MethodGet,
			target:       "/api/v1/platform/bifrost/status",
			wantOpID:     "GetPlatformBifrostStatus",
			wantTicketID: "CR-014",
		},
		{
			name:         "putPlatformBifrostProviderSecret_with_path_param",
			method:       http.MethodPut,
			target:       "/api/v1/platform/bifrost/providers/openai/secret",
			wantOpID:     "PutPlatformBifrostProviderSecret",
			wantTicketID: "CR-014",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.target, nil)
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusNotImplemented {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusNotImplemented, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); ct != ProblemContentType {
				t.Errorf("Content-Type = %q, want %q", ct, ProblemContentType)
			}
			if got := rec.Header().Get("X-Ticket"); got != tc.wantTicketID {
				t.Errorf("X-Ticket header = %q, want %q", got, tc.wantTicketID)
			}

			var prob problemResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal problem body: %v\nbody=%s", err, rec.Body.String())
			}
			if prob.Status != http.StatusNotImplemented {
				t.Errorf("problem.status = %d, want 501", prob.Status)
			}
			if prob.Code != CodeNotImplemented {
				t.Errorf("problem.code = %q, want %q", prob.Code, CodeNotImplemented)
			}
			if prob.Type != "about:blank" {
				t.Errorf("problem.type = %q, want %q", prob.Type, "about:blank")
			}
			if prob.OperationID != tc.wantOpID {
				t.Errorf("problem.operation_id = %q, want %q", prob.OperationID, tc.wantOpID)
			}
			if prob.Ticket != tc.wantTicketID {
				t.Errorf("problem.x-ticket = %q, want %q", prob.Ticket, tc.wantTicketID)
			}
			if !strings.Contains(prob.Detail, tc.wantTicketID) {
				t.Errorf("problem.detail = %q, expected to contain %q", prob.Detail, tc.wantTicketID)
			}
		})
	}
}

type partialBotsServer struct {
	Unimplemented
}

func (partialBotsServer) ListBots(w http.ResponseWriter, _ *http.Request, _ ListBotsParams) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"items":[]}`))
}

func TestPlannedRouterDispatchesImplementedOperation(t *testing.T) {
	spec, err := GetSpec()
	if err != nil {
		t.Fatalf("GetSpec() error: %v", err)
	}
	// Mark only GET /api/v1/bots as implemented and pin POST /api/v1/bots as planned on this fresh copy of the spec.
	botsPath := spec.Paths.Find("/api/v1/bots")
	if botsPath == nil || botsPath.Get == nil || botsPath.Post == nil {
		t.Fatalf("missing GET/POST /api/v1/bots in embedded spec")
	}
	botsPath.Get.Extensions["x-status"] = "implemented"
	botsPath.Post.Extensions["x-status"] = StatusPlanned

	r := chi.NewRouter()
	MountPlanned(r, partialBotsServer{}, WithPlannedSpec(spec))

	// Implemented operation reaches the mounted ServerInterface handler.
	recOK := httptest.NewRecorder()
	r.ServeHTTP(recOK, httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil))
	if recOK.Code != http.StatusOK {
		t.Fatalf("implemented GET /api/v1/bots status = %d, want 200; body=%s", recOK.Code, recOK.Body.String())
	}

	// Sibling planned operation still answers 501 problem+json not_implemented.
	recPlanned := httptest.NewRecorder()
	r.ServeHTTP(recPlanned, httptest.NewRequest(http.MethodPost, "/api/v1/bots", nil))
	if recPlanned.Code != http.StatusNotImplemented {
		t.Fatalf("planned POST /api/v1/bots status = %d, want 501; body=%s", recPlanned.Code, recPlanned.Body.String())
	}
}

func TestPlannedRouterMountedSubrouterAndMiddlewareOrder(t *testing.T) {
	var mwRan bool
	parent := chi.NewRouter()
	parent.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mwRan = true
			w.Header().Set("X-Outer-Middleware", "1")
			next.ServeHTTP(w, r)
		})
	})
	parent.Mount("/", NewPlannedRouter())

	rec := httptest.NewRecorder()
	parent.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/channels", nil))
	if !mwRan {
		t.Fatalf("expected outer router middleware to run before planned fallback")
	}
	if rec.Header().Get("X-Outer-Middleware") != "1" {
		t.Errorf("missing X-Outer-Middleware header")
	}
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501; body=%s", rec.Code, rec.Body.String())
	}

	// Sub-path mount should also resolve the operation pattern cleanly.
	prefixed := chi.NewRouter()
	prefixed.Mount("/edge", NewPlannedRouter())
	recPrefixed := httptest.NewRecorder()
	prefixed.ServeHTTP(recPrefixed, httptest.NewRequest(http.MethodGet, "/edge/api/v1/channels", nil))
	if recPrefixed.Code != http.StatusNotImplemented {
		t.Fatalf("mounted /edge/api/v1/channels status = %d, want 501; body=%s", recPrefixed.Code, recPrefixed.Body.String())
	}
}

func TestPlannedRouterInvalidParamReturnsProblemJSON(t *testing.T) {
	spec, err := GetSpec()
	if err != nil {
		t.Fatalf("GetSpec() error: %v", err)
	}
	botsPath := spec.Paths.Find("/api/v1/bots")
	if botsPath == nil || botsPath.Get == nil {
		t.Fatalf("missing GET /api/v1/bots in embedded spec")
	}
	botsPath.Get.Extensions["x-status"] = "implemented"

	r := chi.NewRouter()
	MountPlanned(r, partialBotsServer{}, WithPlannedSpec(spec))

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/bots?limit=not-an-integer", nil))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != ProblemContentType {
		t.Errorf("Content-Type = %q, want %q", ct, ProblemContentType)
	}
	var prob problemResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("unmarshal problem body: %v", err)
	}
	if prob.Code != CodeInvalidRequest {
		t.Errorf("problem.code = %q, want %q", prob.Code, CodeInvalidRequest)
	}
}

type tracingBotsServer struct {
	Unimplemented
	trace *[]string
}

func (s tracingBotsServer) ListBots(w http.ResponseWriter, _ *http.Request, _ ListBotsParams) {
	*s.trace = append(*s.trace, "handler")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"items":[]}`))
}

func TestPlannedRouterMiddlewaresRunInOrderBeforeParamBinding(t *testing.T) {
	spec, err := GetSpec()
	if err != nil {
		t.Fatalf("GetSpec() error: %v", err)
	}
	botsPath := spec.Paths.Find("/api/v1/bots")
	if botsPath == nil || botsPath.Get == nil {
		t.Fatalf("missing GET /api/v1/bots in embedded spec")
	}
	botsPath.Get.Extensions["x-status"] = "implemented"

	accountPath := spec.Paths.Find("/api/v1/accounts/{accountId}")
	if accountPath == nil || accountPath.Patch == nil {
		t.Fatalf("missing PATCH /api/v1/accounts/{accountId} in embedded spec")
	}
	accountPath.Patch.Extensions["x-status"] = "implemented"

	t.Run("chi_registration_order", func(t *testing.T) {
		var order []string
		mw := func(label string) MiddlewareFunc {
			return func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					order = append(order, label)
					next.ServeHTTP(w, r)
				})
			}
		}

		r := chi.NewRouter()
		MountPlanned(
			r,
			tracingBotsServer{trace: &order},
			WithPlannedSpec(spec),
			WithPlannedMiddlewares(mw("mw1"), mw("mw2")),
		)

		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		want := []string{"mw1", "mw2", "handler"}
		if !reflect.DeepEqual(order, want) {
			t.Fatalf("middleware execution order = %v, want %v", order, want)
		}
	})

	t.Run("auth_middleware_runs_before_invalid_query_and_header_binding", func(t *testing.T) {
		authMW := func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") == "" {
					w.Header().Set("Content-Type", ProblemContentType)
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"type":"about:blank","title":"Unauthorized","status":401,"code":"unauthenticated"}`))
					return
				}
				next.ServeHTTP(w, r)
			})
		}

		r := chi.NewRouter()
		MountPlanned(r, partialBotsServer{}, WithPlannedSpec(spec), WithPlannedMiddlewares(authMW))

		// Unauthenticated request with invalid query param must hit auth middleware (401), not 400 param binding.
		recQuery := httptest.NewRecorder()
		r.ServeHTTP(recQuery, httptest.NewRequest(http.MethodGet, "/api/v1/bots?limit=not-an-integer", nil))
		if recQuery.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated invalid query status = %d, want 401; body=%s", recQuery.Code, recQuery.Body.String())
		}

		// Unauthenticated request with duplicate Idempotency-Key header must hit auth middleware (401), not 400 header binding.
		reqHeader := httptest.NewRequest(http.MethodPatch, "/api/v1/accounts/acc_1", nil)
		reqHeader.Header.Add("Idempotency-Key", "k1")
		reqHeader.Header.Add("Idempotency-Key", "k2")
		recHeader := httptest.NewRecorder()
		r.ServeHTTP(recHeader, reqHeader)
		if recHeader.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated invalid header status = %d, want 401; body=%s", recHeader.Code, recHeader.Body.String())
		}

		// Unauthenticated request to a planned route must also hit auth middleware (401) before 501 PlannedMiddleware.
		recPlannedUnauth := httptest.NewRecorder()
		r.ServeHTTP(recPlannedUnauth, httptest.NewRequest(http.MethodGet, "/api/v1/platform/otel/status", nil))
		if recPlannedUnauth.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated planned route status = %d, want 401; body=%s", recPlannedUnauth.Code, recPlannedUnauth.Body.String())
		}

		// Authenticated request with invalid query param proceeds past auth & PlannedMiddleware to 400 invalid_request.
		reqAuthBadQuery := httptest.NewRequest(http.MethodGet, "/api/v1/bots?limit=not-an-integer", nil)
		reqAuthBadQuery.Header.Set("Authorization", "Bearer test-token")
		recAuthBadQuery := httptest.NewRecorder()
		r.ServeHTTP(recAuthBadQuery, reqAuthBadQuery)
		if recAuthBadQuery.Code != http.StatusBadRequest {
			t.Fatalf("authenticated invalid query status = %d, want 400; body=%s", recAuthBadQuery.Code, recAuthBadQuery.Body.String())
		}
	})

	t.Run("planned_middleware_runs_before_param_binding_on_planned_route", func(t *testing.T) {
		spec, err := GetSpec()
		if err != nil {
			t.Fatalf("GetSpec() error: %v", err)
		}
		botsPath := spec.Paths.Find("/api/v1/bots")
		if botsPath == nil || botsPath.Get == nil {
			t.Fatalf("missing GET /api/v1/bots in embedded spec")
		}
		botsPath.Get.Extensions["x-status"] = StatusPlanned
		botsPath.Get.Extensions["x-ticket"] = "API-BOTS"

		r := chi.NewRouter()
		MountPlanned(r, Unimplemented{}, WithPlannedSpec(spec))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/bots?limit=not-an-integer", nil))
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("planned route with bad query status = %d, want 501; body=%s", rec.Code, rec.Body.String())
		}
	})
}

type strictBotsStub struct {
	StrictServerInterface
	listErr error
}

func (s strictBotsStub) ListBots(_ context.Context, _ ListBotsRequestObject) (ListBotsResponseObject, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	var resp ListBots200JSONResponse
	resp.Body.Items = []Bot{}
	return resp, nil
}

func (s strictBotsStub) CreateBot(_ context.Context, _ CreateBotRequestObject) (CreateBotResponseObject, error) {
	id := "bot_1"
	name := "atlas"
	return CreateBot200JSONResponse{Body: Bot{Id: &id, Name: &name}}, nil
}

func TestPlannedRouterStrictServerReturnsProblemJSONErrors(t *testing.T) {
	spec, err := GetSpec()
	if err != nil {
		t.Fatalf("GetSpec() error: %v", err)
	}
	botsPath := spec.Paths.Find("/api/v1/bots")
	if botsPath == nil || botsPath.Get == nil || botsPath.Post == nil {
		t.Fatalf("missing GET/POST /api/v1/bots in embedded spec")
	}
	botsPath.Get.Extensions["x-status"] = "implemented"
	botsPath.Post.Extensions["x-status"] = "implemented"

	stub := &strictBotsStub{}
	r := NewPlannedRouter(
		WithPlannedSpec(spec),
		WithPlannedStrictServer(stub),
	)

	// 1. Malformed JSON body must return 400 application/problem+json invalid_request (not text/plain).
	reqBadJSON := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader("{not-valid-json"))
	reqBadJSON.Header.Set("Content-Type", "application/json")
	recBadJSON := httptest.NewRecorder()
	r.ServeHTTP(recBadJSON, reqBadJSON)

	if recBadJSON.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON status = %d, want 400; body=%s", recBadJSON.Code, recBadJSON.Body.String())
	}
	if ct := recBadJSON.Header().Get("Content-Type"); ct != ProblemContentType {
		t.Errorf("malformed JSON Content-Type = %q, want %q", ct, ProblemContentType)
	}
	var badProb problemResponse
	if err := json.Unmarshal(recBadJSON.Body.Bytes(), &badProb); err != nil {
		t.Fatalf("unmarshal 400 problem body: %v\nbody=%s", err, recBadJSON.Body.String())
	}
	if badProb.Code != CodeInvalidRequest || badProb.Status != http.StatusBadRequest {
		t.Errorf("400 problem = %+v, want status=400 code=%q", badProb, CodeInvalidRequest)
	}

	// 2. Unexpected handler error must return 500 application/problem+json internal_error without leaking raw error text.
	stub.listErr = errors.New("pq: secret connection string leaked")
	recErr := httptest.NewRecorder()
	r.ServeHTTP(recErr, httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil))

	if recErr.Code != http.StatusInternalServerError {
		t.Fatalf("handler error status = %d, want 500; body=%s", recErr.Code, recErr.Body.String())
	}
	if ct := recErr.Header().Get("Content-Type"); ct != ProblemContentType {
		t.Errorf("handler error Content-Type = %q, want %q", ct, ProblemContentType)
	}
	if strings.Contains(recErr.Body.String(), "secret connection string") {
		t.Errorf("500 problem body leaked raw internal error: %s", recErr.Body.String())
	}
	var errProb problemResponse
	if err := json.Unmarshal(recErr.Body.Bytes(), &errProb); err != nil {
		t.Fatalf("unmarshal 500 problem body: %v\nbody=%s", err, recErr.Body.String())
	}
	if errProb.Code != CodeInternalError || errProb.Status != http.StatusInternalServerError {
		t.Errorf("500 problem = %+v, want status=500 code=%q", errProb, CodeInternalError)
	}

	// 3. Valid strict handler call succeeds with 200.
	stub.listErr = nil
	recOK := httptest.NewRecorder()
	r.ServeHTTP(recOK, httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil))
	if recOK.Code != http.StatusOK {
		t.Fatalf("valid strict GET /api/v1/bots status = %d, want 200; body=%s", recOK.Code, recOK.Body.String())
	}
}
