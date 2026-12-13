package calendar_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	domaincal "github.com/hugo-ai/hugo/internal/calendar"
	calapi "github.com/hugo-ai/hugo/internal/cloud/api/calendar"
	"github.com/hugo-ai/hugo/internal/httpx"
	storecal "github.com/hugo-ai/hugo/internal/store/calendar"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAcct  = "01J0000000000000000000ACME"
	globAcct  = "01J0000000000000000000GLOB"
	atlasBot  = "01J0SEED0000000000000B0T01"
	novaBot   = "01J0SEED0000000000000B0T11"
	ownerSub  = "user:01J00000000000000000ACME01"
	memberSub = "user:01J00000000000000000ACME03"
	viewerSub = "user:01J00000000000000000ACME04"
	approvSub = "user:01J00000000000000000ACME05"
	globOwner = "user:01J00000000000000000GLOB01"
)

type calAPIEnv struct {
	router http.Handler
	store  *storecal.Store
	svc    *domaincal.Service
	clk    *fakes.FakeClock
}

func setupCalAPI(t *testing.T, now time.Time) *calAPIEnv {
	t.Helper()
	clk := fakes.NewFakeClock(now)

	dsn := filepath.Join(t.TempDir(), "calendar.db")
	st, err := storecal.OpenSQLite(dsn, storecal.WithClock(clk))
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := storecal.MigrateSQLite(context.Background(), st.SQLDB()); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}

	// Seed bots with timezones.
	for _, b := range []struct{ id, acct, name, tz string }{
		{atlasBot, acmeAcct, "atlas", "America/New_York"},
		{novaBot, globAcct, "nova", "Europe/London"},
	} {
		if err := st.DB().Exec(`
			INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, timezone)
			VALUES (?, ?, ?, 'prompt', '{}', 'local', 'ask', 1, 1, ?, ?)
		`, b.id, b.acct, b.name, now, b.tz).Error; err != nil {
			t.Fatalf("insert bot %s: %v", b.name, err)
		}
	}

	// Boot real Casbin enforcer from config/casbin/policy.csv.
	coreDSN := filepath.Join(t.TempDir(), "core.db")
	cStore, err := corestore.Open(context.Background(), corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     coreDSN,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("open core store: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })
	if err := cStore.Migrate(context.Background()); err != nil {
		t.Fatalf("core Migrate: %v", err)
	}
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(context.Background()); err != nil {
		t.Fatalf("load casbin policy: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: cStore.DB()})
	if err != nil {
		t.Fatalf("init casbin enforcer: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, g := range []struct{ sub, role, dom string }{
		{ownerSub, "role:owner", authzenforcer.DomainForAccount(acmeAcct)},
		{memberSub, "role:member", authzenforcer.DomainForAccount(acmeAcct)},
		{viewerSub, "role:viewer", authzenforcer.DomainForAccount(acmeAcct)},
		{approvSub, "role:approver", authzenforcer.DomainForAccount(acmeAcct)},
		{globOwner, "role:owner", authzenforcer.DomainForAccount(globAcct)},
	} {
		if _, err := enf.AddGroupingPolicy(context.Background(), g.sub, g.role, g.dom); err != nil {
			t.Fatalf("add grouping policy: %v", err)
		}
	}

	svc, err := domaincal.New(domaincal.Config{Store: st, Clock: clk})
	if err != nil {
		t.Fatalf("calendar.New: %v", err)
	}

	h, err := calapi.NewHandler(calapi.Config{
		Service:  svc,
		Enforcer: enf,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("calapi.NewHandler: %v", err)
	}

	r := chi.NewRouter()
	wrapper := &gen.ServerInterfaceWrapper{
		Handler: calapi.WrapServer(gen.Unimplemented{}, h),
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	}
	r.Get("/api/v1/calendar/now", wrapper.GetCalendarNow)
	r.Get("/api/v1/calendar/events", wrapper.ListCalendarEvents)
	r.Post("/api/v1/calendar/events", wrapper.CreateCalendarEvent)
	r.Get("/api/v1/calendar/events/{eventId}", wrapper.GetCalendarEvent)
	r.Patch("/api/v1/calendar/events/{eventId}", wrapper.UpdateCalendarEvent)
	r.Post("/api/v1/calendar/events/{eventId}/cancel", wrapper.CancelCalendarEvent)

	return &calAPIEnv{router: r, store: st, svc: svc, clk: clk}
}

func (e *calAPIEnv) do(t *testing.T, method, path, sub, acct string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if sub != "" {
		ctx := authzenforcer.WithPrincipal(req.Context(), authzenforcer.Principal{
			Subject:   sub,
			AccountID: acct,
		})
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func TestAC1_GetCalendarNowAndHorizon48h(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	env := setupCalAPI(t, now)

	// Create 2h event and 3d event for atlas.
	for _, ev := range []map[string]any{
		{
			"kind":      "event",
			"title":     "Near event in 2h",
			"bot_id":    atlasBot,
			"starts_at": now.Add(2 * time.Hour).Format(time.RFC3339),
			"timezone":  "America/New_York",
		},
		{
			"kind":      "milestone",
			"title":     "Far milestone in 3d",
			"bot_id":    atlasBot,
			"starts_at": now.Add(72 * time.Hour).Format(time.RFC3339),
			"timezone":  "America/New_York",
		},
	} {
		rec := env.do(t, http.MethodPost, "/api/v1/calendar/events", ownerSub, acmeAcct, ev)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create event: want 201, got %d (%s)", rec.Code, rec.Body.String())
		}
	}

	// GET /api/v1/calendar/now?bot_id=atlas -> America/New_York from bot, only 2h event in upcoming.
	rec := env.do(t, http.MethodGet, "/api/v1/calendar/now?bot_id="+atlasBot, ownerSub, acmeAcct, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getCalendarNow: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var got gen.CalendarNow
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode CalendarNow: %v", err)
	}
	if got.Timezone != "America/New_York" || got.TimezoneSource == nil || *got.TimezoneSource != gen.CalendarNowTimezoneSourceBot {
		t.Fatalf("expected America/New_York (source=bot), got %+v", got)
	}
	if got.UtcOffset != "-05:00" || got.DayOfWeek != "Saturday" {
		t.Fatalf("unexpected clock facts: %+v", got)
	}
	if got.Upcoming == nil || len(*got.Upcoming) != 1 || (*got.Upcoming)[0].Title != "Near event in 2h" {
		t.Fatalf("expected only near event in default 48h window, got %+v", got.Upcoming)
	}

	// Invalid tz override returns 400.
	badTZ := env.do(t, http.MethodGet, "/api/v1/calendar/now?tz=Mars/Olympus", ownerSub, acmeAcct, nil)
	if badTZ.Code != http.StatusBadRequest {
		t.Fatalf("invalid tz: want 400, got %d", badTZ.Code)
	}
}

func TestAC2_ListCalendarEvents_WeeklyDSTExpansionAndProjections(t *testing.T) {
	nyLoc, _ := time.LoadLocation("America/New_York")
	springStart := time.Date(2026, 3, 2, 9, 0, 0, 0, nyLoc) // EST -05:00 -> 14:00Z
	env := setupCalAPI(t, springStart.UTC().Add(-time.Hour))

	// Create weekly recurring event across spring-forward (March 8, 2026).
	rec := env.do(t, http.MethodPost, "/api/v1/calendar/events", ownerSub, acmeAcct, map[string]any{
		"kind":      "event",
		"title":     "Monday standup",
		"bot_id":    atlasBot,
		"starts_at": springStart.UTC().Format(time.RFC3339),
		"timezone":  "America/New_York",
		"rrule":     "FREQ=WEEKLY;BYDAY=MO",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create recurring event: want 201, got %d (%s)", rec.Code, rec.Body.String())
	}

	from := springStart.UTC().Add(-time.Hour).Format(time.RFC3339)
	to := springStart.UTC().AddDate(0, 0, 16).Format(time.RFC3339)
	listRec := env.do(t, http.MethodGet, "/api/v1/calendar/events?bot_id="+atlasBot+"&from="+from+"&to="+to, viewerSub, acmeAcct, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("listCalendarEvents: want 200, got %d (%s)", listRec.Code, listRec.Body.String())
	}
	var list gen.CalendarEventList
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Items) != 3 {
		t.Fatalf("expected 3 weekly occurrences across DST, got %d", len(list.Items))
	}
	for i, it := range list.Items {
		loc := it.StartsAt.In(nyLoc)
		if loc.Hour() != 9 || loc.Minute() != 0 {
			t.Fatalf("occ[%d]: want 09:00 America/New_York, got %s", i, loc.Format(time.RFC3339))
		}
	}
}

func TestAC3_CreateUpdateCancelConcurrencyAndReadOnly409(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	env := setupCalAPI(t, now)

	// Member can create a calendar entry (calendar:write allowed for member).
	createRec := env.do(t, http.MethodPost, "/api/v1/calendar/events", memberSub, acmeAcct, map[string]any{
		"kind":                  "reminder",
		"title":                 "Send renewal quote",
		"bot_id":                atlasBot,
		"starts_at":             now.Add(3 * time.Hour).Format(time.RFC3339),
		"timezone":              "America/New_York",
		"wake":                  true,
		"remind_before_minutes": []int{30},
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create: want 201, got %d (%s)", createRec.Code, createRec.Body.String())
	}
	var created gen.CalendarEvent
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)

	// GET single event.
	getRec := env.do(t, http.MethodGet, "/api/v1/calendar/events/"+created.Id, viewerSub, acmeAcct, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get: want 200, got %d", getRec.Code)
	}

	// PATCH with stale expected_version -> 409 conflict.
	staleRec := env.do(t, http.MethodPatch, "/api/v1/calendar/events/"+created.Id, memberSub, acmeAcct, map[string]any{
		"title":            "Stale edit",
		"expected_version": 99,
	})
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("stale patch: want 409, got %d (%s)", staleRec.Code, staleRec.Body.String())
	}

	// PATCH with matching expected_version -> 200, version=2.
	patchRec := env.do(t, http.MethodPatch, "/api/v1/calendar/events/"+created.Id, memberSub, acmeAcct, map[string]any{
		"title":            "Send renewal quote (v2)",
		"expected_version": 1,
	})
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch: want 200, got %d (%s)", patchRec.Code, patchRec.Body.String())
	}
	var patched gen.CalendarEvent
	_ = json.Unmarshal(patchRec.Body.Bytes(), &patched)
	if patched.Version == nil || *patched.Version != 2 {
		t.Fatalf("expected version 2, got %+v", patched.Version)
	}

	// PATCH projected item -> 409 read-only.
	projRec := env.do(t, http.MethodPatch, "/api/v1/calendar/events/proj:routine_fire:01J0RTN0000000000000000001", ownerSub, acmeAcct, map[string]any{
		"title": "Cannot edit projection",
	})
	if projRec.Code != http.StatusConflict {
		t.Fatalf("projected patch: want 409, got %d", projRec.Code)
	}

	// POST cancel -> 200 status=cancelled, version=3.
	cancelRec := env.do(t, http.MethodPost, "/api/v1/calendar/events/"+created.Id+"/cancel", ownerSub, acmeAcct, map[string]any{
		"reason":           "Deal closed early",
		"expected_version": 2,
	})
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel: want 200, got %d (%s)", cancelRec.Code, cancelRec.Body.String())
	}
	var cancelled gen.CalendarEvent
	_ = json.Unmarshal(cancelRec.Body.Bytes(), &cancelled)
	if cancelled.Status != gen.CalendarEventStatusCancelled || cancelled.Version == nil || *cancelled.Version != 3 {
		t.Fatalf("unexpected cancelled response: %+v", cancelled)
	}

	// Creating with projected kind returns 422.
	badKind := env.do(t, http.MethodPost, "/api/v1/calendar/events", ownerSub, acmeAcct, map[string]any{
		"kind":      "routine_fire",
		"title":     "Invalid native kind",
		"starts_at": now.Add(time.Hour).Format(time.RFC3339),
	})
	if badKind.Code != http.StatusUnprocessableEntity {
		t.Fatalf("projected kind create: want 422, got %d", badKind.Code)
	}
}

func TestAC4_CrossTenantCancel404AndCasbinAuthzMatrix(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	env := setupCalAPI(t, now)

	// Seed an Acme event directly via service.
	botID := atlasBot
	tz := "America/New_York"
	acmeEvent, err := env.svc.CreateEvent(ports.WithAccount(context.Background(), acmeAcct), domaincal.CreateEventInput{
		Kind:          storecal.KindEvent,
		Title:         "Acme confidential board sync",
		BotID:         &botID,
		StartsAt:      now.Add(2 * time.Hour),
		Timezone:      &tz,
		CreatedByKind: storecal.ActorUser,
		CreatedByID:   "01J00000000000000000ACME01",
	})
	if err != nil {
		t.Fatalf("seed acme event: %v", err)
	}

	// Unauthenticated request -> 401.
	if rec := env.do(t, http.MethodGet, "/api/v1/calendar/now", "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth: want 401, got %d", rec.Code)
	}

	// Approver has no calendar:read in config/casbin/policy.csv -> 403.
	if rec := env.do(t, http.MethodGet, "/api/v1/calendar/now", approvSub, acmeAcct, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("approver read: want 403, got %d", rec.Code)
	}

	// Viewer has calendar:read (200) but NOT calendar:write (403).
	if rec := env.do(t, http.MethodGet, "/api/v1/calendar/events/"+acmeEvent.ID, viewerSub, acmeAcct, nil); rec.Code != http.StatusOK {
		t.Fatalf("viewer get: want 200, got %d", rec.Code)
	}
	if rec := env.do(t, http.MethodPost, "/api/v1/calendar/events/"+acmeEvent.ID+"/cancel", viewerSub, acmeAcct, map[string]any{"reason": "nope"}); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer cancel: want 403, got %d", rec.Code)
	}

	// Cross-tenant (Globex owner) attempting cancel, get, and patch on Acme's event -> 404!
	if rec := env.do(t, http.MethodPost, "/api/v1/calendar/events/"+acmeEvent.ID+"/cancel", globOwner, globAcct, map[string]any{"reason": "cross-tenant"}); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant cancel: want 404, got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := env.do(t, http.MethodGet, "/api/v1/calendar/events/"+acmeEvent.ID, globOwner, globAcct, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant get: want 404, got %d", rec.Code)
	}
	if rec := env.do(t, http.MethodPatch, "/api/v1/calendar/events/"+acmeEvent.ID, globOwner, globAcct, map[string]any{"title": "stolen"}); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant patch: want 404, got %d", rec.Code)
	}
}

func TestAuthorize_EmptyPrincipalAccountIDFallback(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	env := setupCalAPI(t, now)

	// Principal has empty AccountID; account resolved via ports.WithAccount(ctx, acmeAcct).
	req := httptest.NewRequest(http.MethodGet, "/api/v1/calendar/now", nil)
	ctx := ports.WithAccount(req.Context(), acmeAcct)
	ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
		Subject:   ownerSub,
		AccountID: "",
	})
	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req.WithContext(ctx))
	if rec.Code != http.StatusOK {
		t.Fatalf("owner with empty principal.AccountID + ports.WithAccount(acme): got %d want 200; body=%s", rec.Code, rec.Body.String())
	}

	// Approver denied 403 in acme domain.
	denyReq := httptest.NewRequest(http.MethodGet, "/api/v1/calendar/now", nil)
	denyCtx := ports.WithAccount(denyReq.Context(), acmeAcct)
	denyCtx = authzenforcer.WithPrincipal(denyCtx, authzenforcer.Principal{
		Subject:   approvSub,
		AccountID: "",
	})
	denyRec := httptest.NewRecorder()
	env.router.ServeHTTP(denyRec, denyReq.WithContext(denyCtx))
	if denyRec.Code != http.StatusForbidden {
		t.Fatalf("approver with empty principal.AccountID + ports.WithAccount(acme): got %d want 403; body=%s", denyRec.Code, denyRec.Body.String())
	}
}

func TestWireHugod_TunnelWithoutLocalAPI_401(t *testing.T) {
	ctx := context.Background()
	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Registrars:       []func(*botapp.App) error{calapi.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(ctx) })

	req := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/calendar/now", nil)
	req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
	req.Header.Set(localapi.HeaderActor, ownerSub)
	req.Header.Set(localapi.HeaderAccount, acmeAcct)
	req.Header.Set(localapi.HeaderScopes, "calendar:read")
	rec := httptest.NewRecorder()
	a.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("tunnel without localapi.Wire: got %d want 401; body=%s", rec.Code, rec.Body.String())
	}

	// Non-tunnel without localapi.Wire AND without pre-attached IdentityFromContext also fails closed.
	localReq := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/calendar/now", nil)
	localReq = localReq.WithContext(botapp.WithTransport(localReq.Context(), botapp.TransportSocket))
	localReq.Header.Set("Authorization", "Bearer "+a.InstallToken())
	localRec := httptest.NewRecorder()
	a.Router().ServeHTTP(localRec, localReq)
	if localRec.Code != http.StatusUnauthorized {
		t.Fatalf("socket without localapi.Wire and no attached identity: got %d want 401; body=%s", localRec.Code, localRec.Body.String())
	}
}

func TestWireHugod_PreservesAttachedIdentity(t *testing.T) {
	ctx := context.Background()
	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Registrars:       []func(*botapp.App) error{calapi.WireHugod, localapi.Wire},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(ctx) })

	body := `{"kind":"event","title":"Preserved identity event","starts_at":"2026-12-20T15:00:00Z"}`
	req := httptest.NewRequest(http.MethodPost, "http://hugod.local/api/v1/calendar/events", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.InstallToken())
	reqCtx := botapp.WithTransport(req.Context(), botapp.TransportSocket)
	reqCtx = localapi.WithIdentity(reqCtx, localapi.Identity{
		Actor:     ownerSub,
		AccountID: acmeAcct,
		Transport: botapp.TransportSocket,
		IsOwner:   true,
	})
	rec := httptest.NewRecorder()
	a.Router().ServeHTTP(rec, req.WithContext(reqCtx))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST with attached identity: got %d want 201; body=%s", rec.Code, rec.Body.String())
	}
	var ev gen.CalendarEvent
	if err := json.Unmarshal(rec.Body.Bytes(), &ev); err != nil {
		t.Fatalf("decode event: %v", err)
	}
	if ev.AccountId == nil || *ev.AccountId != acmeAcct {
		t.Fatalf("attached account not preserved: got account_id=%v want %s", ev.AccountId, acmeAcct)
	}
	wantActorID := "01J00000000000000000ACME01"
	if ev.CreatedById == nil || *ev.CreatedById != wantActorID {
		t.Fatalf("attached actor not preserved: got created_by_id=%v want %s", ev.CreatedById, wantActorID)
	}
}

func TestWireHugod_ScopeDenied_403(t *testing.T) {
	ctx := context.Background()
	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Registrars:       []func(*botapp.App) error{localapi.Wire, calapi.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(ctx) })

	// Tunnel caller with calendar:read succeeds on GET /api/v1/calendar/now (200) and is denied 403 on POST /api/v1/calendar/events (calendar:write).
	readReq := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/calendar/now", nil)
	readReq = readReq.WithContext(botapp.WithTransport(readReq.Context(), botapp.TransportTunnel))
	readReq.Header.Set(localapi.HeaderActor, ownerSub)
	readReq.Header.Set(localapi.HeaderAccount, acmeAcct)
	readReq.Header.Set(localapi.HeaderScopes, "calendar:read")
	readRec := httptest.NewRecorder()
	a.Router().ServeHTTP(readRec, readReq)
	if readRec.Code != http.StatusOK {
		t.Fatalf("tunnel calendar:read GET /now: got %d want 200; body=%s", readRec.Code, readRec.Body.String())
	}

	writeReq := httptest.NewRequest(http.MethodPost, "http://hugod.local/api/v1/calendar/events", bytes.NewBufferString(`{"kind":"event","title":"Denied","starts_at":"2026-12-20T15:00:00Z"}`))
	writeReq.Header.Set("Content-Type", "application/json")
	writeReq = writeReq.WithContext(botapp.WithTransport(writeReq.Context(), botapp.TransportTunnel))
	writeReq.Header.Set(localapi.HeaderActor, ownerSub)
	writeReq.Header.Set(localapi.HeaderAccount, acmeAcct)
	writeReq.Header.Set(localapi.HeaderScopes, "calendar:read")
	writeRec := httptest.NewRecorder()
	a.Router().ServeHTTP(writeRec, writeReq)
	if writeRec.Code != http.StatusForbidden {
		t.Fatalf("tunnel calendar:read POST /events: got %d want 403; body=%s", writeRec.Code, writeRec.Body.String())
	}
}
