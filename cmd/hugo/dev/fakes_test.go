package dev_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/cmd/hugo/dev"
)

func TestRunFakesFlyCreateAndLifecycle(t *testing.T) {
	var gotAuthPath string
	var gotBoxToken string
	deleted := false

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/fake/providers/fly/v1/apps/t/machines":
			gotAuthPath = r.URL.Path
			var body struct {
				Config struct {
					Env map[string]string `json:"env"`
				} `json:"config"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotBoxToken = body.Config.Env["HUGO_BOX_TOKEN"]
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"flym_test123","state":"started"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/fake/providers/fly/v1/apps/t/machines":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":"flym_test123","state":"started"}]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/fake/providers/fly/v1/apps/t/machines/flym_test123":
			deleted = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"id":"flym_test123","state":"destroyed"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	secret := "super-secret-box-token"
	code := dev.RunFakesWithClient(
		context.Background(),
		[]string{"fly", "create", "--app", "t", "--box-token", secret, "--base-url", ts.URL},
		&stdout,
		&stderr,
		map[string]string{"HUGO_ENV": "local"},
		ts.Client(),
	)
	if code != 0 {
		t.Fatalf("create exit = %d, stderr = %s", code, stderr.String())
	}
	if gotAuthPath != "/fake/providers/fly/v1/apps/t/machines" {
		t.Fatalf("path = %q", gotAuthPath)
	}
	if gotBoxToken != secret {
		t.Fatalf("forwarded box token mismatch")
	}
	if strings.TrimSpace(stdout.String()) != "flym_test123" {
		t.Fatalf("stdout = %q, want flym_test123", stdout.String())
	}
	if strings.Contains(stdout.String(), secret) || strings.Contains(stderr.String(), secret) {
		t.Fatalf("CLI leaked box token in output")
	}

	stdout.Reset()
	stderr.Reset()
	code = dev.RunFakesWithClient(
		context.Background(),
		[]string{"fly", "delete", "--app", "t", "--id", "flym_test123", "--base-url", ts.URL},
		&stdout,
		&stderr,
		map[string]string{"HUGO_ENV": "local"},
		ts.Client(),
	)
	if code != 0 || !deleted {
		t.Fatalf("delete exit = %d deleted = %v stderr = %s", code, deleted, stderr.String())
	}
}

func TestRunFakesRefusedInProdAndRequiresApp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	for _, envName := range []string{"prod", "staging", "uat", "qa"} {
		stdout.Reset()
		stderr.Reset()
		code := dev.RunFakes(
			context.Background(),
			[]string{"fly", "create", "--app", "t"},
			&stdout,
			&stderr,
			map[string]string{"HUGO_ENV": envName},
		)
		if code == 0 {
			t.Fatalf("HUGO_ENV=%s unexpectedly exited 0", envName)
		}
	}

	stdout.Reset()
	stderr.Reset()
	code := dev.RunFakes(
		context.Background(),
		[]string{"fly", "create"},
		&stdout,
		&stderr,
		map[string]string{"HUGO_ENV": "local"},
	)
	if code == 0 || !strings.Contains(stderr.String(), "--app is required") {
		t.Fatalf("missing --app exit = %d stderr = %q", code, stderr.String())
	}
}
