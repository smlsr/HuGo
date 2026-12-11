package providers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/providers"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
)

func mountProvidersTestServer(t *testing.T, rt providers.ContainerRuntime) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	h := providers.NewHandler(rt)
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		trimmed := strings.TrimPrefix(r.URL.Path, "/fake/providers")
		if trimmed == "" {
			trimmed = "/"
		}
		r2.URL.Path = trimmed
		h.ServeHTTP(w, r2)
	})
	mux.Handle("/fake/providers", wrapped)
	mux.Handle("/fake/providers/", wrapped)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func doReq(t *testing.T, method, url string, body any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var bodyReader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		bodyReader = bytes.NewReader(b)
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp, buf.Bytes()
}

func TestAC1_FlyCreateMachineContainerLabelAndBoxToken(t *testing.T) {
	t.Run("memory_runtime_full_lifecycle_and_idempotency", func(t *testing.T) {
		mem := providers.NewMemoryRuntime()
		ts := mountProvidersTestServer(t, mem)

		// Create a Fly volume first.
		volResp, volBody := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/acme-app/volumes", map[string]any{
			"name":    "hugo_home_1",
			"region":  "iad",
			"size_gb": 20,
		}, map[string]string{"Idempotency-Key": "vol-key-1"})
		if volResp.StatusCode != http.StatusOK {
			t.Fatalf("create volume status = %d, body = %s", volResp.StatusCode, string(volBody))
		}
		var vol providers.FlyVolume
		if err := json.Unmarshal(volBody, &vol); err != nil {
			t.Fatalf("decode volume: %v", err)
		}
		if vol.ID == "" || vol.Name != "hugo_home_1" {
			t.Fatalf("unexpected volume: %+v", vol)
		}

		// Idempotent volume retry returns the same volume ID.
		volResp2, volBody2 := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/acme-app/volumes", map[string]any{
			"name": "hugo_home_1",
		}, map[string]string{"Idempotency-Key": "vol-key-1"})
		if volResp2.StatusCode != http.StatusOK {
			t.Fatalf("retry volume status = %d", volResp2.StatusCode)
		}
		var vol2 providers.FlyVolume
		_ = json.Unmarshal(volBody2, &vol2)
		if vol2.ID != vol.ID {
			t.Fatalf("idempotent volume retry returned %q, want %q", vol2.ID, vol.ID)
		}

		// List volumes.
		listVolResp, listVolBody := doReq(t, http.MethodGet, ts.URL+"/fake/providers/fly/v1/apps/acme-app/volumes", nil, nil)
		if listVolResp.StatusCode != http.StatusOK {
			t.Fatalf("list volumes status = %d", listVolResp.StatusCode)
		}
		var vols []providers.FlyVolume
		if err := json.Unmarshal(listVolBody, &vols); err != nil || len(vols) != 1 {
			t.Fatalf("list volumes = %+v (err=%v), want 1 volume", vols, err)
		}

		// Create machine with explicit HUGO_BOX_TOKEN, metadata, and volume mount.
		secretToken := "box-secret-token-ac1"
		createReq := map[string]any{
			"name":   "hugo-comp-1",
			"region": "iad",
			"config": map[string]any{
				"image": "alpine:3.21",
				"env": map[string]string{
					"HUGO_BOX_TOKEN":   secretToken,
					"HUGO_COMPUTER_ID": "comp-1",
					"TZ":               "UTC",
				},
				"mounts": []map[string]any{
					{"volume": vol.ID, "path": "/home/hugo"},
				},
				"metadata": map[string]string{
					"account": "acme",
					"bot_id":  "atlas",
				},
			},
		}
		mResp, mBody := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/acme-app/machines", createReq, map[string]string{"Idempotency-Key": "mach-key-1"})
		if mResp.StatusCode != http.StatusOK {
			t.Fatalf("create machine status = %d, body = %s", mResp.StatusCode, string(mBody))
		}
		if strings.Contains(string(mBody), secretToken) {
			t.Fatalf("machine HTTP response leaked raw HUGO_BOX_TOKEN secret")
		}
		var mach providers.FlyMachine
		if err := json.Unmarshal(mBody, &mach); err != nil {
			t.Fatalf("decode machine: %v", err)
		}
		if mach.ID == "" || mach.State != "started" || mach.ContainerID == "" {
			t.Fatalf("unexpected created machine: %+v", mach)
		}

		// Verify container in runtime has label hugo.fake=fly and HUGO_BOX_TOKEN set.
		info, err := mem.Inspect(context.Background(), mach.ContainerID)
		if err != nil {
			t.Fatalf("inspect container: %v", err)
		}
		if info.Labels[providers.LabelFake] != "fly" {
			t.Fatalf("container label %s = %q, want fly", providers.LabelFake, info.Labels[providers.LabelFake])
		}
		if info.Env[providers.EnvBoxToken] != secretToken {
			t.Fatalf("container env %s = %q, want %q", providers.EnvBoxToken, info.Env[providers.EnvBoxToken], secretToken)
		}

		// Idempotent retry by Idempotency-Key and by name must not create a second container.
		retryResp, retryBody := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/acme-app/machines", createReq, map[string]string{"Idempotency-Key": "mach-key-1"})
		if retryResp.StatusCode != http.StatusOK {
			t.Fatalf("idempotent retry status = %d", retryResp.StatusCode)
		}
		var retryMach providers.FlyMachine
		_ = json.Unmarshal(retryBody, &retryMach)
		if retryMach.ID != mach.ID || mem.Count() != 1 {
			t.Fatalf("idempotent retry created duplicate: id=%q count=%d", retryMach.ID, mem.Count())
		}
		retryByNameResp, retryByNameBody := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/acme-app/machines", createReq, nil)
		if retryByNameResp.StatusCode != http.StatusOK {
			t.Fatalf("retry by name status = %d", retryByNameResp.StatusCode)
		}
		var retryByName providers.FlyMachine
		_ = json.Unmarshal(retryByNameBody, &retryByName)
		if retryByName.ID != mach.ID || mem.Count() != 1 {
			t.Fatalf("retry by name created duplicate: id=%q count=%d", retryByName.ID, mem.Count())
		}

		// Get & list machines (including metadata filter).
		getResp, getBody := doReq(t, http.MethodGet, ts.URL+"/fake/providers/fly/v1/apps/acme-app/machines/"+mach.ID, nil, nil)
		if getResp.StatusCode != http.StatusOK {
			t.Fatalf("get machine status = %d, body = %s", getResp.StatusCode, string(getBody))
		}
		listResp, listBody := doReq(t, http.MethodGet, ts.URL+"/fake/providers/fly/v1/apps/acme-app/machines?metadata.account=acme", nil, nil)
		if listResp.StatusCode != http.StatusOK {
			t.Fatalf("list machines status = %d", listResp.StatusCode)
		}
		var listed []providers.FlyMachine
		if err := json.Unmarshal(listBody, &listed); err != nil || len(listed) != 1 || listed[0].ID != mach.ID {
			t.Fatalf("list machines = %+v (err=%v)", listed, err)
		}

		// Lifecycle transitions: suspend -> start -> stop -> start -> delete.
		for _, tc := range []struct {
			action    string
			wantState string
		}{
			{"suspend", "suspended"},
			{"start", "started"},
			{"stop", "stopped"},
			{"start", "started"},
		} {
			resp, body := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/acme-app/machines/"+mach.ID+"/"+tc.action, nil, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("machine %s status = %d, body = %s", tc.action, resp.StatusCode, string(body))
			}
			gResp, gBody := doReq(t, http.MethodGet, ts.URL+"/fake/providers/fly/v1/apps/acme-app/machines/"+mach.ID, nil, nil)
			if gResp.StatusCode != http.StatusOK {
				t.Fatalf("get after %s status = %d", tc.action, gResp.StatusCode)
			}
			var got providers.FlyMachine
			_ = json.Unmarshal(gBody, &got)
			if got.State != tc.wantState {
				t.Fatalf("state after %s = %q, want %q", tc.action, got.State, tc.wantState)
			}
		}

		// Delete machine and volume.
		delResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/fly/v1/apps/acme-app/machines/"+mach.ID, nil, nil)
		if delResp.StatusCode != http.StatusOK {
			t.Fatalf("delete machine status = %d", delResp.StatusCode)
		}
		if mem.Count() != 0 {
			t.Fatalf("expected 0 containers after delete, got %d", mem.Count())
		}
		getAfterDel, _ := doReq(t, http.MethodGet, ts.URL+"/fake/providers/fly/v1/apps/acme-app/machines/"+mach.ID, nil, nil)
		if getAfterDel.StatusCode != http.StatusNotFound {
			t.Fatalf("get after delete status = %d, want 404", getAfterDel.StatusCode)
		}

		delVolResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/fly/v1/apps/acme-app/volumes/"+vol.ID, nil, nil)
		if delVolResp.StatusCode != http.StatusOK {
			t.Fatalf("delete volume status = %d", delVolResp.StatusCode)
		}
	})

	t.Run("real_docker_runtime_when_available", func(t *testing.T) {
		rt := providers.NewDockerRuntimeFromEnv(os.Getenv)
		pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := rt.Ping(pingCtx); err != nil {
			t.Skipf("local Docker daemon not reachable (%v); skipping real-Docker integration subtest", err)
		}

		ts := mountProvidersTestServer(t, rt)
		mResp, mBody := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/ac1-docker/machines", map[string]any{
			"region": "iad",
			"config": map[string]any{
				"env": map[string]string{
					"HUGO_COMPUTER_ID": "ac1-docker-test",
				},
			},
		}, nil)
		if mResp.StatusCode != http.StatusOK {
			t.Fatalf("create machine on real docker status = %d, body = %s", mResp.StatusCode, string(mBody))
		}
		var mach providers.FlyMachine
		if err := json.Unmarshal(mBody, &mach); err != nil {
			t.Fatalf("decode machine: %v", err)
		}
		t.Cleanup(func() {
			_, _ = doReq(t, http.MethodDelete, ts.URL+"/fake/providers/fly/v1/apps/ac1-docker/machines/"+mach.ID, nil, nil)
			_ = rt.Remove(context.Background(), mach.ContainerID)
		})

		info, err := rt.Inspect(context.Background(), mach.ContainerID)
		if err != nil {
			t.Fatalf("docker inspect %s: %v", mach.ContainerID, err)
		}
		if info.State != "running" {
			t.Fatalf("docker container state = %q, want running", info.State)
		}
		if info.Labels[providers.LabelFake] != "fly" {
			t.Fatalf("docker label %s = %q, want fly", providers.LabelFake, info.Labels[providers.LabelFake])
		}
		if strings.TrimSpace(info.Env[providers.EnvBoxToken]) == "" {
			t.Fatalf("docker container missing non-empty %s env var", providers.EnvBoxToken)
		}

		// Exercise pause (suspend), unpause (start), stop, start, delete on real Docker.
		for _, tc := range []struct {
			action    string
			wantState string
		}{
			{"suspend", "suspended"},
			{"start", "started"},
			{"stop", "stopped"},
			{"start", "started"},
		} {
			r, b := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/ac1-docker/machines/"+mach.ID+"/"+tc.action, nil, nil)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("real docker %s status = %d, body = %s", tc.action, r.StatusCode, string(b))
			}
			gr, gb := doReq(t, http.MethodGet, ts.URL+"/fake/providers/fly/v1/apps/ac1-docker/machines/"+mach.ID, nil, nil)
			if gr.StatusCode != http.StatusOK {
				t.Fatalf("real docker get after %s status = %d", tc.action, gr.StatusCode)
			}
			var got providers.FlyMachine
			_ = json.Unmarshal(gb, &got)
			if got.State != tc.wantState {
				t.Fatalf("real docker state after %s = %q, want %q", tc.action, got.State, tc.wantState)
			}
		}

		dr, db := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/fly/v1/apps/ac1-docker/machines/"+mach.ID, nil, nil)
		if dr.StatusCode != http.StatusOK {
			t.Fatalf("real docker delete status = %d, body = %s", dr.StatusCode, string(db))
		}
		if _, err := rt.Inspect(context.Background(), mach.ContainerID); err == nil {
			t.Fatalf("container %s still exists after delete", mach.ContainerID)
		}
	})
}

func TestAC2_E2BRateLimitAndLifecycle(t *testing.T) {
	t.Run("ratelimit_1_returns_429_and_creates_no_container", func(t *testing.T) {
		mem := providers.NewMemoryRuntime()
		ts := mountProvidersTestServer(t, mem)

		resp, body := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes?ratelimit=1", map[string]any{
			"templateID": "hugo-computer",
			"timeout":    600,
		}, nil)
		if resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 429; body = %s", resp.StatusCode, string(body))
		}
		if resp.Header.Get("Retry-After") == "" {
			t.Fatalf("expected non-empty Retry-After header on 429")
		}
		var errBody providers.E2BErrorBody
		if err := json.Unmarshal(body, &errBody); err != nil {
			t.Fatalf("decode 429 body: %v (raw=%s)", err, string(body))
		}
		if errBody.Code != http.StatusTooManyRequests || errBody.Error != "rate_limit_exceeded" || !strings.Contains(strings.ToLower(errBody.Message), "rate limit") {
			t.Fatalf("unexpected 429 error body: %+v", errBody)
		}
		if mem.Count() != 0 {
			t.Fatalf("rate-limited create leaked %d container(s)", mem.Count())
		}
	})

	t.Run("ratelimit_N_trips_every_Nth_call_and_rejects_invalid_N", func(t *testing.T) {
		mem := providers.NewMemoryRuntime()
		ts := mountProvidersTestServer(t, mem)

		badResp, _ := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes?ratelimit=0", map[string]any{}, nil)
		if badResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("ratelimit=0 status = %d, want 400", badResp.StatusCode)
		}

		// With ?ratelimit=3: calls 1,2 succeed; call 3 -> 429; calls 4,5 succeed; call 6 -> 429.
		for i := 1; i <= 6; i++ {
			resp, body := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes?ratelimit=3", map[string]any{
				"templateID": "hugo-computer",
			}, nil)
			if i%3 == 0 {
				if resp.StatusCode != http.StatusTooManyRequests {
					t.Fatalf("call %d status = %d, want 429", i, resp.StatusCode)
				}
				continue
			}
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("call %d status = %d, want 201; body = %s", i, resp.StatusCode, string(body))
			}
			var sbx providers.E2BSandbox
			_ = json.Unmarshal(body, &sbx)
			delResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID, nil, nil)
			if delResp.StatusCode != http.StatusNoContent {
				t.Fatalf("cleanup sandbox %s status = %d", sbx.SandboxID, delResp.StatusCode)
			}
		}
	})

	t.Run("e2b_full_lifecycle_pause_resume_kill_and_idempotency", func(t *testing.T) {
		mem := providers.NewMemoryRuntime()
		ts := mountProvidersTestServer(t, mem)

		reqBody := map[string]any{
			"templateID": "hugo-computer",
			"timeout":    1800,
			"metadata":   map[string]string{"account": "acme", "bot_id": "atlas"},
			"envVars": map[string]string{
				"HUGO_BOX_TOKEN":   "e2b-secret-token",
				"HUGO_COMPUTER_ID": "comp-e2b-1",
			},
		}
		resp, body := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes", reqBody, map[string]string{"Idempotency-Key": "sbx-key-1"})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create sandbox status = %d, body = %s", resp.StatusCode, string(body))
		}
		var sbx providers.E2BSandbox
		if err := json.Unmarshal(body, &sbx); err != nil {
			t.Fatalf("decode sandbox: %v", err)
		}
		if sbx.SandboxID == "" || sbx.State != "running" || sbx.ContainerID == "" || sbx.Domain == "" {
			t.Fatalf("unexpected sandbox: %+v", sbx)
		}

		// Idempotency-Key retry returns same sandbox without spawning a second container.
		resp2, body2 := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes", reqBody, map[string]string{"Idempotency-Key": "sbx-key-1"})
		if resp2.StatusCode != http.StatusCreated {
			t.Fatalf("retry sandbox status = %d", resp2.StatusCode)
		}
		var sbx2 providers.E2BSandbox
		_ = json.Unmarshal(body2, &sbx2)
		if sbx2.SandboxID != sbx.SandboxID || mem.Count() != 1 {
			t.Fatalf("idempotent retry leaked sandbox: id=%q count=%d", sbx2.SandboxID, mem.Count())
		}

		info, err := mem.Inspect(context.Background(), sbx.ContainerID)
		if err != nil {
			t.Fatalf("inspect sandbox container: %v", err)
		}
		if info.Labels[providers.LabelFake] != "e2b" {
			t.Fatalf("label %s = %q, want e2b", providers.LabelFake, info.Labels[providers.LabelFake])
		}
		if info.Env[providers.EnvBoxToken] != "e2b-secret-token" {
			t.Fatalf("env %s = %q, want e2b-secret-token", providers.EnvBoxToken, info.Env[providers.EnvBoxToken])
		}

		// Pause -> Get -> Resume -> Pause -> Connect -> Timeout -> Kill.
		pauseResp, pauseBody := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID+"/pause", nil, nil)
		if pauseResp.StatusCode != http.StatusOK {
			t.Fatalf("pause status = %d, body = %s", pauseResp.StatusCode, string(pauseBody))
		}
		getResp, getBody := doReq(t, http.MethodGet, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID, nil, nil)
		if getResp.StatusCode != http.StatusOK {
			t.Fatalf("get after pause status = %d", getResp.StatusCode)
		}
		var got providers.E2BSandbox
		_ = json.Unmarshal(getBody, &got)
		if got.State != "paused" {
			t.Fatalf("state after pause = %q, want paused", got.State)
		}

		resumeResp, resumeBody := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID+"/resume", map[string]any{"timeout": 3600}, nil)
		if resumeResp.StatusCode != http.StatusOK {
			t.Fatalf("resume status = %d, body = %s", resumeResp.StatusCode, string(resumeBody))
		}
		var resumed providers.E2BSandbox
		_ = json.Unmarshal(resumeBody, &resumed)
		if resumed.State != "running" {
			t.Fatalf("state after resume = %q, want running", resumed.State)
		}

		// Alias /connect also resumes a paused sandbox.
		_, _ = doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID+"/pause", nil, nil)
		connResp, connBody := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID+"/connect", map[string]any{"timeout": 900}, nil)
		if connResp.StatusCode != http.StatusOK {
			t.Fatalf("connect status = %d, body = %s", connResp.StatusCode, string(connBody))
		}

		timeoutResp, _ := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID+"/timeout", map[string]any{"timeout": 1200}, nil)
		if timeoutResp.StatusCode != http.StatusNoContent {
			t.Fatalf("timeout refresh status = %d, want 204", timeoutResp.StatusCode)
		}

		killResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID, nil, nil)
		if killResp.StatusCode != http.StatusNoContent {
			t.Fatalf("kill status = %d, want 204", killResp.StatusCode)
		}
		if mem.Count() != 0 {
			t.Fatalf("expected 0 containers after kill, got %d", mem.Count())
		}
		getGone, _ := doReq(t, http.MethodGet, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID, nil, nil)
		if getGone.StatusCode != http.StatusNotFound {
			t.Fatalf("get after kill status = %d, want 404", getGone.StatusCode)
		}
	})

	t.Run("e2b_real_docker_runtime_when_available", func(t *testing.T) {
		rt := providers.NewDockerRuntimeFromEnv(os.Getenv)
		pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := rt.Ping(pingCtx); err != nil {
			t.Skipf("local Docker daemon not reachable (%v); skipping real-Docker E2B integration subtest", err)
		}

		ts := mountProvidersTestServer(t, rt)
		resp, body := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes", map[string]any{
			"templateID": "hugo-computer",
			"timeout":    600,
		}, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create e2b sandbox on docker status = %d, body = %s", resp.StatusCode, string(body))
		}
		var sbx providers.E2BSandbox
		if err := json.Unmarshal(body, &sbx); err != nil {
			t.Fatalf("decode sandbox: %v", err)
		}
		t.Cleanup(func() {
			_, _ = doReq(t, http.MethodDelete, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID, nil, nil)
			_ = rt.Remove(context.Background(), sbx.ContainerID)
		})

		info, err := rt.Inspect(context.Background(), sbx.ContainerID)
		if err != nil {
			t.Fatalf("docker inspect e2b container: %v", err)
		}
		if info.Labels[providers.LabelFake] != "e2b" || strings.TrimSpace(info.Env[providers.EnvBoxToken]) == "" {
			t.Fatalf("unexpected docker container info: labels=%v hasToken=%v", info.Labels, info.Env[providers.EnvBoxToken] != "")
		}

		pResp, _ := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID+"/pause", nil, nil)
		if pResp.StatusCode != http.StatusOK {
			t.Fatalf("docker e2b pause status = %d", pResp.StatusCode)
		}
		rResp, _ := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID+"/resume", nil, nil)
		if rResp.StatusCode != http.StatusOK {
			t.Fatalf("docker e2b resume status = %d", rResp.StatusCode)
		}
		kResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID, nil, nil)
		if kResp.StatusCode != http.StatusNoContent {
			t.Fatalf("docker e2b kill status = %d", kResp.StatusCode)
		}
	})
}

func TestAC3_HugoDevFakesFlyCreateCLI(t *testing.T) {
	mem := providers.NewMemoryRuntime()
	ts := mountProvidersTestServer(t, mem)

	var stdout, stderr bytes.Buffer
	code := dev.RunFakesWithClient(
		context.Background(),
		[]string{"fly", "create", "--app", "t", "--base-url", ts.URL},
		&stdout,
		&stderr,
		map[string]string{"HUGO_ENV": "local"},
		ts.Client(),
	)
	if code != 0 {
		t.Fatalf("hugo dev fakes fly create exit = %d, stderr = %s", code, stderr.String())
	}
	machineID := strings.TrimSpace(stdout.String())
	if !strings.HasPrefix(machineID, "flym_") {
		t.Fatalf("unexpected machine id %q", machineID)
	}
	if mem.Count() != 1 {
		t.Fatalf("expected 1 container created by CLI, got %d", mem.Count())
	}

	// Verify cleanup removes the created machine.
	stdout.Reset()
	stderr.Reset()
	cleanCode := dev.RunFakesWithClient(
		context.Background(),
		[]string{"fly", "cleanup", "--app", "t", "--base-url", ts.URL},
		&stdout,
		&stderr,
		map[string]string{"HUGO_ENV": "local"},
		ts.Client(),
	)
	if cleanCode != 0 {
		t.Fatalf("hugo dev fakes fly cleanup exit = %d, stderr = %s", cleanCode, stderr.String())
	}
	if mem.Count() != 0 {
		t.Fatalf("expected 0 containers after cleanup, got %d", mem.Count())
	}
}

func TestAC4_ConcurrencyAndReadyScript(t *testing.T) {
	t.Run("concurrent_idempotent_creates_race_free", func(t *testing.T) {
		mem := providers.NewMemoryRuntime()
		ts := mountProvidersTestServer(t, mem)

		const workers = 8
		ids := make([]string, workers)
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				resp, body := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/race-app/machines", map[string]any{
					"name": "same-machine",
				}, map[string]string{"Idempotency-Key": "shared-race-key"})
				if resp.StatusCode != http.StatusOK {
					t.Errorf("worker %d status = %d", idx, resp.StatusCode)
					return
				}
				var m providers.FlyMachine
				_ = json.Unmarshal(body, &m)
				ids[idx] = m.ID
			}(i)
		}
		wg.Wait()

		first := ids[0]
		if first == "" {
			t.Fatalf("expected non-empty machine ID")
		}
		for i, id := range ids {
			if id != first {
				t.Fatalf("worker %d got machine id %q, want %q", i, id, first)
			}
		}
		if mem.Count() != 1 {
			t.Fatalf("expected exactly 1 container after concurrent idempotent creates, got %d", mem.Count())
		}
	})

	t.Run("ready_script_env_skip_unreachable_and_pass", func(t *testing.T) {
		root := repoRoot(t)
		script := filepath.Join(root, "scripts", "ready.d", "21-fakes-providers.sh")

		for _, envName := range []string{"qa", "uat", "staging", "prod"} {
			cmd := exec.Command("bash", script)
			cmd.Env = append(os.Environ(), "ENV="+envName)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("21-fakes-providers.sh ENV=%s failed: %v\n%s", envName, err, string(out))
			}
			var chk struct {
				ID     string `json:"id"`
				OK     bool   `json:"ok"`
				Status string `json:"status"`
			}
			if err := json.Unmarshal(bytes.TrimSpace(out), &chk); err != nil {
				t.Fatalf("ENV=%s invalid JSON %q: %v", envName, string(out), err)
			}
			if chk.ID != "fakes-providers" || !chk.OK || chk.Status != "skipped" {
				t.Fatalf("ENV=%s = %+v, want id=fakes-providers ok=true status=skipped", envName, chk)
			}
		}

		// Unreachable port in ENV=ci returns non-zero with 000/000 status.
		cmdFail := exec.Command("bash", script)
		cmdFail.Env = append(os.Environ(), "ENV=ci", "HUGO_BASE_URL=http://127.0.0.1:1")
		outFail, err := cmdFail.CombinedOutput()
		if err == nil {
			t.Fatalf("expected failure against unreachable port, got exit 0: %s", string(outFail))
		}
		var chkFail struct {
			ID     string `json:"id"`
			OK     bool   `json:"ok"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(outFail), &chkFail); err != nil {
			t.Fatalf("invalid JSON on failure %q: %v", string(outFail), err)
		}
		if chkFail.ID != "fakes-providers" || chkFail.OK || chkFail.Status != "000/000" {
			t.Fatalf("unexpected failure check: %+v", chkFail)
		}

		// Passing probe against httptest server serving /fake/providers.
		ts := mountProvidersTestServer(t, providers.NewMemoryRuntime())
		cmdPass := exec.Command("bash", script)
		cmdPass.Env = append(os.Environ(), "ENV=dev", "HUGO_BASE_URL="+ts.URL)
		outPass, err := cmdPass.CombinedOutput()
		if err != nil {
			t.Fatalf("21-fakes-providers.sh ENV=dev failed: %v\n%s", err, string(outPass))
		}
		var chkPass struct {
			ID     string `json:"id"`
			OK     bool   `json:"ok"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(outPass), &chkPass); err != nil {
			t.Fatalf("invalid JSON on pass %q: %v", string(outPass), err)
		}
		if chkPass.ID != "fakes-providers" || !chkPass.OK || chkPass.Status != "200" {
			t.Fatalf("unexpected pass check: %+v", chkPass)
		}
	})

	t.Run("long_app_name_preserves_unique_docker_names", func(t *testing.T) {
		mem := providers.NewMemoryRuntime()
		ts := mountProvidersTestServer(t, mem)

		longApp := strings.Repeat("a", 60)
		// Two volumes under the same 60-char app must get distinct Docker volume names <= 63 chars.
		vResp1, vBody1 := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/"+longApp+"/volumes", map[string]any{"name": "vol-one"}, nil)
		vResp2, vBody2 := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/"+longApp+"/volumes", map[string]any{"name": "vol-two"}, nil)
		if vResp1.StatusCode != http.StatusOK || vResp2.StatusCode != http.StatusOK {
			t.Fatalf("create volumes status = %d / %d", vResp1.StatusCode, vResp2.StatusCode)
		}
		var v1, v2 providers.FlyVolume
		_ = json.Unmarshal(vBody1, &v1)
		_ = json.Unmarshal(vBody2, &v2)
		if v1.DockerVolume == v2.DockerVolume {
			t.Fatalf("long app volumes collided on DockerVolume = %q", v1.DockerVolume)
		}
		if len(v1.DockerVolume) > 63 || len(v2.DockerVolume) > 63 {
			t.Fatalf("volume names exceed 63 chars: %d, %d", len(v1.DockerVolume), len(v2.DockerVolume))
		}
		if !strings.HasSuffix(v1.DockerVolume, v1.ID) || !strings.HasSuffix(v2.DockerVolume, v2.ID) {
			t.Fatalf("volume names dropped unique ID suffix: %q (%s), %q (%s)", v1.DockerVolume, v1.ID, v2.DockerVolume, v2.ID)
		}

		// Two machines under the same 60-char app must get distinct Docker container names <= 63 chars.
		mResp1, mBody1 := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/"+longApp+"/machines", map[string]any{"name": "m1"}, nil)
		mResp2, mBody2 := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/"+longApp+"/machines", map[string]any{"name": "m2"}, nil)
		if mResp1.StatusCode != http.StatusOK || mResp2.StatusCode != http.StatusOK {
			t.Fatalf("create machines status = %d / %d", mResp1.StatusCode, mResp2.StatusCode)
		}
		var m1, m2 providers.FlyMachine
		_ = json.Unmarshal(mBody1, &m1)
		_ = json.Unmarshal(mBody2, &m2)
		info1, err1 := mem.Inspect(context.Background(), m1.ContainerID)
		info2, err2 := mem.Inspect(context.Background(), m2.ContainerID)
		if err1 != nil || err2 != nil {
			t.Fatalf("inspect machines: %v / %v", err1, err2)
		}
		if info1.Name == info2.Name {
			t.Fatalf("long app machines collided on container name = %q", info1.Name)
		}
		if len(info1.Name) > 63 || len(info2.Name) > 63 {
			t.Fatalf("container names exceed 63 chars: %d, %d", len(info1.Name), len(info2.Name))
		}
		if !strings.HasSuffix(info1.Name, m1.ID) || !strings.HasSuffix(info2.Name, m2.ID) {
			t.Fatalf("container names dropped unique ID suffix: %q (%s), %q (%s)", info1.Name, m1.ID, info2.Name, m2.ID)
		}
	})

	t.Run("secret_env_redaction_in_fly_machine_responses", func(t *testing.T) {
		mem := providers.NewMemoryRuntime()
		ts := mountProvidersTestServer(t, mem)

		secrets := map[string]string{
			"HUGO_BOX_TOKEN":      "val-box-token",
			"HUGO_COMPANION_LINK": "val-companion-link",
			"OPENAI_API_KEY":      "val-openai-key",
			"DB_PASSWORD":         "val-db-password",
			"REDIS_PASS":          "val-redis-pass",
			"GCP_CREDENTIALS":     "val-gcp-creds",
			"RSA_PRIVATE":         "val-rsa-priv",
			"BASIC_AUTH":          "val-basic-auth",
			"CLIENT_SECRET":       "val-client-secret",
		}
		envPayload := map[string]string{
			"TZ":               "UTC",
			"HUGO_COMPUTER_ID": "comp-redact",
		}
		for k, v := range secrets {
			envPayload[k] = v
		}

		resp, body := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/sec-app/machines", map[string]any{
			"config": map[string]any{"env": envPayload},
		}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("create machine status = %d, body = %s", resp.StatusCode, string(body))
		}
		raw := string(body)
		for k, v := range secrets {
			if strings.Contains(raw, v) {
				t.Fatalf("HTTP response leaked secret env %s=%q", k, v)
			}
		}
		var mach providers.FlyMachine
		_ = json.Unmarshal(body, &mach)
		if mach.Config.Env["TZ"] != "UTC" || mach.Config.Env["HUGO_COMPUTER_ID"] != "comp-redact" {
			t.Fatalf("non-secret env values altered: %+v", mach.Config.Env)
		}
		info, err := mem.Inspect(context.Background(), mach.ContainerID)
		if err != nil {
			t.Fatalf("inspect: %v", err)
		}
		for k, v := range secrets {
			if info.Env[k] != v {
				t.Fatalf("container env %s = %q, want %q", k, info.Env[k], v)
			}
		}
	})

	t.Run("failed_deletes_preserve_records_for_retry_and_attached_volume_409", func(t *testing.T) {
		f := &failingDeleteRuntime{MemoryRuntime: providers.NewMemoryRuntime()}
		ts := mountProvidersTestServer(t, f)

		// Create Fly volume and attach it to a machine.
		_, vBody := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/retry-app/volumes", map[string]any{"name": "data"}, nil)
		var vol providers.FlyVolume
		_ = json.Unmarshal(vBody, &vol)

		_, mBody := doReq(t, http.MethodPost, ts.URL+"/fake/providers/fly/v1/apps/retry-app/machines", map[string]any{
			"config": map[string]any{
				"mounts": []map[string]any{{"volume": vol.ID, "path": "/home/hugo"}},
			},
		}, nil)
		var mach providers.FlyMachine
		_ = json.Unmarshal(mBody, &mach)

		// Deleting an attached Fly volume returns 409 Conflict and preserves the volume record.
		conflictResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/fly/v1/apps/retry-app/volumes/"+vol.ID, nil, nil)
		if conflictResp.StatusCode != http.StatusConflict {
			t.Fatalf("delete attached volume status = %d, want 409", conflictResp.StatusCode)
		}
		if gVol, _ := doReq(t, http.MethodGet, ts.URL+"/fake/providers/fly/v1/apps/retry-app/volumes/"+vol.ID, nil, nil); gVol.StatusCode != http.StatusOK {
			t.Fatalf("attached volume record evicted after 409: status = %d", gVol.StatusCode)
		}

		// Fail Fly machine delete once; record must stay present and retry must succeed.
		f.failRemoveOnce = true
		failMachResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/fly/v1/apps/retry-app/machines/"+mach.ID, nil, nil)
		if failMachResp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("failed machine delete status = %d, want 503", failMachResp.StatusCode)
		}
		if gMach, _ := doReq(t, http.MethodGet, ts.URL+"/fake/providers/fly/v1/apps/retry-app/machines/"+mach.ID, nil, nil); gMach.StatusCode != http.StatusOK {
			t.Fatalf("machine record evicted on failed delete: status = %d", gMach.StatusCode)
		}
		okMachResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/fly/v1/apps/retry-app/machines/"+mach.ID, nil, nil)
		if okMachResp.StatusCode != http.StatusOK {
			t.Fatalf("retry machine delete status = %d, want 200", okMachResp.StatusCode)
		}

		// Fail Fly volume delete once after machine is gone; record must stay present and retry must succeed.
		f.failRemoveVolOnce = true
		failVolResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/fly/v1/apps/retry-app/volumes/"+vol.ID, nil, nil)
		if failVolResp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("failed volume delete status = %d, want 503", failVolResp.StatusCode)
		}
		if gVol, _ := doReq(t, http.MethodGet, ts.URL+"/fake/providers/fly/v1/apps/retry-app/volumes/"+vol.ID, nil, nil); gVol.StatusCode != http.StatusOK {
			t.Fatalf("volume record evicted on failed delete: status = %d", gVol.StatusCode)
		}
		okVolResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/fly/v1/apps/retry-app/volumes/"+vol.ID, nil, nil)
		if okVolResp.StatusCode != http.StatusOK {
			t.Fatalf("retry volume delete status = %d, want 200", okVolResp.StatusCode)
		}

		// E2B sandbox kill failure must preserve record for retry.
		_, sBody := doReq(t, http.MethodPost, ts.URL+"/fake/providers/e2b/sandboxes", map[string]any{"templateID": "hugo-computer"}, nil)
		var sbx providers.E2BSandbox
		_ = json.Unmarshal(sBody, &sbx)

		f.failRemoveOnce = true
		failSbxResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID, nil, nil)
		if failSbxResp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("failed e2b kill status = %d, want 503", failSbxResp.StatusCode)
		}
		if gSbx, _ := doReq(t, http.MethodGet, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID, nil, nil); gSbx.StatusCode != http.StatusOK {
			t.Fatalf("e2b record evicted on failed kill: status = %d", gSbx.StatusCode)
		}
		okSbxResp, _ := doReq(t, http.MethodDelete, ts.URL+"/fake/providers/e2b/sandboxes/"+sbx.SandboxID, nil, nil)
		if okSbxResp.StatusCode != http.StatusNoContent {
			t.Fatalf("retry e2b kill status = %d, want 204", okSbxResp.StatusCode)
		}
	})

	t.Run("docker_pull_streams_over_1MiB_defaults_tag_latest_and_catches_midstream_errors", func(t *testing.T) {
		sockPath := filepath.Join(t.TempDir(), "mock-docker.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatalf("listen unix: %v", err)
		}
		defer ln.Close()

		var mu sync.Mutex
		var pullQueries []string
		var pulledLarge bool

		srv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/images/") && strings.HasSuffix(r.URL.Path, "/json"):
					http.NotFound(w, r)
				case r.Method == http.MethodGet && r.URL.Path == "/images/json":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`[]`))
				case r.Method == http.MethodPost && r.URL.Path == "/images/create":
					mu.Lock()
					pullQueries = append(pullQueries, r.URL.RawQuery)
					mu.Unlock()
					fromImage := r.URL.Query().Get("fromImage")
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					if fromImage == "denied/repo" {
						_, _ = w.Write([]byte(`{"status":"Pulling from denied/repo"}` + "\n"))
						_, _ = w.Write([]byte(`{"error":"pull access denied for denied/repo","errorDetail":{"message":"pull access denied for denied/repo"}}` + "\n"))
						return
					}
					// Emit > 1.2 MiB of progress frames to prove no 1 MiB truncation occurs.
					chunk := `{"status":"Downloading","progress":"` + strings.Repeat("=", 1024) + `"}` + "\n"
					for i := 0; i < 1200; i++ {
						if _, err := w.Write([]byte(chunk)); err != nil {
							return
						}
					}
					_, _ = w.Write([]byte(`{"status":"Status: Downloaded newer image"}` + "\n"))
					mu.Lock()
					pulledLarge = true
					mu.Unlock()
				case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"Id":"mockctr123"}`))
				case r.Method == http.MethodPost && r.URL.Path == "/containers/mockctr123/start":
					w.WriteHeader(http.StatusNoContent)
				case r.Method == http.MethodGet && r.URL.Path == "/containers/mockctr123/json":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"Id":"mockctr123","Name":"/mock","State":{"Running":true},"Config":{"Image":"localhost:5000/myrepo","Env":["HUGO_BOX_TOKEN=x"],"Labels":{"hugo.fake":"fly"}},"NetworkSettings":{"Ports":{}}}`))
				default:
					http.NotFound(w, r)
				}
			}),
		}
		go func() { _ = srv.Serve(ln) }()
		defer srv.Close()

		// 1. Untagged image with registry port must default tag=latest and stream >1.2 MiB cleanly.
		rt := providers.NewDockerRuntime(sockPath, "fallback:latest")
		info, err := rt.CreateAndStart(context.Background(), providers.ContainerSpec{
			Name:  "pull-large-test",
			Image: "localhost:5000/myrepo",
		})
		if err != nil {
			t.Fatalf("CreateAndStart large pull failed: %v", err)
		}
		if info.ID != "mockctr123" {
			t.Fatalf("container ID = %q, want mockctr123", info.ID)
		}
		mu.Lock()
		gotQueries := append([]string(nil), pullQueries...)
		gotLarge := pulledLarge
		mu.Unlock()
		if !gotLarge {
			t.Fatalf("mock docker pull stream did not reach EOF")
		}
		if len(gotQueries) == 0 || !strings.Contains(gotQueries[0], "fromImage=localhost%3A5000%2Fmyrepo") || !strings.Contains(gotQueries[0], "tag=latest") {
			t.Fatalf("expected fromImage=localhost:5000/myrepo&tag=latest, got queries: %v", gotQueries)
		}

		// 2. Mid-stream {"error":"pull access denied"} on HTTP 200 must NOT succeed.
		rtDenied := providers.NewDockerRuntime(sockPath, "denied/repo")
		if _, err := rtDenied.CreateAndStart(context.Background(), providers.ContainerSpec{
			Name:  "pull-denied-test",
			Image: "denied/repo",
		}); err == nil {
			t.Fatalf("expected error when pull stream emits mid-stream error frame")
		}
	})

	t.Run("fakes_mk_resolves_real_docker_socket_gid", func(t *testing.T) {
		root := repoRoot(t)
		fakesMk := filepath.Join(root, "make", "stack", "fakes.mk")
		tmpMk := filepath.Join(t.TempDir(), "test.mk")
		wrapper := fmt.Sprintf("include %s\nup:\n\t@printf '%%s' \"$$HUGO_DOCKER_GID\"\n", fakesMk)
		if err := os.WriteFile(tmpMk, []byte(wrapper), 0o600); err != nil {
			t.Fatalf("write temp makefile: %v", err)
		}

		// Verify custom socket file resolves to its exact OS group ID (and not empty-path 0).
		probeFile := filepath.Join(t.TempDir(), "probe.sock")
		if err := os.WriteFile(probeFile, nil, 0o600); err != nil {
			t.Fatalf("write probe file: %v", err)
		}
		wantGIDBytes, err := exec.Command("bash", "-c", fmt.Sprintf("stat -c '%%g' '%s' 2>/dev/null || stat -f '%%g' '%s'", probeFile, probeFile)).Output()
		if err != nil {
			t.Fatalf("stat probe file: %v", err)
		}
		wantGID := strings.TrimSpace(string(wantGIDBytes))

		cmd := exec.Command("make", "--no-print-directory", "-f", tmpMk, "up")
		cmd.Dir = root
		// Clear any pre-set HUGO_DOCKER_GID so ?= evaluates _HUGO_FAKES_DOCKER_GID.
		env := make([]string, 0, len(os.Environ())+1)
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "HUGO_DOCKER_GID=") || strings.HasPrefix(kv, "HUGO_DOCKER_SOCK=") {
				continue
			}
			env = append(env, kv)
		}
		cmd.Env = append(env, "HUGO_DOCKER_SOCK="+probeFile)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make -f test.mk up failed: %v\n%s", err, string(out))
		}
		gotGID := strings.TrimSpace(string(out))
		if gotGID != wantGID {
			t.Fatalf("HUGO_DOCKER_GID = %q, want %q", gotGID, wantGID)
		}

		// Also verify default /var/run/docker.sock when present on the host.
		if _, err := os.Stat("/var/run/docker.sock"); err == nil {
			wantSockBytes, err := exec.Command("bash", "-c", "stat -c '%g' '/var/run/docker.sock' 2>/dev/null || stat -f '%g' '/var/run/docker.sock'").Output()
			if err == nil {
				wantSockGID := strings.TrimSpace(string(wantSockBytes))
				cmdDef := exec.Command("make", "--no-print-directory", "-f", tmpMk, "up")
				cmdDef.Dir = root
				cmdDef.Env = env
				outDef, err := cmdDef.CombinedOutput()
				if err != nil {
					t.Fatalf("make -f test.mk up (default sock) failed: %v\n%s", err, string(outDef))
				}
				if strings.TrimSpace(string(outDef)) != wantSockGID {
					t.Fatalf("default /var/run/docker.sock HUGO_DOCKER_GID = %q, want %q", strings.TrimSpace(string(outDef)), wantSockGID)
				}
			}
		}
	})
}

type failingDeleteRuntime struct {
	*providers.MemoryRuntime
	failRemoveOnce    bool
	failRemoveVolOnce bool
}

func (f *failingDeleteRuntime) Remove(ctx context.Context, id string) error {
	if f.failRemoveOnce {
		f.failRemoveOnce = false
		return fmt.Errorf("%w: injected remove failure", providers.ErrRuntimeUnavail)
	}
	return f.MemoryRuntime.Remove(ctx, id)
}

func (f *failingDeleteRuntime) RemoveVolume(ctx context.Context, name string) error {
	if f.failRemoveVolOnce {
		f.failRemoveVolOnce = false
		return fmt.Errorf("%w: injected volume remove failure", providers.ErrRuntimeUnavail)
	}
	return f.MemoryRuntime.RemoveVolume(ctx, name)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))
}
