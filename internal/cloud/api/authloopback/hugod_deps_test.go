package authloopback

import (
	"os/exec"
	"strings"
	"testing"
)

// TestHugodDoesNotDependOnSSOKit guards against accidentally linking
// github.com/ttec-digital-humanify/ssokit into cmd/hugod (whose Dockerfile
// allowlist intentionally excludes HUGO/**).
func TestHugodDoesNotDependOnSSOKit(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "github.com/hugo-ai/hugo/cmd/hugod")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps ./cmd/hugod failed: %v\n%s", err, string(out))
	}
	for _, line := range strings.Split(string(out), "\n") {
		pkg := strings.TrimSpace(line)
		if strings.Contains(pkg, "ttec-digital-humanify/ssokit") || strings.Contains(pkg, "/ssokit") {
			t.Fatalf("cmd/hugod must remain ssokit-free, found dependency: %s", pkg)
		}
	}
}
